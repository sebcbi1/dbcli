//go:build integration

package meta

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/bigquery"
	_ "github.com/sebcbi1/dbcli/internal/driver/cassandra"
	_ "github.com/sebcbi1/dbcli/internal/driver/clickhouse"
	_ "github.com/sebcbi1/dbcli/internal/driver/mssql"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/oracle"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/snowflake"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
	_ "github.com/sebcbi1/dbcli/internal/driver/vertica"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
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
		if strings.TrimSpace(st) == "" {
			continue
		}
		if _, err := c.Session.ExecContext(context.Background(), st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

// counting wraps a real cache to count Refresh calls.
type counting struct {
	*schema.Cache
	n atomic.Int32
}

func (c *counting) Refresh(ctx context.Context) error { c.n.Add(1); return c.Cache.Refresh(ctx) }

// backend is what repl builds per connection: a cache and a handler over it.
func backend(t *testing.T, c *connection.Conn) (*counting, *Handler) {
	k := &counting{Cache: schema.NewCache(c, func(error) {})}
	t.Cleanup(k.Close)
	return k, New(Deps{Driver: c.Driver.Name(), Cache: k, Databases: func(ctx context.Context) ([]string, error) { return schema.ListDatabases(ctx, c) },
		Objects: func(ctx context.Context, kind, schemaPat, pattern string, plus bool) (schema.Listing, error) {
			return schema.Objects(ctx, c, kind, schemaPat, pattern, plus)
		},
		Definition: func(ctx context.Context, schemaName, name string) ([]string, error) {
			return schema.Definitions(ctx, c, schemaName, name)
		}})
}

type server struct {
	name   string
	admin  config.Settings                               // a connection to create the test databases from
	fresh  func(t *testing.T, db string) config.Settings // drops and creates db, returns its settings
	kill   string                                        // query for the session's id; "" = close the session (SQLite)
	killBy string                                        // format for the kill statement, run from a second connection
	txn    bool                                          // DDL is transactional
}

func servers() []server {
	pg := config.Settings{Driver: "postgres", Host: "127.0.0.1", Port: 54399, User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli"}
	my := config.Settings{Driver: "mysql", Host: "127.0.0.1", Port: 33099, User: "root", Password: "dbcli-test-pw"}
	return []server{
		{name: "postgres", admin: pg, kill: "SELECT pg_backend_pid()", killBy: "SELECT pg_terminate_backend(%s)", txn: true,
			fresh: func(t *testing.T, db string) config.Settings {
				exec(t, connect(t, pg), "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)", "CREATE DATABASE "+db)
				s := pg
				s.Database = db
				return s
			}},
		{name: "mysql", admin: my, kill: "SELECT CONNECTION_ID()", killBy: "KILL %s",
			fresh: func(t *testing.T, db string) config.Settings {
				exec(t, connect(t, my), "DROP DATABASE IF EXISTS "+db, "CREATE DATABASE "+db)
				s := my
				s.Database = db
				return s
			}},
		{name: "sqlite", txn: true,
			fresh: func(t *testing.T, db string) config.Settings {
				return config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), db+".db"), Create: true}
			}},
	}
}

// line runs one meta line interactively with csv output and returns the text and notice.
func line(t *testing.T, h *Handler, s *repl.Session, l string) (string, string) {
	t.Helper()
	var b bytes.Buffer
	res, ok, err := h.Run(context.Background(), l, s, &b)
	if !ok || err != nil {
		t.Fatalf("%s: handled %v, %v", l, ok, err)
	}
	return b.String(), res.Notice
}

