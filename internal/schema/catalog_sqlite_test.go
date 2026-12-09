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

	checkDDL(t, c, k)
}
