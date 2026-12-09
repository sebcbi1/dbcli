package output

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	sqldriver "database/sql/driver"
)

// buildPager builds testdata/pager into a temp dir and returns its path.
func buildPager(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "pager")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/pager").CombinedOutput(); err != nil {
		t.Fatalf("build pager: %v\n%s", err, out)
	}
	if strings.ContainsRune(bin, ' ') {
		t.Skip("temp dir has a space; the pager string is split on spaces")
	}
	return bin
}

func captureStdout(t *testing.T) *bytes.Buffer {
	t.Helper()
	var b bytes.Buffer
	old := stdout
	stdout = &b
	t.Cleanup(func() { stdout = old })
	return &b
}

func TestOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.txt")
	if err := os.WriteFile(path, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A query that fails before writing leaves the existing file alone.
	w, err := Open(path, "less", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "keep me" {
		t.Fatalf("file changed without a write: %q", got)
	}

	fresh := filepath.Join(t.TempDir(), "new.txt")
	for _, p := range []string{path, fresh} {
		w, _ := Open(p, "", false)
		if _, err := w.Write([]byte("a")); err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("b"))
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(p); string(got) != "ab" {
			t.Fatalf("%s: got %q, want truncated to ab", p, got)
		}
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(fresh); st.Mode().Perm() != 0o600 {
			t.Fatalf("mode %v, want 0600", st.Mode().Perm())
		}
	}

	w, _ = Open(filepath.Join(t.TempDir(), "no", "dir"), "", false)
	if _, err := w.Write([]byte("x")); err == nil {
		t.Fatal("write into a missing directory succeeded")
	}
}

func TestOpenStdout(t *testing.T) {
	out := captureStdout(t)
	for _, c := range []struct {
		pager string
		tty   bool
	}{{"less", false}, {"", true}, {"viewer", true}, {"off", true}, {"   ", true}} {
		w, err := Open("", c.pager, c.tty)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := w.(nopCloser); !ok {
			t.Fatalf("%+v: got %T, want stdout", c, w)
		}
		w.Write([]byte("x"))
		w.Close()
	}
	if out.String() != "xxxxx" {
		t.Fatalf("stdout %q", out)
	}
	out.Reset()
	w, err := Open("", "dbcli-no-such-pager -R", true)
	if err != nil {
		t.Fatalf("missing pager: %v", err)
	}
	w.Write([]byte("y"))
	w.Close()
	if out.String() != "y" {
		t.Fatalf("missing pager: stdout %q", out)
	}
	if MissingPager("dbcli-no-such-pager -R") != "dbcli-no-such-pager" || MissingPager("viewer") != "" || MissingPager("off") != "" || MissingPager("") != "" {
		t.Fatal("MissingPager")
	}
}

func TestPager(t *testing.T) {
	bin := buildPager(t)

	t.Run("short result skips the pager", func(t *testing.T) {
		out := captureStdout(t)
		w, err := Open("", bin+" cat", true)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("short"))
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if w.(*pagerWriter).cmd != nil || out.String() != "short" {
			t.Fatalf("pager started or output lost: %q", out)
		}
	})

	t.Run("long result goes through the pager", func(t *testing.T) {
		out := captureStdout(t)
		w, _ := Open("", bin+" cat", true)
		want := strings.Repeat("0123456789abcdef", 10000) // 160 KB
		for i := 0; i < len(want); i += 1000 {
			if _, err := w.Write([]byte(want[i : i+1000])); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if w.(*pagerWriter).cmd == nil || out.String() != want {
			t.Fatalf("got %d bytes, want %d through the pager", out.Len(), len(want))
		}
	})

	t.Run("quitting early is not an error", func(t *testing.T) {
		captureStdout(t)
		w, _ := Open("", bin+" quit", true)
		d := &fakeData{cols: []string{"n"}, types: []string{"INT8"}, n: 200000,
			gen: func(i int) []sqldriver.Value { return []sqldriver.Value{int64(i)} }}
		stops := 0
		info, err := Render(w, query(t, d), Options{Format: FormatCSV, Stop: func() { stops++ }})
		if err != nil {
			t.Fatalf("Render: %v", err)
		}
		if stops != 1 || d.read.Load() > 100000 {
			t.Fatalf("Stop called %d times, %d of %d rows read: the rest must not be drained", stops, d.read.Load(), d.n)
		}
		if err := w.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if info.Rows == 0 {
			t.Fatal("no rows counted")
		}
	})

	t.Run("pager that cannot start", func(t *testing.T) {
		captureStdout(t)
		w, _ := Open("", bin+" cat", true)
		os.Remove(bin)
		if _, err := w.Write(make([]byte, pagerThreshold)); err == nil {
			t.Fatal("no error")
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
	})
}
