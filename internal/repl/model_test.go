package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

type fakeRunner struct {
	got  []string
	bad  string // statements starting with it fail
	opts []output.Options
}

func (f *fakeRunner) Run(_ context.Context, st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
	f.got = append(f.got, st.Text)
	f.opts = append(f.opts, o)
	if f.bad != "" && strings.HasPrefix(st.Text, f.bad) {
		return execute.Result{}, errors.New("bad statement")
	}
	fmt.Fprintf(w, "out:%s\n", st.Text)
	return execute.Result{}, nil
}

func (f *fakeRunner) Interrupt(context.Context) error { return nil }

// words completes the word before the cursor from a fixed list.
type words []Item

func (ws words) Complete(src string, cursor int) Completion {
	start := cursor
	for start > 0 {
		r, n := utf8.DecodeLastRuneInString(src[:start])
		if !isWord(r) {
			break
		}
		start -= n
	}
	c := Completion{Start: start}
	for _, it := range ws {
		if strings.HasPrefix(it.Text, src[start:cursor]) {
			c.Items = append(c.Items, it)
		}
	}
	return c
}

type quitter struct{}

func (quitter) Run(_ context.Context, line string, _ *Session, out io.Writer) (MetaResult, bool, error) {
	switch line {
	case `\q`:
		return MetaResult{Quit: true}, true, nil
	case `\dt`:
		io.WriteString(out, "tables\n")
		return MetaResult{}, true, nil
	}
	return MetaResult{}, false, nil
}

// harness drives the model synchronously: every command runs at once and its
// message is fed back, batches and sequences in order.
type harness struct {
	t       *testing.T
	m       model
	run     *fakeRunner
	printed []string
	paged   []string // pager:text per hand-off
	quit    bool
	closes  int
}

func newHarness(t *testing.T, s config.Settings, be Backend) *harness {
	t.Helper()
	th, err := tui.NewTheme("none", true)
	if err != nil {
		t.Fatal(err)
	}
	if s.Prompt == "" {
		s.Prompt = "> " // config's default template is \u@\h:\d\t> ; tests keep scrollback short
	}
	h := &harness{t: t, run: &fakeRunner{}}
	if be.Runner == nil {
		be.Runner = h.run
	}
	be.Close = func() error { h.closes++; return nil }
	h.m = newModel(s, Deps{Theme: th}, be)
	h.m.println = func(s string) tea.Cmd { h.printed = append(h.printed, s); return nil }
	h.m.exec = func(run func() error, done func(error) tea.Msg) tea.Cmd { return func() tea.Msg { return done(run()) } }
	h.m.page = func(pager, text string) error { h.paged = append(h.paged, pager+":"+text); return nil }
	return h
}

func (h *harness) send(msgs ...tea.Msg) *harness {
	for _, msg := range msgs {
		if _, ok := msg.(tea.QuitMsg); ok {
			h.quit = true
			continue
		}
		nm, cmd := h.m.Update(msg)
		h.m = nm.(model)
		h.exec(cmd)
	}
	return h
}

func (h *harness) exec(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
		for i := range v.Len() {
			h.exec(v.Index(i).Interface().(tea.Cmd))
		}
		return
	}
	if msg != nil {
		h.send(msg)
	}
}

