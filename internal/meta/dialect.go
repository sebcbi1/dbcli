package meta

// dialect is the one switch on Deps.Driver; a new driver adds a case.
type dialect struct {
	fold     bool // PostgreSQL: unquoted names fold to lower case, then match exactly
	pathOnly bool // a list without a schema part shows the search path only (PostgreSQL)
	needsDB  bool // MySQL: an empty scope means no database is selected
	file     bool // SQLite: the database is a file and there are no users
}

func dialectOf(driver string) dialect {
	switch driver {
	case "postgres", "cockroachdb", "yugabytedb", "redshift":
		return dialect{fold: true, pathOnly: true}
	case "mysql", "tidb":
		return dialect{needsDB: true}
	case "mssql":
		return dialect{pathOnly: true}
	case "sqlite":
		return dialect{file: true}
	}
	return dialect{} // unknown drivers: exact, then case-insensitive
}
