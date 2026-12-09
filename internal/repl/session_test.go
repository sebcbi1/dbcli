package repl

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

func TestExpandPrompt(t *testing.T) {
	pg := config.Settings{Driver: "postgres", User: "me", Host: "db", Port: 5432, Database: "app", Password: "secret"}
	for _, tc := range []struct {
		tmpl string
		s    config.Settings
		tx   txState
		want string
	}{
		{`\u@\h:\d\t> `, pg, txIdle, "me@db:app> "},
		{`\u@\h:\d\t> `, pg, txIn, "me@db:app*> "},
		{`\u@\h:\d\t> `, pg, txFailed, "me@db:app!> "},
		{`\p \\ \x \`, pg, txIdle, `5432 \ \x \`},
		{`\d> `, config.Settings{Driver: "sqlite", Database: "/tmp/data/app.db"}, txIdle, "app.db> "},
		{`\d> `, config.Settings{Driver: "mysql"}, txIdle, "(none)> "},
		{`\u> `, config.Settings{User: "a\x1bb"}, txIdle, "a␛b> "},
		// An empty \u, \h or \p drops the separator after it, or else the one before it.
		{`\u@\h:\d\t> `, config.Settings{Driver: "sqlite", Database: "/x/app.db"}, txIdle, "app.db> "},
		{`\u@\h:\d\t> `, config.Settings{Driver: "postgres", Host: "db", Database: "app"}, txIdle, "db:app> "},
		{`\u@\h:\d\t> `, config.Settings{Driver: "postgres", User: "me", Database: "app"}, txIdle, "me@app> "},
		{`\u@\h:\p`, config.Settings{User: "me", Host: "db"}, txIdle, "me@db"},
		{`\h/\u`, config.Settings{Host: "db"}, txIdle, "db"},
		{`[\u]`, config.Settings{}, txIdle, "[]"},
		// \H is the host up to its first dot; an IP address is whole; \h is unchanged.
		{`\H|\h`, config.Settings{Host: "db.example.com"}, txIdle, "db|db.example.com"},
		{`\H`, config.Settings{Host: "10.0.0.7"}, txIdle, "10.0.0.7"},
		{`\H`, config.Settings{Host: "::1"}, txIdle, "::1"},
		{`\H`, config.Settings{Driver: "sqlite"}, txIdle, ""},
		{`\u@\H:\d> `, config.Settings{User: "me", Host: "db.example.com", Database: "app"}, txIdle, "me@db:app> "},
		// \n is a newline; the input's row is the last line, so the continuation and cursor use it.
		{`\n\u@\h> `, config.Settings{User: "me", Host: "db"}, txIdle, "\nme@db> "},
		{`\d\n\t> `, config.Settings{Driver: "sqlite", Database: "/x/app.db"}, txIdle, "app.db\n> "},
	} {
		got := expandPrompt(tc.tmpl, tc.s, tc.tx, Backend{})
		if got != tc.want || strings.Contains(got, "secret") {
			t.Errorf("%q: %q, want %q", tc.tmpl, got, tc.want)
		}
	}

	// \i is the server's session id, \# is "#" for a superuser and ">" otherwise; no id drops its separator.
	for _, tc := range []struct {
		tmpl string
		be   Backend
		want string
	}{
		{`\d:\i\#`, Backend{PID: "4242"}, "app:4242>"},
		{`\d:\i\#`, Backend{PID: "4242", Superuser: true}, "app:4242#"},
		{`\d:\i\#`, Backend{}, "app>"},
		{`\i/\d\#`, Backend{}, "app>"},
	} {
		if got := expandPrompt(tc.tmpl, config.Settings{Database: "app"}, txIdle, tc.be); got != tc.want {
			t.Errorf("%q %+v: %q, want %q", tc.tmpl, tc.be, got, tc.want)
		}
	}

	h := newHarness(t, config.Settings{Prompt: `\u@\h:\d\t> `, User: "me", Host: "db", Database: "app"}, Backend{})
	if c := h.m.continuation(); c != strings.Repeat(" ", len("me@db:app> ")-3)+"-> " {
		t.Fatalf("continuation %q", c)
	}
	if v := h.m.View(); v.Content != "me@db:app> " || v.Cursor.X != 11 {
		t.Fatalf("view %q %v", v.Content, v.Cursor.Position)
	}

	// A \n prompt: its first line is drawn above the input, the input follows the last line.
	h = newHarness(t, config.Settings{Prompt: `\d\n\u> `, User: "me", Database: "app"}, Backend{})
	h.send(tea.PasteMsg{Content: "select\n1"})
	if v := h.m.View(); v.Content != "app\nme> select\n -> 1" || v.Cursor.X != 5 || v.Cursor.Y != 2 {
		t.Fatalf("multi-line view %q at %v", v.Content, v.Cursor.Position)
	}
}

func TestBanner(t *testing.T) {
	pg := config.Settings{Driver: "postgres", User: "me", Host: "db", Port: 5432, Database: "app", Password: "secret", ReadOnly: true}
	if b := banner("1.2", pg); b != "dbcli 1.2 · postgres me@db:5432/app · read-only\n\\? for help, \\q, Ctrl+D or Ctrl+C twice to exit" {
		t.Fatalf("banner %q", b)
	}
	if b, _, _ := strings.Cut(banner("1.2", config.Settings{Driver: "sqlite", Database: "/x/a.db"}), "\n"); b != "dbcli 1.2 · sqlite /x/a.db" {
		t.Fatalf("sqlite banner %q", b)
	}
}

func TestTxState(t *testing.T) {
	pg, my, lite := sqllex.Postgres, sqllex.MySQL, sqllex.SQLite
	for _, tc := range []struct {
		from   txState
		stmt   string
		d      sqllex.Dialect
		failed bool
		want   txState
	}{
		{txIdle, "begin", pg, false, txIn},
		{txIdle, "START TRANSACTION", my, false, txIn},
		{txIdle, "begin", pg, true, txIdle},
		{txIn, "commit", pg, false, txIdle},
		{txIn, "end", pg, false, txIdle},
		{txFailed, "rollback", pg, false, txIdle},
		{txIn, "commit", pg, true, txIn},
		{txFailed, "rollback to sp1", pg, false, txIn},
		{txFailed, "/* c */ ROLLBACK TO SAVEPOINT sp1", pg, false, txIn},
		{txFailed, "rollback work to sp1", my, false, txIn},
		{txFailed, "ROLLBACK TRANSACTION TO SAVEPOINT sp1", pg, false, txIn},
		{txIdle, "savepoint a", pg, false, txIn},
		{txFailed, "release a", pg, false, txIn},
		{txIn, "create table t (a int)", my, false, txIdle},
		{txIn, "create table t (a int)", pg, false, txIn},
		{txIn, "create table t (a int)", my, true, txIn},
		{txIn, "select 1", pg, true, txFailed},
		{txIn, "select 1", my, true, txIn},
		{txIn, "select 1", lite, true, txIn},
		{txIdle, "select 1", pg, true, txIdle},
		{txIn, "select 1", pg, false, txIn},
		{txIn, "-- nothing", pg, true, txIn},
	} {
		if got := tc.from.next(tc.stmt, tc.d, tc.failed); got != tc.want {
			t.Errorf("%v %q failed=%v: %v, want %v", tc.from, tc.stmt, tc.failed, got, tc.want)
		}
	}
}

// kicker counts Kick calls and fails them with err.
type kicker struct {
	n   int
	err error
}

func (k *kicker) kick(context.Context) error { k.n++; return k.err }

func TestMarkerAndKick(t *testing.T) {
	var ran []string
	run := rowsRunner(&ran)
	k := &kicker{}
	var inTxn []bool
	be := Backend{
		Runner: runFn(func(st sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
			if strings.HasPrefix(st.Text, "bad") {
				return execute.Result{}, errors.New("syntax")
			}
			return run(st, w, o)
		}),
		Kick: k.kick,
		Meta: metaFn(func(_ string, s *Session, _ io.Writer) (MetaResult, bool, error) {
			inTxn = append(inTxn, s.InTxn)
			return MetaResult{}, true, nil
		}),
	}
	h := newHarness(t, config.Settings{Driver: "postgres", Prompt: `\t> `}, be)
	h.send(startMsg{})
	if k.n != 1 {
		t.Fatalf("kicks at start: %d", k.n)
	}
	h.send(tea.PasteMsg{Content: "begin;\n\\d"}).keys("enter")
	if p := h.m.promptText(); p != "*> " || k.n != 1 || fmt.Sprint(inTxn) != "[true]" {
		t.Fatalf("after begin: prompt %q, kicks %d, InTxn %v", p, k.n, inTxn)
	}
	h.typ("bad").keys("enter")
	if p := h.m.promptText(); p != "!> " || k.n != 1 {
		t.Fatalf("after an error: prompt %q, kicks %d", p, k.n)
	}
	h.send(histErrMsg{err: errors.New("disk full")})
	h.typ("rollback").keys("enter")
	if p := h.m.promptText(); p != "> " || k.n != 2 {
		t.Fatalf("after rollback: prompt %q, kicks %d", p, k.n)
	}
	h.send(histErrMsg{err: errors.New("disk full")})
	if k.n != 2 {
		t.Fatalf("an idle print kicked: %d", k.n)
	}

	k.err = errors.New("schema: permission denied")
	h.typ("rows 1").keys("enter").typ("rows 1").keys("enter")
	if n := strings.Count(h.out(), "schema: permission denied"); n != 1 || k.n != 4 {
		t.Fatalf("kick error printed %d times, kicks %d", n, k.n)
	}
	k.err = errors.New("schema: load failed") // the cache's onErr text, passed on by Kick
	h.typ("rows 1").keys("enter")
	if n := strings.Count(h.out(), "schema: load failed"); n != 1 {
		t.Fatalf("a second error text printed %d times", n)
	}
	if m := newModel(config.Settings{}, Deps{Format: output.FormatCSV}, Backend{}); m.sess.Output.Format != output.FormatCSV {
		t.Fatalf("output_format: %v", m.sess.Output.Format)
	}
}

func TestConnLost(t *testing.T) {
	lost := fmt.Errorf("%w (session state such as SET, USE, transactions and temp tables is gone): %w", execute.ErrConnLost, io.ErrUnexpectedEOF)
	k := &kicker{}
	meta := metaFn(func(line string, _ *Session, _ io.Writer) (MetaResult, bool, error) {
		if line == `\d` {
			return MetaResult{}, true, lost
		}
		return MetaResult{Reconnect: func(s config.Settings) config.Settings { return s }}, true, nil
	})
	be := Backend{
		Runner: runFn(func(sqllex.Stmt, io.Writer, output.Options) (execute.Result, error) { return execute.Result{}, lost }),
		Kick:   k.kick,
		Meta:   meta,
	}
	h := newHarness(t, config.Settings{Driver: "postgres"}, be)
	h.m.tx = txIn
	h.typ("select 1").keys("enter")
	want := "connection lost: unexpected EOF. SET, USE and open transactions are gone. Type \\c to reconnect."
	if !strings.HasSuffix(h.out(), "\n"+want) || h.m.promptText() != "(disconnected) > " || h.m.tx != txIdle || k.n != 0 {
		t.Fatalf("printed %q, prompt %q, tx %v, kicks %d", h.out(), h.m.promptText(), h.m.tx, k.n)
	}

	h = newHarness(t, config.Settings{}, be)
	if h.typ(`\d`).keys("enter"); !h.m.lost || !strings.HasSuffix(h.out(), "\n"+want) {
		t.Fatalf("a meta command losing the connection: lost %v, printed %q", h.m.lost, h.out())
	}
	wrapped := Backend{Runner: runFn(func(sqllex.Stmt, io.Writer, output.Options) (execute.Result, error) {
		return execute.Result{}, fmt.Errorf("\\d: %w", lost)
	})}
	if h := newHarness(t, config.Settings{}, wrapped); !strings.HasSuffix(h.typ("x").keys("enter").out(), "\n"+want) {
		t.Fatalf("wrapped: %q", h.out())
	}
	h.m.open = func(_ context.Context, s config.Settings) (Backend, error) {
		return Backend{Runner: &fakeRunner{}, Kick: k.kick}, nil
	}
	if h.typ(`\c`).keys("enter"); h.m.lost || h.m.promptText() != "> " || k.n != 1 {
		t.Fatalf("after \\c: lost %v, kicks %d", h.m.lost, k.n)
	}
}

// interrupter counts Interrupt calls.
type interrupter struct {
	runFn
	n atomic.Int32
}

func (r *interrupter) Interrupt(context.Context) error { r.n.Add(1); return nil }

func TestCtrlCWhileRunning(t *testing.T) {
	r := &interrupter{}
	h := newHarness(t, config.Settings{}, Backend{Runner: r})
	ctx, cancel := context.WithCancel(context.Background())
	h.m.busy, h.m.cancel = true, cancel
	h.keys("ctrl+c")
	if ctx.Err() == nil || r.n.Load() != 1 || h.quit {
		t.Fatalf("first press: ctx %v, interrupts %d, quit %v", ctx.Err(), r.n.Load(), h.quit)
	}
	h.keys("ctrl+c")
	if !h.quit || !h.m.aborted || r.n.Load() != 1 {
		t.Fatalf("second press: quit %v, aborted %v, interrupts %d", h.quit, h.m.aborted, r.n.Load())
	}

	// While presenting (nothing runs) keys are still dropped.
	h = newHarness(t, config.Settings{}, Backend{})
	h.m.busy = true
	h.typ("x").keys("ctrl+c")
	if h.m.ed.buf != "" || h.quit {
		t.Fatalf("presenting: buf %q quit %v", h.m.ed.buf, h.quit)
	}
}

func TestRunExit130(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	r := &interrupter{runFn: func(sqllex.Stmt, io.Writer, output.Options) (execute.Result, error) {
		close(started)
		<-release // a dead network: Interrupt does not help
		return execute.Result{}, nil
	}}
	in, feed := io.Pipe()
	defer feed.Close()
	out := &signal{want: `\? for help`, ch: make(chan struct{})}
	shown := out.ch
	closes := atomic.Int32{}
	type result struct {
		exit int
		err  error
	}
	res := make(chan result, 1)
	go func() {
		exit, err := Run(context.Background(), config.Settings{Driver: "sqlite", Database: "a.db"}, Deps{
			Open: func(context.Context, config.Settings, safety.Confirmer) (Backend, error) {
				return Backend{Runner: r, Close: func() error { closes.Add(1); return nil }}, nil
			},
			Version: "test",
			In:      in,
			Out:     out,
		})
		res <- result{exit, err}
	}()
	go io.WriteString(feed, "select 1\r")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the statement did not start")
	}
	go io.WriteString(feed, "\x03\x03")
	select {
	case got := <-res:
		if got.exit != 130 || got.err != nil || r.n.Load() != 1 || closes.Load() != 0 {
			t.Fatalf("exit %d %v, interrupts %d, closes %d", got.exit, got.err, r.n.Load(), closes.Load())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a second Ctrl+C did not exit")
	}
	select {
	case <-shown:
	default:
		t.Fatal("no banner")
	}
}

func TestCtrlCBetweenStatements(t *testing.T) {
	var h *harness
	var ran []string
	run := runFn(func(st sqllex.Stmt, _ io.Writer, _ output.Options) (execute.Result, error) {
		ran = append(ran, st.Text)
		h.m.cancel() // Ctrl+C lands while a runs; Interrupt had nothing to stop
		return execute.Result{}, nil
	})
	h = newHarness(t, config.Settings{}, Backend{Runner: run, Meta: metaFn(func(string, *Session, io.Writer) (MetaResult, bool, error) {
		return MetaResult{RunSQL: "c; d"}, true, nil
	})})
	h.typ("a; b").keys("enter")
	if !equal(ran, []string{"a"}) || !strings.HasSuffix(h.out(), "ERROR: "+execute.ErrInterrupted.Error()) {
		t.Fatalf("ran %q, printed %q", ran, h.out())
	}
	ran = nil
	h.typ(`\n x`).keys("enter")
	if !equal(ran, []string{"c"}) || !strings.HasSuffix(h.out(), "ERROR: "+execute.ErrInterrupted.Error()) {
		t.Fatalf("RunSQL after Ctrl+C ran %q, printed %q", ran, h.out())
	}
}

func TestNoKickOnQuit(t *testing.T) {
	k := &kicker{}
	h := newHarness(t, config.Settings{}, Backend{Kick: k.kick, Meta: quitter{}})
	h.typ(`\q`).keys("enter")
	if !h.quit || k.n != 0 {
		t.Fatalf("quit %v, kicks %d", h.quit, k.n)
	}
}

// The kick's scope read and a running batch share the pinned session: pgx answers "conn busy" to
// a second user, so each holds Session.conn.
func TestSessionConnSerialized(t *testing.T) {
	var free bool
	var h *harness
	h = newHarness(t, config.Settings{}, Backend{
		Runner: runFn(func(sqllex.Stmt, io.Writer, output.Options) (execute.Result, error) {
			if h.m.sess.conn.TryLock() {
				h.m.sess.conn.Unlock()
				free = true
			}
			return execute.Result{}, nil
		}),
		Kick: func(context.Context) error {
			if h.m.sess.conn.TryLock() {
				h.m.sess.conn.Unlock()
				free = true
			}
			return nil
		},
	})
	h.send(startMsg{}).typ("select 1;").keys("enter")
	if free {
		t.Fatal("the session lock was free during a kick or a statement")
	}
}
