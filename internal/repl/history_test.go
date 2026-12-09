package repl

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

func save(t *testing.T, h *history, entries ...string) {
	t.Helper()
	for _, e := range entries {
		if cmd := h.add(e, sqllex.Postgres); cmd != nil {
			if msg := cmd(); msg != nil {
				t.Fatalf("append %q: %v", e, msg)
			}
		}
	}
}

func TestHistoryFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "dbcli", "history")
	h, err := loadHistory(path)
	if err != nil || len(h.entries) != 0 {
		t.Fatalf("missing file: %v %q", err, h.entries)
	}
	multi := "select 1,\n  2\tfrom t\r\n where x = '\x01\xff'"
	save(t, &h, "select 1", "select 1", " ", "", multi, "select 1")

	b, _ := os.ReadFile(path)
	if lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n"); len(lines) != 3 || lines[1] != strconv.Quote(multi) {
		t.Fatalf("file %q", b)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(path)
		di, _ := os.Stat(filepath.Dir(path))
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Fatalf("modes %v %v", fi.Mode(), di.Mode())
		}
	}

	os.WriteFile(path, append(b, "not quoted\n\"\\q\"\n"...), 0o600)
	h2, err := loadHistory(path)
	if want := []string{"select 1", multi, "select 1"}; err != nil || !equal(h2.entries, want) {
		t.Fatalf("reload: %v %q", err, h2.entries)
	}
	if h2.at != 3 {
		t.Fatalf("browsing starts after the newest: %d", h2.at)
	}

	// Two sessions appending to one file keep every entry.
	a, _ := loadHistory(path)
	c, _ := loadHistory(path)
	for i := range 5 {
		save(t, &a, fmt.Sprintf("a%d", i))
		save(t, &c, fmt.Sprintf("c%d", i))
	}
	all, _ := loadHistory(path)
	if len(all.entries) != 13 || all.entries[12] != "c4" {
		t.Fatalf("two sessions: %q", all.entries)
	}

	if _, err := loadHistory(t.TempDir()); err == nil {
		t.Fatal("a directory loads")
	}
	none := history{}
	if none.add("select 1", sqllex.Postgres) != nil || len(none.entries) != 1 {
		t.Fatal("no path still keeps the entry in memory")
	}
}

func TestSensitive(t *testing.T) {
	for _, tc := range []struct {
		e    string
		d    sqllex.Dialect
		want bool
	}{
		{"ALTER USER u IDENTIFIED BY 'x'", sqllex.MySQL, true},
		{"CREATE ROLE r PASSWORD 'x'", sqllex.Postgres, true},
		{"create role r with login\n  password 'x';", sqllex.Postgres, true},
		{`\password`, sqllex.Postgres, true},
		{`\password bob`, sqllex.Postgres, true},
		{"set passwd = 'x'", sqllex.MySQL, true},
		{"ALTER USER u /*!80000 IDENTIFIED BY 'x' */", sqllex.MySQL, true},
		{"create user u /*M! PASSWORD 'x' */", sqllex.MySQL, true},
		{"select /*!40000 1 */", sqllex.MySQL, false},
		{"SELECT 'password'", sqllex.Postgres, false},
		{"select 1 -- password", sqllex.Postgres, false},
		{"select passwords from t", sqllex.Postgres, false},
	} {
		if got := sensitive(tc.e, tc.d); got != tc.want {
			t.Errorf("sensitive(%q) = %v", tc.e, got)
		}
	}
	h := history{}
	save(t, &h, "CREATE ROLE r PASSWORD 'x'", `\password`, "SELECT 'password'")
	if !equal(h.entries, []string{"SELECT 'password'"}) {
		t.Fatalf("recorded %q", h.entries)
	}
}

func TestHistoryLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	var b strings.Builder
	for i := range histMax + 1 {
		fmt.Fprintf(&b, "%q\n", fmt.Sprint(i))
	}
	os.WriteFile(path, []byte(b.String()), 0o644)

	h, err := loadHistory(path)
	if err != nil || len(h.entries) != histKeep || h.entries[0] != fmt.Sprint(histMax+1-histKeep) {
		t.Fatalf("load keeps the last %d: %v %d %q", histKeep, err, len(h.entries), h.entries[0])
	}

	if err := compactHistory(path); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if len(lines) != histKeep || lines[0] != strconv.Quote(fmt.Sprint(histMax+1-histKeep)) || lines[histKeep-1] != strconv.Quote(fmt.Sprint(histMax)) {
		t.Fatalf("compacted to %d lines, first %s", len(lines), lines[0])
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("compacted mode %v", fi.Mode())
	}
	if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 1 {
		t.Fatalf("temp file left: %v", ents)
	}

	before, _ := os.ReadFile(path)
	if err := compactHistory(path); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("a short file was rewritten")
	}
	if compactHistory("") != nil || compactHistory(filepath.Join(t.TempDir(), "none")) != nil {
		t.Fatal("no file is not an error")
	}
	if compactHistory(t.TempDir()) == nil {
		t.Fatal("a directory compacts")
	}
}

func TestHistoryKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history")
	h := newHarness(t, config.Settings{}, Backend{})
	h.m.hist, _ = loadHistory(path)
	h.send(tea.PasteMsg{Content: "select 1,\n 2"}).keys("enter").typ("select 3").keys("enter")

	// A restart: a new model loads the file.
	h = newHarness(t, config.Settings{}, Backend{})
	h.m.hist, _ = loadHistory(path)
	h.typ("draft").keys("up")
	if h.m.ed.buf != "select 3" {
		t.Fatalf("up: %q", h.m.ed.buf)
	}
	h.keys("up")
	if h.m.ed.String() != "select 1,\n 2|" {
		t.Fatalf("up again: %q", h.m.ed.String())
	}
	h.keys("up") // moves inside the multi-line entry first
	if h.m.ed.String() != "se|lect 1,\n 2" {
		t.Fatalf("up inside the entry: %q", h.m.ed.String())
	}
	h.keys("up", "down", "down", "down", "down")
	if h.m.ed.buf != "draft" {
		t.Fatalf("down past the newest restores the draft: %q", h.m.ed.buf)
	}
	h.keys("down")
	if h.m.ed.buf != "draft" {
		t.Fatalf("down at the end: %q", h.m.ed.buf)
	}

	h.keys("ctrl+r").typ("sel")
	if v := h.m.View(); v.Content != "(search)'sel': select 3" || v.Cursor.X != len("(search)'sel") {
		t.Fatalf("search view %q %v", v.Content, v.Cursor)
	}
	h.keys("ctrl+r")
	if v := h.m.View(); v.Content != "(search)'sel': select 1, …" {
		t.Fatalf("older match %q", v.Content)
	}
	h.keys("ctrl+r", "backspace", "backspace", "backspace").typ("zz")
	if v := h.m.View(); v.Content != "(search)'zz': " {
		t.Fatalf("no match %q", v.Content)
	}
	h.keys("backspace", "backspace", "ctrl+r", "ctrl+r", "enter")
	if h.m.ed.buf != "select 1,\n 2" || h.m.hist.search.on || len(h.run.got) != 0 {
		t.Fatalf("enter accepts without submitting: %q ran %q", h.m.ed.buf, h.run.got)
	}
	h.keys("ctrl+r").typ("3").keys("esc")
	if h.m.ed.buf != "select 1,\n 2" || h.m.hist.search.on {
		t.Fatalf("esc cancels: %q", h.m.ed.buf)
	}
	h.keys("ctrl+r", "ctrl+c")
	if h.m.hist.search.on || h.m.ed.buf == "" {
		t.Fatal("ctrl+c cancels the search only")
	}
	h.keys("ctrl+r", "ctrl+x", "enter")
	if h.m.hist.search.on {
		t.Fatal("enter with no match")
	}
}

func TestHistoryError(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	os.WriteFile(file, nil, 0o600)
	h := newHarness(t, config.Settings{}, Backend{})
	h.m.hist, _ = loadHistory(filepath.Join(file, "history"))
	h.typ("select 1").keys("enter").typ("select 2").keys("enter")
	if n := strings.Count(h.out(), "history:"); n != 1 {
		t.Fatalf("history error printed %d times: %q", n, h.out())
	}

	var out bytes.Buffer
	exit, err := Run(context.Background(), config.Settings{}, Deps{
		Open: func(context.Context, config.Settings, safety.Confirmer) (Backend, error) {
			return Backend{Runner: &fakeRunner{}}, nil
		},
		HistoryPath: t.TempDir(),
		In:          strings.NewReader("\x04"),
		Out:         &out,
	})
	if exit != 0 || err != nil || !strings.Contains(out.String(), "history:") {
		t.Fatalf("load error: %d %v %q", exit, err, out.String())
	}
}
