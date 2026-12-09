package execute

import (
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// execVerbs go through Exec when no RETURNING appears; everything else goes through Query.
var execVerbs = map[string]struct{}{"INSERT": {}, "UPDATE": {}, "DELETE": {}, "MERGE": {}, "REPLACE": {}}

// scopeVerbs change names or the session's scope: schema is invalidated after them.
var scopeVerbs = map[string]struct{}{
	"CREATE": {}, "ALTER": {}, "DROP": {}, "TRUNCATE": {}, "RENAME": {}, "COMMENT": {}, "ATTACH": {}, "DETACH": {},
	"SET": {}, "RESET": {}, "USE": {}, "DISCARD": {},
}

// useExec reports whether the statement goes through Exec, for its affected-row count.
// shortcut: RETURNING is found by a token scan, not a parse. A RETURNING word inside a trigger body or a comment of an INSERT sends it down the Query path, which only loses the "N rows affected" count.
func useExec(text string, info sqllex.Info, d sqllex.Dialect) bool {
	if _, ok := execVerbs[info.Verb]; !ok {
		return false
	}
	for _, t := range sqllex.Tokenize(text, d) {
		if (t.Kind == sqllex.Keyword || t.Kind == sqllex.Word) && strings.EqualFold(t.Text, "RETURNING") {
			return false
		}
	}
	return true
}

func changesScope(info sqllex.Info) bool {
	_, ok := scopeVerbs[info.Verb]
	return ok || info.Class == sqllex.Session
}
