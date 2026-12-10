// Package snowflake registers the "snowflake" driver: Snowflake through gosnowflake and
// database/sql. The account picks the host; database is "db" or "db/schema".
//
// Not tested against a server: Snowflake has no local image. Unit tests cover the config.
package snowflake

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"strings"
	"time"

	sf "github.com/snowflakedb/gosnowflake/v2"

	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/snowflake/sfenv" // before gosnowflake: see the package
)

func init() {
	connection.Register(driver{})
	// The library logs its errors to stderr too; dbcli reports the returned error once.
	sf.GetLogger().SetOutput(io.Discard)
}

type driver struct{}

func (driver) Name() string      { return "snowflake" }
func (driver) Schemes() []string { return []string{"snowflake"} }
func (driver) Network() bool     { return false } // an HTTPS API: TLS is always on, no SSH tunnel
func (driver) DefaultPort() int  { return 0 }

func (driver) IsBinary(typeName string) bool { return typeName == "BINARY" }
func (driver) IsFloat32(string) bool         { return false }

// sfConfig maps the settings: account, or else host, names the account; a host with a dot is
// a full host name (a private link, a proxy) and is used as given.
func sfConfig(t connection.Target) (*sf.Config, error) {
	c := &sf.Config{
		Account:     t.Account,
		User:        t.User,
		Password:    t.Password,
		Warehouse:   t.Warehouse,
		Role:        t.Role,
		Port:        t.Port,
		Application: "dbcli",
		// Bounds the abort sent when a statement is cancelled, so Ctrl+C returns at once.
		CleanupTimeout: 10 * time.Second,
		LoginTimeout:   t.Timeout,
	}
	if strings.Contains(t.Host, ".") {
		c.Host = t.Host
		if c.Account == "" {
			c.Account, _, _ = strings.Cut(t.Host, ".")
		}
	} else if c.Account == "" {
		c.Account = t.Host
	}
	if c.Account == "" {
		return nil, errors.New("no Snowflake account: set account (or host) to the account identifier, such as myorg-myaccount")
	}
	c.Database, c.Schema, _ = strings.Cut(t.Database, "/")
	return c, nil
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	c, err := sfConfig(t)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(sf.NewConnector(sf.SnowflakeDriver{}, *c)), nil
}

// IsAuthError: 390100 is Snowflake's "Incorrect username or password"; an empty password
// fails in the driver before any request.
func (driver) IsAuthError(err error) bool {
	var e *sf.SnowflakeError
	if !errors.As(err, &e) {
		return false
	}
	return e.Number == 390100 || e.Number == sf.ErrCodeEmptyPasswordCode
}