func (h *harness) typ(s string) *harness {
	for _, r := range s {
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return h
}

func (h *harness) keys(names ...string) *harness {
	for _, n := range names {
		h.send(key(h.t, n))
	}
	return h
}

func key(t *testing.T, name string) tea.KeyPressMsg {
	t.Helper()
	k := tea.KeyPressMsg{}
	parts := strings.Split(name, "+")
	for _, p := range parts[:len(parts)-1] {
		k.Mod |= map[string]tea.KeyMod{"ctrl": tea.ModCtrl, "alt": tea.ModAlt, "shift": tea.ModShift}[p]
	}
	base := parts[len(parts)-1]
	codes := map[string]rune{"enter": tea.KeyEnter, "tab": tea.KeyTab, "esc": tea.KeyEscape, "up": tea.KeyUp,
		"down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight, "backspace": tea.KeyBackspace, "home": tea.KeyHome, "end": tea.KeyEnd}
	if c, ok := codes[base]; ok {
		k.Code = c
	} else {
		k.Code = []rune(base)[0]
	}
	if k.String() != name {
		t.Fatalf("key %q builds %q", name, k.String())
	}
	return k
}

func (h *harness) out() string { return strings.Join(h.printed, "\n") }

func TestEnterRule(t *testing.T) {
	for _, tc := range []struct {
		buf   string
		multi bool
		want  string // submit, newline, ignore
	}{
		{"select 1", false, "submit"},
		{"select 1", true, "newline"},
		{"select 1;", false, "submit"},
		{"select 1;", true, "submit"},
		{"select 'a", false, "newline"},
		{"select 'a", true, "newline"},
		{`\dt`, false, "submit"},
		{`\dt`, true, "submit"},
		{"/* x", false, "newline"},
		{"/* x", true, "newline"},
		{"  \n ", false, "ignore"},
	} {
		h := newHarness(t, config.Settings{MultiLine: tc.multi}, Backend{Meta: quitter{}})
		h.send(tea.PasteMsg{Content: tc.buf}).keys("enter")
		got := "submit"
		switch {
		case h.m.ed.buf == tc.buf+"\n":
			got = "newline"
		case h.m.ed.buf == "" && len(h.printed) == 0:
			got = "ignore"
		}
		if got != tc.want || h.m.busy {
			t.Errorf("%q multi=%v: %s (busy %v), want %s", tc.buf, tc.multi, got, h.m.busy, tc.want)
		}
	}
}

func TestSubmit(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{Meta: quitter{}})
	h.send(tea.PasteMsg{Content: "select 1;\r\nselect 2;\rselect 3"})
	if h.m.ed.buf != "select 1;\nselect 2;\nselect 3" {
		t.Fatalf("paste: %q", h.m.ed.buf)
	}
	h.keys("enter")
	if want := []string{"select 1", "select 2", "select 3"}; !equal(h.run.got, want) {
		t.Fatalf("ran %q, want %q", h.run.got, want)
	}
	want := "> select 1;\n-> select 2;\n-> select 3\nout:select 1\nout:select 2\nout:select 3"
	if h.out() != want {
		t.Fatalf("printed %q\nwant %q", h.out(), want)
	}
	if !h.run.opts[0].Terminal || !h.run.opts[0].Footer {
		t.Fatalf("options %+v", h.run.opts[0])
	}

	h = newHarness(t, config.Settings{}, Backend{Meta: quitter{}})
	h.run.bad = "b"
	h.typ(`a; b; c; \dt`).keys("enter")
	if !equal(h.run.got, []string{"a", "b"}) || !strings.HasSuffix(h.out(), "out:a\nERROR: bad statement") {
		t.Fatalf("stop at first error: ran %q, printed %q", h.run.got, h.out())
	}

	h = newHarness(t, config.Settings{}, Backend{Meta: quitter{}})
	h.typ(`\dt`).keys("enter").typ(`\zz x`).keys("enter")
	if want := "> \\dt\ntables\n> \\zz x\nERROR: unknown command \\zz"; h.out() != want {
		t.Fatalf("meta: %q", h.out())
	}
	h = newHarness(t, config.Settings{}, Backend{})
	if h.typ(`\dt`).keys("enter"); !strings.HasSuffix(h.out(), `unknown command \dt`) {
		t.Fatalf("no handler: %q", h.out())
	}

	h = newHarness(t, config.Settings{Driver: "mysql"}, Backend{})
	h.send(tea.PasteMsg{Content: "DELIMITER //\nselect 1; select 2//"}).keys("enter").typ("select 3//").keys("enter")
	if want := []string{"select 1; select 2", "select 3"}; !equal(h.run.got, want) {
		t.Fatalf("DELIMITER applies to later input: %q", h.run.got)
	}
}

func TestExit(t *testing.T) {
	for _, in := range []string{"exit", "QUIT;", " Quit ; ", `\q`} {
		h := newHarness(t, config.Settings{MultiLine: true}, Backend{Meta: quitter{}})
		h.typ(in).keys("enter")
		if !h.quit || h.closes != 1 {
			t.Errorf("%q: quit=%v closes=%d", in, h.quit, h.closes)
		}
		if v := h.m.View(); v.Content != "" || v.Cursor != nil {
			t.Errorf("%q: final view %+v", in, v)
		}
	}
	h := newHarness(t, config.Settings{}, Backend{})
	h.typ("ab").keys("left", "ctrl+d")
	if h.quit || h.m.ed.buf != "a" {
		t.Fatalf("ctrl+d with text: quit=%v buf=%q", h.quit, h.m.ed.buf)
	}
	h.keys("ctrl+a", "ctrl+d", "ctrl+d")
	if !h.quit || h.closes != 1 {
		t.Fatalf("ctrl+d on empty: quit=%v closes=%d", h.quit, h.closes)
	}
	h.keys("ctrl+d")
	if h.closes != 1 {
		t.Fatalf("closed %d times", h.closes)
	}
}

func TestKeys(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{})
	h.typ("ab").keys("alt+enter").typ("cd").keys("ctrl+j").typ("e")
	if h.m.ed.buf != "ab\ncd\ne" {
		t.Fatalf("newlines: %q", h.m.ed.buf)
	}
	h.keys("up", "left", "up", "down", "down", "down")
	if h.m.ed.String() != "ab\ncd\n|e" {
		t.Fatalf("up/down: %q", h.m.ed.String())
	}
	h.keys("ctrl+c")
	if h.m.ed.buf != "" {
		t.Fatalf("ctrl+c keeps %q", h.m.ed.buf)
	}
	h.send(tea.KeyPressMsg{Code: 'x', Text: "x", Mod: tea.ModAlt}, tea.WindowSizeMsg{Width: 30, Height: 10})
	if h.m.ed.buf != "" || h.m.sess.Width != 0 {
		t.Fatalf("alt+x or size: %q %+v", h.m.ed.buf, h.m.sess)
	}
	h.typ("q").keys("ctrl+l")
	if h.m.ed.buf != "q" {
		t.Fatalf("ctrl+l changed the buffer: %q", h.m.ed.buf)
	}
	if _, cmd := h.m.Update(key(t, "ctrl+l")); cmd == nil {
		t.Fatal("ctrl+l returns no command")
	}
	h.keys("enter")
	if h.m.sess.Width != 30 || h.m.sess.Height != 10 || h.run.opts[0].Width != 30 {
		t.Fatalf("size at submit: %+v %+v", h.m.sess, h.run.opts[0])
	}
	h.typ("a").keys("home", "backspace")
	if h.m.ed.String() != "|a" {
		t.Fatalf("edit keys: %q", h.m.ed.String())
	}

	h.m.busy = true
	h.typ("z").send(tea.PasteMsg{Content: "y"})
	if h.m.ed.buf != "a" || h.m.View().Content != "" {
		t.Fatalf("busy: buf %q view %q", h.m.ed.buf, h.m.View().Content)
	}
}

