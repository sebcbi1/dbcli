// Package oracle registers the "oracle" driver: Oracle Database through go-ora v3
// (pure Go) and database/sql.
package oracle

import (
	"context"
	"crypto/tls"
	"database/sql"
	"errors"
	"net"
	"time"

	go_ora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/network"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "oracle" }
func (driver) Schemes() []string { return []string{"oracle"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 1521 }

// IsBinary: go-ora v3.0.1 gives every column an empty type name, and returns only RAW,
// LONG RAW and BLOB as []byte (text types arrive as string).
func (driver) IsBinary(string) bool  { return true }
func (driver) IsFloat32(string) bool { return false } // BINARY_FLOAT already arrives as float32

// dsn is the library's URL. It holds the password, so it is never printed: Open parses
// it first without the password, as a parse error quotes the URL.
func dsn(t connection.Target, password string) string {
	// With fast login, Oracle 23ai reports a wrong password as a protocol error, not ORA-01017.
	return go_ora.BuildUrl(t.Host, t.Port, t.Database, t.User, password, map[string]string{"FAST LOGIN": "false"})
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	if t.Database == "" {
		return nil, errors.New("oracle needs the service name as the database (oracle://user@host:1521/SERVICE)")
	}
	if _, err := go_ora.ParseConfig(dsn(t, "")); err != nil {
		return nil, err
	}
	c := go_ora.NewConnector(dsn(t, t.Password)).(*go_ora.OracleConnector)
	c.Dialer(dialer{timeout: t.Timeout, tls: t.TLS})
	return sql.OpenDB(c), nil
}

// dialer starts TLS itself (TCPS is TLS from the first byte), because the library's own
// TLS path overwrites ServerName with the dialled address, which is 127.0.0.1 through an
// SSH tunnel.
type dialer struct {
	timeout time.Duration
	tls     *tls.Config // nil: plain TCP
}

func (d dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := (&net.Dialer{Timeout: d.timeout}).DialContext(ctx, network, addr)
	if err != nil || d.tls == nil {
		return c, err
	}
	if d.timeout > 0 {
		_ = c.SetDeadline(time.Now().Add(d.timeout))
	}
	tc := tls.Client(c, d.tls)
	if err := tc.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return tc, nil
}

// IsAuthError: ORA-01017 is a wrong user or password, ORA-01005 an empty password,
// ORA-28000 a locked account.
func (driver) IsAuthError(err error) bool {
	var e *network.OracleError
	return errors.As(err, &e) && (e.ErrCode == 1017 || e.ErrCode == 1005 || e.ErrCode == 28000)
}
