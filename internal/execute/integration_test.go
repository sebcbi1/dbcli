//go:build integration

package execute

import (
	"bytes"
	"context"
	"errors"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/schema"
)

const digits = "(select 0 d union all select 1 union all select 2 union all select 3 union all select 4 union all select 5 union all select 6 union all select 7 union all select 8 union all select 9)"

// server is one driver under test, with its slow, big and session-state statements.
type server struct {
	name     string
	s        func(t *testing.T) config.Settings
	sleep    string // runs for a minute and fails when interrupted
	big      string // ten million rows
	set      string // session state that must survive an interrupt
	check    string // returns "kept" while that state is there
	kill     string // ends the session from the pool, given its id; "" if none
	returnOK bool   // supports INSERT ... RETURNING
}

func network(driver string, port int) func(*testing.T) config.Settings {
	return func(*testing.T) config.Settings {
		return config.Settings{Driver: driver, Host: "127.0.0.1", Port: port,
			User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 10}
	}
}

func mysqlBig() string {
	var joins []string
	for i := range 7 {
		joins = append(joins, digits+" t"+string(rune('0'+i)))
	}
	return "select t0.d + 10*t1.d + 100*t2.d + 1000*t3.d + 10000*t4.d + 100000*t5.d + 1000000*t6.d as n from " + strings.Join(joins, " cross join ")
}

var servers = []server{
	{name: "postgres", s: network("postgres", 54399), sleep: "SELECT pg_sleep(60)",
		big: "SELECT generate_series(1, 10000000)", set: "SET application_name = 'kept'",
		check: "SELECT current_setting('application_name')", kill: "SELECT pg_terminate_backend(%s)", returnOK: true},
	{name: "mysql", s: network("mysql", 33099), sleep: "SELECT SLEEP(60) FROM " + digits + " x",
		big: mysqlBig(), set: "SET @v = 'kept'", check: "SELECT @v", kill: "KILL CONNECTION %s"},
	{name: "mariadb", s: network("mysql", 33199), sleep: "SELECT SLEEP(60) FROM " + digits + " x",
		big: mysqlBig(), set: "SET @v = 'kept'", check: "SELECT @v", kill: "KILL CONNECTION %s", returnOK: true},
	{name: "sqlite", s: func(t *testing.T) config.Settings {
		return config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "x.db"), Create: true}
	}, sleep: "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c) SELECT count(*) FROM c",
		big: "WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 10000000) SELECT n FROM c",
		set: "CREATE TEMP TABLE kept AS SELECT 'kept' AS v", check: "SELECT v FROM temp.kept", returnOK: true},
}

