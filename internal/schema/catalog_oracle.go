package schema

import (
	"context"
	"database/sql"
	"strings"
)

func init() { catalogs["oracle"] = oracleCatalog{} }

// oracleCatalog loads the session's current schema from the ALL_* dictionary views, which
// a user without extra privileges can read. \l lists the schemas, not Oracle-maintained,
// that own a table the user can see.
type oracleCatalog struct{}

func (oracleCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "current schema", `SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM dual`, nil,
		func(scan func(...any) error) error {
			var sc string
			err := scan(&sc)
			out = append(out, sc)
			return err
		})
	return out, err
}

func (oracleCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "schemas", `SELECT DISTINCT t.owner FROM all_tables t JOIN all_users u ON u.username = t.owner
		WHERE u.oracle_maintained = 'N' ORDER BY t.owner`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (oracleCatalog) relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) {
	if len(scope) == 0 {
		return nil, nil
	}
	sc := scope[0]
	var rs relset
	// Dropped tables in the recycle bin, nested tables and IOT overflow segments are not listed.
	err := each(ctx, q, "relations", `SELECT table_name,
			CASE WHEN EXISTS (SELECT 1 FROM all_mviews m WHERE m.owner = t.owner AND m.mview_name = t.table_name) THEN 2 ELSE 0 END
		FROM all_tables t WHERE owner = :1 AND dropped = 'NO' AND nested = 'NO' AND secondary = 'N' AND iot_name IS NULL
		UNION ALL SELECT view_name, 1 FROM all_views WHERE owner = :2
		ORDER BY 1`, []any{sc, sc},
		func(scan func(...any) error) error {
			r := Relation{Schema: sc}
			var kind int
			if err := scan(&r.Name, &kind); err != nil {
				return err
			}
			r.Kind = Kind(kind)
			rs.add(&r)
			return nil
		})
	if err != nil {
		return nil, err
	}
	pk := map[[2]string]bool{}
	err = each(ctx, q, "primary keys", `SELECT k.table_name, kc.column_name FROM all_constraints k
		JOIN all_cons_columns kc ON kc.owner = k.owner AND kc.constraint_name = k.constraint_name
		WHERE k.owner = :1 AND k.constraint_type = 'P'`, []any{sc},
		func(scan func(...any) error) error {
			var rel, col string
			err := scan(&rel, &col)
			pk[[2]string{rel, col}] = true
			return err
		})
	if err != nil {
		return nil, err
	}
	// data_default is a LONG: it cannot go through a SQL function, so it is trimmed here.
	err = each(ctx, q, "columns", `SELECT table_name, column_name, data_type ||
			CASE WHEN data_type IN ('VARCHAR2', 'NVARCHAR2', 'CHAR', 'NCHAR') THEN '(' || char_length || ')'
				WHEN data_type = 'RAW' THEN '(' || data_length || ')'
				WHEN data_type = 'NUMBER' AND data_scale = 0 THEN '(' || NVL(data_precision, 38) || ')' -- INTEGER is NUMBER(38)
				WHEN data_type = 'NUMBER' AND data_precision IS NOT NULL THEN '(' || data_precision || ',' || data_scale || ')' END,
			nullable, data_default
		FROM all_tab_columns WHERE owner = :1 ORDER BY table_name, column_id`, []any{sc},
		func(scan func(...any) error) error {
			var rel, nullable string
			var def sql.NullString
			var c Column
			if err := scan(&rel, &c.Name, &c.Type, &nullable, &def); err != nil {
				return err
			}
			c.Nullable, c.Default, c.PrimaryKey = nullable == "Y", strings.TrimSpace(def.String), pk[[2]string{rel, c.Name}]
			if r := rs.get(sc, rel); r != nil {
				r.Columns = append(r.Columns, c)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "indexes", `SELECT i.table_name, i.index_name, c.column_name,
			CASE WHEN i.uniqueness = 'UNIQUE' THEN 1 ELSE 0 END,
			CASE WHEN EXISTS (SELECT 1 FROM all_constraints k WHERE k.owner = i.table_owner AND k.table_name = i.table_name
				AND k.index_name = i.index_name AND k.constraint_type = 'P') THEN 1 ELSE 0 END
		FROM all_indexes i JOIN all_ind_columns c ON c.index_owner = i.owner AND c.index_name = i.index_name
		WHERE i.table_owner = :1 AND i.index_type <> 'LOB'
		ORDER BY i.table_name, i.index_name, c.column_position`, []any{sc},
		func(scan func(...any) error) error {
			var rel, name, col string
			var unique, primary bool
			if err := scan(&rel, &name, &col, &unique, &primary); err != nil {
				return err
			}
			if r := rs.get(sc, rel); r != nil {
				r.index(name, col, unique, primary)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	err = each(ctx, q, "foreign keys", `SELECT c.table_name, c.constraint_name, r.owner, r.table_name, cc.column_name, rc.column_name
		FROM all_constraints c
		JOIN all_constraints r ON r.owner = c.r_owner AND r.constraint_name = c.r_constraint_name
		JOIN all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name
		JOIN all_cons_columns rc ON rc.owner = r.owner AND rc.constraint_name = r.constraint_name AND rc.position = cc.position
		WHERE c.owner = :1 AND c.constraint_type = 'R'
		ORDER BY c.table_name, c.constraint_name, cc.position`, []any{sc},
		func(scan func(...any) error) error {
			var rel, name, refSchema, refTable, col, ref string
			if err := scan(&rel, &name, &refSchema, &refTable, &col, &ref); err != nil {
				return err
			}
			if r := rs.get(sc, rel); r != nil {
				r.foreignKey(name, refSchema, refTable, col, ref)
			}
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
