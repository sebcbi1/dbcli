// Package vertica registers the "vertica" driver: OpenText Vertica through vertica-sql-go
// and database/sql.
//
// Not tested against a server: no Vertica image can be pulled for the tests. Unit tests
// cover the DSN and the TLS mapping.
package vertica

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	vertigo "github.com/vertica/vertica-sql-go"
	"github.com/vertica/vertica-sql-go/logger"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() {
	connection.Register(driver{})
	// The library logs to stdout, which holds the results, and its Fatal level exits.
	logger.SetLogLevel(logger.NONE)
}

type driver struct{}

func (driver) Name() string      { return "vertica" }
func (driver) Schemes() []string { return []string{"vertica"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 5433 }

func (driver) IsBinary(typeName string) bool {
	return typeName == "BINARY" || typeName == "VARBINARY" || typeName == "LONG VARBINARY"
}
func (driver) IsFloat32(string) bool { return false } // FLOAT is 64-bit

var tlsNames atomic.Int64

// dsn builds the library's URL. The library takes only a DSN string, so the password is in
// it; the string is never printed.
func dsn(t connection.Target) (string, error) {
	q := url.Values{}
	switch {
	case t.TLS != nil:
		// Verification as ssl_mode asks, with the CA and client keys: a registered config.
		name := fmt.Sprintf("dbcli-%d", tlsNames.Add(1))
		if err := vertigo.RegisterTLSConfig(name, t.TLS); err != nil {
			return "", err
		}
		q.Set("tlsmode", name)
	case t.SSLMode == "prefer" || t.SSLMode == "allow":
		q.Set("tlsmode", "prefer")
	default:
		q.Set("tlsmode", "none")
	}
	u := url.URL{
		Scheme:   "vertica",
		User:     url.UserPassword(t.User, t.Password),
		Host:     net.JoinHostPort(t.Host, strconv.Itoa(t.Port)),
		Path:     "/" + t.Database,
		RawQuery: q.Encode(),
	}
	return u.String(), nil
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	d, err := dsn(t)
	if err != nil {
		return nil, err
	}
	// shortcut: the library dials without a timeout, so connect_timeout bounds only the
	// ping; a host that drops packets waits for the system's TCP timeout.
	return sql.Open("vertica", d)
}

// IsAuthError: SQLSTATE class 28 is "invalid authorization specification".
func (driver) IsAuthError(err error) bool {
	var e *vertigo.VError
	return errors.As(err, &e) && strings.HasPrefix(e.SQLState, "28")
}
