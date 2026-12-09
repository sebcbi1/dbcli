package postgres

import (
	"context"
	"crypto/tls"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func target(s config.Settings) connection.Target {
	if s.Host == "" {
		s.Host = "db.example"
	}
	if s.Port == 0 {
		s.Port = 5432
	}
	return connection.Target{Settings: s, Timeout: 7 * time.Second}
}

func mustBuild(t *testing.T, tg connection.Target) *pgx.ConnConfig {
	t.Helper()
	cfg, err := buildConfig(tg)
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	return cfg
}

func TestRegistered(t *testing.T) {
	for _, n := range []string{"postgres", "postgresql"} {
		d, err := connection.Lookup(n)
		if err != nil || d.Name() != "postgres" || !d.Network() || d.DefaultPort() != 5432 {
			t.Fatalf("Lookup(%q) = %v, %v", n, d, err)
		}
	}
	var _ connection.SessionDriver = driver{}
	var _ connection.ValueHints = driver{}
}

func TestBuildConfigFields(t *testing.T) {
	odd := "a b@c/d'e%f é"
	cases := []struct {
		name string
		s    config.Settings
		host string
		port uint16
	}{
		{"plain", config.Settings{User: "u", Database: "d", Password: "p"}, "db.example", 5432},
		{"special", config.Settings{User: odd, Database: odd, Password: odd}, "db.example", 5432},
		{"ipv6", config.Settings{Host: "::1", Port: 6543, User: "u", Database: "d"}, "::1", 6543},
		{"socket", config.Settings{Host: "/var/run/postgresql", Port: 5433, User: "u", Database: "d"}, "/var/run/postgresql", 5433},
	}
	// pgx fills an empty password from PGPASSWORD or the passfile (CI Windows sets PGPASSWORD).
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "none"))
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := mustBuild(t, target(c.s))
			if cfg.Host != c.host || cfg.Port != c.port || cfg.User != c.s.User || cfg.Database != c.s.Database || cfg.Password != c.s.Password {
				t.Fatalf("got host=%q port=%d user=%q db=%q pw=%q", cfg.Host, cfg.Port, cfg.User, cfg.Database, cfg.Password)
			}
			if cfg.ConnectTimeout != 7*time.Second || cfg.DefaultQueryExecMode != pgx.QueryExecModeExec {
				t.Fatalf("timeout=%v mode=%v", cfg.ConnectTimeout, cfg.DefaultQueryExecMode)
			}
		})
	}
}

func TestEnvironmentIsolation(t *testing.T) {
	for k, v := range map[string]string{"PGHOST": "evil", "PGPORT": "1111", "PGUSER": "evil", "PGDATABASE": "evil", "PGSSLMODE": "verify-full", "PGAPPNAME": "evil", "PGCONNECT_TIMEOUT": "1"} {
		t.Setenv(k, v)
	}
	cfg := mustBuild(t, target(config.Settings{User: "u", Database: "d"}))
	if cfg.Host != "db.example" || cfg.Port != 5432 || cfg.User != "u" || cfg.Database != "d" {
		t.Fatalf("env leaked: %+v", cfg.Config)
	}
	if cfg.TLSConfig == nil || len(cfg.Fallbacks) != 1 || cfg.Fallbacks[0].TLSConfig != nil {
		t.Fatalf("PGSSLMODE leaked: want prefer (TLS then plaintext), got tls=%v fallbacks=%d", cfg.TLSConfig != nil, len(cfg.Fallbacks))
	}
	if cfg.RuntimeParams["application_name"] != "dbcli" || cfg.ConnectTimeout != 7*time.Second {
		t.Fatalf("app=%q timeout=%v", cfg.RuntimeParams["application_name"], cfg.ConnectTimeout)
	}
}

func TestTLSTable(t *testing.T) {
	mine := &tls.Config{ServerName: "db.example"}
	for _, c := range []struct {
		mode      string
		tls       *tls.Config
		wantTLS   bool // primary attempt uses TLS
		wantPlain bool // a plaintext attempt exists (primary or fallback)
	}{
		{"", nil, true, true},
		{"disable", nil, false, true},
		{"allow", nil, false, true},
		{"prefer", nil, true, true},
		{"require", mine, true, false},
		{"verify-ca", mine, true, false},
		{"verify-full", mine, true, false},
	} {
		t.Run("mode="+c.mode, func(t *testing.T) {
			tg := target(config.Settings{SSLMode: c.mode, User: "u"})
			tg.TLS = c.tls
			cfg := mustBuild(t, tg)
			plain := cfg.TLSConfig == nil
			for _, f := range cfg.Fallbacks {
				plain = plain || f.TLSConfig == nil
			}
			if (cfg.TLSConfig != nil) != c.wantTLS || plain != c.wantPlain {
				t.Fatalf("tls=%v plaintext=%v fallbacks=%d", cfg.TLSConfig != nil, plain, len(cfg.Fallbacks))
			}
			if c.tls != nil && (cfg.TLSConfig != c.tls || len(cfg.Fallbacks) != 0) {
				t.Fatalf("want our TLS config and no fallbacks, got %d fallbacks", len(cfg.Fallbacks))
			}
		})
	}
}

