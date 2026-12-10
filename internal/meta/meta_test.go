package meta

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fakeSchema is a Cache stand-in: Refresh swaps in next (when set) after hook.
type fakeSchema struct {
	mu    sync.Mutex
	snap  *schema.Snapshot
	next  *schema.Snapshot
	hook  func(ctx context.Context) error
	calls int
}

func (f *fakeSchema) Snapshot() *schema.Snapshot {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.snap
}

func (f *fakeSchema) Refresh(ctx context.Context) error {
	f.mu.Lock()
	f.calls++
	hook := f.hook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next != nil {
		f.snap = f.next
	}
	return nil
}

// fixture is SPEC-schema.md's parent, child and view v, plus other.t outside the search path.
func fixture() *schema.Snapshot {
	return schema.NewSnapshot([]string{"public"}, []*schema.Relation{
		{Schema: "public", Name: "parent", Kind: schema.Table,
			Columns: []schema.Column{{Name: "id", Type: "integer", PrimaryKey: true}, {Name: "name", Type: "text", Nullable: true, Default: "''"}},
			Indexes: []schema.Index{{Name: "parent_pkey", Columns: []string{"id"}, Unique: true, Primary: true}}},
		{Schema: "public", Name: "child", Kind: schema.Table,
			Columns: []schema.Column{{Name: "id", Type: "integer", PrimaryKey: true}, {Name: "parent_id", Type: "integer", Nullable: true}, {Name: `my "col"`, Type: "text", Nullable: true}},
			Indexes: []schema.Index{
				{Name: "child_pkey", Columns: []string{"id"}, Unique: true, Primary: true},
				{Name: "child_parent_id_id_key", Columns: []string{"parent_id", "id"}, Unique: true},
				{Name: "child_name_idx", Columns: []string{"id"}}},
			ForeignKeys: []schema.ForeignKey{{Name: "child_parent_fk", Columns: []string{"parent_id"}, RefSchema: "public", RefTable: "parent", RefColumns: []string{"id"}}}},
		{Schema: "public", Name: "v", Kind: schema.View, Columns: []schema.Column{{Name: "id", Type: "integer", Nullable: true}}},
		{Schema: "public", Name: "mv", Kind: schema.MaterializedView, Columns: []schema.Column{{Name: "id", Type: "integer", Nullable: true}}},
		{Schema: "other", Name: "t", Kind: schema.Table, Columns: []schema.Column{{Name: "x", Type: "integer"}}},
		{Schema: "other", Name: "ft", Kind: schema.ForeignTable, Columns: []schema.Column{{Name: "x", Type: "integer"}}},
	})
}

func plain(f output.Format) output.Options { return output.Options{Format: f, Footer: true} }

// do runs one line through Run with a plain csv session and returns what was written.
func do(t *testing.T, h *Handler, s *repl.Session, line string) (string, repl.MetaResult, bool, error) {
	t.Helper()
	if s == nil {
		s = &repl.Session{Output: plain(output.FormatCSV), OutFile: "x"} // OutFile: plain render options
	}
	var b bytes.Buffer
	res, ok, err := h.Run(context.Background(), line, s, &b)
	return b.String(), res, ok, err
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		line, word string
		args       []string
		err        bool
	}{
		{`\dt`, `\dt`, nil, false},
		{`\dt;`, `\dt`, nil, false},
		{`\dt ;`, `\dt`, nil, false},
		{"  \\dt  pa*  ", `\dt`, []string{"pa*"}, false},
		{`\c "my db" bob`, `\c`, []string{"my db", "bob"}, false},
		{`\c 'a''b'`, `\c`, []string{"a'b"}, false},
		{`\c "a""b"`, `\c`, []string{`a"b`}, false},
		{"\\c `a``b`", `\c`, []string{"a`b"}, false},
		{`\c "x`, `\c`, nil, true},
		{`\o C:\out\f.txt`, `\o`, []string{`C:\out\f.txt`}, false},
		{"\\d\ta.b", `\d`, []string{"a.b"}, false},
	} {
		word, rest := commandWord(cleanLine(c.line))
		args, err := splitArgs(rest)
		var texts []string
		for _, a := range args {
			texts = append(texts, a.Text)
		}
		if word != c.word || (err != nil) != c.err || !slices.Equal(texts, c.args) {
			t.Errorf("%q: word %q args %q err %v", c.line, word, texts, err)
		}
	}
	for _, c := range []struct {
		raw  string
		want []part
	}{
		{"a.b", []part{{"a", false}, {"b", false}}},
		{`"a.b"`, []part{{"a.b", true}}},
		{`a."b.c"`, []part{{"a", false}, {"b.c", true}}},
		{`"a""b"`, []part{{`a"b`, true}}},
		{`""`, []part{{"", true}}},
	} {
		if got, err := parseName(c.raw); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("parseName(%q) = %v, %v", c.raw, got, err)
		}
	}
	for _, raw := range []string{"a.b.c", "a.", ".b", ""} {
		if _, err := parseName(raw); err == nil {
			t.Errorf("parseName(%q): no error", raw)
		}
	}
}

