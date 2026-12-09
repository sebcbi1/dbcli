// Package completion answers what can be typed at the cursor, from memory: keywords, relation
// and column names of the cached schema, and backslash commands.
package completion

import (
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// ArgKind is what follows a backslash command's name.
type ArgKind int

const (
	ArgNone     ArgKind = iota
	ArgRelation         // a relation name
	ArgDatabase         // a database name: nothing is offered in v1
	ArgFree             // anything
)

// MetaCommand is one backslash command, converted from meta's Commands by cmd/dbcli.
type MetaCommand struct {
	Name string // "\dt", with the backslash
	Arg  ArgKind
}

// Options configures a Completer.
type Options struct {
	Dialect  sqllex.Dialect
	Snapshot func() *schema.Snapshot // schema.Cache.Snapshot; nil, or returning nil, gives keywords only
	Meta     []MetaCommand
}

// Completer implements repl.Completer. It is safe for concurrent use.
type Completer struct {
	o      Options
	start  keywords // statement-start keywords
	clause keywords
	meta   []MetaCommand // sorted by name
}

const (
	maxItems = 50
	maxStmt  = 256 << 10
)

// New builds a Completer; the keyword lists are built here, once.
func New(o Options) *Completer {
	c := &Completer{
		o:      o,
		start:  newKeywords(startCommon, startDialect[o.Dialect]),
		clause: newKeywords(clauseCommon, clauseDialect[o.Dialect]),
		meta:   slices.Clone(o.Meta),
	}
	slices.SortFunc(c.meta, func(a, b MetaCommand) int { return strings.Compare(a.Name, b.Name) })
	return c
}

// Complete returns the items for the word before cursor. It never fails: a cursor out of range or
// inside a rune is clamped, and an unknown context gives no items.
func (c *Completer) Complete(src string, cursor int) repl.Completion {
	cursor = clamp(src, cursor)
	d := c.o.Dialect
	ctx := sqllex.ContextAt(src, cursor, sqllex.Env{Dialect: d})
	none := repl.Completion{Start: cursor}
	if ctx.InString || ctx.InComment {
		return none
	}
	stmt := src[ctx.StmtStart:ctx.StmtEnd]
	if strings.HasPrefix(stmt, `\`) {
		return c.backslash(src, ctx.StmtStart, cursor)
	}
	out := repl.Completion{Start: ctx.PrefixStart}
	if len(stmt) > maxStmt {
		// shortcut: statements over 256 KiB get keywords only to keep the 10 ms bound, upgrade by caching the token slice per statement.
		out.Items = c.keywordItems(c.clause, ctx.Prefix, kwUpper(ctx.Prefix, nil, src[:ctx.StmtStart], d))
		return out
	}
	toks, a := readStmt(src, ctx, d)
	if ctx.PrefixQuote != 0 || len(ctx.Qualifier) > 0 {
		return out // names only: T47b's index answers these
	}
	up := kwUpper(ctx.Prefix, before(toks, ctx.PrefixStart), src[:ctx.StmtStart], d)
	switch a.pos {
	case posStart:
		out.Items = c.keywordItems(c.start, ctx.Prefix, up)
	case posKeyword, posColumn:
		out.Items = c.keywordItems(c.clause, ctx.Prefix, up)
	}
	return out
}

// readStmt tokenizes the cursor's statement (offsets in src) and analyzes it.
func readStmt(src string, ctx sqllex.Context, d sqllex.Dialect) ([]sqllex.Token, analysis) {
	toks := significant(sqllex.Tokenize(src[ctx.StmtStart:ctx.StmtEnd], d))
	for i := range toks {
		toks[i].Pos += ctx.StmtStart
	}
	cut := ctx.PrefixStart
	if b, q := before(toks, cut), 2*len(ctx.Qualifier); q > 0 && len(b) >= q { // the walk starts before "a.b."
		cut = b[len(b)-q].Pos
	}
	return toks, analyze(toks, cut, ctx.PrefixStart, d)
}

// backslash completes a backslash line starting at start: the command word, or its argument.
func (c *Completer) backslash(src string, start, cursor int) repl.Completion {
	typed := src[start:cursor]
	sp := strings.LastIndexAny(typed, " \t")
	if sp < 0 { // the command word: case-sensitive, \d is not \D
		var items []repl.Item
		for _, m := range c.meta {
			if strings.HasPrefix(m.Name, typed) && len(items) < maxItems {
				items = append(items, repl.Item{Text: m.Name, Detail: "command"})
			}
		}
		return repl.Completion{Start: start, Items: dropExact(items, typed)}
	}
	// shortcut: backslash arguments are split on spaces, so a table name with a space or a dot in it is not completed; upgrade with meta-commands' own tokenizer.
	argStart := start + sp + 1
	if i := strings.LastIndexByte(typed[sp+1:], '.'); i >= 0 {
		argStart += i + 1
	}
	return repl.Completion{Start: argStart} // relation arguments come with T47b's index
}

// keywordItems is the keywords starting with prefix, in the case the user types.
func (c *Completer) keywordItems(k keywords, prefix string, up bool) []repl.Item {
	p := strings.ToLower(prefix)
	list := k.lower
	if up {
		list = k.upper
	}
	var items []repl.Item
	for i := sort.SearchStrings(k.lower, p); i < len(k.lower) && strings.HasPrefix(k.lower[i], p) && len(items) < maxItems; i++ {
		items = append(items, repl.Item{Text: list[i], Detail: "keyword"})
	}
	return dropExact(items, prefix)
}

// dropExact drops a lone item equal to what is typed, so Tab on a finished word offers nothing.
func dropExact(items []repl.Item, typed string) []repl.Item {
	if len(items) == 1 && strings.EqualFold(items[0].Text, typed) {
		return nil
	}
	return items
}

// kwUpper: a prefix of two or more letters decides; then the last keyword typed in the statement,
// then in the text before it; else upper case.
func kwUpper(prefix string, stmt []sqllex.Token, earlier string, d sqllex.Dialect) bool {
	if countLetters(prefix) >= 2 {
		return !strings.ContainsFunc(prefix, unicode.IsLower)
	}
	for _, toks := range [][]sqllex.Token{stmt, sqllex.Tokenize(earlier, d)} {
		for i := len(toks) - 1; i >= 0; i-- {
			if toks[i].Kind == sqllex.Keyword {
				return !strings.ContainsFunc(toks[i].Text, unicode.IsLower)
			}
		}
	}
	return true
}

func countLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// before is the tokens that end at or before off.
func before(toks []sqllex.Token, off int) []sqllex.Token {
	n := 0
	for n < len(toks) && toks[n].Pos+len(toks[n].Text) <= off {
		n++
	}
	return toks[:n]
}

// significant drops spaces and comments, in place.
func significant(toks []sqllex.Token) []sqllex.Token {
	return slices.DeleteFunc(toks, func(t sqllex.Token) bool { return t.Kind == sqllex.Space || t.Kind == sqllex.Comment })
}

// clamp puts cursor in [0, len(src)] on a rune boundary, moving back.
func clamp(src string, cursor int) int {
	cursor = min(max(cursor, 0), len(src))
	for cursor > 0 && cursor < len(src) && !utf8.RuneStart(src[cursor]) {
		cursor--
	}
	return cursor
}