var items = words{{"select", "keyword"}, {"selection", "table"}, {"set", "keyword"}, {"表格", "table"}}

// A selected item is accepted by the next character that ends a word, which is then typed too.
func TestCompletionAcceptedByNextCharacter(t *testing.T) {
	smart := config.Settings{SmartCompletion: true}
	spaced := words{{"my table", "table"}, {"mytable2", "table"}}
	for _, tc := range []struct {
		name, typed string
		down        int // Down presses: 0 selects nothing
		c           Completer
		next, want  string
	}{
		{"space", "sel", 1, items, " ", "select |"},
		{"second item, comma", "sel", 2, items, ",", "selection,|"},
		{"parenthesis", "se", 3, items, "(", "set(|"},
		{"nothing selected: only the character", "sel", 0, items, " ", "sel |"},
		{"a letter keeps narrowing", "sel", 1, items, "e", "sele|"},
		{"the item continues with the character", "my", 1, spaced, " ", "my |"},
		{"not the item's continuation", "my", 2, spaced, " ", "mytable2 |"},
	} {
		h := newHarness(t, smart, Backend{Completer: tc.c})
		h.typ(tc.typed)
		for range tc.down {
			h.keys("down")
		}
		h.typ(tc.next)
		if got := h.m.ed.String(); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestCompletion(t *testing.T) {
	smart := config.Settings{SmartCompletion: true}
	h := newHarness(t, smart, Backend{Completer: items})
	h.typ("表 se")
	if !h.m.pop.open || h.m.pop.sel != -1 || len(h.m.pop.c.Items) != 3 {
		t.Fatalf("popup after typing: %+v", h.m.pop)
	}
	h.keys("tab", "down", "up", "up")
	if h.m.pop.sel != 2 {
		t.Fatalf("selection %d", h.m.pop.sel)
	}
	h.keys("tab", "enter")
	if h.m.ed.String() != "表 select|" || h.m.pop.open || len(h.run.got) != 0 {
		t.Fatalf("accept: %q open=%v ran %q", h.m.ed.String(), h.m.pop.open, h.run.got)
	}

	h = newHarness(t, smart, Backend{Completer: items})
	h.typ("sel")
	if !h.m.pop.open {
		t.Fatal("no popup for sel")
	}
	h.keys("shift+tab")
	if h.m.pop.sel != 1 {
		t.Fatalf("shift+tab from none: %d", h.m.pop.sel)
	}
	h.keys("esc")
	if h.m.pop.open {
		t.Fatal("esc keeps the popup")
	}
	h.typ("x")
	if h.m.pop.open {
		t.Fatal("an edit that empties the list keeps the popup")
	}
	h.keys("backspace", "ctrl+n", "ctrl+n", "ctrl+p", "left")
	if h.m.pop.open {
		t.Fatal("a cursor move keeps the popup")
	}
	h.keys("ctrl+c")
	h.typ("se").keys("ctrl+c")
	if h.m.pop.open || h.m.ed.buf != "se" {
		t.Fatalf("ctrl+c with popup: open=%v buf %q", h.m.pop.open, h.m.ed.buf)
	}
	h.keys("enter")
	if !equal(h.run.got, []string{"se"}) {
		t.Fatalf("enter with nothing selected submits: %q", h.run.got)
	}

	h = newHarness(t, config.Settings{}, Backend{Completer: items})
	h.typ("se")
	if h.m.pop.open {
		t.Fatal("popup without smart_completion")
	}
	h.keys("tab")
	if !h.m.pop.open || h.m.pop.sel != -1 {
		t.Fatalf("tab with several: %+v", h.m.pop)
	}
	h.keys("esc", "ctrl+w").typ("表").keys("tab")
	if h.m.ed.buf != "表格" || h.m.pop.open {
		t.Fatalf("tab with one: %q", h.m.ed.buf)
	}
	h.typ(" zz").keys("tab")
	if h.m.pop.open {
		t.Fatal("tab with none opens the popup")
	}

	h = newHarness(t, smart, Backend{})
	h.typ("se").keys("tab")
	if h.m.pop.open || h.m.ed.buf != "se" {
		t.Fatal("nil completer")
	}
}

type wrap struct{}

// Highlight wraps every non-space run in bold, as a highlighter would.
func (wrap) Highlight(src string) string {
	s := tui.ShowControls(src)
	var b strings.Builder
	for i, w := range strings.Split(s, " ") {
		if i > 0 {
			b.WriteByte(' ')
		}
		if w != "" {
			b.WriteString("\x1b[1m" + w + "\x1b[0m")
		}
	}
	return b.String()
}

func TestView(t *testing.T) {
	for _, hl := range []Highlighter{nil, wrap{}} {
		h := newHarness(t, config.Settings{}, Backend{})
		h.m.hl = hl
		h.send(tea.PasteMsg{Content: "select\t表格 \x01\x1b\xc2\x85\xff\nx"}).keys("up", "end")
		v := h.m.View()
		lines := strings.Split(ansi.Strip(v.Content), "\n")
		if want := "> select  表格 ␁␛\ufffd\ufffd"; lines[0] != want || lines[1] != "-> x" {
			t.Fatalf("hl=%v view %q, want %q", hl, lines, want)
		}
		if v.Cursor.X != ansi.StringWidth(lines[0]) || v.Cursor.Y != 0 {
			t.Fatalf("hl=%v cursor %v, want x %d", hl, v.Cursor.Position, ansi.StringWidth(lines[0]))
		}
		h.keys("enter")
		if h.run.got[0] != "select\t表格 \x01\x1b\xc2\x85\xff\nx" {
			t.Fatalf("sent %q", h.run.got[0])
		}
	}
}

type dropLast struct{}

func (dropLast) Highlight(src string) string {
	s := tui.ShowControls(src)
	return s[:strings.LastIndexByte(s, '\n')]
}

func TestViewHighlighterShort(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{})
	h.m.hl = dropLast{}
	h.send(tea.PasteMsg{Content: "a\nb\x1b"})
	if got := h.m.View().Content; got != "> a\n-> b␛" {
		t.Fatalf("view %q", got)
	}
}

func TestViewWindow(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{})
	h.send(tea.WindowSizeMsg{Width: 12, Height: 4}).typ("abcdefghijklmnopqrstuvwxyz")
	v := h.m.View()
	if got := ansi.Strip(v.Content); got != "> rstuvwxyz" || v.Cursor.X != 11 {
		t.Fatalf("wide line: %q cursor %d", got, v.Cursor.X)
	}
	h.keys("ctrl+a")
	if got := ansi.Strip(h.m.View().Content); got != "> abcdefghij" || h.m.View().Cursor.X != 2 {
		t.Fatalf("wide line at start: %q", got)
	}

	h = newHarness(t, config.Settings{}, Backend{})
	h.send(tea.WindowSizeMsg{Width: 40, Height: 4}, tea.PasteMsg{Content: "1\n2\n3\n4\n5\n6\n7"})
	v = h.m.View()
	if got := ansi.Strip(v.Content); got != "-> 4\n-> 5\n-> 6\n-> 7" || v.Cursor.Y != 3 {
		t.Fatalf("tall buffer: %q cursor %d", got, v.Cursor.Y)
	}
	h.keys("up", "up", "up", "up", "up")
	if v = h.m.View(); ansi.Strip(v.Content) != "> 1\n-> 2\n-> 3\n-> 4" || v.Cursor.Y != 1 {
		t.Fatalf("tall buffer, cursor up: %q cursor %d", ansi.Strip(v.Content), v.Cursor.Y)
	}
}

