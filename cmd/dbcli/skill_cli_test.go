//go:build cli

package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/skill"
)

// shellFields splits a command line the way a POSIX shell would for the cases the skill
// uses: single quotes, double quotes and backslash-free words.
// shortcut: no escapes, variables, pipes or redirects; the examples must not need them.
func shellFields(line string) ([]string, error) {
	var out []string
	var cur strings.Builder
	var quote rune
	in := false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t':
			if in {
				out, in = append(out, cur.String()), false
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if in {
		out = append(out, cur.String())
	}
	return out, nil
}

var fence = regexp.MustCompile("(?s)```sh run( exit=(\\d+))?\n(.*?)```")

// seedShop returns a temp folder holding shop.db, the small database the examples use.
func seedShop(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	seed := command(t, "", nil, "shop.db", "--create", "-c", `
create table orders (id integer primary key, customer text, total numeric, shipped_at text);
insert into orders values (1, 'Ana', 19.90, '2026-01-03'), (2, 'Ben', null, null), (3, 'Ana', 5, '2026-01-04');`)
	seed.Dir = dir
	if out, err := seed.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v\n%s", err, out)
	}
	return dir
}

// outFence is a one-line command block marked `out`, then the stdout it must print.
var outFence = regexp.MustCompile("(?s)```sh run out\n(dbcli [^\n]*)\n```\n\n```text\n(.*?)```")

// TestSkillOutputExamples compares the output shown after a `sh run out` block with the real one.
func TestSkillOutputExamples(t *testing.T) {
	ran := 0
	for _, name := range skill.Files() {
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		b, _ := skill.Read(name)
		for _, m := range outFence.FindAllStringSubmatch(string(b), -1) {
			ran++
			t.Run(name+": "+m[1], func(t *testing.T) {
				args, err := shellFields(strings.TrimPrefix(m[1], "dbcli "))
				if err != nil {
					t.Fatal(err)
				}
				cmd := command(t, "", nil, args...)
				cmd.Dir = seedShop(t)
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				_ = cmd.Run()
				if stdout.String() != m[2] {
					t.Errorf("shown output differs from the real one\nshown:\n%s\nreal:\n%s\nstderr: %s", m[2], &stdout, &stderr)
				}
			})
		}
	}
	if ran < 5 {
		t.Errorf("only %d `sh run out` blocks found; has the fence syntax changed?", ran)
	}
}

// TestSkillExamplesRun runs every `dbcli ...` line of a ```sh run block against a small
// SQLite database in a temp folder, and checks the exit code the block states (0 by default).
func TestSkillExamplesRun(t *testing.T) {
	ran := 0
	for _, name := range skill.Files() {
		if !strings.HasSuffix(name, ".md") {
			continue
		}
		b, _ := skill.Read(name)
		for _, m := range fence.FindAllStringSubmatch(string(b), -1) {
			want := 0
			if m[2] != "" {
				want, _ = strconv.Atoi(m[2])
			}
			for _, line := range strings.Split(m[3], "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				ran++
				t.Run(name+": "+line, func(t *testing.T) {
					rest, ok := strings.CutPrefix(line, "dbcli ")
					if !ok {
						t.Fatalf("a sh run block holds only dbcli commands, got %q", line)
					}
					args, err := shellFields(rest)
					if err != nil {
						t.Fatal(err)
					}
					dir := seedShop(t)
					cmd := command(t, "", nil, args...)
					cmd.Dir = dir
					var stdout, stderr bytes.Buffer
					cmd.Stdout, cmd.Stderr = &stdout, &stderr
					var exit *exec.ExitError
					if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
						t.Fatal(err)
					}
					if code := cmd.ProcessState.ExitCode(); code != want {
						t.Errorf("exit %d, want %d\nstdout: %s\nstderr: %s", code, want, &stdout, &stderr)
					}
				})
			}
		}
	}
	if ran < 3 {
		t.Errorf("only %d runnable example lines found; has the fence syntax changed?", ran)
	}
}

