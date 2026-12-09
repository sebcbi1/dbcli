package repl

import (
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// txState is the transaction marker: a hint from the statements' words, not the server's word.
// shortcut: MySQL SET autocommit = 0 and SQLite's implicit transactions are not tracked.
type txState int

const (
	txIdle txState = iota
	txIn
	txFailed
)

func (t txState) marker() string { return [...]string{"", "*", "!"}[t] }

var mysqlDDL = map[string]bool{"CREATE": true, "ALTER": true, "DROP": true, "TRUNCATE": true, "RENAME": true}

// next is the state after stmt ran; failed tells whether it returned an error.
// A failed transaction statement leaves the state as it was.
func (t txState) next(stmt string, d sqllex.Dialect, failed bool) txState {
	var w [4]string // ROLLBACK [WORK | TRANSACTION] TO [SAVEPOINT]
	n := 0
	for _, tok := range sqllex.Tokenize(stmt, d) {
		if n < len(w) && (tok.Kind == sqllex.Keyword || tok.Kind == sqllex.Word) {
			w[n] = strings.ToUpper(tok.Text)
			n++
		}
	}
	to := t
	switch {
	case n == 0:
		return t
	case w[0] == "BEGIN" || w[0] == "START":
		to = txIn
	case w[0] == "ROLLBACK" && (w[1] == "TO" || w[2] == "TO"), w[0] == "SAVEPOINT", w[0] == "RELEASE":
		to = txIn
	case w[0] == "COMMIT" || w[0] == "END" || w[0] == "ROLLBACK":
		to = txIdle
	case d == sqllex.MySQL && mysqlDDL[w[0]]:
		to = txIdle
	case failed && t == txIn && d == sqllex.Postgres:
		return txFailed
	}
	if failed {
		return t
	}
	return to
}
