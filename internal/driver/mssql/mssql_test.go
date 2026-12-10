package mssql

import (
	"crypto/tls"
	"testing"
	"time"

	"github.com/microsoft/go-mssqldb/msdsn"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

func TestBuildConfig(t *testing.T) {
	own := &tls.Config{ServerName: "db"}
	for _, c := range []struct {
		mode  string
		tls   *tls.Config
		want  msdsn.Encryption
		trust bool
	}{
		{"", nil, msdsn.EncryptionOff, true},
		{"prefer", nil, msdsn.EncryptionOff, true},
		{"disable", nil, msdsn.EncryptionDisabled, false},
		{"verify-full", own, msdsn.EncryptionRequired, false},
	} {
		tgt := connection.Target{Settings: config.Settings{Host: "db", Port: 1433, User: "u", Password: "p;w=x", Database: "d b", SSLMode: c.mode},
			TLS: c.tls, Timeout: 7 * time.Second}
		cfg, err := buildConfig(tgt)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Host != "db" || cfg.Port != 1433 || cfg.User != "u" || cfg.Password != "p;w=x" || cfg.Database != "d b" ||
			cfg.AppName != "dbcli" || cfg.DialTimeout != 7*time.Second {
			t.Errorf("%s: %+v", c.mode, cfg)
		}
		if cfg.Encryption != c.want || c.tls != nil && cfg.TLSConfig != own || c.mode == "" && cfg.TrustServerCertificate != c.trust {
			t.Errorf("%s: encryption %v, trust %v, tls %p", c.mode, cfg.Encryption, cfg.TrustServerCertificate, cfg.TLSConfig)
		}
	}
}

func TestConvertValue(t *testing.T) {
	b := []byte{0x67, 0x45, 0x23, 0x01, 0xab, 0x89, 0xef, 0xcd, 0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	if got := (driver{}).ConvertValue("UNIQUEIDENTIFIER", b); got != "01234567-89AB-CDEF-0123-456789ABCDEF" {
		t.Errorf("guid: %v", got)
	}
	if got, _ := (driver{}).ConvertValue("VARBINARY", b).([]byte); string(got) != string(b) {
		t.Errorf("varbinary changed: %v", got)
	}
}
