package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/meta"
	"github.com/sebcbi1/dbcli/internal/skill"
)

// An agent obeys SKILL.md, so every exit code the program returns must be in its table.
func TestSkillListsExitCodes(t *testing.T) {
	b, err := skill.Read(skill.Main)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{0, 1, exitUsage, exitConnect, 130} {
		if !strings.Contains(string(b), fmt.Sprintf("| %d |", code)) {
			t.Errorf("SKILL.md has no exit code table row for %d", code)
		}
	}
}

func readRef(t *testing.T, name string) string {
	t.Helper()
	b, err := skill.Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every flag the program prints in --help is in cli.md, long and short.
func TestSkillCLIListsFlags(t *testing.T) {
	cli := readRef(t, "references/cli.md")
	var help bytes.Buffer
	_, _ = parseFlags([]string{"--help"}, &help)
	flagLine := regexp.MustCompile(`(?m)^  -([A-Za-z-]+)`)
	found := flagLine.FindAllStringSubmatch(help.String(), -1)
	if len(found) < 10 {
		t.Fatalf("read only %d flags from --help:\n%s", len(found), &help)
	}
	for _, m := range found {
		want := "`-" + m[1] + "`"
		if len(m[1]) > 1 {
			want = "`--" + m[1]
		}
		if !strings.Contains(cli, want) {
			t.Errorf("cli.md does not mention flag %s", want)
		}
	}
}

// Every environment variable the config package reads is in cli.md.
func TestSkillCLIListsEnvironment(t *testing.T) {
	cli := readRef(t, "references/cli.md")
	files, _ := filepath.Glob("../../internal/config/*.go")
	name := regexp.MustCompile(`"((?:DBCLI|PG|MYSQL)_?[A-Z_]*)"`)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range name.FindAllStringSubmatch(string(b), -1) {
			seen++
			if !strings.Contains(cli, "`"+m[1]+"`") {
				t.Errorf("cli.md does not mention %s (read in %s)", m[1], filepath.Base(f))
			}
		}
	}
	if seen < 20 {
		t.Errorf("found only %d variable names in internal/config; did the pattern break?", seen)
	}
}

// Every key a config file may hold is in config.md.
func TestSkillConfigListsKeys(t *testing.T) {
	cfg := readRef(t, "references/config.md")
	n := 0
	for _, typ := range []reflect.Type{reflect.TypeOf(config.MainSection{}), reflect.TypeOf(config.Section{})} {
		for _, key := range tomlKeys(typ) {
			n++
			if !strings.Contains(cfg, "`"+key+"`") {
				t.Errorf("config.md does not mention the key %s", key)
			}
		}
	}
	if n < 30 {
		t.Errorf("found only %d toml keys; did the reflection break?", n)
	}
}

func tomlKeys(typ reflect.Type) []string {
	var keys []string
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		if f.Anonymous {
			keys = append(keys, tomlKeys(f.Type)...)
		} else if tag := f.Tag.Get("toml"); tag != "" && tag != "-" {
			keys = append(keys, strings.Split(tag, ",")[0])
		}
	}
	return keys
}

// Every command and alias in the meta table, and the saved-query commands, are in meta-commands.md.
func TestSkillMetaCommandsListed(t *testing.T) {
	doc := readRef(t, "references/meta-commands.md")
	names := []string{`\n`, `\ns`, `\ns!`, `\nd`} // saved-query commands, owned by internal/saved
	for _, c := range meta.Commands() {
		names = append(names, c.Name)
		names = append(names, c.Aliases...)
	}
	if len(names) < 16 {
		t.Fatalf("only %d command names; did meta.Commands change?", len(names))
	}
	for _, n := range names {
		if !strings.Contains(doc, "`"+n+"`") {
			t.Errorf("meta-commands.md does not mention %s", n)
		}
	}
}

// The commands the file says fail in a script do fail, and the ones it says work do not.
func TestSkillMetaBatchClaims(t *testing.T) {
	doc := readRef(t, "references/meta-commands.md")
	_, after, _ := strings.Cut(doc, "## Commands that fail in a script")
	failing, _, _ := strings.Cut(after, "## Saved queries")
	for _, c := range meta.Commands() {
		inFailing := strings.Contains(failing, "`"+c.Name+"`")
		if c.Batch && inFailing {
			t.Errorf("%s works in batch but meta-commands.md lists it as failing", c.Name)
		}
		if !c.Batch && !inFailing {
			t.Errorf("%s fails in batch but is not in the failing table of meta-commands.md", c.Name)
		}
	}
}

// Messages the binary cannot be made to print here (a lost connection, a terminal-only run) are
// quoted in troubleshooting.md and must still exist in the source that prints them.
func TestSkillTroubleshootingSourceMessages(t *testing.T) {
	doc := readRef(t, "references/troubleshooting.md")
	for _, c := range []struct {
		file  string
		parts []string // the message, as the pieces the source builds it from
	}{
		{"../../internal/execute/execute.go", []string{"connection lost", "(session state such as SET, USE, transactions and temp tables is gone)"}},
		{"batch.go", []string{"interactive mode needs a terminal; use -c or pipe a script"}},
	} {
		src, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range c.parts {
			if !strings.Contains(string(src), p) {
				t.Errorf("%s no longer holds %q", c.file, p)
			}
		}
		if msg := strings.Join(c.parts, " "); !strings.Contains(doc, msg) {
			t.Errorf("troubleshooting.md does not quote %q", msg)
		}
	}
}
