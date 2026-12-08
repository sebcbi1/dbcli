// Package safety decides, before a statement is sent, whether dbcli may send it:
// read-only refuses writes, and destructive statements ask first.
package safety

import (
	"errors"
	"fmt"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// Confirmer asks a yes/no question and returns true only for yes. nil means no one can be asked.
type Confirmer func(question string) (bool, error)

var (
	ErrNotSQL   = errors.New("not a SQL statement") // meta line, open text or empty: never sent
	ErrReadOnly = errors.New("read-only mode is on")
	ErrDeclined = errors.New("not confirmed")
)

// Guard holds the settings for one session.
type Guard struct {
	dialect           sqllex.Dialect
	readOnly, confirm bool
	ask               Confirmer
}

// New builds the guard from resolved settings. The dialect comes from s.Driver.
func New(s config.Settings, ask Confirmer) Guard {
	return Guard{sqllex.DialectFor(s.Driver), s.ReadOnly, s.ConfirmDestructive, ask}
}

// Check returns nil when stmt may be sent. Otherwise the error wraps one sentinel and
// names the statement's first keyword (WITH, DELETE, ...), never its text.
func (g Guard) Check(stmt sqllex.Stmt) error {
	if stmt.Meta || stmt.Open {
		return ErrNotSQL
	}
	info := sqllex.Classify(stmt.Text, g.dialect)
	if info.Class == sqllex.Empty {
		return ErrNotSQL
	}
	toks := words(stmt.Text, g.dialect)
	kw := "statement"
	if len(toks) > 0 && toks[0].word != "" {
		kw = toks[0].word
	}
	if g.readOnly && info.Class == sqllex.Write {
		return fmt.Errorf("%w: %s", ErrReadOnly, kw)
	}
	if !g.confirm || !destructive(toks) {
		return nil
	}
	if g.ask != nil {
		if ok, err := g.ask("Run " + kw + "? It can change many rows or remove objects."); ok && err == nil {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrDeclined, kw)
}
