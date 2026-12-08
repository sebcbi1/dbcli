package connection

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
)

func TestRegistry(t *testing.T) {
	d := newFake(t, true)
	got, err := Lookup(d.name)
	if err != nil || got != Driver(d) {
		t.Fatalf("by name: %v %v", got, err)
	}
	if got, err = Lookup(d.name + "-scheme"); err != nil || got != Driver(d) {
		t.Fatalf("by scheme: %v %v", got, err)
	}
	_, err = Lookup("nosuch")
	if err == nil || !strings.Contains(err.Error(), d.name) {
		t.Fatalf("unknown driver should list names: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate Register should panic")
		}
	}()
	Register(&fakeDriver{name: d.name})
}

func TestConnectNoDriver(t *testing.T) {
	if _, err := Connect(context.Background(), config.Settings{}, nil); err == nil {
		t.Fatal("want error for empty driver")
	}
}

func TestDefaultsAndValidation(t *testing.T) {
	net := newFake(t, true)
	c, err := Connect(context.Background(), config.Settings{Driver: net.name, ConnectTimeout: 5}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if tg := net.targets[0]; tg.Host != "localhost" || tg.Port != 4242 || tg.Timeout != 5*time.Second {
		t.Fatalf("network defaults: %+v", tg)
	}
	file := newFake(t, false)
	c, err = Connect(context.Background(), config.Settings{Driver: file.name, Database: "x.db"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if tg := file.targets[0]; tg.Host != "" || tg.Port != 0 || tg.Timeout != 10*time.Second {
		t.Fatalf("file driver got defaults: %+v", tg)
	}
	for key, s := range map[string]config.Settings{
		"ssl_mode": {SSLMode: "require"}, "ssl_ca": {SSLCA: "a"}, "ssl_cert": {SSLCert: "a"}, "ssl_key": {SSLKey: "a"},
		"ssh_host": {SSHHost: "a"}, "ssh_user": {SSHUser: "a"}, "ssh_key": {SSHKey: "a"}, "ssh_port": {SSHPort: 22},
	} {
		s.Driver = file.name
		_, err := Connect(context.Background(), s, nil)
		if err == nil || !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), file.name) {
			t.Errorf("%s on a file driver: %v", key, err)
		}
	}
	_, err = Connect(context.Background(), config.Settings{Driver: net.name, Host: "/tmp/sock", SSHHost: "b"}, nil)
	if err == nil || !strings.Contains(err.Error(), "socket") {
		t.Errorf("socket with ssh: %v", err)
	}
}

func TestReadOnlyReachesOpen(t *testing.T) {
	d := newFake(t, true)
	for _, ro := range []bool{true, false} {
		c, err := Connect(context.Background(), config.Settings{Driver: d.name, ReadOnly: ro}, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
		if got := d.targets[len(d.targets)-1].ReadOnly; got != ro {
			t.Fatalf("ReadOnly %v reached Open as %v", ro, got)
		}
	}
}

func TestRedaction(t *testing.T) {
	const pw = "p@ss/w"
	enc := "p%40ss%2Fw"
	d := newFake(t, true)
	d.openErr = fmt.Errorf("cannot connect to postgres://u:%s@h/db (raw %s)", enc, pw)
	_, err := Connect(context.Background(), config.Settings{Driver: d.name, Host: "h", Password: pw}, nil)
	if err == nil {
		t.Fatal("want error")
	}
	if strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), enc) || !strings.Contains(err.Error(), "***") {
		t.Fatalf("not redacted: %v", err)
	}
	if !strings.Contains(err.Error(), d.name) || !strings.Contains(err.Error(), "h:4242") {
		t.Fatalf("should name driver and host:port: %v", err)
	}
	// File drivers name the database instead.
	f := newFake(t, false)
	f.openErr = errors.New("boom")
	_, err = Connect(context.Background(), config.Settings{Driver: f.name, Database: "/x/y.db"}, nil)
	if err == nil || !strings.Contains(err.Error(), "/x/y.db") {
		t.Fatalf("file driver error: %v", err)
	}
	// An error without the secret keeps its chain.
	d2 := newFake(t, true)
	sentinel := errors.New("refused")
	d2.openErr = sentinel
	_, err = Connect(context.Background(), config.Settings{Driver: d2.name, Password: "zz"}, nil)
	if !errors.Is(err, sentinel) {
		t.Fatalf("chain lost: %v", err)
	}
}

func TestTimeout(t *testing.T) {
	d := newFake(t, true)
	d.conn.block = true
	start := time.Now()
	_, err := Connect(context.Background(), config.Settings{Driver: d.name, Host: "db.example", Port: 5555, ConnectTimeout: 1}, nil)
	if took := time.Since(start); took > 1500*time.Millisecond {
		t.Fatalf("took %v", took)
	}
	if err == nil || !strings.Contains(err.Error(), "db.example:5555") || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout error: %v", err)
	}
}

