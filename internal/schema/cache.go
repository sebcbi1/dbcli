package schema

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sebcbi1/dbcli/internal/connection"
)

var (
	// shortcut: 2 s limit on the scope read; on a slow link, the prompt shows no new names until the next one.
	scopeLimit = 2 * time.Second
	// shortcut: fixed 30 s catalog timeout, not a setting, until a user needs one.
	loadTimeout = 30 * time.Second
)

type poolConn interface {
	queryer
	Close() error
}

// Cache holds the snapshot for one Conn. The zero value is not usable; use NewCache.
type Cache struct {
	cat       catalog
	session   queryer
	pool      func(context.Context) (poolConn, error)
	interrupt func(context.Context, context.CancelFunc) error
	onErr     func(error)

	snap         atomic.Pointer[Snapshot]
	base         context.Context // ended by Close
	stop         context.CancelFunc
	scopeMu      sync.Mutex // held for the whole scope read
	mu           sync.Mutex // guards the fields below
	loading      bool
	done         chan struct{} // closed when the running load ends
	gen, snapGen uint64        // Invalidate bumps gen; snapGen is the gen the snapshot was built for
	failed       bool
}

// NewCache calls onErr(ErrUnsupported) once, at once, if the driver has no catalog.
func NewCache(c *connection.Conn, onErr func(error)) *Cache {
	cat := catalogs[c.Driver.Name()]
	return newCache(cat, c.Session,
		func(ctx context.Context) (poolConn, error) { return c.DB.Conn(ctx) },
		c.Interrupt, onErr)
}

func newCache(cat catalog, session queryer, pool func(context.Context) (poolConn, error),
	interrupt func(context.Context, context.CancelFunc) error, onErr func(error)) *Cache {
	if onErr == nil {
		onErr = func(error) {}
	}
	k := &Cache{cat: cat, session: session, pool: pool, interrupt: interrupt, onErr: onErr}
	k.base, k.stop = context.WithCancel(context.Background())
	if cat == nil {
		onErr(ErrUnsupported)
	}
	return k
}

// Snapshot returns the current snapshot without blocking. It is nil until the first load finishes.
func (k *Cache) Snapshot() *Snapshot { return k.snap.Load() }

// Kick starts a background load if the snapshot is missing or stale, no load is running and the
// last load did not fail. Only then does it read the session's scope; it never waits for the
// load. It returns the scope read's error, and then starts nothing.
func (k *Cache) Kick(ctx context.Context) error {
	k.mu.Lock()
	if k.cat == nil || k.loading || k.failed || (k.snap.Load() != nil && k.snapGen == k.gen) {
		k.mu.Unlock()
		return nil
	}
	gen := k.begin()
	k.mu.Unlock()
	scope, err := k.readScope(ctx)
	if err != nil {
		k.end(nil, gen, nil)
		return err
	}
	go func() {
		snap, err := k.load(k.base, scope)
		k.end(snap, gen, err)
		if err != nil && k.base.Err() == nil { // a load stopped by Close is not a failure to show
			k.onErr(err)
		}
	}()
	return nil
}

// Invalidate marks the snapshot stale, and clears a failed load's block on retry.
// An Invalidate during a running load marks that load's result stale too.
func (k *Cache) Invalidate() {
	k.mu.Lock()
	k.gen++
	k.failed = false
	k.mu.Unlock()
}

// Refresh reads the scope and loads now, waiting for a running background load first. On error
// it keeps the previous snapshot and returns the error (onErr is not called: the caller shows it).
// Cancelling ctx stops the waits and the pool load, never the scope read; Refresh returns only
// after an in-flight scope read has ended.
func (k *Cache) Refresh(ctx context.Context) error {
	if k.cat == nil {
		return ErrUnsupported
	}
	k.mu.Lock()
	for k.loading {
		d := k.done
		k.mu.Unlock()
		select {
		case <-d:
		case <-ctx.Done():
			k.scopeMu.Lock() // no read on Session outlives the call
			k.scopeMu.Unlock()
			return ctx.Err()
		}
		k.mu.Lock()
	}
	gen := k.begin()
	k.mu.Unlock()
	scope, err := k.readScope(ctx)
	var snap *Snapshot
	if err == nil {
		lctx, cancel := context.WithCancel(ctx)
		stop := context.AfterFunc(k.base, cancel)
		snap, err = k.load(lctx, scope)
		stop()
		cancel()
	}
	k.end(snap, gen, nil)
	return err
}

// Close cancels a running load and waits for it to return its connection.
func (k *Cache) Close() {
	k.stop()
	k.mu.Lock()
	d, busy := k.done, k.loading
	k.mu.Unlock()
	if busy {
		<-d
	}
}

// begin marks a load as running; k.mu is held.
func (k *Cache) begin() uint64 {
	k.loading = true
	k.done = make(chan struct{})
	return k.gen
}

// end stores a good snapshot, or marks a failed load (loadErr) so Kick does not retry.
func (k *Cache) end(snap *Snapshot, gen uint64, loadErr error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if snap != nil {
		k.snap.Store(snap)
		k.snapGen = gen
		k.failed = false
	}
	if loadErr != nil {
		k.failed = true
	}
	k.loading = false
	close(k.done)
}

// readScope runs the one scope query on Session, stopped after scopeLimit by
// Conn.Interrupt, never by a context deadline or by ctx.
func (k *Cache) readScope(ctx context.Context) ([]string, error) {
	k.scopeMu.Lock()
	defer k.scopeMu.Unlock()
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	var mu sync.Mutex
	ended := false
	t := time.AfterFunc(scopeLimit, func() {
		mu.Lock()
		defer mu.Unlock()
		if !ended { // an interrupt never lands after the read ended
			k.interrupt(context.Background(), cancel)
		}
	})
	scope, err := k.cat.scope(sctx, k.session)
	mu.Lock()
	ended = true
	mu.Unlock()
	t.Stop()
	if err != nil {
		return nil, fmt.Errorf("schema scope: %w", err)
	}
	return scope, nil
}

// load reads every relation on one pool connection.
func (k *Cache) load(ctx context.Context, scope []string) (*Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, loadTimeout)
	defer cancel()
	c, err := k.pool(ctx)
	if err != nil {
		return nil, fmt.Errorf("schema load: %w", err)
	}
	defer c.Close()
	rels, err := k.cat.relations(ctx, c, scope)
	if err != nil {
		return nil, fmt.Errorf("schema load: %w", err)
	}
	return NewSnapshot(scope, rels), nil
}
