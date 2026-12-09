package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// runFn is a Runner: "rows N" writes N lines and returns N rows, a meta line is
// refused like execute does, anything else is a command.
type runFn func(st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error)

func (f runFn) Run(_ context.Context, st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
	return f(st, w, o)
}
func (runFn) Interrupt(context.Context) error { return nil }

func rowsRunner(got *[]string) runFn {
	return func(st sqllex.Stmt, w io.Writer, _ output.Options) (execute.Result, error) {
		*got = append(*got, st.Text)
		if st.Meta {
			return execute.Result{}, safety.ErrNotSQL
		}
		var n int
		if _, err := fmt.Sscanf(st.Text, "rows %d", &n); err != nil {
			return execute.Result{Kind: execute.Command, Verb: "DELETE", Affected: 3}, nil
		}
		for i := range n {
			if _, err := io.WriteString(w, strings.Repeat("x", 1+i%2)+"\n"); err != nil {
				return execute.Result{}, err
			}
		}
		return execute.Result{Kind: execute.Rows, Rows: n, Truncated: n == 9}, nil
	}
}

type metaFn func(line string, s *Session, out io.Writer) (MetaResult, bool, error)

func (f metaFn) Run(_ context.Context, line string, s *Session, out io.Writer) (MetaResult, bool, error) {
	return f(line, s, out)
}

func TestPresent(t *testing.T) {
	tall := strings.TrimSuffix(strings.Repeat("x\nxx\n", 5), "\n")
	for _, tc := range []struct {
		name, pager, in string
		paged, printed  string
	}{
		{"short", "viewer", "rows 2", "", "> rows 2\nx\nxx"},
		{"tall opens the viewer, then the foot", "viewer", "rows 10", "viewer:" + tall + "\n", "> rows 10\n(10 rows)"},
		{"limited", "viewer", "rows 9", "viewer:" + strings.Repeat("x\nxx\n", 4) + "x\n", "> rows 9\n(9 rows) (limited)"},
		{"wide", "viewer", "wide", "viewer:" + strings.Repeat("w", 30) + "\n", "> wide\n(1 row)"},
		{"off prints", "off", "rows 10", "", "> rows 10\n" + tall},
		{"pager command, no foot", "less -R", "rows 2", "less -R:x\nxx\n", "> rows 2"},
		{"meta text like rows", "viewer", `\big`, "viewer:" + tall + "\n", `> \big`},
		{"short meta text", "viewer", `\small`, "", "> \\small\nsmall"},
		{"command status", "viewer", "delete from t", "", "> delete from t\nOK, 3 rows affected"},
		{"interrupted but finished", "viewer", "sleep", "", "> sleep\n1\n" + execute.InterruptedNote},
	} {
		var got []string
		run := rowsRunner(&got)
		be := Backend{
			Runner: runFn(func(st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
				if st.Text == "wide" {
					io.WriteString(w, strings.Repeat("w", 30)+"\n")
					return execute.Result{Rows: 1}, nil
				}
				if st.Text == "sleep" {
					io.WriteString(w, "1\n")
					return execute.Result{Rows: 1, Interrupted: true}, nil
				}
				return run(st, w, o)
			}),
			Meta: metaFn(func(line string, _ *Session, out io.Writer) (MetaResult, bool, error) {
				if line == `\big` {
					io.WriteString(out, tall+"\n")
				} else {
					io.WriteString(out, "small\n")
				}
				return MetaResult{}, true, nil
			}),
		}
		h := newHarness(t, config.Settings{Pager: tc.pager}, be)
		h.send(tea.WindowSizeMsg{Width: 20, Height: 8})
		var before string
		h.m.page = func(pager, text string) error {
			before = h.out()
			h.paged = append(h.paged, pager+":"+text)
			return nil
		}
		h.typ(tc.in).keys("enter")
		if p := strings.Join(h.paged, "|"); p != tc.paged {
			t.Errorf("%s: paged %q, want %q", tc.name, p, tc.paged)
		}
		if h.out() != tc.printed {
			t.Errorf("%s: printed %q, want %q", tc.name, h.out(), tc.printed)
		}
		if tc.paged != "" && before != "> "+tc.in {
			t.Errorf("%s: scrollback before the hand-off %q", tc.name, before)
		}
		if h.m.busy || h.m.handing {
			t.Errorf("%s: still busy", tc.name)
		}
	}

	h := newHarness(t, config.Settings{Pager: "less"}, Backend{})
	h.m.page = func(string, string) error { return errors.New("less: not found") }
	if h.typ("select 1").keys("enter"); !strings.HasSuffix(h.out(), "ERROR: less: not found") || h.m.busy {
		t.Fatalf("pager error: %q", h.out())
	}
}