func TestTLSIgnoredForSocket(t *testing.T) {
	tg := target(config.Settings{Host: "/tmp", SSLMode: "verify-full"})
	tg.TLS = &tls.Config{}
	cfg := mustBuild(t, tg)
	if cfg.TLSConfig != nil || len(cfg.Fallbacks) != 0 {
		t.Fatalf("socket got TLS")
	}
}

func TestRuntimeParams(t *testing.T) {
	cfg := mustBuild(t, target(config.Settings{}))
	if _, ok := cfg.RuntimeParams["default_transaction_read_only"]; ok {
		t.Fatal("read-only set without ReadOnly")
	}
	cfg = mustBuild(t, target(config.Settings{ReadOnly: true}))
	if cfg.RuntimeParams["default_transaction_read_only"] != "on" || cfg.RuntimeParams["application_name"] != "dbcli" {
		t.Fatalf("params %v", cfg.RuntimeParams)
	}
}

func TestPasswordNotInParseError(t *testing.T) {
	_, err := buildConfig(target(config.Settings{SSLMode: "bogus", Password: "s3cret"}))
	if err == nil {
		t.Fatal("bad sslmode accepted")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("password in error: %v", err)
	}
	if _, err := (driver{}).Open(context.Background(), target(config.Settings{SSLMode: "bogus"})); err == nil {
		t.Fatal("Open accepted a bad sslmode")
	}
}

func TestOpenIsLazy(t *testing.T) {
	db, err := (driver{}).Open(context.Background(), target(config.Settings{Host: "127.0.0.1", Port: 1}))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
}

func TestIsAuthError(t *testing.T) {
	d := driver{}
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&pgconn.PgError{Code: "28P01"}, true},
		{&pgconn.PgError{Code: "28000"}, true},
		{fmt.Errorf("x: %w", &pgconn.PgError{Code: "28P01"}), true},
		{&pgconn.PgError{Code: "42P01"}, false},
		{errors.New("28P01"), false},
		{nil, false},
	} {
		if got := d.IsAuthError(c.err); got != c.want {
			t.Errorf("IsAuthError(%v) = %v", c.err, got)
		}
	}
}

func TestValueHints(t *testing.T) {
	d := driver{}
	if !d.IsBinary("BYTEA") || d.IsBinary("JSONB") || !d.IsFloat32("FLOAT4") || d.IsFloat32("FLOAT8") {
		t.Fatal("hints wrong")
	}
}

func TestInterruptBadID(t *testing.T) {
	if err := (driver{}).Interrupt(context.Background(), nil, "x"); err == nil {
		t.Fatal("bad id accepted")
	}
}

// oneValue is a database/sql driver whose every query returns one row holding
// the DSN's value ("err" fails the query), enough for InitSession and Interrupt.
type oneValue struct{}
type oneConn struct{ v string }
type oneRows struct {
	v    string
	done bool
}

func (oneValue) Open(dsn string) (sqldriver.Conn, error)  { return &oneConn{dsn}, nil }
func (c *oneConn) Prepare(string) (sqldriver.Stmt, error) { return nil, errors.New("no prepare") }
func (c *oneConn) Close() error                           { return nil }
func (c *oneConn) Begin() (sqldriver.Tx, error)           { return nil, errors.New("no tx") }
func (c *oneConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if c.v == "err" {
		return nil, errors.New("query failed")
	}
	return &oneRows{v: c.v}, nil
}
func (r *oneRows) Columns() []string { return []string{"v"} }
func (r *oneRows) Close() error      { return nil }
func (r *oneRows) Next(dest []sqldriver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.v
	return nil
}

func init() { sql.Register("pg-one-value", oneValue{}) }

func fakeDB(t *testing.T, v string) *sql.DB {
	db, err := sql.Open("pg-one-value", v)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestInitSessionAndInterrupt(t *testing.T) {
	ctx := context.Background()
	d := driver{}
	conn, err := fakeDB(t, "4242").Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if id, err := d.InitSession(ctx, conn, connection.Target{}); err != nil || id != "4242" {
		t.Fatalf("InitSession = %q, %v", id, err)
	}
	bad, _ := fakeDB(t, "err").Conn(ctx)
	defer bad.Close()
	if _, err := d.InitSession(ctx, bad, connection.Target{}); err == nil {
		t.Fatal("InitSession hid an error")
	}
	if err := d.Interrupt(ctx, fakeDB(t, "true"), "4242"); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}
	if err := d.Interrupt(ctx, fakeDB(t, "false"), "4242"); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Fatalf("Interrupt on a gone session: %v", err)
	}
	if err := d.Interrupt(ctx, fakeDB(t, "err"), "4242"); err == nil {
		t.Fatal("Interrupt hid an error")
	}
}

func TestIsConnLost(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&pgconn.PgError{Severity: "FATAL", Code: "57P01"}, true},
		{fmt.Errorf("query: %w", &pgconn.PgError{Severity: "PANIC"}), true},
		{&pgconn.PgError{Severity: "ERROR", Code: "57014"}, false}, // a cancelled statement keeps the session
		{errors.New("other"), false},
	} {
		if got := (driver{}).IsConnLost(c.err); got != c.want {
			t.Errorf("IsConnLost(%v) = %v", c.err, got)
		}
	}
}
