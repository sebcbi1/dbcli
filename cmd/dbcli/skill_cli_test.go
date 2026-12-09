//go:build cli

package main

import (
	"bytes"
	"errors"
	"os/exec"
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
					dir := t.TempDir()
					seed := command(t, "", nil, "shop.db", "--create", "-c", `
create table orders (id integer primary key, customer text, total numeric, shipped_at text);
insert into orders values (1, 'Ana', 19.90, '2026-01-03'), (2, 'Ben', null, null), (3, 'Ana', 5, '2026-01-04');`)
					seed.Dir = dir
					if out, err := seed.CombinedOutput(); err != nil {
						t.Fatalf("seed: %v\n%s", err, out)
					}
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
