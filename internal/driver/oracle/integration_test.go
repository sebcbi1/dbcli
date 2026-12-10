//go:build integration && v2

package oracle

import (
	"context"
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