func TestSessionPinnedAndPool(t *testing.T) {
	d := newFake(t, true)
	ctx := context.Background()
	c, err := Connect(ctx, config.Settings{Driver: d.name}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	base := d.conn.opened.Load() // the ping connection may be reused as the session
	for i := 0; i < 3; i++ {
		if _, err := c.Session.ExecContext(ctx, "select 1"); err != nil {
			t.Fatal(err)
		}
	}
	if n := d.conn.opened.Load(); n != base {
		t.Fatalf("session statements opened %d new connections", n-base)
	}
	rows, err := c.Session.QueryContext(ctx, "select x") // hold an open result set
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := c.DB.ExecContext(ctx, "schema"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("DB blocked behind the session's open result set")
	}
	rows.Close()
	if got := c.DB.Stats().MaxOpenConnections; got != 3 {
		t.Fatalf("pool size %d, want 3", got)
	}
	// Three connections at once: session plus two pool users.
	c1, err := c.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := c.DB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c1.Close()
	c2.Close()
}

func TestDroppedSessionNeverReconnects(t *testing.T) {
	d := newFake(t, true)
	ctx := context.Background()
	c, err := Connect(ctx, config.Settings{Driver: d.name}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var sessConn *fakeConn
	c.Session.Raw(func(dc any) error { sessConn = dc.(*fakeConn); return nil })
	sessConn.markBad()
	before := d.conn.opened.Load()
	_, err = c.Session.ExecContext(ctx, "select 1")
	if !errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("want ErrBadConn, got %v", err)
	}
	if _, err = c.Session.ExecContext(ctx, "select 1"); err == nil {
		t.Fatal("session came back")
	}
	if n := d.conn.opened.Load(); n != before {
		t.Fatalf("session reconnected silently (%d new)", n-before)
	}
}

func TestInterruptPlainDriver(t *testing.T) {
	d := newFake(t, true)
	c, err := Connect(context.Background(), config.Settings{Driver: d.name}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	calls := 0
	if err := c.Interrupt(context.Background(), func() { calls++ }); err != nil || calls != 1 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	if c.SessionID != "" {
		t.Fatal("plain driver has a session id")
	}
}

func TestInterruptSessionDriver(t *testing.T) {
	sd := &fakeSessionDriver{fakeDriver: &fakeDriver{name: "fakesess" + itoa(int(fakeSeq.Add(1))), network: true, conn: &fakeConnector{}}}
	Register(sd)
	c, err := Connect(context.Background(), config.Settings{Driver: sd.name}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var sessConn *fakeConn
	c.Session.Raw(func(dc any) error { sessConn = dc.(*fakeConn); return nil })
	if sd.inits.Load() != 1 || c.SessionID != "sid-7" || len(sessConn.log) == 0 || sessConn.log[0] != "init" {
		t.Fatalf("InitSession: inits=%d id=%q log=%v", sd.inits.Load(), c.SessionID, sessConn.log)
	}
	called := false
	if err := c.Interrupt(context.Background(), func() { called = true }); err != nil {
		t.Fatal(err)
	}
	if called || len(sd.interrupts) != 1 || sd.interrupts[0] != "sid-7" {
		t.Fatalf("called=%v interrupts=%v", called, sd.interrupts)
	}

	sd2 := &fakeSessionDriver{fakeDriver: &fakeDriver{name: "fakesess" + itoa(int(fakeSeq.Add(1))), network: true, conn: &fakeConnector{}}, initErr: errors.New("init failed")}
	Register(sd2)
	if _, err := Connect(context.Background(), config.Settings{Driver: sd2.name}, nil); err == nil || !strings.Contains(err.Error(), "init failed") {
		t.Fatalf("InitSession error: %v", err)
	}
}

func TestPasswordPrompt(t *testing.T) {
	ctx := context.Background()
	prompter := func(calls *int, answer string) Prompter {
		return func(p string, secret bool) (string, error) {
			*calls++
			if !secret {
				t.Error("password prompt must be secret")
			}
			return answer, nil
		}
	}
	// Auth error, empty password, prompter: prompt once, retry once, succeed.
	d := newFake(t, true)
	d.authErrs = 1
	calls := 0
	c, err := Connect(ctx, config.Settings{Driver: d.name, User: "me"}, prompter(&calls, "typed-secret"))
	if err != nil || calls != 1 || d.opens.Load() != 2 {
		t.Fatalf("err=%v calls=%d opens=%d", err, calls, d.opens.Load())
	}
	if d.targets[1].Password != "typed-secret" {
		t.Fatal("retry did not use the prompted password")
	}
	if strings.Contains(fmt.Sprintf("%+v", *c), "typed-secret") {
		t.Fatal("prompted password retained on Conn")
	}
	c.Close()

	// Second auth error is returned as is, and redacted.
	d = newFake(t, true)
	d.authErrs = 2
	calls = 0
	_, err = Connect(ctx, config.Settings{Driver: d.name}, prompter(&calls, "typed-secret"))
	if err == nil || calls != 1 || d.opens.Load() != 2 || strings.Contains(err.Error(), "typed-secret") {
		t.Fatalf("second auth error: err=%v calls=%d opens=%d", err, calls, d.opens.Load())
	}

	// Non-empty password: no prompt. Nil prompter: no prompt. Non-auth error: no prompt.
	for name, tc := range map[string]struct {
		s    config.Settings
		auth int
		err  error
		p    bool
	}{
		"password set":   {config.Settings{Password: "given"}, 1, nil, true},
		"nil prompter":   {config.Settings{}, 1, nil, false},
		"non-auth error": {config.Settings{}, 0, errors.New("refused"), true},
	} {
		d := newFake(t, true)
		d.authErrs, d.openErr = tc.auth, tc.err
		tc.s.Driver = d.name
		calls := 0
		var p Prompter
		if tc.p {
			p = prompter(&calls, "x")
		}
		if _, err := Connect(ctx, tc.s, p); err == nil || calls != 0 || d.opens.Load() != 1 {
			t.Errorf("%s: err=%v calls=%d opens=%d", name, err, calls, d.opens.Load())
		}
	}

	// A prompter error is returned.
	d = newFake(t, true)
	d.authErrs = 1
	_, err = Connect(ctx, config.Settings{Driver: d.name}, func(string, bool) (string, error) { return "", errors.New("eof") })
	if err == nil || !strings.Contains(err.Error(), "eof") {
		t.Fatalf("prompter error: %v", err)
	}
}
