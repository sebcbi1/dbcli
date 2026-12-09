package execute

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// fake is a database/sql connector whose one connection records every call.
type fake struct {
	mu          sync.Mutex
	calls       []string // "query: ..." or "exec: ..."
	connects    int
	nexts       int // Next calls on zero-column results
	sawCanceled bool

	nrows     int   // rows per result, column "a"
	err       error // returned by every Query and Exec
	affected  int64
	closeErr  error
	started   chan struct{} // a blocking statement has started
	release   chan struct{} // the SessionDriver's Interrupt ends a blocked statement
	interrupt chan struct{} // when set, the SessionDriver's Interrupt waits on it
	ids       []string      // session ids Interrupt was called with
	finishes  bool          // a released statement ends without an error, as MySQL SLEEP() does
}

var errKilled = errors.New("query execution was interrupted")

func newFake() *fake {
	return &fake{nrows: 2, started: make(chan struct{}, 1), release: make(chan struct{}, 1)}
}

func (f *fake) Connect(context.Context) (driver.Conn, error) {
	f.mu.Lock()
	f.connects++
	f.mu.Unlock()
	return fakeConn{f}, nil
}
func (f *fake) Driver() driver.Driver { return nil }

func (f *fake) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// run records q and blocks on "block" until the context ends or Interrupt releases it.
func (f *fake) run(ctx context.Context, kind, q string) error {
	f.mu.Lock()
	f.calls = append(f.calls, kind+": "+q)
	err := f.err
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if strings.Contains(q, "block") {
		f.started <- struct{}{}
		select {
		case <-ctx.Done():
			f.mu.Lock()
			f.sawCanceled = true
			f.mu.Unlock()
			return ctx.Err()
		case <-f.release:
			if f.finishes {
				return nil
			}
			return errKilled
		}
	}
	return nil
}

type fakeConn struct{ f *fake }

func (c fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c fakeConn) Close() error                        { return nil }
func (c fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }

func (c fakeConn) QueryContext(ctx context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if err := c.f.run(ctx, "query", q); err != nil {
		return nil, err
	}
	cols := []string{"a"}
	switch strings.ToUpper(strings.Fields(q)[0]) {
	case "CREATE", "ALTER", "DROP", "SET", "USE", "RESET", "DISCARD", "ATTACH", "BEGIN", "GRANT":
		cols = nil
	}
	return &fakeRows{f: c.f, cols: cols, n: c.f.nrows}, nil
}

func (c fakeConn) ExecContext(ctx context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	if err := c.f.run(ctx, "exec", q); err != nil {
		return nil, err
	}
	if c.f.affected < 0 {
		return badResult{}, nil
	}
	return driver.RowsAffected(c.f.affected), nil
}

type badResult struct{ driver.Result }

func (badResult) RowsAffected() (int64, error) { return 0, errors.New("no count") }

type fakeRows struct {
	f    *fake
	cols []string
	n, i int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return r.f.closeErr }
func (r *fakeRows) Next(dest []driver.Value) error {
	if len(r.cols) == 0 {
		r.f.mu.Lock()
		r.f.nexts++
		r.f.mu.Unlock()
		return io.EOF
	}
	if r.i == r.n {
		return io.EOF
	}
	dest[0] = []byte(strconv.Itoa(r.i)) // bytes, so output consults ValueHints
	r.i++
	return nil
}

// plainDriver cancels statements through their context; sessionDriver interrupts on the "server".
type plainDriver struct{ name string }

func (d plainDriver) Name() string                                           { return d.name }
func (plainDriver) Schemes() []string                                        { return nil }
func (plainDriver) Network() bool                                            { return false }
func (plainDriver) DefaultPort() int                                         { return 0 }
func (plainDriver) Open(context.Context, connection.Target) (*sql.DB, error) { return nil, nil }
func (plainDriver) IsAuthError(error) bool                                   { return false }

type sessionDriver struct {
	plainDriver
	f *fake
}

func (sessionDriver) InitSession(context.Context, *sql.Conn, connection.Target) (string, error) {
	return "7", nil
}

func (d sessionDriver) Interrupt(_ context.Context, _ *sql.DB, id string) error {
	d.f.mu.Lock()
	d.f.ids = append(d.f.ids, id)
	wait := d.f.interrupt
	d.f.mu.Unlock()
	select {
	case d.f.release <- struct{}{}:
	default:
	}
	if wait != nil {
		<-wait
	}
	return nil
}

