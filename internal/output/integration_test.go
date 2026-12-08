//go:build integration

package output

import (
	"bytes"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
)

const digits = "(select 0 d union all select 1 union all select 2 union all select 3 union all select 4 union all select 5 union all select 6 union all select 7 union all select 8 union all select 9)"

// TestRowLimitOnTenMillionRows is Success 3: with row_limit = 100 the first
// 100 rows print, the statement is interrupted within 2 s, and the session
// still works.
func TestRowLimitOnTenMillionRows(t *testing.T) {
	net := func(driver string, port int) config.Settings {
		return config.Settings{Driver: driver, Host: "127.0.0.1", Port: port,
			User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 10}
	}
	var joins []string
	for i := range 7 {
		joins = append(joins, digits+" t"+string(rune('0'+i)))
	}
	myQuery := "select t0.d + 10*t1.d + 100*t2.d + 1000*t3.d + 10000*t4.d + 100000*t5.d + 1000000*t6.d as n from " + strings.Join(joins, " cross join ")

	cases := []struct {
		name  string
		s     config.Settings
		query string
	}{
		{"postgres", net("postgres", 54399), "select n from generate_series(1, 10000000) n"},
		{"mysql", net("mysql", 33099), myQuery},
		{"mariadb", net("mysql", 33199), myQuery},
		{"sqlite", config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "x.db"), Create: true},
			"with recursive c(n) as (select 1 union all select n + 1 from c where n < 10000000) select n from c"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			conn, err := connection.Connect(ctx, c.s, nil)
			if err != nil {
				t.Fatalf("Connect: %v", err)
			}
			defer conn.Close()

			start := time.Now()
			stmtCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			rows, err := conn.Session.QueryContext(stmtCtx, c.query)
			if err != nil {
				t.Fatal(err)
			}
			var buf bytes.Buffer
			info, err := Render(&buf, rows, Options{Format: FormatTable, RowLimit: 100, Footer: true,
				Stop: func() {
					if err := conn.Interrupt(ctx, cancel); err != nil {
						t.Errorf("Interrupt: %v", err)
					}
				}})
			if err != nil {
				t.Fatalf("Render: %v", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("took %v, want under 2s", d)
			}
			if info.Rows != 100 || !info.Truncated || !strings.Contains(buf.String(), "limited to 100 rows") {
				t.Fatalf("info %+v, output tail %q", info, buf.String()[max(0, buf.Len()-120):])
			}

			var one int
			if err := conn.Session.QueryRowContext(ctx, "select 1").Scan(&one); err != nil || one != 1 {
				t.Fatalf("select 1 after the limit: %v", err)
			}
		})
	}
}

// closesAfter fails like a quit pager once n bytes were written.
type closesAfter struct{ n int }

func (c *closesAfter) Write(p []byte) (int, error) {
	if c.n <= 0 {
		return 0, io.ErrClosedPipe
	}
	c.n -= len(p)
	return len(p), nil
}

// TestPagerQuitStopsQuery is Success 5 on a live server: quitting the pager
// while CSV streams interrupts the statement instead of draining it.
func TestPagerQuitStopsQuery(t *testing.T) {
	ctx := context.Background()
	conn, err := connection.Connect(ctx, config.Settings{Driver: "postgres", Host: "127.0.0.1", Port: 54399,
		User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli", ConnectTimeout: 10}, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()
	start := time.Now()
	stmtCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	rows, err := conn.Session.QueryContext(stmtCtx, "select n from generate_series(1, 10000000) n")
	if err != nil {
		t.Fatal(err)
	}
	stops := 0
	info, err := Render(&closesAfter{n: 64 << 10}, rows, Options{Format: FormatCSV, Stop: func() {
		stops++
		if err := conn.Interrupt(ctx, cancel); err != nil {
			t.Errorf("Interrupt: %v", err)
		}
	}})
	if err != nil || stops != 1 {
		t.Fatalf("Render: %v, stops %d, rows %d", err, stops, info.Rows)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("took %v, want under 2s", d)
	}
	var one int
	if err := conn.Session.QueryRowContext(ctx, "select 1").Scan(&one); err != nil || one != 1 {
		t.Fatalf("select 1 after the pager quit: %v", err)
	}
}
