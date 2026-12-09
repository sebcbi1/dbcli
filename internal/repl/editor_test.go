package repl

import (
	"strings"
	"testing"
)

// ed builds an editor from text where | marks the cursor.
func ed(s string) *editor {
	i := strings.Index(s, "|")
	return &editor{buf: s[:i] + s[i+1:], pos: i}
}

func (e *editor) String() string { return e.buf[:e.pos] + "|" + e.buf[e.pos:] }

func TestEditorKeys(t *testing.T) {
	for _, tc := range []struct{ in, key, want string }{
		{"ab|c", "left", "a|bc"},
		{"|abc", "left", "|abc"},
		{"a表|c", "left", "a|表c"},
		{"a|表c", "right", "a表|c"},
		{"a|表c", "ctrl+f", "a表|c"},
		{"abc|", "right", "abc|"},
		{"a\xff|b", "ctrl+b", "a|\xffb"},
		{"select foo_bar|", "alt+b", "select |foo_bar"},
		{"select foo, |bar", "ctrl+left", "select |foo, bar"},
		{"|select foo", "alt+f", "select| foo"},
		{"select| 表格 x", "ctrl+right", "select 表格| x"},
		{"a\nbc|d", "home", "a\n|bcd"},
		{"a\nbc|d\ne", "ctrl+e", "a\nbcd|\ne"},
		{"a\n|b", "ctrl+a", "a\n|b"},
		{"a表|c", "backspace", "a|c"},
		{"a\n|b", "ctrl+h", "a|b"},
		{"a|表c", "delete", "a|c"},
		{"ab|", "delete", "ab|"},
		{"a|bc\nd", "ctrl+k", "a|\nd"},
		{"abc|\nd", "ctrl+k", "abc|d"},
		{"x\nab|c", "ctrl+u", "x\n|c"},
		{"select foo|", "ctrl+w", "select |"},
		{"select foo, |", "ctrl+w", "select |"},
	} {
		e := ed(tc.in)
		known, changed := e.edit(tc.key)
		if !known || e.String() != tc.want {
			t.Errorf("%q %s: got %q known=%v, want %q", tc.in, tc.key, e.String(), known, tc.want)
		}
		if changed != (strings.ReplaceAll(tc.in, "|", "") != e.buf) {
			t.Errorf("%q %s: changed=%v", tc.in, tc.key, changed)
		}
	}
	if known, _ := ed("|").edit("f1"); known {
		t.Error("f1 is not an editing key")
	}
}

func TestEditorVertical(t *testing.T) {
	for _, tc := range []struct {
		in   string
		dir  int
		want string
		ok   bool
	}{
		{"abc\nde|f", -1, "ab|c\ndef", true},
		{"a\nde|f", -1, "a|\ndef", true},
		{"ab|c\ndef", 1, "abc\nde|f", true},
		{"abcd|\nx", 1, "abcd\nx|", true},
		{"表格x\nabc|d", -1, "表|格x\nabcd", true}, // column 3 falls inside 格: stop before it
		{"ab|c", -1, "ab|c", false},
		{"ab|c", 1, "ab|c", false},
		{"\tx\nabcd|", -1, "\t|x\nabcd", true},
	} {
		e := ed(tc.in)
		ok := e.vertical(tc.dir)
		if ok != tc.ok || e.String() != tc.want {
			t.Errorf("%q %d: got %q %v, want %q %v", tc.in, tc.dir, e.String(), ok, tc.want, tc.ok)
		}
	}
}

func TestColumn(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"表格", 4},
		{"\t", 4},
		{"a\t", 4},
		{"abcd\t", 8},
		{"表格\tx", 9},
		{"\x01\x1b\xff", 3},
	} {
		if got := column(tc.in); got != tc.want {
			t.Errorf("column(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	e := ed("ab\n表|c")
	if e.row() != 1 || e.col() != 2 {
		t.Errorf("row, col = %d, %d", e.row(), e.col())
	}
}

func TestExpandTabs(t *testing.T) {
	plain := "a\tb表\tc"
	styled := "\x1b[1ma\x1b[0m\tb表\tc"
	if got, want := expandTabs(plain, styled), "\x1b[1ma\x1b[0m   b表 c"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := expandTabs("abc", "\x1b[1mabc"); got != "\x1b[1mabc" {
		t.Errorf("no tab: %q", got)
	}
}
