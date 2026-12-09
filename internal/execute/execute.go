// Package execute runs one statement on the session: the safety check, Query or
// Exec, the interrupt path, timing and schema invalidation live here once.
package execute

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

var (
	ErrInterrupted = errors.New("canceled")                       // the caller's Interrupt stopped the statement
	ErrConnLost    = errors.New("connection lost")                // wraps driver.ErrBadConn; session state is gone
	ErrBusy        = errors.New("a statement is already running") // one Runner runs one statement at a time
)

// interruptTimeout bounds an Interrupt started by a cancelled parent or by the row limit.
const interruptTimeout = 5 * time.Second

// Kind says whether a statement returned a result set.
type Kind int

const (
	Rows Kind = iota
	Command
)

type Result struct {
	Kind      Kind
	Verb      string        // first keyword, upper-case
	Rows      int           // Rows: rows rendered
	Truncated bool          // Rows: the row limit stopped the statement
	Affected  int64         // Command: rows affected, -1 when unknown
	Elapsed   time.Duration // from sending to the end of Render or Exec
	// Interrupted: Interrupt was called, yet the statement ended without an error, so the result
	// is shown as the server sent it (an interrupted MySQL SLEEP() returns 1). Callers print InterruptedNote.
	Interrupted bool
}

// InterruptedNote explains a Result with Interrupted set.
const InterruptedNote = "Note: the statement was interrupted but ended without an error; its result may be partial (an interrupted MySQL SLEEP() returns 1)."

// Status is "OK", "OK, 1 row affected" or "OK, 3 rows affected".
func (r Result) Status() string {
	if _, dml := execVerbs[r.Verb]; r.Kind != Command || !dml || r.Affected < 0 {
		return "OK"
	}
	if r.Affected == 1 {
		return "OK, 1 row affected"
	}
	return fmt.Sprintf("OK, %d rows affected", r.Affected)
}

// Timing is "Time: 0.012s".
func (r Result) Timing() string { return fmt.Sprintf("Time: %.3fs", r.Elapsed.Seconds()) }

// Runner runs statements on one connection's session, one at a time.
type Runner struct {
	conn       *connection.Conn
	guard      safety.Guard
	dialect    sqllex.Dialect
	invalidate func()

	mu                   sync.Mutex // held by Interrupt and stop for their whole call, and by end
	running              bool
	cancel               context.CancelFunc
	interrupted, stopped bool
}

// New builds a runner. invalidate runs after a successful DDL or session statement; nil is allowed.
func New(c *connection.Conn, g safety.Guard, invalidate func()) *Runner {
	if invalidate == nil {
		invalidate = func() {}
	}
	return &Runner{conn: c, guard: g, dialect: sqllex.DialectFor(c.Driver.Name()), invalidate: invalidate}
}

func (r *Runner) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running
}

// Run checks, sends and renders one statement. Nothing is written to w until the server has
// returned the column list.
func (r *Runner) Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (Result, error) {
	if r.busy() { // before Check, so a busy runner never asks for a confirmation
		return Result{}, ErrBusy
	}
	if err := r.guard.Check(stmt); err != nil {
		return Result{}, err
	}
	if ctx.Err() != nil { // a SIGINT between statements: send nothing, rather than kill an idle session
		return Result{}, ErrInterrupted
	}
	sctx, end, err := r.begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer end()

	info := sqllex.Classify(stmt.Text, r.dialect)
	start := time.Now()
	res, err := r.send(sctx, stmt, info, w, o)
	res.Elapsed = time.Since(start)
	res.Verb = info.Verb
	if err = r.classify(err); err != nil {
		return res, err
	}
	r.mu.Lock()
	res.Interrupted = r.interrupted
	r.mu.Unlock()
	if changesScope(info) {
		r.invalidate()
	}
	return res, nil
}

// begin marks the runner busy, makes the statement context, and watches the parent.
func (r *Runner) begin(ctx context.Context) (context.Context, func(), error) {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return nil, nil, ErrBusy
	}
	// The statement context is never cancelled by the parent: on MySQL that would close the session.
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.running, r.cancel, r.interrupted, r.stopped = true, cancel, false, false
	r.mu.Unlock()

	done, watched := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watched)
		select {
		case <-ctx.Done():
			ictx, c := context.WithTimeout(context.Background(), interruptTimeout)
			defer c()
			r.Interrupt(ictx)
		case <-done:
		}
	}()
	return sctx, func() {
		close(done)
		<-watched
		r.mu.Lock() // waits for an Interrupt in flight
		defer r.mu.Unlock()
		r.running = false
		r.cancel()
		r.cancel = nil
	}, nil
}

// Interrupt stops the running statement through Conn.Interrupt. With nothing running it does nothing.
func (r *Runner) Interrupt(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return nil
	}
	r.interrupted = true
	return r.conn.Interrupt(ctx, r.cancel)
}

// stop is output's Options.Stop: the row limit or a closed pager ends the statement.
func (r *Runner) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.running {
		return
	}
	r.stopped = true
	ctx, c := context.WithTimeout(context.Background(), interruptTimeout)
	defer c()
	r.conn.Interrupt(ctx, r.cancel) // a failed stop only makes Close drain the rest
}

func (r *Runner) send(ctx context.Context, stmt sqllex.Stmt, info sqllex.Info, w io.Writer, o output.Options) (Result, error) {
	s := r.conn.Session
	if useExec(stmt.Text, info, r.dialect) {
		res := Result{Kind: Command, Affected: -1}
		sr, err := s.ExecContext(ctx, stmt.Text)
		if err != nil {
			return res, err
		}
		if n, err := sr.RowsAffected(); err == nil {
			res.Affected = n
		}
		return res, nil
	}
	rows, err := s.QueryContext(ctx, stmt.Text)
	if err != nil {
		return Result{}, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return Result{}, err
	}
	if len(cols) == 0 { // CREATE, BEGIN, SET: step once so a lazy driver has run it
		rows.Next()
		if err := rows.Err(); err != nil {
			return Result{}, err
		}
		return Result{Kind: Command, Affected: -1}, rows.Close()
	}
	o.Stop = r.stop
	if o.Hints == nil {
		if h, ok := r.conn.Driver.(connection.ValueHints); ok {
			o.Hints = h
		}
	}
	if stmt.Vertical {
		o.Format = output.FormatVertical
	}
	// shortcut: only the first result set is shown; loop on rows.NextResultSet when someone needs a MySQL procedure with several results.
	info2, err := output.Render(w, rows, o)
	return Result{Kind: Rows, Rows: info2.Rows, Truncated: info2.Truncated}, err
}

// classify maps an error to ErrConnLost or ErrInterrupted, drops the expected error of a
// stopped statement, and passes any other error through unchanged.
func (r *Runner) classify(err error) error {
	if err == nil {
		return nil
	}
	if d, ok := r.conn.Driver.(connection.ConnLostReporter); ok && !errors.Is(err, driver.ErrBadConn) && d.IsConnLost(err) {
		err = fmt.Errorf("%w: %w", driver.ErrBadConn, err)
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) { // ErrConnDone: later calls on the dead session
		return fmt.Errorf("%w (session state such as SET, USE, transactions and temp tables is gone): %w", ErrConnLost, err)
	}
	r.mu.Lock()
	interrupted, stopped := r.interrupted, r.stopped
	r.mu.Unlock()
	switch {
	case interrupted:
		return ErrInterrupted
	case stopped:
		return nil
	}
	return err
}
