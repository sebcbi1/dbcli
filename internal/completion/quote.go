package completion

import (
	"regexp"
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

var (
	plainLower = regexp.MustCompile(`^[a-z_][a-z0-9_$]*$`)       // PostgreSQL folds upper case
	plainMixed = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]*$`) // MySQL, SQLite
)

// quoteChar is the dialect's identifier quote.
func quoteChar(d sqllex.Dialect) byte {
	if d == sqllex.MySQL {
		return '`'
	}
	return '"'
}

// quoteIdent is name as it must be typed: plain when it matches the dialect's plain form and is
// not a keyword, else quoted with the quote doubled inside.
// shortcut: the whole sqllex keyword set triggers quoting, so "name" or "date" is quoted too (valid, only ugly); upgrade with per-dialect reserved lists.
func quoteIdent(name string, d sqllex.Dialect) string {
	plain := plainMixed
	if d == sqllex.Postgres {
		plain = plainLower
	}
	if plain.MatchString(name) && !sqllex.IsKeyword(name) {
		return name
	}
	return quoteWith(name, quoteChar(d), true)
}

// quoteWith quotes name with q ('"', '`' or '['); the closing quote is left out when close is false.
func quoteWith(name string, q byte, close bool) string {
	end := q
	if q == '[' {
		end = ']'
	}
	s := string(q) + strings.ReplaceAll(name, string(end), string([]byte{end, end}))
	if close {
		s += string(end)
	}
	return s
}
