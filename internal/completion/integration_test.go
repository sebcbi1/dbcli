//go:build integration

package completion

import (
	"context"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	s.ConnectTimeout = 10
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func exec(t *testing.T, c *connection.Conn, stmts ...string) {
	t.Helper()
	for _, st := range stmts {
		if _, err := c.Session.ExecContext(context.Background(), st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

var fixtureDDL = []string{
	"CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, total numeric(10,2))",
	"CREATE TABLE customers (id integer PRIMARY KEY, name varchar(40))",
}

// Success 1: the Objective's example on a real catalog of each driver.
func TestObjective(t *testing.T) {
	for _, tc := range []struct {
		name string
		d    sqllex.Dialect
		open func(t *testing.T) *connection.Conn
	}{
		{"postgres", sqllex.Postgres, func(t *testing.T) *connection.Conn {
			s := config.Settings{Driver: "postgres", Host: "127.0.0.1", Port: 54399, User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli"}
			exec(t, connect(t, s), "DROP DATABASE IF EXISTS dbcli_completion WITH (FORCE)", "CREATE DATABASE dbcli_completion")
			s.Database = "dbcli_completion"
			return connect(t, s)
		}},
		{"mysql", sqllex.MySQL, func(t *testing.T) *connection.Conn {
			s := config.Settings{Driver: "mysql", Host: "127.0.0.1", Port: 33099, User: "root", Password: "dbcli-test-pw"}
			exec(t, connect(t, s), "DROP DATABASE IF EXISTS dbcli_completion", "CREATE DATABASE dbcli_completion")
			s.Database = "dbcli_completion"
			return connect(t, s)
		}},
		{"sqlite", sqllex.SQLite, func(t *testing.T) *connection.Conn {
			return connect(t, config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "c.db"), Create: true})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.open(t)
			exec(t, c, fixtureDDL...)
			k := schema.NewCache(c, func(err error) { t.Errorf("onErr: %v", err) })
			t.Cleanup(k.Close)
			if err := k.Refresh(context.Background()); err != nil {
				t.Fatal(err)
			}
			comp := New(Options{Dialect: tc.d, Snapshot: k.Snapshot})
			for in, want := range map[string][]string{
				"select o.| from orders o":                       {"customer_id", "id", "total"},
				"select * from cu|":                              {"customers"},
				"select * from orders o join customers c on c.|": {"id", "name"},
				"selct|": nil,
				"select i| from orders o join customers c on true": {"c.id", "o.id", "customer_id"},
			} {
				var got []string
				for _, it := range complete(t, comp, in).Items {
					if it.Detail != "keyword" {
						got = append(got, unquote(it.Text))
					}
				}
				if !slices.Equal(got, want) {
					t.Errorf("%q: got %q, want %q", in, got, want)
				}
			}
		})
	}
}
