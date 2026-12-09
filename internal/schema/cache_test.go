package schema

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeCatalog counts scope reads and loads; gate, when set, holds every load until closed.
type fakeCatalog struct {
	scopes, loads atomic.Int32
	scopeErr      error
	loadErr       atomic.Pointer[error]
	scopeWait     time.Duration // the scope read waits this long or until its context ends
	gate          chan struct{}
	scopeVal      []string
}

func (f *fakeCatalog) scope(ctx context.Context, _ queryer) ([]string, error) {
	f.scopes.Add(1)
	if f.scopeWait > 0 {
		select {
		case <-time.After(f.scopeWait):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return f.scopeVal, f.scopeErr
}

func (f *fakeCatalog) relations(ctx context.Context, _ queryer, scope []string) ([]*Relation, error) {
	f.loads.Add(1)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if e := f.loadErr.Load(); e != nil {
		return nil, *e
	}
	return []*Relation{rel(scope[0], "t")}, nil
}

func (f *fakeCatalog) databases(context.Context, queryer) ([]string, error) {
	return []string{"main"}, nil
}

type fakeConn struct{ closed *atomic.Int32 }

func (fakeConn) QueryContext(context.Context, string, ...any) (*sql.Rows, error) { return nil, nil }
func (c fakeConn) Close() error                                                  { c.closed.Add(1); return nil }

type harness struct {
	cat        *fakeCatalog
	k          *Cache
	errs       []error
	mu         sync.Mutex
	interrupts atomic.Int32
	closed     atomic.Int32
}

func newHarness(t *testing.T) *harness {
	h := &harness{cat: &fakeCatalog{scopeVal: []string{"main"}}}
	h.k = newCache(h.cat, nil,
		func(context.Context) (poolConn, error) { return fakeConn{&h.closed}, nil },
		func(_ context.Context, cancel context.CancelFunc) error { h.interrupts.Add(1); cancel(); return nil },
		func(err error) { h.mu.Lock(); h.errs = append(h.errs, err); h.mu.Unlock() })
	t.Cleanup(h.k.Close)
	return h
}

func (h *harness) reported() []error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]error(nil), h.errs...)
}

// wait polls until the cache has no running load.
func (h *harness) wait(t *testing.T) {
	t.Helper()
	for range 500 {
		h.k.mu.Lock()
		busy := h.k.loading
		h.k.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("load did not finish")
}

func TestKickLoadsOnceAndStaysFresh(t *testing.T) {
	h := newHarness(t)
	if h.k.Snapshot() != nil {
		t.Fatal("snapshot before the first load")
	}
	if err := h.k.Kick(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.wait(t)
	s := h.k.Snapshot()
	if s == nil || len(s.Relations()) != 1 || h.closed.Load() != 1 {
		t.Fatalf("snapshot %v, pool conns closed %d", s, h.closed.Load())
	}
	h.k.Kick(context.Background())
	h.k.Kick(context.Background())
	if h.cat.scopes.Load() != 1 || h.cat.loads.Load() != 1 {
		t.Errorf("a fresh snapshot read the session: scopes %d loads %d", h.cat.scopes.Load(), h.cat.loads.Load())
	}
	h.k.Invalidate()
	h.k.Kick(context.Background())
	h.wait(t)
	if h.cat.scopes.Load() != 2 || h.cat.loads.Load() != 2 || h.k.Snapshot() == s {
		t.Errorf("Invalidate then Kick must reload: scopes %d loads %d", h.cat.scopes.Load(), h.cat.loads.Load())
	}
}

func TestSnapshotDoesNotBlockAndOneLoadAtATime(t *testing.T) {
	h := newHarness(t)
	h.cat.gate = make(chan struct{})
	h.k.Kick(context.Background())
	start := time.Now()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				h.k.Snapshot()
			}
		})
	}
	wg.Wait()
	if time.Since(start) > time.Second {
		t.Fatal("Snapshot waited for the load")
	}
	h.k.Invalidate()
	h.k.Kick(context.Background())
	if h.cat.loads.Load() > 1 || h.cat.scopes.Load() != 1 {
		t.Errorf("a second Kick started work while a load ran: loads %d", h.cat.loads.Load())
	}
	close(h.cat.gate)
	h.wait(t)
	// The Invalidate during the load made its result stale.
	h.k.Kick(context.Background())
	h.wait(t)
	if h.cat.loads.Load() != 2 {
		t.Errorf("an Invalidate during a load must mark it stale: loads %d", h.cat.loads.Load())
	}
}

