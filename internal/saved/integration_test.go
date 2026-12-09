package saved

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// fileStore is what cmd/dbcli builds: the config table calls with the path bound.
type fileStore struct{ path string }

func (f fileStore) Load() (map[string]string, error) {
	return config.ReadTable(f.path, "named_queries")
}
func (f fileStore) Save(m map[string]string) (bool, error) {
	return config.WriteTable(f.path, "named_queries", m)
}

const original = `# my settings
[main]
pager = "less"

[profile.x]
host = "db.example"
port = 5432
`

func decode(t *testing.T, path string) map[string]any {
	t.Helper()
	var all map[string]any
	if _, err := toml.DecodeFile(path, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

// Success 6: .bak equals the pre-write file, one notice says so, other tables are unchanged.
func TestConfigFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	before := decode(t, path)
	h := New(fileStore{path}, sqllex.SQLite)
	if _, notice, _, _, err := run(t, h, `\ns top SELECT * FROM t LIMIT $1`); err != nil || notice != "Saved top\n"+backupNotice {
		t.Fatalf("first save: %q %v", notice, err)
	}
	if bak, err := os.ReadFile(path + ".bak"); err != nil || string(bak) != original {
		t.Errorf(".bak = %q, %v", bak, err)
	}
	if _, notice, _, _, err := run(t, h, `\ns two SELECT 2`); err != nil || notice != "Saved two" {
		t.Errorf("second save: %q %v", notice, err)
	}
	after := decode(t, path)
	for _, k := range []string{"main", "profile"} {
		if !reflect.DeepEqual(before[k], after[k]) {
			t.Errorf("[%s] changed: %v -> %v", k, before[k], after[k])
		}
	}
	if _, _, sql, _, err := run(t, New(fileStore{path}, sqllex.SQLite), `\n top 3`); err != nil || sql != "SELECT * FROM t LIMIT 3" {
		t.Errorf("read back: %q %v", sql, err)
	}

	// A read-only file in a writable directory: refused, the file as it was.
	if os.Geteuid() != 0 {
		was, _ := os.ReadFile(path)
		os.Chmod(path, 0o400)
		_, _, _, _, err := run(t, h, `\ns four SELECT 4`)
		if err == nil || err.Error() != "config file "+path+" is read-only" {
			t.Errorf("read-only file: %v", err)
		}
		if now, _ := os.ReadFile(path); !bytes.Equal(now, was) {
			t.Error("read-only file changed")
		}
		os.Chmod(path, 0o600)
	}

	// A directory that cannot be written: an error naming the path, the file as it was.
	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		was, _ := os.ReadFile(path)
		dir := filepath.Dir(path)
		os.Chmod(dir, 0o500)
		defer os.Chmod(dir, 0o700)
		_, _, _, _, err := run(t, h, `\ns three SELECT 3`)
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("read-only: %v", err)
		}
		if now, _ := os.ReadFile(path); !bytes.Equal(now, was) {
			t.Error("read-only file changed")
		}
	}

	// A missing explicit path is an error and is not created.
	missing := filepath.Join(t.TempDir(), "nope.toml")
	if _, _, _, _, err := run(t, New(fileStore{missing}, sqllex.SQLite), `\ns a SELECT 1`); err == nil {
		t.Error("missing --config path: no error")
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing path was created: %v", err)
	}
}

// A missing default file is created, with no backup line.
func TestDefaultFileCreated(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("AppData", home)
	path, err := config.DefaultPath()
	if err != nil || !strings.HasPrefix(path, home) {
		t.Skip("default path not under the test home:", path, err)
	}
	if _, notice, _, _, err := run(t, New(fileStore{path}, sqllex.SQLite), `\ns a SELECT 1`); err != nil || notice != "Saved a" {
		t.Fatalf("%q %v", notice, err)
	}
	if m, err := config.ReadTable(path, "named_queries"); err != nil || m["a"] != "SELECT 1" {
		t.Errorf("%v %v", m, err)
	}
}

// Success 7: saved text goes through execute and safety like typed SQL.
func TestSafetyPipeline(t *testing.T) {
	db := filepath.Join(t.TempDir(), "s.db")
	queries := map[string]string{
		"del": "DELETE FROM t", "ins": "INSERT INTO t VALUES (9)", "sel": "SELECT * FROM t",
		"top": "SELECT * FROM t LIMIT $1", "any": "$1",
	}
	for _, c := range []struct {
		name     string
		line     string
		readOnly bool
		answer   bool
		want     error
		asks     int
		rows     int // rows left in t afterwards
	}{
		{"delete declined", `\n del`, false, false, safety.ErrDeclined, 1, 3},
		{"delete confirmed", `\n del`, false, true, nil, 1, 0},
		{"write under read_only", `\n ins`, true, true, safety.ErrReadOnly, 0, 3},
		{"select", `\n sel`, false, false, nil, 0, 3},
		{"argument adds a statement", `\n top "5; DROP TABLE t"`, false, false, safety.ErrDeclined, 1, 3},
		{"argument is a meta line", `\n any '\c db'`, false, true, safety.ErrNotSQL, 0, 3},
	} {
		t.Run(c.name, func(t *testing.T) {
			st := config.Settings{Driver: "sqlite", Database: db, Create: true, ConfirmDestructive: true}
			setup, err := connection.Connect(context.Background(), st, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range []string{"DROP TABLE IF EXISTS t", "CREATE TABLE t (a integer)", "INSERT INTO t VALUES (1), (2), (3)"} {
				if _, err := setup.Session.ExecContext(context.Background(), s); err != nil {
					t.Fatal(err)
				}
			}
			setup.Close()
			st.ReadOnly = c.readOnly
			conn, err := connection.Connect(context.Background(), st, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			asks := 0
			r := execute.New(conn, safety.New(st, func(string) (bool, error) { asks++; return c.answer, nil }), nil)

			_, _, sql, _, err := run(t, New(&fakeStore{m: queries}, sqllex.SQLite), c.line)
			if err != nil {
				t.Fatal(err)
			}
			// The pipeline repl and batch use: split, then every statement through Runner.
			sp := sqllex.NewSplitter(strings.NewReader(sql), sqllex.Env{Dialect: sqllex.SQLite})
			for err == nil {
				var stmt sqllex.Stmt
				if stmt, err = sp.Next(); err == nil {
					_, err = r.Run(context.Background(), stmt, io.Discard, output.Options{Format: output.FormatCSV})
				}
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			var n int
			if qerr := conn.DB.QueryRowContext(context.Background(), "SELECT count(*) FROM t").Scan(&n); qerr != nil {
				t.Fatal(qerr)
			}
			if !errors.Is(err, c.want) || err == nil && c.want != nil || asks != c.asks || n != c.rows {
				t.Errorf("err %v (want %v), %d asks, %d rows", err, c.want, asks, n)
			}
		})
	}
}
