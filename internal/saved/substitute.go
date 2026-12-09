package saved

import (
	"fmt"
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// arityError is a wrong argument count; the caller adds the query name.
type arityError struct{ n, k int }

func (e arityError) Error() string {
	s := "s"
	if e.n == 1 {
		s = ""
	}
	return fmt.Sprintf("takes %d argument%s, got %d", e.n, s, e.k)
}

func isWord(c byte) bool {
	return c == '_' || c == '$' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// placeholder is one $n: its byte range in the text and n (1 to 9).
type placeholder struct{ start, end, n int }

// placeholders finds every $1..$9 outside strings, comments, quoted identifiers and
// unterminated tokens. A MySQL executable comment is code, so it is scanned.
func placeholders(text string, d sqllex.Dialect) ([]placeholder, error) {
	var out []placeholder
	for _, t := range sqllex.Tokenize(text, d) {
		switch t.Kind {
		case sqllex.String, sqllex.Comment, sqllex.QuotedIdent, sqllex.Error:
			continue
		}
		for i := t.Pos; i < t.Pos+len(t.Text); i++ {
			if text[i] != '$' || i > 0 && isWord(text[i-1]) {
				continue
			}
			j := i + 1
			for j < len(text) && '0' <= text[j] && text[j] <= '9' {
				j++
			}
			switch {
			case j == i+1:
				continue // $$ and $tag$ belong to the lexer
			case j > i+2 || text[i+1] == '0':
				return nil, fmt.Errorf("placeholder %s is not supported, use $1 to $9", text[i:j])
			case j < len(text) && isWord(text[j]) && text[j] != '$':
				continue // $1x is a name
			}
			out = append(out, placeholder{i, j, int(text[i+1] - '0')})
		}
	}
	return out, nil
}

// Substitute replaces $1..$9 by the arguments, as typed text, in one pass. The argument
// count must equal the highest placeholder. Errors never contain the text or an argument.
func Substitute(text string, args []string, d sqllex.Dialect) (string, error) {
	ps, err := placeholders(text, d)
	if err != nil {
		return "", err
	}
	n := 0
	for _, p := range ps {
		n = max(n, p.n)
	}
	if len(args) != n {
		return "", arityError{n, len(args)}
	}
	var b strings.Builder
	last := 0
	for _, p := range ps {
		b.WriteString(text[last:p.start])
		b.WriteString(args[p.n-1])
		last = p.end
	}
	b.WriteString(text[last:])
	return b.String(), nil
}
