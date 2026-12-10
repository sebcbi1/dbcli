// Package mssql registers the "mssql" driver: Microsoft SQL Server and Azure
// SQL through go-mssqldb and database/sql.
package mssql

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"strconv"

	mssql "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "mssql" }
func (driver) Schemes() []string { return []string{"mssql", "sqlserver"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 1433 }

func (driver) IsBinary(typeName string) bool {
	return typeName == "VARBINARY" || typeName == "BINARY" || typeName == "IMAGE"
}
func (driver) IsFloat32(typeName string) bool { return typeName == "REAL" }

// buildConfig parses a DSN without the password, so msdsn fills its defaults, then sets
// the password and TLS on the result: the password never enters a string.
func buildConfig(t connection.Target) (msdsn.Config, error) {
	q := url.Values{}
	q.Set("app name", "dbcli")
	q.Set("dial timeout", strconv.Itoa(int(t.Timeout.Seconds())))
	if t.Database != "" {
		q.Set("database", t.Database)
	}
	switch {
	case t.TLS != nil: // require, verify-ca, verify-full: TLS from t.TLS, set below
		q.Set("encrypt", "true")
	case t.SSLMode == "disable":
		q.Set("encrypt", "disable")
	default: // unset, allow, prefer: TLS for the login only (or all, if the server requires it), unverified
		q.Set("encrypt", "false")
		q.Set("trustservercertificate", "true")
	}
	u := url.URL{Scheme: "sqlserver", Host: net.JoinHostPort(t.Host, strconv.Itoa(t.Port)), RawQuery: q.Encode()}
	if t.User != "" {
		u.User = url.User(t.User)
	}
	cfg, err := msdsn.Parse(u.String())
	if err != nil {
		return cfg, err
	}
	cfg.Password = t.Password
	if t.TLS != nil {
		cfg.TLSConfig = t.TLS
	}
	return cfg, nil
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	cfg, err := buildConfig(t)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(mssql.NewConnectorConfig(cfg)), nil
}

// IsAuthError: 18456 is "Login failed for user".
func (driver) IsAuthError(err error) bool {
	var e mssql.Error
	return errors.As(err, &e) && e.Number == 18456
}

// IsConnLost: severity 20 and above ends the session.
func (driver) IsConnLost(err error) bool {
	var e mssql.Error
	return errors.As(err, &e) && e.Class >= 20
}

// ConvertValue shows a UNIQUEIDENTIFIER, which arrives in SQL Server's byte order, as its GUID text.
func (driver) ConvertValue(typeName string, v any) any {
	if b, ok := v.([]byte); ok && typeName == "UNIQUEIDENTIFIER" {
		var u mssql.UniqueIdentifier
		if u.Scan(b) == nil {
			return u.String()
		}
	}
	return v
}
