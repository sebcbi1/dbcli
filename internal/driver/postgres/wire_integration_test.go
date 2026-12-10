//go:build integration && v2

package postgres

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// PostgreSQL-wire servers from testdata/compose-v2.yml; both run without a password.
var wire = []config.Settings{
	{Driver: "cockroachdb", Host: "127.0.0.1", Port: 26299, User: "root", Database: "defaultdb", ConnectTimeout: 10},
	{Driver: "yugabytedb", Host: "127.0.0.1", Port: 54333, User: "yugabyte", Database: "yugabyte", ConnectTimeout: 10},
}

func eachWire(t *testing.T, f func(t *testing.T, s config.Settings)) {
	for _, s := range wire {
		t.Run(s.Driver, func(t *testing.T) { f(t, s) })
	}
}

func TestWireConnect(t *testing.T) {
	eachWire(t, func(t *testing.T, s config.Settings) {
		c := connect(t, s)
		var v string
		if err := c.Session.QueryRowContext(context.Background(), "select version()").Scan(&v); err != nil {
			t.Fatal(err)
		}
		if c.Driver.Name() != s.Driver {
			t.Fatalf("driver %s", c.Driver.Name())
		}
		t.Logf("%s, session %s", v, c.SessionID)
	})
}

func TestWireDefaultPort(t *testing.T) {
	for name, port := range map[string]int{"cockroachdb": 26257, "crdb": 26257, "yugabytedb": 5433, "redshift": 5439, "postgresql": 5432} {
		d, err := connection.Lookup(name)
		if err != nil || d.DefaultPort() != port {
			t.Errorf("%s: %v, port %d", name, err, d.DefaultPort())
		}
	}
}

func TestWireReadOnly(t *testing.T) {
	eachWire(t, func(t *testing.T, s config.Settings) {
		s.ReadOnly = true
		c := connect(t, s)
		_, err := c.Session.ExecContext(context.Background(), "create table dbcli_ro (a int)")
		if err == nil || !strings.Contains(err.Error(), "read") {
			t.Fatalf("create in a read-only session: %v", err)
		}
	})
}

func TestWireInterruptKeepsSession(t *testing.T) {
	eachWire(t, func(t *testing.T, s config.Settings) {
		c := connect(t, s)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := c.Session.ExecContext(ctx, "select pg_sleep(30)")
			done <- err
		}()
		time.Sleep(500 * time.Millisecond)
		if err := c.Interrupt(context.Background(), cancel); err != nil {
			t.Fatalf("Interrupt: %v", err)
		}
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("the sleep was not interrupted")
			}
			t.Logf("interrupted: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("the sleep still runs 10s after Interrupt")
		}
		var one int
		if err := c.Session.QueryRowContext(context.Background(), "select 1").Scan(&one); err != nil {
			t.Fatalf("session after interrupt: %v", err)
		}
	})
}
