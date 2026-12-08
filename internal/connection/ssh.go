package connection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/sebcbi1/dbcli/internal/config"
)

// userHomeDir is a variable so tests can point known_hosts at a temp dir.
var userHomeDir = os.UserHomeDir

// shortcut: the host-key prompt runs inside this deadline, so a user who takes over 30 s to answer fails; lift the deadline around the prompt if that bites.
const sshHandshakeTimeout = 30 * time.Second

type tunnel struct {
	ln     net.Listener
	client *ssh.Client
	extra  []io.Closer // agent socket
	wg     sync.WaitGroup
	once   sync.Once
}

// openTunnel starts a local port forward to s.Host:s.Port through the SSH
// server s.SSHHost and returns the local port.
func openTunnel(ctx context.Context, s config.Settings, prompt Prompter) (io.Closer, int, error) {
	home, err := userHomeDir()
	if err != nil {
		return nil, 0, fmt.Errorf("ssh: home directory: %w", err)
	}
	user, err := sshUser(s.SSHUser)
	if err != nil {
		return nil, 0, err
	}
	var extra []io.Closer
	closeExtra := func() {
		for _, c := range extra {
			c.Close()
		}
	}
	auth, extra, err := authMethods(s.SSHKey, home, prompt)
	if err != nil {
		return nil, 0, err
	}
	port := s.SSHPort
	if port == 0 {
		port = 22
	}
	addr := net.JoinHostPort(s.SSHHost, strconv.Itoa(port))
	cfg := &ssh.ClientConfig{
		User:            user,
		Auth:            auth,
		HostKeyCallback: hostKeyCallback(filepath.Join(home, ".ssh", "known_hosts"), s.SSHHost, prompt),
	}

	d := net.Dialer{Timeout: sshHandshakeTimeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		closeExtra()
		return nil, 0, fmt.Errorf("ssh %s: %w", addr, err)
	}
	nc.SetDeadline(time.Now().Add(sshHandshakeTimeout))
	sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		closeExtra()
		return nil, 0, fmt.Errorf("ssh %s: %w", addr, err)
	}
	nc.SetDeadline(time.Time{})
	client := ssh.NewClient(sc, chans, reqs)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		client.Close()
		closeExtra()
		return nil, 0, fmt.Errorf("ssh tunnel listener: %w", err)
	}
	t := &tunnel{ln: ln, client: client, extra: extra}
	target := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	t.wg.Add(1)
	go t.accept(target)
	return t, ln.Addr().(*net.TCPAddr).Port, nil
}

func (t *tunnel) accept(target string) {
	defer t.wg.Done()
	for {
		lc, err := t.ln.Accept()
		if err != nil {
			return
		}
		t.wg.Add(1)
		go func() {
			defer t.wg.Done()
			defer lc.Close()
			rc, err := t.client.Dial("tcp", target)
			if err != nil {
				return
			}
			defer rc.Close()
			done := make(chan struct{}, 2)
			cp := func(dst io.Writer, src io.Reader) { io.Copy(dst, src); done <- struct{}{} }
			go cp(rc, lc)
			go cp(lc, rc)
			<-done // either side closing ends the session; deferred closes unblock the other copy
			rc.Close()
			lc.Close()
			<-done
		}()
	}
}

func (t *tunnel) Close() error {
	var err error
	t.once.Do(func() {
		err = t.ln.Close()
		t.client.Close()
		for _, c := range t.extra {
			c.Close()
		}
		t.wg.Wait()
	})
	return err
}

func sshUser(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username, nil
	}
	for _, k := range []string{"USER", "USERNAME"} {
		if v := os.Getenv(k); v != "" {
			return v, nil
		}
	}
	return "", errors.New("ssh: cannot determine the user name; set ssh_user")
}

// authMethods prefers the configured key file, else the SSH agent.
// shortcut: the Windows OpenSSH agent named pipe is not supported; key files only on Windows, add the pipe when a Windows user needs it.
func authMethods(keyPath, home string, prompt Prompter) ([]ssh.AuthMethod, []io.Closer, error) {
	if keyPath != "" {
		if rest, ok := strings.CutPrefix(keyPath, "~/"); ok {
			keyPath = filepath.Join(home, rest)
		}
		signer, err := loadKey(keyPath, prompt)
		if err != nil {
			return nil, nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil, nil
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, nil, errors.New("ssh: no ssh_key configured and SSH_AUTH_SOCK is not set (no SSH agent)")
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, nil, fmt.Errorf("ssh: no ssh_key configured and the SSH agent is unreachable: %w", err)
	}
	return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(conn).Signers)}, []io.Closer{conn}, nil
}

func loadKey(path string, prompt Prompter) (ssh.Signer, error) {
	pemBytes, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("ssh key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(pemBytes)
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		if err != nil {
			return nil, fmt.Errorf("ssh key %s: %w", path, err)
		}
		return signer, nil
	}
	if prompt == nil {
		return nil, fmt.Errorf("ssh key %s is encrypted and no passphrase prompt is available", path)
	}
	pass, err := prompt(fmt.Sprintf("Passphrase for %s: ", path), true)
	if err != nil {
		return nil, fmt.Errorf("ssh key passphrase prompt: %w", err)
	}
	if signer, err = ssh.ParsePrivateKeyWithPassphrase(pemBytes, []byte(pass)); err != nil {
		return nil, fmt.Errorf("ssh key %s: cannot decrypt (wrong passphrase?)", path)
	}
	return signer, nil
}

func hostKeyCallback(file, sshHost string, prompt Prompter) ssh.HostKeyCallback {
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return fmt.Errorf("ssh known_hosts: %w", err)
		}
		// knownhosts.New fails on a missing file; create it empty.
		if f, err := os.OpenFile(file, os.O_CREATE|os.O_RDONLY, 0o600); err == nil {
			f.Close()
		}
		check, err := knownhosts.New(file)
		if err != nil {
			return fmt.Errorf("ssh known_hosts: %w", err)
		}
		err = check(hostname, remote, key)
		var ke *knownhosts.KeyError
		if err == nil || !errors.As(err, &ke) {
			return err
		}
		if len(ke.Want) > 0 {
			w := ke.Want[0]
			return fmt.Errorf("ssh host key for %s changed (known key at %s:%d does not match); refusing to connect", hostname, w.Filename, w.Line)
		}
		hint := fmt.Errorf("ssh host %s is not in %s; run `ssh %s` once to trust it", hostname, file, sshHost)
		if prompt == nil {
			return hint
		}
		ans, perr := prompt(fmt.Sprintf("The authenticity of host %s cannot be established.\n%s key fingerprint is %s.\nContinue connecting (yes/no)? ",
			hostname, key.Type(), ssh.FingerprintSHA256(key)), false)
		if perr != nil {
			return fmt.Errorf("ssh host key prompt: %w", perr)
		}
		if !strings.EqualFold(strings.TrimSpace(ans), "yes") {
			return hint
		}
		f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("ssh known_hosts: %w", err)
		}
		defer f.Close()
		_, err = fmt.Fprintln(f, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
		return err
	}
}
