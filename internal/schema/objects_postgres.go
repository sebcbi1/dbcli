package schema

import (
	"context"
	"database/sql"
	"strings"
)

func init() { objectCatalogs["postgres"] = postgresCatalog{} }

// pgListing is one \dX: its columns (the first plain ones are the plain form), and a query that
// returns every column in that order. $1 is a LIKE pattern for ESCAPE '\' and the only place user
// text goes; $2 (optional) is the plus flag, which only gates the costly columns (size, description).
// No query reads a password column (Success 16 in SPEC-meta-commands.md).
type pgListing struct {
	columns []string
	plain   int
	query   string
}

// pgNotSystem is pgUser's schema filter for any query that joins pg_namespace as n.
const pgNotSystem = `n.nspname NOT IN ('pg_catalog', 'information_schema')
	AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'`

// pgNotHidden keeps pg_catalog, for kinds whose built-in members a user picks from (text search, types with S).
const pgNotHidden = `n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'`

// pgTypes is \dT (user schemas only) and \dTS (every schema but the hidden ones): no array types, no table row types.
func pgTypes(schemas string) pgListing {
	return pgListing{[]string{"Schema", "Name", "Kind", "Owner", "Description"}, 3, `
SELECT n.nspname, t.typname,
	CASE t.typtype WHEN 'e' THEN 'enum' WHEN 'c' THEN 'composite' WHEN 'r' THEN 'range' WHEN 'm' THEN 'multirange'
		WHEN 'b' THEN 'base' WHEN 'd' THEN 'domain' WHEN 'p' THEN 'pseudo' END,
	pg_get_userbyid(t.typowner),
	CASE WHEN $2::boolean THEN obj_description(t.oid, 'pg_type') END
FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE (t.typrelid = 0 OR (SELECT c.relkind = 'c' FROM pg_class c WHERE c.oid = t.typrelid))
	AND NOT EXISTS (SELECT 1 FROM pg_type el WHERE el.oid = t.typelem AND el.typarray = t.oid)
	AND ` + schemas + ` AND t.typname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`}
}

// pgAllColumns are the columns of "other" and "all": \d lists one row per object of any kind.
var pgAllColumns = []string{"Schema", "Name", "Type", "Owner", "Size", "Description"}

// pgRelations is the relation part of \d+ with no name: the snapshot kinds, with owner, size and description.
const pgRelations = `
SELECT n.nspname, c.relname,
	CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' WHEN 'f' THEN 'foreign table' ELSE 'table' END,
	pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'`

// pgOther is what \d lists besides the snapshot relations: sequences, routines, domains, types, text search
// configurations and extensions. Every branch binds $1 and $2 the way the single-kind queries do.
const pgOther = `
SELECT n.nspname, c.relname, 'sequence', pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'S' AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
UNION ALL
SELECT n.nspname, p.proname,
	CASE p.prokind WHEN 'p' THEN 'procedure' WHEN 'a' THEN 'aggregate' WHEN 'w' THEN 'window function' ELSE 'function' END,
	pg_get_userbyid(p.proowner), NULL::text,
	CASE WHEN $2::boolean THEN obj_description(p.oid, 'pg_proc') END
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE ` + pgNotSystem + ` AND p.proname LIKE $1 ESCAPE '\'
UNION ALL
SELECT n.nspname, t.typname,
	CASE t.typtype WHEN 'd' THEN 'domain' WHEN 'e' THEN 'enum' WHEN 'c' THEN 'composite type' WHEN 'r' THEN 'range type'
		WHEN 'm' THEN 'multirange type' ELSE 'type' END,
	pg_get_userbyid(t.typowner), NULL::text,
	CASE WHEN $2::boolean THEN obj_description(t.oid, 'pg_type') END
FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE (t.typrelid = 0 OR (SELECT c.relkind = 'c' FROM pg_class c WHERE c.oid = t.typrelid))
	AND NOT EXISTS (SELECT 1 FROM pg_type el WHERE el.oid = t.typelem AND el.typarray = t.oid)
	AND ` + pgNotSystem + ` AND t.typname LIKE $1 ESCAPE '\'
UNION ALL
SELECT n.nspname, c.cfgname, 'text search configuration', pg_get_userbyid(c.cfgowner), NULL::text,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_ts_config') END
FROM pg_ts_config c JOIN pg_namespace n ON n.oid = c.cfgnamespace
WHERE ` + pgNotSystem + ` AND c.cfgname LIKE $1 ESCAPE '\'
UNION ALL
SELECT n.nspname, e.extname, 'extension', pg_get_userbyid(e.extowner), NULL::text,
	CASE WHEN $2::boolean THEN obj_description(e.oid, 'pg_extension') END
FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
WHERE n.nspname NOT LIKE 'pg\_temp%' AND e.extname LIKE $1 ESCAPE '\'`

