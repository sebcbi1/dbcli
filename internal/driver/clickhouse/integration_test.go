//go:build integration && v2

package clickhouse

import (
	"context"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// ClickHouse from testdata/compose-v2.yml.
var server = config.Settings{Driver: "clickhouse", Host: "127.0.0.1", Port: 9099, User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 20}

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func TestConnect(t *testing.T) {
	c := connect(t, server)
	var v, db string
	if err := c.Session.QueryRowContext(context.Background(), "SELECT version(), currentDatabase()").Scan(&v, &db); err != nil {
		t.Fatal(err)
	}
	if db != "dbcli" {
		t.Errorf("currentDatabase() = %q", db)
	}
	t.Log(v)
}

func TestAuthError(t *testing.T) {
	s := server
	s.Password = "wrong"
	_, err := connection.Connect(context.Background(), s, nil)
	if err == nil || !(driver{}).IsAuthError(err) {
		t.Fatalf("wrong password: %v", err)
	}
}

// The server refuses writes; SETTINGS still work, and readonly cannot be lifted.
func TestReadOnly(t *testing.T) {
	s := server
	s.ReadOnly = true
	c := connect(t, s)
	ctx := context.Background()
	if _, err := c.Session.ExecContext(ctx, "CREATE TABLE ro_probe (a Int32) ENGINE = Memory"); err == nil {
		t.Error("CREATE TABLE ran in read-only mode")
	}
	if _, err := c.Session.ExecContext(ctx, "SELECT 1 SETTINGS max_threads = 1"); err != nil {
		t.Errorf("SETTINGS in read-only mode: %v", err)
	}
	if _, err := c.Session.ExecContext(ctx, "SELECT 1 SETTINGS readonly = 0"); err == nil {
		t.Error("readonly = 0 accepted")
	}
}

// Interrupt (KILL QUERY) stops the statement and keeps the session: a SET, which lives
// as long as the native connection, survives. Also in read-only mode, and for a user
// without a grant on system.processes: a user may always kill its own queries.
func TestCancelKeepsSession(t *testing.T) {
	ro, limited := server, server
	ro.ReadOnly = true
	limited.User, limited.Password = "limited", "limited-test-pw" // SELECT on dbcli only, from testdata/clickhouse-users.xml
	t.Run("write", func(t *testing.T) { cancelKeepsSession(t, server) })
	t.Run("read-only", func(t *testing.T) { cancelKeepsSession(t, ro) })
	t.Run("limited user", func(t *testing.T) { cancelKeepsSession(t, limited) })
}

func cancelKeepsSession(t *testing.T, s config.Settings) {
	c := connect(t, s)
	ctx := context.Background()
	if _, err := c.Session.ExecContext(ctx, "SET max_threads = 7"); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := c.Session.ExecContext(sctx, "SELECT sleepEachRow(1) FROM numbers(30) SETTINGS max_block_size = 1")
		done <- err
	}()
	time.Sleep(500 * time.Millisecond)
	if err := c.Interrupt(ctx, cancel); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	var marker string
	if err := c.Session.QueryRowContext(ctx, "SELECT getSetting('max_threads')").Scan(&marker); err != nil || marker != "7" {
		t.Fatalf("session after cancel: max_threads %q, %v", marker, err)
	}
}

func TestConvertValue(t *testing.T) {
	c := connect(t, server)
	rows, err := c.Session.QueryContext(context.Background(), `SELECT [1, 2] a, toInt128(5) i, toNullable(toInt256(-7)) n,
		toDate('2020-01-02') d, toNullable(toDate32('2021-03-04')) d32, toUUID('01234567-89ab-cdef-0123-456789abcdef') u`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	types, _ := rows.ColumnTypes()
	rows.Next()
	vals := make([]any, len(types))
	ptrs := make([]any, len(types))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		t.Fatal(err)
	}
	want := []string{"[1 2]", "5", "-7", "2020-01-02", "2021-03-04", "01234567-89ab-cdef-0123-456789abcdef"}
	for i, ty := range types {
		got := (driver{}).ConvertValue(ty.DatabaseTypeName(), vals[i])
		if s, ok := got.(string); ok && s == want[i] {
			continue
		}
		if s, ok := got.(interface{ String() string }); ok && s.String() == want[i] {
			continue
		}
		t.Errorf("%s (%s, %T): %v, want %s", ty.Name(), ty.DatabaseTypeName(), vals[i], got, want[i])
	}
}

// A statement without a result, sent through Query as dbcli does for SET and CREATE,
// keeps the session (clickhouse-go would report its clean end as a lost connection).
func TestQueryWithoutResult(t *testing.T) {
	c := connect(t, server)
	ctx := context.Background()
	rows, err := c.Session.QueryContext(ctx, "SET max_threads = 3")
	if err != nil {
		t.Fatal(err)
	}
	if cols, _ := rows.Columns(); len(cols) != 0 || rows.Next() || rows.Close() != nil {
		t.Fatalf("SET returned columns %v", cols)
	}
	var v string
	if err := c.Session.QueryRowContext(ctx, "SELECT getSetting('max_threads')").Scan(&v); err != nil || v != "3" {
		t.Fatalf("after SET: %q, %v", v, err)
	}
	if _, err := c.Session.QueryContext(ctx, "SELECT * FROM no_such_table"); err == nil {
		t.Fatal("a server error was swallowed")
	}
}
