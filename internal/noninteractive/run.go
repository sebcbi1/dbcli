// Package noninteractive runs statements from -c or standard input with no
// prompt, prints the results and returns an exit code a script can test.
package noninteractive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

const (
	exitOK          = 0
	exitFailed      = 1
	exitConnLost    = 3
	exitInterrupted = 130
)

var (
	errNoMeta   = errors.New("meta-commands are not available in this mode")
	errQuitSQL  = errors.New("a meta-command cannot both quit and run SQL")
	errOpenText = errors.New("unterminated string, comment or block")
)

type Runner interface {
	Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error)
}

// Meta runs one backslash line. quit is true for \q. A non-empty runSQL is SQL
// to run in place of the line (a saved query). Setting both is an error.
type Meta func(ctx context.Context, line string, w io.Writer) (quit bool, runSQL string, err error)

type Deps struct {
	Runner  Runner
	Meta    Meta           // may be nil: every meta line is an error
	Env     sqllex.Env     // dialect and starting terminator
	Output  output.Options // RowLimit is ignored: batch has no row limit
	Pager   string         // config `pager`; only a command is used here, and only on a terminal
	Dest    string         // --output, "" = stdout
	Verbose bool           // status and timing on Stderr
	Stdout  io.Writer
	Stderr  io.Writer
}

type Input struct {
	Command    string // -c text, used when HasCommand
	HasCommand bool
	Stdin      io.Reader // used when !HasCommand
}

// Run returns the exit code: 0, 1, 3 or 130. It never calls os.Exit.
func Run(ctx context.Context, in Input, d Deps) int {
	var src io.Reader = &ctxReader{ctx: ctx, r: in.Stdin}
	if in.HasCommand {
		src = strings.NewReader(in.Command)
	}
	opts := d.Output
	opts.RowLimit = 0
	opts.Footer = opts.Format == output.FormatTable || opts.Format == output.FormatFancyGrid
	if d.Dest != "" { // a file gets no styling, no terminal escaping and no terminal width
		opts.Styles, opts.Terminal, opts.Width = output.Styles{}, false, 0
	}
	b := &batch{d: &d, out: &dest{d: &d}, opts: opts}
	lines := &lineCounter{r: src}
	code := b.loop(ctx, sqllex.NewSplitter(lines, d.Env), lines)
	if err := b.out.Close(); err != nil && code == exitOK {
		return b.fail("writing output", err)
	}
	return code
}

type batch struct {
	d    *Deps
	out  *dest
	opts output.Options
	n    int // statements sent so far
}

// loop stops at the first error; earlier statements stay applied.
// shortcut: no --continue-on-error, add it when a user restoring a dump asks.
// shortcut: batch does not track transactions; a \d inside an explicit BEGIN on PostgreSQL whose scope read passes the 2 s timer aborts that transaction; upgrade when non-interactive tracks txn state.
func (b *batch) loop(ctx context.Context, sp *sqllex.Splitter, lines *lineCounter) int {
	for {
		stmt, err := sp.Next()
		if errors.Is(err, io.EOF) {
			return exitOK
		}
		if err != nil {
			return b.fail("reading input", err)
		}
		line := lines.at(stmt.Start)
		switch {
		case stmt.Meta:
			if code, done := b.meta(ctx, stmt.Text, line); done {
				return code
			}
		case stmt.Open:
			fmt.Fprintf(b.d.Stderr, "ERROR: %v at line %d\n", errOpenText, line)
			return exitFailed
		default:
			b.n++
			if err := b.exec(ctx, stmt); err != nil {
				return b.fail(fmt.Sprintf("statement %d, line %d", b.n, line), err)
			}
		}
	}
}

// meta runs a backslash line through the hook, then the SQL it returns.
func (b *batch) meta(ctx context.Context, text string, line int) (code int, done bool) {
	if !strings.HasPrefix(text, `\`) {
		return 0, false // a DELIMITER line, already applied by the splitter
	}
	where := fmt.Sprintf("line %d", line)
	if b.d.Meta == nil {
		return b.fail(where, errNoMeta), true
	}
	quit, runSQL, err := b.d.Meta(ctx, text, b.out)
	if cerr := b.out.endResult(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return b.fail(where, err), true
	case quit && runSQL != "":
		return b.fail(where, errQuitSQL), true
	case quit:
		return exitOK, true
	}
	// A saved query never inherits a DELIMITER and never reaches Meta: a meta
	// line in it goes to the Runner, which refuses it.
	sp := sqllex.NewStringSplitter(runSQL, sqllex.Env{Dialect: b.d.Env.Dialect})
	for {
		stmt, err := sp.Next()
		if errors.Is(err, io.EOF) {
			return 0, false
		}
		if err == nil && stmt.Open {
			err = errOpenText
		}
		if err == nil {
			err = b.exec(ctx, stmt)
		}
		if err != nil {
			return b.fail(where, err), true
		}
	}
}

func (b *batch) exec(ctx context.Context, stmt sqllex.Stmt) error {
	res, err := b.d.Runner.Run(ctx, stmt, b.out, b.opts)
	if cerr := b.out.endResult(); err == nil {
		err = cerr
	}
	if err == nil && b.d.Verbose {
		fmt.Fprintf(b.d.Stderr, "%s\n%s\n", res.Status(), res.Timing())
	}
	if err == nil && res.Interrupted { // the user asked to stop: say why the output looks normal, then stop
		fmt.Fprintln(b.d.Stderr, execute.InterruptedNote)
		err = execute.ErrInterrupted
	}
	return err
}

// fail prints the error, never the statement text, and returns its exit code.
func (b *batch) fail(where string, err error) int {
	fmt.Fprintf(b.d.Stderr, "ERROR: %s: %s\n", where, output.ErrorText(err))
	switch {
	// shortcut: SIGTERM also gives 130, not 143.
	case errors.Is(err, execute.ErrInterrupted), errors.Is(err, context.Canceled):
		return exitInterrupted
	case errors.Is(err, execute.ErrConnLost):
		return exitConnLost
	}
	return exitFailed
}
