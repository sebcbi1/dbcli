package sqllex

import "strings"

// Context describes the text around a cursor, for completion.
type Context struct {
	Prefix             string   // the word being typed, up to the cursor, without quotes or escapes; "" if none
	PrefixStart        int      // byte offset of the first byte of that word, including an opening quote; equals the cursor if there is no prefix
	PrefixQuote        rune     // 0, '"', '`' or '[' : the quote the word was opened with
	Qualifier          []string // "a.b.<cursor>" gives ["a", "b"], each part unquoted
	PrevKeyword        string   // the last keyword before the prefix in the same statement, upper-case
	InString           bool
	InComment          bool
	StmtStart, StmtEnd int // the statement that contains the cursor
}

// ContextAt describes byte offset off in src. Statements are split first, so
// context never reaches into a previous statement.
func ContextAt(src string, off int, env Env) Context {
	off = min(max(off, 0), len(src))
	d := env.Dialect
	// Find the statement that owns the cursor: the first whose terminator
	// starts at or after it. seg is where its text (with leading comments) begins.
	seg, c := 0, Context{StmtStart: off, StmtEnd: off} // after the last terminator: a new, empty statement
	sp := NewSplitter(strings.NewReader(src), env)
	for {
		st, err := sp.Next()
		if err != nil {
			break
		}
		if off <= st.term {
			c.StmtStart, c.StmtEnd = min(st.Start, off), max(st.End, off)
			break
		}
		seg = st.next
	}

	toks := Tokenize(src[seg:off], d)
	c.PrefixStart = off
	i := len(toks) - 1 // the token that ends at the cursor
	if i >= 0 {
		t := toks[i]
		t.Pos += seg
		switch {
		case t.Kind == Comment || t.Kind == Error && strings.HasPrefix(t.Text, "/*"):
			c.InComment = !strings.HasSuffix(t.Text, "*/") || len(t.Text) < 4
		case t.Kind == Error && quotedPrefix(t.Text[0], d):
			c.Prefix, c.PrefixStart, c.PrefixQuote = unquote(t.Text+string(closing(t.Text[0]))), t.Pos, rune(t.Text[0])
			i--
		case t.Kind == Error:
			c.InString = true
		case t.Kind == Word || t.Kind == Keyword:
			c.Prefix, c.PrefixStart = t.Text, t.Pos
			i--
		}
	}
	if c.InString || c.InComment {
		return c
	}
	// Qualifier: ident "." ident "." just before the prefix.
	for i >= 1 && toks[i].Text == "." && isIdent(toks[i-1]) {
		c.Qualifier = append([]string{unquote(toks[i-1].Text)}, c.Qualifier...)
		i -= 2
	}
	for ; i >= 0; i-- {
		if toks[i].Kind == Keyword {
			c.PrevKeyword = strings.ToUpper(toks[i].Text)
			break
		}
	}
	return c
}

func quotedPrefix(q byte, d Dialect) bool {
	return q == '`' || q == '"' && d != MySQL || q == '[' && d == SQLite
}

func closing(q byte) byte {
	if q == '[' {
		return ']'
	}
	return q
}

func isIdent(t Token) bool {
	return t.Kind == Word || t.Kind == Keyword || t.Kind == QuotedIdent
}

// unquote strips the quotes of a quoted identifier and undoubles inner quotes.
func unquote(s string) string {
	switch q := s[0]; q {
	case '"', '`':
		return strings.ReplaceAll(s[1:len(s)-1], string([]byte{q, q}), string(q))
	case '[':
		return s[1 : len(s)-1]
	}
	return s
}