func (f *fake) interrupts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.ids)
}

// lostDriver reports errGone as a lost session, as the PostgreSQL and MySQL drivers do.
type lostDriver struct{ plainDriver }

var errGone = errors.New("FATAL: terminating connection")

func (lostDriver) IsConnLost(err error) bool { return errors.Is(err, errGone) }

type hintsDriver struct {
	plainDriver
	calls *atomic.Int32
}

func (h hintsDriver) IsBinary(string) bool  { h.calls.Add(1); return false }
func (h hintsDriver) IsFloat32(string) bool { return false }

func conn(t *testing.T, f *fake, d connection.Driver) *connection.Conn {
	t.Helper()
	db := sql.OpenDB(f)
	s, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); db.Close() })
	return &connection.Conn{Session: s, DB: db, Driver: d, SessionID: "7"}
}

type setup struct {
	settings    config.Settings
	ask         safety.Confirmer
	invalidated int
}

func runner(t *testing.T, f *fake, d connection.Driver, st *setup) *Runner {
	t.Helper()
	if st == nil {
		st = &setup{}
	}
	st.settings.Driver = d.Name()
	return New(conn(t, f, d), safety.New(st.settings, st.ask), func() { st.invalidated++ })
}

func sqlStmt(text string) sqllex.Stmt { return sqllex.Stmt{Text: text} }

var csv = output.Options{Format: output.FormatCSV}

func TestMode(t *testing.T) {
	for _, c := range []struct {
		sql, driver string
		exec, cmd   bool // cmd: a Query that returned no columns
	}{
		{"INSERT INTO t VALUES (1)", "postgres", true, true},
		{"UPDATE t SET a = 1 WHERE b = 2", "postgres", true, true},
		{"DELETE FROM t WHERE a = 1", "postgres", true, true},
		{"MERGE INTO t USING s ON t.a = s.a WHEN MATCHED THEN DELETE", "postgres", true, true},
		{"REPLACE INTO t VALUES (1)", "mysql", true, true},
		{"UPDATE \"returning\" SET a = 1", "postgres", true, true},
		{"INSERT INTO t VALUES (1) RETURNING id", "postgres", false, false},
		{"insert into t values (1) returning id", "sqlite", false, false},
		{"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", "postgres", false, false},
		{"SELECT 'RETURNING'", "postgres", false, false},
		{"SELECT 1", "postgres", false, false},
		{"CALL p()", "mysql", false, false},
		{"ANALYZE TABLE t", "mysql", false, false},
		{"FROBNICATE t", "postgres", false, false},
		{"CREATE TABLE t (a int)", "postgres", false, true},
		{"BEGIN", "postgres", false, true},
		{"SET x = 1", "postgres", false, true},
		{"USE db", "mysql", false, true},
	} {
		t.Run(c.sql, func(t *testing.T) {
			f := newFake()
			r := runner(t, f, plainDriver{c.driver}, nil)
			res, err := r.Run(context.Background(), sqlStmt(c.sql), io.Discard, csv)
			if err != nil {
				t.Fatal(err)
			}
			want := "query: "
			if c.exec {
				want = "exec: "
			}
			if calls := f.log(); len(calls) != 1 || calls[0] != want+c.sql {
				t.Errorf("calls %q, want %q", calls, want+c.sql)
			}
			if (res.Kind == Command) != c.cmd {
				t.Errorf("kind %v", res.Kind)
			}
			if c.cmd && !c.exec && f.nexts != 1 {
				t.Errorf("Next called %d times on a zero-column result", f.nexts)
			}
		})
	}
}

