package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// useDefaultDir points os.UserConfigDir at a temp dir and returns DefaultPath.
func useDefaultDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	t.Setenv("AppData", dir)
	p, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" && !strings.HasPrefix(p, dir) {
		t.Skip("cannot redirect the default path")
	}
	return p
}

func resetBackups() { backedUpPaths = map[string]bool{} }

func TestReadTableMissingDefaultIsEmpty(t *testing.T) {
	p := useDefaultDir(t)
	m, err := ReadTable(p, "named_queries")
	if err != nil || len(m) != 0 {
		t.Fatalf("got %v %v", m, err)
	}
	if _, err := ReadTable(filepath.Join(t.TempDir(), "x.toml"), "named_queries"); err == nil {
		t.Fatal("missing explicit path should error")
	}
}

func TestReadTableNonString(t *testing.T) {
	p := writeFile(t, "[named_queries]\nok = \"select 1\"\nbad = 3\n", 0o600)
	_, err := ReadTable(p, "named_queries")
	if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), "named_queries") || !strings.Contains(err.Error(), "bad") {
		t.Fatalf("want error naming file, table and key: %v", err)
	}
	if _, err := ReadTable(writeFile(t, "named_queries = 1\n", 0o600), "named_queries"); err == nil {
		t.Fatal("a non-table should error")
	}
	m, err := ReadTable(writeFile(t, "[main]\ntiming = true\n", 0o600), "named_queries")
	if err != nil || len(m) != 0 {
		t.Fatalf("absent table: %v %v", m, err)
	}
}

func TestWriteTableCreatesDefault(t *testing.T) {
	resetBackups()
	p := useDefaultDir(t)
	backed, err := WriteTable(p, "named_queries", map[string]string{"q": "select 1"})
	if err != nil || backed {
		t.Fatalf("backed=%v err=%v", backed, err)
	}
	m, err := ReadTable(p, "named_queries")
	if err != nil || m["q"] != "select 1" {
		t.Fatalf("read back %v %v", m, err)
	}
	if _, err := os.Stat(p + ".bak"); !os.IsNotExist(err) {
		t.Fatal("no .bak for a new file")
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		dst, _ := os.Stat(filepath.Dir(p))
		if st.Mode().Perm() != 0o600 || dst.Mode().Perm() != 0o700 {
			t.Fatalf("modes file %o dir %o", st.Mode().Perm(), dst.Mode().Perm())
		}
	}
}

func TestWriteTableMissingExplicitPath(t *testing.T) {
	resetBackups()
	useDefaultDir(t)
	p := filepath.Join(t.TempDir(), "sub", "config.toml")
	if _, err := WriteTable(p, "named_queries", map[string]string{"q": "x"}); err == nil {
		t.Fatal("want error")
	}
	if _, err := os.Stat(filepath.Dir(p)); !os.IsNotExist(err) {
		t.Fatal("created something for a missing --config path")
	}
}

func TestWriteTableRefusesReadOnlyFile(t *testing.T) {
	resetBackups()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte("[main]\npager = \"less\"\n"), 0o400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(p, 0o600)
	_, err := WriteTable(p, "named_queries", map[string]string{"q": "x"})
	if err == nil || err.Error() != "config file "+p+" is read-only" {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(p + ".bak"); !os.IsNotExist(err) {
		t.Error("backup written for a refused save")
	}
	if b, _ := os.ReadFile(p); string(b) != "[main]\npager = \"less\"\n" {
		t.Errorf("file changed: %q", b)
	}
}

func TestWriteTableBackupAndOtherTables(t *testing.T) {
	resetBackups()
	orig := "# my comment\n[main]\ntiming = false\nrow_limit = 50\n\n[profile.local]\ndriver = \"postgres\"\nport = 5432\nread_only = true\n\n[named_queries]\nold = \"select 0\"\n"
	p := writeFile(t, orig, 0o600)
	if err := os.WriteFile(p+".bak", []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	backed, err := WriteTable(p, "named_queries", map[string]string{"top": "select * from t limit 10", "esc": "a \"quoted\"\nline"})
	if err != nil || !backed {
		t.Fatalf("first write: backed=%v err=%v", backed, err)
	}
	bak, _ := os.ReadFile(p + ".bak")
	if string(bak) != orig {
		t.Fatalf(".bak = %q", bak)
	}
	f, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if *f.Main.Timing || *f.Main.RowLimit != 50 || *f.Profiles["local"].Driver != "postgres" || *f.Profiles["local"].Port != 5432 || !*f.Profiles["local"].ReadOnly {
		t.Fatalf("other tables changed: %+v", f)
	}
	m, _ := ReadTable(p, "named_queries")
	if len(m) != 2 || m["esc"] != "a \"quoted\"\nline" {
		t.Fatalf("named_queries = %v", m)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
			t.Fatalf("mode changed to %o", st.Mode().Perm())
		}
	}
	// Second write in the same process: no new .bak.
	os.WriteFile(p+".bak", []byte("marker"), 0o600)
	backed, err = WriteTable(p, "named_queries", map[string]string{})
	if err != nil || backed {
		t.Fatalf("second write: backed=%v err=%v", backed, err)
	}
	if bak, _ := os.ReadFile(p + ".bak"); string(bak) != "marker" {
		t.Fatal("second write replaced the .bak")
	}
	if m, _ := ReadTable(p, "named_queries"); len(m) != 0 {
		t.Fatalf("empty write left %v", m)
	}
}

func TestWriteTableRefusesBrokenFile(t *testing.T) {
	resetBackups()
	p := writeFile(t, "[main\n", 0o600)
	if _, err := WriteTable(p, "named_queries", map[string]string{"q": "x"}); err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("want parse error naming the file: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "[main\n" {
		t.Fatal("a broken file was overwritten")
	}
}
