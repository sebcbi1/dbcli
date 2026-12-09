package completion

import (
	"cmp"
	"slices"
	"strings"
	"sync"

	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// index is the completion view of one snapshot, built once on first use and then read without locks.
type index struct {
	snap     *schema.Snapshot
	d        sqllex.Dialect
	visible  []entry            // relations reached by the search path, first schema wins
	schemas  []entry            // schema names outside the search path (PostgreSQL only)
	bySchema map[string][]entry // relations per exact schema name
	schemaCI map[string]string  // lower schema name -> first exact name
	relCI    map[string]*schema.Relation
	cols     sync.Map // *schema.Relation -> *relCols, built on first use
}

// relCols is a relation's columns, sorted; multi has the Detail prefixed with the relation name.
type relCols struct{ one, multi []entry }

func buildIndex(s *schema.Snapshot, d sqllex.Dialect) *index {
	x := &index{snap: s, d: d, bySchema: map[string][]entry{}, schemaCI: map[string]string{}, relCI: map[string]*schema.Relation{}}
	for _, r := range s.Relations() {
		e := entry{key: strings.ToLower(r.Name), name: r.Name, item: repl.Item{Text: quoteIdent(r.Name, d), Detail: kindDetail[r.Kind]}}
		x.bySchema[r.Schema] = append(x.bySchema[r.Schema], e)
		if _, ok := x.schemaCI[strings.ToLower(r.Schema)]; !ok {
			x.schemaCI[strings.ToLower(r.Schema)] = r.Schema
		}
		if k := ciKey(r.Schema, r.Name); x.relCI[k] == nil {
			x.relCI[k] = r
		}
	}
	seen := map[string]bool{}
	for _, sch := range s.SearchPath {
		for _, e := range x.bySchema[sch] {
			if !seen[e.name] {
				seen[e.name] = true
				x.visible = append(x.visible, e)
			}
		}
	}
	for sch, es := range x.bySchema {
		sortEntries(es)
		if d == sqllex.Postgres && !slices.Contains(s.SearchPath, sch) {
			x.schemas = append(x.schemas, entry{key: strings.ToLower(sch), name: sch, item: repl.Item{Text: quoteIdent(sch, d), Detail: "schema"}})
		}
	}
	sortEntries(x.visible)
	sortEntries(x.schemas)
	return x
}

var kindDetail = map[schema.Kind]string{schema.Table: "table", schema.View: "view", schema.MaterializedView: "matview", schema.ForeignTable: "foreign table"}

func ciKey(sch, name string) string { return strings.ToLower(sch) + "\x00" + strings.ToLower(name) }

// fold is a name part as the database resolves it: PostgreSQL lower-cases unquoted names.
func fold(id ident, d sqllex.Dialect) string {
	if d == sqllex.Postgres && !id.quoted {
		return strings.ToLower(id.name)
	}
	return id.name
}

// exactOnly: the dialect compares this name exactly (PostgreSQL always after folding, MySQL when quoted).
func exactOnly(id ident, d sqllex.Dialect) bool {
	return d == sqllex.Postgres || d == sqllex.MySQL && id.quoted
}

// resolve finds [sch.]name: exact (after folding) first, then case-insensitively where the dialect allows.
func (x *index) resolve(sch, name ident) *schema.Relation {
	parts := []string{fold(name, x.d)}
	if sch.name != "" {
		parts = []string{fold(sch, x.d), parts[0]}
	}
	if r, ok := x.snap.Lookup(parts...); ok {
		return r
	}
	if exactOnly(name, x.d) || sch.name != "" && exactOnly(sch, x.d) {
		return nil
	}
	if sch.name != "" {
		return x.relCI[ciKey(sch.name, name.name)]
	}
	for _, sp := range x.snap.SearchPath {
		if r := x.relCI[ciKey(sp, name.name)]; r != nil {
			return r
		}
	}
	return nil
}

// schemaRels is the relations of schema sch, or nil when no such schema has relations.
func (x *index) schemaRels(sch ident) []entry {
	if es, ok := x.bySchema[fold(sch, x.d)]; ok || exactOnly(sch, x.d) {
		return es
	}
	return x.bySchema[x.schemaCI[strings.ToLower(sch.name)]]
}

// columns is r's column lists, built on first use.
func (x *index) columns(r *schema.Relation) *relCols {
	if v, ok := x.cols.Load(r); ok {
		return v.(*relCols)
	}
	c := &relCols{}
	for _, col := range r.Columns {
		det := col.Type
		if col.PrimaryKey {
			det += " pk"
		}
		e := entry{key: strings.ToLower(col.Name), name: col.Name, item: repl.Item{Text: quoteIdent(col.Name, x.d), Detail: det}}
		c.one = append(c.one, e)
		e.item.Detail = r.Name + " " + det
		c.multi = append(c.multi, e)
	}
	sortEntries(c.one)
	sortEntries(c.multi)
	v, _ := x.cols.LoadOrStore(r, c)
	return v.(*relCols)
}

// qualified answers "x.", "schema.t." and "schema.": x is an alias of the scope, a relation of
// the scope, a schema, then any relation, in that order.
func (x *index) qualified(a analysis, quals []ident, prefix string) []repl.Item {
	cols := func(r *schema.Relation) []repl.Item {
		if r == nil { // a CTE or a typo: nothing rather than something wrong
			return nil
		}
		return match(prefix, x.columns(r).one)
	}
	switch len(quals) {
	case 2:
		return cols(x.resolve(quals[0], quals[1]))
	case 1:
		q := quals[0]
		for _, f := range a.scope {
			if f.alias != "" && strings.EqualFold(f.alias, q.name) {
				return cols(x.resolve(f.schema, f.name))
			}
		}
		for _, f := range a.scope {
			if r := x.resolve(f.schema, f.name); f.alias == "" && r != nil && x.same(f.name, q) {
				return cols(r)
			}
		}
		if es := x.schemaRels(q); es != nil {
			return match(prefix, es)
		}
		return cols(x.resolve(ident{}, q))
	}
	return nil
}

func (x *index) same(a, b ident) bool {
	if x.d == sqllex.Postgres {
		return fold(a, x.d) == fold(b, x.d)
	}
	return strings.EqualFold(a.name, b.name)
}

// columnItems is the column position: the scope's columns (qualified when a name is in two
// relations), then its aliases and relation names, then the clause keywords kw.
func (x *index) columnItems(a analysis, prefix string, kw []entry) []repl.Item {
	if x == nil {
		return match(prefix, kw)
	}
	type sref struct {
		r    *schema.Relation
		qual string
	}
	var rs []sref
	var hints []entry
	for _, f := range a.scope {
		r := x.resolve(f.schema, f.name)
		qual := cmp.Or(f.aliasRaw, f.name.raw) // as typed: PostgreSQL folded an unquoted O to o
		if slices.Contains(rs, sref{r, qual}) {
			continue
		}
		if r != nil {
			rs = append(rs, sref{r, qual})
		}
		h := entry{key: strings.ToLower(cmp.Or(f.alias, f.name.name)), name: cmp.Or(f.alias, f.name.name), item: repl.Item{Text: qual}}
		switch {
		case f.alias != "":
			h.item.Detail = "alias of " + f.name.name
		case r != nil:
			h.item.Detail = kindDetail[r.Kind]
		case slices.Contains(a.ctes, f.name.name):
			h.item.Detail = "cte"
		}
		hints = append(hints, h)
	}
	sortEntries(hints)
	var cols []entry
	switch len(rs) {
	case 0:
	case 1:
		cols = x.columns(rs[0].r).one
	default:
		// shortcut: two or more scope relations merge their columns per call; upgrade if the warm benchmark shows it.
		seen := map[string]int{}
		for _, s := range rs {
			for _, col := range s.r.Columns {
				seen[col.Name]++
			}
		}
		for _, s := range rs {
			for _, e := range x.columns(s.r).multi {
				if seen[e.name] > 1 {
					e.item.Text = s.qual + "." + e.item.Text
				}
				cols = append(cols, e)
			}
		}
		sortEntries(cols)
	}
	return match(prefix, cols, hints, kw)
}

// cteEntries is the statement's CTE names as a source.
func cteEntries(ctes []string, d sqllex.Dialect) []entry {
	var es []entry
	for _, n := range ctes {
		es = append(es, entry{key: strings.ToLower(n), name: n, item: repl.Item{Text: quoteIdent(n, d), Detail: "cte"}})
	}
	sortEntries(es)
	return es
}

// requote rewrites items for a prefix opened with quote q: each name gets that quote and its
// closing one (left out when it is already at the cursor). Keywords and qualified items are dropped.
func requote(items []repl.Item, q byte, closed bool, d sqllex.Dialect) []repl.Item {
	out := items[:0]
	for _, it := range items {
		name := unquote(it.Text)
		if it.Detail == "keyword" || quoteIdent(name, d) != it.Text {
			continue
		}
		it.Text = quoteWith(name, q, !closed)
		out = append(out, it)
	}
	return out
}

func closeOf(q byte) byte {
	if q == '[' {
		return ']'
	}
	return q
}
