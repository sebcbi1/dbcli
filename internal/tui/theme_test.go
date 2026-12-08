package tui

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"
)

var sgr = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

// hasColour reports whether s holds an SGR foreground or background colour parameter.
func hasColour(s string) bool {
	for _, seq := range sgr.FindAllStringSubmatch(s, -1) {
		for _, p := range strings.Split(seq[1], ";") {
			if len(p) == 2 && (p[0] == '3' || p[0] == '4' || p[0] == '9') || len(p) == 3 && p[:2] == "10" {
				return true
			}
		}
	}
	return false
}

func TestNewThemeEveryName(t *testing.T) {
	modes := append([]string{"auto", "dark", "light", "none"}, styles.Names()...)
	for _, m := range modes {
		for _, dark := range []bool{true, false} {
			if _, err := NewTheme(m, dark); err != nil {
				t.Errorf("NewTheme(%q, %v): %v", m, dark, err)
			}
		}
	}
}

func TestNewThemeUnknown(t *testing.T) {
	_, err := NewTheme("not-a-theme", true)
	if err == nil || !strings.Contains(err.Error(), `"not-a-theme"`) {
		t.Fatalf("err = %v, want one naming the value", err)
	}
}

func TestNewThemeRoles(t *testing.T) {
	mono, _ := NewTheme("dark", false)
	want := styles.Get("monokai").Get(chroma.Keyword).Colour.String()
	if got := hex(mono.Keyword); got != want {
		t.Errorf("dark keyword = %s, want monokai's %s", got, want)
	}
	if !mono.Header.GetBold() || !mono.Null.GetItalic() {
		t.Error("header must be bold and null italic")
	}
	auto, _ := NewTheme("auto", true)
	if hex(auto.Keyword) != want {
		t.Error("auto on a dark background must be monokai")
	}
	light, _ := NewTheme("auto", false)
	if got, w := hex(light.Keyword), styles.Get("github").Get(chroma.Keyword).Colour.String(); got != w {
		t.Errorf("auto on a light background keyword = %s, want github's %s", got, w)
	}
	if out := mono.Output(); hex(out.Header) != want || !out.Header.GetBold() {
		t.Error("Output must carry the header style")
	}
	if !hasColour(mono.Keyword.Render("select")) {
		t.Error("a colour theme must render colour")
	}
}

func TestNewThemeNone(t *testing.T) {
	n, err := NewTheme("none", true)
	if err != nil {
		t.Fatal(err)
	}
	all := []string{
		n.Prompt.Render("x"), n.Header.Render("x"), n.Border.Render("x"), n.Null.Render("x"),
		n.Number.Render("x"), n.String.Render("x"), n.Error.Render("x"), n.Keyword.Render("x"), n.Comment.Render("x"),
	}
	for i, s := range all {
		if hasColour(s) {
			t.Errorf("role %d renders colour: %q", i, s)
		}
	}
	if !n.Header.GetBold() || !strings.Contains(n.Header.Render("h"), "\x1b[1m") {
		t.Errorf("none header must stay bold: %q", n.Header.Render("h"))
	}
	if n.Null.GetItalic() || n.Keyword.GetBold() {
		t.Error("none keeps only bold header and underline")
	}
}

func hex(s lipgloss.Style) string {
	r, g, b, _ := s.GetForeground().RGBA()
	return fmt.Sprintf("#%02x%02x%02x", r>>8, g>>8, b>>8)
}

func TestShowControls(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"a\x01b", "a\u2401b"},
		{"\x00\x1b", "\u2400\u241b"},
		{"\x7f", "\u2421"},
		{"\u0085", "\ufffd"},
		{"\u009f", "\ufffd"},
		{"a\xffb", "a\ufffdb"},
		{"\xe2\x82", "\ufffd\ufffd"}, // truncated sequence: one U+FFFD per byte
		{"line\n\tend", "line\n\tend"},
		{"日本語 ü", "日本語 ü"},
		{"\ufffd", "\ufffd"},
	} {
		got := ShowControls(c.in)
		if got != c.want {
			t.Errorf("ShowControls(%q) = %q, want %q", c.in, got, c.want)
		}
		if utf8.ValidString(c.in) && utf8.RuneCountInString(got) != utf8.RuneCountInString(c.in) {
			t.Errorf("ShowControls(%q) changed the rune count", c.in)
		}
	}
}
