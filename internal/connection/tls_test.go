package connection

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
)

type testPKI struct {
	caFile, certFile, keyFile string
	serverCfg                 *tls.Config // serves a cert for "db.internal" signed by the CA
}

func writePEM(t *testing.T, path, typ string, der []byte) {
	t.Helper()
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newPKI(t *testing.T) testPKI {
	t.Helper()
	dir := t.TempDir()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true,
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	srvKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	srvTmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "db.internal"},
		DNSNames: []string{"db.internal"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, ca, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	p := testPKI{caFile: filepath.Join(dir, "ca.pem"), certFile: filepath.Join(dir, "c.pem"), keyFile: filepath.Join(dir, "k.pem")}
	writePEM(t, p.caFile, "CERTIFICATE", caDER)
	writePEM(t, p.certFile, "CERTIFICATE", srvDER)
	keyDER, _ := x509.MarshalECPrivateKey(srvKey)
	writePEM(t, p.keyFile, "EC PRIVATE KEY", keyDER)
	pair, err := tls.LoadX509KeyPair(p.certFile, p.keyFile)
	if err != nil {
		t.Fatal(err)
	}
	p.serverCfg = &tls.Config{Certificates: []tls.Certificate{pair}}
	return p
}

// handshake runs a TLS handshake of cfg against the test server.
func handshake(t *testing.T, cfg *tls.Config, srv *tls.Config) error {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if b, err := ln.Accept(); err == nil {
			tls.Server(b, srv).Handshake()
			b.Close()
		}
	}()
	a, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	a.SetDeadline(time.Now().Add(5 * time.Second))
	return tls.Client(a, cfg).Handshake()
}

func TestBuildTLSModes(t *testing.T) {
	p := newPKI(t)
	for _, mode := range []string{"", "disable", "allow", "prefer"} {
		cfg, err := buildTLS(config.Settings{SSLMode: mode}, "h")
		if err != nil || cfg != nil {
			t.Errorf("%q: cfg=%v err=%v", mode, cfg, err)
		}
	}
	if _, err := buildTLS(config.Settings{SSLMode: "sometimes"}, "h"); err == nil || !strings.Contains(err.Error(), "ssl_mode") {
		t.Errorf("bad mode: %v", err)
	}

	for _, tc := range []struct {
		name, mode, ca, host string
		ok                   bool
	}{
		{"require, no CA, wrong host", "require", "", "other.host", true},
		{"require+CA acts as verify-ca: wrong host ok", "require", p.caFile, "other.host", true},
		{"verify-ca, wrong host", "verify-ca", p.caFile, "other.host", true},
		{"verify-ca, untrusted chain", "verify-ca", "", "db.internal", false},
		{"verify-full, right host", "verify-full", p.caFile, "db.internal", true},
		{"verify-full, wrong host", "verify-full", p.caFile, "other.host", false},
	} {
		cfg, err := buildTLS(config.Settings{SSLMode: tc.mode, SSLCA: tc.ca}, tc.host)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if cfg.ServerName != tc.host {
			t.Errorf("%s: ServerName %q", tc.name, cfg.ServerName)
		}
		if err := handshake(t, cfg, p.serverCfg); (err == nil) != tc.ok {
			t.Errorf("%s: handshake err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
	// require + CA must reject an untrusted chain (it is verify-ca).
	other := newPKI(t)
	cfg, _ := buildTLS(config.Settings{SSLMode: "require", SSLCA: other.caFile}, "db.internal")
	if err := handshake(t, cfg, p.serverCfg); err == nil {
		t.Error("require+ssl_ca accepted a chain from another CA")
	}
}

func TestBuildTLSFiles(t *testing.T) {
	p := newPKI(t)
	cfg, err := buildTLS(config.Settings{SSLMode: "require", SSLCert: p.certFile, SSLKey: p.keyFile}, "h")
	if err != nil || len(cfg.Certificates) != 1 {
		t.Fatalf("client cert: %v", err)
	}
	for name, s := range map[string]config.Settings{
		"cert without key": {SSLMode: "require", SSLCert: p.certFile},
		"missing ca":       {SSLMode: "verify-full", SSLCA: "/nonexistent/ca.pem"},
		"ca not pem":       {SSLMode: "verify-full", SSLCA: p.keyFile + ".nope"},
		"bad pair":         {SSLMode: "require", SSLCert: p.keyFile, SSLKey: p.certFile},
	} {
		if _, err := buildTLS(s, "h"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	notPEM := filepath.Join(t.TempDir(), "x.pem")
	os.WriteFile(notPEM, []byte("hello"), 0o600)
	if _, err := buildTLS(config.Settings{SSLMode: "verify-ca", SSLCA: notPEM}, "h"); err == nil || !strings.Contains(err.Error(), "no PEM") {
		t.Errorf("non-PEM CA: %v", err)
	}
}

func TestTLSServerNameIsOriginalHostThroughConnect(t *testing.T) {
	d := newFake(t, true)
	c, err := Connect(t.Context(), config.Settings{Driver: d.name, Host: "db.internal", SSLMode: "require"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if tg := d.targets[0]; tg.TLS == nil || tg.TLS.ServerName != "db.internal" {
		t.Fatalf("TLS = %+v", tg.TLS)
	}
}
