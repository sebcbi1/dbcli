// Package connection turns config.Settings into an authenticated database
// session, through a registry of drivers, with TLS and an optional SSH tunnel.
package connection

import (
	"context"
	"crypto/tls"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
)

// Driver is implemented by each database package and registered from init.
type Driver interface {
	Name() string      // "postgres"
	Schemes() []string // URL schemes: "postgres", "postgresql"
	Network() bool     // false for file databases
	DefaultPort() int  // 0 if none
	// Open returns a *sql.DB without pinging; Connect pings.
	Open(ctx context.Context, t Target) (*sql.DB, error)
	IsAuthError(err error) bool // wrong or missing password
}

// Target is what a driver opens: the settings with host and port already
// rewritten when tunnelled.
type Target struct {
	config.Settings
	TLS     *tls.Config // nil when ssl_mode is unset, disable, allow or prefer
	Timeout time.Duration
}

// SessionDriver is implemented by drivers where cancelling a statement's
// context would close the session (MySQL, PostgreSQL).
type SessionDriver interface {
	// InitSession runs once on the pinned session and returns an id for Interrupt.
	InitSession(ctx context.Context, s *sql.Conn, t Target) (sessionID string, err error)
	// Interrupt stops the statement running on that session, from the pool.
	Interrupt(ctx context.Context, db *sql.DB, sessionID string) error
}

// ConnLostReporter is implemented by drivers whose library reports a session the server
// ended with its own error rather than driver.ErrBadConn (spike 2 of SPEC-execute.md).
type ConnLostReporter interface {
	IsConnLost(err error) bool
}

// ValueConverter is implemented by a driver that also implements ValueHints and scans
// values output cannot show (a library's own types, a GUID as raw bytes): ConvertValue
// returns a string, []byte, number, bool or time.Time. v is never nil.
type ValueConverter interface {
	ConvertValue(typeName string, v any) any
}

// NoPassword is implemented by a driver that never uses a password (BigQuery's credentials
// come from the environment): an auth error is reported without asking for one.
type NoPassword interface{ NoPassword() }

// ValueHints tells output how to render a column by its DatabaseTypeName.
type ValueHints interface {
	IsBinary(typeName string) bool
	IsFloat32(typeName string) bool
}

var (
	regMu   sync.RWMutex
	drivers = map[string]Driver{}
)

// Register adds a driver. A duplicate name panics.
func Register(d Driver) {
	regMu.Lock()
	defer regMu.Unlock()
	if _, dup := drivers[d.Name()]; dup {
		panic("connection: driver registered twice: " + d.Name())
	}
	drivers[d.Name()] = d
}

// Lookup finds a driver by name or URL scheme.
func Lookup(nameOrScheme string) (Driver, error) {
	regMu.RLock()
	defer regMu.RUnlock()
	if d, ok := drivers[nameOrScheme]; ok {
		return d, nil
	}
	for _, d := range drivers {
		for _, s := range d.Schemes() {
			if s == nameOrScheme {
				return d, nil
			}
		}
	}
	return nil, fmt.Errorf("unknown driver %q (available: %s)", nameOrScheme, strings.Join(names(), ", "))
}

// Names lists the registered drivers, sorted.
func Names() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	return names()
}

func names() []string {
	out := make([]string, 0, len(drivers))
	for n := range drivers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