func TestDispatch(t *testing.T) {
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}})
	for _, line := range []string{`\foo "x`, `\DT`, `\dZ`, `\dZ+`, `\d"x"`, `\X`, `\`, `\n`, `\ns x`, `\ns! x`, `\nd x`, `select 1`} {
		if _, _, ok, err := do(t, h, nil, line); ok || err != nil {
			t.Errorf("%q: handled %v err %v", line, ok, err)
		}
	}
	for _, e := range commands {
		_, _, ok, err := do(t, h, nil, e.Name+" a b c")
		if !ok || err == nil || !strings.Contains(err.Error(), "usage: "+e.Usage) {
			t.Errorf("%s with too many args: handled %v err %v", e.Name, ok, err)
		}
	}
	if _, _, ok, err := do(t, h, nil, `\d "x`); !ok || err == nil || err.Error() != `\d: unterminated quote. usage: \d [name|pattern]` {
		t.Errorf("unterminated: %v %v", ok, err)
	}
	long := strings.Repeat("é", 100)
	if _, _, _, err := do(t, h, nil, `\d `+long); err == nil || strings.Count(err.Error(), "é") != 40 {
		t.Errorf("long arg not cut at 40: %v", err)
	}
	// A nil cache: every schema command says so and nothing panics.
	nilH := New(Deps{Driver: "duck"})
	for _, line := range []string{`\dt`, `\d`, `\d t`, `\refresh`} {
		if _, _, ok, err := do(t, nilH, nil, line); !ok || err == nil || err.Error() != "schema introspection is not available for driver duck" {
			t.Errorf("%s with nil cache: %v", line, err)
		}
	}
	unsup := New(Deps{Driver: "duck", Cache: &fakeSchema{hook: func(context.Context) error { return schema.ErrUnsupported }}})
	for _, line := range []string{`\dt`, `\refresh`} {
		if _, _, _, err := do(t, unsup, nil, line); err == nil || !strings.Contains(err.Error(), "not available for driver duck") {
			t.Errorf("%s unsupported: %v", line, err)
		}
	}
}

func TestCommandsCopy(t *testing.T) {
	cs := Commands()
	if len(cs) != len(commands) || cs[0].Arg != ArgRelation {
		t.Fatalf("Commands() = %+v", cs)
	}
	cs[0].Name = "changed"
	if commands[0].Name == "changed" {
		t.Error("Commands() shares the table")
	}
}

// names lists the Name column of a csv list without its header.
func names(out string) []string {
	lines := strings.Split(strings.TrimSpace(out), "\n")[1:]
	for i, l := range lines {
		f := strings.Split(l, ",")
		lines[i] = f[0] + "." + f[1]
	}
	return lines
}