func TestDrivers(t *testing.T) {
	for _, srv := range servers() {
		t.Run(srv.name, func(t *testing.T) {
			st := srv.fresh(t, "dbcli_meta")
			c := connect(t, st)
			fixture, err := os.ReadFile(filepath.Join("..", "schema", "testdata", srv.name+".sql"))
			if err != nil {
				t.Fatal(err)
			}
			exec(t, c, strings.Split(string(fixture), ";\n")...)
			k, h := backend(t, c)
			s := &repl.Session{Settings: st, Output: output.Options{Format: output.FormatCSV}, OutFile: "x"}

			// Success 1 and 5: \dt lists tables only; a table created a moment ago shows at once.
			out, _ := line(t, h, s, `\dt`)
			if !strings.Contains(out, ",parent,table") || !strings.Contains(out, ",child,table") || strings.Contains(out, ",v,") {
				t.Errorf(`\dt: %q`, out)
			}
			if out, _ := line(t, h, s, `\dt pa*`); strings.Count(out, "\n") != 2 || !strings.Contains(out, ",parent,") {
				t.Errorf(`\dt pa*: %q`, out)
			}
			exec(t, c, "CREATE TABLE t2 (a integer)")
			if out, _ := line(t, h, s, `\d t2`); !strings.Contains(out, "a,") {
				t.Errorf(`\d t2 right after CREATE: %q`, out)
			}

			// Success 2: \d child and \d parent, per-driver goldens in the table format.
			for _, rel := range []string{"child", "parent"} {
				var b bytes.Buffer
				if _, _, _, err := h.Batch(st, output.Options{Format: output.FormatTable}, &b)(context.Background(), `\d `+rel, &b); err != nil {
					t.Fatal(err)
				}
				golden(t, filepath.Join("testdata", srv.name+"_"+rel+".golden"), b.String())
			}

			// \l lists the current database.
			if out, _ := line(t, h, s, `\l`); !strings.Contains(out, "dbcli_meta,*") && !strings.Contains(out, "main,"+st.Database) {
				t.Errorf(`\l: %q`, out)
			}

			// Success 14: the on-demand listings are PostgreSQL's; the others say so through the real wiring.
			for _, w := range []string{`\ds`, `\ds+`, `\dt+`, `\dv+`, `\dm+`} {
				var objBuf bytes.Buffer
				_, _, err = h.Run(context.Background(), w, s, &objBuf)
				if srv.name == "postgres" {
					if err != nil {
						t.Errorf("%s: %v", w, err)
					}
				} else if err == nil || err.Error() != "not available for driver "+srv.name {
					t.Errorf("%s on %s: %v", w, srv.name, err)
				}
			}

			// \d+ <name> prints the DDL of a table on all three servers, as one csv column, and runs no SQL the user typed.
			if out, _ := line(t, h, s, `\d+ child`); !strings.HasPrefix(out, "ddl\n") || !strings.Contains(strings.ToUpper(out), "CREATE TABLE") || !strings.Contains(out, "child") {
				t.Errorf(`\d+ child: %q`, out)
			}
			var ddl bytes.Buffer
			if _, _, _, err := h.Batch(st, output.Options{Format: output.FormatTable}, &ddl)(context.Background(), `\d+ child`, &ddl); err != nil || !strings.Contains(ddl.String(), "\nDDL:\n") {
				t.Errorf(`\d+ child in a table: %q, %v`, ddl.String(), err)
			}

			if srv.name == "postgres" { // \d and \d+ list the same objects, those on the search path, sequences included
				exec(t, c, "CREATE SEQUENCE dbcli_seq", "CREATE SCHEMA dbcli_off", "CREATE SEQUENCE dbcli_off.hidden_seq", "CREATE TABLE dbcli_off.hidden_t (a int)")
				all, _ := line(t, h, s, `\d`)
				plus, _ := line(t, h, s, `\d+`)
				if !strings.Contains(all, ",dbcli_seq,sequence") || strings.Contains(all, "hidden") || strings.Contains(plus, "hidden") {
					t.Errorf(`\d: %q`, all)
				}
				keys := func(out string) []string { // Schema,Name,Type of each row
					var k []string
					for _, l := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
						f := strings.Split(l, ",")
						k = append(k, strings.Join(f[:3], ","))
					}
					slices.Sort(k)
					return k
				}
				if !slices.Equal(keys(all), keys(plus)) {
					t.Errorf("\\d has %q, \\d+ has %q", keys(all), keys(plus))
				}
			}

			// Batch prints the same \dt as the interactive handler.
			var b bytes.Buffer
			if _, _, _, err := h.Batch(st, s.RenderOptions(), &bytes.Buffer{})(context.Background(), `\dt`, &b); err != nil {
				t.Fatal(err)
			}
			if inter, _ := line(t, h, s, `\dt`); b.String() != inter {
				t.Errorf("batch %q != interactive %q", b.String(), inter)
			}

			// Success 4: inside a transaction there is no refresh and a new table is not listed.
			if srv.txn {
				exec(t, c, "BEGIN", "CREATE TABLE tx_only (a integer)")
				s.InTxn = true
				before := k.n.Load()
				out, notice := line(t, h, s, `\dt`)
				if k.n.Load() != before || strings.Contains(out, "tx_only") || notice != txnNotice {
					t.Errorf("in txn: %d refreshes, %q, %q", k.n.Load()-before, out, notice)
				}
				if srv.name == "postgres" { // a failed transaction is still a transaction
					if _, err := c.Session.ExecContext(context.Background(), "SELECT 1/0"); err == nil {
						t.Fatal("no error")
					}
					if _, notice := line(t, h, s, `\d`); k.n.Load() != before || notice != txnNotice {
						t.Errorf("failed txn: notice %q", notice)
					}
					exec(t, c, "ROLLBACK", "BEGIN", "CREATE TABLE tx_only (a integer)")
				}
				exec(t, c, "COMMIT")
				s.InTxn = false
				if out, _ := line(t, h, s, `\dt`); !strings.Contains(out, "tx_only") {
					t.Errorf("after COMMIT: %q", out)
				}
			}

			// Success 3: \c to another database.
			st2 := srv.fresh(t, "dbcli_meta2")
			exec(t, connect(t, st2), "CREATE TABLE only_in_two (a integer)")
			arg := "dbcli_meta2"
			if srv.name == "sqlite" {
				arg = `"` + st2.Database + `"`
			}
			res, _, err := h.Run(context.Background(), `\c `+arg, s, &b)
			if err != nil {
				t.Fatal(err)
			}
			c2 := connect(t, res.Reconnect(st))
			_, h2 := backend(t, c2)
			if out, _ := line(t, h2, s, `\dt`); !strings.Contains(out, "only_in_two") || strings.Contains(out, "parent") {
				t.Errorf(`\dt after \c: %q`, out)
			}

			// Success 3: \c after the backend was killed.
			if srv.kill == "" {
				c2.Session.Close() // SQLite has no server to kill
			} else {
				var id string
				if err := c2.Session.QueryRowContext(context.Background(), srv.kill).Scan(&id); err != nil {
					t.Fatal(err)
				}
				exec(t, connect(t, srv.admin), fmt.Sprintf(srv.killBy, id))
			}
			if _, err := c2.Session.ExecContext(context.Background(), "SELECT 1"); err == nil {
				t.Fatal("the killed session still works")
			}
			res, _, err = h2.Run(context.Background(), `\c`, s, &b)
			if err != nil {
				t.Fatal(err)
			}
			c3 := connect(t, res.Reconnect(c2Settings(st, st2)))
			if _, err := c3.Session.ExecContext(context.Background(), "SELECT 1"); err != nil {
				t.Errorf("after \\c: %v", err)
			}
		})
	}
}

// c2Settings is the live settings after the first \c: the second database.
func c2Settings(st, st2 config.Settings) config.Settings {
	st.Database = st2.Database
	return st
}
