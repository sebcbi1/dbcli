package sqlite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	s.Driver = "sqlite"
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func sqliteCode(err error) int {
	var se *sqlite.Error
	if errors.As(err, &se) {
		return se.Code() & 0xff
	}
	return -1
}

func TestRegisteredAndBasics(t *testing.T) {
	d, err := connection.Lookup("sqlite")
	if err != nil || d.Name() != "sqlite" || d.Network() || d.DefaultPort() != 0 || d.IsAuthError(errors.New("x")) {
		t.Fatalf("lookup: %v %v", d, err)
	}
	h, ok := d.(connection.ValueHints)
	if !ok || !h.IsBinary("TEXT") || !h.IsBinary("") || h.IsFloat32("REAL") {
		t.Fatal("ValueHints: every []byte is binary, no float32")
	}
}

func TestBuildDSN(t *testing.T) {
	for name, tc := range map[string]struct {
		t    connection.Target
		want []string
	}{
		"rw":        {connection.Target{Settings: config.Settings{Database: "a b?#%é.db"}}, []string{"mode=rw", "a%20b%3F%23%25%C3%A9.db", "busy_timeout%285000%29", "foreign_keys%280%29"}},
		"create":    {connection.Target{Settings: config.Settings{Database: "x.db", Create: true}}, []string{"mode=rwc"}},
		"read-only": {connection.Target{Settings: config.Settings{Database: "x.db", Create: true, ReadOnly: true}}, []string{"mode=ro"}},
	} {
		dsn, err := buildDSN(tc.t)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(dsn, "file:") {
			t.Errorf("%s: %s", name, dsn)
		}
		for _, w := range tc.want {
			if !strings.Contains(dsn, w) {
				t.Errorf("%s: %s lacks %s", name, dsn, w)
			}
		}
	}
	abs, _ := buildDSN(connection.Target{Settings: config.Settings{Database: "rel.db"}})
	wd, _ := os.Getwd()
	if !strings.Contains(abs, filepath.ToSlash(wd)) {
		t.Errorf("relative path not made absolute: %s", abs)
	}
	m1, _ := buildDSN(connection.Target{Settings: config.Settings{Database: ":memory:"}})
	m2, _ := buildDSN(connection.Target{Settings: config.Settings{Database: ":memory:"}})
	if m1 == m2 || !strings.Contains(m1, "mode=memory") || !strings.Contains(m1, "cache=shared") {
		t.Errorf("memory DSNs: %s %s", m1, m2)
	}
	if _, err := buildDSN(connection.Target{}); err == nil {
		t.Error("empty path should error")
	}
}

func TestSpecialNamesRoundTrip(t *testing.T) {
	names := []string{"space name.db", "q?mark.db", "hash#.db", "pct%20.db", "accént-😀.db"}
	if runtime.GOOS == "windows" {
		names = []string{"space name.db", "hash#.db", "pct%20.db", "accént-😀.db"} // ? is not a valid Windows file name
	}
	for _, n := range names {
		p := filepath.Join(t.TempDir(), n)
		c := connect(t, config.Settings{Database: p, Create: true})
		ctx := context.Background()
		if _, err := c.Session.ExecContext(ctx, "create table t(v text); insert into t values ('héllo 😀')"); err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		c.Close()
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s: file not at the expected path: %v", n, err)
		}
		c = connect(t, config.Settings{Database: p})
		var v string
		if err := c.Session.QueryRowContext(ctx, "select v from t").Scan(&v); err != nil || v != "héllo 😀" {
			t.Fatalf("%s: %q %v", n, v, err)
		}
	}
}

func TestMissingFileNeverCreated(t *testing.T) {
	for _, s := range []config.Settings{{}, {ReadOnly: true}, {ReadOnly: true, Create: true}} {
		p := filepath.Join(t.TempDir(), "x.db")
		s.Driver, s.Database = "sqlite", p
		_, err := connection.Connect(context.Background(), s, nil)
		if err == nil || !strings.Contains(err.Error(), "does not exist (use --create to create it)") {
			t.Errorf("%+v: %v", s, err)
		}
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("%+v: a file was created", s)
		}
	}
	p := filepath.Join(t.TempDir(), "new.db")
	connect(t, config.Settings{Database: p, Create: true})
	if _, err := os.Stat(p); err != nil {
		t.Fatal("create did not create")
	}
}