func TestLists(t *testing.T) {
	for _, c := range []struct {
		driver, line string
		want         []string
	}{
		{"postgres", `\dt`, []string{"public.child", "public.parent"}},
		{"postgres", `\d`, []string{"public.child", "public.mv", "public.parent", "public.v"}},
		{"postgres", `\dt *.*`, []string{"other.t", "public.child", "public.parent"}},
		{"postgres", `\dt other.*`, []string{"other.t"}},
		{"postgres", `\dt pa*`, []string{"public.parent"}},
		{"postgres", `\dt ?hild`, []string{"public.child"}},
		{"postgres", `\dt PA*`, []string{"public.parent"}},
		{"postgres", `\dt "PA*"`, nil},
		{"mysql", `\dt`, []string{"other.t", "public.child", "public.parent"}},
		{"mysql", `\dt PA*`, []string{"public.parent"}},
		{"mysql", `\dt "PA*"`, nil},
		{"sqlite", `\dt c*`, []string{"public.child"}},
	} {
		h := New(Deps{Driver: c.driver, Cache: &fakeSchema{snap: fixture()}})
		out, _, ok, err := do(t, h, nil, c.line)
		if !ok || err != nil {
			t.Fatalf("%s %s: %v", c.driver, c.line, err)
		}
		if got := names(out); !slices.Equal(got, c.want) {
			t.Errorf("%s %s = %v, want %v", c.driver, c.line, got, c.want)
		}
	}
	// MySQL with no database selected.
	h := New(Deps{Driver: "mysql", Cache: &fakeSchema{snap: schema.NewSnapshot(nil, nil)}})
	out, res, _, err := do(t, h, nil, `\dt`)
	if err != nil || out != "Schema,Name,Type\n" || res.Notice != `no database selected; use \c <database>` {
		t.Errorf("mysql no db: %q %q %v", out, res.Notice, err)
	}
	for _, line := range []string{`\dt a.b.c`, `\d a.b.c`} {
		f := &fakeSchema{snap: fixture()}
		h := New(Deps{Driver: "mysql", Cache: f})
		if _, _, _, err := do(t, h, nil, line); err == nil || !strings.Contains(err.Error(), "usage: "+lookup(strings.Fields(line)[0]).Usage) || f.calls != 0 {
			t.Errorf("%s: %v, %d refreshes", line, err, f.calls)
		}
	}
	// An empty match is still a valid document.
	h = New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}})
	if out, _, _, err := do(t, h, &repl.Session{Output: plain(output.FormatJSON), OutFile: "x"}, `\dt none*`); err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("empty json: %q %v", out, err)
	}
}

func TestResolve(t *testing.T) {
	snap := schema.NewSnapshot([]string{"main"}, []*schema.Relation{
		{Schema: "main", Name: "Users"}, {Schema: "main", Name: "TT"}, {Schema: "main", Name: "Tt"}, {Schema: "aux", Name: "users"},
	})
	pg, my, ora := dialectOf("postgres"), dialectOf("sqlite"), dialectOf("oracle")
	for _, c := range []struct {
		d    dialect
		raw  string
		want string // schema.name, or the error
	}{
		{my, "Users", "main.Users"},
		{my, "users", "main.Users"},
		{my, `"users"`, `Did not find any relation named ""users"".`},
		{my, "aux.USERS", "aux.users"},
		{my, "tt", `"tt" is ambiguous: TT, Tt`},
		{my, "main.tt", `"main.tt" is ambiguous: main.TT, main.Tt`},
		{my, "TT", "main.TT"},
		{pg, "Users", `Did not find any relation named "Users".`},
		{pg, `"Users"`, "main.Users"},
		{pg, "a.b.c", "a name has at most two parts, schema.name"},
		{ora, "tt", "main.TT"}, // Oracle folds unquoted names to upper case
		{ora, `"Tt"`, "main.Tt"},
		{ora, "users", `Did not find any relation named "users".`},
	} {
		parts, err := parseName(c.raw)
		var r *schema.Relation
		if err == nil {
			r, err = c.d.resolve(snap, c.raw, parts)
		}
		got := ""
		if err != nil {
			got = err.Error()
		} else {
			got = r.Schema + "." + r.Name
		}
		if got != c.want {
			t.Errorf("resolve(%q) = %s, want %s", c.raw, got, c.want)
		}
	}
}

