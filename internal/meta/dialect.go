package meta

// dialect is the one switch on Deps.Driver; a new driver adds a case.
type dialect struct {
	fold     bool // PostgreSQL: unquoted names fold to lower case, then match exactly
	pathOnly bool // a list without a schema part shows the search path only (PostgreSQL)
	needsDB  bool // MySQL: an empty scope means no database is selected
}

func dialectOf(driver string) dialect {
	switch driver {
	case "postgres":
		return dialect{fold: true, pathOnly: true}
	case "mysql":
		return dialect{needsDB: true}
	}
	return dialect{} // sqlite and unknown drivers: exact, then case-insensitive
}