func TestFailedLoadReportsOnce(t *testing.T) {
	h := newHarness(t)
	h.k.Kick(context.Background())
	h.wait(t)
	good := h.k.Snapshot()
	boom := errors.New("catalog broke")
	h.cat.loadErr.Store(&boom)
	h.k.Invalidate()
	for range 3 {
		h.k.Kick(context.Background())
		h.wait(t)
	}
	if errs := h.reported(); len(errs) != 1 || !errors.Is(errs[0], boom) || !strings.Contains(errs[0].Error(), "schema") {
		t.Fatalf("reported %v, want one wrapped error", errs)
	}
	if h.k.Snapshot() != good || h.cat.loads.Load() != 2 {
		t.Fatalf("a failed load must keep the snapshot and not retry: loads %d", h.cat.loads.Load())
	}
	if err := h.k.Refresh(context.Background()); !errors.Is(err, boom) || h.k.Snapshot() != good {
		t.Fatalf("Refresh: %v", err)
	}
	h.cat.loadErr.Store(nil)
	if err := h.k.Refresh(context.Background()); err != nil || h.k.Snapshot() == good {
		t.Fatalf("Refresh after the fix: %v", err)
	}
	h.k.Invalidate()
	h.k.Kick(context.Background())
	h.wait(t)
	if h.cat.loads.Load() != 5 {
		t.Errorf("Invalidate must clear the failure: loads %d", h.cat.loads.Load())
	}
}

func TestScopeErrorStartsNoLoad(t *testing.T) {
	h := newHarness(t)
	h.cat.scopeErr = errors.New("no session")
	if err := h.k.Kick(context.Background()); !errors.Is(err, h.cat.scopeErr) {
		t.Fatalf("Kick: %v", err)
	}
	h.wait(t)
	if h.cat.loads.Load() != 0 || len(h.reported()) != 0 {
		t.Error("a failed scope read must start no load")
	}
	if err := h.k.Refresh(context.Background()); !errors.Is(err, h.cat.scopeErr) {
		t.Errorf("Refresh: %v", err)
	}
}

func TestScopeReadStoppedByInterrupt(t *testing.T) {
	old := scopeLimit
	scopeLimit = 20 * time.Millisecond
	t.Cleanup(func() { scopeLimit = old })
	h := newHarness(t)
	h.cat.scopeWait = time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // a cancelled caller context never reaches the scope read
	start := time.Now()
	if err := h.k.Kick(ctx); err == nil {
		t.Fatal("a stalled scope read must fail")
	}
	if h.interrupts.Load() != 1 || time.Since(start) < scopeLimit {
		t.Errorf("interrupts %d after %v", h.interrupts.Load(), time.Since(start))
	}
	h.cat.scopeWait = 0
	h.k.Kick(context.Background())
	h.wait(t)
	time.Sleep(3 * scopeLimit)
	if h.interrupts.Load() != 1 {
		t.Error("the timer of a finished scope read fired")
	}
}

func TestCancelledRefreshWaitsForScopeRead(t *testing.T) {
	h := newHarness(t)
	h.cat.scopeWait = 100 * time.Millisecond
	go h.k.Kick(context.Background())
	time.Sleep(10 * time.Millisecond) // the Kick is inside its scope read
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if err := h.k.Refresh(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Refresh: %v", err)
	}
	if d := time.Since(start); d < 50*time.Millisecond {
		t.Errorf("Refresh returned after %v, before the scope read ended", d)
	}
}

func TestRefreshWaitsForRunningLoad(t *testing.T) {
	h := newHarness(t)
	h.cat.gate = make(chan struct{})
	h.k.Kick(context.Background())
	done := make(chan error)
	go func() { done <- h.k.Refresh(context.Background()) }()
	select {
	case <-done:
		t.Fatal("Refresh did not wait for the running load")
	case <-time.After(20 * time.Millisecond):
	}
	close(h.cat.gate)
	if err := <-done; err != nil || h.cat.loads.Load() != 2 {
		t.Fatalf("Refresh: %v loads %d", err, h.cat.loads.Load())
	}
}

func TestCloseCancelsLoad(t *testing.T) {
	h := newHarness(t)
	h.cat.gate = make(chan struct{})
	h.k.Kick(context.Background())
	h.k.Close()
	h.wait(t)
	if len(h.reported()) != 0 {
		t.Errorf("Close reported %v", h.reported())
	}
	if h.k.Snapshot() != nil || h.closed.Load() != 1 {
		t.Errorf("Close: snapshot %v, pool conns closed %d", h.k.Snapshot(), h.closed.Load())
	}
}

func TestUnsupported(t *testing.T) {
	var errs []error
	k := newCache(nil, nil, nil, nil, func(err error) { errs = append(errs, err) })
	defer k.Close()
	if len(errs) != 1 || !errors.Is(errs[0], ErrUnsupported) {
		t.Fatalf("reported %v", errs)
	}
	if err := k.Kick(context.Background()); err != nil || k.Snapshot() != nil {
		t.Errorf("Kick: %v", err)
	}
	if err := k.Refresh(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("Refresh: %v", err)
	}
	if len(errs) != 1 {
		t.Error("ErrUnsupported reported more than once")
	}
}
