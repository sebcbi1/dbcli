//go:build cli && unix

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSIGINT(t *testing.T) {
	config, _ := setup(t, "")
	cmd := command(t, "", nil, "--config", config, ":memory:", "-c",
		"with recursive c(x) as (select 1 union all select x + 1 from c) select count(*) from c")
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	sent := time.Now()
	cmd.Process.Signal(syscall.SIGINT)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Fatal("no exit within 5 s of SIGINT")
	}
	if d := time.Since(sent); d > 2*time.Second {
		t.Errorf("exit took %v, want under 2 s", d)
	}
	if code := cmd.ProcessState.ExitCode(); code != 130 {
		t.Errorf("exit code %d, want 130; stderr %q", code, errb.String())
	}
}

// SIGINT while dbcli waits on a stdin pipe that never writes exits 130 at once.
func TestSIGINTWaitingForStdin(t *testing.T) {
	config, _ := setup(t, "")
	cmd := command(t, "", nil, "--config", config, ":memory:")
	cmd.Stdin = nil
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := io.WriteString(in, "select 1;\n"); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	cmd.Process.Signal(syscall.SIGINT)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		cmd.Process.Kill()
		t.Fatal("no exit within 3 s of SIGINT")
	}
	if code := cmd.ProcessState.ExitCode(); code != 130 {
		t.Errorf("exit code %d, want 130", code)
	}
}

// TestStreaming pipes a 50 MB script and records the peak memory (not a gate).
func TestStreaming(t *testing.T) {
	config, db := setup(t, "")
	if r := dbcli(t, "create table t(v text);", nil, "--config", config, "--create", db); r.code != 0 {
		t.Fatalf("setup: %+v", r)
	}
	const size, stmts = 50 << 20, 50_000
	value := strings.Repeat("x", size/stmts-40)
	cmd := command(t, "", nil, "--config", config, db)
	pr, pw := io.Pipe()
	cmd.Stdin = pr
	var errb bytes.Buffer
	cmd.Stderr = &errb
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		w := bufio.NewWriter(pw)
		fmt.Fprintln(w, "begin;")
		for i := 0; i < stmts; i++ {
			fmt.Fprintf(w, "insert into t values ('%s');\n", value)
		}
		fmt.Fprintln(w, "commit;")
		w.Flush()
		pw.Close()
	}()
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v: %s", err, errb.String())
	}
	ru := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	peak := ru.Maxrss // KiB on Linux, bytes on macOS
	if runtime.GOOS == "darwin" {
		peak /= 1024
	}
	t.Logf("50 MB script: peak RSS %d MiB", peak/1024)
	if peak/1024 > 100 {
		t.Logf("peak RSS over 100 MiB (recorded, not a gate)")
	}
	if n := count(t, config, db, "t"); n != fmt.Sprint(stmts) {
		t.Errorf("rows = %s, want %d", n, stmts)
	}
}

// pty runs a shell line under util-linux script(1), which gives it a terminal.
func pty(t *testing.T, env []string, line string) result {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("script(1) options differ outside util-linux")
	}
	if _, err := exec.LookPath("script"); err != nil {
		t.Skip("no script(1)")
	}
	cmd := command(t, "", append(env, "TERM=xterm-256color"), "")
	cmd.Path, _ = exec.LookPath("script")
	cmd.Args = []string{"script", "-qec", line, "/dev/null"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	cmd.Run()
	return result{code: cmd.ProcessState.ExitCode(), stdout: out.String()}
}

func TestTerminal(t *testing.T) {
	config, _ := setup(t, "[main]\ntheme = \"dark\"\n") // auto would wait for a background reply script(1) never sends
	dir := t.TempDir()
	r := pty(t, nil, fmt.Sprintf("%s --config %s :memory: > %s/out", bin, config, dir))
	if r.code != 2 || !strings.Contains(r.stdout, "interactive mode needs a terminal") {
		t.Errorf("terminal stdin, redirected stdout: %+v", r)
	}
	q := fmt.Sprintf("%s --config %s :memory: -c 'select 1 as a'", bin, config)
	colour := pty(t, nil, q)
	plain := pty(t, []string{"NO_COLOR=1"}, q)
	if colour.code != 0 || !strings.Contains(colour.stdout, "\x1b[38;") {
		t.Errorf("styled terminal output has no colour: %q", colour.stdout)
	}
	if plain.code != 0 || !strings.Contains(plain.stdout, "\x1b[") || strings.Contains(plain.stdout, "\x1b[38;") {
		t.Errorf("NO_COLOR: want bold but no colour, got %q", plain.stdout)
	}
	// A meta command's output to --output from a terminal is plain, like SQL results.
	out := filepath.Join(dir, "meta")
	if r := pty(t, nil, fmt.Sprintf(`%s --config %s :memory: -o %s -c '\l'`, bin, config, out)); r.code != 0 {
		t.Fatalf(`\l -o: %+v`, r)
	}
	if b, err := os.ReadFile(out); err != nil || len(b) == 0 || bytes.IndexByte(b, 0x1b) >= 0 {
		t.Errorf(`\l -o: %q %v`, b, err)
	}
}