func TestDescribeGolden(t *testing.T) {
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}})
	formats := map[string]output.Format{"table": output.FormatTable, "fancy_grid": output.FormatFancyGrid, "vertical": output.FormatVertical, "csv": output.FormatCSV, "json": output.FormatJSON}
	for _, rel := range []string{"child", "parent", "v", "mv"} {
		for name, f := range formats {
			if (rel == "v" || rel == "mv") && name != "table" {
				continue
			}
			var b bytes.Buffer
			_, _, ok, err := h.Batch(config.Settings{}, plain(f), &b)(context.Background(), `\d `+rel, &b)
			if !ok || err != nil {
				t.Fatalf("\\d %s %s: %v", rel, name, err)
			}
			golden(t, filepath.Join("testdata", "describe_"+rel+"_"+name+".golden"), b.String())
		}
	}
	if _, _, _, err := do(t, h, nil, `\d nope`); err == nil || err.Error() != `Did not find any relation named "nope".` {
		t.Errorf("missing: %v", err)
	}
}

// \d with * or ? describes every match, psql style.
func TestDescribePattern(t *testing.T) {
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}})
	run := func(f output.Format, line string) (string, error) {
		var b bytes.Buffer
		_, _, _, err := h.Batch(config.Settings{}, plain(f), &b)(context.Background(), line, &b)
		return b.String(), err
	}
	one := func(f output.Format, line string) string {
		out, err := run(f, line)
		if err != nil {
			t.Fatalf("%s: %v", line, err)
		}
		return out
	}
	for _, c := range []struct {
		f    output.Format
		line string
		want string
	}{
		{output.FormatTable, `\d ?arent`, one(output.FormatTable, `\d parent`)},
		{output.FormatTable, `\d other.*`, one(output.FormatTable, `\d other.ft`) + "\n" + one(output.FormatTable, `\d other.t`)},
		{output.FormatTable, `\d *`, ""}, // search path only: public, four relations
		{output.FormatCSV, `\d p*`, one(output.FormatCSV, `\d parent`)},
	} {
		got, err := run(c.f, c.line)
		if err != nil || (c.want != "" && got != c.want) {
			t.Errorf("%s: %v\n%s\nwant:\n%s", c.line, err, got, c.want)
		}
		if c.line == `\d *` && strings.Count(got, `"public.`) != 4 {
			t.Errorf(`\d *: %d relations`, strings.Count(got, `"public.`))
		}
	}
	for line, want := range map[string]string{
		`\d zz*`: `Did not find any relation named "zz*".`,
		`\d *`:   `"*" matches 4 relations; csv and json output describe one, name a single relation`,
	} {
		if _, err := run(output.FormatCSV, line); err == nil || err.Error() != want {
			t.Errorf("%s: %v", line, err)
		}
	}
}

func golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("%s differs:\n%s\nwant:\n%s", path, got, want)
	}
}

