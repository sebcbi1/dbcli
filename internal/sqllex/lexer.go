package sqllex

import (
	"iter"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind is the kind of a token.
type Kind int

const (
	Space Kind = iota
	Comment
	ExecComment // MySQL /*! ... */ and /*M! ... */: code for the server
	Keyword
	Word
	QuotedIdent
	String
	Number
	Param
	Op
	Punct
	Error // an unterminated string, identifier or comment, to the end of input
)

// Token is one lexical unit. Pos plus len(Text) is its exact byte range.
type Token struct {
	Kind Kind
	Text string
	Pos  int
}

// Tokenize returns every token, including spaces and comments, so the
// concatenation of Text equals the source.
func Tokenize(src string, d Dialect) []Token { return slices.Collect(Tokens(src, d)) }

// Tokens yields the tokens of Tokenize one at a time, without building the slice.
func Tokens(src string, d Dialect) iter.Seq[Token] {
	return func(yield func(Token) bool) {
		for i := 0; i < len(src); {
			k, n := scan(src[i:], d)
			if !yield(Token{k, src[i : i+n], i}) {
				return
			}
			i += n
		}
	}
}

const opChars = "+-*/<>=~!@#%^&|?:"

// scan returns the kind and byte length of the token at the start of s
// (len(s) > 0). An unterminated token is Error and runs to the end of s.
func scan(s string, d Dialect) (Kind, int) {
	c := s[0]
	switch {
	case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
		return Space, spaceLen(s)
	case isLineComment(s, d):
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return Comment, i
		}
		return Comment, len(s)
	case strings.HasPrefix(s, "/*"):
		return blockComment(s, d)
	case d == Oracle && qQuoteAt(s) > 0:
		return qQuoted(s, qQuoteAt(s))
	case c == '\'':
		return quoted(s, '\'', d == MySQL, String)
	case (c == 'e' || c == 'E') && d == Postgres && len(s) > 1 && s[1] == '\'':
		k, n := quoted(s[1:], '\'', true, String)
		return k, n + 1
	case c == '"':
		if d == MySQL {
			return quoted(s, '"', true, String)
		}
		return quoted(s, '"', false, QuotedIdent)
	case c == '`':
		return quoted(s, '`', false, QuotedIdent)
	case c == '[' && d == SQLite:
		if i := strings.IndexByte(s, ']'); i >= 0 {
			return QuotedIdent, i + 1
		}
		return Error, len(s)
	case c == '[' && d == MSSQL:
		return quoted(s, ']', false, QuotedIdent)
	case c == '$':
		return dollar(s, d)
	case c == '\\':
		return Op, 1 // never merged, so \dt is Op("\") Word("dt")
	case (c == '@' || c == ':') && (d == MySQL || d == SQLite) && isParamName(s[1:]),
		c == '@' && d == MSSQL && isParamName(s[1:]):
		n := 1
		if (d == MySQL || d == MSSQL) && strings.HasPrefix(s, "@@") {
			n = 2
		}
		return Param, n + wordLen(s[n:])
	case isDigit(c) || c == '.' && len(s) > 1 && isDigit(s[1]):
		return Number, numberLen(s)
	case strings.IndexByte("(),;.[]{}", c) >= 0:
		return Punct, 1
	case strings.IndexByte(opChars, c) >= 0:
		n := 1
		for n < len(s) && strings.IndexByte(opChars, s[n]) >= 0 && !isLineComment(s[n:], d) && !strings.HasPrefix(s[n:], "/*") {
			n++
		}
		return Op, n
	case isWordStart(s):
		n := wordLen(s)
		if IsKeyword(s[:n]) {
			return Keyword, n
		}
		return Word, n
	}
	_, n := utf8.DecodeRuneInString(s)
	return Op, n
}

// qQuoteAt returns the offset of the quote of an Oracle q'X...X' or Nq'X...X' string at s, or 0.
func qQuoteAt(s string) int {
	i := 1
	if c := s[0]; c == 'n' || c == 'N' {
		i = 2
	}
	if len(s) > i && (s[i-1] == 'q' || s[i-1] == 'Q') && s[i] == '\'' {
		return i
	}
	return 0
}

