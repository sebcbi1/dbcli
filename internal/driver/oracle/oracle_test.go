package oracle

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	go_ora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/network"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func TestRegistered(t *testing.T) {
	d, err := connection.Lookup("oracle")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name() != "oracle" || fmt.Sprint(d.Schemes()) != "[oracle]" || !d.Network() || d.DefaultPort() != 1521 {
		t.Errorf("%s %v %v %d", d.Name(), d.Schemes(), d.Network(), d.DefaultPort())
	}
}

const pw = `p@ss:w/rd#%?& x`

func target() connection.Target {
	return connection.Target{Settings: config.Settings{Host: "db", Port: 1521, User: "app", Password: pw, Database: "FREEPDB1"}, Timeout: 3 * time.Second}
}

func TestDSNKeepsPasswordAndTurnsOffFastLogin(t *testing.T) {
	cfg, err := go_ora.ParseConfig(dsn(target(), pw))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Password != pw || cfg.UserID != "app" || cfg.ServiceName != "FREEPDB1" || cfg.FastLogin {
		t.Errorf("user %q service %q fast login %v, password kept: %v", cfg.UserID, cfg.ServiceName, cfg.FastLogin, cfg.Password == pw)
	}
	if len(cfg.Servers) != 1 || cfg.Servers[0].Addr != "db" || cfg.Servers[0].Port != 1521 {
		t.Errorf("servers %+v", cfg.Servers)
	}
}

func TestOpenNeedsServiceName(t *testing.T) {
	tg := target()
	tg.Database = ""
	if _, err := (driver{}).Open(context.Background(), tg); err == nil || !strings.Contains(err.Error(), "service name") {
		t.Errorf("err = %v", err)
	}
}

// A connect that fails never shows the password.
func TestConnectErrorHidesPassword(t *testing.T) {
	tg := target()
	tg.Host, tg.Port = "127.0.0.1", 1 // nothing listens
	db, err := (driver{}).Open(context.Background(), tg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.PingContext(context.Background())
	if err == nil || strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), "p@ss") {
		t.Errorf("err = %v", err)
	}
}

func TestIsAuthError(t *testing.T) {
	for code, want := range map[int]bool{1017: true, 1005: true, 28000: true, 942: false} {
		err := fmt.Errorf("connect: %w", &network.OracleError{ErrCode: code})
		if got := (driver{}).IsAuthError(err); got != want {
			t.Errorf("ORA-%05d: %v", code, got)
		}
	}
	if (driver{}).IsAuthError(errors.New("ORA-01017")) {
		t.Error("plain text counted")
	}
}

// The dialer starts TLS itself with dbcli's config, keeping its ServerName: the test
// server's certificate is for example.com and is dialled at 127.0.0.1.
func TestDialerTLSKeepsServerName(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "ok") }))
	defer srv.Close()
	cfg := srv.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	cfg.ServerName = "example.com"
	c, err := dialer{timeout: time.Second, tls: cfg}.DialContext(context.Background(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tc, ok := c.(*tls.Conn)
	if !ok || tc.ConnectionState().ServerName != "example.com" {
		t.Errorf("conn %T", c)
	}
	cfg.ServerName = "other.example"
	if _, err := (dialer{timeout: time.Second, tls: cfg}).DialContext(context.Background(), "tcp", srv.Listener.Addr().String()); err == nil {
		t.Error("a wrong server name was accepted")
	}
}

func TestDialerPlain(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c, err := dialer{timeout: time.Second}.DialContext(context.Background(), "tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.(*tls.Conn); ok {
		t.Error("TLS without a config")
	}
}

func TestValueHints(t *testing.T) {
	d := driver{}
	if !d.IsBinary("") || d.IsFloat32("") {
		t.Error("hints")
	}
}
