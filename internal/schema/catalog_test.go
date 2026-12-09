package schema

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/connection"
)

var update = flag.Bool("update", false, "rewrite golden files")

// dump writes a snapshot as stable text for the golden files.
func dump(s *Snapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "search path %q\n", s.SearchPath)
	for _, r := range s.Relations() {
		fmt.Fprintf(&b, "%s.%s kind=%d\n", r.Schema, r.Name, r.Kind)
		for _, c := range r.Columns {
			fmt.Fprintf(&b, "  col %s %s null=%v default=%q pk=%v\n", c.Name, c.Type, c.Nullable, c.Default, c.PrimaryKey)
		}
		for _, i := range r.Indexes {
			fmt.Fprintf(&b, "  idx %s %q unique=%v primary=%v\n", i.Name, i.Columns, i.Unique, i.Primary)
		}
		for _, f := range r.ForeignKeys {
			fmt.Fprintf(&b, "  fk %s %q -> %s.%s %q\n", f.Name, f.Columns, f.RefSchema, f.RefTable, f.RefColumns)
		}
	}
	return b.String()
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n--- got\n%s--- want\n%s", name, got, want)
	}
}

// execFile runs each ;-terminated statement of testdata/<name> on db.
func execFile(t *testing.T, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, name string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range strings.Split(string(b), ";\n") {
		if strings.TrimSpace(st) == "" {
			continue
		}
		if _, err := db.ExecContext(context.Background(), st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
}

// load refreshes a new cache on conn and returns its snapshot.
func load(t *testing.T, c *connection.Conn) (*Cache, *Snapshot) {
	t.Helper()
	k := NewCache(c, func(err error) { t.Errorf("onErr: %v", err) })
	t.Cleanup(k.Close)
	if err := k.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return k, k.Snapshot()
}

// settle waits for a background load started by Kick.
func settle(k *Cache) {
	k.mu.Lock()
	d := k.done
	k.mu.Unlock()
	if d != nil {
		<-d
	}
}

// checkDDL is Success 5: a CREATE TABLE in an open session transaction is not
// seen by Refresh; once committed, Invalidate and Kick show it.
func checkDDL(t *testing.T, c *connection.Conn, k *Cache) {
	t.Helper()
	ctx := context.Background()
	for _, st := range []string{"BEGIN", "CREATE TABLE fresh (a int)"} {
		if _, err := c.Session.ExecContext(ctx, st); err != nil {
			t.Fatal(err)
		}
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
	settle(k)
	if _, ok := k.Snapshot().Lookup("fresh"); !ok {
		t.Error("a committed table is missing after Invalidate and Kick")
	}
}

// slow skips a timing fixture unless DBCLI_SLOW is set: creating 1,000 MySQL tables takes minutes.
func slow(t *testing.T) {
	if os.Getenv("DBCLI_SLOW") == "" {
		t.Skip("set DBCLI_SLOW=1 to run")
	}
}
