package meta

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
)

// asked records what a command passed to Deps.Objects.
type asked struct {
	kind, schema, pattern string
	plus                  bool
	calls                 int
}

func objectsHandler(driver string, a *asked, l schema.Listing, err error) *Handler {
	return New(Deps{Driver: driver, Cache: &fakeSchema{snap: fixture()},
		Objects: func(_ context.Context, kind, schemaPat, pattern string, plus bool) (schema.Listing, error) {
			*a = asked{kind, schemaPat, pattern, plus, a.calls + 1}
			return l, err
		}})
}

// Each on-demand \dX asks Objects for its kind with the argument as the pattern, and prints the listing.
func TestObjectCommands(t *testing.T) {
	l := schema.Listing{Columns: []string{"Schema", "Name"}, Rows: [][]string{{"public", "s1"}, {"app", "s2"}}}
	for _, c := range []struct{ line, kind string }{
		{`\ds`, "s"}, {`\df`, "f"}, {`\du`, "u"}, {`\dn`, "n"}, {`\di`, "i"}, {`\dp`, "p"},
		{`\dD`, "D"}, {`\dE`, "E"}, {`\dF`, "F"}, {`\dT`, "T"}, {`\dTS`, "TS"}, {`\db`, "b"}, {`\ddp`, "dp"}, {`\dx`, "x"},
	} {
		var a asked
		got, _, ok, err := do(t, objectsHandler("postgres", &a, l, nil), nil, c.line)
		if !ok || err != nil {
			t.Fatalf("%s: handled %v, %v", c.line, ok, err)
		}
		if a.kind != c.kind || a.pattern != "" || a.plus || a.calls != 1 {
			t.Errorf("%s asked %+v", c.line, a)
		}
		if want := "Schema,Name\npublic,s1\napp,s2\n"; got != want {
			t.Errorf("%s printed %q, want %q", c.line, got, want)
		}
	}
}

// Every \dX+ word asks for the plus columns of the same kind; \dp and \ddp have no + word.
func TestObjectPlusCommands(t *testing.T) {
	for _, c := range []struct{ line, kind string }{
		{`\ds+`, "s"}, {`\df+`, "f"}, {`\du+`, "u"}, {`\dn+`, "n"}, {`\di+`, "i"}, {`\dD+`, "D"}, {`\dE+`, "E"},
		{`\dF+`, "F"}, {`\dT+`, "T"}, {`\dTS+`, "TS"}, {`\db+`, "b"}, {`\dx+`, "x"}, {`\dt+`, "t"}, {`\dv+`, "v"}, {`\dm+`, "m"},
	} {
		var a asked
		h := objectsHandler("postgres", &a, schema.Listing{Columns: []string{"Name"}}, nil)
		if _, _, ok, err := do(t, h, nil, c.line+" pa*"); !ok || err != nil || a.kind != c.kind || !a.plus || a.pattern != "pa*" || a.calls != 1 {
			t.Errorf("%s: handled %v, %v, asked %+v", c.line, ok, err, a)
		}
	}
	h := New(Deps{Driver: "postgres"})
	for _, w := range []string{`\dp+`, `\ddp+`} {
		if _, _, ok, err := do(t, h, nil, w); ok || err != nil {
			t.Errorf("%s is a command", w)
		}
	}
}

// \dv and \dm list from the snapshot, like \dt: no Objects call, works on every driver.
func TestViewListsFromSnapshot(t *testing.T) {
	for line, want := range map[string]string{
		`\dv`: "Schema,Name,Type\npublic,v,view\n",
		`\dm`: "Schema,Name,Type\npublic,mv,materialized view\n",
	} {
		var a asked
		h := objectsHandler("postgres", &a, schema.Listing{}, nil)
		if got, _, ok, err := do(t, h, nil, line); !ok || err != nil || got != want || a.calls != 0 {
			t.Errorf("%s: %q, %v (want %q), %d Objects calls", line, got, err, want, a.calls)
		}
	}
}

// The pattern goes through as typed, so schema.Objects escapes it; one pattern at most.
// [schema.]name splits on the dot; PostgreSQL folds unquoted parts to lower case, MySQL does not.
func TestObjectPatternParts(t *testing.T) {
	for _, c := range []struct{ driver, line, schema, name string }{
		{"postgres", `\ds A_B`, "", "a_b"},
		{"postgres", `\ds "A_B"`, "", "A_B"},
		{"postgres", `\ds Public.T*`, "public", "t*"},
		{"postgres", `\ds "Pub".x`, "Pub", "x"},
		{"postgres", `\ds a."b.c"`, "a", "b.c"},
		{"mysql", `\ds A.B`, "A", "B"},
	} {
		var a asked
		h := objectsHandler(c.driver, &a, schema.Listing{Columns: []string{"Name"}}, nil)
		if _, _, _, err := do(t, h, nil, c.line); err != nil || a.schema != c.schema || a.pattern != c.name {
			t.Errorf("%s %s: asked schema %q name %q, %v", c.driver, c.line, a.schema, a.pattern, err)
		}
	}
	var a asked
	h := objectsHandler("postgres", &a, schema.Listing{}, nil)
	if _, _, ok, err := do(t, h, nil, `\ds a.b.c`); !ok || err == nil || a.calls != 0 {
		t.Errorf("three parts: %v, %d calls", err, a.calls)
	}
}

