package schema

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
)

func TestSQLiteCatalog(t *testing.T) {
	ctx := context.Background()
	c, err := connection.Connect(ctx, config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "s.db"), Create: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	execFile(t, c.Session, "sqlite.sql")
	k, s := load(t, c)
	golden(t, "sqlite", dump(s))
	if r, ok := s.Lookup(`odd "name"`); !ok || len(r.Columns) != 2 || r.Columns[1].Name != "b c" {
		t.Errorf(`odd "name": %+v`, r)
	}
	if dbs, err := ListDatabases(ctx, c); err != nil || len(dbs) != 1 || dbs[0] != "main" {
		t.Errorf("ListDatabases = %v, %v", dbs, err)
	}

	// Uncommitted DDL on the session is not seen; committed DDL is, after Invalidate and Kick.
	if _, err := c.Session.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Session.ExecContext(ctx, "CREATE TABLE fresh (a int)"); err != nil {
		t.Fatal(err)
	}
	if err := k.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := k.Snapshot().Lookup("fresh"); ok {
		t.Error("an uncommitted table is visible")
	}
	if _, err := c.Session.ExecContext(ctx, "COMMIT"); err != nil {
		t.Fatal(err)
	}
	k.Invalidate()
	if err := k.Kick(ctx); err != nil {
		t.Fatal(err)
	}
	k.mu.Lock()
	d := k.done
	k.mu.Unlock()
	<-d
	if _, ok := k.Snapshot().Lookup("fresh"); !ok {
		t.Error("a committed table is missing after Invalidate and Kick")
	}
}
