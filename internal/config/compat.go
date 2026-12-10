package config

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// compatSection reads the psql/mysql client variables for the resolved driver
// only. They rank below [main], so they only fill gaps.
func compatSection(driver *string, getenv func(string) string) (Section, error) {
	var s Section
	if driver == nil {
		return s, nil
	}
	str := func(k string) *string {
		if v := getenv(k); v != "" {
			return &v
		}
		return nil
	}
	var err error
	switch *driver {
	case "postgres":
		s.Host, s.User, s.Password, s.Database = str("PGHOST"), str("PGUSER"), str("PGPASSWORD"), str("PGDATABASE")
		s.SSLMode, s.SSLCA = str("PGSSLMODE"), str("PGSSLROOTCERT")
		s.SSLCert, s.SSLKey = str("PGSSLCERT"), str("PGSSLKEY")
		s.Port, err = envPort("PGPORT", getenv)
	case "mysql":
		s.Host, s.Password = str("MYSQL_HOST"), str("MYSQL_PWD")
		s.Port, err = envPort("MYSQL_TCP_PORT", getenv)
	}
	return s, err
}

// schemes maps a URL scheme to its driver; the drivers register the same names.
var schemes = map[string]string{
	"postgres": "postgres", "postgresql": "postgres", "mysql": "mysql", "mariadb": "mysql", "tidb": "tidb",
	"cockroachdb": "cockroachdb", "cockroach": "cockroachdb", "crdb": "cockroachdb",
	"yugabytedb": "yugabytedb", "yugabyte": "yugabytedb", "redshift": "redshift",
	"mssql": "mssql", "sqlserver": "mssql",
	"cassandra": "cassandra", "clickhouse": "clickhouse",
	"bigquery": "bigquery", "snowflake": "snowflake", "vertica": "vertica", "oracle": "oracle",
}

var sqliteSuffixes = []string{".db", ".db3", ".sqlite", ".sqlite3"}

// parseTarget reads a positional argument that is not a profile name: a URL,
// a sqlite: form, :memory: or a file with a SQLite extension. ok is false when
// the argument is none of these.
func parseTarget(arg string) (s Section, ok bool, err error) {
	sqlite := func(path string) (Section, bool, error) {
		d := "sqlite"
		return Section{Driver: &d, Database: &path}, true, nil
	}
	lower := strings.ToLower(arg)
	switch {
	case strings.HasPrefix(lower, "sqlite://"):
		rest := arg[len("sqlite://"):]
		if !strings.HasPrefix(rest, "/") {
			return s, false, fmt.Errorf("sqlite URL %q has a host; use sqlite:relative.db or sqlite:///absolute/path.db", arg)
		}
		// shortcut: sqlite:///C:/x.db gives /C:/x.db on Windows; fix when the Windows runner covers it.
		return sqlite(rest)
	case strings.HasPrefix(lower, "sqlite:"):
		return sqlite(arg[len("sqlite:"):])
	case strings.Contains(arg, "://"):
		return parseURL(arg)
	case arg == ":memory:":
		return sqlite(arg)
	}
	for _, suf := range sqliteSuffixes {
		if strings.HasSuffix(lower, suf) {
			return sqlite(arg)
		}
	}
	return s, false, nil
}

// parseURL never puts the URL text in an error: it may hold a password.
func parseURL(arg string) (Section, bool, error) {
	var s Section
	u, err := url.Parse(arg)
	if err != nil {
		return s, false, fmt.Errorf("the connection URL argument is not a valid URL (check that special characters in the password are percent-encoded)")
	}
	driver, ok := schemes[strings.ToLower(u.Scheme)]
	if !ok {
		known := append(slices.Sorted(maps.Keys(schemes)), "sqlite")
		return s, false, fmt.Errorf("unknown URL scheme %q (known: %s)", u.Scheme, strings.Join(known, ", "))
	}
	s.Driver = &driver
	if u.User != nil {
		if n := u.User.Username(); n != "" {
			s.User = &n
		}
		if p, set := u.User.Password(); set {
			s.Password = &p
		}
	}
	if h := u.Hostname(); h != "" {
		s.Host = &h
	}
	if p := u.Port(); p != "" {
		n, err := envPort("URL port", func(string) string { return p })
		if err != nil {
			return s, false, err
		}
		s.Port = n
	}
	if db := strings.TrimPrefix(u.Path, "/"); db != "" {
		s.Database = &db
	}
	// An unknown parameter is an error: a silently ignored typo could drop TLS.
	fields := map[string]**string{"sslmode": &s.SSLMode, "sslrootcert": &s.SSLCA, "sslcert": &s.SSLCert, "sslkey": &s.SSLKey,
		"warehouse": &s.Warehouse, "role": &s.Role}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return s, false, errors.New("the connection URL's query string is not valid")
	}
	for k, v := range q {
		f, ok := fields[k]
		if !ok {
			return s, false, fmt.Errorf("unknown URL parameter %q (known: sslmode, sslrootcert, sslcert, sslkey, warehouse, role)", k)
		}
		if len(v) > 1 {
			return s, false, fmt.Errorf("URL parameter %q is given twice", k)
		}
		*f = &v[0]
	}
	return s, true, nil
}

// expandURL replaces the url key by the keys it stands for. A key set beside
// url wins over the same part of the url (so a password can stay out of it).
func expandURL(s Section) (Section, error) {
	if s.URL == nil {
		return s, nil
	}
	t, ok, err := parseTarget(*s.URL)
	if err != nil {
		return s, err
	}
	if !ok {
		return s, errors.New("not a connection URL (use postgres://, mysql://, sqlite:, :memory: or a file ending in .db)")
	}
	s.URL = nil
	overlay(&t, s)
	return t, nil
}