func TestFreshness(t *testing.T) {
	old := fixture()
	block := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	fail := func(context.Context) error { return errors.New("boom") }
	for _, c := range []struct {
		name   string
		snap   *schema.Snapshot
		hook   func(context.Context) error
		inTxn  bool
		line   string
		notice string // prefix
		err    string
		calls  int
	}{
		{"fresh", nil, nil, false, `\dt`, "", "", 1},
		{"timeout stale", old, block, false, `\d`, "schema may be stale (loaded ", "", 1},
		{"timeout nil", nil, block, false, `\dt`, "", "schema is still loading, try again", 1},
		{"fail stale", old, fail, false, `\d child`, "schema may be stale (loaded ", "", 1},
		{"fail nil", nil, fail, false, `\dt`, "", "schema not available: boom", 1},
		{"txn", old, nil, true, `\dt`, txnNotice, "", 0},
		{"txn nil", nil, nil, true, `\d`, "", "schema not loaded yet", 0},
		{"refresh txn", old, nil, true, `\refresh`, txnNotice, "", 0},
		{"refresh ok", old, nil, false, `\refresh`, "Schema refreshed: 4 tables, 2 views.", "", 1},
		{"refresh fail", old, fail, false, `\refresh`, "", "boom", 1},
	} {
		f := &fakeSchema{snap: c.snap, next: fixture(), hook: c.hook}
		h := New(Deps{Driver: "postgres", Cache: f})
		h.bound, h.reBound = 20*time.Millisecond, 20*time.Millisecond
		_, res, _, err := do(t, h, &repl.Session{Output: plain(output.FormatCSV), OutFile: "x", InTxn: c.inTxn}, c.line)
		if gotErr := fmtErr(err); gotErr != c.err || !strings.HasPrefix(res.Notice, c.notice) || (c.notice == "" && res.Notice != "") || f.calls != c.calls {
			t.Errorf("%s: notice %q err %q calls %d", c.name, res.Notice, gotErr, f.calls)
		}
	}
	// The stale notice names the cause.
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: old, hook: block}})
	h.bound = 20 * time.Millisecond
	if _, res, _, _ := do(t, h, nil, `\dt`); !strings.HasSuffix(res.Notice, "): refresh took longer than 0.02 s") {
		t.Errorf("timeout notice %q", res.Notice)
	}
	// Ctrl+C: the parent ctx ends the wait at once.
	ctx, cancel := context.WithCancel(context.Background())
	h = New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: old, hook: block}})
	time.AfterFunc(10*time.Millisecond, cancel)
	start := time.Now()
	_, _, err := h.Run(ctx, `\dt`, &repl.Session{}, &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Errorf("cancel: %v after %v", err, time.Since(start))
	}
}

func fmtErr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestEscaping(t *testing.T) {
	evil := "a\x1b[31mb"
	snap := schema.NewSnapshot([]string{"main"}, []*schema.Relation{
		{Schema: "main", Name: evil, Kind: schema.Table, Columns: []schema.Column{{Name: evil, Type: "text"}}},
		{Schema: "main", Name: "AB\x1b", Kind: schema.Table}, {Schema: "main", Name: "Ab\x1b", Kind: schema.Table},
	})
	h := New(Deps{Driver: "sqlite", Cache: &fakeSchema{snap: snap}})
	for _, f := range []output.Format{output.FormatTable, output.FormatFancyGrid, output.FormatVertical, output.FormatCSV, output.FormatJSON} {
		for _, line := range []string{`\dt`, `\d "` + evil + `"`} {
			s := &repl.Session{Output: output.Options{Format: f}} // terminal render options
			out, _, _, err := do(t, h, s, line)
			if err != nil || strings.ContainsRune(out, 0x1b) {
				t.Errorf("format %d %q: %q %v", f, line, out, err)
			}
		}
	}
	for _, line := range []string{"\\d \"no\x1bpe\"", "\\d ab\x1b"} {
		if _, _, _, err := do(t, h, nil, line); err == nil || strings.ContainsRune(err.Error(), 0x1b) {
			t.Errorf("%q: %v", line, err)
		}
	}
}

func TestBatch(t *testing.T) {
	f := &fakeSchema{snap: fixture(), hook: func(context.Context) error { return errors.New("boom") }}
	h := New(Deps{Driver: "postgres", Cache: f})
	var w, stderr bytes.Buffer
	run := h.Batch(config.Settings{}, plain(output.FormatCSV), &stderr)
	quit, sql, ok, err := run(context.Background(), `\dt`, &w)
	if quit || sql != "" || !ok || err != nil || !strings.Contains(w.String(), "public,child,table") {
		t.Errorf("\\dt: %v %q %v %v %q", quit, sql, ok, err, w.String())
	}
	if !strings.HasPrefix(stderr.String(), "schema may be stale") || strings.Contains(w.String(), "stale") {
		t.Errorf("notice went to %q / %q", stderr.String(), w.String())
	}
	if _, _, ok, err := run(context.Background(), `\refresh`, &w); !ok || fmtErr(err) != `\refresh is not available in batch mode` {
		t.Errorf("\\refresh: %v %v", ok, err)
	}
	if _, _, ok, err := run(context.Background(), `\foo`, &w); ok || err != nil {
		t.Errorf("\\foo: %v %v", ok, err)
	}
}
