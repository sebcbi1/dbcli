package schema

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
)

// SQLite's DDL is the text the user ran; a table brings its indexes and triggers; a hostile name is a bind value.
func TestSQLiteDefinitions(t *testing.T) {
	ctx := context.Background()
	c, err := connection.Connect(ctx, config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "d.db"), Create: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, st := range []string{
		`CREATE TABLE "odd ""name" (id INTEGER PRIMARY KEY, v TEXT UNIQUE, w TEXT)`,
		`CREATE INDEX odd_w ON "odd ""name" (w)`,
		`CREATE VIEW vw AS SELECT id FROM "odd ""name"`,
	} {
		if _, err := c.Session.ExecContext(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	d, err := Definitions(ctx, c, "main", `odd "name`)
	if err != nil || len(d) != 2 || !strings.HasPrefix(d[0], `CREATE TABLE "odd ""name"`) || d[1] != `CREATE INDEX odd_w ON "odd ""name" (w);` {
		t.Errorf("table: %q, %v", d, err)
	}
	if d, err := Definitions(ctx, c, "main", "vw"); err != nil || len(d) != 1 || !strings.HasPrefix(d[0], "CREATE VIEW vw AS") {
		t.Errorf("view: %q, %v", d, err)
	}
	if d, err := Definitions(ctx, c, "main", `x'; DROP TABLE vw; --`); err != nil || len(d) != 0 {
		t.Errorf("hostile name: %q, %v", d, err)
	}
	if _, err := Definitions(ctx, c, "main", "vw"); err != nil {
		t.Error(err) // the view is still there
	}
}
