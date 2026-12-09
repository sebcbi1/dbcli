//go:build cli && integration

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The compose servers (newest versions) and SQLite, each reached from a
// profile, from DBCLI_* variables and from flags (SPEC.md v1 criteria 2 and 3).
func TestServers(t *testing.T) {
	type srv struct {
		name, driver, port string
	}
	for _, s := range []srv{{"postgres", "postgres", "54399"}, {"mysql", "mysql", "33099"}, {"mariadb", "mysql", "33199"}, {"sqlite", "sqlite", ""}} {
		t.Run(s.name, func(t *testing.T) {
			fields := map[string]string{"driver": s.driver, "host": "127.0.0.1", "port": s.port,
				"user": "dbcli", "password": "dbcli-test-pw", "database": "dbcli"}
			if s.driver == "sqlite" {
				db := filepath.Join(t.TempDir(), "x.db")
				if err := os.WriteFile(db, nil, 0o600); err != nil { // an empty file is an empty database; no env var sets create
					t.Fatal(err)
				}
				fields = map[string]string{"driver": "sqlite", "database": db}
			}
			var profile strings.Builder
			profile.WriteString("[profile.srv]\n")
			var env, flags []string
			for k, v := range fields {
				if k == "port" {
					fmt.Fprintf(&profile, "%s = %s\n", k, v)
				} else {
					fmt.Fprintf(&profile, "%s = %q\n", k, v)
				}
				env = append(env, "DBCLI_"+strings.ToUpper(k)+"="+v)
				flags = append(flags, "--"+k, v)
			}
			config, _ := setup(t, profile.String())
			ways := map[string]struct {
				env  []string
				args []string
			}{
				"profile": {nil, []string{"srv"}},
				"env":     {env, nil},
				"flags":   {nil, flags},
			}
			for way, w := range ways {
				base := append([]string{"--config", config}, w.args...)
				r := dbcli(t, "", w.env, append(base, "--format", "csv", "-c", "select 1 as a")...)
				if r.code != 0 || r.stdout != "a\n1\n" {
					t.Errorf("%s -c csv: %+v", way, r)
				}
				r = dbcli(t, "select 1 as a;\n", w.env, append(base, "--format", "json")...)
				if r.code != 0 || r.stdout != "[\n{\"a\":1}\n]\n" {
					t.Errorf("%s stdin json: %+v", way, r)
				}
				r = dbcli(t, "select 1 as a;\n", w.env, append(base, "--format", "table")...)
				if r.code != 0 || !strings.Contains(r.stdout, "| 1 |") {
					t.Errorf("%s stdin table: %+v", way, r)
				}
				r = dbcli(t, "select 1;\nselect * from no_such_table;\n", w.env, base...)
				if r.code != 1 || !strings.Contains(r.stderr, "ERROR: statement 2, line 2:") || strings.Contains(r.stderr, "ERROR: ERROR:") || strings.Contains(r.stderr, ": ERROR:") {
					t.Errorf("%s failing query: %+v", way, r)
				}
			}
		})
	}
}

// SPEC.md v1 criterion 4: read_only = true in the config refuses every write,
// and on PostgreSQL the session itself is read-only underneath.
func TestReadOnlyServers(t *testing.T) {
	for _, s := range []struct{ name, driver, port string }{
		{"postgres", "postgres", "54399"}, {"mysql", "mysql", "33099"}, {"mariadb", "mysql", "33199"}, {"sqlite", "sqlite", ""},
	} {
		t.Run(s.name, func(t *testing.T) {
			target := fmt.Sprintf("driver = %q\nhost = \"127.0.0.1\"\nport = %s\nuser = \"dbcli\"\npassword = \"dbcli-test-pw\"\ndatabase = \"dbcli\"\n", s.driver, s.port)
			if s.driver == "sqlite" {
				db := filepath.Join(t.TempDir(), "x.db")
				if err := os.WriteFile(db, nil, 0o600); err != nil {
					t.Fatal(err)
				}
				target = fmt.Sprintf("driver = \"sqlite\"\ndatabase = %q\n", db)
			}
			config, _ := setup(t, "[main]\nread_only = true\n\n[profile.srv]\n"+target)
			for _, stmt := range []string{
				"create table dbcli_ro_t (a int)", "insert into dbcli_ro_t values (1)",
				"update dbcli_ro_t set a = 2", "delete from dbcli_ro_t", "drop table dbcli_ro_t",
			} {
				r := dbcli(t, "", nil, "--config", config, "srv", "--yes", "-c", stmt)
				if r.code != 1 || !strings.Contains(r.stderr, "read-only mode is on") {
					t.Errorf("%s: %+v", stmt, r)
				}
			}
			if s.driver == "postgres" {
				r := dbcli(t, "", nil, "--config", config, "srv", "--format", "csv", "-c", "show default_transaction_read_only")
				if r.code != 0 || r.stdout != "default_transaction_read_only\non\n" {
					t.Errorf("server read-only: %+v", r)
				}
			}
		})
	}
}
