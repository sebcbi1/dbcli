//go:build cli && integration

package main

import (
	"regexp"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/skill"
)

var sqlFence = regexp.MustCompile("(?s)```sql (postgres|mysql)\n(.*?)```")

// Every statement in sql-by-database.md runs read-only against the compose servers
// (PostgreSQL, MySQL and MariaDB) and returns a JSON array.
func TestSkillSQLExamples(t *testing.T) {
	servers := map[string][]struct{ name, port string }{
		"postgres": {{"postgres", "54399"}},
		"mysql":    {{"mysql", "33099"}, {"mariadb", "33199"}},
	}
	doc, _ := skill.Read("references/sql-by-database.md")
	ran := 0
	for _, m := range sqlFence.FindAllStringSubmatch(string(doc), -1) {
		stmt := strings.TrimSpace(m[2])
		for _, s := range servers[m[1]] {
			ran++
			t.Run(s.name+": "+stmt, func(t *testing.T) {
				r := dbcli(t, "", []string{"DBCLI_PASSWORD=dbcli-test-pw"},
					"--driver", m[1], "--host", "127.0.0.1", "--port", s.port, "--user", "dbcli", "--database", "dbcli",
					"--read-only", "--format", "json", "-c", stmt)
				if r.code != 0 || !strings.HasPrefix(r.stdout, "[") {
					t.Errorf("exit %d\nstdout: %s\nstderr: %s", r.code, r.stdout, r.stderr)
				}
			})
		}
	}
	if ran < 14 {
		t.Errorf("only %d statement runs found; has the fence syntax changed?", ran)
	}
}
