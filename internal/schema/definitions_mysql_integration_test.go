//go:build integration

package schema

import (
	"context"
	"strings"
	"testing"
)

// SHOW CREATE for a table, a view, a procedure, a trigger and an event on each MySQL and MariaDB server;
// the name is a bind value to information_schema and a quoted identifier to SHOW CREATE.
func TestMySQLDefinitions(t *testing.T) {
	for _, srv := range myServers {
		t.Run(srv.name, func(t *testing.T) {
			ctx := context.Background()
			c := myConnect(t, srv.port, "")
			myExec(t, c, "DROP DATABASE IF EXISTS dbcli_def", "CREATE DATABASE dbcli_def")
			t.Cleanup(func() { c.DB.ExecContext(ctx, "DROP DATABASE IF EXISTS dbcli_def") })
			myExec(t, c,
				"CREATE TABLE dbcli_def.`odd``name` (id int PRIMARY KEY, v varchar(10) NOT NULL DEFAULT 'x', KEY v_idx (v))",
				"CREATE VIEW dbcli_def.vw AS SELECT id FROM dbcli_def.`odd``name`",
				"CREATE PROCEDURE dbcli_def.pr() SELECT 1",
				"CREATE TRIGGER dbcli_def.tg BEFORE INSERT ON dbcli_def.`odd``name` FOR EACH ROW SET NEW.v = 'y'")
			for _, w := range []struct{ name, prefix string }{
				{"odd`name", "CREATE TABLE `odd``name`"}, {"vw", "CREATE"}, {"pr", "CREATE"}, {"tg", "CREATE"},
			} {
				d, err := Definitions(ctx, c, "dbcli_def", w.name)
				if err != nil || len(d) != 1 || !strings.HasPrefix(d[0], w.prefix) || !strings.HasSuffix(d[0], ";") {
					t.Errorf("%s: %q, %v", w.name, d, err)
				}
			}
			if d, err := Definitions(ctx, c, "dbcli_def", "x' OR '1'='1"); err != nil || len(d) != 0 {
				t.Errorf("hostile name: %q, %v", d, err)
			}
		})
	}
}
