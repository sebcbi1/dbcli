package connection

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"

	"github.com/sebcbi1/dbcli/internal/config"
)

// buildTLS maps ssl_mode to a tls.Config. serverName is the original host,
// also when the connection goes through a tunnel.
func buildTLS(s config.Settings, serverName string) (*tls.Config, error) {
	mode := s.SSLMode
	switch mode {
	case "", "disable", "allow", "prefer":
		return nil, nil
	case "require":
		if s.SSLCA != "" {
			mode = "verify-ca" // libpq: require with a root CA verifies the chain
		}
	case "verify-ca", "verify-full":
	default:
		return nil, fmt.Errorf("ssl_mode %q: must be disable, allow, prefer, require, verify-ca or verify-full", s.SSLMode)
	}

	cfg := &tls.Config{ServerName: serverName, MinVersion: tls.VersionTLS12}
	if s.SSLCA != "" {
		pem, err := os.ReadFile(s.SSLCA)
		if err != nil {
			return nil, fmt.Errorf("ssl_ca: %w", err)
		}
		cfg.RootCAs = x509.NewCertPool()
		if !cfg.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("ssl_ca %s: no PEM certificate found", s.SSLCA)
		}
	}
	if (s.SSLCert == "") != (s.SSLKey == "") {
		return nil, errors.New("ssl_cert and ssl_key must be set together")
	}
	if s.SSLCert != "" {
		pair, err := tls.LoadX509KeyPair(s.SSLCert, s.SSLKey)
		if err != nil {
			return nil, fmt.Errorf("ssl_cert/ssl_key: %w", err)
		}
		cfg.Certificates = []tls.Certificate{pair}
	}

	switch mode {
	case "require":
		cfg.InsecureSkipVerify = true
	case "verify-ca":
		// Verify the chain but not the hostname: Go has no switch for that, so
		// skip the default check and verify here.
		cfg.InsecureSkipVerify = true
		roots := cfg.RootCAs
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("server sent no certificate")
			}
			inter := x509.NewCertPool()
			for _, c := range cs.PeerCertificates[1:] {
				inter.AddCert(c)
			}
			_, err := cs.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: roots, Intermediates: inter})
			return err
		}
	}
	return cfg, nil
}