// The popup's item text starts at the column of the word being replaced, and moves left to fit.
func TestPopupAlignsWithWord(t *testing.T) {
	h := newHarness(t, config.Settings{Prompt: "> "}, Backend{Completer: words{{"active", "col"}, {"admin", "t"}}})
	h.send(tea.PasteMsg{Content: "select * from t where a"})
	h.keys("tab")
	rows := strings.Split(ansi.Strip(h.m.View().Content), "\n")
	if len(rows) != 3 || !strings.HasPrefix(rows[1], strings.Repeat(" ", 24)+"active") {
		t.Fatalf("popup not under the word: %q", rows)
	}
	h.send(tea.WindowSizeMsg{Width: 30, Height: 24})
	rows = strings.Split(ansi.Strip(h.m.View().Content), "\n")
	if w := lipgloss.Width(rows[1]); w > 30 {
		t.Fatalf("popup wider than the terminal: %d %q", w, rows[1])
	}
}

func TestPopupView(t *testing.T) {
	many := words{{"a\nb", "\x1bx"}, {"表格", "table"}, {"abc", "t"}}
	for i := range 10 {
		many = append(many, Item{Text: fmt.Sprintf("z%d", i)})
	}
	h := newHarness(t, config.Settings{}, Backend{Completer: many})
	h.keys("tab")
	rows := strings.Split(ansi.Strip(h.m.View().Content), "\n")
	if len(rows) != 1+popupRows {
		t.Fatalf("rows %q", rows)
	}
	if rows[1] != `  a\nb  \x1bx ` || rows[2] != "  表格  table " || rows[3] != "  abc   t " {
		t.Fatalf("escaped or padded rows: %q", rows[1:3])
	}
	for range 10 {
		h.keys("tab")
	}
	rows = strings.Split(ansi.Strip(h.m.View().Content), "\n")
	if !strings.HasPrefix(rows[len(rows)-1], "  z6") {
		t.Fatalf("selection scrolled: %q", rows)
	}
	for range 4 { // wrap from z9 to the first item
		h.keys("tab")
	}
	h.keys("enter")
	if h.m.ed.buf != "a\nb" {
		t.Fatalf("accept inserts raw text: %q", h.m.ed.buf)
	}
}

