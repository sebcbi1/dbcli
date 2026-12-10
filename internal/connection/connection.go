package connection

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
)

// Prompter asks the user for a value; secret means no echo. nil means
// non-interactive: never prompt.
type Prompter func(prompt string, secret bool) (string, error)

// Conn is an open connection: a pinned session for user statements and a
// small pool for background work.
type Conn struct {
	Session   *sql.Conn
	DB        *sql.DB
	Driver    Driver
	SessionID string // set only for a SessionDriver

	tunnel io.Closer
}

// Close closes the session, then the pool, then the tunnel.
func (c *Conn) Close() error {
	var errs []error
	if c.Session != nil {
		errs = append(errs, c.Session.Close())
	}
	if c.DB != nil {
		errs = append(errs, c.DB.Close())
	}
	if c.tunnel != nil {
		errs = append(errs, c.tunnel.Close())
	}
	return errors.Join(errs...)
}

// Interrupt stops the running statement. Callers create the statement context
// with context.WithCancel and pass its CancelFunc here instead of calling it:
// a SessionDriver interrupts on the server and keeps the session.
func (c *Conn) Interrupt(ctx context.Context, cancelStmt context.CancelFunc) error {
	if sd, ok := c.Driver.(SessionDriver); ok {
		return sd.Interrupt(ctx, c.DB, c.SessionID)
	}
	cancelStmt()
	return nil
}

const defaultTimeout = 10 * time.Second

// ErrNoDriver is a usage error, not a connection failure: nothing says which database to open.
var ErrNoDriver = errors.New("no database driver: give a profile, a URL, a SQLite file or --driver")

// Connect opens, pings and pins a session for s. prompt may be nil.
func Connect(ctx context.Context, s config.Settings, prompt Prompter) (_ *Conn, err error) {
	if s.Driver == "" {
		return nil, ErrNoDriver
	}
	d, err := Lookup(s.Driver)
	if err != nil {
		return nil, err
	}
	s.Driver = d.Name()
	if err := validate(d, &s); err != nil {
		return nil, err
	}
	secrets := []string{s.Password}
	where := s.Database
	if d.Network() {
		where = net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	} else if h := cmp.Or(s.Account, s.Host); h != "" { // Snowflake, BigQuery
		where = strings.TrimSuffix(h+"/"+s.Database, "/")
	}
	defer func() {
		if err != nil {
			err = redact(fmt.Errorf("%s %s: %w", d.Name(), where, err), secrets)
		}
	}()

	c := &Conn{Driver: d}
	defer func() {
		if err != nil {
			c.Close()
		}
	}()
	origHost := s.Host
	if s.SSHHost != "" {
		t, port, err := openTunnel(ctx, s, prompt)
		if err != nil {
			return nil, err
		}
		c.tunnel = t
		s.Host, s.Port = "127.0.0.1", port
	}
	t := Target{Settings: s, Timeout: time.Duration(s.ConnectTimeout) * time.Second}
	if t.Timeout <= 0 {
		t.Timeout = defaultTimeout
	}
	if t.TLS, err = buildTLS(s, origHost); err != nil {
		return nil, err
	}

	c.DB, err = open(ctx, d, t)
	_, noPassword := d.(NoPassword)
	if err != nil && d.IsAuthError(err) && s.Password == "" && prompt != nil && !noPassword {
		pw, perr := prompt(fmt.Sprintf("Password for %s: ", who(s, where)), true)
		if perr != nil {
			return nil, fmt.Errorf("password prompt: %w", perr)
		}
		secrets = append(secrets, pw)
		retry := t
		retry.Password = pw // used for this retry only
		c.DB, err = open(ctx, d, retry)
	}
	if err != nil {
		return nil, err
	}
	c.DB.SetMaxOpenConns(3) // session, schema load, interrupt
	if c.Session, err = c.DB.Conn(ctx); err != nil {
		return nil, err
	}
	if sd, ok := d.(SessionDriver); ok {
		if c.SessionID, err = sd.InitSession(ctx, c.Session, t); err != nil {
			return nil, fmt.Errorf("session setup: %w", err)
		}
	}
	return c, nil
}

func who(s config.Settings, where string) string {
	if s.User != "" {
		return s.User + "@" + where
	}
	return where
}

func validate(d Driver, s *config.Settings) error {
	if !d.Network() {
		for key, set := range map[string]bool{
			"ssl_mode": s.SSLMode != "", "ssl_ca": s.SSLCA != "", "ssl_cert": s.SSLCert != "", "ssl_key": s.SSLKey != "",
			"ssh_host": s.SSHHost != "", "ssh_user": s.SSHUser != "", "ssh_key": s.SSHKey != "", "ssh_port": s.SSHPort != 0,
		} {
			if set {
				return fmt.Errorf("%s is not valid for driver %s (no network connection)", key, d.Name())
			}
		}
		return nil
	}
	if s.Host == "" {
		s.Host = "localhost"
	}
	if s.Port == 0 {
		s.Port = d.DefaultPort()
	}
	if strings.HasPrefix(s.Host, "/") && s.SSHHost != "" {
		return fmt.Errorf("a Unix socket host (%s) cannot be used with ssh_host", s.Host)
	}
	return nil
}

// open calls the driver and pings, both under the connect timeout.
func open(ctx context.Context, d Driver, t Target) (*sql.DB, error) {
	tctx, cancel := context.WithTimeout(ctx, t.Timeout)
	defer cancel()
	db, err := d.Open(tctx, t)
	if err == nil {
		if err = db.PingContext(tctx); err != nil {
			db.Close()
		}
	}
	if err != nil && tctx.Err() == context.DeadlineExceeded && ctx.Err() == nil {
		return nil, fmt.Errorf("connection timed out after %s", t.Timeout)
	}
	return db, err
}

// redactedError hides the wrapped error: its text held a secret.
type redactedError struct{ msg string }

func (e *redactedError) Error() string { return e.msg }

// redact replaces each secret, plain and URL-encoded, with ***. An error that
// contains none keeps its chain for errors.Is.
func redact(err error, secrets []string) error {
	msg := err.Error()
	clean := msg
	for _, s := range secrets {
		if s == "" {
			continue
		}
		for _, form := range []string{s, url.QueryEscape(s), url.PathEscape(s), url.UserPassword("", s).String()[1:]} {
			if form != "" {
				clean = strings.ReplaceAll(clean, form, "***")
			}
		}
	}
	if clean == msg {
		return err
	}
	return &redactedError{clean}
}
