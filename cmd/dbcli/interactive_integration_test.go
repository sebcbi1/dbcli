//go:build integration

package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// screen collects what the REPL writes; wait looks only at what came after mark.
type screen struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	from int
}

func (s *screen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *screen) mark() {
	s.mu.Lock()
	s.from = s.buf.Len()
	s.mu.Unlock()
}

func (s *screen) since() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()[s.from:]
}

func (s *screen) wait(t *testing.T, want string, d time.Duration) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(s.since(), want) {
			return
		}
	}
	t.Fatalf("no %q within %v; got %q", want, d, s.since())
}

// SPEC-repl.md Success 5 (and SPEC-tui.md Success 6): Ctrl+C during a long statement
// returns the prompt within 2 s, and a SET value survives.
func TestCtrlCKeepsSession(t *testing.T) {
	for _, tc := range []struct {
		name, driver     string
		port             int
		set, long, check string
		value            string
	}{
		{"postgres", "postgres", 54399, "set application_name = 'v_intact'", "select pg_sleep(60)", "show application_name", "v_intact"},
		{"mysql", "mysql", 33099, "set @s5 = 'v_intact'", "select sleep(60)", "select @s5", "v_intact"},
		{"mariadb", "mysql", 33199, "set @s5 = 'v_intact'", "select sleep(60)", "select @s5", "v_intact"},
		{"sqlite", "sqlite", 0, "pragma cache_size = 4321",
			"with recursive c(x) as (select 1 union all select x + 1 from c) select count(*) from c", "pragma cache_size", "4321"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := config.Settings{Driver: tc.driver, Host: "127.0.0.1", User: "dbcli", Password: "dbcli-test-pw", Database: "dbcli",
				Prompt: "> ", Pager: "off", ConfirmDestructive: true}
			if tc.driver == "sqlite" {
				s = config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "x.db"), Create: true, Prompt: "> ", Pager: "off"}
			}
			s.Port = tc.port
			theme, err := tui.NewTheme("none", true)
			if err != nil {
				t.Fatal(err)
			}
			in, feed := io.Pipe()
			defer feed.Close()
			out := &screen{}
			type result struct {
				exit int
				err  error
			}
			res := make(chan result, 1)
			go func() {
				exit, err := repl.Run(context.Background(), s, repl.Deps{
					Open:    openBackend(nil, ""),
					Theme:   theme,
					Version: "test",
					In:      in,
					Out:     out,
				})
				res <- result{exit, err}
			}()
			typ := func(s string) {
				if _, err := io.WriteString(feed, s); err != nil {
					t.Fatal(err)
				}
			}

			// "select 1000+1" answers 1001, which its echo does not contain.
			out.mark()
			typ(tc.set + "; select 1000+1\r")
			out.wait(t, "1001", 10*time.Second)

			typ(tc.long + "\r")
			time.Sleep(time.Second) // the statement is running
			out.mark()
			sent := time.Now()
			typ("\x03")
			// Keys are dropped while the statement runs, so type until one lands.
			for !strings.Contains(out.since(), "2002") {
				if time.Since(sent) > 5*time.Second {
					t.Fatalf("no prompt 5 s after Ctrl+C; got %q", out.since())
				}
				typ("select 2000+2\r")
				time.Sleep(50 * time.Millisecond)
			}
			if d := time.Since(sent); d > 2*time.Second {
				t.Errorf("the prompt came back after %v, want under 2 s", d)
			}

			time.Sleep(200 * time.Millisecond) // let a last "select 2000+2" finish
			out.mark()
			typ(tc.check + "; select 3000+3\r")
			out.wait(t, "3003", 10*time.Second)
			if !strings.Contains(out.since(), tc.value) {
				t.Errorf("session state lost: %q", out.since())
			}

			typ("\x04")
			select {
			case r := <-res:
				if r.exit != 0 || r.err != nil {
					t.Fatalf("exit %d %v", r.exit, r.err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("no exit after Ctrl+D")
			}
		})
	}
}

// The \i and \# prompt escapes read PID and Superuser from the opened backend.
func TestBackendPromptInfo(t *testing.T) {
	for _, tc := range []struct {
		driver, user string
		port         int
		pid          bool
		super        bool
	}{
		{"postgres", "dbcli", 54399, true, true}, {"mysql", "dbcli", 33099, true, false},
		{"mysql", "root", 33099, true, true}, {"mysql", "root", 33199, true, true}, {"sqlite", "", 0, false, false}} {
		t.Run(fmt.Sprint(tc.driver, tc.user, tc.port), func(t *testing.T) {
			s := config.Settings{Driver: tc.driver, Host: "127.0.0.1", Port: tc.port, User: tc.user, Password: "dbcli-test-pw", Database: "dbcli"}
			if tc.driver == "sqlite" {
				s = config.Settings{Driver: "sqlite", Database: filepath.Join(t.TempDir(), "x.db"), Create: true}
			}
			be, err := openBackend(nil, "")(context.Background(), s, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer be.Close()
			if (be.PID != "") != tc.pid || be.Superuser != tc.super {
				t.Fatalf("PID %q Superuser %v, want pid set %v superuser %v", be.PID, be.Superuser, tc.pid, tc.super)
			}
		})
	}
}
