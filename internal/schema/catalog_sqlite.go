package schema

import "context"

func init() { catalogs["sqlite"] = sqliteCatalog{} }

// sqliteCatalog reads main through table-valued pragma functions joined to
// sqlite_master: the table name is a bound value, so nothing is quoted.
type sqliteCatalog struct{}

const sqliteUser = `m.type IN ('table', 'view') AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\'`

func (sqliteCatalog) scope(context.Context, queryer) ([]string, error) { return []string{"main"}, nil }

func (sqliteCatalog) databases(context.Context, queryer) ([]string, error) {
	return []string{"main"}, nil
}

func (sqliteCatalog) relations(ctx context.Context, q queryer, _ []string) ([]*Relation, error) {
	var rs relset
	err := each(ctx, q, "relations", `SELECT m.name, m.type FROM sqlite_master m WHERE `+sqliteUser+` ORDER BY m.name`, nil,
		func(scan func(...any) error) error {
			var name, typ string
			if err := scan(&name, &typ); err != nil {
				return err
			}
			k := Table
			if typ == "view" {
				k = View
			}
			rs.add(&Relation{Schema: "main", Name: name, Kind: k})
			return nil
		})
	if err != nil {
		return nil, err
	}
	// hidden = 1 marks a virtual table's hidden column; generated columns (2, 3) stay.
	err = each(ctx, q, "columns", `SELECT m.name, c.name, c.type, c."notnull", COALESCE(c.dflt_value, ''), c.pk
		FROM sqlite_master m JOIN pragma_table_xinfo(m.name) c WHERE `+sqliteUser+` AND c.hidden <> 1 ORDER BY m.name, c.cid`, nil,
		func(scan func(...any) error) error {
			var rel string
			var c Column
			var notNull, pk int
			if err := scan(&rel, &c.Name, &c.Type, &notNull, &c.Default, &pk); err != nil {
				return err
			}
			c.PrimaryKey = pk > 0
			c.Nullable = notNull == 0 && !c.PrimaryKey
			if r := rs.get("main", rel); r != nil { // nil: created after the relations query
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	// An expression index column has no name; it shows as "".
	err = each(ctx, q, "indexes", `SELECT m.name, il.name, il."unique", il.origin, COALESCE(ii.name, '')
		FROM sqlite_master m JOIN pragma_index_list(m.name) il JOIN pragma_index_info(il.name) ii
		WHERE `+sqliteUser+` ORDER BY m.name, il.name, ii.seqno`, nil,
		func(scan func(...any) error) error {
			var rel, name, origin, col string
			var unique int
			if err := scan(&rel, &name, &unique, &origin, &col); err != nil {
				return err
			}
			if r := rs.get("main", rel); r != nil {
				r.index(name, col, unique == 1, origin == "pk")
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	// SQLite foreign keys have no name; rows of one key share its id.
	lastID := map[string]int{}
	err = each(ctx, q, "foreign keys", `SELECT m.name, fk.id, fk."table", fk."from", COALESCE(fk."to", '')
		FROM sqlite_master m JOIN pragma_foreign_key_list(m.name) fk WHERE `+sqliteUser+` ORDER BY m.name, fk.id, fk.seq`, nil,
		func(scan func(...any) error) error {
			var rel, table, from, to string
			var id int
			if err := scan(&rel, &id, &table, &from, &to); err != nil {
				return err
			}
			r := rs.get("main", rel)
			if r == nil {
				return nil
			}
			if last, seen := lastID[rel]; !seen || last != id {
				lastID[rel] = id
				r.ForeignKeys = append(r.ForeignKeys, ForeignKey{RefSchema: "main", RefTable: table})
			}
			fk := &r.ForeignKeys[len(r.ForeignKeys)-1]
			fk.Columns = append(fk.Columns, from)
			if to != "" { // "" means the referenced table's primary key
				fk.RefColumns = append(fk.RefColumns, to)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
