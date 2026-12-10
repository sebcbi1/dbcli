package schema

import (
	"context"
	"database/sql"
)

func init() { catalogs["mysql"], catalogs["tidb"] = mysqlCatalog{}, mysqlCatalog{} }

// mysqlCatalog loads the session's current database only; no database gives an empty snapshot.
type mysqlCatalog struct{}

func (mysqlCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "current database", `SELECT DATABASE()`, nil, func(scan func(...any) error) error {
		var db sql.NullString
		err := scan(&db)
		if db.Valid {
			out = append(out, db.String)
		}
		return err
	})
	return out, err
}

func (mysqlCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (mysqlCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	db := scope[0]
	args := []any{db}
	var rs relset
	err := each(ctx, q, "relations", `SELECT TABLE_NAME, TABLE_TYPE FROM information_schema.TABLES
		WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME`, args,
		func(scan func(...any) error) error {
			r := Relation{Schema: db}
			var typ string
			if err := scan(&r.Name, &typ); err != nil {
				return err
			}
			if typ == "VIEW" || typ == "SYSTEM VIEW" {
				r.Kind = View
			}
			rs.add(&r)
			return nil
		})
	if err != nil {
		return nil, err
	}
	// shortcut: COLUMN_DEFAULT as the server reports it (MySQL: x; MariaDB: 'x', and NULL for none), until completion shows defaults.
	err = each(ctx, q, "columns", `SELECT TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, IS_NULLABLE = 'YES',
			COALESCE(COLUMN_DEFAULT, ''), COLUMN_KEY = 'PRI'
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, ORDINAL_POSITION`, args,
		func(scan func(...any) error) error {
			var rel string
			var c Column
			if err := scan(&rel, &c.Name, &c.Type, &c.Nullable, &c.Default, &c.PrimaryKey); err != nil {
				return err
			}
			if r := rs.get(db, rel); r != nil {
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	// A functional index part has no column name; it shows as "".
	err = each(ctx, q, "indexes", `SELECT TABLE_NAME, INDEX_NAME, NON_UNIQUE = 0, COALESCE(COLUMN_NAME, '')
		FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME, INDEX_NAME, SEQ_IN_INDEX`, args,
		func(scan func(...any) error) error {
			var rel, name, col string
			var unique bool
			if err := scan(&rel, &name, &unique, &col); err != nil {
				return err
			}
			if r := rs.get(db, rel); r != nil {
				r.index(name, col, unique, name == "PRIMARY")
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "foreign keys", `SELECT TABLE_NAME, CONSTRAINT_NAME, REFERENCED_TABLE_SCHEMA,
			REFERENCED_TABLE_NAME, COLUMN_NAME, REFERENCED_COLUMN_NAME
		FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA = ? AND REFERENCED_TABLE_NAME IS NOT NULL
		ORDER BY TABLE_NAME, CONSTRAINT_NAME, ORDINAL_POSITION`, args,
		func(scan func(...any) error) error {
			var rel, name, refSchema, refTable, col, ref string
			if err := scan(&rel, &name, &refSchema, &refTable, &col, &ref); err != nil {
				return err
			}
			r := rs.get(db, rel)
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
