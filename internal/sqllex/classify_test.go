package sqllex

import "testing"

func TestClassify(t *testing.T) {
	type want struct {
		class Class
		verb  string
		where bool
	}
	pg, my, lite := Postgres, MySQL, SQLite
	cases := []struct {
		stmt string
		d    Dialect
		want want
	}{
		{"", pg, want{Empty, "", false}},
		{" -- only\n/* comments */", pg, want{Empty, "", false}},
		// Read
		{"select 1", pg, want{Read, "SELECT", false}},
		{"VALUES (1)", pg, want{Read, "VALUES", false}},
		{"TABLE t", pg, want{Read, "TABLE", false}},
		{"SHOW tables", my, want{Read, "SHOW", false}},
		{"DESCRIBE t", my, want{Read, "DESCRIBE", false}},
		{"DESC t", my, want{Read, "DESC", false}},
		{"/* c */ SELECT * FROM t WHERE id = (SELECT 1)", pg, want{Read, "SELECT", true}},
		{"SELECT * FROM t WHERE x IN (SELECT y FROM u WHERE z)", pg, want{Read, "SELECT", true}},
		{"SELECT (SELECT 1 FROM u WHERE z)", pg, want{Read, "SELECT", false}},
		// Write
		{"SELECT * INTO new FROM t", pg, want{Write, "SELECT", false}},
		{"SELECT a INTO @x FROM t WHERE id = 1", my, want{Write, "SELECT", true}},
		{"INSERT INTO t VALUES (1)", pg, want{Write, "INSERT", false}},
		{"DELETE FROM t WHERE id = 1", pg, want{Write, "DELETE", true}},
		{"DELETE FROM t", pg, want{Write, "DELETE", false}},
		{"DELETE FROM t WHERE id IN (SELECT id FROM u WHERE x)", pg, want{Write, "DELETE", true}},
		{"UPDATE t SET a = (SELECT b FROM u WHERE c)", pg, want{Write, "UPDATE", false}},
		{"frobnicate everything", pg, want{Write, "FROBNICATE", false}},
		{"(SELECT 1)", pg, want{Write, "", false}},
		// EXPLAIN
		{"EXPLAIN SELECT 1", pg, want{Read, "EXPLAIN", false}},
		{"EXPLAIN DELETE FROM t", pg, want{Read, "EXPLAIN", false}},
		{"EXPLAIN ANALYZE DELETE FROM t", pg, want{Write, "EXPLAIN", false}},
		{"EXPLAIN (ANALYZE) SELECT 1", pg, want{Write, "EXPLAIN", false}},
		{"EXPLAIN (FORMAT JSON, ANALYZE true) SELECT 1", pg, want{Write, "EXPLAIN", false}},
		{"EXPLAIN QUERY PLAN SELECT 1", lite, want{Read, "EXPLAIN", false}},
		// WITH
		{"WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", pg, want{Write, "SELECT", false}},
		{"WITH x AS (SELECT 1) SELECT * FROM x", pg, want{Read, "SELECT", false}},
		{"WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c WHERE n < 3) SELECT n FROM c WHERE n > 1", pg, want{Read, "SELECT", true}},
		{"WITH x AS (SELECT 1) DELETE FROM t WHERE id IN (SELECT * FROM x)", pg, want{Write, "DELETE", true}},
		{"WITH x AS (SELECT 1) SELECT * INTO y FROM x", pg, want{Write, "SELECT", false}},
		{"WITH x AS (SELECT 1) SELECT * FROM x FOR UPDATE", pg, want{Write, "SELECT", false}},
		{"WITH x", pg, want{Write, "WITH", false}},
		// PRAGMA
		{"PRAGMA table_info(t)", lite, want{Read, "PRAGMA", false}},
		{"PRAGMA main.index_list('t')", lite, want{Read, "PRAGMA", false}},
		{"PRAGMA journal_mode", lite, want{Read, "PRAGMA", false}},
		{"PRAGMA journal_mode(WAL)", lite, want{Write, "PRAGMA", false}},
		{"PRAGMA query_only = 0", lite, want{Write, "PRAGMA", false}},
		{"PRAGMA (x)", lite, want{Write, "PRAGMA", false}},
		// Txn and Session
		{"BEGIN", pg, want{Txn, "BEGIN", false}},
		{"START TRANSACTION", my, want{Txn, "START", false}},
		{"COMMIT", pg, want{Txn, "COMMIT", false}},
		{"ROLLBACK TO SAVEPOINT a", pg, want{Txn, "ROLLBACK", false}},
		{"SAVEPOINT a", pg, want{Txn, "SAVEPOINT", false}},
		{"RELEASE a", pg, want{Txn, "RELEASE", false}},
		{"END", lite, want{Txn, "END", false}},
		{"SET search_path = x", pg, want{Session, "SET", false}},
		{"USE db", my, want{Session, "USE", false}},
		{"SET TRANSACTION READ ONLY", pg, want{Session, "SET", false}},
		{"BEGIN READ ONLY", pg, want{Txn, "BEGIN", false}},
		// MySQL executable comments
		{"/*!40014 SET FOREIGN_KEY_CHECKS=0 */", my, want{Session, "SET", false}},
		{"/*M!100000 SELECT 1 */", my, want{Read, "SELECT", false}},
		{"/*!40000 ALTER TABLE t DISABLE KEYS */", my, want{Write, "ALTER", false}},
		{"SELECT 1 /*! , 2 */", my, want{Write, "SELECT", false}},
		{"/*!40014 SET x=1 */ /*!40014 DROP TABLE t */", my, want{Write, "", false}},
		{"/*!40014 SELECT 1 */", pg, want{Empty, "", false}},
		// A write word as a function name stays a read; a quoted name is not a word.
		{"SELECT replace(a, 'x', 'y') FROM t", Generic, want{Read, "SELECT", false}},
		{"SELECT name FROM system.tables WHERE t.update = 1", Generic, want{Read, "SELECT", true}},
		{"DESCRIBE TABLE system.one", Generic, want{Read, "DESCRIBE", false}},
		{"EXISTS TABLE t", Generic, want{Read, "EXISTS", false}},
		{"SELECT [update], [delete] FROM t WHERE @p = 1", MSSQL, want{Read, "SELECT", true}},
		{"BEGIN TRAN", MSSQL, want{Txn, "BEGIN", false}},
		{"SELECT * FROM v$version WHERE banner LIKE 'O%'", Oracle, want{Read, "SELECT", true}},
		{"SELECT q'[DELETE FROM t]' FROM dual", Oracle, want{Read, "SELECT", false}},
		{"COMMIT", Oracle, want{Txn, "COMMIT", false}},
		{"BEGIN DBMS_SESSION.SLEEP(1); END;", Oracle, want{Write, "BEGIN", false}},
		{"DECLARE n NUMBER; BEGIN NULL; END;", Oracle, want{Write, "DECLARE", false}},
		{"SELECT 1 DELETE FROM t", pg, want{Read, "SELECT", false}}, // PostgreSQL refuses this itself
	}
	// Every read-only override form is a Write.
	for _, s := range []struct {
		stmt string
		d    Dialect
	}{
		{"SET default_transaction_read_only = off", pg}, {"SET SESSION default_transaction_read_only = off", pg},
		{"BEGIN READ WRITE", pg}, {"START TRANSACTION READ WRITE", pg}, {"SET TRANSACTION READ WRITE", pg},
		{"SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE", pg}, {"RESET ALL", pg}, {"DISCARD ALL", pg},
		{"SET SESSION TRANSACTION READ WRITE", my}, {"SET TRANSACTION READ WRITE", my},
		{"SET transaction_read_only = 0", my}, {"SET SESSION tx_read_only = 0", my},
		{"SET @@session.transaction_read_only = 0", my}, {`SET "default_transaction_read_only" TO off`, pg},
		{"/*!40101 SET SESSION TRANSACTION READ WRITE */", my},
		{"SET readonly = 0", Generic},
		// No grammar for these dialects: a write word anywhere is a write.
		{"SELECT 1 DELETE FROM t", MSSQL}, {"BEGIN TRAN INSERT INTO t VALUES (1) COMMIT", MSSQL},
		{"EXEC('DELETE FROM t')", MSSQL}, {"SELECT 1; EXECUTE sp_x", MSSQL}, {"WITH x AS (SELECT 1) SELECT 1 DROP TABLE t", MSSQL},
		{"BEGIN BATCH INSERT INTO t (a) VALUES (1) APPLY BATCH", Generic}, {"BEGIN UPDATE t SET a = 1 END", Generic},
		{"SHOW x UPDATE y", Generic}, {"SYSTEM FLUSH LOGS", Generic},
		{"SELECT a FROM s.t DELETE FROM t", Generic}, {"SELECT a FROM s.t DELETE FROM t", MSSQL},
		{"SELECT * FROM sys.objects DROP TABLE t", Generic}, {"SELECT * FROM sys.objects DROP TABLE t", MSSQL}, {"USE db DROP TABLE t", MSSQL},
		{"BEGIN pkg.run; END;", Oracle}, {"SELECT 1 FROM dual DELETE FROM t", Oracle}, {"CALL p()", Oracle},
	} {
		if got := Classify(s.stmt, s.d); got.Class != Write {
			t.Errorf("override %q: class %d, want Write", s.stmt, got.Class)
		}
	}
	for _, c := range cases {
		got := Classify(c.stmt, c.d)
		if got != (Info{c.want.class, c.want.verb, c.want.where}) {
			t.Errorf("Classify(%q) = %+v, want %+v", c.stmt, got, c.want)
		}
	}
	// One row per DDL and write verb.
	for _, v := range []string{"MERGE", "REPLACE", "COPY", "CALL", "DO", "LOCK", "CREATE", "ALTER", "DROP", "TRUNCATE",
		"RENAME", "COMMENT", "GRANT", "REVOKE", "VACUUM", "REINDEX", "CLUSTER", "OPTIMIZE", "ATTACH", "DETACH", "ANALYZE"} {
		if got := Classify(v+" x", pg); got.Class != Write || got.Verb != v {
			t.Errorf("%s: %+v", v, got)
		}
	}
}