// qQuoted scans an Oracle alternative-quoting string whose quote is at i: q'[...]', q'!...!'.
func qQuoted(s string, i int) (Kind, int) {
	if len(s) < i+2 {
		return Error, len(s)
	}
	open := s[i+1]
	end := open
	if j := strings.IndexByte("[{(<", open); j >= 0 {
		end = "]})>"[j]
	}
	if k := strings.Index(s[i+2:], string(end)+"'"); k >= 0 {
		return String, i + 2 + k + 2
	}
	return Error, len(s)
}

func spaceLen(s string) int {
	n := 0
	for n < len(s) && strings.IndexByte(" \t\n\r\f\v", s[n]) >= 0 {
		n++
	}
	return n
}

func isLineComment(s string, d Dialect) bool {
	if d == MySQL && s[0] == '#' {
		return true
	}
	if !strings.HasPrefix(s, "--") {
		return false
	}
	// MySQL needs a space or control character after --, as the server does.
	return d != MySQL || len(s) == 2 || s[2] <= ' '
}

func blockComment(s string, d Dialect) (Kind, int) {
	kind := Comment
	if d == MySQL && (strings.HasPrefix(s, "/*!") || strings.HasPrefix(s, "/*M!")) {
		kind = ExecComment
	}
	depth := 0
	for i := 0; i+1 < len(s); i++ {
		switch {
		case s[i] == '/' && s[i+1] == '*' && (depth == 0 || d == Postgres):
			depth++
			i++
		case s[i] == '*' && s[i+1] == '/':
			depth--
			i++
			if depth == 0 {
				return kind, i + 1
			}
		}
	}
	return Error, len(s)
}

// quoted scans a q-quoted token; a doubled q is an escape, and so is a
// backslash when backslash is true.
func quoted(s string, q byte, backslash bool, kind Kind) (Kind, int) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if backslash {
				i++
			}
		case q:
			if i+1 < len(s) && s[i+1] == q {
				i++
				continue
			}
			return kind, i + 1
		}
	}
	return Error, len(s)
}

// dollar scans $digits (a Param in every dialect) and, in PostgreSQL, a
// $tag$ ... $tag$ body (one String token); elsewhere only $$ ... $$ (Snowflake, CQL).
func dollar(s string, d Dialect) (Kind, int) {
	if len(s) > 1 && isDigit(s[1]) {
		n := 2
		for n < len(s) && isDigit(s[n]) {
			n++
		}
		return Param, n
	}
	if d == Postgres || d == Generic && len(s) > 1 && s[1] == '$' {
		// A tag must close within the splitter's lookahead (PostgreSQL caps identifiers at 63 bytes anyway).
		t := 1
		for t < len(s) && t < lookahead-1 && (s[t] == '_' || isLetter(s[t]) || t > 1 && isDigit(s[t])) {
			t++
		}
		if t < len(s) && s[t] == '$' {
			tag := s[:t+1]
			if i := strings.Index(s[t+1:], tag); i >= 0 {
				return String, t + 1 + i + len(tag)
			}
			return Error, len(s)
		}
	}
	return Op, 1
}

func numberLen(s string) int {
	if len(s) > 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') && isHex(s[2]) {
		n := 2
		for n < len(s) && isHex(s[n]) {
			n++
		}
		return n
	}
	n := 0
	for n < len(s) && isDigit(s[n]) {
		n++
	}
	if n < len(s) && s[n] == '.' {
		n++
		for n < len(s) && isDigit(s[n]) {
			n++
		}
	}
	if n+1 < len(s) && (s[n] == 'e' || s[n] == 'E') {
		m := n + 1
		if s[m] == '+' || s[m] == '-' {
			m++
		}
		if m < len(s) && isDigit(s[m]) {
			for m < len(s) && isDigit(s[m]) {
				m++
			}
			n = m
		}
	}
	return n
}

func isWordStart(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return r == '_' || unicode.IsLetter(r)
}

func isParamName(s string) bool {
	if strings.HasPrefix(s, "@") {
		s = s[1:]
	}
	return s != "" && isWordStart(s)
}

// wordLen is the length of the identifier at s: letters, digits, _ and $.
func wordLen(s string) int {
	n := 0
	for n < len(s) {
		r, w := utf8.DecodeRuneInString(s[n:])
		if r != '_' && r != '$' && !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			break
		}
		n += w
	}
	return n
}

func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 }
func isHex(c byte) bool    { return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }
