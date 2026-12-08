package sqllex

import (
	"regexp"
	"strings"
)

// Class is what a statement does, as far as the text alone tells.
type Class int

const (
	Empty Class = iota
	Read
	Write
	Txn
	Session
)

// Info is the classification of one statement.
type Info struct {
	Class    Class
	Verb     string // first significant word, upper-case, e.g. "DELETE"; for WITH, the main verb
	HasWhere bool   // a WHERE at the top level of the statement
}

var (
	readVerbs    = set("SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "PRAGMA", "WITH")
	txnVerbs     = set("BEGIN", "START", "COMMIT", "ROLLBACK", "SAVEPOINT", "RELEASE", "END")
	sessionVerbs = set("SET", "RESET", "USE", "DISCARD")
	withVerbs    = set("SELECT", "INSERT", "UPDATE", "DELETE", "MERGE", "VALUES", "TABLE")
	dmlVerbs     = set("INSERT", "UPDATE", "DELETE", "MERGE")
	pragmaReads  = set("TABLE_INFO", "TABLE_XINFO", "INDEX_LIST", "INDEX_INFO", "INDEX_XINFO",
		"FOREIGN_KEY_LIST", "DATABASE_LIST", "COLLATION_LIST", "COMPILE_OPTIONS", "PRAGMA_LIST")
	execComment = regexp.MustCompile(`^/\*M?!\d*`)
)

func set(words ...string) map[string]bool {
	m := map[string]bool{}
	for _, w := range words {
		m[w] = true
	}
	return m
}

// sig is a significant token with its paren depth.
type sig struct {
	Token
	depth int
	word  string // upper-case text of a Word or Keyword, else ""
}

func significant(stmt string, d Dialect) []sig {
	var out []sig
	depth := 0
	for _, t := range Tokenize(stmt, d) {
		if t.Kind == Space || t.Kind == Comment {
			continue
		}
		if t.Text == ")" && depth > 0 {
			depth--
		}
		s := sig{Token: t, depth: depth}
		if t.Kind == Word || t.Kind == Keyword {
			s.word = strings.ToUpper(t.Text)
		}
		out = append(out, s)
		if t.Text == "(" {
			depth++
		}
	}
	return out
}

// Classify classifies one statement. It errs toward Write: an unknown verb,
// and anything that could lift read-only, is a Write.
func Classify(stmt string, d Dialect) Info {
	toks := significant(stmt, d)
	if len(toks) == 0 {
		return Info{Class: Empty}
	}
	for i, t := range toks {
		if t.Kind != ExecComment {
			continue
		}
		if i == 0 && len(toks) == 1 { // MySQL runs the body: classify it
			body := strings.TrimSuffix(execComment.ReplaceAllString(t.Text, ""), "*/")
			return Classify(body, d)
		}
		return Info{Class: Write, Verb: toks[0].word}
	}
	info := Info{Verb: toks[0].word}
	for _, t := range toks {
		if t.depth == 0 && t.word == "WHERE" {
			info.HasWhere = true
		}
	}
	switch v := info.Verb; {
	case v == "WITH":
		info.Class = Read
		info.Verb = "WITH"
		for _, t := range toks[1:] {
			if t.depth == 0 && withVerbs[t.word] && info.Verb == "WITH" {
				info.Verb = t.word
			}
			// shortcut: WITH ... FOR UPDATE is classified as a write (safe direction; the server would also reject it in a read-only session)
			if dmlVerbs[t.word] {
				info.Class = Write
			}
		}
		if info.Verb == "WITH" || info.Verb == "SELECT" && topLevel(toks, "INTO") {
			info.Class = Write
		}
	case v == "SELECT":
		info.Class = Read
		if topLevel(toks, "INTO") {
			info.Class = Write
		}
	case v == "EXPLAIN":
		info.Class = Read
		for _, t := range toks[1:] {
			if t.word == "ANALYZE" || t.word == "ANALYSE" {
				info.Class = Write
			}
			if withVerbs[t.word] {
				break // the explained statement starts here
			}
		}
	case v == "PRAGMA":
		info.Class = pragma(toks)
	case readVerbs[v]:
		info.Class = Read
	case txnVerbs[v], sessionVerbs[v]:
		info.Class = Txn
		if sessionVerbs[v] {
			info.Class = Session
		}
		if liftsReadOnly(toks) {
			info.Class = Write
		}
	default:
		info.Class = Write
	}
	return info
}

func topLevel(toks []sig, word string) bool {
	for _, t := range toks {
		if t.depth == 0 && t.word == word {
			return true
		}
	}
	return false
}

// liftsReadOnly reports READ WRITE, a read_only setting or RESET/DISCARD.
func liftsReadOnly(toks []sig) bool {
	for i, t := range toks {
		if t.word == "RESET" || t.word == "DISCARD" || strings.Contains(strings.ToLower(t.Text), "read_only") ||
			t.word == "READ" && i+1 < len(toks) && toks[i+1].word == "WRITE" {
			return true
		}
	}
	return false
}

// pragma: any = is a write; name(arg) is a write unless name is a known read;
// a bare name is a read.
func pragma(toks []sig) Class {
	for i, t := range toks[1:] {
		if t.Kind == Op && strings.Contains(t.Text, "=") {
			return Write
		}
		if t.Text == "(" && !pragmaReads[toks[i].word] { // toks[i] is the word before the parenthesis
			return Write
		}
	}
	return Read
}
