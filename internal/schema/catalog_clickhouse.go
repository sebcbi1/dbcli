package schema

import "context"

func init() { catalogs["clickhouse"] = clickhouseCatalog{} }

// clickhouseCatalog loads the session's current database, as for MySQL. ClickHouse has
// no foreign keys; its sorting key shows as the primary key, and skip indexes are left out.
type clickhouseCatalog struct{}

func (clickhouseCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "current database", `SELECT currentDatabase()`, nil, func(scan func(...any) error) error {
		var db string
		err := scan(&db)
		out = append(out, db)
		return err
	})
	return out, err
}

func (clickhouseCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT name FROM system.databases ORDER BY name`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (clickhouseCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	db := scope[0]
	args := []any{db}
	var rs relset
	err := each(ctx, q, "relations", `SELECT name, engine IN ('View', 'MaterializedView', 'LiveView', 'WindowView')
		FROM system.tables WHERE database = ? ORDER BY name`, args,
		func(scan func(...any) error) error {
			r := Relation{Schema: db}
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
	err = each(ctx, q, "columns", `SELECT table, name, type, startsWith(type, 'Nullable('), default_expression,
			is_in_primary_key = 1
		FROM system.columns WHERE database = ? ORDER BY table, position`, args,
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
	return rs.list, nil
}
