package completion

import (
	"slices"
	"strings"

	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// Curated lists, not the whole sqllex set, so the popup stays short.
var (
	startCommon = `SELECT INSERT UPDATE DELETE WITH CREATE ALTER DROP TRUNCATE BEGIN COMMIT ROLLBACK START
		SAVEPOINT RELEASE EXPLAIN SET SHOW GRANT REVOKE VALUES TABLE ANALYZE`
	startDialect = map[sqllex.Dialect]string{
		sqllex.Postgres: `COPY DO VACUUM LISTEN NOTIFY UNLISTEN REINDEX CLUSTER COMMENT DISCARD RESET PREPARE EXECUTE
			DEALLOCATE LOCK REFRESH CHECKPOINT`,
		sqllex.MySQL:  `USE DESCRIBE DESC CALL REPLACE LOAD OPTIMIZE RENAME LOCK UNLOCK FLUSH KILL HANDLER`,
		sqllex.SQLite: `PRAGMA ATTACH DETACH VACUUM REINDEX REPLACE`,
	}
	clauseCommon = `FROM WHERE JOIN INNER LEFT RIGHT FULL CROSS OUTER NATURAL ON USING GROUP BY ORDER HAVING
		LIMIT OFFSET AS AND OR NOT IN IS NULL LIKE BETWEEN EXISTS ASC DESC UNION INTERSECT EXCEPT ALL
		DISTINCT CASE WHEN THEN ELSE END SELECT SET VALUES INTO DEFAULT TRUE FALSE CAST COLLATE OVER
		PARTITION WINDOW ANY SOME ESCAPE`
	clauseDialect = map[sqllex.Dialect]string{
		sqllex.Postgres: `ILIKE RETURNING SIMILAR LATERAL FETCH FIRST NEXT ROWS ONLY NULLS LAST FOR SHARE NOWAIT
			SKIP LOCKED CONFLICT DO NOTHING FILTER WITHIN`,
		sqllex.MySQL: `STRAIGHT_JOIN REGEXP RLIKE DIV MOD XOR FOR SHARE LOCK DUPLICATE KEY IGNORE INTERVAL
			HIGH_PRIORITY LOW_PRIORITY SQL_CALC_FOUND_ROWS`,
		sqllex.SQLite: `RETURNING GLOB REGEXP MATCH NULLS FIRST LAST CONFLICT DO NOTHING ABORT FAIL IGNORE REPLACE
			INDEXED`,
	}
)

// keywords is one sorted list in both cases.
// keywords is one keyword list as entries, in upper and in lower case, sorted.
type keywords struct{ upper, lower []entry }

func newKeywords(common, dialect string) keywords {
	var k keywords
	for _, w := range slices.Compact(slices.Sorted(slices.Values(strings.Fields(common + " " + dialect)))) {
		lo := strings.ToLower(w)
		k.upper = append(k.upper, entry{key: lo, name: w, item: repl.Item{Text: w, Detail: "keyword"}})
		k.lower = append(k.lower, entry{key: lo, name: lo, item: repl.Item{Text: lo, Detail: "keyword"}})
	}
	return k
}

func (k keywords) list(up bool) []entry {
	if up {
		return k.upper
	}
	return k.lower
}
