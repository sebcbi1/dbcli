//go:build cli

// These tests run the built binary on SQLite files in a temp dir; no server is needed.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var bin string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "dbcli-cli")
	if err != nil {
		panic(err)
	}
	bin = filepath.Join(dir, "dbcli")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type result struct {
	code           int
	stdout, stderr string
}

// command builds a dbcli process with a clean environment: no DBCLI_*, PG* or
// MYSQL_* variable from the caller leaks in.
func command(t *testing.T, stdin string, env []string, args ...string) *exec.Cmd {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(bin, args...)
	cmd.Env = append([]string{"HOME=" + home, "XDG_CONFIG_HOME=" + home, "APPDATA=" + home,
		"PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}, env...)
	cmd.Stdin = strings.NewReader(stdin)
	return cmd
}

func dbcli(t *testing.T, stdin string, env []string, args ...string) result {
	t.Helper()
	cmd := command(t, stdin, env, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("run: %v", err)
	}
	return result{cmd.ProcessState.ExitCode(), out.String(), errb.String()}
}

// setup returns a config file with the given text and a SQLite path next to it.
func setup(t *testing.T, cfg string) (config, db string) {
	t.Helper()
	dir := t.TempDir()
	config = filepath.Join(dir, "config.toml")
	if err := os.WriteFile(config, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return config, filepath.Join(dir, "t.db")
}

func count(t *testing.T, config, db, table string) string {
	t.Helper()
	r := dbcli(t, "", nil, "--config", config, db, "--format", "csv", "-c", "select count(*) as n from "+table)
	if r.code != 0 {
		t.Fatalf("count: %+v", r)
	}
	return strings.TrimSpace(strings.TrimPrefix(r.stdout, "n\n"))
}

func TestFormats(t *testing.T) {
	config, _ := setup(t, "")
	want := map[string]string{
		"table":      "+---+\n| a |\n|---|\n| 1 |\n+---+\n(1 row)\n",
		"fancy_grid": "╒═══╕\n│ a │\n╞═══╡\n│ 1 │\n╘═══╛\n(1 row)\n",
		"csv":        "a\n1\n",
		"json":       "[\n{\"a\":1}\n]\n",
	}
	for format, w := range want {
		r := dbcli(t, "", nil, "--config", config, ":memory:", "--format", format, "-c", "select 1 as a")
		if r.code != 0 || r.stdout != w || r.stderr != "" {
			t.Errorf("%s: %+v, want stdout %q", format, r, w)
		}
		if strings.IndexByte(r.stdout, 0x1b) >= 0 {
			t.Errorf("%s: escape byte in piped stdout", format)
		}
	}
}

func TestScriptStopsAtFirstError(t *testing.T) {
	config, db := setup(t, "")
	script := "create table t(a int);\ninsert into t values (1);\ninsert into missing values (2);\ninsert into t values (3);\n"
	r := dbcli(t, script, nil, "--config", config, "--create", db)
	if r.code != 1 || !strings.Contains(r.stderr, "ERROR: statement 3, line 3:") {
		t.Fatalf("%+v", r)
	}
	if n := count(t, config, db, "t"); n != "1" {
		t.Errorf("rows = %s, want 1 (earlier statements stay applied, later ones not run)", n)
	}
}

func TestReadOnly(t *testing.T) {
	for _, c := range []struct {
		name, cfg string
		flags     []string
	}{
		{"config", "[main]\nread_only = true\n", nil},
		{"config with --yes", "[main]\nread_only = true\n", []string{"--yes"}},
		{"flag", "", []string{"--read-only"}},
		{"flag with --yes", "", []string{"--read-only", "-y"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			config, db := setup(t, "")
			if r := dbcli(t, "create table t(a int);", nil, "--config", config, "--create", db); r.code != 0 {
				t.Fatalf("create: %+v", r)
			}
			os.WriteFile(config, []byte(c.cfg), 0o600)
			args := append([]string{"--config", config, db, "-c", "insert into t values (1)"}, c.flags...)
			r := dbcli(t, "", nil, args...)
			if r.code != 1 || !strings.Contains(r.stderr, "read-only") {
				t.Errorf("%+v", r)
			}
			if n := count(t, config, db, "t"); n != "0" {
				t.Errorf("rows = %s, want 0", n)
			}
		})
	}
}

func TestDestructiveNeedsYes(t *testing.T) {
	config, db := setup(t, "")
	if r := dbcli(t, "create table t(a int); insert into t values (1);", nil, "--config", config, "--create", db); r.code != 0 {
		t.Fatalf("setup: %+v", r)
	}
	r := dbcli(t, "delete from t;", nil, "--config", config, db)
	if r.code != 1 || !strings.Contains(r.stderr, "not confirmed") || count(t, config, db, "t") != "1" {
		t.Errorf("without --yes: %+v", r)
	}
	r = dbcli(t, "delete from t;", nil, "--config", config, db, "--yes")
	if r.code != 0 || count(t, config, db, "t") != "0" {
		t.Errorf("with --yes: %+v", r)
	}
}

func TestCommandWinsOverStdin(t *testing.T) {
	config, _ := setup(t, "")
	r := dbcli(t, "select 2 as b;", nil, "--config", config, ":memory:", "--format", "csv", "-c", "select 1 as a")
	if r.code != 0 || r.stdout != "a\n1\n" {
		t.Errorf("%+v", r)
	}
}

func TestExitCodes(t *testing.T) {
	config, _ := setup(t, "[profile.local]\ndriver = \"sqlite\"\ndatabase = \":memory:\"\n")
	if r := dbcli(t, "", nil, "--config", config, "nope", "-c", "select 1"); r.code != 2 || !strings.Contains(r.stderr, "local") {
		t.Errorf("missing profile: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "--no-such-flag"); r.code != 2 {
		t.Errorf("bad flag: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "local", "other", "-c", "select 1"); r.code != 2 || !strings.Contains(r.stderr, "got 2 arguments") {
		t.Errorf("two positionals: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "local", "--format", "xml", "-c", "select 1"); r.code != 2 {
		t.Errorf("bad format: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", filepath.Join(t.TempDir(), "missing.toml"), "local", "-c", "select 1"); r.code != 2 {
		t.Errorf("missing --config file: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "-c", "select 1"); r.code != 2 || !strings.Contains(r.stderr, "no database driver") {
		t.Errorf("no driver: %+v", r)
	}
	if r := dbcli(t, "", nil, "--help"); r.code != 0 || !strings.Contains(r.stderr, "usage: dbcli") {
		t.Errorf("--help: %+v", r)
	}
	if r := dbcli(t, "", nil, "--version"); r.code != 0 || r.stdout != "dbcli dev\n" {
		t.Errorf("--version: %+v", r)
	}
	r := dbcli(t, "", nil, "--config", config, "--driver", "postgres", "-h", "127.0.0.1", "-p", "1", "-u", "x", "-d", "x", "-c", "select 1")
	if r.code != 3 {
		t.Errorf("unreachable PostgreSQL: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "local", "-c", "select 1; select nope"); r.code != 1 {
		t.Errorf("failing statement: %+v", r)
	}
	if r := dbcli(t, "", nil, "--config", config, "local", "-c", `\foo`); r.code != 1 || !strings.Contains(r.stderr, `unknown command \foo`) {
		t.Errorf("meta line: %+v", r)
	}
	// A profile from the environment, the positional argument from the config.
	if r := dbcli(t, "", []string{"DBCLI_PROFILE=local"}, "--config", config, "-c", "select 1"); r.code != 0 {
		t.Errorf("DBCLI_PROFILE: %+v", r)
	}
}

func TestOutputFile(t *testing.T) {
	config, _ := setup(t, "")
	out := filepath.Join(t.TempDir(), "out.csv")
	want := dbcli(t, "", nil, "--config", config, ":memory:", "--format", "csv", "-c", "select 1 as a, 'x' as b")
	r := dbcli(t, "", nil, "--config", config, ":memory:", "--format", "csv", "-o", out, "-c", "select 1 as a, 'x' as b")
	b, err := os.ReadFile(out)
	if err != nil || r.code != 0 || r.stdout != "" || string(b) != want.stdout || bytes.IndexByte(b, 0x1b) >= 0 {
		t.Fatalf("file %q err %v run %+v want %q", b, err, r, want.stdout)
	}
	if st, _ := os.Stat(out); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
	// A failing first statement leaves an existing file alone.
	r = dbcli(t, "", nil, "--config", config, ":memory:", "-o", out, "-c", "select nope")
	if b2, _ := os.ReadFile(out); r.code != 1 || !bytes.Equal(b, b2) {
		t.Errorf("file changed after a failed statement: %q", b2)
	}
}

func TestMetaAndSaved(t *testing.T) {
	config, db := setup(t, "[named_queries]\ntop = \"select a from t order by a limit $1\"\n")
	run := func(cmd string) result {
		return dbcli(t, "", nil, "--config", config, db, "--format", "csv", "-c", cmd)
	}
	if r := dbcli(t, "", nil, "--config", config, db, "--create", "-c", "create table t (a int); insert into t values (1), (2), (3)"); r.code != 0 {
		t.Fatalf("fixture: %+v", r)
	}
	if r := run(`\dt`); r.code != 0 || r.stdout != "Schema,Name,Type\nmain,t,table\n" {
		t.Errorf(`\dt: %+v`, r)
	}
	if r := run(`\n top 2`); r.code != 0 || r.stdout != "a\n1\n2\n" {
		t.Errorf(`\n top 2: %+v`, r)
	}
	if r := run(`\x`); r.code != 1 || !strings.Contains(r.stderr, "not available in batch mode") {
		t.Errorf(`\x: %+v`, r)
	}
	if r := run(`\n nope`); r.code != 1 || r.stdout != "" {
		t.Errorf(`\n nope: %+v`, r)
	}
	if r := run(`\ns x select 1`); r.code != 1 || !strings.Contains(r.stderr, "not available in batch mode") {
		t.Errorf(`\ns: %+v`, r)
	}
}

func TestFirstLaunchWritesDefaultConfig(t *testing.T) {
	run := func(env []string) string {
		cmd := command(t, "", nil, "-c", "select 1", ":memory:")
		if env != nil {
			cmd.Env = env
		}
		var errb bytes.Buffer
		cmd.Stderr = &errb
		if err := cmd.Run(); err != nil {
			t.Fatalf("run: %v %s", err, &errb)
		}
		return errb.String()
	}
	first := command(t, "", nil).Env
	msg := run(first)
	path, ok := strings.CutPrefix(strings.TrimSpace(msg), "dbcli: wrote a default config file to ")
	if !ok {
		t.Fatalf("stderr %q", msg)
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Contains(b, []byte("# max_cell_width = 128")) {
		t.Fatalf("file %s: %v", path, err)
	}
	if again := run(first); again != "" {
		t.Fatalf("second launch: %q", again)
	}
	cfg, _ := setup(t, "")
	if out := run(append(command(t, "", nil).Env, "DBCLI_CONFIG="+cfg)); out != "" {
		t.Fatalf("an explicit config must not write the default one: %q", out)
	}
}

func TestSkillShow(t *testing.T) {
	r := dbcli(t, "", nil, "skill", "show")
	if r.code != 0 || !strings.HasPrefix(r.stdout, "---\nname: dbcli\n") || r.stderr != "" {
		t.Errorf("show: code %d stderr %q", r.code, r.stderr)
	}
	if r := dbcli(t, "", nil, "skill", "show", "SKILL.md"); r.code != 0 || !strings.HasPrefix(r.stdout, "---\nname: dbcli\n") {
		t.Errorf("show SKILL.md: %+v", r)
	}
	for _, args := range [][]string{{"skill", "show", "references/nope.md"}, {"skill", "show", "../x"}} {
		if r := dbcli(t, "", nil, args...); r.code != 2 || !strings.Contains(r.stderr, "SKILL.md") {
			t.Errorf("%v: %+v", args, r)
		}
	}
	for _, args := range [][]string{{"skill"}, {"skill", "nope"}, {"skill", "-c", "select 1"}, {"skill", "show", "a", "b"}} {
		if r := dbcli(t, "", nil, args...); r.code != 2 || !strings.Contains(r.stderr, "usage: dbcli skill") {
			t.Errorf("%v: %+v", args, r)
		}
	}
}

// skill never reads the config or creates the default file, and needs no terminal or driver.
func TestSkillLeavesConfigAlone(t *testing.T) {
	home := t.TempDir()
	cmd := command(t, "", []string{"DBCLI_CONFIG=" + filepath.Join(home, "missing.toml"), "HOME=" + home, "XDG_CONFIG_HOME=" + home, "APPDATA=" + home}, "skill", "show")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "name: dbcli") {
		t.Fatalf("%v\n%s", err, out)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("skill show wrote %v", entries)
	}
}

// Only the first argument makes skill a subcommand: --profile skill still selects a profile.
func TestProfileNamedSkill(t *testing.T) {
	config, _ := setup(t, "[profile.skill]\ndriver = \"sqlite\"\ndatabase = \":memory:\"\n")
	if r := dbcli(t, "", nil, "--config", config, "--profile", "skill", "-c", "select 1 as one", "--format", "csv"); r.code != 0 || r.stdout != "one\n1\n" {
		t.Errorf("--profile skill: %+v", r)
	}
}
