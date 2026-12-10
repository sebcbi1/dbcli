package schema

import (
	"context"
	"errors"
)

func init() { catalogs["bigquery"] = bigqueryCatalog{} }

// bigqueryCatalog loads the default dataset, which the driver reports along with the
// dataset list: INFORMATION_SCHEMA.SCHEMATA without a region covers the US region only.
// The scope is the dataset. Unenforced primary keys and column defaults are not read.
type bigqueryCatalog struct{}

type bigqueryConn interface {
	Dataset() (project, dataset string)
	Datasets(ctx context.Context) ([]string, error)
}

func (bigqueryCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	_, err := driverConn(ctx, s, func(dc any) error {
		if c, ok := dc.(bigqueryConn); ok {
			if _, d := c.Dataset(); d != "" {
				out = []string{d}
			}
		}
		return nil
	})
	return out, err
}

func (bigqueryCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	ok, err := driverConn(ctx, q, func(dc any) error {
		c, ok := dc.(bigqueryConn)
		if !ok {
			return errors.New("bigquery: not the bigquery driver")
		}
		var err error
		out, err = c.Datasets(ctx)
		return err
	})
	if !ok {
		return nil, ErrUnsupported
	}
	return out, err
}

func (bigqueryCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	var project, dataset string
	if _, err := driverConn(ctx, q, func(dc any) error {
		if c, ok := dc.(bigqueryConn); ok {
			project, dataset = c.Dataset()
		}
		return nil
	}); err != nil || dataset != scope[0] {
		return nil, err // dataset differs only for a catalog that is not BigQuery's
	}
	// An identifier cannot be a parameter; backticks quote it, and a project or dataset name
	// holds no backtick.
	from := "`" + project + "`.`" + dataset + "`.INFORMATION_SCHEMA."
	var rs relset
	err := each(ctx, q, "relations", `SELECT table_name, table_type IN ('VIEW', 'MATERIALIZED VIEW')
		FROM `+from+`TABLES ORDER BY table_name`, nil,
		func(scan func(...any) error) error {
			r := Relation{Schema: dataset}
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
	// shortcut: column_default is not read, the emulator the tests use lacks it; add it
	// when the tests can run against real BigQuery.
	err = each(ctx, q, "columns", `SELECT table_name, column_name, data_type, is_nullable = 'YES'
		FROM `+from+`COLUMNS ORDER BY table_name, ordinal_position`, nil,
		func(scan func(...any) error) error {
			var rel string
			var c Column
			if err := scan(&rel, &c.Name, &c.Type, &c.Nullable); err != nil {
				return err
			}
			if r := rs.get(dataset, rel); r != nil {
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
