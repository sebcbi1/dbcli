// Package cassandra registers the "cassandra" driver: Apache Cassandra (and CQL-compatible
// servers) through gocql, behind a small database/sql adapter (sqlconn.go).
package cassandra

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"strconv"
	"strings"

	gocql "github.com/apache/cassandra-gocql-driver/v2"

	"github.com/sebcbi1/dbcli/internal/connection"
)

func init() { connection.Register(driver{}) }

type driver struct{}

func (driver) Name() string      { return "cassandra" }
func (driver) Schemes() []string { return []string{"cassandra"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 9042 }

func (driver) IsBinary(typeName string) bool { return typeName == "BLOB" }
func (driver) IsFloat32(string) bool         { return false } // a float arrives as float32

func cluster(t connection.Target) *gocql.ClusterConfig {
	c := gocql.NewCluster(net.JoinHostPort(t.Host, strconv.Itoa(t.Port)))
	c.Keyspace = t.Database
	c.ConnectTimeout = t.Timeout
	c.Timeout = 0 // no client limit on a statement: the server's own timeouts apply, and Ctrl+C cancels
	// Only the given address: through an SSH tunnel or a port mapping, the node addresses
	// in system.peers cannot be reached.
	c.DisableInitialHostLookup = true
	c.NumConns = 1
	if t.User != "" || t.Password != "" {
		c.Authenticator = gocql.PasswordAuthenticator{Username: t.User, Password: t.Password}
	}
	if t.TLS != nil {
		c.SslOpts = &gocql.SslOptions{Config: t.TLS}
	}
	return c
}

func (driver) Open(_ context.Context, t connection.Target) (*sql.DB, error) {
	return sql.OpenDB(&connector{cluster: cluster(t)}), nil
}

// IsAuthError: 0x0100 is the protocol's "bad credentials". Session creation flattens the
// error with %v, so the server's message and gocql's own "authentication required" are
// matched as text.
func (driver) IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	var e gocql.RequestError
	if errors.As(err, &e) {
		return e.Code() == gocql.ErrCodeCredentials
	}
	msg := err.Error()
	return strings.Contains(msg, "password are incorrect") || strings.Contains(msg, "authentication required (using")
}
