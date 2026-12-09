package output

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
)

// stdout is where results go without a file or pager; a test replaces it.
var stdout io.Writer = os.Stdout

const pagerThreshold = 64 << 10

// Open returns the destination for one result.
//   - dest != "": the file, created 0600 and truncated on the first write, so a
//     query that fails before writing leaves an existing file alone.
//   - pager is a command and tty is true: output is held until 64 KiB, then
//     the pager is started; a shorter result goes straight to stdout.
//   - otherwise stdout ("viewer" and "off" are handled by the caller).
func Open(dest, pager string, tty bool) (io.WriteCloser, error) {
	if dest != "" {
		return &lazyFile{path: dest}, nil
	}
	if tty && pager != "" && pager != "viewer" && pager != "off" {
		// shortcut: no shell quoting, add shlex when a user needs it.
		args := strings.Fields(pager)
		if len(args) > 0 {
			if _, err := exec.LookPath(args[0]); err != nil {
				return nil, err
			}
			return &pagerWriter{args: args}, nil
		}
	}
	return nopCloser{stdout}, nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

type lazyFile struct {
	path string
	f    *os.File
}

func (l *lazyFile) Write(p []byte) (int, error) {
	if l.f == nil {
		f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if err != nil {
			return 0, err
		}
		l.f = f
	}
	return l.f.Write(p)
}

func (l *lazyFile) Close() error {
	if l.f == nil {
		return nil
	}
	return l.f.Close()
}

type pagerWriter struct {
	args []string
	buf  bytes.Buffer
	cmd  *exec.Cmd
	in   io.WriteCloser
}

func (p *pagerWriter) Write(b []byte) (int, error) {
	if p.cmd == nil {
		p.buf.Write(b)
		if p.buf.Len() < pagerThreshold {
			return len(b), nil
		}
		if err := p.start(); err != nil {
			return 0, err
		}
		_, err := p.in.Write(p.buf.Bytes())
		p.buf.Reset()
		return len(b), err
	}
	return p.in.Write(b)
}

func (p *pagerWriter) start() error {
	cmd := exec.Command(p.args[0], p.args[1:]...)
	cmd.Stdout, cmd.Stderr = stdout, os.Stderr
	in, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		p.buf.Reset() // the error is returned; Close prints nothing more
		return err
	}
	p.cmd, p.in = cmd, in
	return nil
}

// Close writes a short result to stdout, or closes the pager's input and
// waits for the user to quit it. Quitting early is not an error.
func (p *pagerWriter) Close() error {
	if p.cmd == nil {
		_, err := stdout.Write(p.buf.Bytes())
		return err
	}
	cerr := p.in.Close()
	werr := p.cmd.Wait()
	var exit *exec.ExitError
	if errors.As(werr, &exit) {
		werr = nil // the pager's own exit status is its business
	}
	if IsClosedPipe(cerr) {
		cerr = nil
	}
	return errors.Join(cerr, werr)
}
