//go:build integration && v2

package bigquery

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// The BigQuery emulator from testdata/compose-v2.yml: project dbcli-test, dataset dbcli.
// The emulator ignores the default dataset (an unqualified table is not found) and reports
// no DML statistics, so tables are qualified here and affected counts are not checked.
var server = config.Settings{Driver: "bigquery", Host: "dbcli-test", Database: "dbcli", ConnectTimeout: 20}

func connect(t *testing.T) *connection.Conn {
	t.Helper()
	t.Setenv(emulatorEnv, "127.0.0.1:9050")
	c, err := connection.Connect(context.Background(), server, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// rowsText reads every row as "a|b|c" lines, NULL as <nil>.
func rowsText(t *testing.T, c *connection.Conn, q string) string {
	t.Helper()
	rows, err := c.Session.QueryContext(context.Background(), q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		v := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			t.Fatal(err)
		}
		var line []string
		for _, x := range v {
			switch x := x.(type) {
			case nil:
				line = append(line, "<nil>")
			case []byte:
				line = append(line, string(x))
			case time.Time:
				line = append(line, x.UTC().Format(time.RFC3339))
			default:
				line = append(line, fmt.Sprint(x))
			}
		}
		out = append(out, strings.Join(line, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(out, "\n")
}

func TestValues(t *testing.T) {
	c := connect(t)
	got := rowsText(t, c, `SELECT 1 AS i, 'x' AS s, CAST(1.50 AS NUMERIC) AS n, [1, 2] AS arr,
		STRUCT(1 AS p, [1.25, 2.0] AS q) AS st, DATE '2024-01-02' AS d, B'ab' AS b,
		TIMESTAMP '2024-01-02 03:04:05+00' AS ts, CAST(NULL AS INT64) AS nul, TRUE AS bo`)
	want := `1|x|1.5|[1,2]|{"p":1,"q":[1.25,2]}|2024-01-02|ab|2024-01-02T03:04:05Z|<nil>|true`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestStatements(t *testing.T) {
	c := connect(t)
	ctx := context.Background()
	for _, q := range []string{
		"DROP TABLE IF EXISTS dbcli.stmt",
		"CREATE TABLE dbcli.stmt (id INT64, name STRING)",
		"INSERT INTO dbcli.stmt VALUES (1, 'a'), (2, 'b')",
		"UPDATE dbcli.stmt SET name = 'c' WHERE id = 2",
	} {
		if _, err := c.Session.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// DDL through Query, as execute sends a CREATE: no columns, no error.
	rows, err := c.Session.QueryContext(ctx, "CREATE OR REPLACE TABLE dbcli.stmt2 (id INT64)")
	if err != nil {
		t.Fatal(err)
	}
	if cols, _ := rows.Columns(); len(cols) != 0 {
		t.Errorf("DDL columns: %v", cols)
	}
	rows.Close()
	if got := rowsText(t, c, "SELECT id, name FROM dbcli.stmt ORDER BY id"); got != "1|a\n2|c" {
		t.Errorf("rows: %q", got)
	}
	if got := rowsText(t, c, "SELECT id FROM dbcli.stmt WHERE id > 5"); got != "" {
		t.Errorf("no rows: %q", got)
	}
	if _, err := c.Session.ExecContext(ctx, "SELECT * FROM dbcli.missing_table"); err == nil {
		t.Error("missing table: no error")
	}
}

// Cancel returns at once and the connection works after: the client is stateless.
func TestCancelKeepsSession(t *testing.T) {
	c := connect(t)
	sctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		var n int64
		done <- c.Session.QueryRowContext(sctx,
			"SELECT COUNT(*) FROM UNNEST(GENERATE_ARRAY(1, 3000)) a, UNNEST(GENERATE_ARRAY(1, 3000)) b").Scan(&n)
	}()
	time.Sleep(100 * time.Millisecond)
	if err := c.Interrupt(context.Background(), cancel); err != nil {
		t.Fatal(err)
	}
	<-done
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancel took %v", time.Since(start))
	}
	if got := rowsText(t, c, "SELECT 7"); got != "7" {
		t.Errorf("after cancel: %q", got)
	}
}

// No credentials: an auth error, so exit 3.
func TestAuthError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
	t.Setenv(emulatorEnv, "")
	_, err := connection.Connect(context.Background(), server, nil)
	if err == nil || !(driver{}).IsAuthError(err) {
		t.Errorf("no credentials: %v", err)
	}
}