func TestObjectPattern(t *testing.T) {
	var a asked
	h := objectsHandler("postgres", &a, schema.Listing{Columns: []string{"Name"}}, nil)
	for _, pat := range []string{"a_b", "100%", `a\b`, "pa*"} {
		if _, _, _, err := do(t, h, nil, `\ds `+pat); err != nil || a.pattern != pat {
			t.Errorf("pattern %q: asked %q, %v", pat, a.pattern, err)
		}
	}
	if _, _, ok, err := do(t, h, nil, `\ds a b`); !ok || err == nil || !strings.Contains(err.Error(), `\ds [pattern]`) {
		t.Errorf("two patterns: %v", err)
	}
}

// A driver whose catalog has no listings says so; so does a handler with no Objects at all.
func TestObjectsNotAvailable(t *testing.T) {
	var a asked
	for _, drv := range []string{"mysql", "sqlite"} {
		h := objectsHandler(drv, &a, schema.Listing{}, schema.ErrUnsupported)
		_, _, ok, err := do(t, h, nil, `\df`)
		if !ok || err == nil || err.Error() != "not available for driver "+drv {
			t.Errorf("%s: %v", drv, err)
		}
	}
	h := New(Deps{Driver: "duck"})
	if _, _, _, err := do(t, h, nil, `\ds`); err == nil || err.Error() != "not available for driver duck" {
		t.Errorf("nil Objects: %v", err)
	}
	boom := errors.New("boom")
	if _, _, _, err := do(t, objectsHandler("postgres", &a, schema.Listing{}, boom), nil, `\ds`); !errors.Is(err, boom) {
		t.Errorf("a failure is passed through: %v", err)
	}
}

// Every format: a hostile name cannot put a control byte on the terminal.
func TestObjectsEscape(t *testing.T) {
	l := schema.Listing{Columns: []string{"Name"}, Rows: [][]string{{"a\x1b[31mb"}}}
	for _, f := range []output.Format{output.FormatTable, output.FormatFancyGrid, output.FormatVertical, output.FormatCSV, output.FormatJSON} {
		var a asked
		s := &repl.Session{Output: output.Options{Format: f}} // terminal render options
		got, _, _, err := do(t, objectsHandler("postgres", &a, l, nil), s, `\ds`)
		if err != nil || strings.ContainsRune(got, 0x1b) {
			t.Errorf("format %v: %q, %v", f, got, err)
		}
	}
}

// Success 9 and 18: the commands are in the table, so in \? and completion, and run in batch mode.
func TestObjectCommandsInTable(t *testing.T) {
	for _, w := range []string{`\ds`, `\df`, `\du`, `\dn`, `\di`, `\dp`, `\dD`, `\dE`, `\dF`, `\dT`, `\dTS`, `\db`, `\ddp`, `\dx`, `\dv`, `\dm`, `\ds+`, `\df+`, `\du+`, `\dn+`, `\di+`, `\dD+`, `\dE+`, `\dF+`, `\dT+`, `\dTS+`, `\db+`, `\dx+`, `\dt+`, `\dv+`, `\dm+`} {
		e := lookup(w)
		if e == nil || !e.Batch || e.Usage != w+" [pattern]" {
			t.Errorf("%s: %+v", w, e)
		}
	}
}

// byKind is a Deps.Objects with one listing per kind; a kind it does not hold is unsupported.
func byKind(rows map[string][][]string, cols map[string][]string) func(context.Context, string, string, string, bool) (schema.Listing, error) {
	return func(_ context.Context, kind, _, pattern string, _ bool) (schema.Listing, error) {
		if _, ok := cols[kind]; !ok {
			return schema.Listing{}, schema.ErrUnsupported
		}
		l := schema.Listing{Columns: cols[kind]}
		for _, r := range rows[kind] {
			if pattern == "" || r[1] == pattern {
				l.Rows = append(l.Rows, r)
			}
		}
		return l, nil
	}
}

func allKinds() map[string][]string {
	three := []string{"Schema", "Name", "Type"}
	return map[string][]string{"other": three, "s": {"Schema", "Name", "Owner"}, "i": {"Schema", "Name", "Table"}, "f": three, "D": three, "T": three, "F": three, "x": three}
}