func TestSafety(t *testing.T) {
	yes := func(string) (bool, error) { return true, nil }
	for _, c := range []struct {
		name    string
		stmt    sqllex.Stmt
		st      setup
		want    error
		calls   int
		answers []bool
	}{
		{"read-only write", sqlStmt("DELETE FROM t"), setup{settings: config.Settings{ReadOnly: true}}, safety.ErrReadOnly, 0, nil},
		{"read-only with --yes", sqlStmt("INSERT INTO t VALUES (1)"), setup{settings: config.Settings{ReadOnly: true}, ask: yes}, safety.ErrReadOnly, 0, nil},
		{"declined", sqlStmt("DROP TABLE t"), setup{settings: config.Settings{ConfirmDestructive: true}}, safety.ErrDeclined, 0, []bool{false}},
		{"confirmed", sqlStmt("DROP TABLE t"), setup{settings: config.Settings{ConfirmDestructive: true}}, nil, 1, []bool{true}},
		{"meta", sqllex.Stmt{Text: `\dt`, Meta: true}, setup{}, safety.ErrNotSQL, 0, nil},
		{"open", sqllex.Stmt{Text: "SELECT 'x", Open: true}, setup{}, safety.ErrNotSQL, 0, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := 0
			if c.answers != nil {
				c.st.ask = func(string) (bool, error) { asked++; return c.answers[asked-1], nil }
			}
			f := newFake()
			r := runner(t, f, plainDriver{"postgres"}, &c.st)
			_, err := r.Run(context.Background(), c.stmt, io.Discard, csv)
			if !errors.Is(err, c.want) || (c.want == nil) != (err == nil) {
				t.Errorf("err %v, want %v", err, c.want)
			}
			if n := len(f.log()); n != c.calls {
				t.Errorf("%d driver calls, want %d", n, c.calls)
			}
			if asked != len(c.answers) {
				t.Errorf("asked %d times", asked)
			}
			if c.want != nil && c.st.invalidated != 0 {
				t.Error("a refused statement invalidated")
			}
		})
	}
}

func TestStatus(t *testing.T) {
	for _, c := range []struct {
		r    Result
		want string
	}{
		{Result{Kind: Command, Verb: "INSERT", Affected: 1}, "OK, 1 row affected"},
		{Result{Kind: Command, Verb: "DELETE", Affected: 3}, "OK, 3 rows affected"},
		{Result{Kind: Command, Verb: "UPDATE", Affected: -1}, "OK"},
		{Result{Kind: Command, Verb: "CREATE", Affected: -1}, "OK"},
		{Result{Kind: Command, Verb: "CREATE", Affected: 0}, "OK"},
		{Result{Kind: Rows, Verb: "INSERT", Rows: 2}, "OK"},
	} {
		if got := c.r.Status(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
	if got := (Result{Elapsed: 12 * time.Millisecond}).Timing(); got != "Time: 0.012s" {
		t.Errorf("Timing %q", got)
	}

	f := newFake()
	f.affected = 3
	r := runner(t, f, plainDriver{"postgres"}, nil)
	if res, err := r.Run(context.Background(), sqlStmt("INSERT INTO t VALUES (1), (2), (3)"), io.Discard, csv); err != nil || res.Status() != "OK, 3 rows affected" || res.Verb != "INSERT" {
		t.Errorf("INSERT: %+v %v", res, err)
	}
	f.affected = -1
	if res, err := r.Run(context.Background(), sqlStmt("INSERT INTO t VALUES (1)"), io.Discard, csv); err != nil || res.Status() != "OK" {
		t.Errorf("unknown count: %+v %v", res, err)
	}
	if res, err := r.Run(context.Background(), sqlStmt("CREATE TABLE t (a int)"), io.Discard, csv); err != nil || res.Status() != "OK" {
		t.Errorf("CREATE: %+v %v", res, err)
	}
}

func TestInvalidate(t *testing.T) {
	for _, c := range []struct {
		sql  string
		want int
		fail bool
	}{
		{"CREATE TABLE t (a int)", 1, false}, {"ALTER TABLE t ADD b int", 1, false}, {"DROP TABLE t", 1, false},
		{"SET search_path = x", 1, false}, {"USE db", 1, false}, {"RESET ALL", 1, false}, {"DISCARD ALL", 1, false},
		{"ATTACH 'x.db' AS x", 1, false},
		{"SELECT 1", 0, false}, {"INSERT INTO t VALUES (1)", 0, false}, {"GRANT SELECT ON t TO u", 0, false}, {"BEGIN", 0, false},
		{"CREATE TABLE t (a int)", 0, true},
	} {
		f := newFake()
		if c.fail {
			f.err = errors.New("relation exists")
		}
		var st setup
		r := runner(t, f, plainDriver{"postgres"}, &st)
		r.Run(context.Background(), sqlStmt(c.sql), io.Discard, csv)
		if st.invalidated != c.want {
			t.Errorf("%s (fail %v): invalidated %d times, want %d", c.sql, c.fail, st.invalidated, c.want)
		}
	}
}

func TestVerticalAndHints(t *testing.T) {
	f := newFake()
	var n atomic.Int32
	r := runner(t, f, hintsDriver{plainDriver{"postgres"}, &n}, nil)
	var a, b bytes.Buffer
	if _, err := r.Run(context.Background(), sqllex.Stmt{Text: "SELECT 1", Vertical: true}, &a, csv); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), &b, csv); err != nil {
		t.Fatal(err)
	}
	if b.String() != "a\n0\n1\n" || a.String() == b.String() || !strings.Contains(a.String(), "a | 0") {
		t.Errorf("vertical %q, then %q", a.String(), b.String())
	}
	if n.Load() == 0 {
		t.Error("the driver's ValueHints did not reach output")
	}

	n.Store(0)
	var mine atomic.Int32
	o := csv
	o.Hints = hintsDriver{calls: &mine}
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, o); err != nil {
		t.Fatal(err)
	}
	if n.Load() != 0 || mine.Load() == 0 {
		t.Errorf("caller hints not kept: driver %d, caller %d", n.Load(), mine.Load())
	}
}

