package completion

import (
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// position is what may go at the cursor.
type position int

const (
	posKeyword  position = iota // clause keywords only
	posStart                    // statement-start keywords
	posRelation                 // relation names
	posColumn                   // columns of the scope, then clause keywords
)

// ident is one name part as written: unquoted text, and whether it was quoted.
type ident struct {
	name   string
	raw    string // the token as typed, valid as a reference in this statement
	quoted bool
}

// ref is one relation the statement names: [schema.]name [[AS] alias].
type ref struct {
	schema, name ident // schema.name == "" when unqualified
	alias        string
	aliasRaw     string // as typed
}

// analysis is what the statement says about the cursor.
type analysis struct {
	pos   position
	scope []ref
	ctes  []string
}

// analyze walks toks (the statement's significant tokens). Those ending at or before cut decide
// the position; the scope comes from every token except the one starting at skip (the prefix).
func analyze(toks []sqllex.Token, cut, skip int, d sqllex.Dialect) analysis {
	a := analysis{pos: walk(before(toks, cut), d)}
	a.scope, a.ctes = scope(toks, skip)
	return a
}

// walk finds the position from the tokens before the prefix, back to front, tracking depth.
func walk(toks []sqllex.Token, d sqllex.Dialect) position {
	n := len(toks)
	if n == 0 {
		return posStart
	}
	last := toks[n-1]
	switch upper(last) {
	case "FROM", "JOIN", "INTO", "TABLE", "TRUNCATE":
		return posRelation
	case "UPDATE":
		if n == 1 || upper(toks[n-2]) != "FOR" {
			return posRelation
		}
	case "DESC", "DESCRIBE":
		if n == 1 && d == sqllex.MySQL {
			return posRelation
		}
	case "ON": // CREATE [UNIQUE] INDEX name ON
		if n >= 3 && upper(toks[n-3]) == "INDEX" {
			return posRelation
		}
	}
	depth := 0
	for j := n - 1; j >= 0; j-- {
		t := toks[j]
		switch t.Text {
		case ")":
			depth++
			continue
		case "(":
			if depth > 0 {
				depth--
				continue
			}
			if p, ok := paren(toks[:j], j == n-1); ok {
				return p
			}
			continue // a grouping parenthesis: the outer clause decides
		}
		if depth > 0 || t.Kind != sqllex.Keyword {
			continue
		}
		switch upper(t) {
		case "FROM":
			if last.Text == "," {
				return posRelation
			}
			return posKeyword // after a relation: the alias position or later
		case "JOIN", "UPDATE", "INTO", "TABLE", "LIMIT", "OFFSET", "VALUES":
			return posKeyword
		case "SELECT", "WHERE", "AND", "OR", "ON", "BY", "HAVING", "SET", "RETURNING", "USING", "WHEN", "THEN", "ELSE":
			return posColumn
		}
	}
	return posKeyword
}

// paren decides an unmatched "(" from the token before it; ok is false for a grouping one.
// first is true when the "(" is the last token before the prefix.
func paren(pre []sqllex.Token, first bool) (position, bool) {
	if len(pre) == 0 {
		return posStart, first
	}
	tb := pre[len(pre)-1]
	switch {
	case isName(tb) && intoBefore(pre):
		return posColumn, true // INSERT INTO t (column list
	case upper(tb) == "USING":
		return posColumn, true
	case upper(tb) == "IN" || upper(tb) == "EXISTS" || upper(tb) == "FROM" || tb.Kind == sqllex.Op:
		return posStart, first // a subquery starts here; inside a value list the outer clause decides
	case tb.Kind == sqllex.Word || tb.Kind == sqllex.QuotedIdent:
		return posColumn, true // function arguments
	}
	return 0, false
}

// intoBefore: pre ends with INTO [schema.]name.
func intoBefore(pre []sqllex.Token) bool {
	k := len(pre) - 1
	for k >= 2 && pre[k-1].Text == "." && isName(pre[k-2]) {
		k -= 2
	}
	return k >= 1 && upper(pre[k-1]) == "INTO"
}

// scope collects every relation after FROM, JOIN, UPDATE and INTO, at any depth (flat), and
// the CTE names (name AS ( ). The token at skip, the prefix being typed, is left out.
// shortcut: flat per-statement scope, upgrade to per-depth scope when a user reports a wrong column offer.
func scope(toks []sqllex.Token, skip int) (refs []ref, ctes []string) {
	toks = dropAt(toks, skip)
	for i, t := range toks {
		if isName(t) && i+2 < len(toks) && upper(toks[i+1]) == "AS" && toks[i+2].Text == "(" {
			ctes = append(ctes, unquote(t.Text))
			continue
		}
		kw := upper(t)
		if kw != "FROM" && kw != "JOIN" && kw != "UPDATE" && kw != "INTO" {
			continue
		}
		for j := i + 1; ; {
			r, next, ok := parseRef(toks, j, kw == "INTO")
			if !ok {
				break
			}
			refs = append(refs, r)
			if kw != "FROM" || next >= len(toks) || toks[next].Text != "," {
				break
			}
			j = next + 1
		}
	}
	return refs, ctes
}

func dropAt(toks []sqllex.Token, pos int) []sqllex.Token {
	for i, t := range toks {
		if t.Pos == pos {
			return append(toks[:i:i], toks[i+1:]...)
		}
	}
	return toks
}

// parseRef reads [schema.]name [[AS] alias] at j. A name followed by "(" is a function or a
// subquery and adds nothing, except after INTO, where "(" opens the column list.
func parseRef(toks []sqllex.Token, j int, into bool) (r ref, next int, ok bool) {
	if j >= len(toks) || !isName(toks[j]) || structural[upper(toks[j])] {
		return r, j, false
	}
	r.name = identOf(toks[j])
	j++
	if j+1 < len(toks) && toks[j].Text == "." && isName(toks[j+1]) {
		r.schema, r.name = r.name, identOf(toks[j+1])
		j += 2
	}
	if j < len(toks) && toks[j].Text == "(" && !into {
		return ref{}, j, false
	}
	switch {
	case j < len(toks) && upper(toks[j]) == "AS":
		if j+1 < len(toks) && isName(toks[j+1]) {
			r.alias, r.aliasRaw = unquote(toks[j+1].Text), toks[j+1].Text
			j++
		}
		j++
	case j < len(toks) && (toks[j].Kind == sqllex.Word || toks[j].Kind == sqllex.QuotedIdent):
		r.alias, r.aliasRaw = unquote(toks[j].Text), toks[j].Text
		j++
	}
	return r, j, true
}

// structural keywords never name a relation (a keyword such as USER still can).
var structural = map[string]bool{
	"SELECT": true, "WHERE": true, "ON": true, "SET": true, "JOIN": true, "LEFT": true, "RIGHT": true,
	"INNER": true, "FULL": true, "CROSS": true, "NATURAL": true, "OUTER": true, "VALUES": true,
	"LATERAL": true, "ONLY": true, "GROUP": true, "ORDER": true, "LIMIT": true, "USING": true,
	"DEFAULT": true, "IGNORE": true, "LOW_PRIORITY": true, "HIGH_PRIORITY": true, "STRAIGHT_JOIN": true,
}

func isName(t sqllex.Token) bool {
	return t.Kind == sqllex.Word || t.Kind == sqllex.QuotedIdent || t.Kind == sqllex.Keyword
}

func identOf(t sqllex.Token) ident {
	return ident{name: unquote(t.Text), raw: t.Text, quoted: t.Kind == sqllex.QuotedIdent}
}

func upper(t sqllex.Token) string {
	if t.Kind != sqllex.Keyword {
		return ""
	}
	return strings.ToUpper(t.Text)
}

// unquote strips the quotes of a quoted identifier ("x", `x`, [x]) and undoubles inner quotes.
func unquote(s string) string {
	if len(s) < 2 {
		return s
	}
	switch q := s[0]; q {
	case '"', '`':
		return strings.ReplaceAll(s[1:len(s)-1], string([]byte{q, q}), string(q))
	case '[':
		return s[1 : len(s)-1]
	}
	return s
}