// setupRun runs `dbcli skill setup ...` with home as HOME and cwd as the working folder.
func setupRun(t *testing.T, home, cwd string, args ...string) result {
	t.Helper()
	cmd := command(t, "", []string{"HOME=" + home, "USERPROFILE=" + home, "XDG_CONFIG_HOME=" + home, "APPDATA=" + home},
		append([]string{"skill", "setup"}, args...)...)
	cmd.Dir = cwd
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return result{cmd.ProcessState.ExitCode(), out.String(), errb.String()}
}

func TestSkillSetup(t *testing.T) {
	home := t.TempDir()
	want, _ := skill.Read(skill.Main)
	installed := filepath.Join(home, ".claude", "skills", "dbcli", "SKILL.md")

	r := setupRun(t, home, home, "--agent", "claude")
	if r.code != 0 || !regexp.MustCompile(`claude +installed +`).MatchString(r.stdout) {
		t.Fatalf("first run: %+v", r)
	}
	if got, err := os.ReadFile(installed); err != nil || string(got) != string(want) {
		t.Errorf("installed file: %v, equal to the embedded one: %v", err, string(got) == string(want))
	}
	if show := dbcli(t, "", nil, "skill", "show"); show.stdout != string(want) {
		t.Error("skill show differs from the embedded file")
	}
	if r := setupRun(t, home, home, "--agent", "claude"); r.code != 0 || !strings.Contains(r.stdout, "up to date") {
		t.Errorf("second run: %+v", r)
	}
	// Neither command touched the config: no dbcli folder, no DBCLI_CONFIG.
	if _, err := os.Stat(filepath.Join(home, "dbcli")); !os.IsNotExist(err) {
		t.Errorf("skill setup created a config folder: %v", err)
	}
}

