//go:build integration

package postgres

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/testutil/sshd"
)

// Ports from testdata/compose.yml.
var servers = []struct {
	name string
	port int
}{{"pg14", 54314}, {"latest", 54399}}

const tlsPort = 54398

func settings(port int) config.Settings {
	return config.Settings{
		Driver: "postgres", Host: "127.0.0.1", Port: port,
		User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 10,
	}
}

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func sqlstate(err error) string {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		return pe.Code
	}
	return ""
}

func eachServer(t *testing.T, f func(t *testing.T, port int)) {
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) { f(t, s.port) })
	}
}

func TestConnect(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		c := connect(t, settings(port))
		ctx := context.Background()
		var v, app string
		if err := c.Session.QueryRowContext(ctx, "select version()").Scan(&v); err != nil {
			t.Fatal(err)
		}
		if err := c.Session.QueryRowContext(ctx, "select application_name from pg_stat_activity where pid = pg_backend_pid()").Scan(&app); err != nil || app != "dbcli" {
			t.Fatalf("application_name = %q, %v", app, err)
		}
		t.Logf("%s, session %s", v, c.SessionID)
	})
}

func TestAuthErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no ~/.pgpass
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "none"))
	eachServer(t, func(t *testing.T, port int) {
		for _, pw := range []string{"wrong", ""} {
			s := settings(port)
			s.Password = pw
			db, err := driver{}.Open(context.Background(), connection.Target{Settings: s, Timeout: 5 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			err = db.PingContext(context.Background())
			db.Close()
			if !(driver{}).IsAuthError(err) {
				t.Fatalf("password %q: IsAuthError false for %T %v", pw, err, err)
			}
			t.Logf("password %q: SQLSTATE %s", pw, sqlstate(err))
		}
	})
}

func TestReadOnly(t *testing.T) {
	eachServer(t, func(t *testing.T, port int) {
		ctx := context.Background()
		rw := connect(t, settings(port))
		if _, err := rw.Session.ExecContext(ctx, "create table if not exists ro_t (a int)"); err != nil {
			t.Fatal(err)
		}
		s := settings(port)
		s.ReadOnly = true
		ro := connect(t, s)
		if _, err := ro.Session.ExecContext(ctx, "select 1"); err != nil {
			t.Fatal(err)
		}
		_, err := ro.Session.ExecContext(ctx, "insert into ro_t values (1)")
		if sqlstate(err) != "25006" {
			t.Fatalf("insert under read-only: %v", err)
		}
		// Recorded: the user can lift it, which is why safety also checks statements.
		if _, err := ro.Session.ExecContext(ctx, "set default_transaction_read_only = off"); err != nil {
			t.Fatal(err)
		}
		if _, err := ro.Session.ExecContext(ctx, "insert into ro_t values (1)"); err != nil {
			t.Fatalf("insert after lifting read-only: %v", err)
		}
	})
}

func TestTLS(t *testing.T) {
	ca, _ := filepath.Abs("../../../testdata/certs/pg/ca.pem")
	otherCA, _ := filepath.Abs("../../../testdata/certs/my/ca.pem")
	for _, c := range []struct {
		host, mode, ca string
		ok             bool
	}{
		{"127.0.0.1", "require", "", true},
		{"127.0.0.1", "verify-ca", ca, true},
		{"localhost", "verify-full", ca, true},
		{"127.0.0.1", "verify-full", ca, false}, // the cert names only localhost
		{"127.0.0.1", "verify-ca", otherCA, false},
		{"127.0.0.1", "disable", "", false}, // the server accepts only TLS
	} {
		t.Run(c.mode+"/"+c.host+"/"+filepath.Base(filepath.Dir(c.ca)), func(t *testing.T) {
			s := settings(tlsPort)
			s.Host, s.SSLMode, s.SSLCA = c.host, c.mode, c.ca
			conn, err := connection.Connect(context.Background(), s, nil)
			if err == nil {
				conn.Close()
			}
			if (err == nil) != c.ok {
				t.Fatalf("err = %v, want ok=%v", err, c.ok)
			}
		})
	}
	t.Run("prefer falls back to plaintext", func(t *testing.T) {
		s := settings(servers[1].port)
		s.SSLMode = "prefer"
		connect(t, s)
	})
}

func TestInterruptKeepsSession(t *testing.T) {
	sshPort, key := sshd.Start(t)
	direct := settings(servers[1].port)
	tunnelled := direct
	tunnelled.SSHHost, tunnelled.SSHPort, tunnelled.SSHUser, tunnelled.SSHKey = "127.0.0.1", sshPort, "tester", key
	for name, s := range map[string]config.Settings{"direct": direct, "ssh": tunnelled} {
		t.Run(name, func(t *testing.T) {
			c := connect(t, s)
			ctx := context.Background()
			if _, err := c.Session.ExecContext(ctx, "set work_mem = '7MB'"); err != nil {
				t.Fatal(err)
			}
			stmtCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			go func() {
				time.Sleep(200 * time.Millisecond)
				if err := c.Interrupt(ctx, cancel); err != nil {
					t.Errorf("Interrupt: %v", err)
				}
			}()
			start := time.Now()
			_, err := c.Session.ExecContext(stmtCtx, "select pg_sleep(30)")
			if sqlstate(err) != "57014" || time.Since(start) > 2*time.Second {
				t.Fatalf("after %v: %v", time.Since(start), err)
			}
			var pid, workMem string
			if err := c.Session.QueryRowContext(ctx, "select pg_backend_pid()::text, current_setting('work_mem')").Scan(&pid, &workMem); err != nil {
				t.Fatal(err)
			}
			if pid != c.SessionID || workMem != "7MB" {
				t.Fatalf("pid %s (was %s), work_mem %s", pid, c.SessionID, workMem)
			}
		})
	}
}

// Pins why the driver is a SessionDriver: cancelling the statement context
// closes the connection. If pgx changes its default handler, this fails.
func TestCancelContextKillsSession(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := c.Session.ExecContext(ctx, "select pg_sleep(30)"); err == nil {
		t.Fatal("sleep not cancelled")
	}
	_, err := c.Session.ExecContext(context.Background(), "select 1")
	if !errors.Is(err, sqldriver.ErrBadConn) {
		t.Fatalf("next call: %v, want driver.ErrBadConn (has pgx changed its context handler?)", err)
	}
}

func TestDDLThenSelectStar(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	ctx := context.Background()
	for _, q := range []string{"create temp table ddl_t (a int)", "insert into ddl_t values (1)"} {
		if _, err := c.Session.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	cols := func() []string {
		rows, err := c.Session.QueryContext(ctx, "select * from ddl_t")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cs, _ := rows.Columns()
		for rows.Next() {
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return cs
	}
	cols()
	if _, err := c.Session.ExecContext(ctx, "alter table ddl_t add column b text"); err != nil {
		t.Fatal(err)
	}
	if got := cols(); len(got) != 2 {
		t.Fatalf("columns after DDL: %v", got)
	}
}

func TestMultiStatement(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	ctx := context.Background()
	if _, err := c.Session.QueryContext(ctx, "select 1; select 2"); err == nil {
		t.Fatal("Query accepted two statements")
	}
	// Recorded: Exec with no arguments uses the simple protocol and runs both.
	_, err := c.Session.ExecContext(ctx, "create temp table ms_t (a int); insert into ms_t values (1)")
	var n int
	if err2 := c.Session.QueryRowContext(ctx, "select count(*) from ms_t").Scan(&n); err != nil || err2 != nil || n != 1 {
		t.Fatalf("Exec of two statements: %v / %v, rows %d", err, err2, n)
	}
}

func TestValueTypes(t *testing.T) {
	c := connect(t, settings(servers[1].port))
	cases := []struct {
		expr, typeName string
		goType         any
	}{
		{"true", "BOOL", true},
		{"1::int2", "INT2", int64(0)},
		{"1::int4", "INT4", int64(0)},
		{"1::int8", "INT8", int64(0)},
		{"1.5::float4", "FLOAT4", float64(0)},
		{"1.5::float8", "FLOAT8", float64(0)},
		{"1.5::numeric", "NUMERIC", ""},
		{"gen_random_uuid()", "UUID", ""},
		{"'x'::text", "TEXT", ""},
		{"'\\x00ff'::bytea", "BYTEA", []byte(nil)},
		{"'{}'::json", "JSON", []byte(nil)},
		{"'{}'::jsonb", "JSONB", []byte(nil)},
		{"current_date", "DATE", time.Time{}},
		{"localtimestamp", "TIMESTAMP", time.Time{}},
		{"now()", "TIMESTAMPTZ", time.Time{}},
		{"'1 day'::interval", "INTERVAL", ""},
		{"'10.0.0.1'::inet", "INET", ""},
		{"'{1,2}'::int4[]", "_INT4", ""},
		{"'{a}'::text[]", "_TEXT", ""},
		{"null::int4", "INT4", nil},
	}
	for _, tc := range cases {
		rows, err := c.Session.QueryContext(context.Background(), "select "+tc.expr)
		if err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		ct, _ := rows.ColumnTypes()
		rows.Next()
		var v any
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("%s: %v", tc.expr, err)
		}
		rows.Close()
		if ct[0].DatabaseTypeName() != tc.typeName || reflect.TypeOf(v) != reflect.TypeOf(tc.goType) {
			t.Errorf("%s: %s %T, want %s %T", tc.expr, ct[0].DatabaseTypeName(), v, tc.typeName, tc.goType)
		}
	}
}
