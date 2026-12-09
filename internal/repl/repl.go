// Package repl is the interactive session: an inline editor with history,
// completion and highlighting, and results shown through the tui routing.
package repl

import (
	"context"
	"errors"
	"io"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// Runner is what execute.Runner provides.
type Runner interface {
	Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error)
	Interrupt(ctx context.Context) error
}

// Completer answers from memory in under 10 ms; it never touches the network.
type Completer interface {
	Complete(src string, cursor int) Completion // cursor is a byte offset into src
}

// Completion replaces the span [Start, cursor) with the chosen item.
type Completion struct {
	Start int    // byte offset where the replaced word begins
	Items []Item // best first, at most 50
}

// Item is one completion; Detail is dim text such as "table" or "int4".
type Item struct{ Text, Detail string }

// Highlighter returns tui.ShowControls(src) with style escapes added; newlines and tabs are kept.
type Highlighter interface{ Highlight(src string) string }

// MetaHandler runs backslash lines. handled is false when the line is not this
// handler's. Run does I/O, so repl calls it inside a tea.Cmd.
type MetaHandler interface {
	Run(ctx context.Context, line string, s *Session, out io.Writer) (res MetaResult, handled bool, err error)
}

// MetaResult tells the session what to do after a meta command.
type MetaResult struct {
	Quit      bool
	Notice    string                                // printed dim to the terminal, never to the \o file or the viewer
	RunSQL    string                                // SQL to run as if typed; "" = none
	Reconnect func(config.Settings) config.Settings // non-nil: reconnect with the changed settings
}

type chain []MetaHandler

// Chain asks the handlers in order and stops at the first that handles the line.
func Chain(hs ...MetaHandler) MetaHandler { return chain(hs) }

func (c chain) Run(ctx context.Context, line string, s *Session, out io.Writer) (MetaResult, bool, error) {
	for _, h := range c {
		if res, ok, err := h.Run(ctx, line, s, out); ok {
			return res, true, err
		}
	}
	return MetaResult{}, false, nil
}

// Session is what meta handlers read and change.
type Session struct {
	Settings      config.Settings // the live connection's settings; read only
	Output        output.Options  // \x, \pset, \limit and \format change it
	Timing        bool            // \timing
	OutFile       string          // \o file; "" = the terminal
	Pager         string
	Width, Height int  // terminal size, 0 = unknown
	InTxn         bool // a transaction is open or failed; meta does not refresh the schema then
	theme         tui.Theme
	conn          sync.Mutex // one user of the pinned session at a time: a batch or a kick's scope read
}

// RenderOptions is Session.Output styled for the terminal, or plain when OutFile is set.
func (s *Session) RenderOptions() output.Options {
	o := s.Output
	if s.OutFile != "" {
		o.Terminal, o.Styles, o.Width = false, output.Styles{}, 0
		return o
	}
	o.Terminal, o.Footer, o.Width, o.Styles = true, true, s.Width, s.theme.Output()
	return o
}

// Backend is everything that belongs to one connection. \c replaces it as a whole.
type Backend struct {
	Runner    Runner
	Completer Completer                   // may be nil
	Kick      func(context.Context) error // schema.Cache.Kick; may be nil
	Meta      MetaHandler                 // already chained; may be nil
	Settings  config.Settings
	PID       string // the server's id for this session, for the \i prompt escape; "" = unknown
	Superuser bool   // the connected role is a superuser, for \#
	Close     func() error
}

// Deps are what Run needs from cmd/dbcli.
type Deps struct {
	// Open connects and builds a Backend; ask is the in-session confirmer.
	Open        func(ctx context.Context, s config.Settings, ask safety.Confirmer) (Backend, error)
	Highlighter Highlighter // may be nil
	Theme       tui.Theme
	HistoryPath string // "" = no history
	Version     string
	Format      output.Format // from output_format; \x, \pset and \format change it in the session
	In          io.Reader
	Out         io.Writer
}

// Run runs the session until quit. exit is 0, 3 when the first Open fails (no terminal
// state has changed then), or 1 when the terminal program fails. ctx bounds the first Open
// only: a SIGINT while a pager has the terminal must not end the session.
func Run(ctx context.Context, s config.Settings, d Deps) (exit int, err error) {
	var prog *tea.Program // set before any statement can call ask
	done := make(chan struct{})
	ask := func(q string) (bool, error) {
		reply := make(chan bool, 1)
		prog.Send(confirmMsg{q: q, reply: reply})
		select {
		case yes := <-reply:
			return yes, nil
		case <-done:
			return false, errors.New("session ended")
		}
	}
	be, err := d.Open(ctx, s, ask)
	if err != nil {
		return 3, err
	}
	var opts []tea.ProgramOption
	if d.In != nil {
		opts = append(opts, tea.WithInput(d.In))
	}
	if d.Out != nil {
		opts = append(opts, tea.WithOutput(d.Out))
	}
	m := newModel(s, d, be)
	m.open = func(ctx context.Context, s config.Settings) (Backend, error) { return d.Open(ctx, s, ask) }
	m.queue = append(m.queue, banner(d.Version, s))
	var herr error
	if m.hist, herr = loadHistory(d.HistoryPath); herr != nil {
		m.queue = append(m.queue, d.Theme.Comment.Render("history: "+herr.Error()))
	}
	prog = tea.NewProgram(m, opts...)
	final, err := prog.Run()
	close(done)
	aborted := false
	if fm, ok := final.(model); ok {
		be, aborted = fm.be, fm.aborted // \c may have swapped the backend
		if fm.closed || aborted {
			be.Close = nil // after a second Ctrl+C a dead network could hold Close too
		}
	}
	if be.Close != nil {
		be.Close()
	}
	compactHistory(d.HistoryPath) // shortcut: a compaction error is dropped; the file is still usable
	switch {
	case err != nil:
		return 1, err
	case aborted:
		return 130, nil
	}
	return 0, nil
}
