//go:build cli

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const profilesConfig = `
[main]
default_profile = "zeta"
[profile.zeta]
driver = "postgres"
password = "s3cret-zeta"
[profile.alpha]
driver = "sqlite"
database = "a.db"
[profile.prod-ssh]
driver = "mysql"
password = "s3cret-ssh"
`

func TestListProfiles(t *testing.T) {
	config, _ := setup(t, profilesConfig)
	// -c and a stdin that would be read forever must not matter: the flag exits first.
	r := dbcli(t, "select 1", nil, "--config", config, "--list-profiles", "-c", "select 1")
	if r.code != 0 || r.stdout != "alpha\nprod-ssh\nzeta\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if strings.Contains(r.stdout+r.stderr, "s3cret") {
		t.Errorf("a password leaked: %+v", r)
	}
	// DBCLI_CONFIG works as for any run.
	r = dbcli(t, "", []string{"DBCLI_CONFIG=" + config}, "--list-profiles")
	if r.code != 0 || r.stdout != "alpha\nprod-ssh\nzeta\n" {
		t.Errorf("DBCLI_CONFIG: %+v", r)
	}
}

func TestListProfilesNone(t *testing.T) {
	config, _ := setup(t, "[main]\n")
	if r := dbcli(t, "", nil, "--config", config, "--list-profiles"); r.code != 0 || r.stdout != "" {
		t.Errorf("empty config: %+v", r)
	}
	// An explicit path that is missing is an error; the default file is only read, never written.
	missing := filepath.Join(t.TempDir(), "nope.toml")
	if r := dbcli(t, "", nil, "--config", missing, "--list-profiles"); r.code != 2 || !strings.Contains(r.stderr, missing) {
		t.Errorf("missing --config: %+v", r)
	}
	home := t.TempDir()
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "APPDATA=" + home}
	if r := dbcli(t, "", env, "--list-profiles"); r.code != 0 || r.stdout != "" || r.stderr != "" {
		t.Errorf("no default file: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, "dbcli")); !os.IsNotExist(err) {
		t.Errorf("--list-profiles created %s/dbcli (%v)", home, err)
	}
}

// --preview-themes needs no config, no database and no stdin; it is coloured even though stdout is a pipe.
func TestPreviewThemesBinary(t *testing.T) {
	r := dbcli(t, "", nil, "--config", filepath.Join(t.TempDir(), "absent.toml"), "--preview-themes")
	if r.code != 0 || !strings.Contains(r.stdout, `theme = "monokai"`) || !strings.Contains(r.stdout, "\x1b[") {
		t.Errorf("exit %d, stderr %q, %d bytes of stdout", r.code, r.stderr, len(r.stdout))
	}
	r = dbcli(t, "", []string{"NO_COLOR=1"}, "--preview-themes")
	if r.code != 0 || strings.Contains(r.stdout, ";38;2;") {
		t.Errorf("NO_COLOR: exit %d, colour in output", r.code)
	}
}
