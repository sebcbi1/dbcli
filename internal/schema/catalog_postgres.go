package schema

import "context"

func init() {
	for _, n := range []string{"postgres", "cockroachdb", "yugabytedb", "redshift"} {
		catalogs[n] = postgresCatalog{}
	}
}

// postgresCatalog loads every non-system schema; the search path only orders Lookup.
// Arrays are unnested in SQL, since this package cannot scan a driver's array type.
type postgresCatalog struct{}

// pgUser keeps the relations of n (pg_namespace) and c (pg_class) a user can name.
const pgUser = `c.relkind IN ('r', 'p', 'v', 'm', 'f')
	AND n.nspname NOT IN ('pg_catalog', 'information_schema')
	AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'`

const pgRel = `pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace`

func (postgresCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "search path",
		`SELECT p FROM unnest(current_schemas(false)) WITH ORDINALITY u(p, ord) ORDER BY ord`, nil,
		func(scan func(...any) error) error {
			var p string
			err := scan(&p)
			out = append(out, p)
			return err
		})
	return out, err
}

func (postgresCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT datname FROM pg_database WHERE NOT datistemplate ORDER BY datname`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (postgresCatalog) relations(ctx context.Context, q queryer, _ []string) ([]*Relation, error) {
	var rs relset
	kinds := map[string]Kind{"r": Table, "p": Table, "v": View, "m": MaterializedView, "f": ForeignTable}
	err := each(ctx, q, "relations", `SELECT n.nspname, c.relname, c.relkind::text FROM `+pgRel+`
		WHERE `+pgUser+` ORDER BY 1, 2`, nil,
		func(scan func(...any) error) error {
			var r Relation
			var k string
			if err := scan(&r.Schema, &r.Name, &k); err != nil {
				return err
			}
			r.Kind = kinds[k]
			rs.add(&r)
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "columns", `SELECT n.nspname, c.relname, a.attname, format_type(a.atttypid, a.atttypmod),
			NOT a.attnotnull, COALESCE(pg_get_expr(d.adbin, d.adrelid), ''),
			EXISTS (SELECT 1 FROM pg_constraint p WHERE p.conrelid = c.oid AND p.contype = 'p' AND a.attnum = ANY (p.conkey))
		FROM `+pgRel+` JOIN pg_attribute a ON a.attrelid = c.oid
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE `+pgUser+` AND a.attnum > 0 AND NOT a.attisdropped ORDER BY 1, 2, a.attnum`, nil,
		func(scan func(...any) error) error {
			var schema, rel string
			var c Column
			if err := scan(&schema, &rel, &c.Name, &c.Type, &c.Nullable, &c.Default, &c.PrimaryKey); err != nil {
				return err
			}
			if r := rs.get(schema, rel); r != nil {
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	// Key columns only (not INCLUDE); an expression shows as "".
	err = each(ctx, q, "indexes", `SELECT n.nspname, c.relname, ic.relname, i.indisunique, i.indisprimary, COALESCE(a.attname, '')
		FROM `+pgRel+` JOIN pg_index i ON i.indrelid = c.oid JOIN pg_class ic ON ic.oid = i.indexrelid
		CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY k(attnum, ord)
		LEFT JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
		WHERE `+pgUser+` AND k.ord <= i.indnkeyatts ORDER BY 1, 2, 3, k.ord`, nil,
		func(scan func(...any) error) error {
			var schema, rel, name, col string
			var unique, primary bool
			if err := scan(&schema, &rel, &name, &unique, &primary, &col); err != nil {
				return err
			}
			if r := rs.get(schema, rel); r != nil {
				r.index(name, col, unique, primary)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "foreign keys", `SELECT n.nspname, c.relname, con.conname, rn.nspname, rc.relname, a.attname, ra.attname
		FROM `+pgRel+` JOIN pg_constraint con ON con.conrelid = c.oid AND con.contype = 'f'
		JOIN pg_class rc ON rc.oid = con.confrelid JOIN pg_namespace rn ON rn.oid = rc.relnamespace
		CROSS JOIN LATERAL unnest(con.conkey, con.confkey) WITH ORDINALITY k(col, ref, ord)
		JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.col
		JOIN pg_attribute ra ON ra.attrelid = con.confrelid AND ra.attnum = k.ref
		WHERE `+pgUser+` ORDER BY 1, 2, 3, k.ord`, nil,
		func(scan func(...any) error) error {
			var schema, rel, name, refSchema, refTable, col, ref string
			if err := scan(&schema, &rel, &name, &refSchema, &refTable, &col, &ref); err != nil {
				return err
			}
			r := rs.get(schema, rel)
			if r == nil {
				return nil
			}
			if n := len(r.ForeignKeys); n == 0 || r.ForeignKeys[n-1].Name != name {
				r.ForeignKeys = append(r.ForeignKeys, ForeignKey{Name: name, RefSchema: refSchema, RefTable: refTable})
			}
			fk := &r.ForeignKeys[len(r.ForeignKeys)-1]
			fk.Columns = append(fk.Columns, col)
			fk.RefColumns = append(fk.RefColumns, ref)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
