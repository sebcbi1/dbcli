package vertica

import (
	"crypto/tls"
	"fmt"
	"net/url"
	"strings"
	"testing"

	vertigo "github.com/vertica/vertica-sql-go"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func TestDSN(t *testing.T) {
	base := config.Settings{Host: "db.example", Port: 5433, User: "me", Password: "p@ss/w:rd", Database: "VMart"}
	for _, tc := range []struct {
		mode string
		tls  *tls.Config
		want string // tlsmode
	}{
		{"", nil, "none"},
		{"disable", nil, "none"},
		{"prefer", nil, "prefer"},
		{"verify-full", &tls.Config{ServerName: "db.example"}, "dbcli-"},
	} {
		s := base
		s.SSLMode = tc.mode
		d, err := dsn(connection.Target{Settings: s, TLS: tc.tls})
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(d)
		if err != nil {
			t.Fatal(err)
		}
		pw, _ := u.User.Password()
		got := fmt.Sprint(u.Host, u.Path, " ", u.User.Username(), " ", pw)
		if got != "db.example:5433/VMart me p@ss/w:rd" {
			t.Errorf("%s: %s", tc.mode, got)
		}
		if m := u.Query().Get("tlsmode"); !strings.HasPrefix(m, tc.want) || tc.want != "dbcli-" && m != tc.want {
			t.Errorf("%s: tlsmode %q, want %q", tc.mode, m, tc.want)
		}
	}
}

func TestIsAuthError(t *testing.T) {
	if !(driver{}).IsAuthError(fmt.Errorf("x: %w", &vertigo.VError{SQLState: "28000"})) {
		t.Error("28000 is an auth error")
	}
	if (driver{}).IsAuthError(&vertigo.VError{SQLState: "42601"}) || (driver{}).IsAuthError(nil) {
		t.Error("other errors are not")
	}
}
