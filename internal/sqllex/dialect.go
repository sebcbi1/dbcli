// Package sqllex splits, classifies and tokenizes SQL text without a parser.
package sqllex

import "strings"

// Dialect selects the lexical rules of one database family.
type Dialect int

const (
	Generic Dialect = iota
	Postgres
	MySQL
	SQLite
	MSSQL  // T-SQL: [bracketed] names, @params, statements without a separator
	Oracle // q'[...]' strings; a PL/SQL block ends at a line holding "/"
)

// DialectFor maps a connection driver name to a dialect. Unknown names give Generic.
func DialectFor(driverName string) Dialect {
	switch strings.ToLower(driverName) {
	case "postgres", "postgresql", "cockroachdb", "yugabytedb", "redshift":
		return Postgres
	case "mysql", "mariadb", "tidb":
		return MySQL
	case "sqlite", "sqlite3":
		return SQLite
	case "mssql", "sqlserver":
		return MSSQL
	case "oracle":
		return Oracle
	}
	return Generic
}

// Env is what the text alone cannot tell the lexer: the dialect, and the
// terminator set by a MySQL DELIMITER line typed earlier in the session.
type Env struct {
	Dialect    Dialect
	Terminator string // "" means ";"
}

func (e Env) terminator() string {
	if e.Terminator == "" {
		return ";"
	}
	return e.Terminator
}
