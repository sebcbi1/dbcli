package completion

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

func cols(names ...string) []schema.Column {
	var cs []schema.Column
	for i, n := range names {
		cs = append(cs, schema.Column{Name: n, Type: "integer", PrimaryKey: i == 0})
	}
	return cs
}

// fixture: search path sch0; sch0 holds orders, customers, a keyword-named table, a mixed-case one;
// "sales" (outside the path) holds its own orders and leads.
func fixture(sch0 string) *schema.Snapshot {
	return schema.NewSnapshot([]string{sch0}, []*schema.Relation{
		{Schema: sch0, Name: "orders", Columns: cols("id", "customer_id", "total", "createdAt")},
		{Schema: sch0, Name: "customers", Columns: cols("id", "name", "Email")},
		{Schema: sch0, Name: "order", Columns: cols("x")},
		{Schema: sch0, Name: "Users", Kind: schema.View, Columns: cols("uid")},
		{Schema: "sales", Name: "orders", Columns: cols("id", "amount")},
		{Schema: "sales", Name: "leads", Columns: cols("lead_id")},
	})
}

func completer(d sqllex.Dialect, snap *schema.Snapshot) *Completer {
	return New(Options{Dialect: d, Snapshot: func() *schema.Snapshot { return snap },
		Meta: []MetaCommand{{Name: `\d`, Arg: ArgRelation}, {Name: `\c`, Arg: ArgDatabase}}})
}

func details(items []repl.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.Text+"|"+it.Detail)
	}
	return out
}

