package schema

import (
	"context"
	"database/sql"
	"strings"
)

func init() { definitionCatalogs["mysql"] = mysqlCatalog{} }

// mysqlKindsQuery says what an object called schema.name is: no user table, no authentication column.
const mysqlKindsQuery = `
SELECT CASE table_type WHEN 'VIEW' THEN 'VIEW' WHEN 'SEQUENCE' THEN 'SEQUENCE' ELSE 'TABLE' END
	FROM information_schema.tables WHERE table_schema = ? AND table_name = ?
UNION ALL SELECT routine_type FROM information_schema.routines WHERE routine_schema = ? AND routine_name = ?
UNION ALL SELECT 'TRIGGER' FROM information_schema.triggers WHERE trigger_schema = ? AND trigger_name = ?
UNION ALL SELECT 'EVENT' FROM information_schema.events WHERE event_schema = ? AND event_name = ?`

// definitions is SHOW CREATE <kind> for each object called schemaName.name (SPEC-meta-commands.md, amendment
// 2026-12-10). The kind and the spelling of the name come from information_schema, never from the user's text:
// SHOW CREATE takes no bind value, so the name is quoted with backticks and inner backticks doubled.
func (mysqlCatalog) definitions(ctx context.Context, q queryer, schemaName, name string) ([]string, error) {
	var kinds []string
	err := each(ctx, q, "definitions kinds", mysqlKindsQuery,
		[]any{schemaName, name, schemaName, name, schemaName, name, schemaName, name}, func(scan func(...any) error) error {
			var k string
			if err := scan(&k); err != nil {
				return err
			}
			kinds = append(kinds, k)
			return nil
		})
	if err != nil {
		return nil, err
	}
	ident := "`" + strings.ReplaceAll(schemaName, "`", "``") + "`.`" + strings.ReplaceAll(name, "`", "``") + "`"
	var out []string
	for _, k := range kinds { // k is one of six words information_schema gave
		rows, err := q.QueryContext(ctx, "SHOW CREATE "+k+" "+ident)
		if err != nil {
			return nil, err
		}
		ddl, err := createColumn(rows)
		if err != nil {
			return nil, err
		}
		if ddl != "" {
			out = append(out, ddl+";")
		}
	}
	return out, nil
}

// createColumn reads the "Create ..." column (a trigger's is "SQL Original Statement") of the one row a SHOW CREATE returns; NULL (no privilege on a
// routine body) is "".
func createColumn(rows *sql.Rows) (string, error) {
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return "", err
	}
	at := -1
	for i, c := range cols {
		if strings.HasPrefix(c, "Create ") || c == "SQL Original Statement" { // the trigger's column has another name
			at = i
		}
	}
	if at < 0 || !rows.Next() {
		return "", rows.Err()
	}
	vals := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		return "", err
	}
	return vals[at].String, rows.Err()
}