func TestTiming(t *testing.T) {
	var got []string
	h := newHarness(t, config.Settings{Timing: true}, Backend{Runner: rowsRunner(&got)})
	h.typ("rows 1; delete from t").keys("enter")
	if want := "> rows 1; delete from t\nx\nTime: 0.000s\nOK, 3 rows affected\nTime: 0.000s"; h.out() != want {
		t.Fatalf("printed %q", h.out())
	}
}

// outMeta is a \o and \x handler; its Notice must never reach the file.
func outMeta(line string, s *Session, _ io.Writer) (MetaResult, bool, error) {
	f := strings.Fields(line)
	switch f[0] {
	case `\o`:
		s.OutFile = ""
		if len(f) > 1 {
			s.OutFile = f[1]
		}
		return MetaResult{Notice: "Output to " + s.OutFile}, true, nil
	case `\x`:
		s.Output.Format = output.FormatVertical
		return MetaResult{}, true, nil
	}
	return MetaResult{}, false, nil
}

func TestOutFile(t *testing.T) {
	dir := t.TempDir()
	f, g := filepath.Join(dir, "f"), filepath.Join(dir, "g")
	var got []string
	run := rowsRunner(&got)
	var opts []output.Options
	be := Backend{
		Runner: runFn(func(st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
			opts = append(opts, o)
			return run(st, w, o)
		}),
		Meta: metaFn(outMeta),
	}
	h := newHarness(t, config.Settings{Pager: "viewer"}, be)
	h.send(tea.WindowSizeMsg{Width: 80, Height: 3})
	h.send(tea.PasteMsg{Content: `\o ` + f + "\n\\x\nrows 5;"}).keys("enter")
	if len(h.paged) != 0 || !strings.HasSuffix(h.out(), "Output to "+f+"\n5 rows written to "+f) {
		t.Fatalf("printed %q paged %q", h.out(), h.paged)
	}
	if o := opts[0]; o.Terminal || o.Width != 0 || !reflect.DeepEqual(o.Styles, output.Styles{}) || o.Format != output.FormatVertical {
		t.Fatalf("file options %+v", o)
	}
	h.typ("rows 1").keys("enter")
	if b, _ := os.ReadFile(f); string(b) != "x\nxx\nx\nxx\nx\nx\n" {
		t.Fatalf("file %q", b)
	}
	if fi, _ := os.Stat(f); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	if !strings.HasSuffix(h.out(), "1 row written to "+f) {
		t.Fatalf("printed %q", h.out())
	}

	// Another file, then back: the first write after \o truncates.
	h.typ(`\o ` + g).keys("enter").typ("rows 1").keys("enter")
	h.typ(`\o ` + f).keys("enter").typ("rows 2").keys("enter")
	if b, _ := os.ReadFile(f); string(b) != "x\nxx\n" {
		t.Fatalf("not truncated: %q", b)
	}
	h.typ(`\o`).keys("enter").typ("rows 1").keys("enter")
	if !strings.HasSuffix(h.out(), "> rows 1\nx") || !opts[len(opts)-1].Terminal {
		t.Fatalf("back to the terminal: %q", h.out())
	}

	h.typ(`\o ` + filepath.Join(dir, "no", "such")).keys("enter").typ("rows 1").keys("enter")
	if !strings.Contains(h.out(), "ERROR: open ") {
		t.Fatalf("open error: %q", h.out())
	}
}

