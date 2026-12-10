//go:build integration && v2

package oracle

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// Oracle Free 23ai from testdata/compose-v2.yml: the APP_USER dbcli in FREEPDB1.
var server = config.Settings{Driver: "oracle", Host: "127.0.0.1", Port: 15299, User: "dbcli", Password: "dbcli-test-pw", Database: "FREEPDB1", ConnectTimeout: 20}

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
	var v, schema string
	if err := c.Session.QueryRowContext(context.Background(), "SELECT banner_full, SYS_CONTEXT('USERENV','CURRENT_SCHEMA') FROM v$version").Scan(&v, &schema); err != nil {
		t.Fatal(err)
	}
	if schema != "DBCLI" {
		t.Errorf("schema %q", schema)
	}
	t.Log(v)
}

func TestAuthError(t *testing.T) {
	for _, c := range []struct{ user, pw string }{{"dbcli", "wrong-pw"}, {"nobody", "wrong-pw"}, {"dbcli", ""}} {
		s := server
		s.User, s.Password = c.user, c.pw
		_, err := connection.Connect(context.Background(), s, nil)
		if err == nil || !(driver{}).IsAuthError(err) || strings.Contains(err.Error(), "wrong-pw") {
			t.Errorf("%s/%q: %v", c.user, c.pw, err)
		}
	}
}

// Cancelling the statement context makes the library send a break: a query stops and the
// session stays, so the driver is not a SessionDriver. (A PL/SQL call such as
// DBMS_SESSION.SLEEP returns only when the server call ends: spec success criterion 2.)
func TestCancelKeepsSession(t *testing.T) {
	c := connect(t, server)
	ctx := context.Background()
	sid := func() string {
		var s string
		if err := c.Session.QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV','SID') FROM dual").Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := sid()
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		var n string
		done <- c.Session.QueryRowContext(sctx, "SELECT count(*) FROM all_objects a, all_objects b, all_objects c").Scan(&n)
	}()
	time.Sleep(500 * time.Millisecond)
	start := time.Now()
	if err := c.Interrupt(ctx, cancel); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("after %v: %v", time.Since(start), err)
	}
	if after := sid(); after != before {
		t.Fatalf("session %s became %s", before, after)
	}
}

// TestValues: the Go types the library returns. Only binary types may arrive as []byte,
// as IsBinary relies on it (the library gives no type names).
func TestValues(t *testing.T) {
	c := connect(t, server)
	rows, err := c.Session.QueryContext(context.Background(), `SELECT 12345678901234567890123456789012345678 big, 1.5 n,
		TO_BINARY_FLOAT(1.5) bf, TO_BINARY_DOUBLE(2.5) bd, DATE '2024-01-02' d, TIMESTAMP '2024-01-02 03:04:05.123456' ts,
		HEXTORAW('0102') r, TO_BLOB(HEXTORAW('0A0B')) b, TO_CLOB('clob') cl, 'vc' vc, N'nvé' nvc, CAST('ab' AS CHAR(3)) ch,
		CAST(NULL AS VARCHAR2(1)) nul FROM dual`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for i, col := range cols {
		got[col] = fmt.Sprintf("%T %v", vals[i], vals[i])
	}
	want := map[string]string{
		"BIG": "string 12345678901234567890123456789012345678", "N": "string 1.5",
		"BF": "float32 1.5", "BD": "float64 2.5",
		"R": "[]uint8 [1 2]", "B": "[]uint8 [10 11]",
		"CL": "string clob", "VC": "string vc", "NVC": "string nvé", "CH": "string ab ", "NUL": "<nil> <nil>",
	}
	for col, w := range want {
		if got[col] != w {
			t.Errorf("%s: %s, want %s", col, got[col], w)
		}
	}
	for _, col := range []string{"D", "TS"} {
		if !strings.HasPrefix(got[col], "time.Time 2024-01-02") {
			t.Errorf("%s: %s", col, got[col])
		}
	}
}