func init() {
	pgObjects["other"] = pgListing{pgAllColumns, 3, pgOther + "\nORDER BY 1, 2, 3"}
	pgObjects["all"] = pgListing{pgAllColumns, 3, pgRelations + "\nUNION ALL" + pgOther + "\nORDER BY 1, 2, 3"}
}

// pgObjects is keyed by the letters after \d; "x+" is \dx+, a different listing, not extra columns.
var pgObjects = map[string]pgListing{
	"D": {[]string{"Schema", "Name", "Base type", "Default", "Check", "Owner", "Description"}, 5, `
SELECT n.nspname, t.typname, format_type(t.typbasetype, t.typtypmod), t.typdefault,
	(SELECT string_agg(pg_get_constraintdef(c.oid, true), ' ' ORDER BY c.conname)
		FROM pg_constraint c WHERE c.contypid = t.oid AND c.contype = 'c'),
	pg_get_userbyid(t.typowner),
	CASE WHEN $2::boolean THEN obj_description(t.oid, 'pg_type') END
FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
WHERE t.typtype = 'd' AND ` + pgNotSystem + ` AND t.typname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"E": {[]string{"Schema", "Name", "Server", "Owner", "Size", "Description"}, 3, `
SELECT n.nspname, c.relname, s.srvname, pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_foreign_table ft JOIN pg_class c ON c.oid = ft.ftrelid JOIN pg_namespace n ON n.oid = c.relnamespace
	JOIN pg_foreign_server s ON s.oid = ft.ftserver
WHERE ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"F": {[]string{"Schema", "Name", "Parser", "Owner", "Description"}, 3, `
SELECT n.nspname, c.cfgname, p.prsname, pg_get_userbyid(c.cfgowner),
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_ts_config') END
FROM pg_ts_config c JOIN pg_namespace n ON n.oid = c.cfgnamespace JOIN pg_ts_parser p ON p.oid = c.cfgparser
WHERE ` + pgNotHidden + ` AND c.cfgname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"T":  pgTypes(pgNotSystem),
	"TS": pgTypes(pgNotHidden),

	"b": {[]string{"Name", "Owner", "Size", "Description"}, 2, `
SELECT t.spcname, pg_get_userbyid(t.spcowner),
	CASE WHEN $2::boolean AND has_tablespace_privilege(t.oid, 'CREATE') THEN pg_size_pretty(pg_tablespace_size(t.oid)) END,
	CASE WHEN $2::boolean THEN shobj_description(t.oid, 'pg_tablespace') END
FROM pg_tablespace t
WHERE t.spcname LIKE $1 ESCAPE '\'
ORDER BY 1`},

	"dp": {[]string{"Owner", "Schema", "Type", "Access privileges"}, 4, `
SELECT pg_get_userbyid(d.defaclrole), n.nspname,
	CASE d.defaclobjtype WHEN 'r' THEN 'table' WHEN 'S' THEN 'sequence' WHEN 'f' THEN 'function'
		WHEN 'T' THEN 'type' WHEN 'n' THEN 'schema' ELSE d.defaclobjtype::text END,
	array_to_string(d.defaclacl, E'\n')
FROM pg_default_acl d LEFT JOIN pg_namespace n ON n.oid = d.defaclnamespace
WHERE pg_get_userbyid(d.defaclrole) LIKE $1 ESCAPE '\'
ORDER BY 1, 2, 3`},

	"x": {[]string{"Name", "Version", "Schema", "Description"}, 4, `
SELECT e.extname, e.extversion, n.nspname, d.description
FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace
	LEFT JOIN pg_description d ON d.objoid = e.oid AND d.classoid = 'pg_extension'::regclass AND d.objsubid = 0
WHERE e.extname LIKE $1 ESCAPE '\'
ORDER BY 1`},

	"x+": {[]string{"Extension", "Object type", "Object"}, 3, `
SELECT e.extname, i.type, i.identity
FROM pg_extension e
	JOIN pg_depend d ON d.refclassid = 'pg_extension'::regclass AND d.refobjid = e.oid AND d.deptype = 'e'
	CROSS JOIN LATERAL pg_identify_object(d.classid, d.objid, d.objsubid) i
WHERE e.extname LIKE $1 ESCAPE '\'
ORDER BY 1, 2, 3`},

	"t": {[]string{"Schema", "Name", "Owner", "Size", "Description"}, 2, `
SELECT n.nspname, c.relname, pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p') AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"v": {[]string{"Schema", "Name", "Owner", "Description"}, 2, `
SELECT n.nspname, c.relname, pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('v') AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"m": {[]string{"Schema", "Name", "Owner", "Size", "Description"}, 2, `
SELECT n.nspname, c.relname, pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('m') AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"s": {[]string{"Schema", "Name", "Owner", "Size", "Description"}, 2, `
SELECT n.nspname, c.relname, pg_get_userbyid(c.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(c.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(c.oid, 'pg_class') END
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind = 'S' AND ` + pgNotSystem + ` AND c.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	"f": {[]string{"Schema", "Name", "Result type", "Argument types", "Kind", "Owner", "Language", "Volatility", "Description"}, 5, `
SELECT n.nspname, p.proname, pg_get_function_result(p.oid), pg_get_function_arguments(p.oid),
	CASE p.prokind WHEN 'f' THEN 'function' WHEN 'p' THEN 'procedure' WHEN 'a' THEN 'aggregate' WHEN 'w' THEN 'window' END,
	pg_get_userbyid(p.proowner), l.lanname,
	CASE p.provolatile WHEN 'i' THEN 'immutable' WHEN 's' THEN 'stable' WHEN 'v' THEN 'volatile' END,
	CASE WHEN $2::boolean THEN obj_description(p.oid, 'pg_proc') END
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace JOIN pg_language l ON l.oid = p.prolang
WHERE ` + pgNotSystem + ` AND p.proname LIKE $1 ESCAPE '\'
ORDER BY 1, 2, 4`},

	"u": {[]string{"Role name", "Attributes", "Member of", "Description"}, 3, `
SELECT r.rolname,
	array_to_string(ARRAY[
		CASE WHEN r.rolsuper THEN 'Superuser' END,
		CASE WHEN NOT r.rolinherit THEN 'No inheritance' END,
		CASE WHEN r.rolcreaterole THEN 'Create role' END,
		CASE WHEN r.rolcreatedb THEN 'Create DB' END,
		CASE WHEN NOT r.rolcanlogin THEN 'Cannot login' END,
		CASE WHEN r.rolreplication THEN 'Replication' END,
		CASE WHEN r.rolbypassrls THEN 'Bypass RLS' END,
		CASE WHEN r.rolconnlimit >= 0 THEN 'Connection limit ' || r.rolconnlimit END,
		CASE WHEN r.rolvaliduntil IS NOT NULL THEN 'Valid until ' || r.rolvaliduntil END
	], ', '),
	(SELECT string_agg(g.rolname, ', ' ORDER BY g.rolname)
		FROM pg_auth_members m JOIN pg_roles g ON g.oid = m.roleid WHERE m.member = r.oid),
	CASE WHEN $2::boolean THEN shobj_description(r.oid, 'pg_authid') END
FROM pg_roles r
WHERE r.rolname LIKE $1 ESCAPE '\'
ORDER BY 1`},

	"n": {[]string{"Name", "Owner", "Description"}, 1, `
SELECT n.nspname, pg_get_userbyid(n.nspowner),
	CASE WHEN $2::boolean THEN obj_description(n.oid, 'pg_namespace') END
FROM pg_namespace n
WHERE n.nspname <> 'information_schema' AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
	AND n.nspname LIKE $1 ESCAPE '\'
ORDER BY 1`},

	"i": {[]string{"Schema", "Name", "Table", "Kind", "Owner", "Size", "Description"}, 4, `
SELECT n.nspname, ic.relname, tc.relname,
	CASE WHEN x.indisprimary THEN 'primary key' WHEN x.indisunique THEN 'unique' ELSE 'index' END,
	pg_get_userbyid(ic.relowner),
	CASE WHEN $2::boolean THEN pg_size_pretty(pg_total_relation_size(ic.oid)) END,
	CASE WHEN $2::boolean THEN obj_description(ic.oid, 'pg_class') END
FROM pg_index x JOIN pg_class ic ON ic.oid = x.indexrelid JOIN pg_class tc ON tc.oid = x.indrelid
	JOIN pg_namespace n ON n.oid = ic.relnamespace
WHERE ` + pgNotSystem + ` AND ic.relname LIKE $1 ESCAPE '\'
ORDER BY 1, 2`},

	// \dp: every relation, as psql; functions and schemas only when someone changed their privileges.
	"p": {[]string{"Schema", "Name", "Type", "Access privileges"}, 4, `
SELECT s, nm, kind, acl FROM (
	SELECT n.nspname::text, c.relname::text,
		CASE c.relkind WHEN 'r' THEN 'table' WHEN 'p' THEN 'table' WHEN 'v' THEN 'view'
			WHEN 'm' THEN 'materialized view' WHEN 'S' THEN 'sequence' WHEN 'f' THEN 'foreign table' END,
		array_to_string(c.relacl, E'\n')
	FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f') AND ` + pgNotSystem + `
	UNION ALL
	SELECT n.nspname::text, p.proname::text,
		CASE p.prokind WHEN 'p' THEN 'procedure' WHEN 'a' THEN 'aggregate' ELSE 'function' END,
		array_to_string(p.proacl, E'\n')
	FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
	WHERE p.proacl IS NOT NULL AND ` + pgNotSystem + `
	UNION ALL
	SELECT '', n.nspname::text, 'schema', array_to_string(n.nspacl, E'\n')
	FROM pg_namespace n
	WHERE n.nspacl IS NOT NULL AND n.nspname <> 'information_schema'
		AND n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
) a(s, nm, kind, acl)
WHERE nm LIKE $1 ESCAPE '\'
ORDER BY 1, 2, 3`},
}

func (postgresCatalog) objects(ctx context.Context, q queryer, kind, like string, plus bool) (Listing, error) {
	o, ok := pgObjects[kind]
	if !ok {
		return Listing{}, ErrUnsupported
	}
	n := o.plain
	if m, ok := pgObjects[kind+"+"]; ok && plus { // \dx+ is its own listing
		o, n = m, len(m.columns)
	} else if plus {
		n = len(o.columns)
	}
	args := []any{like}
	if strings.Contains(o.query, "$2") {
		args = append(args, plus)
	}
	out := Listing{Columns: o.columns[:n]}
	err := each(ctx, q, `objects \d`+kind, o.query, args, func(scan func(...any) error) error {
		vals := make([]sql.NullString, len(o.columns))
		ptrs := make([]any, len(vals))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := scan(ptrs...); err != nil {
			return err
		}
		row := make([]string, n)
		for i := range row {
			row[i] = vals[i].String
		}
		out.Rows = append(out.Rows, row)
		return nil
	})
	return out, err
}
