//go:build integration && v2

package oracle

import (
	"context"
	"strings"
	"testing"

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
