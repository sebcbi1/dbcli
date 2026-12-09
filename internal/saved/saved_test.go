package saved

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

type fakeStore struct {
	m        map[string]string
	loadErr  error
	saveErr  error
	saves    int
	backedUp bool // reported on the first save only
}

func (f *fakeStore) Load() (map[string]string, error) { return maps.Clone(f.m), f.loadErr }

func (f *fakeStore) Save(m map[string]string) (bool, error) {
	if f.saveErr != nil {
		return false, f.saveErr
	}
	f.saves++
	f.m = maps.Clone(m)
	return f.backedUp && f.saves == 1, nil
}

func run(t *testing.T, h *Handler, line string) (out, notice, sql string, handled bool, err error) {
	t.Helper()
	var b bytes.Buffer
	res, ok, err := h.Run(context.Background(), line, nil, &b)
	return b.String(), res.Notice, res.RunSQL, ok, err
}

func TestObjective(t *testing.T) {
	f := &fakeStore{backedUp: true}
	h := New(f, sqllex.MySQL)
	if _, notice, _, _, err := run(t, h, `\ns top SELECT * FROM t LIMIT $1`); err != nil || notice != "Saved top\n"+backupNotice {
		t.Fatalf("save: %q %v", notice, err)
	}
	out, notice, sql, ok, err := run(t, h, `\n top 5`)
	if !ok || err != nil || sql != "SELECT * FROM t LIMIT 5" || notice != "Running saved query top" || out != "" {
		t.Errorf("run: %q %q %q %v", out, notice, sql, err)
	}
	if _, _, sql, _, err := run(t, h, `\n top`); sql != "" || err == nil || err.Error() != "query top takes 1 argument, got 0" {
		t.Errorf("missing arg: %q %v", sql, err)
	}
	if _, notice, _, _, _ := run(t, h, `\ns! top SELECT 1`); notice != "Replaced top" {
		t.Errorf("second save notice %q", notice)
	}
}

func TestCommands(t *testing.T) {
	base := map[string]string{"top": "SELECT * FROM t LIMIT $1", "b": "SELECT 1;\nSELECT 2", "my query": "SELECT 3",
		"long": strings.Repeat("x", 70), "e\x1bvil": "SELECT '\x1b'"}
	for _, c := range []struct {
		line                  string
		out, notice, sql, err string
		saves                 int
	}{
		{line: `\n`, out: "b  SELECT 1;...\ne\\x1bvil  SELECT '\\x1b' (unusable name, rename it in the config file)\nlong  " + strings.Repeat("x", 60) + "...\nmy query  SELECT 3 (unusable name, rename it in the config file)\ntop  SELECT * FROM t LIMIT $1\n"},
		{line: `\ns top SELECT 2`, err: `query top exists, use \ns! top <query> to replace it`},
		{line: `\ns! top SELECT 2 `, notice: "Replaced top", saves: 1},
		{line: `\ns new SELECT 1; SELECT 2;`, notice: "Saved new", saves: 1},
		{line: `\ns q \q`, notice: "Saved q", saves: 1},
		{line: `\ns q DELIMITER //`, notice: "Saved q", saves: 1},
		{line: `\ns bad/name SELECT 1`, err: `invalid name "bad/name": use letters, digits, _ and - (1 to 64 characters)`},
		{line: `\ns x`, err: `usage: \ns <name> <query>`},
		{line: `\ns! `, err: `usage: \ns! <name> <query>`},
		{line: `\ns x -- only a comment`, err: "the query has no statement"},
		{line: `\ns x SELECT 'open`, err: "unterminated string, comment or block"},
		{line: `\ns x SELECT $10`, err: "placeholder $10 is not supported, use $1 to $9"},
		{line: `\nd top`, notice: "Deleted top", saves: 1},
		{line: `\nd nope`, err: "no saved query nope"},
		{line: `\nd`, err: `usage: \nd <name>`},
		{line: `\nd a b`, err: `usage: \nd <name>`},
		{line: `\nd bad.name`, err: `invalid name "bad.name": use letters, digits, _ and - (1 to 64 characters)`},
		{line: `\nd "my query"`, err: `usage: \nd <name>`}, // an unusable key cannot be spelled
		{line: `\n nope`, err: "no saved query nope"},
		{line: `\n top 5 6`, err: "query top takes 1 argument, got 2"},
		{line: `\n top 5; `, sql: "SELECT * FROM t LIMIT 5", notice: "Running saved query top"},
		{line: `\nd top;`, notice: "Deleted top", saves: 1},
		{line: `\nd;`, err: `usage: \nd <name>`},
		{line: `\n top;`, err: "query top takes 1 argument, got 0"},
		{line: `\n top "5;"`, sql: "SELECT * FROM t LIMIT 5;", notice: "Running saved query top"},
		{line: `\n top 5\;`, sql: "SELECT * FROM t LIMIT 5;", notice: "Running saved query top"},
		{line: `\n top '5`, err: "unterminated quote in arguments"},
		{line: `\n top "'a'"`, sql: "SELECT * FROM t LIMIT 'a'", notice: "Running saved query top"},
		{line: `\n top '\c db'`, sql: `SELECT * FROM t LIMIT \c db`, notice: "Running saved query top"},
		{line: `\n b`, sql: "SELECT 1;\nSELECT 2", notice: "Running saved query b"},
	} {
		f := &fakeStore{m: maps.Clone(base)}
		out, notice, sql, ok, err := run(t, New(f, sqllex.Postgres), c.line)
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
		}
		if !ok || out != c.out || notice != c.notice || sql != c.sql || gotErr != c.err || f.saves != c.saves {
			t.Errorf("%s:\n out %q\n notice %q sql %q err %q saves %d", c.line, out, notice, sql, gotErr, f.saves)
		}
	}
	out, _, _, _, _ := run(t, New(&fakeStore{}, sqllex.Postgres), `\n`)
	if out != "No saved queries. Save one with \\ns <name> <query>\n" {
		t.Errorf("empty list %q", out)
	}
}

