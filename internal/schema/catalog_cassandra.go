package schema

import (
	"context"
	"sort"
	"strings"
)

func init() { catalogs["cassandra"] = cassandraCatalog{} }

// cassandraCatalog loads the session's keyspace, which the driver reports (CQL has no query
// for it), or every keyspace but the system ones when none is set. Tables and materialized
// views come from system_schema; CQL cannot ORDER BY there, so sorting is done here. Every column but the primary key is nullable.
type cassandraCatalog struct{}

func cassandraSystem(ks string) bool { return strings.HasPrefix(ks, "system") }

func (c cassandraCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var ks string
	_, _ = driverConn(ctx, s, func(dc any) error {
		if k, ok := dc.(interface{ Keyspace() string }); ok {
			ks = k.Keyspace()
		}
		return nil
	})
	if ks != "" {
		return []string{ks}, nil
	}
	all, err := c.databases(ctx, s)
	var out []string
	for _, ks := range all {
		if !cassandraSystem(ks) {
			out = append(out, ks)
		}
	}
	return out, err
}

func (cassandraCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "keyspaces", `SELECT keyspace_name FROM system_schema.keyspaces`, nil,
		func(scan func(...any) error) error {
			var k string
			err := scan(&k)
			out = append(out, k)
			return err
		})
	sort.Strings(out)
	return out, err
}

func (cassandraCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	in := map[string]bool{}
	for _, ks := range scope {
		in[ks] = true
	}
	var found []*Relation
	for _, src := range []struct {
		step, query string
		kind        Kind
	}{
		{"tables", `SELECT keyspace_name, table_name FROM system_schema.tables`, Table},
		{"views", `SELECT keyspace_name, view_name FROM system_schema.views`, View},
	} {
		err := each(ctx, q, src.step, src.query, nil, func(scan func(...any) error) error {
			r := Relation{Kind: src.kind}
			if err := scan(&r.Schema, &r.Name); err != nil {
				return err
			}
			if in[r.Schema] {
				found = append(found, &r)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		return a.Schema < b.Schema || a.Schema == b.Schema && a.Name < b.Name
	})
	var rs relset
	for _, r := range found {
		rs.add(r)
	}

	type col struct {
		Column
		rank, pos int
	}
	cols := map[*Relation][]col{}
	rank := map[string]int{"partition_key": 0, "clustering": 1, "static": 2, "regular": 3}
	err := each(ctx, q, "columns", `SELECT keyspace_name, table_name, column_name, type, kind, position
		FROM system_schema.columns`, nil,
		func(scan func(...any) error) error {
			var ks, rel, kind string
			var c col
			if err := scan(&ks, &rel, &c.Name, &c.Type, &kind, &c.pos); err != nil {
				return err
			}
			r := rs.get(ks, rel)
			if r == nil {
				return nil
			}
			c.rank = rank[kind]
			c.PrimaryKey = c.rank < 2
			c.Nullable = !c.PrimaryKey
			cols[r] = append(cols[r], c)
			return nil
		})
	if err != nil {
		return nil, err
	}
	// Key columns in key order, then the others by name, as cqlsh DESCRIBE shows them.
	for r, cs := range cols {
		sort.Slice(cs, func(i, j int) bool {
			a, b := cs[i], cs[j]
			if a.rank != b.rank {
				return a.rank < b.rank
			}
			if a.rank < 2 {
				return a.pos < b.pos
			}
			return a.Name < b.Name
		})
		for _, c := range cs {
			r.Columns = append(r.Columns, c.Column)
		}
	}
	return rs.list, nil
}
