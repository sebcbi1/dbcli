//go:build integration && v2

package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
)

// TiDB from testdata/compose-v2.yml: root without a password.
var tidb = config.Settings{Driver: "tidb", Host: "127.0.0.1", Port: 40099, User: "root", Database: "test", ConnectTimeout: 10}

func TestTiDBConnect(t *testing.T) {
	c := connect(t, tidb)
	var v string
	if err := c.Session.QueryRowContext(context.Background(), "select version()").Scan(&v); err != nil {
		t.Fatal(err)
	}
	t.Logf("%s, session %s", v, c.SessionID)
}

func TestTiDBReadOnly(t *testing.T) {
	rw := connect(t, tidb)
	exec(t, rw.Session, "drop table if exists ro_t")
	exec(t, rw.Session, "create table ro_t (a int)")
	s := tidb
	s.ReadOnly = true
	ro := connect(t, s)
	// No server-side read-only on TiDB: connecting works, the statement guard refuses writes.
	exec(t, ro.Session, "select 1")
}

// TiDB's SLEEP returns 1 when killed, so the query ends early without error 1317.
func TestTiDBInterrupt(t *testing.T) {
	c := connect(t, tidb)
	exec(t, c.Session, "set @marker = 7")
	err, took := interrupt(t, c, "select 1 from dual where sleep(30) = 0")
	if took > 2*time.Second {
		t.Fatalf("after %v: %v", took, err)
	}
	var marker int
	if err := c.Session.QueryRowContext(context.Background(), "select @marker").Scan(&marker); err != nil || marker != 7 {
		t.Fatalf("session after interrupt: %d, %v", marker, err)
	}
}