// runBlocked starts a blocking statement and waits until the fake has it.
func runBlocked(t *testing.T, r *Runner, f *fake, ctx context.Context) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := r.Run(ctx, sqlStmt("SELECT block"), io.Discard, csv)
		done <- err
	}()
	<-f.started
	return done
}

func TestInterruptPlainDriver(t *testing.T) {
	f := newFake()
	r := runner(t, f, plainDriver{"sqlite"}, nil)
	done := runBlocked(t, r, f, context.Background())
	if err := r.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrInterrupted) || err.Error() != "canceled" {
		t.Fatalf("Run = %v", err)
	}
	if !f.sawCanceled {
		t.Error("the statement context was not cancelled")
	}
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil {
		t.Errorf("next Run: %v", err)
	}
}

func TestInterruptSessionDriver(t *testing.T) {
	f := newFake()
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	if err := r.Interrupt(context.Background()); err != nil || f.interrupts() != 0 {
		t.Fatalf("idle Interrupt: %v, %d calls", err, f.interrupts())
	}
	done := runBlocked(t, r, f, context.Background())
	r.Interrupt(context.Background())
	if err := <-done; !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Run = %v", err)
	}
	if f.ids[0] != "7" || f.interrupts() != 1 || f.sawCanceled {
		t.Errorf("ids %v, canceled %v", f.ids, f.sawCanceled)
	}
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil {
		t.Errorf("next Run: %v", err)
	}
}

// An interrupted statement that still ends without an error (MySQL SLEEP() returns 1) is reported as such.
func TestInterruptFinished(t *testing.T) {
	f := newFake()
	f.finishes = true
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	type out struct {
		res Result
		err error
	}
	done := make(chan out)
	go func() {
		res, err := r.Run(context.Background(), sqlStmt("SELECT block"), io.Discard, csv)
		done <- out{res, err}
	}()
	<-f.started
	r.Interrupt(context.Background())
	if o := <-done; o.err != nil || !o.res.Interrupted {
		t.Fatalf("Run = %+v, %v", o.res, o.err)
	}
	if res, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil || res.Interrupted {
		t.Errorf("next Run: %+v %v", res, err)
	}
}

// Success 4: a cancelled parent takes the Interrupt path; the driver's context is not cancelled.
func TestParentCancel(t *testing.T) {
	f := newFake()
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := runBlocked(t, r, f, ctx)
	cancel()
	if err := <-done; !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Run = %v", err)
	}
	if f.interrupts() != 1 || f.sawCanceled {
		t.Errorf("interrupts %d, canceled %v", f.interrupts(), f.sawCanceled)
	}
}

// A parent cancelled before the send: nothing is sent and nothing is interrupted.
func TestParentCancelledBefore(t *testing.T) {
	f := newFake()
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Run(ctx, sqlStmt("SELECT 1"), io.Discard, csv); !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Run = %v", err)
	}
	if len(f.log()) != 0 || f.interrupts() != 0 {
		t.Errorf("calls %v, interrupts %d", f.log(), f.interrupts())
	}
}

