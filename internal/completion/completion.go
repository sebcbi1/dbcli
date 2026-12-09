// Package completion answers what can be typed at the cursor, from memory: keywords, relation
// and column names of the cached schema, and backslash commands.
package completion

import (
	"slices"
	"strings"
	"sync/atomic"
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
	ArgSaved            // a saved query name (Options.Saved), first argument only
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
	Saved    func() []string // saved.Handler.Names, sorted; nil offers no names
}

// Completer implements repl.Completer. It is safe for concurrent use.
type Completer struct {
	o      Options
	start  keywords // statement-start keywords
	clause keywords
	meta   []MetaCommand // sorted by name
	idx    atomic.Pointer[index]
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
		out.Items = match(ctx.Prefix, c.clause.list(kwUpper(ctx.Prefix, nil, src[:ctx.StmtStart], d)))
		return out
	}
	toks, a, quals := readStmt(src, ctx, d)
	x := c.index()
	up := kwUpper(ctx.Prefix, before(toks, ctx.PrefixStart), src[:ctx.StmtStart], d)
	kw := c.clause.list(up)
	switch {
	case len(quals) > 0:
		if x != nil {
			out.Items = x.qualified(a, quals, ctx.Prefix)
		}
	case a.pos == posStart:
		out.Items = match(ctx.Prefix, c.start.list(up))
	case a.pos == posKeyword:
		out.Items = match(ctx.Prefix, kw)
	case a.pos == posRelation:
		if x != nil {
			out.Items = match(ctx.Prefix, x.visible, x.schemas, cteEntries(a.ctes, d))
		}
	case a.pos == posColumn:
		out.Items = x.columnItems(a, ctx.Prefix, kw)
	}
	if ctx.PrefixQuote != 0 {
		out.Items = requote(out.Items, byte(ctx.PrefixQuote), cursor < len(src) && src[cursor] == closeOf(byte(ctx.PrefixQuote)), d)
	}
	return out
}

// index is the index of the current snapshot, built on the first call that sees it; nil without one.
// shortcut: the index is built on the calling goroutine at the first keystroke after a reload, not in the background; upgrade if the cold benchmark exceeds 10 ms on a 50,000-table database.
func (c *Completer) index() *index {
	if c.o.Snapshot == nil {
		return nil
	}
	s := c.o.Snapshot()
	if s == nil {
		return nil
	}
	if x := c.idx.Load(); x != nil && x.snap == s {
		return x
	}
	x := buildIndex(s, c.o.Dialect)
	c.idx.Store(x)
	return x
}

// readStmt tokenizes the cursor's statement (offsets in src) and analyzes it. quals is the
// qualifier before the prefix (a.b.), as written.
func readStmt(src string, ctx sqllex.Context, d sqllex.Dialect) (toks []sqllex.Token, a analysis, quals []ident) {
	toks = significant(sqllex.Tokenize(src[ctx.StmtStart:ctx.StmtEnd], d))
	for i := range toks {
		toks[i].Pos += ctx.StmtStart
	}
	cut := ctx.PrefixStart
	if b, q := before(toks, cut), 2*len(ctx.Qualifier); q > 0 && len(b) >= q { // the walk starts before "a.b."
		cut = b[len(b)-q].Pos
		for k, name := range ctx.Qualifier {
			id := ident{name: name}
			if t := b[len(b)-q+2*k]; isName(t) {
				id = identOf(t)
			}
			quals = append(quals, id)
		}
	}
	return toks, analyze(toks, cut, ctx.PrefixStart, d), quals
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
	arg, out := typed[sp+1:], repl.Completion{Start: start + sp + 1}
	cmd, rest := typed[:strings.IndexAny(typed, " \t")], strings.TrimLeft(typed[strings.IndexAny(typed, " \t"):], " \t")
	kind := c.argKind(cmd)
	if kind == ArgSaved {
		if c.o.Saved != nil && rest == arg { // the name is the first argument; later ones are values
			names := c.o.Saved()
			for i, _ := slices.BinarySearch(names, arg); i < len(names) && strings.HasPrefix(names[i], arg) && len(out.Items) < maxItems; i++ {
				out.Items = append(out.Items, repl.Item{Text: names[i], Detail: "saved query"})
			}
			out.Items = dropExact(out.Items, arg)
		}
		return out
	}
	x := c.index()
	if x == nil || kind != ArgRelation {
		if i := strings.LastIndexByte(arg, '.'); i >= 0 {
			out.Start += i + 1
		}
		return out
	}
	if i := strings.LastIndexByte(arg, '.'); i >= 0 {
		out.Start += i + 1
		out.Items = match(arg[i+1:], x.schemaRels(identOf(sqllex.Token{Text: arg[:i], Kind: quotedKind(arg[:i])})))
		return out
	}
	out.Items = match(arg, x.visible, x.schemas)
	return out
}

func (c *Completer) argKind(name string) ArgKind {
	if i, ok := slices.BinarySearchFunc(c.meta, name, func(m MetaCommand, n string) int { return strings.Compare(m.Name, n) }); ok {
		return c.meta[i].Arg
	}
	return ArgNone
}

func quotedKind(s string) sqllex.Kind {
	if s != "" && (s[0] == '"' || s[0] == '`') {
		return sqllex.QuotedIdent
	}
	return sqllex.Word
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
