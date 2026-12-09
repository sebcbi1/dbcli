package completion

import (
	"reflect"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

const (
	pg  = sqllex.Postgres
	my  = sqllex.MySQL
	lit = sqllex.SQLite
)

// at removes the "|" marking the cursor and returns its offset.
func at(t *testing.T, s string) (string, int) {
	t.Helper()
	i := strings.Index(s, "|")
	if i < 0 {
		t.Fatalf("no cursor in %q", s)
	}
	return s[:i] + s[i+1:], i
}

func analyzeAt(t *testing.T, d sqllex.Dialect, s string) analysis {
	t.Helper()
	src, cur := at(t, s)
	_, a, _ := readStmt(src, sqllex.ContextAt(src, cur, sqllex.Env{Dialect: d}), d)
	return a
}

// SPEC-completion.md Success 2: each context kind.
func TestPosition(t *testing.T) {
	for _, tc := range []struct {
		d    sqllex.Dialect
		src  string
		want position
	}{
		{pg, "|", posStart},
		{pg, "sel|", posStart},
		{pg, "select 1;|", posStart},
		{pg, "select 1; select * from |", posRelation},
		{pg, "select * from |", posRelation},
		{pg, "select * from orders |", posKeyword}, // the alias position
		{pg, "select * from orders o, |", posRelation},
		{pg, "select * from orders o, cu|", posRelation},
		{pg, "select * from a left join |", posRelation},
		{pg, "select * from a join b |", posKeyword},
		{pg, "insert into |", posRelation},
		{pg, "insert into orders |", posKeyword},
		{pg, "update |", posRelation},
		{pg, "truncate |", posRelation},
		{pg, "truncate table |", posRelation},
		{pg, "create index i on |", posRelation},
		{pg, "create unique index i on |", posRelation},
		{pg, "select |  from orders", posColumn},
		{pg, "select na| from customers", posColumn},
		{pg, "select a, |", posColumn},
		{pg, "select * from t where |", posColumn},
		{pg, "select * from t where a = 1 and |", posColumn},
		{pg, "select * from t where a = 1 or b = |", posColumn},
		{pg, "select * from t order by |", posColumn},
		{pg, "select a from t group by |", posColumn},
		{pg, "select a from t group by a having |", posColumn},
		{pg, "update t set |", posColumn},
		{pg, "insert into orders (|", posColumn},
		{pg, "insert into s.orders (a, |", posColumn},
		{pg, "delete from t returning |", posColumn},
		{pg, "select * from a join b using (|", posColumn},
		{pg, "select * from a join b on |", posColumn},
		{pg, "select case when |", posColumn},
		{pg, "select count(|", posColumn},
		{pg, "select (a + |", posColumn},
		{pg, "select * from t where id in (|", posStart}, // a subquery may start here
		{pg, "select * from t where exists (|", posStart},
		{pg, "select * from t where id in (1, |", posColumn},
		{pg, "select * from t where id in (select | from c)", posColumn},
		{pg, "select * from (select a from t) d where |", posColumn},
		{pg, "select * from t limit |", posKeyword},
		{pg, "insert into t values (1), |", posKeyword},
		{pg, "select * from t for update |", posKeyword},
		{my, "desc |", posRelation},
		{my, "describe |", posRelation},
		{my, "select * from t order by x desc |", posColumn},
		{pg, "desc |", posKeyword},
		// The walk starts before a qualifier.
		{pg, "select o.| from orders o", posColumn},
		{pg, "select * from public.|", posRelation},
		{pg, "select * from public.orders.|", posRelation},
		{pg, "select * from t where public.orders.|", posColumn},
	} {
		if got := analyzeAt(t, tc.d, tc.src).pos; got != tc.want {
			t.Errorf("%q: position %d, want %d", tc.src, got, tc.want)
		}
	}
}

func TestScope(t *testing.T) {
	n := func(s string) ident { return ident{name: s} }
	q := func(s string) ident { return ident{name: s, quoted: true} }
	for _, tc := range []struct {
		src  string
		want []ref
		ctes []string
	}{
		{"select * from orders o join customers as c on c.id = o.cid|",
			[]ref{{name: n("orders"), alias: "o"}, {name: n("customers"), alias: "c"}}, nil},
		{`select * from public.orders, other."Orders" x |`,
			[]ref{{schema: n("public"), name: n("orders")}, {schema: n("other"), name: q("Orders"), alias: "x"}}, nil},
		{"update t set a = 1|", []ref{{name: n("t")}}, nil},
		{"insert into s.t (a) values (1)|", []ref{{schema: n("s"), name: n("t")}}, nil},
		{"select * from f(1)|", nil, nil},
		{"select * from (select 1) d|", nil, nil},
		{"with x as (select 1 from a) select * from x |", []ref{{name: n("a")}, {name: n("x")}}, []string{"x"}},
		{"select * from orders wh|", []ref{{name: n("orders")}}, nil}, // the prefix is not an alias
		{"select * from orders order by 1|", []ref{{name: n("orders")}}, nil},
		{"select * from t where id in (select a from u)|", []ref{{name: n("t")}, {name: n("u")}}, nil},
		{"select * from user|", nil, nil},
		{"select * from user u |", []ref{{name: n("user"), alias: "u"}}, nil}, // a keyword can name a relation
		{"select * from |", nil, nil},
	} {
		a := analyzeAt(t, pg, tc.src)
		for i := range a.scope { // raw text is checked by the qualified-name rows of TestNames
			a.scope[i].schema.raw, a.scope[i].name.raw, a.scope[i].aliasRaw = "", "", ""
		}
		if !reflect.DeepEqual(a.scope, tc.want) || !reflect.DeepEqual(a.ctes, tc.ctes) {
			t.Errorf("%q: scope %+v ctes %v, want %+v %v", tc.src, a.scope, a.ctes, tc.want, tc.ctes)
		}
	}
}

func complete(t *testing.T, c *Completer, s string) repl.Completion {
	t.Helper()
	src, cur := at(t, s)
	got := c.Complete(src, cur)
	if got.Start < 0 || got.Start > cur || len(got.Items) > maxItems {
		t.Fatalf("%q: start %d, cursor %d, %d items", s, got.Start, cur, len(got.Items))
	}
	return got
}

func texts(items []repl.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Text)
	}
	return out
}

