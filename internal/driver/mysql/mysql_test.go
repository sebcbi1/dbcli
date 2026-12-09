package mysql

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func target(s config.Settings) connection.Target {
	if s.Host == "" {
		s.Host = "db.example"
	}
	if s.Port == 0 {
		s.Port = 3306
	}
	return connection.Target{Settings: s, Timeout: 7 * time.Second}
}

func mustBuild(t *testing.T, tg connection.Target) *mysql.Config {
	t.Helper()
	cfg, err := buildConfig(tg)
	if err != nil {
		t.Fatalf("buildConfig: %v", err)
	}
	return cfg
}

func TestRegistered(t *testing.T) {
	for _, n := range []string{"mysql", "mariadb"} {
		d, err := connection.Lookup(n)
		if err != nil || d.Name() != "mysql" || !d.Network() || d.DefaultPort() != 3306 {
			t.Fatalf("Lookup(%q) = %v, %v", n, d, err)
		}
	}
	var _ connection.SessionDriver = driver{}
	var _ connection.ValueHints = driver{}
}

func TestBuildConfigFields(t *testing.T) {
	odd := "a b@c/d'e%f é:?"
	for _, c := range []struct {
		name      string
		s         config.Settings
		net, addr string
	}{
		{"plain", config.Settings{User: "u", Password: "p", Database: "d"}, "tcp", "db.example:3306"},
		{"special", config.Settings{User: odd, Password: odd, Database: odd}, "tcp", "db.example:3306"},
		{"ipv6", config.Settings{Host: "::1", Port: 3307}, "tcp", "[::1]:3307"},
		{"socket", config.Settings{Host: "/run/mysqld/mysqld.sock", SSLMode: "verify-full"}, "unix", "/run/mysqld/mysqld.sock"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := mustBuild(t, target(c.s))
			if cfg.Net != c.net || cfg.Addr != c.addr || cfg.User != c.s.User || cfg.Passwd != c.s.Password || cfg.DBName != c.s.Database {
				t.Fatalf("got %s %s user=%q db=%q", cfg.Net, cfg.Addr, cfg.User, cfg.DBName)
			}
			if cfg.ParseTime || cfg.MultiStatements || cfg.AllowAllFiles || cfg.AllowCleartextPasswords || cfg.AllowOldPasswords {
				t.Fatal("an unsafe option is on")
			}
			if cfg.Timeout != 7*time.Second || cfg.ReadTimeout != 0 || cfg.WriteTimeout != 0 {
				t.Fatalf("timeouts %v %v %v", cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout)
			}
			if c.net == "unix" && (cfg.TLS != nil || cfg.TLSConfig != "") {
				t.Fatal("TLS on a socket")
			}
		})
	}
}

func TestEnvironmentIsolation(t *testing.T) {
	t.Setenv("MYSQL_HOST", "evil")
	t.Setenv("MYSQL_TCP_PORT", "1111")
	t.Setenv("MYSQL_PWD", "evil")
	cfg := mustBuild(t, target(config.Settings{User: "u"}))
	if cfg.Addr != "db.example:3306" || cfg.Passwd != "" {
		t.Fatalf("env leaked: %s %q", cfg.Addr, cfg.Passwd)
	}
}

func TestTLSTable(t *testing.T) {
	mine := &tls.Config{ServerName: "db.example"}
	for _, c := range []struct {
		mode, tlsConfig string
		tls             *tls.Config
		err             bool
	}{
		{"", "preferred", nil, false},
		{"prefer", "preferred", nil, false},
		{"disable", "", nil, false},
		{"allow", "", nil, true},
		{"bogus", "", nil, true},
		{"require", "", mine, false},
		{"verify-ca", "", mine, false},
		{"verify-full", "", mine, false},
	} {
		t.Run("mode="+c.mode, func(t *testing.T) {
			tg := target(config.Settings{SSLMode: c.mode})
			tg.TLS = c.tls
			cfg, err := buildConfig(tg)
			if c.err {
				if err == nil {
					t.Fatal("accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TLSConfig != c.tlsConfig || cfg.TLS != c.tls || (c.tls != nil && cfg.AllowFallbackToPlaintext) {
				t.Fatalf("TLSConfig=%q TLS=%v fallback=%v", cfg.TLSConfig, cfg.TLS != nil, cfg.AllowFallbackToPlaintext)
			}
			if db, err := (driver{}).Open(context.Background(), tg); err != nil {
				t.Fatalf("Open: %v", err)
			} else {
				db.Close()
			}
		})
	}
	if _, err := (driver{}).Open(context.Background(), target(config.Settings{SSLMode: "allow"})); err == nil || !strings.Contains(err.Error(), "allow") {
		t.Fatalf("Open with allow: %v", err)
	}
}

func TestIsAuthError(t *testing.T) {
	d := driver{}
	for _, c := range []struct {
		err  error
		want bool
	}{
		{&mysql.MySQLError{Number: 1045}, true},
		{fmt.Errorf("x: %w", &mysql.MySQLError{Number: 1045}), true},
		{&mysql.MySQLError{Number: 1044}, false},
		{&mysql.MySQLError{Number: 1698}, false},
		{&mysql.MySQLError{Number: 1049}, false},
		{errors.New("1045"), false},
		{nil, false},
	} {
		if got := d.IsAuthError(c.err); got != c.want {
			t.Errorf("IsAuthError(%v) = %v", c.err, got)
		}
	}
}

func TestValueHints(t *testing.T) {
	d := driver{}
	for _, n := range []string{"BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "BIT"} {
		if !d.IsBinary(n) {
			t.Errorf("IsBinary(%s) false", n)
		}
	}
	if d.IsBinary("TEXT") || d.IsBinary("VARCHAR") || !d.IsFloat32("FLOAT") || d.IsFloat32("DOUBLE") {
		t.Fatal("hints wrong")
	}
}

func TestInterruptBadID(t *testing.T) {
	if err := (driver{}).Interrupt(context.Background(), nil, "1; drop table x"); err == nil {
		t.Fatal("bad id accepted")
	}
}

func TestIsConnLost(t *testing.T) {
	for _, c := range []struct {
		err  error
		want bool
	}{
		{mysql.ErrInvalidConn, true},
		{fmt.Errorf("query: %w", mysql.ErrInvalidConn), true},
		{&mysql.MySQLError{Number: 1927}, true},
		{&mysql.MySQLError{Number: 4031}, true},
		{&mysql.MySQLError{Number: 1317}, false}, // query interrupted: the session stays
		{errors.New("other"), false},
	} {
		if got := (driver{}).IsConnLost(c.err); got != c.want {
			t.Errorf("IsConnLost(%v) = %v", c.err, got)
		}
	}
}
