package sqllex

// shortcut: one keyword set for all dialects, add per-dialect lists when a user sees a wrong colour
var keywordList = []string{
	"ADD", "ALL", "ALTER", "ANALYZE", "AND", "ANY", "AS", "ASC", "ATOMIC", "ATTACH",
	"AUTO_INCREMENT", "AUTOINCREMENT", "BEFORE", "BEGIN", "BETWEEN", "BIGINT", "BOOLEAN", "BOTH", "BY",
	"CALL", "CASCADE", "CASE", "CAST", "CHAR", "CHARACTER", "CHARACTERISTICS", "CHECK", "CLUSTER",
	"COLLATE", "COLUMN", "COMMENT", "COMMIT", "CONFLICT", "CONSTRAINT", "COPY", "CREATE", "CROSS",
	"CURRENT_DATE", "CURRENT_TIME", "CURRENT_TIMESTAMP", "DATABASE", "DATE", "DEALLOCATE", "DECIMAL",
	"DECLARE", "DEFAULT", "DEFERRABLE", "DELETE", "DELIMITER", "DESC", "DESCRIBE", "DETACH", "DISCARD",
	"DISTINCT", "DO", "DOUBLE", "DROP", "EACH", "ELSE", "END", "ESCAPE", "EXCEPT", "EXECUTE", "EXISTS",
	"EXPLAIN", "FALSE", "FETCH", "FILTER", "FIRST", "FLOAT", "FOR", "FOREIGN", "FROM", "FULL", "FUNCTION",
	"GRANT", "GROUP", "HAVING", "IF", "IGNORE", "ILIKE", "IN", "INDEX", "INNER", "INSERT", "INSTEAD",
	"INT", "INTEGER", "INTERSECT", "INTERVAL", "INTO", "IS", "ISNULL", "JOIN", "KEY", "LANGUAGE", "LAST",
	"LATERAL", "LEADING", "LEFT", "LIKE", "LIMIT", "LOCK", "MATERIALIZED", "MERGE", "NATURAL", "NOT",
	"NOTHING", "NOTNULL", "NULL", "NULLS", "NUMERIC", "OF", "OFFSET", "ON", "ONLY", "OPTIMIZE", "OR",
	"ORDER", "OUTER", "OVER", "PARTITION", "PRAGMA", "PRIMARY", "PROCEDURE", "READ", "RECURSIVE",
	"REFERENCES", "REINDEX", "RELEASE", "RENAME", "REPLACE", "RESET", "RESTRICT", "RETURNING", "RETURNS",
	"REVOKE", "RIGHT", "ROLLBACK", "ROW", "ROWS", "SAVEPOINT", "SCHEMA", "SELECT", "SEQUENCE", "SESSION",
	"SET", "SHOW", "SMALLINT", "SOME", "START", "TABLE", "TEMP", "TEMPORARY", "TEXT", "THEN", "TIME",
	"TIMESTAMP", "TO", "TRAILING", "TRANSACTION", "TRIGGER", "TRUE", "TRUNCATE", "UNION", "UNIQUE",
	"UNSIGNED", "UPDATE", "USE", "USING", "VACUUM", "VALUES", "VARCHAR", "VIEW", "WHEN", "WHERE",
	"WINDOW", "WITH", "WITHOUT", "WORK", "WRITE",
}

var keywords = func() map[string]bool {
	m := make(map[string]bool, len(keywordList))
	for _, k := range keywordList {
		if len(k) > 24 {
			panic("keyword longer than IsKeyword's buffer: " + k)
		}
		m[k] = true
	}
	return m
}()

// IsKeyword reports whether word (ASCII letters in any case) is in the shared keyword set.
// It folds ASCII only, as PostgreSQL does for keywords, and allocates nothing.
func IsKeyword(word string) bool {
	var buf [24]byte // longer than any keyword
	if len(word) > len(buf) {
		return false
	}
	for i := 0; i < len(word); i++ {
		c := word[i]
		if 'a' <= c && c <= 'z' {
			c -= 'a' - 'A'
		}
		buf[i] = c
	}
	return keywords[string(buf[:len(word)])]
}
