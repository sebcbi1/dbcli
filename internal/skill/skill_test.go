package skill

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestFilesAndRead(t *testing.T) {
	files := Files()
	if len(files) == 0 || files[0] != Main {
		t.Fatalf("Files() = %v, want SKILL.md first", files)
	}
	for _, f := range files {
		if b, err := Read(f); err != nil || len(b) == 0 {
			t.Errorf("Read(%q): %d bytes, %v", f, len(b), err)
		}
	}
	for _, bad := range []string{"", ".", "nope.md", "../skill.go", "/SKILL.md", "content/SKILL.md", "references"} {
		if _, err := Read(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Read(%q) = %v, want ErrNotFound", bad, err)
		}
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := Read(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// frontMatter splits SKILL.md into its name, description and body.
// shortcut: handles only `name: x` and a folded `description: >-` block; use a YAML parser if the front matter grows.
func frontMatter(t *testing.T, text string) (name, desc, body string) {
	t.Helper()
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		t.Fatal("SKILL.md does not start with ---")
	}
	head, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		t.Fatal("front matter is not closed")
	}
	var words []string
	inDesc := false
	for _, l := range strings.Split(head, "\n") {
		switch {
		case strings.HasPrefix(l, "name: "):
			name = strings.TrimPrefix(l, "name: ")
			inDesc = false
		case l == "description: >-":
			inDesc = true
		case inDesc && strings.HasPrefix(l, "  "):
			words = append(words, strings.TrimSpace(l))
		default:
			t.Errorf("unexpected front matter line %q", l)
		}
	}
	return name, strings.Join(words, " "), body
}

func TestFrontMatter(t *testing.T) {
	name, desc, body := frontMatter(t, read(t, Main))
	if name != "dbcli" {
		t.Errorf("name = %q, want dbcli (the folder name)", name)
	}
	if n := len(desc); n < 1 || n > 1024 {
		t.Errorf("description is %d characters, want 1..1024", n)
	}
	if strings.ContainsAny(desc, "<>") {
		t.Errorf("description has angle brackets: %q", desc)
	}
	if n := strings.Count(body, "\n"); n >= 200 {
		t.Errorf("SKILL.md body is %d lines, want under 200", n)
	}
	if strings.Contains(read(t, Main), "allowed-tools") {
		t.Error("SKILL.md must not pre-approve commands (no allowed-tools)")
	}
}

var link = regexp.MustCompile(`\]\(([^)\s]+)\)`)

func TestLinks(t *testing.T) {
	main := read(t, Main)
	linked := map[string]bool{}
	for _, m := range link.FindAllStringSubmatch(main, -1) {
		if strings.Contains(m[1], "://") {
			continue
		}
		if _, err := Read(m[1]); err != nil {
			t.Errorf("SKILL.md links %q, which is not embedded", m[1])
		}
		linked[m[1]] = true
	}
	for _, f := range Files() {
		switch {
		case f == Main:
		case !strings.HasPrefix(f, "references/"):
			t.Errorf("%s: only references/ may hold more files", f)
		case !linked[f]:
			t.Errorf("%s is not linked from SKILL.md", f)
		default:
			for _, m := range link.FindAllStringSubmatch(read(t, f), -1) {
				if strings.HasSuffix(m[1], ".md") && !strings.Contains(m[1], "://") {
					t.Errorf("%s links %q: references are one level deep", f, m[1])
				}
			}
		}
	}
}

var (
	urlRe      = regexp.MustCompile(`[a-z][a-z0-9+.-]*://[^\s"'<>)` + "`" + `]+`)
	passwordRe = regexp.MustCompile(`(?i)\b(?:password|passwd|pwd)\s*[=:]\s*[^\s<"'` + "`" + `]`)
)

// TestNoSecrets keeps the examples fictional: no password-like value, no real host,
// no path from the author's machine.
func TestNoSecrets(t *testing.T) {
	for _, f := range Files() {
		text := read(t, f)
		for _, l := range passwordRe.FindAllString(text, -1) {
			t.Errorf("%s: password-like value %q", f, l)
		}
		for _, raw := range urlRe.FindAllString(text, -1) {
			u, err := url.Parse(raw)
			if err != nil {
				t.Errorf("%s: unparsable URL %q", f, raw)
				continue
			}
			if _, has := u.User.Password(); has {
				t.Errorf("%s: URL with a password: %q", f, raw)
			}
			switch h := u.Hostname(); {
			case h == "", h == "localhost", h == "127.0.0.1", h == "example.com", strings.HasSuffix(h, ".example.com"):
			default:
				t.Errorf("%s: host %q is not example.com or localhost", f, h)
			}
		}
		for _, bad := range []string{"/home/", "/Users/", "C:\\Users", "sebcbi1"} {
			if strings.Contains(text, bad) {
				t.Errorf("%s: mentions %q", f, bad)
			}
		}
	}
}

// An agent that reads only SKILL.md must be told the eight rules (SPEC-skill.md, Success 5).
func TestRulesPresent(t *testing.T) {
	text := read(t, Main)
	rules, _, _ := strings.Cut(text, "## Quick start")
	for _, want := range []string{
		"`-c",                  // the SQL comes from -c or a file
		"--format json",        // machine-readable output
		"--read-only",          // on every call
		"Never pass `--yes`",   // leave --yes to the user
		"Never put a password", // and passwords
		`\dt`, `\d <table>`,    // look before writing
		"`LIMIT`",   // bound the result
		"exit code", // check the outcome
	} {
		if !strings.Contains(rules, want) {
			t.Errorf("the rules section of SKILL.md lacks %q", want)
		}
	}
}
