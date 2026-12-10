//go:build integration && v2

package mssql

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// SQL Server from testdata/compose-v2.yml.
var server = config.Settings{Driver: "mssql", Host: "127.0.0.1", Port: 14399, User: "sa", Password: "dbcli-Test-pw1", ConnectTimeout: 20}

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
	var v, app string
	if err := c.Session.QueryRowContext(context.Background(), "SELECT @@VERSION, APP_NAME()").Scan(&v, &app); err != nil {
		t.Fatal(err)
	}
	if app != "dbcli" {
		t.Errorf("APP_NAME() = %q", app)
	}
	t.Log(v)
}

func TestAuthError(t *testing.T) {
	s := server
	s.Password = "wrong"
	_, err := connection.Connect(context.Background(), s, nil)
	if err == nil || !(driver{}).IsAuthError(errors.Unwrap(err)) && !(driver{}).IsAuthError(err) {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestTLSRequire(t *testing.T) {
	s := server
	s.SSLMode = "require"
	c := connect(t, s)
	var enc string
	if err := c.Session.QueryRowContext(context.Background(), "SELECT encrypt_option FROM sys.dm_exec_connections WHERE session_id = @@SPID").Scan(&enc); err != nil || enc != "TRUE" {
		t.Fatalf("encrypt_option %q, %v", enc, err)
	}
}

// Cancelling the statement context sends an attention: the statement stops and the
// session, with its state, stays. So the driver is not a SessionDriver.
func TestCancelKeepsSession(t *testing.T) {
	c := connect(t, server)
	ctx := context.Background()
	if _, err := c.Session.ExecContext(ctx, "CREATE TABLE #marker (a int); INSERT INTO #marker VALUES (7)"); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := c.Session.ExecContext(sctx, "WAITFOR DELAY '00:00:30'")
		done <- err
	}()
	time.Sleep(300 * time.Millisecond)
	if err := c.Interrupt(ctx, cancel); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || time.Since(start) > 5*time.Second {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	var marker int
	if err := c.Session.QueryRowContext(ctx, "SELECT a FROM #marker").Scan(&marker); err != nil || marker != 7 {
		t.Fatalf("session after cancel: %d, %v", marker, err)
	}
}

func TestValueTypes(t *testing.T) {
	c := connect(t, server)
	rows, err := c.Session.QueryContext(context.Background(), `SELECT CAST(1 AS int) i, CAST(1.5 AS real) r, CAST(2.5 AS float) f,
		CAST(12.34 AS decimal(10,2)) d, N'é' s, CAST(0x0102 AS varbinary(2)) b, CAST('2024-01-02T03:04:05' AS datetime2) t,
		NEWID() g, CAST(1 AS bit) bo, NULL n`)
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
	for i, ty := range types {
		t.Logf("%s %s %T %v", ty.Name(), ty.DatabaseTypeName(), vals[i], vals[i])
	}
}
