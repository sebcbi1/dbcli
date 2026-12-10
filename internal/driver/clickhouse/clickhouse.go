// Package clickhouse registers the "clickhouse" driver: ClickHouse over its native
// protocol through clickhouse-go and database/sql.
package clickhouse

import (
	"context"
	"crypto/rand"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"strconv"
	"strings"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "clickhouse" }
func (driver) Schemes() []string { return []string{"clickhouse"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 9000 }

// IsBinary: a String holds any bytes; show it as text, as clickhouse-client does.
func (driver) IsBinary(string) bool           { return false }
func (driver) IsFloat32(typeName string) bool { return typeName == "Float32" }

// shortcut: TLS goes to the given port, 9000 by default, while servers serve native TLS on
// 9440; with ssl_mode require or verify-*, pass -p 9440 until DefaultPort can see the TLS mode.
func options(t connection.Target) *ch.Options {
	o := &ch.Options{
		Addr:        []string{net.JoinHostPort(t.Host, strconv.Itoa(t.Port))},
		Auth:        ch.Auth{Database: t.Database, Username: t.User, Password: t.Password},
		TLS:         t.TLS,
		DialTimeout: t.Timeout,
		ClientInfo:  ch.ClientInfo{Products: []struct{ Name, Version string }{{"dbcli", ""}}},
	}
	if t.ReadOnly {
		o.Settings = ch.Settings{"readonly": 2} // writes refused; SETTINGS allowed, except readonly itself
	}
	return o
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	return sql.OpenDB(connector{ch.Connector(options(t))}), nil
}

// stdConn is what clickhouse-go's database/sql connection implements; the wrapper keeps it all.
type stdConn interface {
	sqldriver.Conn
	sqldriver.ConnBeginTx
	sqldriver.ConnPrepareContext
	sqldriver.ExecerContext
	sqldriver.QueryerContext
	sqldriver.Pinger
	sqldriver.SessionResetter
	sqldriver.NamedValueChecker
}

type connector struct{ sqldriver.Connector }

func (c connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	cn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	std, ok := cn.(stdConn)
	if !ok {
		return cn, nil
	}
	tag := make([]byte, 16)
	rand.Read(tag)
	return conn{std, "dbcli-" + hex.EncodeToString(tag)}, nil
}

// conn sends every statement with its tag as the query_id, so Interrupt can kill the
// running one: a connection runs one statement at a time, so the id is never taken twice.
type conn struct {
	stdConn
	tag string
}

func (c conn) tagged(ctx context.Context) context.Context {
	return ch.Context(ctx, ch.WithQueryID(c.tag))
}

func (c conn) ExecContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Result, error) {
	return c.stdConn.ExecContext(c.tagged(ctx), query, args)
}

// QueryContext: a statement with no result (SET, CREATE) ends the stream before any
// data block, and clickhouse-go reports that clean end as ErrBadConn, which would make
// database/sql drop a live session. A connection that still answers a ping was not lost.
func (c conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	r, err := c.stdConn.QueryContext(c.tagged(ctx), query, args)
	if errors.Is(err, sqldriver.ErrBadConn) && ctx.Err() == nil && c.Ping(ctx) == nil {
		return noRows{}, nil
	}
	return r, err
}

type noRows struct{}

func (noRows) Columns() []string            { return nil }
func (noRows) Close() error                 { return nil }
func (noRows) Next([]sqldriver.Value) error { return io.EOF }

// InitSession returns the session connection's query_id tag.
func (driver) InitSession(_ context.Context, s *sql.Conn, _ connection.Target) (id string, err error) {
	err = s.Raw(func(dc any) error {
		c, ok := dc.(conn)
		if !ok {
			return fmt.Errorf("clickhouse: unexpected connection type %T", dc)
		}
		id = c.tag
		return nil
	})
	return id, err
}

// Interrupt kills the session's running statement from the pool: it fails with
// QUERY_WAS_CANCELLED and the session, with its temporary tables, stays (cancelling the
// statement context would close the connection). A query_id equality needs no grant on
// system.processes, and a user may always kill its own queries.
// shortcut: KILL QUERY reaches only the node the pool connection lands on; behind a load
// balancer over several replicas it can miss the session's node, add ON CLUSTER when that matters.
func (driver) Interrupt(ctx context.Context, db *sql.DB, sessionID string) error {
	_, err := db.ExecContext(ctx, "KILL QUERY WHERE query_id = ? ASYNC", sessionID)
	var e *ch.Exception
	if errors.As(err, &e) && e.Code == 785 { // NOTHING_TO_KILL: the statement had already ended
		return nil
	}
	return err
}

// IsAuthError: 516 is AUTHENTICATION_FAILED, 192 UNKNOWN_USER on older servers.
func (driver) IsAuthError(err error) bool {
	var e *ch.Exception
	return errors.As(err, &e) && (e.Code == 516 || e.Code == 192)
}

// ConvertValue fixes what output would misread: an Array(UInt8) scans as []byte, a
// big integer as big.Int, and a Date as a midnight time.Time.
func (driver) ConvertValue(typeName string, v any) any {
	base := strings.TrimSuffix(strings.TrimPrefix(typeName, "Nullable("), ")")
	switch x := v.(type) {
	case []byte:
		if strings.HasPrefix(typeName, "Array(") {
			return fmt.Sprint([]uint8(x))
		}
	case big.Int:
		return x.String()
	case *big.Int:
		return x.String()
	case time.Time:
		if base == "Date" || base == "Date32" {
			return x.Format("2006-01-02")
		}
	}
	return v
}
