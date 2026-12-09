package repl

import (
	"regexp"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
)

var viToken = regexp.MustCompile(`<[a-z+$^-]+>|.`)

// viKeys sends a key script: `<esc>`, `<ctrl+c>` and the like are named keys, every other rune is typed.
func (h *harness) viKeys(script string) *harness {
	for _, tok := range viToken.FindAllString(script, -1) {
		if len(tok) > 2 && tok[0] == '<' {
			h.keys(tok[1 : len(tok)-1])
		} else {
			h.typ(tok)
		}
	}
	return h
}

func viHarness(t *testing.T, paste string) *harness {
	h := newHarness(t, config.Settings{Vi: true}, Backend{Meta: quitter{}})
	if paste != "" {
		h.send(tea.PasteMsg{Content: paste})
	}
	return h
}

func TestViEditing(t *testing.T) {
	for _, tc := range []struct {
		name, paste, keys string
		buf               string
		pos               int // -1: not checked
		normal            bool
	}{
		{"esc moves onto the last character", "select 1", "<esc>", "select 1", 7, true},
		{"esc at the start of a line stays", "", "<esc>", "", 0, true},
		{"0 and $", "foo bar", "<esc>0$", "foo bar", 6, true},
		{"^ skips blanks", "  foo", "<esc>0^", "  foo", 2, true},
		{"w moves by words", "foo bar baz", "<esc>0ww", "foo bar baz", 8, true},
		{"w stops at punctuation", "a.b", "<esc>0w", "a.b", 1, true},
		{"b goes back", "foo bar baz", "<esc>b", "foo bar baz", 8, true},
		{"e goes to the word end", "foo bar", "<esc>0e", "foo bar", 2, true},
		{"x deletes and clamps", "abc", "<esc>x", "ab", 1, true},
		{"count before x", "abcdef", "<esc>03x", "def", 0, true},
		{"count before w", "a b c d", "<esc>02w", "a b c d", 4, true},
		{"dw", "foo bar", "<esc>0dw", "bar", 0, true},
		{"dw on the last word keeps the line break", "foo\nbar", "<esc>k0dw", "\nbar", 0, true},
		{"d2w", "a b c", "<esc>0d2w", "c", 0, true},
		{"2dw", "a b c", "<esc>02dw", "c", 0, true},
		{"cw", "foo bar", "<esc>0cwxyz<esc>", "xyz bar", 2, true},
		{"D", "hello world", "<esc>0wD", "hello ", 5, true},
		{"C", "hello world", "<esc>0wCthere<esc>", "hello there", -1, true},
		{"d$ and d0", "abc def", "<esc>bd0", "def", 0, true},
		{"dd in the middle", "one\ntwo\nthree", "<esc>kdd", "one\nthree", 4, true},
		{"dd on the last line", "a\nb", "<esc>dd", "a", 0, true},
		{"dd on the only line", "abc", "<esc>dd", "", 0, true},
		{"2dd", "a\nb\nc", "<esc>k2dd", "a", 0, true},
		{"g is not a command", "a\nb\nc", "<esc>gg", "a\nb\nc", -1, true},
		{"cc", "abc\ndef", "<esc>ccx<esc>", "abc\nx", -1, true},
		{"yy p", "ab", "<esc>yyp", "ab\nab", 3, true},
		{"yy P", "a\nb", "<esc>yyP", "a\nb\nb", -1, true},
		{"x p", "abc", "<esc>0xp", "bac", 1, true},
		{"yw P", "foo bar", "<esc>0ywP", "foo foo bar", -1, true},
		{"3p", "ab", "<esc>0yl3p", "aaaab", -1, true},
		{"A", "ab", "<esc>Acd<esc>", "abcd", -1, true},
		{"I", "  ab", "<esc>Ix<esc>", "  xab", -1, true},
		{"a", "ab", "<esc>0ax<esc>", "axb", -1, true},
		{"o", "ab", "<esc>ox", "ab\nx", 4, false},
		{"O", "ab", "<esc>Ox", "x\nab", 1, false},
		{"r", "abc", "<esc>0rx", "xbc", 0, true},
		{"2r", "abc", "<esc>02rx", "xxc", -1, true},
		{"r past the end does nothing", "abc", "<esc>$2rx", "abc", 2, true},
		{"~", "abc", "<esc>0~~", "ABc", 2, true},
		{"f", "a,b,c", "<esc>0f,", "a,b,c", 1, true},
		{"2f", "a,b,c", "<esc>02f,", "a,b,c", 3, true},
		{"F", "a,b,c", "<esc>F,", "a,b,c", 3, true},
		{"df", "a,b,c", "<esc>0df,", "b,c", 0, true},
		{"dt", "a,b,c", "<esc>0dt,", ",b,c", 0, true},
		{"missing f target", "abc", "<esc>0fz", "abc", 0, true},
		{"j and k between lines", "ab\ncd", "<esc>k", "ab\ncd", 1, true},
		{"0 and $ on the second line", "ab\ncd", "<esc>0", "ab\ncd", 3, true},
		{"letters that are not commands insert nothing", "ab", "<esc>zq", "ab", 1, true},
		{"u undoes x", "hello", "<esc>xu", "hello", -1, true},
		{"u undoes a whole insert session", "", "abc<esc>u", "", -1, true},
		{"u undoes dd", "a\nb", "<esc>ddu", "a\nb", -1, true},
		{"u twice goes back two changes", "abc", "<esc>0xxuu", "abc", -1, true},
		{"i then typing", "ac", "<esc>ib", "abc", -1, false},
		{"esc and an unknown key keeps the mode", "ab", "<esc><esc>", "ab", 1, true},
		{"a pending operator is cancelled by esc", "abc", "<esc>0d<esc>x", "bc", -1, true},
		{"alt+key replays esc and the key", "foo bar", "<alt+b>", "foo bar", 4, true},
		{"alt+shift+key replays a capital", "ab", "<alt+shift+a>cd", "abcd", -1, false},
		{"alt+$ replays $", "ab cd", "<alt+$>", "ab cd", 4, true},
		{"ctrl+d in normal mode deletes like x", "abc", "<esc>0<ctrl+d>", "bc", 0, true},
		{"dj does nothing", "a\nb", "<esc>kdj", "a\nb", -1, true},
	} {
		h := viHarness(t, tc.paste).viKeys(tc.keys)
		if h.m.ed.buf != tc.buf || (tc.pos >= 0 && h.m.ed.pos != tc.pos) || h.m.vi.normal != tc.normal {
			t.Errorf("%s: %q keys %q\n got buf %q pos %d normal %v\nwant buf %q pos %d normal %v",
				tc.name, tc.paste, tc.keys, h.m.ed.buf, h.m.ed.pos, h.m.vi.normal, tc.buf, tc.pos, tc.normal)
		}
	}
}