func TestPrintOrder(t *testing.T) {
	m := newModel(config.Settings{}, Deps{}, Backend{})
	var got []string
	m.println = func(s string) tea.Cmd { got = append(got, s); return nil }
	if m.print("one\n") == nil || m.print("two", "") != nil || !m.printing {
		t.Fatal("a second print must wait for the first")
	}
	m.update(printedMsg{})
	m.update(printedMsg{})
	if !equal(got, []string{"one", "two"}) || m.printing {
		t.Fatalf("printed %q", got)
	}
}

// The cursor is hidden while lines print above the prompt and comes back after, so the
// renderer draws it again in place (bubbletea leaves it at column 0 after printing above).
func TestCursorHiddenWhilePrinting(t *testing.T) {
	m := newModel(config.Settings{Prompt: "> "}, Deps{}, Backend{})
	m.println = func(string) tea.Cmd { return nil }
	m.print("banner")
	if m.View().Cursor != nil {
		t.Fatal("cursor shown while printing")
	}
	m.update(printedMsg{})
	if c := m.View().Cursor; c == nil || c.X != 2 {
		t.Fatalf("cursor after printing: %+v", c)
	}
}

func TestRun(t *testing.T) {
	var out bytes.Buffer
	boom := errors.New("refused")
	exit, err := Run(context.Background(), config.Settings{}, Deps{
		Open: func(context.Context, config.Settings, safety.Confirmer) (Backend, error) { return Backend{}, boom },
		Out:  &out,
	})
	if exit != 3 || err != boom || out.Len() != 0 {
		t.Fatalf("open failure: %d %v %q", exit, err, out.String())
	}

	closes := 0
	exit, err = Run(context.Background(), config.Settings{}, Deps{
		Open: func(context.Context, config.Settings, safety.Confirmer) (Backend, error) {
			return Backend{Runner: &fakeRunner{}, Close: func() error { closes++; return nil }}, nil
		},
		In:  strings.NewReader("\x04"),
		Out: &out,
	})
	if exit != 0 || err != nil || closes != 1 {
		t.Fatalf("ctrl+d: %d %v closes=%d", exit, err, closes)
	}

	// ctx bounds Open only: a SIGINT while less has the terminal must not end the session.
	ctx, cancel := context.WithCancel(context.Background())
	exit, err = Run(ctx, config.Settings{}, Deps{
		Open: func(context.Context, config.Settings, safety.Confirmer) (Backend, error) {
			cancel()
			return Backend{Runner: &fakeRunner{}}, nil
		},
		In:  strings.NewReader("\x04"),
		Out: &out,
	})
	if exit != 0 || err != nil {
		t.Fatalf("ctx cancelled after Open: %d %v", exit, err)
	}
}

