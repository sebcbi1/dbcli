// Package mysql registers the "mysql" driver: MySQL and MariaDB through
// go-sql-driver/mysql and database/sql, and "tidb" (the MySQL protocol on port 4000).
package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() {
	connection.Register(driver{"mysql", []string{"mysql", "mariadb"}, 3306})
	connection.Register(driver{"tidb", []string{"tidb"}, 4000})
}

type driver struct {
	name    string
	schemes []string
	port    int
}

func (d driver) Name() string      { return d.name }
func (d driver) Schemes() []string { return d.schemes }
func (driver) Network() bool       { return true }
func (d driver) DefaultPort() int  { return d.port }

func (driver) IsBinary(typeName string) bool {
	switch typeName {
	case "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY",
		"BIT": // raw bits: b'1010' arrives as the byte 0x0a
		return true
	}
	return false
}
func (driver) IsFloat32(typeName string) bool { return typeName == "FLOAT" }

// buildConfig fills mysql.Config field by field: no DSN string exists, so
// nothing needs escaping and the password cannot leak through one.
func buildConfig(t connection.Target) (*mysql.Config, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = t.User, t.Password, t.Database
	cfg.Timeout = t.Timeout
	cfg.ParseTime = false // dates arrive as the server's text: no zone relabeling, no 0000-00-00 error
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	cfg.AllowCleartextPasswords = false
	cfg.AllowOldPasswords = false
	if strings.HasPrefix(t.Host, "/") { // socket file; TLS does not apply
		cfg.Net, cfg.Addr = "unix", t.Host
		return cfg, nil
	}
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	switch t.SSLMode {
	case "", "prefer":
		cfg.TLSConfig = "preferred" // the mysql client's default
	case "disable":
	case "allow":
		return nil, errors.New(`ssl_mode "allow" is not supported by the mysql driver`)
	case "require", "verify-ca", "verify-full":
		cfg.TLS = t.TLS
		cfg.AllowFallbackToPlaintext = false
	default:
		return nil, fmt.Errorf("unknown ssl_mode %q", t.SSLMode)
	}
	return cfg, nil
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	cfg, err := buildConfig(t)
	if err != nil {
		return nil, err
	}
	c, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(c), nil
}

// IsAuthError: access denied (1045), for a wrong or a missing password.
func (driver) IsAuthError(err error) bool {
	var me *mysql.MySQLError
	return errors.As(err, &me) && me.Number == 1045
}

// IsConnLost: go-sql-driver returns ErrInvalidConn when the server closed the session
// mid-call (KILL CONNECTION, a restart, wait_timeout); later calls get driver.ErrBadConn.
// 1053 is a server shutdown, 1927 MariaDB's killed connection, 4031 MySQL's idle timeout.
func (driver) IsConnLost(err error) bool {
	var me *mysql.MySQLError
	return errors.Is(err, mysql.ErrInvalidConn) ||
		errors.As(err, &me) && (me.Number == 1053 || me.Number == 1927 || me.Number == 4031)
}

func (d driver) InitSession(ctx context.Context, s *sql.Conn, t connection.Target) (string, error) {
	// TiDB refuses READ ONLY ("only noop implementation") and has no session-level
	// read-only: the statement guard is its only check.
	if t.ReadOnly && d.name != "tidb" {
		// Standard on MySQL and MariaDB, unlike the transaction_read_only / tx_read_only variables.
		if _, err := s.ExecContext(ctx, "SET SESSION TRANSACTION READ ONLY"); err != nil {
			return "", err
		}
	}
	var id uint64
	if err := s.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		return "", err
	}
	return strconv.FormatUint(id, 10), nil
}

// Interrupt runs KILL QUERY from the pool; the statement fails with 1317 and the session stays.
func (driver) Interrupt(ctx context.Context, db *sql.DB, sessionID string) error {
	id, err := strconv.ParseUint(sessionID, 10, 64)
	if err != nil {
		return fmt.Errorf("bad session id %q", sessionID)
	}
	_, err = db.ExecContext(ctx, "KILL QUERY "+strconv.FormatUint(id, 10))
	var me *mysql.MySQLError
	if errors.As(err, &me) && me.Number == 1094 { // an idle session answers OK, so this one is gone
		return fmt.Errorf("session %d is gone: %w", id, err)
	}
	return err
}