func TestWholeTextArgument(t *testing.T) {
	h := New(&fakeStore{m: map[string]string{"any": "$1"}}, sqllex.Postgres)
	if _, _, sql, _, err := run(t, h, `\n any '\c db'`); err != nil || sql != `\c db` {
		t.Errorf("%q %v", sql, err) // the runner refuses it with ErrNotSQL (T54)
	}
}

func TestNotHandled(t *testing.T) {
	h := New(&fakeStore{loadErr: errors.New("never loaded")}, sqllex.Postgres)
	for _, line := range []string{`\dt`, `\nx`, `\N`, `\n!`, `select 1`, ``} {
		if _, _, _, ok, err := run(t, h, line); ok || err != nil {
			t.Errorf("%q: %v %v", line, ok, err)
		}
	}
}

func TestNames(t *testing.T) {
	f := &fakeStore{m: map[string]string{"b": "SELECT 2", "a": "SELECT 1", "my query": "SELECT 3"}}
	h := New(f, sqllex.Postgres)
	if got := h.Names(); !slices.Equal(got, []string{"a", "b"}) { // an unusable key is left out
		t.Fatalf("names: %v", got)
	}
	f.m["c"] = "SELECT 4" // an outside edit is not seen until a saved-query command loads
	if got := h.Names(); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("cached: %v", got)
	}
	if _, _, _, _, err := run(t, h, `\nd a`); err != nil {
		t.Fatal(err)
	}
	if got := h.Names(); !slices.Equal(got, []string{"b", "c"}) {
		t.Errorf("after delete: %v", got)
	}
	f = &fakeStore{loadErr: errors.New("bad")}
	h = New(f, sqllex.Postgres)
	h.Names()
	f.loadErr, f.m = nil, map[string]string{"a": "SELECT 1"}
	if got := h.Names(); len(got) != 0 { // a failed load is not retried on every Tab
		t.Errorf("load error: %v", got)
	}
}

// A trailing ; ends every command line but \ns and \ns!, whose text keeps it.
func TestTrailingSemicolon(t *testing.T) {
	f := &fakeStore{m: map[string]string{"a": "SELECT 1"}}
	h := New(f, sqllex.Postgres)
	if out, _, _, ok, err := run(t, h, `\n;`); !ok || err != nil || out != "a  SELECT 1\n" {
		t.Errorf(`\n;: %q %v %v`, out, ok, err)
	}
	if _, _, _, _, err := run(t, h, `\ns b SELECT 2;`); err != nil || f.m["b"] != "SELECT 2;" {
		t.Errorf(`\ns: %q %v`, f.m["b"], err)
	}
	if _, _, _, _, err := run(t, h, `\ns;`); err == nil || err.Error() != `usage: \ns <name> <query>` {
		t.Errorf(`\ns;: %v`, err)
	}
}

func TestStoreErrors(t *testing.T) {
	h := New(&fakeStore{loadErr: errors.New("config file x: bad")}, sqllex.Postgres)
	if _, _, sql, _, err := run(t, h, `\n top 5`); err == nil || sql != "" {
		t.Errorf("load error: %v", err)
	}
	f := &fakeStore{m: map[string]string{}, saveErr: errors.New("config file x: read-only")}
	if _, notice, _, _, err := run(t, New(f, sqllex.Postgres), `\ns a SELECT 1`); err == nil || notice != "" {
		t.Errorf("save error: %v %q", err, notice)
	}
}

func TestBatch(t *testing.T) {
	h := New(&fakeStore{m: map[string]string{"top": "SELECT $1"}}, sqllex.Postgres)
	var w, stderr bytes.Buffer
	quit, sql, ok, err := h.Batch(context.Background(), `\n top 5`, &w, &stderr)
	if quit || sql != "SELECT 5" || !ok || err != nil || w.Len()+stderr.Len() != 0 {
		t.Errorf("run: %q %v %v %q %q", sql, ok, err, w.String(), stderr.String())
	}
	for _, line := range []string{`\n`, `\ns a SELECT 1`, `\ns! a SELECT 1`, `\nd top`} {
		cmd, _, _ := strings.Cut(line, " ")
		if _, _, ok, err := h.Batch(context.Background(), line, &w, &stderr); !ok || err == nil || err.Error() != cmd+" is not available in batch mode" {
			t.Errorf("%s: %v", line, err)
		}
	}
	for _, line := range []string{`\dt`, `\nx`} {
		if _, _, ok, err := h.Batch(context.Background(), line, &w, &stderr); ok || err != nil {
			t.Errorf("%s: %v %v", line, ok, err)
		}
	}
}

func TestHelpLines(t *testing.T) {
	got := strings.Join(HelpLines(), "\n")
	for cmd := range usages {
		if !strings.Contains(got, cmd+" ") {
			t.Errorf("%s missing from help", cmd)
		}
	}
}

// TestImports is the boundary: saved never imports execute, safety or connection directly.
func TestImports(t *testing.T) {
	out, err := exec.Command("go", "list", "-f", "{{.Imports}}", ".").Output()
	if err != nil {
		t.Skip("go list:", err)
	}
	for _, p := range []string{"internal/execute", "internal/safety", "internal/connection"} {
		if strings.Contains(string(out), p) {
			t.Errorf("imports %s", p)
		}
	}
}
