//go:build integration

package schema

import (
	"context"
	"strings"
	"testing"
)

// Each definition runs back on the server: create the objects, read their DDL, drop the schema, run the DDL, read it again.
func TestPostgresDefinitionsRoundTrip(t *testing.T) {
	for _, srv := range []struct {
		name string
		port int
	}{{"pg14", 54314}, {"latest", 54399}} {
		t.Run(srv.name, func(t *testing.T) {
			ctx := context.Background()
			c := pgConnect(t, srv.port, "dbcli")
			reset := func() {
				if _, err := c.DB.ExecContext(ctx, "DROP SCHEMA IF EXISTS dbcli_rt CASCADE"); err != nil {
					t.Error(err)
				}
			}
			dropFDW := func() {
				for _, st := range []string{"DROP SERVER IF EXISTS dbcli_srv_rt CASCADE", "DROP FOREIGN DATA WRAPPER IF EXISTS dbcli_fdw_rt CASCADE"} {
					if _, err := c.DB.ExecContext(ctx, st); err != nil {
						t.Error(err)
					}
				}
			}
			reset()
			dropFDW()
			t.Cleanup(func() { reset(); dropFDW() })
			// names in dependency order: what the DDL of one needs comes before it
			order := []string{"mood", "pair", "irange", "posint", "ser", "parent", "child", "ft", "vw", "mv", "add_one", "child_name_idx"}
			setup := []string{
				"CREATE SCHEMA dbcli_rt",
				"CREATE TYPE dbcli_rt.mood AS ENUM ('sad', 'it''s ok', 'happy')",
				"CREATE TYPE dbcli_rt.pair AS (a integer, b text)",
				"CREATE TYPE dbcli_rt.irange AS RANGE (SUBTYPE = integer)",
				"CREATE DOMAIN dbcli_rt.posint AS integer DEFAULT 1 NOT NULL CONSTRAINT positive CHECK (VALUE > 0)",
				"CREATE SEQUENCE dbcli_rt.ser AS integer START WITH 5 INCREMENT BY 2 MINVALUE 1 MAXVALUE 1000 CACHE 3 CYCLE",
				"CREATE TABLE dbcli_rt.parent (id integer PRIMARY KEY, code text NOT NULL UNIQUE)",
				`CREATE TABLE dbcli_rt.child (
					id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
					parent_id integer NOT NULL REFERENCES dbcli_rt.parent (id) ON DELETE CASCADE,
					name text DEFAULT 'x' NOT NULL,
					"Odd Col" numeric(10, 2) CHECK ("Odd Col" > 0),
					twice integer GENERATED ALWAYS AS (parent_id * 2) STORED,
					mood dbcli_rt.mood,
					CONSTRAINT child_name_len CHECK (length(name) < 40))`,
				"CREATE INDEX child_name_idx ON dbcli_rt.child (name) WHERE name <> ''",
				"CREATE FOREIGN DATA WRAPPER dbcli_fdw_rt",
				"CREATE SERVER dbcli_srv_rt FOREIGN DATA WRAPPER dbcli_fdw_rt",
				"CREATE FOREIGN TABLE dbcli_rt.ft (id integer, \"Odd\" text) SERVER dbcli_srv_rt",
				"CREATE VIEW dbcli_rt.vw AS SELECT id, name FROM dbcli_rt.child",
				"CREATE MATERIALIZED VIEW dbcli_rt.mv AS SELECT id FROM dbcli_rt.parent",
				"CREATE FUNCTION dbcli_rt.add_one(i integer) RETURNS integer LANGUAGE sql IMMUTABLE AS $$ SELECT i + 1 $$",
			}
			for _, st := range setup {
				if _, err := c.DB.ExecContext(ctx, st); err != nil {
					t.Fatalf("%s: %v", st, err)
				}
			}
			read := func() map[string][]string {
				t.Helper()
				m := map[string][]string{}
				for _, n := range order {
					d, err := Definitions(ctx, c, "dbcli_rt", n)
					if err != nil || len(d) == 0 {
						t.Fatalf("definitions of %s: %v, %q", n, err, d)
					}
					m[n] = d
				}
				return m
			}
			first := read()
			if tbl := first["child"][0]; !strings.HasPrefix(tbl, "-- built by dbcli from the catalog:") ||
				!strings.Contains(tbl, "CONSTRAINT child_name_len CHECK") || !strings.Contains(tbl, "CREATE INDEX child_name_idx") {
				t.Errorf("child DDL lacks its label, CHECK or index:\n%s", tbl)
			}
			if v := first["vw"][0]; !strings.HasPrefix(v, "CREATE VIEW dbcli_rt.vw AS\n") {
				t.Errorf("view DDL %q", v)
			}
			if ft := first["ft"][0]; !strings.Contains(ft, "CREATE FOREIGN TABLE dbcli_rt.ft") || !strings.Contains(ft, "SERVER dbcli_srv_rt;") {
				t.Errorf("foreign table DDL:\n%s", ft)
			}
			reset()
			for _, n := range order {
				if n == "child_name_idx" { // part of the child table's DDL
					continue
				}
				for _, d := range first[n] {
					if _, err := c.DB.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS dbcli_rt"); err != nil {
						t.Fatal(err)
					}
					if _, err := c.DB.ExecContext(ctx, d); err != nil {
						t.Fatalf("running the DDL of %s: %v\n%s", n, err, d)
					}
				}
			}
			second := read()
			for _, n := range order {
				if strings.Join(first[n], "\n") != strings.Join(second[n], "\n") {
					t.Errorf("%s changed over a round trip:\n%s\n---\n%s", n, strings.Join(first[n], "\n"), strings.Join(second[n], "\n"))
				}
			}
		})
	}
}

// A name that holds no object gives no DDL, and a hostile name is a bind value.
func TestPostgresDefinitionsNone(t *testing.T) {
	c := pgConnect(t, 54399, "dbcli")
	for _, name := range []string{"no_such_object", `x'; DROP TABLE y; --`} {
		if d, err := Definitions(context.Background(), c, "public", name); err != nil || len(d) != 0 {
			t.Errorf("%q: %q, %v", name, d, err)
		}
	}
}