// No late interrupt: Run waits for an Interrupt in flight, and one after Run calls nothing.
func TestInterruptInFlight(t *testing.T) {
	f := newFake()
	f.interrupt = make(chan struct{})
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	done := runBlocked(t, r, f, context.Background())
	go r.Interrupt(context.Background())
	select {
	case err := <-done:
		t.Fatalf("Run returned during the Interrupt call: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(f.interrupt)
	if err := <-done; !errors.Is(err, ErrInterrupted) {
		t.Fatalf("Run = %v", err)
	}
	r.Interrupt(context.Background())
	if f.interrupts() != 1 {
		t.Errorf("%d interrupts", f.interrupts())
	}
}

// An "interrupted" error nobody asked for is a real error.
func TestForeignKill(t *testing.T) {
	f := newFake()
	f.err = errKilled
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != errKilled {
		t.Errorf("Run = %v", err)
	}
}

func TestBusy(t *testing.T) {
	f := newFake()
	asked := 0
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, &setup{settings: config.Settings{ConfirmDestructive: true},
		ask: func(string) (bool, error) { asked++; return true, nil }})
	done := runBlocked(t, r, f, context.Background())
	if _, err := r.Run(context.Background(), sqlStmt("DROP TABLE t"), io.Discard, csv); !errors.Is(err, ErrBusy) {
		t.Errorf("second Run = %v", err)
	}
	if n := len(f.log()); n != 1 || asked != 0 {
		t.Errorf("%d calls, asked %d", n, asked)
	}
	r.Interrupt(context.Background())
	<-done
}

func TestRowLimit(t *testing.T) {
	f := newFake()
	f.nrows = 1000
	f.closeErr = errors.New("closed after the kill")
	r := runner(t, f, sessionDriver{plainDriver{"mysql"}, f}, nil)
	o := csv
	o.RowLimit = 2
	var b bytes.Buffer
	res, err := r.Run(context.Background(), sqlStmt("SELECT a FROM big"), &b, o)
	if err != nil || !res.Truncated || res.Rows != 2 || res.Kind != Rows {
		t.Fatalf("%+v %v", res, err)
	}
	if f.interrupts() != 1 {
		t.Errorf("%d interrupts", f.interrupts())
	}
	f.closeErr = nil
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil {
		t.Errorf("next Run: %v", err)
	}
}

func TestErrors(t *testing.T) {
	f := newFake()
	f.err = driver.ErrBadConn
	r := runner(t, f, plainDriver{"postgres"}, nil)
	var b bytes.Buffer
	_, err := r.Run(context.Background(), sqlStmt("SELECT 1"), &b, csv)
	if !errors.Is(err, ErrConnLost) || !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("Run = %v", err)
	}
	f.err = nil
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), &b, csv); !errors.Is(err, ErrConnLost) {
		t.Errorf("after a lost connection: %v", err)
	}
	if f.connects != 1 || b.Len() != 0 {
		t.Errorf("connects %d, wrote %q", f.connects, b.String())
	}

	f = newFake()
	f.err = errGone
	r = runner(t, f, lostDriver{plainDriver{"postgres"}}, nil)
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), &b, csv); !errors.Is(err, ErrConnLost) ||
		!errors.Is(err, driver.ErrBadConn) || !errors.Is(err, errGone) {
		t.Errorf("reported lost: %v", err)
	}

	f = newFake()
	server := errors.New(`syntax error at or near "x"`)
	f.err = server
	r = runner(t, f, plainDriver{"postgres"}, nil)
	b.Reset()
	if _, err := r.Run(context.Background(), sqlStmt("SELECT secret_text x"), &b, csv); err != server || b.Len() != 0 {
		t.Errorf("Run = %v, wrote %q", err, b.String())
	}
}

func TestRace(t *testing.T) {
	f := newFake()
	r := runner(t, f, plainDriver{"sqlite"}, nil)
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			time.Sleep(time.Duration(i%3) * 100 * time.Microsecond)
			r.Interrupt(context.Background())
		})
		if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil && !errors.Is(err, ErrInterrupted) {
			t.Fatalf("Run %d = %v", i, err)
		}
	}
	wg.Wait()
	if _, err := r.Run(context.Background(), sqlStmt("SELECT 1"), io.Discard, csv); err != nil {
		t.Errorf("after the loop: %v", err)
	}
}
