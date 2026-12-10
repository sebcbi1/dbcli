package schema

import (
	"context"
	"database/sql"
)

func init() { catalogs["vertica"] = verticaCatalog{} }

// verticaCatalog loads the session's current schema from v_catalog. Not tested against a
// server (no Vertica image for the tests). Constraints are not read.
type verticaCatalog struct{}

func (verticaCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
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

func (verticaCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT database_name FROM v_catalog.databases ORDER BY database_name`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (verticaCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	sc := scope[0]
	var rs relset
	err := each(ctx, q, "relations", `SELECT table_name, false FROM v_catalog.tables WHERE table_schema = ?
		UNION ALL SELECT table_name, true FROM v_catalog.views WHERE table_schema = ?
		ORDER BY 1`, []any{sc, sc},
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
	// Table columns and view columns live in two views.
	err = each(ctx, q, "columns", `SELECT table_name, column_name, data_type, is_nullable,
			COALESCE(column_default, ''), ordinal_position
		FROM v_catalog.columns WHERE table_schema = ?
		UNION ALL SELECT table_name, column_name, data_type, true, '', ordinal_position
		FROM v_catalog.view_columns WHERE table_schema = ?
		ORDER BY 1, 6`, []any{sc, sc},
		func(scan func(...any) error) error {
			var rel string
			var c Column
			var pos int
			if err := scan(&rel, &c.Name, &c.Type, &c.Nullable, &c.Default, &pos); err != nil {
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
