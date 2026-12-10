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
	env     map[string]string
	listed  string // a name \l shows, if not the database (Oracle lists schemas)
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
			admin: config.Settings{Driver: "yugabytedb", Host: "127.0.0.1", Port: 54333, User: "yugabyte", Database: "yugabyte"},
			// FORCE: a session of the previous run can outlive its client for a few seconds.
			fresh:   recreate("DROP DATABASE IF EXISTS {db} WITH (FORCE)", "CREATE DATABASE {db}"),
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
		"bigquery": {
			// The emulator ignores the default dataset: the fixture qualifies its tables.
			admin: config.Settings{Driver: "bigquery", Host: "dbcli-test", Database: "dbcli"},
			env:   map[string]string{"BIGQUERY_EMULATOR_HOST": "127.0.0.1:9050"},
			// Nor does it create or drop a dataset: the one it starts with is reused.
			fresh: func(t *testing.T, admin config.Settings, _ string) config.Settings {
				exec(t, connect(t, admin), "DROP VIEW IF EXISTS dbcli.v", "DROP TABLE IF EXISTS dbcli.parent",
					"DROP TABLE IF EXISTS dbcli.child")
				return admin
			},
			fixture: []string{
				"CREATE TABLE dbcli.parent (id INT64 NOT NULL, name STRING DEFAULT 'x')",
				"CREATE TABLE dbcli.child (id INT64, parent_id INT64)",
				"CREATE VIEW dbcli.v AS SELECT id, name FROM dbcli.parent",
			},
			noKeys: true,
		},
		"cassandra": {
			admin: config.Settings{Driver: "cassandra", Host: "127.0.0.1", Port: 9142, User: "cassandra", Password: "cassandra"},
			fresh: recreate("DROP KEYSPACE IF EXISTS {db}",
				"CREATE KEYSPACE {db} WITH replication = {'class': 'SimpleStrategy', 'replication_factor': 1}"),
			fixture: []string{
				"CREATE TABLE parent (id int PRIMARY KEY, name text)",
				"CREATE TABLE child (id int PRIMARY KEY, parent_id int)",
				"CREATE MATERIALIZED VIEW v AS SELECT id, name FROM parent WHERE id IS NOT NULL AND name IS NOT NULL PRIMARY KEY (name, id)",
			},
			noKeys: true,
		},
		"oracle": {
			// The user is the schema: the fixture is dropped and created in it, not a database.
			admin: config.Settings{Driver: "oracle", Host: "127.0.0.1", Port: 15299, User: "dbcli", Password: "dbcli-test-pw", Database: "FREEPDB1"},
			fresh: func(t *testing.T, admin config.Settings, _ string) config.Settings {
				exec(t, connect(t, admin), "DROP VIEW IF EXISTS v", "DROP TABLE IF EXISTS child PURGE", "DROP TABLE IF EXISTS parent PURGE")
				return admin
			},
			fixture: []string{
				"CREATE TABLE parent (id integer PRIMARY KEY, name varchar2(20) DEFAULT 'x' NOT NULL)",
				"CREATE TABLE child (id integer NOT NULL PRIMARY KEY, parent_id integer, FOREIGN KEY (parent_id) REFERENCES parent (id))",
				"CREATE VIEW v AS SELECT id, name FROM parent",
			},
			listed: "DBCLI",
		},
	}
}

// TestV2Drivers: the catalog loads, and \dt, \d and \l work on each v2 database.
func TestV2Drivers(t *testing.T) {
	for name, srv := range v2servers() {
		t.Run(name, func(t *testing.T) {
			for k, v := range srv.env {
				t.Setenv(k, v)
			}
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
				// Oracle stores unquoted names in upper case.
				if strings.EqualFold(r.Name, "child") && !srv.noKeys && (len(r.ForeignKeys) != 1 || !strings.EqualFold(r.ForeignKeys[0].RefTable, "parent") || len(r.Indexes) == 0) {
					t.Errorf("child: keys %+v, indexes %+v", r.ForeignKeys, r.Indexes)
				}
				if strings.EqualFold(r.Name, "parent") && (len(r.Columns) != 2 || !r.Columns[0].PrimaryKey && !srv.noKeys) {
					t.Errorf("parent columns: %+v", r.Columns)
				}
			}
			s := &repl.Session{Settings: st, Output: output.Options{Format: output.FormatCSV}, OutFile: "x"}
			if out, _ := lower(line(t, h, s, `\dt`)); !strings.Contains(out, ",parent,") || !strings.Contains(out, ",child,") || strings.Contains(out, ",v,") {
				t.Errorf(`\dt: %q`, out)
			}
			if out, _ := lower(line(t, h, s, `\d parent`)); !strings.Contains(out, "name,") {
				t.Errorf(`\d parent: %q`, out)
			}
			if out, _ := lower(line(t, h, s, `\d v`)); !strings.Contains(out, "name,") {
				t.Errorf(`\d v: %q`, out)
			}
			listed := srv.listed
			if listed == "" {
				listed = st.Database
			}
			if out, _ := line(t, h, s, `\l`); !strings.Contains(out, listed) {
				t.Errorf(`\l: %q`, out)
			}
			t.Log(line(t, h, s, `\d child`))
		})
	}
}

func lower(out, errOut string) (string, string) { return strings.ToLower(out), errOut }