func TestMetaResult(t *testing.T) {
	var got []string
	metaCalls := 0
	be := Backend{
		Runner: rowsRunner(&got),
		Meta: metaFn(func(line string, _ *Session, _ io.Writer) (MetaResult, bool, error) {
			metaCalls++
			switch line {
			case `\n top`:
				return MetaResult{Notice: "saved top", RunSQL: "rows 1;\n\\dt\nrows 2"}, true, nil
			case `\bye`:
				return MetaResult{Quit: true}, true, nil
			case `\fail`:
				return MetaResult{}, true, errors.New("no such table")
			}
			return MetaResult{}, false, nil
		}),
	}
	dir := t.TempDir()
	h := newHarness(t, config.Settings{Driver: "mysql"}, be)
	h.m.hist.path = filepath.Join(dir, "h")
	h.m.env.Terminator = "//" // RunSQL does not inherit the session's DELIMITER
	h.typ(`\n top`).keys("enter")
	if want := []string{"rows 1", `\dt`}; !equal(got, want) || metaCalls != 1 {
		t.Fatalf("ran %q, meta calls %d", got, metaCalls)
	}
	if want := "> \\n top\nsaved top\nx\nERROR: " + safety.ErrNotSQL.Error(); h.out() != want {
		t.Fatalf("printed %q", h.out())
	}
	if b, _ := os.ReadFile(h.m.hist.path); strings.Contains(string(b), "rows") {
		t.Fatalf("RunSQL in history: %q", b)
	}
	if h.m.env.Terminator != "//" {
		t.Fatalf("session env changed: %+v", h.m.env)
	}

	h.send(tea.PasteMsg{Content: "\\fail\nrows 1"}).keys("enter")
	if !strings.HasSuffix(h.out(), "ERROR: no such table") || len(got) != 2 {
		t.Fatalf("meta error: %q", h.out())
	}
	h.typ(`\bye`).keys("enter")
	if !h.quit || h.closes != 1 {
		t.Fatalf("quit=%v closes=%d", h.quit, h.closes)
	}
}

func TestConfirm(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want bool
	}{{"y", true}, {"Y", true}, {"enter", false}, {"n", false}, {"ctrl+c", false}, {"x", false}} {
		h := newHarness(t, config.Settings{}, Backend{})
		h.typ("abc")
		h.m.busy = true
		reply := make(chan bool, 1)
		h.send(confirmMsg{q: "Run DELETE?", reply: reply})
		if v := h.m.View(); v.Content != "Run DELETE? [y/N] " || v.Cursor == nil || v.Cursor.X != 18 {
			t.Fatalf("view %+v", v)
		}
		if len(tc.key) == 1 {
			h.typ(tc.key)
		} else {
			h.keys(tc.key)
		}
		if got := <-reply; got != tc.want || h.m.asking != nil || h.m.ed.buf != "abc" {
			t.Errorf("%s: %v asking=%v buf=%q", tc.key, got, h.m.asking != nil, h.m.ed.buf)
		}
		if a := map[bool]string{true: "y", false: "n"}[tc.want]; h.out() != "Run DELETE? [y/N] "+a {
			t.Errorf("%s: printed %q", tc.key, h.out())
		}
	}
}

// guardRunner is a Runner behind the real safety guard.
func guardRunner(g safety.Guard, sent *[]string) runFn {
	return func(st sqllex.Stmt, _ io.Writer, _ output.Options) (execute.Result, error) {
		if err := g.Check(st); err != nil {
			return execute.Result{}, err
		}
		*sent = append(*sent, st.Text)
		return execute.Result{Kind: execute.Command}, nil
	}
}

func TestReadOnlyAsksNothing(t *testing.T) {
	asked := 0
	ask := func(string) (bool, error) { asked++; return true, nil }
	var sent []string
	s := config.Settings{ReadOnly: true, ConfirmDestructive: true}
	h := newHarness(t, s, Backend{Runner: guardRunner(safety.New(s, ask), &sent)})
	h.typ("delete from t").keys("enter")
	if asked != 0 || len(sent) != 0 || !strings.Contains(h.out(), "ERROR: "+safety.ErrReadOnly.Error()) {
		t.Fatalf("asked %d, sent %q, printed %q", asked, sent, h.out())
	}
}

func TestReconnect(t *testing.T) {
	var oldRan, newRan []string
	meta := metaFn(func(line string, _ *Session, _ io.Writer) (MetaResult, bool, error) {
		return MetaResult{Notice: "reconnecting", Reconnect: func(s config.Settings) config.Settings {
			s.Database = "b"
			return s
		}}, true, nil
	})
	h := newHarness(t, config.Settings{Host: "h", User: "u", Database: "a", Pager: "viewer"}, Backend{Runner: rowsRunner(&oldRan), Meta: meta})
	h.m.sess.Output.RowLimit = 7
	var opened config.Settings
	h.m.open = func(_ context.Context, s config.Settings) (Backend, error) {
		opened = s
		return Backend{Runner: rowsRunner(&newRan), Meta: meta, Settings: s}, nil
	}
	h.send(tea.PasteMsg{Content: "\\c\nrows 1"}).keys("enter") // nothing after a reconnect runs
	if opened.Database != "b" || len(oldRan) != 0 || h.closes != 1 || h.m.busy {
		t.Fatalf("opened %+v, old ran %q, closes %d", opened, oldRan, h.closes)
	}
	if want := "> \\c\n-> rows 1\nreconnecting\nConnected to u@h/b"; h.out() != want {
		t.Fatalf("printed %q", h.out())
	}
	h.typ("rows 1").keys("enter")
	if len(newRan) != 1 || h.m.sess.Output.RowLimit != 7 || h.m.sess.Settings.Database != "b" {
		t.Fatalf("new ran %q, session %+v", newRan, h.m.sess)
	}

	h.m.open = func(context.Context, config.Settings) (Backend, error) { return Backend{}, errors.New("refused") }
	h.typ(`\c`).keys("enter").typ("rows 1").keys("enter")
	if len(newRan) != 2 || !strings.Contains(h.out(), "ERROR: refused") || h.closes != 1 {
		t.Fatalf("failed \\c: new ran %q, printed %q, closes %d", newRan, h.out(), h.closes)
	}
}