// \d with no name adds the kinds outside the snapshot, sorted with the relations; MySQL's \d is unchanged.
func TestDescribeListsEveryKind(t *testing.T) {
	rows := map[string][][]string{"other": {{"public", "a_seq", "sequence"}, {"public", "zz", "domain"}}}
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}, Objects: byKind(rows, allKinds())})
	got, _, _, err := do(t, h, nil, `\d`)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"public,a_seq,sequence\n", "public,zz,domain\n", "public,child,table\n"} {
		if !strings.Contains(got, want) {
			t.Errorf(`\d lacks %q in %q`, want, got)
		}
	}
	if strings.Index(got, "a_seq") > strings.Index(got, "child") {
		t.Errorf(`\d is not sorted by name: %q`, got)
	}
	my := New(Deps{Driver: "mysql", Cache: &fakeSchema{snap: fixture()}, Objects: func(context.Context, string, string, string, bool) (schema.Listing, error) {
		return schema.Listing{}, schema.ErrUnsupported
	}})
	plain, _, _, err := do(t, my, nil, `\d`)
	if err != nil || strings.Contains(plain, "a_seq") || !strings.Contains(plain, "child") {
		t.Errorf(`mysql \d: %q, %v`, plain, err)
	}
}

// \d <name> for a name that is no relation shows it from the kind that has it; none says "object"; MySQL says "relation".
func TestDescribeOtherKinds(t *testing.T) {
	rows := map[string][][]string{"s": {{"public", "a_seq", "me"}}, "i": {{"public", "idx", "child"}}}
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}, Objects: byKind(rows, allKinds())})
	if got, _, _, err := do(t, h, nil, `\d a_seq`); err != nil || got != "Schema,Name,Owner\npublic,a_seq,me\n" {
		t.Errorf(`\d a_seq: %q, %v`, got, err)
	}
	term := &repl.Session{Output: output.Options{Format: output.FormatTable}}
	if got, _, _, err := do(t, h, term, `\d idx`); err != nil || !strings.HasPrefix(got, "Index:\n") || !strings.Contains(got, "child") {
		t.Errorf(`\d idx: %q, %v`, got, err)
	}
	if _, _, _, err := do(t, h, nil, `\d nope`); err == nil || err.Error() != `Did not find any object named "nope".` {
		t.Errorf(`\d nope: %v`, err)
	}
	my := New(Deps{Driver: "mysql", Cache: &fakeSchema{snap: fixture()}})
	if _, _, _, err := do(t, my, nil, `\d nope`); err == nil || err.Error() != `Did not find any relation named "nope".` {
		t.Errorf(`mysql \d nope: %v`, err)
	}
	// a relation still wins over the other kinds
	if got, _, _, err := do(t, h, nil, `\d parent`); err != nil || !strings.Contains(got, "id,integer,not null") {
		t.Errorf(`\d parent: %q, %v`, got, err)
	}
	// two kinds with one name: csv cannot hold both
	both := map[string][][]string{"s": {{"public", "dup", "me"}}, "T": {{"public", "dup", "enum"}}}
	h2 := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}, Objects: byKind(both, allKinds())})
	if _, _, _, err := do(t, h2, nil, `\d dup`); err == nil || !strings.Contains(err.Error(), "matches 2 objects") {
		t.Errorf(`\d dup in csv: %v`, err)
	}
}