func TestNotADatabaseAndDirectory(t *testing.T) {
	p := filepath.Join(t.TempDir(), "junk.db")
	os.WriteFile(p, []byte(strings.Repeat("not a database at all ", 200)), 0o600)
	_, err := connection.Connect(context.Background(), config.Settings{Driver: "sqlite", Database: p}, nil)
	if err == nil || !strings.Contains(err.Error(), "is not a SQLite database") {
		t.Errorf("junk file: %v", err)
	}
	_, err = connection.Connect(context.Background(), config.Settings{Driver: "sqlite", Database: t.TempDir()}, nil)
	if err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("directory: %v", err)
	}
}

func TestReadOnly(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ro.db")
	c := connect(t, config.Settings{Database: p, Create: true})
	ctx := context.Background()
	c.Session.ExecContext(ctx, "create table t(x); insert into t values (1)")
	c.Close()

	c = connect(t, config.Settings{Database: p, ReadOnly: true})
	var n int
	if err := c.Session.QueryRowContext(ctx, "select count(*) from t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("select: %v", err)
	}
	c.Session.ExecContext(ctx, "pragma query_only=0")
	for _, q := range []string{"insert into t values (2)", "create table u(x)", "drop table t"} {
		if _, err := c.Session.ExecContext(ctx, q); sqliteCode(err) != sqlite3.SQLITE_READONLY {
			t.Errorf("%s: want SQLITE_READONLY, got %v", q, err)
		}
	}
	// Recorded gap: ATTACH opens another file read-write.
	other := filepath.Join(t.TempDir(), "other.db")
	oc := connect(t, config.Settings{Database: other, Create: true})
	oc.Session.ExecContext(ctx, "create table o(x)")
	oc.Close()
	if _, err := c.Session.ExecContext(ctx, "attach database '"+other+"' as x"); err != nil {
		t.Fatalf("attach: %v", err)
	}
	_, err := c.Session.ExecContext(ctx, "insert into x.o values (1)")
	t.Logf("ATTACH write under mode=ro: err=%v (nil means the gap is real; safety refuses ATTACH)", err)
}

func TestPragmas(t *testing.T) {
	p := filepath.Join(t.TempDir(), "p.db")
	c := connect(t, config.Settings{Database: p, Create: true})
	ctx := context.Background()
	var bt, fk int
	var jm string
	c.Session.QueryRowContext(ctx, "pragma busy_timeout").Scan(&bt)
	c.Session.QueryRowContext(ctx, "pragma foreign_keys").Scan(&fk)
	c.Session.QueryRowContext(ctx, "pragma journal_mode").Scan(&jm)
	if bt != 5000 || fk != 0 || jm != "delete" {
		t.Fatalf("busy_timeout=%d foreign_keys=%d journal_mode=%s", bt, fk, jm)
	}
	c.Session.ExecContext(ctx, "pragma journal_mode=wal")
	c.Close()
	c = connect(t, config.Settings{Database: p})
	c.Session.QueryRowContext(ctx, "pragma journal_mode").Scan(&jm)
	if jm != "wal" {
		t.Fatalf("journal_mode changed by the driver: %s", jm)
	}
}

func TestMemorySharedAndIsolated(t *testing.T) {
	ctx := context.Background()
	a := connect(t, config.Settings{Database: ":memory:"})
	if _, err := a.Session.ExecContext(ctx, "create table t(x); insert into t values (7)"); err != nil {
		t.Fatal(err)
	}
	var x int
	if err := a.DB.QueryRowContext(ctx, "select x from t").Scan(&x); err != nil || x != 7 {
		t.Fatalf("pool does not see session data: %v", err)
	}
	b := connect(t, config.Settings{Database: ":memory:"})
	if err := b.Session.QueryRowContext(ctx, "select x from t").Scan(&x); err == nil {
		t.Fatal("two :memory: connects share data")
	}
}

