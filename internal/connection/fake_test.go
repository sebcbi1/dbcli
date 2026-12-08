package connection

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
)

// fakeConnector opens fakeConns and counts them.
type fakeConnector struct {
	opened  atomic.Int32
	block   bool  // Connect blocks until ctx is done
	err     error // Connect returns this
	lastBad atomic.Pointer[fakeConn]
}

func (c *fakeConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if c.err != nil {
		return nil, c.err
	}
	c.opened.Add(1)
	fc := &fakeConn{}
	c.lastBad.Store(fc)
	return fc, nil
}
func (c *fakeConnector) Driver() driver.Driver { return nil }

type fakeConn struct {
	mu  sync.Mutex
	bad bool
	log []string
}

func (c *fakeConn) markBad() { c.mu.Lock(); c.bad = true; c.mu.Unlock() }
func (c *fakeConn) isBad() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bad
}
func (c *fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *fakeConn) Close() error                        { return nil }
func (c *fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("no tx") }
func (c *fakeConn) QueryContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Rows, error) {
	if c.isBad() {
		return nil, driver.ErrBadConn
	}
	c.mu.Lock()
	c.log = append(c.log, q)
	c.mu.Unlock()
	return &fakeRows{n: 3}, nil
}
func (c *fakeConn) ExecContext(_ context.Context, q string, _ []driver.NamedValue) (driver.Result, error) {
	if c.isBad() {
		return nil, driver.ErrBadConn
	}
	c.mu.Lock()
	c.log = append(c.log, q)
	c.mu.Unlock()
	return driver.RowsAffected(0), nil
}
func (c *fakeConn) ResetSession(context.Context) error {
	if c.isBad() {
		return driver.ErrBadConn
	}
	return nil
}

type fakeRows struct{ n int }

func (r *fakeRows) Columns() []string { return []string{"x"} }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.n == 0 {
		return io.EOF
	}
	r.n--
	dest[0] = int64(r.n)
	return nil
}

// fakeDriver is a registered Driver backed by a fakeConnector.
type fakeDriver struct {
	name     string
	network  bool
	conn     *fakeConnector
	openErr  error        // Open returns this (driver error text)
	authErrs int          // the first authErrs Opens fail with errAuth
	opens    atomic.Int32 // Open calls
	targets  []Target     // every Target Open saw
	mu       sync.Mutex
}

var errAuth = errors.New("password authentication failed")

func (d *fakeDriver) Name() string      { return d.name }
func (d *fakeDriver) Schemes() []string { return []string{d.name + "-scheme"} }
func (d *fakeDriver) Network() bool     { return d.network }
func (d *fakeDriver) DefaultPort() int {
	if d.network {
		return 4242
	}
	return 0
}
func (d *fakeDriver) IsAuthError(err error) bool { return errors.Is(err, errAuth) }
func (d *fakeDriver) Open(_ context.Context, t Target) (*sql.DB, error) {
	n := d.opens.Add(1)
	d.mu.Lock()
	d.targets = append(d.targets, t)
	d.mu.Unlock()
	if int(n) <= d.authErrs {
		return nil, errAuth
	}
	if d.openErr != nil {
		return nil, d.openErr
	}
	return sql.OpenDB(d.conn), nil
}

// fakeSessionDriver adds SessionDriver.
type fakeSessionDriver struct {
	*fakeDriver
	inits      atomic.Int32
	initErr    error
	interrupts []string
}

func (d *fakeSessionDriver) InitSession(ctx context.Context, s *sql.Conn, t Target) (string, error) {
	d.inits.Add(1)
	if d.initErr != nil {
		return "", d.initErr
	}
	if _, err := s.ExecContext(ctx, "init"); err != nil {
		return "", err
	}
	return "sid-7", nil
}
func (d *fakeSessionDriver) Interrupt(_ context.Context, _ *sql.DB, id string) error {
	d.interrupts = append(d.interrupts, id)
	return nil
}

var fakeSeq atomic.Int32

// newFake registers a fresh fake driver under a unique name.
func newFake(t *testing.T, network bool) *fakeDriver {
	t.Helper()
	d := &fakeDriver{name: "fake" + itoa(int(fakeSeq.Add(1))), network: network, conn: &fakeConnector{}}
	Register(d)
	return d
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for ; n > 0; n /= 10 {
		s = string(rune('0'+n%10)) + s
	}
	return s
}
