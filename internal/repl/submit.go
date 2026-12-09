package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// piece is one thing to show after an input ran, in order.
type piece struct {
	text string
	page bool   // result data: viewer, pager command or scrollback by size
	foot string // "(N rows)": printed after the viewer closes
}

// doneMsg ends a submitted input; it is built off the Update goroutine.
type doneMsg struct {
	pieces    []piece
	env       sqllex.Env
	outFile   string // the \o file last truncated
	tx        txState
	lost      bool
	quit      bool
	reconnect func(config.Settings) config.Settings
}

// submit echoes the buffer to scrollback and runs it off the Update goroutine.
func (m *model) submit(src string) tea.Cmd {
	echo := m.echo(src)
	save := m.hist.add(src, m.env.Dialect)
	m.ed.set("")
	m.vi.reset()
	m.pop.open = false
	if isExit(src) {
		m.quitting = true
		return tea.Sequence(save, m.print(echo)) // the append lands before quit and compaction
	}
	// Ctrl+C cancels only the meta context: a cancelled statement context drops a MySQL
	// connection, so statements stop through Runner.Interrupt instead.
	mctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel, m.interrupted = true, cancel, false
	m.sess.Width, m.sess.Height = m.width, m.height
	// The model does not touch sess while busy, so the goroutine may hand it to meta handlers.
	b := &batch{ctx: context.Background(), mctx: mctx, be: m.be, s: m.sess, th: m.theme,
		d: doneMsg{outFile: m.outFile, tx: m.tx, lost: m.lost}}
	env := m.env
	return tea.Batch(save, m.print(echo), func() tea.Msg {
		defer cancel()
		b.s.conn.Lock()
		defer b.s.conn.Unlock()
		return b.run(src, env)
	})
}

// batch runs one submitted input.
// shortcut: results show after the whole input ran, so a slow later statement holds back
// earlier output; stream pieces through Program.Send when someone needs it.
type batch struct {
	ctx  context.Context // statements
	mctx context.Context // meta commands; Ctrl+C cancels it
	dia  sqllex.Dialect
	be   Backend
	s    *Session
	th   tui.Theme
	d    doneMsg
}

// run splits src and runs each statement or meta line, stopping at the first error,
// a quit or a reconnect.
func (b *batch) run(src string, env sqllex.Env) doneMsg {
	b.dia = env.Dialect
	sp := sqllex.NewStringSplitter(src, env)
	for !b.d.quit && b.d.reconnect == nil {
		st, err := sp.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if b.mctx.Err() != nil { // Ctrl+C between statements: Interrupt had nothing to stop
			err = execute.ErrInterrupted
		}
		switch {
		case err != nil:
		case st.Meta && !strings.HasPrefix(st.Text, `\`):
			continue // DELIMITER: the splitter applies it
		case st.Meta:
			err = b.meta(st.Text)
		default:
			err = b.stmt(st)
		}
		if err != nil {
			b.fail(err)
			break
		}
	}
	b.d.env = sp.Env()
	return b.d
}

// fail prints the error that stopped the input. A lost connection says what is gone.
func (b *batch) fail(err error) {
	msg := "ERROR: " + output.ErrorText(err)
	if errors.Is(err, execute.ErrConnLost) {
		cause := err
		var u interface{ Unwrap() []error } // execute's "connection lost (…): cause", maybe wrapped by a handler
		if errors.As(err, &u) && len(u.Unwrap()) > 0 {
			cause = u.Unwrap()[len(u.Unwrap())-1]
		}
		b.d.lost, b.d.tx = true, txIdle
		msg = "connection lost: " + cause.Error() + `. SET, USE and open transactions are gone. Type \c to reconnect.`
	}
	b.d.pieces = append(b.d.pieces, piece{text: b.th.Error.Render(msg)})
}

func (b *batch) stmt(st sqllex.Stmt) error {
	var res execute.Result
	text, toFile, err := b.capture(func(w io.Writer) (err error) {
		res, err = b.be.Runner.Run(b.ctx, st, w, b.s.RenderOptions()) // per statement: a meta line may have changed them
		return err
	})
	b.d.tx = b.d.tx.next(st.Text, b.dia, err != nil)
	if err != nil {
		b.page(text, "")
		return err
	}
	switch {
	case res.Kind == execute.Command:
		b.dim(res.Status())
	case toFile:
		b.dim(rows(res.Rows) + " written to " + b.s.OutFile)
	default:
		foot := "(" + rows(res.Rows) + ")"
		if res.Truncated {
			foot += " (limited)"
		}
		b.page(text, foot)
	}
	if res.Interrupted {
		b.dim(execute.InterruptedNote)
	}
	if b.s.Timing {
		b.dim(res.Timing())
	}
	return nil
}

func rows(n int) string {
	if n == 1 {
		return "1 row"
	}
	return fmt.Sprintf("%d rows", n)
}

func (b *batch) meta(line string) error {
	var res MetaResult
	handled := false
	text, _, err := b.capture(func(w io.Writer) (err error) {
		if b.be.Meta != nil {
			b.s.InTxn = b.d.tx != txIdle
			res, handled, err = b.be.Meta.Run(b.mctx, line, b.s, w)
		}
		return err
	})
	if !handled {
		return fmt.Errorf("unknown command %s", strings.Fields(line)[0])
	}
	b.page(text, "")
	if err != nil {
		return err
	}
	if res.Notice != "" {
		b.dim(res.Notice) // terminal only, never the \o file or the viewer
	}
	b.d.quit, b.d.reconnect = res.Quit, res.Reconnect
	if res.RunSQL == "" {
		return nil
	}
	// A fresh Env: terminator ";" and no inherited DELIMITER. A meta line in it reaches
	// the Runner, which refuses it (safety.ErrNotSQL); it never goes to Meta.
	sp := sqllex.NewStringSplitter(res.RunSQL, sqllex.Env{Dialect: b.dia})
	for {
		st, err := sp.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err == nil && b.mctx.Err() != nil {
			err = execute.ErrInterrupted
		}
		if err == nil {
			err = b.stmt(st)
		}
		if err != nil {
			return err
		}
	}
}

// capture runs fn against the \o file when one is set, or a buffer for the terminal.
func (b *batch) capture(fn func(io.Writer) error) (text string, toFile bool, err error) {
	if b.s.OutFile == "" {
		var buf bytes.Buffer
		err = fn(&buf)
		return buf.String(), false, err
	}
	f := &outFile{path: b.s.OutFile, trunc: b.s.OutFile != b.d.outFile}
	err = fn(f)
	if f.f != nil {
		b.d.outFile = f.path
		err = errors.Join(err, f.f.Close())
	}
	return "", true, err
}

func (b *batch) page(text, foot string) {
	if text != "" {
		b.d.pieces = append(b.d.pieces, piece{text: text, page: true, foot: foot})
	}
}

func (b *batch) dim(s string) { b.d.pieces = append(b.d.pieces, piece{text: b.th.Comment.Render(s)}) }

// outFile is the \o target: created 0600 on the first write, and truncated then when
// the path differs from the file last truncated.
// shortcut: \o naming the file already in use appends; track \o calls if a fresh file is expected.
type outFile struct {
	path  string
	trunc bool
	f     *os.File
}

func (o *outFile) Write(p []byte) (int, error) {
	if o.f == nil {
		flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
		if o.trunc {
			flags |= os.O_TRUNC
		}
		f, err := os.OpenFile(o.path, flags, 0o600)
		if err != nil {
			return 0, err
		}
		o.f = f
	}
	return o.f.Write(p)
}