// Success 6 (keyword case), 7 (nil snapshot gives keywords), 9 (Start), and the keyword lists.
func TestKeywords(t *testing.T) {
	nilSnap := func() *schema.Snapshot { return nil }
	for _, tc := range []struct {
		d     sqllex.Dialect
		src   string
		want  []string
		start int
	}{
		{pg, "sel|", []string{"select"}, 0},
		{pg, "SEL|", []string{"SELECT"}, 0},
		{pg, "Sel|", []string{"select"}, 0},
		{pg, "s|", []string{"SAVEPOINT", "SELECT", "SET", "SHOW", "START"}, 0},
		{pg, "select * f|", []string{"false", "fetch", "filter", "first", "for", "from", "full"}, 9},
		{pg, "SELECT * FR|", []string{"FROM"}, 9},
		{pg, "SELECT * from t where a| ORDER BY x", []string{"all", "and", "any", "as", "asc"}, 22}, // the last keyword before the cursor
		{pg, "select 1; s|", []string{"savepoint", "select", "set", "show", "start"}, 10},
		{pg, "select 'é', fr|", []string{"from"}, 13},
		{pg, "select * fr|om t", []string{"from"}, 9}, // only the part before the cursor is matched
		{pg, "select|", nil, 0},                       // a finished word offers nothing
		{pg, "select * from orders wh|", []string{"when", "where"}, 21},
		{pg, "delete from t ret|", []string{"returning"}, 14},
		{lit, "delete from t ret|", []string{"returning"}, 14},
		{my, "delete from t ret|", nil, 14},
		{lit, "prag|", []string{"pragma"}, 0},
		{pg, "prag|", nil, 0},
		{my, "select * from a str|", []string{"straight_join"}, 16},
		{pg, "copy|", nil, 0},
		{pg, "cop|", []string{"copy"}, 0},
		{pg, "select * from |", nil, 14}, // relations need a snapshot
		{pg, "select o.| from orders o", nil, 9},
		{pg, `select * from "Or|`, nil, 14},
	} {
		for _, snap := range []func() *schema.Snapshot{nil, nilSnap} {
			c := New(Options{Dialect: tc.d, Snapshot: snap})
			got := complete(t, c, tc.src)
			if !reflect.DeepEqual(texts(got.Items), tc.want) || got.Start != tc.start {
				t.Errorf("%q: %v at %d, want %v at %d", tc.src, texts(got.Items), got.Start, tc.want, tc.start)
			}
		}
	}
	got := complete(t, New(Options{}), "|")
	if len(got.Items) == 0 || got.Items[0].Detail != "keyword" || !strings.Contains(strings.Join(texts(got.Items), " "), "SELECT") {
		t.Errorf("empty buffer: %v", got.Items)
	}
}

