package repl

import (
	"context"
	"errors"
	"io"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

type (
	// handedMsg ends a terminal hand-off to the viewer or a pager command.
	handedMsg struct {
		foot string
		err  error
	}
	reconnectedMsg struct {
		be  Backend
		s   config.Settings
		err error
	}
	// confirmMsg asks the y/N question on the prompt line; reply has room for one answer.
	confirmMsg struct {
		q     string
		reply chan<- bool
	}
)

// done takes a finished input: its pieces show in order, then a reconnect, if any, runs.
func (m *model) done(msg doneMsg) tea.Cmd {
	m.env, m.outFile, m.cancel = msg.env, msg.outFile, nil
	m.tx, m.lost = msg.tx, msg.lost
	m.quitting = m.quitting || msg.quit
	m.pending, m.reconnect = msg.pieces, msg.reconnect
	return m.present()
}

// present prints pieces to scrollback until one needs the terminal; that one waits for
// the scrollback to flush, then runs through the hand-off. busy ends when all is shown.
func (m *model) present() tea.Cmd {
	if m.handing || m.reconnecting {
		return m.pump()
	}
	for len(m.pending) > 0 {
		p := m.pending[0]
		if p.page && m.handoff(p.text) {
			if m.printing || len(m.queue) > 0 {
				return m.pump() // printedMsg comes back here
			}
			m.pending, m.handing = m.pending[1:], true
			pager, page := m.sess.Pager, m.page
			if pager != "viewer" {
				p.foot = "" // a pager command leaves its own text behind
			}
			return m.exec(func() error { return page(pager, p.text) }, func(err error) tea.Msg {
				return handedMsg{foot: p.foot, err: err}
			})
		}
		m.pending = m.pending[1:]
		m.queue = append(m.queue, trimNL(p.text))
	}
	if r := m.reconnect; r != nil {
		if m.printing || len(m.queue) > 0 {
			return m.pump() // the Notice shows before the hand-off
		}
		m.reconnect, m.reconnecting = nil, true
		s := r(m.sess.Settings)
		var be Backend
		open := m.open
		// The hand-off lets Open prompt for a password on the terminal.
		// shortcut: every \c releases the terminal, even with no prompt; skip it when the prompter can say so.
		return m.exec(func() (err error) { be, err = open(context.Background(), s); return err },
			func(err error) tea.Msg { return reconnectedMsg{be: be, s: s, err: err} })
	}
	if m.busy && m.cancel == nil { // nil while running: a printedMsg for the echo gets here first
		m.busy = false
		return tea.Batch(m.pump(), m.kick())
	}
	return m.pump()
}

// handoff: a pager command always takes the terminal; the viewer only when the text
// is taller or wider than the terminal.
func (m *model) handoff(text string) bool {
	switch p := m.sess.Pager; p {
	case "", "off":
		return false
	case "viewer":
		return tui.UseViewer(p, text, m.width, m.height)
	}
	return true
}

func (m *model) handed(msg handedMsg) tea.Cmd {
	m.handing = false
	switch {
	case msg.err != nil:
		m.queue = append(m.queue, m.theme.Error.Render("ERROR: "+msg.err.Error()))
	case msg.foot != "":
		m.queue = append(m.queue, m.theme.Comment.Render(msg.foot))
	}
	return m.present()
}

func (m *model) reconnected(msg reconnectedMsg) tea.Cmd {
	m.busy, m.reconnecting = false, false
	if msg.err != nil {
		return tea.Batch(m.print(m.theme.Error.Render("ERROR: "+msg.err.Error())), m.kick())
	}
	old := m.be
	m.be, m.sess.Settings = msg.be, msg.s
	m.tx, m.lost = txIdle, false
	m.env = sqllex.Env{Dialect: sqllex.DialectFor(msg.s.Driver)}
	cmd := tea.Batch(m.print(m.theme.Comment.Render("Connected to "+summary(msg.s))), m.kick())
	if old.Close == nil {
		return cmd
	}
	return tea.Batch(cmd, func() tea.Msg { old.Close(); return nil })
}

// answer replies to the y/N question: only y or Y is yes.
func (m *model) answer(k tea.KeyPressMsg) tea.Cmd {
	yes := k.Text == "y" || k.Text == "Y"
	m.asking <- yes
	m.asking = nil
	a := "n"
	if yes {
		a = "y"
	}
	return m.print(m.question + " [y/N] " + a)
}

// pageOut is the default page seam: the viewer, or the pager command through output.Open.
func pageOut(pager, text string) error {
	if pager == "viewer" {
		return tui.View(text)
	}
	w, err := output.Open("", pager, true)
	if err != nil {
		return err
	}
	if _, err = io.WriteString(w, text); output.IsClosedPipe(err) {
		err = nil // the user quit the pager early
	}
	return errors.Join(err, w.Close())
}

// fnCmd runs a function as a tea.ExecCommand; the function uses the real terminal.
type fnCmd func() error

func (f fnCmd) Run() error        { return f() }
func (fnCmd) SetStdin(io.Reader)  {}
func (fnCmd) SetStdout(io.Writer) {}
func (fnCmd) SetStderr(io.Writer) {}

func execOut(run func() error, done func(error) tea.Msg) tea.Cmd { return tea.Exec(fnCmd(run), done) }