// Success 2 end to end, 3, 5: the right names in each context, per dialect.
func TestNames(t *testing.T) {
	pg, my, lite := completer(sqllex.Postgres, fixture("public")), completer(sqllex.MySQL, fixture("shop")), completer(sqllex.SQLite, fixture("main"))
	for _, tc := range []struct {
		c    *Completer
		in   string
		want []string // exact Text list
	}{
		// relation position: visible relations, schemas outside the path (PostgreSQL only), CTEs
		{pg, "select * from |", []string{"customers", `"order"`, "orders", `"Users"`, "sales"}},
		{pg, "select * from or|", []string{`"order"`, "orders"}},
		{my, "select * from |", []string{"customers", "`order`", "orders", "Users"}},
		{lite, "select * from u|", []string{`Users`}},
		{pg, "with recent as (select 1) select * from rec|", []string{"recent"}},
		{pg, "insert into cu|", []string{"customers"}},
		{pg, "update o|", []string{`"order"`, "orders"}},
		{pg, "select * from orders join cu|", []string{"customers"}},
		// schema. and schema.t.
		{pg, "select * from sales.|", []string{"leads", "orders"}},
		{pg, "select sales.leads.|", []string{"lead_id"}},
		{my, "select * from shop.u|", []string{"Users"}},
		{my, "select * from SHOP.u|", []string{"Users"}},
		// columns of the scope, then hints, then keywords
		{pg, "select tot| from orders", []string{"total"}},
		{pg, "select * from orders where cust|", []string{"customer_id"}},
		{pg, "select * from orders o where o.|", []string{`"createdAt"`, "customer_id", "id", "total"}},
		{pg, "select o.t| from orders o", []string{"total"}},
		{pg, "select c.| from orders o join customers c on o.customer_id = c.id", []string{`"Email"`, "id", "name"}},
		{pg, "select orders.cr| from orders", []string{`"createdAt"`}},
		{pg, "select orders.| ", []string{`"createdAt"`, "customer_id", "id", "total"}}, // not yet in scope: Lookup
		{pg, `select "Users".| from "Users"`, []string{"uid"}},
		{pg, "select users.| from users", nil}, // folds to users: no such relation
		{my, "select users.| from users", []string{"uid"}},
		{pg, "with r as (select 1) select r.| from r", nil},
		{pg, "select * from orders where o.| ", nil}, // o is neither alias, relation nor schema
		// Success 3: shared names qualified, never bare
		{pg, "select i| from orders o join customers c on true", []string{"c.id", "o.id", "ilike", "in", "inner", "intersect", "into", "is", "customer_id"}},
		{pg, "select i| from orders join customers on true", []string{"customers.id", "orders.id", "ilike", "in", "inner", "intersect", "into", "is", "customer_id"}},
		{pg, "select ida| from Orders O join Customers C on true", nil},
		{pg, "select C.na|, i from Orders O join Customers C on true", []string{"name"}},
		{pg, "select * from Orders O join Customers C on O.customer_id = i|", []string{"C.id", "O.id", "ilike", "in", "inner", "intersect", "into", "is", "customer_id"}},
		{pg, `select * from Orders O join "Customers" on O.customer_id = "Customers".|`, nil}, // quoted: no such relation
		// every listed clause
		{pg, "insert into orders (tot|", []string{"total"}},
		{pg, "update orders set tot|", []string{"total"}},
		{pg, "select * from orders o join customers c on c.|", []string{`"Email"`, "id", "name"}},
		{pg, "select * from orders order by tot|", []string{"total"}},
		{pg, "select * from orders group by tot|", []string{"total"}},
		{pg, "select * from orders having tot|", []string{"total"}},
		{pg, "delete from orders returning tot|", []string{"total"}},
		// segment and substring tiers
		{pg, "select at| from orders", []string{`"createdAt"`, "collate", "lateral", "natural"}},
		{pg, "select id| from orders", []string{"id", "customer_id"}},       // the word itself stays when others match,
		{pg, "select ot| from orders", []string{"total", "not", "nothing"}}, // segment, then substring,
		// Success 5: a quote already typed
		{pg, `select * from "Us|`, []string{`"Users"`, `"customers"`}},
		{pg, `select * from "or|`, []string{`"order"`, `"orders"`}},
		{lite, "select * from `us|", []string{"`Users`", "`customers`"}},
		{my, "select * from `or|", []string{"`order`", "`orders`"}},
		// backslash relation argument
		{pg, `\d cu|`, []string{"customers"}},
		{pg, `\d sales.l|`, []string{"leads"}},
		{pg, `\c sa|`, nil},
	} {
		if got := texts(complete(t, tc.c, tc.in).Items); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStartAndClosingQuote(t *testing.T) {
	pg := completer(sqllex.Postgres, fixture("public"))
	src := `select * from "Us"`
	got := pg.Complete(src, len(src)-1)
	if got.Start != len(`select * from `) || !slices.Equal(texts(got.Items), []string{`"Users`, `"customers`}) {
		t.Errorf("closing quote at the cursor: %+v", got)
	}
	got = complete(t, pg, `\d sales.l|`)
	if got.Start != len(`\d sales.`) {
		t.Errorf(`\d sales.: start %d`, got.Start)
	}
}

func TestDetails(t *testing.T) {
	pg := completer(sqllex.Postgres, fixture("public"))
	for in, want := range map[string][]string{
		"select * from u|":                           {`"Users"|view`},
		"select * from sa|":                          {"sales|schema"},
		"select nam| from customers":                 {"name|integer"},
		"select c.i| from customers c":               {"id|integer pk"},
		"select na| from customers c join orders o":  {"name|customers integer", "natural|keyword"},
		"select c| from orders o join customers cus": {`"createdAt"|orders integer`, "customer_id|orders integer", "cus|alias of customers", "case|keyword", "cast|keyword", "collate|keyword", "conflict|keyword", "cross|keyword"},
		"select or| from orders":                     {"orders|table", "or|keyword", "order|keyword", "for|keyword"},
	} {
		if got := details(complete(t, pg, in).Items); !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Success 10: at most 50 items, best tier first, no duplicate Text.
func TestRanking(t *testing.T) {
	var rels []*schema.Relation
	for i := range 120 {
		rels = append(rels, &schema.Relation{Schema: "public", Name: fmt.Sprintf("t%03d", i)})
	}
	rels = append(rels, &schema.Relation{Schema: "public", Name: "big_t9"}, &schema.Relation{Schema: "public", Name: "xt9x"})
	c := completer(sqllex.Postgres, schema.NewSnapshot([]string{"public"}, rels))
	got := texts(complete(t, c, "select * from |").Items)
	if len(got) != maxItems || got[0] != "big_t9" || !slices.IsSorted(got) {
		t.Errorf("empty prefix: %d items %q", len(got), got)
	}
	got = texts(complete(t, c, "select * from t9|").Items)
	if want := []string{"big_t9", "xt9x"}; !slices.Equal(got, want) {
		t.Errorf("tiers: got %q, want %q", got, want)
	}
	got = texts(complete(t, c, "select * from t0|").Items)
	if len(got) != maxItems || len(slices.Compact(slices.Clone(got))) != len(got) {
		t.Errorf("t0: %d items", len(got))
	}
}

func TestQuoteIdent(t *testing.T) {
	for _, tc := range []struct {
		d          sqllex.Dialect
		name, want string
	}{
		{sqllex.Postgres, "orders", "orders"},
		{sqllex.Postgres, "Orders", `"Orders"`},
		{sqllex.Postgres, "select", `"select"`},
		{sqllex.Postgres, `a"b`, `"a""b"`},
		{sqllex.Postgres, "é", `"é"`},
		{sqllex.MySQL, "Orders", "Orders"},
		{sqllex.MySQL, "a`b", "`a``b`"},
		{sqllex.MySQL, "1st", "`1st`"},
		{sqllex.SQLite, "my table", `"my table"`},
	} {
		if got := quoteIdent(tc.name, tc.d); got != tc.want {
			t.Errorf("%v %q: got %q, want %q", tc.d, tc.name, got, tc.want)
		}
	}
	if got := quoteWith("a]b", '[', true); got != "[a]]b]" {
		t.Errorf("bracket: %q", got)
	}
}

// A new snapshot rebuilds the index; a nil one gives keywords and nothing for names.
func TestSnapshotSwap(t *testing.T) {
	var snap *schema.Snapshot
	c := New(Options{Dialect: sqllex.Postgres, Snapshot: func() *schema.Snapshot { return snap }})
	if got := complete(t, c, "select * from |").Items; got != nil {
		t.Errorf("nil snapshot, relation position: %q", texts(got))
	}
	if got := complete(t, c, "select o.| from orders o").Items; got != nil {
		t.Errorf("nil snapshot, qualifier: %q", texts(got))
	}
	snap = fixture("public")
	if got := texts(complete(t, c, "select * from cu|").Items); !slices.Equal(got, []string{"customers"}) {
		t.Errorf("first snapshot: %q", got)
	}
	snap = schema.NewSnapshot([]string{"public"}, []*schema.Relation{{Schema: "public", Name: "cupboards"}})
	if got := texts(complete(t, c, "select * from cu|").Items); !slices.Equal(got, []string{"cupboards"}) {
		t.Errorf("second snapshot: %q", got)
	}
}

func TestConcurrent(t *testing.T) {
	c := completer(sqllex.Postgres, fixture("public"))
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for range 50 {
				in := []string{"select i| from orders o join customers c", "select * from or|", "select o.| from orders o"}[i%3]
				src, cur := strings.ReplaceAll(in, "|", ""), strings.Index(in, "|")
				if len(c.Complete(src, cur).Items) == 0 {
					t.Errorf("%q: no items", in)
				}
			}
		})
	}
	wg.Wait()
}

// Safety: no panic, Start on a rune boundary at or before the cursor, at most 50 items, no duplicates.
func FuzzComplete(f *testing.F) {
	for _, s := range []string{"select o.id from orders o where ", `\d sales.`, `select "Us`, "select 'é', ü", "with r as (select 1) select"} {
		f.Add(s, len(s), uint8(0))
	}
	snap := fixture("public")
	f.Fuzz(func(t *testing.T, src string, cursor int, d uint8) {
		c := completer(sqllex.Dialect(int(d)%4), snap)
		got := c.Complete(src, cursor)
		cur := clamp(src, cursor)
		if got.Start < 0 || got.Start > cur || utf8.ValidString(src) && got.Start < len(src) && !utf8.RuneStart(src[got.Start]) || len(got.Items) > maxItems {
			t.Fatalf("%q at %d: start %d, %d items", src, cursor, got.Start, len(got.Items))
		}
		seen := map[string]bool{}
		for _, it := range got.Items {
			if seen[it.Text] {
				t.Fatalf("%q at %d: duplicate %q", src, cursor, it.Text)
			}
			seen[it.Text] = true
		}
	})
}
