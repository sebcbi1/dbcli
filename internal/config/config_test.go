package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeFile(t *testing.T, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadMissingDefaultIsEmpty(t *testing.T) {
	f, err := Load(filepath.Join(t.TempDir(), "nope.toml"), false)
	if err != nil {
		t.Fatalf("missing default file: %v", err)
	}
	if len(f.Profiles) != 0 || len(f.Warnings) != 0 {
		t.Fatalf("want empty file, got %+v", f)
	}
}

func TestLoadMissingExplicitErrors(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope.toml")
	_, err := Load(p, true)
	if err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("want error naming %s, got %v", p, err)
	}
}

func TestLoadValid(t *testing.T) {
	f, err := Load("testdata/valid.toml", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := *f.Main.Timing; got != true {
		t.Errorf("main.timing = %v", got)
	}
	if *f.Main.DefaultProfile != "local" || *f.Main.ConfirmDestructive != false {
		t.Errorf("main = %+v", f.Main)
	}
	p, ok := f.Profiles["prod-ssh"]
	if !ok || *p.Driver != "mysql" || *p.SSHPort != 22 {
		t.Errorf("profile prod-ssh = %+v", p)
	}
	if len(f.Warnings) != 0 {
		t.Errorf("warnings: %v", f.Warnings)
	}
}

func TestLoadErrorsNameKeyOrLineAndFile(t *testing.T) {
	for _, tc := range []struct{ file, want string }{
		{"testdata/wrong_type.toml", "timing"},
		{"testdata/syntax.toml", "line 3"},
		{"testdata/bad_format.toml", "output_format"},
		{"testdata/bad_port.toml", "port"},
		{"testdata/bad_timeout.toml", "connect_timeout"},
		{"testdata/bad_row_limit.toml", "row_limit"},
		{"testdata/bad_max_cell_width.toml", "max_cell_width"},
	} {
		_, err := Load(tc.file, true)
		if err == nil {
			t.Errorf("%s: want error", tc.file)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), tc.file) {
			t.Errorf("%s: error %q should name %q and the file", tc.file, err, tc.want)
		}
	}
}

func TestLoadUnknownKeysWarn(t *testing.T) {
	f, err := Load("testdata/unknown.toml", true)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(f.Warnings, "\n")
	for _, k := range []string{"main.colour", "profile.a.confirm_destructive", "extra"} {
		if !strings.Contains(all, k) {
			t.Errorf("no warning for %s in %q", k, all)
		}
	}
	if strings.Contains(all, "named_queries") {
		t.Errorf("named_queries belongs to saved-queries, must not warn: %q", all)
	}
}

func TestLoadLoosePermissionWarning(t *testing.T) {
	p := writeFile(t, "[profile.a]\npassword = \"s3cret\"\n", 0o644)
	if err := os.Chmod(p, 0o644); err != nil { // umask may have cleared bits
		t.Fatal(err)
	}
	f, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	warned := strings.Contains(strings.Join(f.Warnings, "\n"), "chmod 600")
	if runtime.GOOS == "windows" {
		if warned {
			t.Fatal("no permission warning on Windows")
		}
		return
	}
	if !warned {
		t.Fatalf("want chmod warning, got %v", f.Warnings)
	}
	if strings.Contains(strings.Join(f.Warnings, ""), "s3cret") {
		t.Fatal("warning leaks the password")
	}
	// 0600 or no password: no warning.
	for _, tc := range []struct {
		body string
		mode os.FileMode
	}{{"[profile.a]\npassword = \"x\"\n", 0o600}, {"[profile.a]\nhost = \"x\"\n", 0o644}} {
		p := writeFile(t, tc.body, tc.mode)
		os.Chmod(p, tc.mode)
		f, err := Load(p, true)
		if err != nil || len(f.Warnings) != 0 {
			t.Errorf("mode %o body %q: warnings %v err %v", tc.mode, tc.body, f.Warnings, err)
		}
	}
}

func TestDefaultPath(t *testing.T) {
	dir, err := os.UserConfigDir()
	if err != nil {
		t.Skip("no user config dir:", err)
	}
	got, err := DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "dbcli", "config.toml"); got != want {
		t.Fatalf("DefaultPath = %q, want %q", got, want)
	}
	switch runtime.GOOS {
	case "windows":
		if !strings.HasSuffix(got, `\dbcli\config.toml`) {
			t.Errorf("windows path %q", got)
		}
	case "darwin":
		if !strings.Contains(got, "Library/Application Support/dbcli") {
			t.Errorf("darwin path %q", got)
		}
	default:
		if !strings.HasSuffix(got, "/dbcli/config.toml") {
			t.Errorf("unix path %q", got)
		}
	}
}

func TestLoadURLKey(t *testing.T) {
	// a password inside the url counts as a password in the file
	p := writeFile(t, "[profile.a]\nurl = \"postgres://u:s3cret@h/d\"\n", 0o644)
	os.Chmod(p, 0o644)
	f, err := Load(p, true)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && !strings.Contains(strings.Join(f.Warnings, "\n"), "chmod 600") {
		t.Errorf("want chmod warning for a password in the url, got %v", f.Warnings)
	}
	// a bad url is an error naming the table and key, never the url text
	p = writeFile(t, "[profile.a]\nurl = \"oracle://u:s3cret@h/d\"\n", 0o600)
	_, err = Load(p, true)
	if err == nil || !strings.Contains(err.Error(), "[profile.a] url") || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("bad url: %v", err)
	}
}
