//go:build integration

package schema

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// objectFixture builds schema dbcli_t and two cluster-wide roles, and drops all three when the test ends,
// also after a failure. The test user is a superuser in the compose image.
func objectFixture(t *testing.T, port int) *connection.Conn {
	t.Helper()
	ctx := context.Background()
	admin := pgConnect(t, port, "dbcli")
	drop := func() {
		for _, st := range []string{"DROP SCHEMA IF EXISTS dbcli_t CASCADE", "DROP SERVER IF EXISTS dbcli_srv CASCADE", "DROP FOREIGN DATA WRAPPER IF EXISTS dbcli_fdw CASCADE", "DROP ROLE IF EXISTS dbcli_test_member", "DROP ROLE IF EXISTS dbcli_test_reader"} {
			if _, err := admin.DB.ExecContext(ctx, st); err != nil {
				t.Errorf("%s: %v", st, err)
			}
		}
	}
	drop()
	t.Cleanup(drop)
	for _, st := range []string{
		"CREATE ROLE dbcli_test_reader NOLOGIN PASSWORD 'dbcli-secret-pw'",
		"CREATE ROLE dbcli_test_member LOGIN IN ROLE dbcli_test_reader CONNECTION LIMIT 3",
		"COMMENT ON ROLE dbcli_test_reader IS 'reads dbcli_t'",
		"CREATE SCHEMA dbcli_t",
		"COMMENT ON SCHEMA dbcli_t IS 'dbcli test schema'",
		"GRANT USAGE ON SCHEMA dbcli_t TO dbcli_test_reader",
		"CREATE TABLE dbcli_t.t (id integer PRIMARY KEY, v text)",
		"GRANT SELECT ON dbcli_t.t TO dbcli_test_reader",
		"CREATE TABLE dbcli_t.plain_t (id integer)",
		"CREATE VIEW dbcli_t.vw AS SELECT id FROM dbcli_t.t",
		"COMMENT ON VIEW dbcli_t.vw IS 'a view'",
		"CREATE MATERIALIZED VIEW dbcli_t.mv AS SELECT id FROM dbcli_t.t",
		"CREATE INDEX t_v_idx ON dbcli_t.t (v)",
		"CREATE UNIQUE INDEX t_v_uniq ON dbcli_t.t (id, v)",
		`CREATE SEQUENCE dbcli_t.a_b`, `CREATE SEQUENCE dbcli_t.axb`, `CREATE SEQUENCE dbcli_t."100%"`,
		`CREATE SEQUENCE dbcli_t."1000"`, `CREATE SEQUENCE dbcli_t."a\b"`, `CREATE SEQUENCE dbcli_t."a\\b"`,
		"COMMENT ON SEQUENCE dbcli_t.a_b IS 'the a_b sequence'",
		"CREATE FUNCTION dbcli_t.add(a integer, b integer) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT a + b'",
		"COMMENT ON FUNCTION dbcli_t.add(integer, integer) IS 'adds'",
		"CREATE PROCEDURE dbcli_t.noop() LANGUAGE sql AS 'SELECT 1'",
		"CREATE DOMAIN dbcli_t.posint AS integer DEFAULT 1 CHECK (VALUE > 0)",
		"COMMENT ON DOMAIN dbcli_t.posint IS 'positive'",
		"CREATE TYPE dbcli_t.mood AS ENUM ('sad', 'ok')",
		"CREATE TYPE dbcli_t.pair AS (a integer, b integer)",
		"CREATE TYPE dbcli_t.irange AS RANGE (subtype = int4)",
		"CREATE TEXT SEARCH CONFIGURATION dbcli_t.cfg (COPY = pg_catalog.simple)",
		"CREATE FOREIGN DATA WRAPPER dbcli_fdw",
		"CREATE SERVER dbcli_srv FOREIGN DATA WRAPPER dbcli_fdw",
		"CREATE FOREIGN TABLE dbcli_t.ft (x integer) SERVER dbcli_srv",
		"ALTER DEFAULT PRIVILEGES IN SCHEMA dbcli_t GRANT SELECT ON TABLES TO dbcli_test_reader",
	} {
		if _, err := admin.DB.ExecContext(ctx, st); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
	}
	return admin
}