// \d+ <name> prints the description, then the DDL of what it described; with no name it lists "all" with the plus columns.
func TestDescribePlus(t *testing.T) {
	var asks []string
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()},
		Objects: byKind(map[string][][]string{"s": {{"public", "a_seq", "me"}}, "all": {{"public", "parent", "table", "me", "8 kB", "d"}}},
			func() map[string][]string {
				m := allKinds()
				m["all"] = []string{"Schema", "Name", "Type", "Owner", "Size", "Description"}
				return m
			}()),
		Definition: func(_ context.Context, schemaName, name string) ([]string, error) {
			asks = append(asks, schemaName+"."+name)
			return []string{"CREATE X " + name + ";\nsecond line\x1b[31m"}, nil
		}})
	term := &repl.Session{Output: output.Options{Format: output.FormatTable}} // terminal render options
	got, _, _, err := do(t, h, term, `\d+ parent`)
	if err != nil || !strings.Contains(got, "\nDDL:\nCREATE X parent;\nsecond line\\x1b[31m\n") || !strings.Contains(got, `Table "public.parent"`) {
		t.Errorf(`\d+ parent: %q, %v`, got, err)
	}
	if got, _, _, err := do(t, h, nil, `\d+ a_seq`); err != nil || got != "ddl\n\"CREATE X a_seq;\nsecond line\x1b[31m\"\n" || asks[len(asks)-1] != "public.a_seq" {
		t.Errorf(`\d+ a_seq in csv: %q, %v, asked %v`, got, err, asks)
	}
	if got, _, _, err := do(t, h, nil, `\d+`); err != nil || !strings.HasPrefix(got, "Schema,Name,Type,Owner,Size,Description\npublic,parent,table,me,8 kB,d\n") {
		t.Errorf(`\d+: %q, %v`, got, err)
	}
	if _, _, _, err := do(t, h, nil, `\d+ pa*`); err == nil || !strings.Contains(err.Error(), `\d+ takes one object; use \d+ with no name to list`) {
		t.Errorf(`\d+ pa*: %v`, err)
	}
	// no source of DDL: the description still prints, with a note
	h.d.Definition = func(context.Context, string, string) ([]string, error) { return nil, nil }
	if got, _, _, err := do(t, h, term, `\d+ parent`); err != nil || !strings.Contains(got, "DDL:\n-- dbcli has no definition for this object\n") {
		t.Errorf("no definition: %q, %v", got, err)
	}
	// a driver without a definition source prints nothing and says so
	h.d.Definition = func(context.Context, string, string) ([]string, error) { return nil, schema.ErrUnsupported }
	if got, _, _, err := do(t, h, term, `\d+ parent`); err == nil || err.Error() != "not available for driver postgres" || got != "" {
		t.Errorf("unsupported: %q, %v", got, err)
	}
	my := New(Deps{Driver: "mysql", Cache: &fakeSchema{snap: fixture()}})
	if _, _, _, err := do(t, my, nil, `\d+ parent`); err == nil || err.Error() != "not available for driver mysql" {
		t.Errorf(`mysql \d+ parent: %v`, err)
	}
}

// \d and \d+ show the search path only on PostgreSQL, for the other kinds as for the relations; \d+ of a name that
// holds two objects prints both definitions; \d keeps the snapshot rows when the other kinds fail.
func TestDescribeScopeAndFallback(t *testing.T) {
	rows := map[string][][]string{"other": {{"public", "a_seq", "sequence"}, {"hidden", "h_seq", "sequence"}},
		"all": {{"public", "a_seq", "sequence", "me", "", ""}, {"hidden", "h_seq", "sequence", "me", "", ""}},
		"s":   {{"public", "dup", "me"}}, "T": {{"public", "dup", "enum"}}}
	cols := allKinds()
	cols["all"] = []string{"Schema", "Name", "Type", "Owner", "Size", "Description"}
	h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}, Objects: byKind(rows, cols),
		Definition: func(_ context.Context, schemaName, name string) ([]string, error) {
			return []string{"DDL of " + name}, nil
		}})
	for _, line := range []string{`\d`, `\d+`} {
		got, _, _, err := do(t, h, nil, line)
		if err != nil || !strings.Contains(got, "a_seq") || strings.Contains(got, "h_seq") {
			t.Errorf("%s: %q, %v", line, got, err)
		}
	}
	if got, _, _, err := do(t, h, nil, `\d+ dup`); err != nil || got != "ddl\nDDL of dup\n" {
		t.Errorf(`\d+ dup in csv (one Definition call per schema.name): %q, %v`, got, err)
	}
	bad := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()}, Objects: func(context.Context, string, string, string, bool) (schema.Listing, error) {
		return schema.Listing{}, errors.New("boom")
	}})
	got, res, _, err := do(t, bad, nil, `\d`)
	if err != nil || !strings.Contains(got, "public,child,table") || !strings.Contains(res.Notice, "not listed: boom") {
		t.Errorf(`\d with a failing other query: %q, %q, %v`, got, res.Notice, err)
	}
}

// \d+ <name> asks for the plus columns of each kind, as \dX+ does, except \dx+ (a member list); \d <name> does not.
func TestDescribePlusAsksPlusColumns(t *testing.T) {
	for _, plus := range []bool{false, true} {
		asked := map[string]bool{}
		h := New(Deps{Driver: "postgres", Cache: &fakeSchema{snap: fixture()},
			Objects: func(_ context.Context, kind, _, _ string, p bool) (schema.Listing, error) {
				asked[kind] = p
				if kind == "f" {
					return schema.Listing{Columns: []string{"Schema", "Name", "Owner"}, Rows: [][]string{{"public", "fn", "me"}}}, nil
				}
				return schema.Listing{Columns: []string{"Schema", "Name"}}, nil
			},
			Definition: func(context.Context, string, string) ([]string, error) { return []string{"CREATE FUNCTION fn"}, nil }})
		line := `\d fn`
		if plus {
			line = `\d+ fn`
		}
		if _, _, _, err := do(t, h, nil, line); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"s", "i", "f", "D", "T", "F"} {
			if asked[k] != plus {
				t.Errorf("%s asked kind %s with plus=%v", line, k, asked[k])
			}
		}
		if asked["x"] {
			t.Errorf("%s asked the extension member list", line)
		}
	}
}