func TestEchoKeepsHighlighting(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{})
	h.m.hl = wrap{}
	h.send(tea.PasteMsg{Content: "select 1\nfrom t"}).keys("enter")
	out := h.out()
	if !strings.Contains(out, "> \x1b[1mselect\x1b[0m") || !strings.HasPrefix(ansi.Strip(out), "> select 1\n-> from t") {
		t.Fatalf("echo %q", out)
	}
}

func TestCtrlCTwiceExits(t *testing.T) {
	h := newHarness(t, config.Settings{}, Backend{})
	h.typ("select 1").keys("ctrl+c")
	if h.m.ed.buf != "" || h.m.quitting {
		t.Fatalf("one ctrl+c clears only: buf %q quitting %v", h.m.ed.buf, h.m.quitting)
	}
	h.typ("x").keys("ctrl+c")
	if h.m.quitting {
		t.Fatal("a key between two ctrl+c presses must reset the count")
	}
	h.keys("ctrl+c")
	if !h.m.quitting {
		t.Fatal("ctrl+c twice must exit")
	}
}

// continuation_prompt = "none" draws later lines with no prefix, in the view and in scrollback,
// so a selection copied from the terminal is clean SQL; the cursor follows the missing prefix.
func TestContinuationPrompt(t *testing.T) {
	for _, tc := range []struct {
		setting, wantView string
		cursorX           int
	}{
		{"", "> select\n-> 1", 4}, // a prompt of 2 columns still gets the 3-column "-> ", and the cursor follows it
		{"default", "> select\n-> 1", 4},
		{"none", "> select\n1", 1},
		{".. ", "> select\n.. 1", 4},
	} {
		h := newHarness(t, config.Settings{ContinuationPrompt: tc.setting}, Backend{})
		h.typ("select").keys("alt+enter").typ("1")
		v := h.m.View()
		if got := ansi.Strip(v.Content); got != tc.wantView || v.Cursor.X != tc.cursorX || v.Cursor.Y != 1 {
			t.Errorf("%q: view %q cursor %d,%d, want %q %d,1", tc.setting, got, v.Cursor.X, v.Cursor.Y, tc.wantView, tc.cursorX)
		}
	}
	h := newHarness(t, config.Settings{ContinuationPrompt: "none"}, Backend{})
	if got := ansi.Strip(h.m.echo("select\n1")); got != "> select\n1" {
		t.Errorf("echo %q", got)
	}
}
