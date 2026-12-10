//go:build integration && v2

package meta

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
)

// v2server is one database of testdata/compose-v2.yml: admin opens the server, fresh
// recreates the test database and returns settings that open it, fixture fills it.
type v2server struct {
	admin   config.Settings
	fresh   func(t *testing.T, admin config.Settings, db string) config.Settings
	fixture []string
	noKeys  bool // no foreign keys or indexes in this database
}

// recreate drops and creates db over admin with the given statements, then opens db.
func recreate(stmts ...string) func(t *testing.T, admin config.Settings, db string) config.Settings {
	return func(t *testing.T, admin config.Settings, db string) config.Settings {
		var run []string
		for _, s := range stmts {
			run = append(run, strings.ReplaceAll(s, "{db}", db))
		}
		exec(t, connect(t, admin), run...)
		s := admin
		s.Database = db
		return s
	}
}

var portable = []string{
	"CREATE TABLE parent (id integer PRIMARY KEY, name varchar(20) NOT NULL DEFAULT 'x')",
	"CREATE TABLE child (id integer NOT NULL PRIMARY KEY, parent_id integer, FOREIGN KEY (parent_id) REFERENCES parent (id))",
	"CREATE VIEW v AS SELECT id, name FROM parent",
}

func v2servers() map[string]v2server {
	return map[string]v2server{
		"cockroachdb": {
			admin:   config.Settings{Driver: "cockroachdb", Host: "127.0.0.1", Port: 26299, User: "root", Database: "defaultdb"},
			fresh:   recreate("DROP DATABASE IF EXISTS {db} CASCADE", "CREATE DATABASE {db}"),
			fixture: portable,
		},
		"yugabytedb": {
			admin:   config.Settings{Driver: "yugabytedb", Host: "127.0.0.1", Port: 54333, User: "yugabyte", Database: "yugabyte"},
			fresh:   recreate("DROP DATABASE IF EXISTS {db}", "CREATE DATABASE {db}"),
			fixture: portable,
		},
		"mssql": {
			admin: config.Settings{Driver: "mssql", Host: "127.0.0.1", Port: 14399, User: "sa", Password: "dbcli-Test-pw1"},
			fresh: recreate("IF DB_ID('{db}') IS NOT NULL BEGIN ALTER DATABASE {db} SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE {db} END",
				"CREATE DATABASE {db}"),
			fixture: portable,
		},
		"tidb": {
			admin:   config.Settings{Driver: "tidb", Host: "127.0.0.1", Port: 40099, User: "root"},
			fresh:   recreate("DROP DATABASE IF EXISTS {db}", "CREATE DATABASE {db}"),
			fixture: portable,
		},
		"clickhouse": {
			admin: config.Settings{Driver: "clickhouse", Host: "127.0.0.1", Port: 9099, User: "dbcli", Password: "dbcli-test-pw"},
			fresh: recreate("DROP DATABASE IF EXISTS {db}", "CREATE DATABASE {db}"),
			fixture: []string{
				"CREATE TABLE parent (id Int32, name String DEFAULT 'x') ENGINE = MergeTree ORDER BY id",
				"CREATE TABLE child (id Int32, parent_id Nullable(Int32)) ENGINE = MergeTree ORDER BY id",
				"CREATE VIEW v AS SELECT id, name FROM parent",
			},
			noKeys: true,
		},
	}
}

// TestV2Drivers: the catalog loads, and \dt, \d and \l work on each v2 database.
func TestV2Drivers(t *testing.T) {
	for name, srv := range v2servers() {
		t.Run(name, func(t *testing.T) {
			st := srv.fresh(t, srv.admin, "dbcli_meta")
			c := connect(t, st)
			exec(t, c, srv.fixture...)
			k, h := backend(t, c)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := k.Refresh(ctx); err != nil {
				t.Fatalf("schema load: %v", err)
			}
			for _, r := range k.Snapshot().Relations() {
				if r.Name == "child" && !srv.noKeys && (len(r.ForeignKeys) != 1 || r.ForeignKeys[0].RefTable != "parent" || len(r.Indexes) == 0) {
					t.Errorf("child: keys %+v, indexes %+v", r.ForeignKeys, r.Indexes)
				}
				if r.Name == "parent" && (len(r.Columns) != 2 || !r.Columns[0].PrimaryKey && !srv.noKeys) {
					t.Errorf("parent columns: %+v", r.Columns)
				}
			}
			s := &repl.Session{Settings: st, Output: output.Options{Format: output.FormatCSV}, OutFile: "x"}
			if out, _ := line(t, h, s, `\dt`); !strings.Contains(out, ",parent,") || !strings.Contains(out, ",child,") || strings.Contains(out, ",v,") {
				t.Errorf(`\dt: %q`, out)
			}
			if out, _ := line(t, h, s, `\d parent`); !strings.Contains(out, "name,") {
				t.Errorf(`\d parent: %q`, out)
			}
			if out, _ := line(t, h, s, `\d v`); !strings.Contains(out, "name,") {
				t.Errorf(`\d v: %q`, out)
			}
			if out, _ := line(t, h, s, `\l`); !strings.Contains(out, "dbcli_meta") {
				t.Errorf(`\l: %q`, out)
			}
			t.Log(line(t, h, s, `\d child`))
		})
	}
}
