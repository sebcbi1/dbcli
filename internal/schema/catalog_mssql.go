package schema

import "context"

func init() { catalogs["mssql"] = mssqlCatalog{} }

// mssqlCatalog loads every schema of the current database; the user's default schema is the scope.
type mssqlCatalog struct{}

// msUser keeps the objects o (sys.objects) a user can name: tables and views, not system ones.
const msUser = `o.type IN ('U', 'V') AND o.is_ms_shipped = 0`

func (mssqlCatalog) scope(ctx context.Context, s queryer) ([]string, error) {
	var out []string
	err := each(ctx, s, "default schema", `SELECT SCHEMA_NAME()`, nil, func(scan func(...any) error) error {
		var sch string
		err := scan(&sch)
		out = append(out, sch)
		return err
	})
	return out, err
}

func (mssqlCatalog) databases(ctx context.Context, q queryer) ([]string, error) {
	var out []string
	err := each(ctx, q, "databases", `SELECT name FROM sys.databases ORDER BY name`, nil,
		func(scan func(...any) error) error {
			var d string
			err := scan(&d)
			out = append(out, d)
			return err
		})
	return out, err
}

func (mssqlCatalog) relations(ctx context.Context, q queryer, _ []string) ([]*Relation, error) {
	var rs relset
	err := each(ctx, q, "relations", `SELECT SCHEMA_NAME(o.schema_id), o.name, o.type FROM sys.objects o
		WHERE `+msUser+` ORDER BY 1, 2`, nil,
		func(scan func(...any) error) error {
			var r Relation
			var typ string
			if err := scan(&r.Schema, &r.Name, &typ); err != nil {
				return err
			}
			if typ == "V " || typ == "V" {
				r.Kind = View
			}
			rs.add(&r)
			return nil
		})
	if err != nil {
		return nil, err
	}
	// The type as T-SQL writes it: varchar(40), nvarchar(max), decimal(10,2).
	err = each(ctx, q, "columns", `SELECT SCHEMA_NAME(o.schema_id), o.name, c.name,
			t.name + CASE
				WHEN t.name IN ('varchar', 'char', 'varbinary', 'binary') THEN '(' + IIF(c.max_length = -1, 'max', CAST(c.max_length AS varchar)) + ')'
				WHEN t.name IN ('nvarchar', 'nchar') THEN '(' + IIF(c.max_length = -1, 'max', CAST(c.max_length / 2 AS varchar)) + ')'
				WHEN t.name IN ('decimal', 'numeric') THEN '(' + CAST(c.precision AS varchar) + ',' + CAST(c.scale AS varchar) + ')'
				ELSE '' END,
			c.is_nullable, COALESCE(d.definition, ''),
			IIF(EXISTS (SELECT 1 FROM sys.indexes i JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
				WHERE i.object_id = o.object_id AND i.is_primary_key = 1 AND ic.column_id = c.column_id), 1, 0)
		FROM sys.objects o JOIN sys.columns c ON c.object_id = o.object_id
		JOIN sys.types t ON t.user_type_id = c.user_type_id
		LEFT JOIN sys.default_constraints d ON d.object_id = c.default_object_id
		WHERE `+msUser+` ORDER BY 1, 2, c.column_id`, nil,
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
	err = each(ctx, q, "indexes", `SELECT SCHEMA_NAME(o.schema_id), o.name, i.name, i.is_unique, i.is_primary_key, c.name
		FROM sys.objects o JOIN sys.indexes i ON i.object_id = o.object_id
		JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
		JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
		WHERE `+msUser+` AND i.name IS NOT NULL AND ic.is_included_column = 0
		ORDER BY 1, 2, 3, ic.key_ordinal`, nil,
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
	err = each(ctx, q, "foreign keys", `SELECT SCHEMA_NAME(o.schema_id), o.name, f.name,
			SCHEMA_NAME(ro.schema_id), ro.name, pc.name, rc.name
		FROM sys.foreign_keys f JOIN sys.objects o ON o.object_id = f.parent_object_id
		JOIN sys.objects ro ON ro.object_id = f.referenced_object_id
		JOIN sys.foreign_key_columns fc ON fc.constraint_object_id = f.object_id
		JOIN sys.columns pc ON pc.object_id = fc.parent_object_id AND pc.column_id = fc.parent_column_id
		JOIN sys.columns rc ON rc.object_id = fc.referenced_object_id AND rc.column_id = fc.referenced_column_id
		WHERE `+msUser+` ORDER BY 1, 2, 3, fc.constraint_column_id`, nil,
		func(scan func(...any) error) error {
			var schema, rel, name, refSchema, refTable, col, ref string
			if err := scan(&schema, &rel, &name, &refSchema, &refTable, &col, &ref); err != nil {
				return err
			}
			r := rs.get(schema, rel)
			if r == nil {
				return nil
			}
			r.foreignKey(name, refSchema, refTable, col, ref)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return rs.list, nil
}
