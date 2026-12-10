package schema

import (
	"context"
	"database/sql"
)

func init() { catalogs["snowflake"] = snowflakeCatalog{} }

// snowflakeCatalog loads the session's current schema from the current database's
// INFORMATION_SCHEMA. Not tested against a server (Snowflake has no local image).
// Primary keys (not enforced in Snowflake) are not read.
type snowflakeCatalog struct{}

func (snowflakeCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "current schema", `SELECT CURRENT_SCHEMA()`, nil, func(scan func(...any) error) error {
		var sc sql.NullString
		err := scan(&sc)
		if sc.Valid {
			out = append(out, sc.String)
		}
		return err
	})
	return out, err
}

func (snowflakeCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT database_name FROM INFORMATION_SCHEMA.DATABASES ORDER BY database_name`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (snowflakeCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	sc := scope[0]
	var rs relset
	err := each(ctx, q, "relations", `SELECT table_name, table_type IN ('VIEW', 'MATERIALIZED VIEW')
		FROM INFORMATION_SCHEMA.TABLES WHERE table_schema = ? ORDER BY table_name`, []any{sc},
		func(scan func(...any) error) error {
			r := Relation{Schema: sc}
			var view bool
			if err := scan(&r.Name, &view); err != nil {
				return err
			}
			if view {
				r.Kind = View
			}
			rs.add(&r)
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "columns", `SELECT table_name, column_name, data_type, is_nullable = 'YES',
			COALESCE(column_default, '')
		FROM INFORMATION_SCHEMA.COLUMNS WHERE table_schema = ? ORDER BY table_name, ordinal_position`, []any{sc},
		func(scan func(...any) error) error {
			var rel string
			var c Column
			if err := scan(&rel, &c.Name, &c.Type, &c.Nullable, &c.Default); err != nil {
				return err
			}
			if r := rs.get(sc, rel); r != nil {
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
