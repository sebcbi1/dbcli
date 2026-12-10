package safety

import (
	"errors"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// answers name the confirmers of the table.
const (
	yes = iota
	no
	fails
	none
	always
)

type row struct {
	sql       string
	driver    string
	readOnly  bool
	confirm   bool
	answer    int
	want      error
	wantAsked bool
}

func confirmer(a int, asked *int) Confirmer {
	switch a {
	case none:
		return nil
	case always:
		return func(string) (bool, error) { *asked++; return true, nil }
	}
	return func(q string) (bool, error) {
		*asked++
		if a == fails {
			return false, errors.New("tty gone")
		}
		return a == yes, nil
	}
}

func check(t *testing.T, r row) {
	t.Helper()
	asked := 0
	g := New(config.Settings{Driver: r.driver, ReadOnly: r.readOnly, ConfirmDestructive: r.confirm}, confirmer(r.answer, &asked))
	err := g.Check(sqllex.Stmt{Text: r.sql})
	if !errors.Is(err, r.want) || (r.want == nil && err != nil) {
		t.Errorf("%s (ro=%v confirm=%v answer=%d): err = %v, want %v", r.sql, r.readOnly, r.confirm, r.answer, err, r.want)
	}
	if (asked > 0) != r.wantAsked {
		t.Errorf("%s: asked = %d, want asked %v", r.sql, asked, r.wantAsked)
	}
}

func TestReadOnly(t *testing.T) {
	for _, c := range []struct{ sql, driver string }{
		{"SELECT 1", "postgres"}, {"BEGIN", "postgres"}, {"COMMIT", "mysql"},
		{"SET TRANSACTION READ ONLY", "postgres"}, {"SET NAMES utf8mb4", "mysql"},
		{"/*!40014 SET FOREIGN_KEY_CHECKS=0 */", "mysql"},
		{"SELECT q'[it's; ok]' FROM dual", "oracle"},
	} {
		check(t, row{sql: c.sql, driver: c.driver, readOnly: true, confirm: true, answer: no})
	}
	for _, c := range []struct{ sql, driver string }{
		{"INSERT INTO t VALUES (1)", "postgres"},
		{"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", "postgres"},
		{"SET default_transaction_read_only = off", "postgres"},
		{"BEGIN READ WRITE", "postgres"},
		{"SET SESSION TRANSACTION READ WRITE", "mysql"},
		{"PRAGMA query_only = 0", "sqlite"},
		{"ATTACH 'x.db' AS x", "sqlite"},
		{"FROBNICATE t", "postgres"},
		{"DROP TABLE t", "nosuchdriver"},
		// Oracle: a PL/SQL block may write, and the library has no read-only session.
		{"BEGIN NULL; END;", "oracle"},
		{"DECLARE n NUMBER; BEGIN DELETE FROM t; END;", "oracle"},
		{"CREATE OR REPLACE PROCEDURE p AS BEGIN NULL; END;", "oracle"},
		{"MERGE INTO t USING s ON (t.id = s.id) WHEN MATCHED THEN UPDATE SET t.a = 1", "oracle"},
	} {
		for _, a := range []int{yes, always} {
			check(t, row{sql: c.sql, driver: c.driver, readOnly: true, confirm: true, answer: a, want: ErrReadOnly})
		}
	}
}

func TestDestructive(t *testing.T) {
	asks := []string{
		"DROP TABLE t", "TRUNCATE t", "DELETE FROM t", "UPDATE t SET a = 1",
		"EXPLAIN ANALYZE DELETE FROM t", "ALTER TABLE t DROP COLUMN c",
		"WITH u AS (UPDATE t SET a = 1) SELECT 1",
		"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE",
		"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN UPDATE SET a = s.a",
		"UPDATE t SET a = (SELECT 1 FROM u WHERE u.id = 2)",
		// Pinned false positives, asked on purpose (see the shortcut in destructive.go).
		"CREATE TRIGGER g AFTER DELETE ON t BEGIN SELECT 1; END",
		"CREATE TRIGGER g BEFORE UPDATE OF c ON t BEGIN SELECT 1; END",
		"GRANT SELECT, UPDATE ON t TO u",
		"REVOKE DELETE ON t FROM u",
	}
	for _, s := range asks {
		check(t, row{sql: s, driver: "postgres", confirm: true, answer: yes, wantAsked: true})
		check(t, row{sql: s, driver: "postgres", confirm: true, answer: always, wantAsked: true})
		for _, a := range []int{no, fails} {
			check(t, row{sql: s, driver: "postgres", confirm: true, answer: a, want: ErrDeclined, wantAsked: true})
		}
		check(t, row{sql: s, driver: "postgres", confirm: true, answer: none, want: ErrDeclined})
	}
	check(t, row{sql: "/*!DELETE FROM t */", driver: "mysql", confirm: true, answer: no, want: ErrDeclined, wantAsked: true})
	check(t, row{sql: "/*!50001 DROP VIEW v */", driver: "mysql", confirm: true, answer: no, want: ErrDeclined, wantAsked: true})

	for _, c := range []struct{ sql, driver string }{
		{"DELETE FROM t WHERE id = 1", "postgres"},
		{"UPDATE t SET a = 1 WHERE id = 1", "postgres"},
		{"WITH u AS (UPDATE t SET a = 1 WHERE id = 1) SELECT 1", "postgres"},
		{"INSERT INTO t VALUES (1) ON CONFLICT (id) DO UPDATE SET a = 1", "postgres"},
		{"INSERT INTO t VALUES (1) ON DUPLICATE KEY UPDATE a = 1", "mysql"},
		{"CREATE TABLE t (a int REFERENCES u(id) ON DELETE CASCADE)", "postgres"},
		{"SELECT * FROM t FOR UPDATE", "postgres"},
		{"SELECT * FROM t FOR NO KEY UPDATE", "postgres"},
		{`SELECT "DROP" FROM t`, "postgres"},
		{"SELECT 'delete from t'", "mysql"},
		{"/* DROP TABLE t */ SELECT 1", "postgres"},
	} {
		check(t, row{sql: c.sql, driver: c.driver, confirm: true, answer: yes})
	}
	check(t, row{sql: "DROP TABLE t", driver: "postgres", answer: yes})
}

func TestNotSQL(t *testing.T) {
	for _, ro := range []bool{false, true} {
		for _, st := range []sqllex.Stmt{{Text: `\dt`, Meta: true}, {Text: "SELECT 1", Open: true}, {Text: "  -- c\n"}} {
			g := New(config.Settings{ReadOnly: ro, ConfirmDestructive: true}, nil)
			if err := g.Check(st); !errors.Is(err, ErrNotSQL) {
				t.Errorf("%+v: err = %v", st, err)
			}
		}
	}
}

func TestErrorText(t *testing.T) {
	g := New(config.Settings{Driver: "mysql", ReadOnly: true}, nil)
	err := g.Check(sqllex.Stmt{Text: "ALTER USER u IDENTIFIED BY 'hunter2'"})
	if !errors.Is(err, ErrReadOnly) || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "ALTER") {
		t.Errorf("err = %v", err)
	}
	var q string
	g = New(config.Settings{Driver: "postgres", ConfirmDestructive: true}, func(s string) (bool, error) { q = s; return false, nil })
	err = g.Check(sqllex.Stmt{Text: "DELETE FROM secret_table_xyz"})
	if q != "Run DELETE? It can change many rows or remove objects." || strings.Contains(err.Error(), "secret_table_xyz") {
		t.Errorf("question %q, err %v", q, err)
	}
	g = New(config.Settings{ReadOnly: true}, nil)
	if err := g.Check(sqllex.Stmt{Text: "(1)"}); !errors.Is(err, ErrReadOnly) || strings.Contains(err.Error(), "1") {
		t.Errorf("a statement with no keyword: %v", err)
	}
}

func TestKeywordSet(t *testing.T) {
	for _, w := range []string{"DELETE", "UPDATE", "DROP", "TRUNCATE", "WHERE", "ON", "KEY", "DO", "FOR"} {
		if !sqllex.IsKeyword(w) {
			t.Errorf("%s is not a sqllex keyword", w)
		}
	}
}
