// Package postgres registers the "postgres" driver: PostgreSQL through pgx v5
// and database/sql.
package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "postgres" }
func (driver) Schemes() []string { return []string{"postgres", "postgresql"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 5432 }

func (driver) IsBinary(typeName string) bool  { return typeName == "BYTEA" }
func (driver) IsFloat32(typeName string) bool { return typeName == "FLOAT4" }

// buildConfig passes every field dbcli manages explicitly, so PG* variables
// read by pgx.ParseConfig cannot override them. The password never enters the URL.
func buildConfig(t connection.Target) (*pgx.ConnConfig, error) {
	u := url.URL{Scheme: "postgres", Path: "/" + t.Database}
	if t.User != "" {
		u.User = url.User(t.User)
	}
	q := url.Values{}
	socket := strings.HasPrefix(t.Host, "/")
	if socket {
		q.Set("host", t.Host)
		if t.Port != 0 {
			q.Set("port", strconv.Itoa(t.Port))
		}
	} else {
		u.Host = net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	}
	mode := t.SSLMode
	switch {
	case socket: // TLS does not apply to a Unix socket
		mode = "disable"
	case mode == "":
		mode = "prefer"
	case mode == "require", mode == "verify-ca", mode == "verify-full":
		mode = "disable" // TLS comes from t.TLS, set below
	}
	q.Set("sslmode", mode)
	u.RawQuery = q.Encode()

	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}
	if t.Password != "" {
		cfg.Password = t.Password
	}
	if !socket && t.TLS != nil {
		cfg.TLSConfig = t.TLS
		cfg.Fallbacks = nil // pgx: stale fallbacks must not remain when TLSConfig is set by hand
	}
	cfg.ConnectTimeout = t.Timeout
	cfg.RuntimeParams["application_name"] = "dbcli"
	if t.ReadOnly {
		cfg.RuntimeParams["default_transaction_read_only"] = "on"
	}
	// Exec mode: no server-side plan cache ("cached plan must not change result type"
	// after DDL), and unlike the simple protocol it refuses "a; b" in one call.
	cfg.DefaultQueryExecMode = pgx.QueryExecModeExec
	return cfg, nil
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	cfg, err := buildConfig(t)
	if err != nil {
		return nil, err
	}
	return stdlib.OpenDB(*cfg), nil
}

// IsAuthError: invalid password (28P01) or invalid authorization (28000).
func (driver) IsAuthError(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Code == "28P01" || pe.Code == "28000")
}

// IsConnLost: a FATAL or PANIC error ends the backend (57P01 after pg_terminate_backend),
// and pgx returns it before its own driver.ErrBadConn on the next call.
func (driver) IsConnLost(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && (pe.Severity == "FATAL" || pe.Severity == "PANIC")
}

func (driver) InitSession(ctx context.Context, s *sql.Conn, _ connection.Target) (string, error) {
	var pid int64
	if err := s.QueryRowContext(ctx, "select pg_backend_pid()").Scan(&pid); err != nil {
		return "", err
	}
	return strconv.FormatInt(pid, 10), nil
}

// shortcut: a pooler in transaction mode (pgbouncer) hides the real backend, so the pid can name another client's backend or none. Not supported in v1; add a check when someone uses one.
func (driver) Interrupt(ctx context.Context, db *sql.DB, sessionID string) error {
	pid, err := strconv.ParseInt(sessionID, 10, 64)
	if err != nil {
		return fmt.Errorf("bad session id %q", sessionID)
	}
	var ok bool
	if err := db.QueryRowContext(ctx, "select pg_cancel_backend($1)", pid).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("session %d is gone", pid)
	}
	return nil
}
