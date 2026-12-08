package connection

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/sebcbi1/dbcli/internal/config"
)

func newSigner(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s, priv
}

// startEcho serves a line-less echo: every byte read is written back.
func startEcho(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// startSSHServer runs an in-process server accepting clientKeys (or any
// key when nil, for agent tests) and honouring direct-tcpip.
func startSSHServer(t *testing.T, hostKey ssh.Signer, clientKeys ...ssh.PublicKey) int {
	t.Helper()
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		for _, ck := range clientKeys {
			if string(ck.Marshal()) == string(k.Marshal()) {
				return nil, nil
			}
		}
		return nil, errors.New("unknown key")
	}}
	cfg.AddHostKey(hostKey)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go serveSSH(nc, cfg)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func serveSSH(nc net.Conn, cfg *ssh.ServerConfig) {
	conn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "direct-tcpip" {
			nch.Reject(ssh.UnknownChannelType, "no")
			continue
		}
		// payload: string host, uint32 port, string origin host, uint32 origin port
		p := nch.ExtraData()
		hl := binary.BigEndian.Uint32(p)
		host := string(p[4 : 4+hl])
		port := binary.BigEndian.Uint32(p[4+hl:])
		target, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
		if err != nil {
			nch.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			target.Close()
			continue
		}
		go ssh.DiscardRequests(creqs)
		go func() { defer ch.Close(); io.Copy(target, ch) }()
		go func() { defer target.Close(); io.Copy(ch, target) }()
	}
}

type sshEnv struct {
	home     string
	hostKey  ssh.Signer
	sshPort  int
	echoPort int
	keyPath  string
	settings config.Settings
}

func newSSHEnv(t *testing.T) *sshEnv {
	t.Helper()
	e := &sshEnv{home: t.TempDir()}
	old := userHomeDir
	userHomeDir = func() (string, error) { return e.home, nil }
	t.Cleanup(func() { userHomeDir = old })
	t.Setenv("SSH_AUTH_SOCK", "")

	var host ssh.Signer
	host, _ = newSigner(t)
	e.hostKey = host
	client, priv := newSigner(t)
	e.sshPort = startSSHServer(t, host, client.PublicKey())
	e.echoPort = startEcho(t)
	e.keyPath = writeKey(t, priv, "")
	e.settings = config.Settings{
		Host: "127.0.0.1", Port: e.echoPort,
		SSHHost: "127.0.0.1", SSHPort: e.sshPort, SSHUser: "tester", SSHKey: e.keyPath,
	}
	return e
}

func writeKey(t *testing.T, priv ed25519.PrivateKey, pass string) string {
	t.Helper()
	var blk *pem.Block
	var err error
	if pass == "" {
		blk, err = ssh.MarshalPrivateKey(priv, "")
	} else {
		blk, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(pass))
	}
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id")
	if err := os.WriteFile(path, pemBytes(t, blk), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *sshEnv) knownHosts() string { return filepath.Join(e.home, ".ssh", "known_hosts") }

func (e *sshEnv) trustHost(t *testing.T) {
	t.Helper()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(e.sshPort))
	writeKnownHosts(t, e.knownHosts(), addr, e.hostKey.PublicKey())
}

func echoRoundTrip(t *testing.T, port int, msg string) {
	t.Helper()
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, msg+"\n"); err != nil {
		t.Fatal(err)
	}
	got, err := bufio.NewReader(c).ReadString('\n')
	if err != nil || got != msg+"\n" {
		t.Fatalf("echo = %q, %v; want %q", got, err, msg)
	}
}

func TestTunnelForwardsData(t *testing.T) {
	e := newSSHEnv(t)
	e.trustHost(t)
	tun, port, err := openTunnel(context.Background(), e.settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	echoRoundTrip(t, port, "hello")
	if err := tun.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), time.Second); err == nil {
		c.Close()
		t.Error("dial after Close succeeded")
	}
}

func TestTunnelConcurrentForwards(t *testing.T) {
	e := newSSHEnv(t)
	e.trustHost(t)
	tun, port, err := openTunnel(context.Background(), e.settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	// Both connections stay open at once.
	var conns []net.Conn
	for i := 0; i < 2; i++ {
		c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		conns = append(conns, c)
	}
	var wg sync.WaitGroup
	for i, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			msg := "msg" + strconv.Itoa(i)
			io.WriteString(c, msg+"\n")
			if got, err := bufio.NewReader(c).ReadString('\n'); err != nil || got != msg+"\n" {
				t.Errorf("conn %d echo = %q, %v", i, got, err)
			}
		}()
	}
	wg.Wait()
}

