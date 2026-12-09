//go:build integration

package schema

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
)

var myServers = []struct {
	name, golden string
	port         int
}{{"mysql8.0", "mysql", 33080}, {"mysql-latest", "mysql", 33099}, {"mariadb10.11", "mariadb", 33110}, {"mariadb-latest", "mariadb", 33199}}

// myConnect connects as root, which may create the test databases; db "" selects none.
func myConnect(t *testing.T, port int, db string) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), config.Settings{Driver: "mysql", Host: "127.0.0.1", Port: port,
		User: "root", Password: "dbcli-test-pw", Database: db, ConnectTimeout: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func myExec(t *testing.T, c *connection.Conn, stmts ...string) {
	t.Helper()
	for _, st := range stmts {
		if _, err := c.Session.ExecContext(context.Background(), st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

// kickAndSettle reloads after a session-state change, as execute and repl will.
func kickAndSettle(t *testing.T, k *Cache) *Snapshot {
	t.Helper()
	k.Invalidate()
	if err := k.Kick(context.Background()); err != nil {
		t.Fatal(err)
	}
	settle(k)
	return k.Snapshot()
}

// TestMySQLCatalog is Success 1 and 4 on each server.
func TestMySQLCatalog(t *testing.T) {
	for _, srv := range myServers {
		t.Run(srv.name, func(t *testing.T) {
			c := myConnect(t, srv.port, "")
			myExec(t, c, "DROP DATABASE IF EXISTS dbcli_shop", "DROP DATABASE IF EXISTS dbcli_other",
				"CREATE DATABASE dbcli_shop", "CREATE DATABASE dbcli_other",
				"CREATE TABLE dbcli_other.only_other (a int)")

			k, s := load(t, c)
			if len(s.Relations()) != 0 || len(s.SearchPath) != 0 {
				t.Errorf("no database: %v, %v", s.SearchPath, s.Relations())
			}

			myExec(t, c, "USE dbcli_shop")
			execFile(t, c.Session, "mysql.sql")
			s = kickAndSettle(t, k)
			golden(t, srv.golden, dump(s))

			myExec(t, c, "USE dbcli_other")
			s = kickAndSettle(t, k)
			if _, ok := s.Lookup("only_other"); !ok || len(s.Relations()) != 1 {
				t.Errorf("after USE dbcli_other: %v", s.Relations())
			}

			dbs, err := ListDatabases(context.Background(), c)
			if err != nil || !contains(dbs, "dbcli_shop") || !contains(dbs, "dbcli_other") {
				t.Errorf("ListDatabases = %v, %v", dbs, err)
			}
		})
	}
}

// stallCatalog makes the scope read sleep on the real session.
type stallCatalog struct{ mysqlCatalog }

func (stallCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	return mysqlCatalog{}.scope(ctx, sleepy{s})
}

type sleepy struct{ queryer }

func (q sleepy) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return q.queryer.QueryContext(ctx, "SELECT DATABASE() FROM (SELECT SLEEP(30)) s", args...)
}

// TestMySQLStalledScopeRead: the timer stops a stalled scope read through Conn.Interrupt
// (KILL QUERY), and the session still answers.
func TestMySQLStalledScopeRead(t *testing.T) {
	defer func(d time.Duration) { scopeLimit = d }(scopeLimit)
	scopeLimit = 300 * time.Millisecond
	c := myConnect(t, 33099, "dbcli")
	k := newCache(stallCatalog{}, c.Session,
		func(ctx context.Context) (poolConn, error) { return c.DB.Conn(ctx) }, c.Interrupt, nil)
	defer k.Close()
	start := time.Now()
	k.Kick(context.Background()) // an interrupted SLEEP returns 1, so the read may still succeed
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("scope read took %v", d)
	}
	settle(k)
	var one int
	if err := c.Session.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("session after the interrupt: %v", err)
	}
}

// TestMySQLThousandTables records the load time of 1,000 tables (not a gate).
func TestMySQLThousandTables(t *testing.T) {
	slow(t)
	c := myConnect(t, 33099, "")
	myExec(t, c, "DROP DATABASE IF EXISTS dbcli_many", "CREATE DATABASE dbcli_many", "USE dbcli_many")
	t.Cleanup(func() { c.DB.ExecContext(context.Background(), "DROP DATABASE dbcli_many") })
	for i := 1; i <= 1000; i++ {
		myExec(t, c, fmt.Sprintf("CREATE TABLE t%d (id int PRIMARY KEY, name text, ref int, FOREIGN KEY (ref) REFERENCES t%d (id))", i, i))
	}
	start := time.Now()
	_, s := load(t, c)
	if n := len(s.Relations()); n != 1000 {
		t.Fatalf("loaded %d tables", n)
	}
	t.Logf("1,000 tables loaded in %v", time.Since(start))
}
