//go:build integration

package schema

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
)

func pgConnect(t *testing.T, port int, db string) *connection.Conn {
	t.Helper()
	c, err := connection.Connect(context.Background(), config.Settings{Driver: "postgres", Host: "127.0.0.1", Port: port,
		User: "dbcli", Password: "dbcli-test-pw", Database: db, ConnectTimeout: 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

// TestPostgresCatalog is Success 1, 3 and 5 on each server, in a fresh database.
func TestPostgresCatalog(t *testing.T) {
	for _, srv := range []struct {
		name string
		port int
	}{{"pg14", 54314}, {"latest", 54399}} {
		t.Run(srv.name, func(t *testing.T) {
			ctx := context.Background()
			admin := pgConnect(t, srv.port, "dbcli")
			for _, st := range []string{"DROP DATABASE IF EXISTS dbcli_schema WITH (FORCE)", "CREATE DATABASE dbcli_schema"} {
				if _, err := admin.DB.ExecContext(ctx, st); err != nil {
					t.Fatal(err)
				}
			}
			c := pgConnect(t, srv.port, "dbcli_schema")
			execFile(t, c.Session, "postgres.sql")
			k, s := load(t, c)
			golden(t, "postgres", dump(s))

			// Success 3: the search path orders unqualified names; schema.name always resolves.
			if r, ok := s.Lookup("dup"); !ok || r.Schema != "public" {
				t.Errorf("dup resolves to %+v", r)
			}
			if _, err := c.Session.ExecContext(ctx, "SET search_path = other, public"); err != nil {
				t.Fatal(err)
			}
			k.Invalidate()
			if err := k.Kick(ctx); err != nil {
				t.Fatal(err)
			}
			settle(k)
			if r, ok := k.Snapshot().Lookup("dup"); !ok || r.Schema != "other" {
				t.Errorf("after SET search_path, dup resolves to %+v", r)
			}
			if r, ok := k.Snapshot().Lookup("other", "dup"); !ok || r.Schema != "other" {
				t.Errorf("other.dup resolves to %+v", r)
			}

			checkDDL(t, c, k)

			dbs, err := ListDatabases(ctx, c)
			if err != nil || !contains(dbs, "dbcli_schema") || contains(dbs, "template0") {
				t.Errorf("ListDatabases = %v, %v", dbs, err)
			}
		})
	}
}

// TestPostgresThousandTables records the load time of 1,000 tables (not a gate).
func TestPostgresThousandTables(t *testing.T) {
	slow(t)
	ctx := context.Background()
	c := pgConnect(t, 54399, "dbcli")
	if _, err := c.DB.ExecContext(ctx, `DROP SCHEMA IF EXISTS many CASCADE; CREATE SCHEMA many;
		DO $$ BEGIN FOR i IN 1..1000 LOOP
			EXECUTE format('CREATE TABLE many.t%s (id int PRIMARY KEY, name text, ref int REFERENCES many.t%s (id))', i, i);
		END LOOP; END $$`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.DB.ExecContext(context.Background(), "DROP SCHEMA many CASCADE") })
	start := time.Now()
	_, s := load(t, c)
	d := time.Since(start)
	n := 0
	for _, r := range s.Relations() {
		if r.Schema == "many" {
			n++
		}
	}
	if n != 1000 {
		t.Fatalf("loaded %d tables of many", n)
	}
	t.Log(fmt.Sprintf("1,000 tables loaded in %v", d))
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