func TestTunnelUnknownHost(t *testing.T) {
	ask := func(answer string, calls *int, got *string) Prompter {
		return func(p string, secret bool) (string, error) {
			*calls++
			*got = p
			if secret {
				t.Error("host key question must not be secret")
			}
			return answer, nil
		}
	}
	t.Run("yes", func(t *testing.T) {
		e := newSSHEnv(t)
		var calls int
		var q string
		tun, port, err := openTunnel(context.Background(), e.settings, ask("yes", &calls, &q))
		if err != nil {
			t.Fatal(err)
		}
		defer tun.Close()
		if calls != 1 || !strings.Contains(q, ssh.FingerprintSHA256(e.hostKey.PublicKey())) {
			t.Errorf("calls=%d prompt=%q", calls, q)
		}
		echoRoundTrip(t, port, "x")
		b, err := os.ReadFile(e.knownHosts())
		if err != nil || !strings.Contains(string(b), "["+"127.0.0.1"+"]:"+strconv.Itoa(e.sshPort)) {
			t.Errorf("known_hosts = %q, %v", b, err)
		}
		// Second connection needs no prompt.
		tun2, _, err := openTunnel(context.Background(), e.settings, ask("no", &calls, &q))
		if err != nil || calls != 1 {
			t.Fatalf("second open: %v, calls=%d", err, calls)
		}
		tun2.Close()
	})
	t.Run("no", func(t *testing.T) {
		e := newSSHEnv(t)
		var calls int
		var q string
		_, _, err := openTunnel(context.Background(), e.settings, ask("no", &calls, &q))
		if err == nil || !strings.Contains(err.Error(), "ssh 127.0.0.1") {
			t.Errorf("err = %v", err)
		}
		if b, _ := os.ReadFile(e.knownHosts()); len(b) != 0 {
			t.Errorf("known_hosts written: %q", b)
		}
	})
	t.Run("nil prompter", func(t *testing.T) {
		e := newSSHEnv(t)
		_, _, err := openTunnel(context.Background(), e.settings, nil)
		if err == nil || !strings.Contains(err.Error(), "ssh 127.0.0.1") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestTunnelChangedHostKey(t *testing.T) {
	e := newSSHEnv(t)
	other, _ := newSigner(t)
	writeKnownHosts(t, e.knownHosts(), net.JoinHostPort("127.0.0.1", strconv.Itoa(e.sshPort)), other.PublicKey())
	called := false
	_, _, err := openTunnel(context.Background(), e.settings, func(string, bool) (string, error) {
		called = true
		return "yes", nil
	})
	if err == nil || !strings.Contains(err.Error(), e.knownHosts()+":1") {
		t.Errorf("err = %v", err)
	}
	if called {
		t.Error("prompter called for a changed key")
	}
}

func TestTunnelEncryptedKey(t *testing.T) {
	e := newSSHEnv(t)
	e.trustHost(t)
	client, priv := newSigner(t)
	e.sshPort = startSSHServer(t, e.hostKey, client.PublicKey())
	e.trustHost(t)
	e.settings.SSHPort = e.sshPort
	e.settings.SSHKey = writeKey(t, priv, "s3cret")

	var prompt string
	tun, port, err := openTunnel(context.Background(), e.settings, func(p string, secret bool) (string, error) {
		prompt = p
		if !secret {
			t.Error("passphrase must be secret")
		}
		return "s3cret", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	if !strings.Contains(prompt, e.settings.SSHKey) {
		t.Errorf("prompt = %q", prompt)
	}
	echoRoundTrip(t, port, "enc")

	_, _, err = openTunnel(context.Background(), e.settings, nil)
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("nil prompter err = %v", err)
	}
	_, _, err = openTunnel(context.Background(), e.settings, func(string, bool) (string, error) { return "wrong-pass", nil })
	if err == nil || strings.Contains(err.Error(), "wrong-pass") {
		t.Errorf("wrong passphrase err = %v", err)
	}
}

func TestTunnelNoKeyNoAgent(t *testing.T) {
	e := newSSHEnv(t)
	e.trustHost(t)
	e.settings.SSHKey = ""
	_, _, err := openTunnel(context.Background(), e.settings, nil)
	if err == nil || !strings.Contains(err.Error(), "SSH_AUTH_SOCK") {
		t.Errorf("err = %v", err)
	}
}

func TestTunnelMissingKeyFile(t *testing.T) {
	e := newSSHEnv(t)
	e.settings.SSHKey = filepath.Join(e.home, "nope")
	if _, _, err := openTunnel(context.Background(), e.settings, nil); err == nil {
		t.Error("want error")
	}
}

func TestTunnelHomeKeyAndDefaultUser(t *testing.T) {
	e := newSSHEnv(t)
	e.trustHost(t)
	e.settings.SSHUser = ""
	cur := os.Getenv("USER")
	t.Setenv("HOME", e.home)
	if runtime.GOOS == "windows" {
		t.Skip("tilde expansion uses USERPROFILE")
	}
	// Server accepts any user name; just check that "~/" resolves via userHomeDir.
	_ = cur
	data, _ := os.ReadFile(e.keyPath)
	os.WriteFile(filepath.Join(e.home, "id"), data, 0o600)
	e.settings.SSHKey = "~/id"
	tun, _, err := openTunnel(context.Background(), e.settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	tun.Close()
}

func TestTunnelAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket agent")
	}
	e := newSSHEnv(t)
	e.trustHost(t)
	client, priv := newSigner(t)
	e.sshPort = startSSHServer(t, e.hostKey, client.PublicKey())
	e.trustHost(t)
	e.settings.SSHPort = e.sshPort
	e.settings.SSHKey = ""

	kr := agent.NewKeyring()
	if err := kr.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix socket: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); agent.ServeAgent(kr, c) }()
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", sock)
	tun, port, err := openTunnel(context.Background(), e.settings, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tun.Close()
	echoRoundTrip(t, port, "agent")
}

func pemBytes(t *testing.T, blk *pem.Block) []byte {
	t.Helper()
	return pem.EncodeToMemory(blk)
}

func writeKnownHosts(t *testing.T, path, addr string, key ssh.PublicKey) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, key) + "\n"
	if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}
