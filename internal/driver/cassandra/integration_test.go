//go:build integration && v2

package cassandra

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// Cassandra from testdata/compose-v2.yml, through a mapped port: the driver must not
// follow the node's own address. Test-only credentials.
var server = config.Settings{Driver: "cassandra", Host: "127.0.0.1", Port: 9142, User: "cassandra", Password: "cassandra", ConnectTimeout: 20}

func connect(t *testing.T, s config.Settings) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), s, nil)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func exec(t *testing.T, c *connection.Conn, stmts ...string) {
	t.Helper()
	for _, q := range stmts {
		if _, err := c.Session.ExecContext(context.Background(), q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestConnect(t *testing.T) {
	c := connect(t, server)
	var v string
	if err := c.Session.QueryRowContext(context.Background(), "SELECT release_version FROM system.local").Scan(&v); err != nil {
		t.Fatal(err)
	}
	t.Log(v)
}

func TestAuthError(t *testing.T) {
	for _, pw := range []string{"wrong", ""} {
		s := server
		s.Password = pw
		if pw == "" {
			s.User = ""
		}
		_, err := connection.Connect(context.Background(), s, nil)
		if err == nil || !(driver{}).IsAuthError(err) {
			t.Errorf("password %q: %v", pw, err)
		}
	}
}

// NULL stays NULL in every column kind, a tuple included, and a statement without rows
// (DDL through Query) works.
func TestValues(t *testing.T) {
	c := connect(t, server)
	exec(t, c,
		"CREATE KEYSPACE IF NOT EXISTS dbcli WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}",
		"DROP TABLE IF EXISTS dbcli.vals",
		"CREATE TABLE dbcli.vals (id int PRIMARY KEY, i int, b blob, tu tuple<int, text>, du duration, tm time, l list<text>)",
		"INSERT INTO dbcli.vals (id, i, b, tu, du, tm, l) VALUES (1, 5, 0x0102, (1, 'z'), 1h30m, '08:09:10.123', ['x'])",
		"INSERT INTO dbcli.vals (id) VALUES (2)")
	rows, err := c.Session.QueryContext(context.Background(), "SELECT id, i, b, tu, du, tm, l FROM dbcli.vals WHERE id IN (1, 2)")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		v := make([]any, 7)
		p := make([]any, 7)
		for i := range v {
			p[i] = &v[i]
		}
		if err := rows.Scan(p...); err != nil {
			t.Fatal(err)
		}
		var line []string
		for _, x := range v {
			line = append(line, fmt.Sprint(x))
		}
		got = append(got, strings.Join(line, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want := []string{"1|5|[1 2]|[1 z]|1h30m0s|08:09:10.123000000|[x]", "2|<nil>|<nil>|<nil>|<nil>|<nil>|<nil>"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Cancelling the statement context abandons the request; the connection and the
// session stay usable.
func TestCancelKeepsSession(t *testing.T) {
	c := connect(t, server)
	ctx := context.Background()
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	start := time.Now()
	go func() {
		// A full scan of a system table is slow enough on a single node to be cancelled mid-way;
		// the check is only that cancel returns at once and the session works after.
		rows, err := c.Session.QueryContext(sctx, "SELECT * FROM system_schema.columns")
		if err == nil {
			for rows.Next() {
				time.Sleep(time.Millisecond)
			}
			err = rows.Err()
			rows.Close()
		}
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	if err := c.Interrupt(ctx, cancel); err != nil {
		t.Fatal(err)
	}
	<-done
	if time.Since(start) > 5*time.Second {
		t.Fatalf("cancel took %v", time.Since(start))
	}
	var v string
	if err := c.Session.QueryRowContext(ctx, "SELECT release_version FROM system.local").Scan(&v); err != nil {
		t.Fatalf("session after cancel: %v", err)
	}
}