// inSchema returns the rows whose first column is dbcli_t, as their second column (the name).
func inSchema(l Listing) []string {
	var out []string
	for _, r := range l.Rows {
		if r[0] == "dbcli_t" {
			out = append(out, r[1])
		}
	}
	return out
}

func column(l Listing, name string) int {
	return slices.Index(l.Columns, name)
}

// rowOf finds the row whose column col equals want.
func rowOf(t *testing.T, l Listing, col int, want string) []string {
	t.Helper()
	for _, r := range l.Rows {
		if r[col] == want {
			return r
		}
	}
	t.Fatalf("no row with %q in column %d of %v", want, col, l.Rows)
	return nil
}

// TestPostgresObjects covers \ds \df \du \dn \di \dp on both servers (Success 12, 15, 16, 17 of the amendment).
func TestPostgresObjects(t *testing.T) {
	for _, srv := range []struct {
		name string
		port int
	}{{"pg14", 54314}, {"latest", 54399}} {
		t.Run(srv.name, func(t *testing.T) {
			ctx := context.Background()
			c := objectFixture(t, srv.port)
			list := func(kind, pattern string, plus bool) Listing {
				t.Helper()
				l, err := Objects(ctx, c, kind, "", pattern, plus)
				if err != nil {
					t.Fatalf(`\d%s %s: %v`, kind, pattern, err)
				}
				return l
			}

			t.Run("sequences", func(t *testing.T) {
				l := list("s", "", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				want := []string{"1000", "100%", "a\\\\b", "a\\b", "a_b", "axb"}
				got := inSchema(l)
				slices.Sort(got)
				slices.Sort(want)
				if !slices.Equal(got, want) {
					t.Errorf("sequences %q, want %q", got, want)
				}
				// % _ and \ match only themselves; * and ? are the wildcards.
				for pat, want := range map[string][]string{
					"a_b": {"a_b"}, "100%": {"100%"}, `a\b`: {`a\b`}, `a\\b`: {`a\\b`}, "a?b": {`a\b`, "a_b", "axb"}, "a*": {`a\\b`, `a\b`, "a_b", "axb"},
				} {
					got := inSchema(list("s", pat, false))
					slices.Sort(got)
					slices.Sort(want)
					if !slices.Equal(got, want) {
						t.Errorf("pattern %q lists %q, want %q", pat, got, want)
					}
				}
				p := list("s", "a_b", true)
				if !slices.Equal(p.Columns, []string{"Schema", "Name", "Owner", "Size", "Description"}) {
					t.Errorf("plus columns %v", p.Columns)
				}
				r := rowOf(t, p, column(p, "Name"), "a_b")
				if r[2] != "dbcli" || r[3] == "" || r[4] != "the a_b sequence" {
					t.Errorf("a_b plus row %q", r)
				}
				if plain := rowOf(t, list("s", "a_b", false), 1, "a_b"); len(plain) != 2 {
					t.Errorf("plain row %q", plain)
				}
			})

			t.Run("schema pattern", func(t *testing.T) {
				for schemaPat, want := range map[string]int{"dbcli_t": 1, "dbcli_*": 1, "dbcli_?": 1, "dbcli": 0, "other": 0} {
					l, err := Objects(ctx, c, "s", schemaPat, "a_b", false)
					if err != nil || len(l.Rows) != want {
						t.Errorf("schema %q: %d rows, want %d (%v)", schemaPat, len(l.Rows), want, err)
					}
				}
				if _, err := Objects(ctx, c, "u", "x", "", false); err == nil {
					t.Error(`\du took a schema part`)
				}
			})

			t.Run("functions", func(t *testing.T) {
				l := list("f", "", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name", "Result type", "Argument types", "Kind"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				add := rowOf(t, l, 1, "add")
				if add[2] != "integer" || add[3] != "a integer, b integer" || add[4] != "function" {
					t.Errorf("add row %q", add)
				}
				if noop := rowOf(t, l, 1, "noop"); noop[4] != "procedure" {
					t.Errorf("noop row %q", noop)
				}
				p := list("f", "add", true)
				r := rowOf(t, p, 1, "add")
				if r[5] != "dbcli" || r[6] != "sql" || r[7] != "immutable" || r[8] != "adds" {
					t.Errorf("add plus row %q (columns %v)", r, p.Columns)
				}
				for _, r := range l.Rows {
					if r[0] == "pg_catalog" || r[0] == "information_schema" {
						t.Errorf("system function %q listed", r)
					}
				}
			})

			t.Run("roles", func(t *testing.T) {
				l := list("u", "dbcli_test_*", false)
				if !slices.Equal(l.Columns, []string{"Role name", "Attributes", "Member of"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				reader, member := rowOf(t, l, 0, "dbcli_test_reader"), rowOf(t, l, 0, "dbcli_test_member")
				if !strings.Contains(reader[1], "Cannot login") || reader[2] != "" {
					t.Errorf("reader row %q", reader)
				}
				if !strings.Contains(member[1], "Connection limit 3") || member[2] != "dbcli_test_reader" {
					t.Errorf("member row %q", member)
				}
				p := list("u", "dbcli_test_reader", true)
				if r := rowOf(t, p, 0, "dbcli_test_reader"); r[3] != "reads dbcli_t" {
					t.Errorf("reader plus row %q", r)
				}
				// Success 16: the password never shows, in any column of any role.
				for _, r := range list("u", "", true).Rows {
					for _, cell := range r {
						if strings.Contains(cell, "dbcli-secret-pw") || strings.Contains(cell, "SCRAM-SHA") || strings.Contains(cell, "md5") {
							t.Errorf("a password-like value in %q", r)
						}
					}
				}
			})

			t.Run("schemas", func(t *testing.T) {
				l := list("n", "", false)
				if !slices.Equal(l.Columns, []string{"Name"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				var names []string
				for _, r := range l.Rows {
					names = append(names, r[0])
				}
				for _, w := range []string{"dbcli_t", "public"} {
					if !slices.Contains(names, w) {
						t.Errorf("schema %s missing from %q", w, names)
					}
				}
				for _, n := range names {
					if n == "information_schema" || strings.HasPrefix(n, "pg_toast") || strings.HasPrefix(n, "pg_temp") {
						t.Errorf("hidden schema %s listed", n)
					}
				}
				p := list("n", "dbcli_t", true)
				if r := rowOf(t, p, 0, "dbcli_t"); r[1] != "dbcli" || r[2] != "dbcli test schema" {
					t.Errorf("dbcli_t plus row %q", r)
				}
			})

			t.Run("indexes", func(t *testing.T) {
				l := list("i", "t_*", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name", "Table", "Kind"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				want := map[string]string{"t_pkey": "primary key", "t_v_idx": "index", "t_v_uniq": "unique"}
				got := map[string]string{}
				for _, r := range l.Rows {
					if r[0] == "dbcli_t" {
						if r[2] != "t" {
							t.Errorf("index %s is on %s", r[1], r[2])
						}
						got[r[1]] = r[3]
					}
				}
				if len(got) != len(want) {
					t.Errorf("indexes %v, want %v", got, want)
				}
				for n, k := range want {
					if got[n] != k {
						t.Errorf("index %s is %q, want %q", n, got[n], k)
					}
				}
				p := list("i", "t_pkey", true)
				if r := rowOf(t, p, 1, "t_pkey"); r[4] != "dbcli" || r[5] == "" {
					t.Errorf("t_pkey plus row %q", r)
				}
			})

			t.Run("tables views materialized views", func(t *testing.T) {
				if r := rowOf(t, list("t", "t", true), 1, "t"); r[0] != "dbcli_t" || r[2] != "dbcli" || r[3] == "" {
					t.Errorf("t plus row %q", r)
				}
				if l := list("t", "*", false); !slices.Equal(l.Columns, []string{"Schema", "Name"}) {
					t.Errorf("plain \\dt columns %v", l.Columns)
				}
				for _, l := range list("t", "*", true).Rows {
					if l[1] == "vw" || l[1] == "mv" {
						t.Errorf("a view in the table list: %q", l)
					}
				}
				if r := rowOf(t, list("v", "vw", true), 1, "vw"); r[0] != "dbcli_t" || r[2] != "dbcli" || r[3] != "a view" {
					t.Errorf("vw plus row %q", r)
				}
				if r := rowOf(t, list("m", "mv", true), 1, "mv"); r[0] != "dbcli_t" || r[2] != "dbcli" || r[3] == "" {
					t.Errorf("mv plus row %q", r)
				}
			})

			t.Run("every kind", func(t *testing.T) {
				other := list("other", "*", false)
				if !slices.Equal(other.Columns, []string{"Schema", "Name", "Type"}) {
					t.Errorf("other columns %v", other.Columns)
				}
				for name, typ := range map[string]string{"a_b": "sequence", "posint": "domain", "mood": "enum", "pair": "composite type", "irange": "range type", "cfg": "text search configuration"} {
					// a range type has a constructor function of the same name
					if !slices.ContainsFunc(other.Rows, func(r []string) bool { return r[0] == "dbcli_t" && r[1] == name && r[2] == typ }) {
						t.Errorf("no %s row of type %q in %q", name, typ, other.Rows)
					}
				}
				for _, r := range other.Rows {
					if r[1] == "t" || r[1] == "vw" || r[1] == "ft" {
						t.Errorf("a relation in the other kinds: %q", r)
					}
				}
				all := list("all", "*", true)
				if !slices.Equal(all.Columns, []string{"Schema", "Name", "Type", "Owner", "Size", "Description"}) {
					t.Errorf("all columns %v", all.Columns)
				}
				for name, typ := range map[string]string{"t": "table", "vw": "view", "mv": "materialized view", "ft": "foreign table", "a_b": "sequence", "posint": "domain"} {
					if !slices.ContainsFunc(all.Rows, func(r []string) bool { return r[1] == name && r[2] == typ && r[3] == "dbcli" }) {
						t.Errorf("no %s row of type %q owned by dbcli in %q", name, typ, all.Rows)
					}
				}
				if r := rowOf(t, list("all", "vw", true), 1, "vw"); r[5] != "a view" {
					t.Errorf("vw description %q", r)
				}
			})

			t.Run("privileges", func(t *testing.T) {
				l := list("p", "", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name", "Type", "Access privileges"}) {
					t.Errorf("columns %v", l.Columns)
				}
				tt := rowOf(t, l, 1, "t")
				if tt[0] != "dbcli_t" || tt[2] != "table" || !strings.Contains(tt[3], "dbcli_test_reader=r/dbcli") {
					t.Errorf("t row %q", tt)
				}
				if pt := rowOf(t, list("p", "plain_t", false), 1, "plain_t"); pt[3] != "" {
					t.Errorf("a table with default privileges shows %q", pt[3])
				}
				if s := rowOf(t, list("p", "dbcli_t", false), 1, "dbcli_t"); s[2] != "schema" || !strings.Contains(s[3], "dbcli_test_reader=U/dbcli") {
					t.Errorf("schema row %q", s)
				}
			})

			t.Run("domains", func(t *testing.T) {
				l := list("D", "", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name", "Base type", "Default", "Check"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				r := rowOf(t, l, 1, "posint")
				if r[0] != "dbcli_t" || r[2] != "integer" || r[3] != "1" || r[4] != "CHECK (VALUE > 0)" {
					t.Errorf("posint row %q", r)
				}
				if p := rowOf(t, list("D", "posint", true), 1, "posint"); p[5] != "dbcli" || p[6] != "positive" {
					t.Errorf("posint plus row %q", p)
				}
			})

			t.Run("foreign tables", func(t *testing.T) {
				l := list("E", "", false)
				if !slices.Equal(l.Columns, []string{"Schema", "Name", "Server"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				if r := rowOf(t, l, 1, "ft"); r[0] != "dbcli_t" || r[2] != "dbcli_srv" {
					t.Errorf("ft row %q", r)
				}
				if p := rowOf(t, list("E", "ft", true), 1, "ft"); p[3] != "dbcli" || p[4] == "" {
					t.Errorf("ft plus row %q", p)
				}
			})

			t.Run("text search", func(t *testing.T) {
				l := list("F", "", false)
				if r := rowOf(t, l, 1, "cfg"); r[0] != "dbcli_t" || r[2] != "default" {
					t.Errorf("cfg row %q", r)
				}
				rowOf(t, l, 1, "english") // the built-in configurations are listed, as psql does
			})

			t.Run("types", func(t *testing.T) {
				l := list("T", "", false)
				want := map[string]string{"mood": "enum", "pair": "composite", "irange": "range", "posint": "domain"}
				got := map[string]string{}
				for _, r := range l.Rows {
					if r[0] == "dbcli_t" {
						got[r[1]] = r[2]
					}
					if r[0] == "pg_catalog" {
						t.Errorf("system type %q listed by \\dT", r)
					}
				}
				for n, k := range want {
					if got[n] != k {
						t.Errorf("type %s is %q, want %q (all %v)", n, got[n], k, got)
					}
				}
				for n := range got { // no array types (_mood), no table row types (t, plain_t)
					if strings.HasPrefix(n, "_") || n == "t" || n == "plain_t" {
						t.Errorf("type %s should be hidden", n)
					}
				}
				if r := rowOf(t, list("TS", "int4", false), 1, "int4"); r[0] != "pg_catalog" || r[2] != "base" {
					t.Errorf("int4 row %q", r)
				}
			})

			t.Run("tablespaces", func(t *testing.T) {
				l := list("b", "", false)
				if !slices.Equal(l.Columns, []string{"Name", "Owner"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				rowOf(t, l, 0, "pg_default")
				rowOf(t, l, 0, "pg_global")
				if p := rowOf(t, list("b", "pg_default", true), 0, "pg_default"); p[2] == "" {
					t.Errorf("pg_default plus row %q", p)
				}
			})

			t.Run("default privileges", func(t *testing.T) {
				l := list("dp", "", false)
				if !slices.Equal(l.Columns, []string{"Owner", "Schema", "Type", "Access privileges"}) {
					t.Errorf("columns %v", l.Columns)
				}
				r := rowOf(t, l, 1, "dbcli_t")
				if r[0] != "dbcli" || r[2] != "table" || !strings.Contains(r[3], "dbcli_test_reader=r/dbcli") {
					t.Errorf("dbcli_t row %q", r)
				}
			})

			t.Run("extensions", func(t *testing.T) {
				l := list("x", "plpgsql", false)
				if !slices.Equal(l.Columns, []string{"Name", "Version", "Schema", "Description"}) {
					t.Errorf("plain columns %v", l.Columns)
				}
				if r := rowOf(t, l, 0, "plpgsql"); r[2] != "pg_catalog" || r[3] == "" {
					t.Errorf("plpgsql row %q", r)
				}
				m := list("x", "plpgsql", true) // + lists the members, one row each
				if !slices.Equal(m.Columns, []string{"Extension", "Object type", "Object"}) {
					t.Errorf("member columns %v", m.Columns)
				}
				found := false
				for _, r := range m.Rows {
					found = found || (r[0] == "plpgsql" && r[1] == "function" && strings.Contains(r[2], "plpgsql_call_handler"))
				}
				if !found {
					t.Errorf("plpgsql_call_handler is not a member in %v", m.Rows)
				}
			})

			// Success 17: the pool sees committed state, so a sequence made in an open transaction waits for COMMIT.
			t.Run("transaction", func(t *testing.T) {
				for _, st := range []string{"BEGIN", "CREATE SEQUENCE dbcli_t.in_txn"} {
					if _, err := c.Session.ExecContext(ctx, st); err != nil {
						t.Fatal(err)
					}
				}
				if got := inSchema(list("s", "in_txn", false)); len(got) != 0 {
					t.Errorf("uncommitted sequence listed: %q", got)
				}
				if _, err := c.Session.ExecContext(ctx, "COMMIT"); err != nil {
					t.Fatal(err)
				}
				if got := inSchema(list("s", "in_txn", false)); !slices.Equal(got, []string{"in_txn"}) {
					t.Errorf("committed sequence: %q", got)
				}
			})

			if _, err := Objects(ctx, c, "zz", "", "", false); err == nil {
				t.Error("an unknown kind did not fail")
			}
		})
	}
}