func TestViEnterSubmitsAndResets(t *testing.T) {
	h := viHarness(t, "select 1").viKeys("<esc><enter>")
	if h.m.vi.normal || h.m.ed.buf != "" || len(h.m.vi.undo) != 0 {
		t.Errorf("after Enter: normal %v buf %q undo %d", h.m.vi.normal, h.m.ed.buf, len(h.m.vi.undo))
	}
	if !h.m.busy && len(h.printed) == 0 {
		t.Error("Enter in normal mode did not submit")
	}
}

func TestViHugeCountIsBounded(t *testing.T) {
	h := viHarness(t, "ab").viKeys("<esc>yl99999999999999999999p")
	if got := len(h.m.ed.buf); got != 2+maxCount {
		t.Errorf("buffer is %d bytes, want %d", got, 2+maxCount)
	}
	h = viHarness(t, "a b").viKeys("<esc>0999999999999999999w")
	if h.m.ed.pos != 2 {
		t.Errorf("huge w count: pos %d", h.m.ed.pos)
	}
}

func TestViRegisterSurvivesSubmit(t *testing.T) {
	h := viHarness(t, "select 1").viKeys("<esc>yy<enter>")
	h.viKeys("<esc>p")
	if h.m.ed.buf != "\nselect 1" {
		t.Errorf("after a submit the register was lost: %q", h.m.ed.buf)
	}
}

func TestViCtrlC(t *testing.T) {
	h := viHarness(t, "abc").viKeys("<esc><ctrl+c>")
	if h.m.vi.normal || h.m.ed.buf != "" {
		t.Errorf("one Ctrl+C: normal %v buf %q", h.m.vi.normal, h.m.ed.buf)
	}
	h = viHarness(t, "").viKeys("<esc><ctrl+c><ctrl+c>")
	if !h.m.quitting {
		t.Error("two Ctrl+C in normal mode do not exit")
	}
	h = viHarness(t, "").viKeys("<esc><ctrl+d>")
	if !h.m.quitting {
		t.Error("Ctrl+D on an empty buffer in normal mode does not exit")
	}
}

func TestViEscClosesPopup(t *testing.T) {
	h := viHarness(t, "ab")
	h.m.pop.open = true
	h.keys("esc")
	if h.m.pop.open || !h.m.vi.normal {
		t.Errorf("popup open %v normal %v", h.m.pop.open, h.m.vi.normal)
	}
}

func TestViHistoryAtTheEdges(t *testing.T) {
	h := viHarness(t, "")
	h.m.hist.entries = []string{"select 1", "select 2"}
	h.m.hist.at = 2
	h.viKeys("<esc>k")
	if h.m.ed.buf != "select 2" || h.m.ed.pos != 7 {
		t.Errorf("k: %q %d", h.m.ed.buf, h.m.ed.pos)
	}
	h.viKeys("k")
	if h.m.ed.buf != "select 1" {
		t.Errorf("k again: %q", h.m.ed.buf)
	}
	h.viKeys("j")
	if h.m.ed.buf != "select 2" {
		t.Errorf("j: %q", h.m.ed.buf)
	}
}

func TestViCursorShape(t *testing.T) {
	h := viHarness(t, "ab")
	if s := h.m.view().Cursor.Shape; s != tea.CursorBar {
		t.Errorf("insert mode: shape %v", s)
	}
	h.keys("esc")
	if s := h.m.view().Cursor.Shape; s != tea.CursorBlock {
		t.Errorf("normal mode: shape %v", s)
	}
}

// Without the setting Esc only closes the popup and every key behaves as before.
func TestViOffChangesNothing(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{Meta: quitter{}})
	h.typ("ab").keys("esc").typ("cd")
	if h.m.ed.buf != "abcd" || h.m.vi.normal || len(h.m.vi.undo) != 0 {
		t.Errorf("buf %q normal %v undo %d", h.m.ed.buf, h.m.vi.normal, len(h.m.vi.undo))
	}
	h.keys("alt+b")
	if h.m.ed.pos != 0 {
		t.Errorf("alt+b should still move a word: pos %d", h.m.ed.pos)
	}
}