func open(t *testing.T, srv server) (*connection.Conn, *Runner, *schema.Cache) {
	t.Helper()
	c, err := connection.Connect(context.Background(), srv.s(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	k := schema.NewCache(c, nil)
	t.Cleanup(k.Close)
	return c, New(c, safety.New(config.Settings{Driver: c.Driver.Name()}, nil), k.Invalidate), k
}

// exec runs one statement and returns its CSV output.
func exec(t *testing.T, r *Runner, sql string, o output.Options) (string, Result, error) {
	t.Helper()
	var b bytes.Buffer
	o.Format = output.FormatCSV
	res, err := r.Run(context.Background(), sqlStmt(sql), &b, o)
	return b.String(), res, err
}

// kept checks the session still answers and still has its state.
func kept(t *testing.T, srv server, r *Runner) {
	t.Helper()
	out, _, err := exec(t, r, srv.check, output.Options{})
	if err != nil || !strings.HasSuffix(out, "kept\n") {
		t.Fatalf("session state: %q, %v", out, err)
	}
}

func TestServers(t *testing.T) {
	for _, srv := range servers {
		t.Run(srv.name, func(t *testing.T) {
			c, r, k := open(t, srv)
			if _, _, err := exec(t, r, srv.set, output.Options{}); err != nil {
				t.Fatal(err)
			}

			t.Run("interrupt", func(t *testing.T) { // Success 2
				go func() { time.Sleep(200 * time.Millisecond); r.Interrupt(context.Background()) }()
				start := time.Now()
				_, _, err := exec(t, r, srv.sleep, output.Options{})
				if d := time.Since(start); !errors.Is(err, ErrInterrupted) || d > 2*time.Second {
					t.Fatalf("Run = %v after %v", err, d)
				}
				kept(t, srv, r)
			})

			t.Run("row limit", func(t *testing.T) { // Success 3
				start := time.Now()
				out, res, err := exec(t, r, srv.big, output.Options{RowLimit: 10})
				if d := time.Since(start); err != nil || !res.Truncated || res.Rows != 10 || d > 2*time.Second {
					t.Fatalf("%+v, %v after %v; %d bytes", res, err, d, len(out))
				}
				kept(t, srv, r)
			})

			t.Run("statements", func(t *testing.T) { // Success 5
				t.Cleanup(func() { c.DB.ExecContext(context.Background(), "DROP TABLE t38") })
				for _, st := range []struct{ sql, out, status string }{
					{"CREATE TABLE t38 (id int PRIMARY KEY, a int)", "", "OK"},
					{"INSERT INTO t38 VALUES (1, 1), (2, 2), (3, 3)", "", "OK, 3 rows affected"},
				} {
					out, res, err := exec(t, r, st.sql, output.Options{})
					if err != nil || out != st.out || res.Status() != st.status {
						t.Errorf("%s: %q %q %v", st.sql, out, res.Status(), err)
					}
				}
				if srv.returnOK {
					if out, res, err := exec(t, r, "INSERT INTO t38 VALUES (4, 4) RETURNING id", output.Options{}); err != nil || out != "id\n4\n" || res.Kind != Rows {
						t.Errorf("RETURNING: %q %v", out, err)
					}
				}
				if srv.name == "postgres" {
					if out, _, err := exec(t, r, "WITH d AS (DELETE FROM t38 WHERE id = 4 RETURNING id) SELECT * FROM d", output.Options{}); err != nil || out != "id\n4\n" {
						t.Errorf("CTE RETURNING: %q %v", out, err)
					}
				}
				if out, _, err := exec(t, r, "INSERT INTO t38 VALUES (1, 1)", output.Options{}); err == nil || out != "" {
					t.Errorf("duplicate key: %q %v", out, err)
				}
				if out, _, err := exec(t, r, "SELECT nope FROM t38", output.Options{}); err == nil || out != "" {
					t.Errorf("bad column: %q %v", out, err)
				}
			})

			t.Run("schema", func(t *testing.T) { // the schema spec's DDL test, through Run
				if err := k.Refresh(context.Background()); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { c.DB.ExecContext(context.Background(), "DROP TABLE t38_fresh") })
				if _, _, err := exec(t, r, "CREATE TABLE t38_fresh (a int)", output.Options{}); err != nil {
					t.Fatal(err)
				}
				if err := k.Kick(context.Background()); err != nil {
					t.Fatal(err)
				}
				for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if s := k.Snapshot(); s != nil {
						if _, ok := s.Lookup("t38_fresh"); ok {
							break
						}
					}
					if time.Now().After(deadline) {
						t.Fatal("t38_fresh is not in the snapshot after Run and Kick")
					}
				}
			})

			if srv.kill == "" {
				return
			}
			t.Run("late interrupt", func(t *testing.T) {
				var wg sync.WaitGroup
				for range 200 {
					wg.Go(func() {
						time.Sleep(time.Duration(rand.IntN(2000)) * time.Microsecond)
						r.Interrupt(context.Background())
					})
					if _, _, err := exec(t, r, "SELECT 1", output.Options{}); err != nil && !errors.Is(err, ErrInterrupted) {
						t.Fatalf("Run = %v", err)
					}
				}
				wg.Wait()
				if _, _, err := exec(t, r, "SELECT 1", output.Options{}); err != nil {
					t.Fatalf("SELECT 1 after the loop: %v", err)
				}
				kept(t, srv, r)
			})

			t.Run("lost connection", func(t *testing.T) { // spike 2
				if _, err := c.DB.ExecContext(context.Background(), strings.Replace(srv.kill, "%s", c.SessionID, 1)); err != nil {
					t.Fatal(err)
				}
				time.Sleep(100 * time.Millisecond)
				_, _, err := exec(t, r, "SELECT 1", output.Options{})
				if !errors.Is(err, ErrConnLost) {
					t.Fatalf("after the kill: %v (%T)", err, errors.Unwrap(err))
				}
				if _, _, err := exec(t, r, "SELECT 1", output.Options{}); !errors.Is(err, ErrConnLost) {
					t.Errorf("second call: %v", err)
				}
			})
		})
	}
}

// SQLite runs statements lazily: a CREATE and a PRAGMA sent through Query must still run.
func TestSQLiteLazy(t *testing.T) {
	_, r, _ := open(t, servers[3])
	for _, sql := range []string{"CREATE TABLE lazy (a int)", "PRAGMA user_version = 3"} {
		if _, _, err := exec(t, r, sql, output.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if out, _, err := exec(t, r, "SELECT count(*) AS n FROM lazy", output.Options{}); err != nil || out != "n\n0\n" {
		t.Errorf("lazy table: %q %v", out, err)
	}
	if out, _, err := exec(t, r, "PRAGMA user_version", output.Options{}); err != nil || out != "user_version\n3\n" {
		t.Errorf("user_version: %q %v", out, err)
	}
}