func TestInterruptKeepsSession(t *testing.T) {
	for _, db := range []string{":memory:", filepath.Join(t.TempDir(), "c.db")} {
		c := connect(t, config.Settings{Database: db, Create: true})
		ctx := context.Background()
		c.Session.ExecContext(ctx, "create temp table tt(x); insert into tt values (42); create table m(x); insert into m values (9)")
		sctx, cancel := context.WithCancel(ctx)
		time.AfterFunc(200*time.Millisecond, func() { c.Interrupt(ctx, cancel) })
		start := time.Now()
		var n int
		err := c.Session.QueryRowContext(sctx, "with recursive r(i) as (select 1 union all select i+1 from r) select count(*) from r").Scan(&n)
		if err == nil || time.Since(start) > 2*time.Second {
			t.Fatalf("%s: interrupt err=%v after %v", db, err, time.Since(start))
		}
		if !errors.Is(err, context.Canceled) {
			t.Logf("%s: interrupt error is %v (T4: the context error, not code 9)", db, err)
		}
		var x int
		if err := c.Session.QueryRowContext(ctx, "select x from tt").Scan(&x); err != nil || x != 42 {
			t.Fatalf("%s: temp table lost after interrupt: %v", db, err)
		}
		if err := c.DB.QueryRowContext(ctx, "select x from m").Scan(&x); err != nil || x != 9 {
			t.Fatalf("%s: data lost after interrupt: %v", db, err)
		}
	}
}

func TestMultiStatementRunsAll(t *testing.T) {
	// T4: modernc runs every statement in one call; execute must send one Stmt per call.
	c := connect(t, config.Settings{Database: ":memory:"})
	ctx := context.Background()
	c.Session.ExecContext(ctx, "create table t(x)")
	rows, err := c.Session.QueryContext(ctx, "select 1; insert into t values (1)")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
	}
	rows.Close()
	var n int
	c.Session.QueryRowContext(ctx, "select count(*) from t").Scan(&n)
	if n != 1 {
		t.Fatalf("expected the hidden insert to run (recorded behavior), count=%d", n)
	}
}

func TestConcurrentReadDuringWriteTxn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "w.db")
	c := connect(t, config.Settings{Database: p, Create: true})
	ctx := context.Background()
	c.Session.ExecContext(ctx, "create table t(x); insert into t values (1)")
	c.Session.ExecContext(ctx, "begin; insert into t values (2)")
	var n int
	if err := c.DB.QueryRowContext(ctx, "select count(*) from t").Scan(&n); err != nil || n != 1 {
		t.Fatalf("pool read during write txn: n=%d err=%v", n, err)
	}
	c.Session.ExecContext(ctx, "rollback")
}

func TestValueTypes(t *testing.T) {
	c := connect(t, config.Settings{Database: ":memory:"})
	ctx := context.Background()
	c.Session.ExecContext(ctx, `create table ty(i integer, r real, t text, b blob, n, d datetime, di datetime, bo boolean)`)
	c.Session.ExecContext(ctx, `insert into ty values (1, 1.5, 'x', x'00ff', null, '2024-01-02 03:04:05', 1700000000, 1)`)
	rows, err := c.Session.QueryContext(ctx, "select * from ty")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cts, _ := rows.ColumnTypes()
	rows.Next()
	vals := make([]any, len(cts))
	ptrs := make([]any, len(cts))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	rows.Scan(ptrs...)
	want := []string{"int64", "float64", "string", "[]uint8", "<nil>", "time.Time", "int64", "int64"}
	for i, v := range vals {
		if got := typeName(v); got != want[i] {
			t.Errorf("%s (%s): got %s want %s", cts[i].Name(), cts[i].DatabaseTypeName(), got, want[i])
		}
	}
}

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "<nil>"
	case int64:
		return "int64"
	case float64:
		return "float64"
	case string:
		return "string"
	case []byte:
		return "[]uint8"
	case time.Time:
		// shortcut: modernc always parses DATETIME text to time.Time (T4, open question).
		return "time.Time"
	}
	return "other"
}