// signal is an io.Writer that closes ch the first time want appears in what was written.
type signal struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	want string
	ch   chan struct{}
}

func (s *signal) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Write(p)
	if s.ch != nil && strings.Contains(s.buf.String(), s.want) {
		close(s.ch)
		s.ch = nil
	}
	return len(p), nil
}

func TestRunAsk(t *testing.T) {
	in, feed := io.Pipe()
	// With no terminal size the frame is clipped to nothing, so the question shows only as
	// the cursor at its end: column 61 of "Run DELETE? It can change many rows or remove objects. [y/N] ".
	out := &signal{want: "\x1b[61C\x1b[?25h", ch: make(chan struct{})}
	asked := out.ch
	sent := make(chan []string, 1)
	exit, err := 0, error(nil)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		exit, err = Run(context.Background(), config.Settings{ConfirmDestructive: true}, Deps{
			Open: func(_ context.Context, s config.Settings, ask safety.Confirmer) (Backend, error) {
				var got []string
				g := safety.New(s, ask)
				return Backend{Runner: runFn(func(st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
					res, err := guardRunner(g, &got)(st, w, o)
					sent <- got
					return res, err
				})}, nil
			},
			In:  in,
			Out: out,
		})
	}()
	io.WriteString(feed, "delete from t\r")
	select {
	case <-asked:
	case <-time.After(5 * time.Second):
		t.Fatal("no question")
	}
	io.WriteString(feed, "y")
	select {
	case got := <-sent:
		if !equal(got, []string{"delete from t"}) {
			t.Fatalf("sent %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the statement was not sent")
	}
	for done := false; !done; { // Ctrl+D is dropped until the result is shown
		go io.WriteString(feed, "\x04")
		select {
		case <-finished:
			done = true
		case <-time.After(50 * time.Millisecond):
		}
	}
	feed.Close()
	if exit != 0 || err != nil {
		t.Fatalf("exit %d %v", exit, err)
	}
}

func TestPageOutMissingPager(t *testing.T) {
	if err := pageOut("dbcli-no-such-pager -x", "a"); err == nil {
		t.Fatal("a missing pager command must fail")
	}
}

func TestBusyWhileRunning(t *testing.T) {
	var h *harness
	var busy []bool
	var views []string
	h = newHarness(t, config.Settings{}, Backend{Runner: runFn(func(sqllex.Stmt, io.Writer, output.Options) (execute.Result, error) {
		busy, views = append(busy, h.m.busy), append(views, h.m.View().Content)
		return execute.Result{}, nil
	})})
	h.typ("select 1").keys("enter")
	if !equal(views, []string{""}) || len(busy) != 1 || !busy[0] || h.m.busy {
		t.Fatalf("during the run: busy %v, view %q; after: busy %v", busy, views, h.m.busy)
	}
}

// A failed hand-off prints its error, and the next input still shows (the print was once dropped,
// leaving the queue stuck).
func TestHandOffError(t *testing.T) {
	var got []string
	h := newHarness(t, config.Settings{Pager: "less"}, Backend{Runner: rowsRunner(&got)})
	h.m.page = func(string, string) error { return errors.New("boom") }
	h.typ("rows 2").keys("enter")
	h.typ("rows 1").keys("enter")
	if want := "> rows 2\nERROR: boom\n> rows 1\nERROR: boom"; h.out() != want {
		t.Fatalf("got %q, want %q", h.out(), want)
	}
}

// Quitting the pager before it read everything is not an error.
func TestPageOutPagerQuitEarly(t *testing.T) {
	if _, err := exec.LookPath("true"); err != nil {
		t.Skip("no true command")
	}
	if err := pageOut("true", strings.Repeat("x\n", 1<<20)); err != nil {
		t.Fatal(err)
	}
}
