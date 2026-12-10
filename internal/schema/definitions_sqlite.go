package schema

import (
	"context"
	"strings"
)

func init() { definitionCatalogs["sqlite"] = sqliteCatalog{} }

// definitions is the sql column of sqlite_master: the statement the user ran, exact. A table brings the
// indexes and triggers made on it (their tbl_name is the table); automatic indexes have no sql and are left out.
func (sqliteCatalog) definitions(ctx context.Context, q queryer, schemaName, name string) ([]string, error) {
	master := "sqlite_master"
	if schemaName != "" && schemaName != "main" { // an attached database; the name came from the snapshot
		master = `"` + strings.ReplaceAll(schemaName, `"`, `""`) + `".sqlite_master`
	}
	var out []string
	err := each(ctx, q, "definitions", `SELECT sql FROM `+master+` WHERE (name = ?1 OR tbl_name = ?1) AND sql IS NOT NULL
ORDER BY CASE type WHEN 'table' THEN 0 WHEN 'view' THEN 0 ELSE 1 END, type, name`, []any{name}, func(scan func(...any) error) error {
		var s string
		if err := scan(&s); err != nil {
			return err
		}
		out = append(out, s+";")
		return nil
	})
	return out, err
}