// Success 4: no items inside a string or comment, in each dialect's own syntax.
func TestStringsAndComments(t *testing.T) {
	for _, tc := range []struct {
		d   sqllex.Dialect
		src string
	}{
		{pg, "select 'or|der'"},
		{pg, "select $$or|$$"},
		{pg, "select 'abc|"},
		{pg, "select 1 -- or|"},
		{pg, "select /* or| */ 1"},
		{my, `select "or|" `},
		{my, "select 1 # or|"},
		{lit, "select 'x', 'or|"},
	} {
		c := New(Options{Dialect: tc.d})
		src, cur := at(t, tc.src)
		if got := c.Complete(src, cur); got.Items != nil || got.Start != cur {
			t.Errorf("%q: %+v", tc.src, got)
		}
	}
}

// Success 9: the cursor is clamped onto a rune boundary.
func TestClamp(t *testing.T) {
	c := New(Options{Dialect: pg})
	for _, tc := range []struct {
		src    string
		cursor int
		start  int
	}{
		{"sel", 99, 0},
		{"sel", -3, 0},
		{"select é", 8, 7},   // inside é: back to its first byte
		{"select 😀", 9, 7},   // inside a 4-byte rune
		{"select 😀", 11, 11}, // the end
	} {
		got := c.Complete(tc.src, tc.cursor)
		if got.Start != tc.start {
			t.Errorf("%q at %d: start %d, want %d", tc.src, tc.cursor, got.Start, tc.start)
		}
	}
}

func TestBackslash(t *testing.T) {
	c := New(Options{Dialect: pg, Meta: []MetaCommand{
		{`\x`, ArgNone}, {`\dt`, ArgRelation}, {`\d`, ArgRelation}, {`\c`, ArgDatabase},
	}})
	for _, tc := range []struct {
		src   string
		want  []string
		start int
	}{
		{`\|`, []string{`\c`, `\d`, `\dt`, `\x`}, 0},
		{`\d|`, []string{`\d`, `\dt`}, 0},
		{`\dt|`, nil, 0},
		{`\D|`, nil, 0},
		{`\nope|`, nil, 0},
		{"select 1; \\d|", []string{`\d`, `\dt`}, 10},
		{`\d |`, nil, 3},
		{`\d ord|`, nil, 3},
		{`\d public.|`, nil, 10}, // T47b: relations of public
		{`\c |`, nil, 3},
		{`\x |`, nil, 3},
	} {
		got := complete(t, c, tc.src)
		if !reflect.DeepEqual(texts(got.Items), tc.want) || got.Start != tc.start {
			t.Errorf("%q: %v at %d, want %v at %d", tc.src, texts(got.Items), got.Start, tc.want, tc.start)
		}
		for _, it := range got.Items {
			if it.Detail != "command" {
				t.Errorf("%q: detail %q", tc.src, it.Detail)
			}
		}
	}
}

func TestBackslashSaved(t *testing.T) {
	calls := 0
	names := []string{"Top", "top", "top-ten", "users"}
	c := New(Options{Dialect: pg, Meta: []MetaCommand{{`\n`, ArgSaved}, {`\ns`, ArgFree}, {`\nd`, ArgSaved}},
		Saved: func() []string { calls++; return names }})
	for _, tc := range []struct {
		src   string
		want  []string
		start int
	}{
		{`\n |`, []string{"Top", "top", "top-ten", "users"}, 3},
		{`\n  to|`, []string{"top", "top-ten"}, 4}, // case-sensitive, like the names
		{`\nd top-ten|`, nil, 4},                   // a finished name offers nothing
		{`\n top |`, nil, 7},                       // arguments are values
		{`\ns |`, nil, 4},                          // a new name
		{`\n|`, []string{`\n`, `\nd`, `\ns`}, 0},
	} {
		got := complete(t, c, tc.src)
		if !reflect.DeepEqual(texts(got.Items), tc.want) || got.Start != tc.start {
			t.Errorf("%q: %v at %d, want %v at %d", tc.src, texts(got.Items), got.Start, tc.want, tc.start)
		}
	}
	if calls != 3 {
		t.Errorf("Saved called %d times, want 3 (name positions only)", calls)
	}
	if got := New(Options{Meta: []MetaCommand{{`\n`, ArgSaved}}}).Complete(`\n t`, 4); got.Items != nil {
		t.Errorf("nil Saved: %v", got.Items)
	}
}
