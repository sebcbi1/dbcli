package safety

import (
	"regexp"
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// tok is a significant token: the upper-case text of a word or keyword ("" for
// anything else) and its parenthesis depth.
type tok struct {
	word  string
	depth int
}

var execPrefix = regexp.MustCompile(`^/\*M?!\d*`)

// words flattens a statement into significant tokens; a MySQL executable
// comment's body is scanned as code.
func words(text string, d sqllex.Dialect) []tok {
	var out []tok
	depth := 0
	var walk func(string)
	walk = func(s string) {
		for _, t := range sqllex.Tokenize(s, d) {
			switch t.Kind {
			case sqllex.Space, sqllex.Comment:
				continue
			case sqllex.ExecComment:
				walk(strings.TrimSuffix(execPrefix.ReplaceAllString(t.Text, ""), "*/"))
				continue
			}
			if t.Text == ")" && depth > 0 {
				depth--
			}
			w := ""
			if t.Kind == sqllex.Word || t.Kind == sqllex.Keyword {
				w = strings.ToUpper(t.Text)
			}
			out = append(out, tok{w, depth})
			if t.Text == "(" {
				depth++
			}
		}
	}
	walk(text)
	return out
}

// exempt words before DELETE or UPDATE: ON DELETE CASCADE, ON DUPLICATE KEY
// UPDATE, FOR NO KEY UPDATE, DO UPDATE, FOR UPDATE.
var exempt = map[string]bool{"ON": true, "KEY": true, "DO": true, "FOR": true}

// destructive reports whether a statement can change many rows or remove objects.
// shortcut: destructive is a keyword scan, not a grammar. It also confirms these statements, which the tests pin as asks: a DROP word in ALTER ... DROP DEFAULT or CREATE TEMP TABLE ... ON COMMIT DROP; a DELETE or UPDATE inside a CREATE TRIGGER body; a trigger event such as AFTER DELETE ON t or BEFORE UPDATE OF c ON t; GRANT or REVOKE naming the DELETE or UPDATE privilege. It never confirms a quoted identifier or a string.
func destructive(toks []tok) bool {
	for i, t := range toks {
		switch t.word {
		case "DROP", "TRUNCATE":
			return true
		case "DELETE", "UPDATE":
			if i > 0 && exempt[toks[i-1].word] {
				continue
			}
			if !whereAhead(toks[i+1:], t.depth) {
				return true
			}
		}
	}
	return false
}

// whereAhead reports a WHERE at depth d before the enclosing parenthesis closes.
func whereAhead(rest []tok, d int) bool {
	for _, t := range rest {
		if t.depth < d {
			return false
		}
		if t.depth == d && t.word == "WHERE" {
			return true
		}
	}
	return false
}