func TestSkillSetupFindsAgents(t *testing.T) {
	home := t.TempDir()
	if r := setupRun(t, home, home); r.code != 2 || !strings.Contains(r.stderr, "no agent found") || !strings.Contains(r.stderr, "codex") {
		t.Errorf("empty home: %+v", r)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("empty home got %v", entries)
	}
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	os.MkdirAll(filepath.Join(home, ".pi"), 0o755)
	r := setupRun(t, home, home)
	if r.code != 0 || !strings.Contains(r.stdout, "codex, pi") || !strings.Contains(r.stdout, "skipped") {
		t.Errorf("found agents: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "dbcli", "SKILL.md")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Error("an agent that was not found got a folder")
	}
}

func TestSkillSetupDryRunWritesNothing(t *testing.T) {
	home := t.TempDir()
	r := setupRun(t, home, home, "--agent", "claude,codex", "--dry-run")
	if r.code != 0 || strings.Count(r.stdout, "would install") != 2 {
		t.Errorf("%+v", r)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("dry run wrote %v", entries)
	}
}

func TestSkillSetupForeignFolder(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude", "skills", "dbcli")
	os.MkdirAll(dir, 0o755)
	mine := filepath.Join(dir, "mine.md")
	os.WriteFile(mine, []byte("mine"), 0o644)
	r := setupRun(t, home, home, "--agent", "claude")
	if r.code != 1 || !strings.Contains(r.stdout, "refused") || !strings.Contains(r.stdout, "--force") {
		t.Errorf("%+v", r)
	}
	if b, _ := os.ReadFile(mine); string(b) != "mine" {
		t.Error("a foreign folder was changed")
	}
	if r := setupRun(t, home, home, "--agent", "claude", "--force"); r.code != 0 || !strings.Contains(r.stdout, "updated") {
		t.Errorf("--force: %+v", r)
	}
}

func TestSkillSetupDirAndProject(t *testing.T) {
	home, repo := t.TempDir(), t.TempDir()
	target := filepath.Join(repo, ".cursor", "skills")
	if r := setupRun(t, home, repo, "--dir", target); r.code != 0 {
		t.Fatalf("--dir: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(target, "dbcli", "SKILL.md")); err != nil {
		t.Error(err)
	}
	if r := setupRun(t, home, repo, "--agent", "claude,codex", "--project"); r.code != 0 {
		t.Fatalf("--project: %+v", r)
	}
	for _, p := range []string{".claude/skills/dbcli/SKILL.md", ".agents/skills/dbcli/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(repo, filepath.FromSlash(p))); err != nil {
			t.Error(err)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("--project wrote into the home: %v", entries)
	}
}

func TestSkillSetupUsageErrors(t *testing.T) {
	home := t.TempDir()
	for _, args := range [][]string{
		{"--agent", "vim"},
		{"--dir", home, "--agent", "claude"},
		{"--dir", home, "--project"},
		{"--no-such-flag"},
		{"extra"},
	} {
		if r := setupRun(t, home, home, args...); r.code != 2 {
			t.Errorf("%v: %+v", args, r)
		}
	}
	if r := setupRun(t, home, home, "--help"); r.code != 0 || !strings.Contains(r.stderr, "--dry-run") {
		t.Errorf("--help: %+v", r)
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("usage errors wrote %v", entries)
	}
}

// Every message troubleshooting.md quotes comes out of the binary with the exit code the file
// states in the same table row.
func TestSkillTroubleshooting(t *testing.T) {
	doc, _ := skill.Read("references/troubleshooting.md")
	text := string(doc)
	cases := []struct {
		args []string
		exit int
		msg  string
	}{
		{[]string{"-c", "select 1"}, 2, "no database driver"},
		{[]string{"nope", "-c", "select 1"}, 2, `unknown profile "nope"`},
		{[]string{"shop.db", "--format", "nope", "-c", "select 1"}, 2, `--format "nope": must be one of`},
		{[]string{"missing.db", "-c", "select 1"}, 3, "does not exist (use --create to create it)"},
		{[]string{"--driver", "postgres", "--host", "127.0.0.1", "--port", "1", "--user", "x", "-c", "select 1"}, 3, "failed to connect"},
		{[]string{"shop.db", "--read-only", "-c", "delete from orders"}, 1, "read-only mode is on"},
		{[]string{"shop.db", "--read-only", "-c", "selec 1"}, 1, "read-only mode is on: SELEC"},
		{[]string{"shop.db", "-c", "delete from orders"}, 1, "not confirmed"},
		{[]string{"shop.db", "--read-only", "-c", "select 'abc"}, 1, "unterminated string, comment or block"},
		{[]string{"shop.db", "-c", `\x`}, 1, "is not available in batch mode"},
		{[]string{"shop.db", "-c", `\zzz`}, 1, `unknown command \zzz`},
		{[]string{"shop.db", "--read-only", "-c", "select * from nope"}, 1, "no such table"},
		{[]string{"shop.db", "--read-only", "-c", "select 1"}, 0, "wrote a default config file to"},
	}
	for _, c := range cases {
		t.Run(c.msg, func(t *testing.T) {
			cmd := command(t, "", nil, c.args...)
			cmd.Dir = seedShop(t)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			var exit *exec.ExitError
			if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
				t.Fatal(err)
			}
			if got := cmd.ProcessState.ExitCode(); got != c.exit {
				t.Errorf("exit %d, want %d\nstderr: %s", got, c.exit, &stderr)
			}
			if !strings.Contains(stderr.String(), c.msg) {
				t.Errorf("stderr lacks %q:\n%s", c.msg, &stderr)
			}
			quoted := "`" + c.msg + "`"
			line := ""
			for _, l := range strings.Split(text, "\n") {
				if strings.Contains(l, quoted) {
					line = l
					break
				}
			}
			switch {
			case line == "":
				t.Errorf("troubleshooting.md does not quote %s", quoted)
			case strings.HasPrefix(line, "|") && !strings.Contains(line, fmt.Sprintf("| %d |", c.exit)):
				t.Errorf("the row for %s does not state exit %d: %s", quoted, c.exit, line)
			}
		})
	}
}
