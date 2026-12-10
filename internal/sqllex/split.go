package sqllex

import (
	"io"
	"strings"
)

// Stmt is one statement or meta line. Text is src[Start:End].
type Stmt struct {
	Text         string
	Start, End   int  // byte offsets in the source
	Meta         bool // a backslash line or a DELIMITER line; Text is the whole line; never sent to a server
	Vertical     bool // ended by \G or \gx (vertical output requested)
	Unterminated bool // end of input reached without a terminator; the statement is still runnable
	Open         bool // a string, comment or block is still open at end of input; refuse to run it

	term, next int // where the terminator starts and ends, for ContextAt
}

// Splitter reads statements one at a time. It holds the current statement
// and a small lookahead, never the whole input.
type Splitter struct {
	r     io.Reader
	env   Env
	b     strings.Builder // append-only, so substrings of buf stay valid
	buf   string
	off   int // start of the unread part of buf
	base  int // source offset of buf[0]
	eof   bool
	err   error
	chunk []byte // read buffer, reused
}

// lookahead is how much text is read past a token start before scanning it,
// enough for a dollar-quote tag or a multi-character terminator.
const lookahead = 64

// peek is how far scan looks past the end of a token: an exponent sign and
// digit, a comment start after an operator, one UTF-8 rune.
const peek = 4

func NewSplitter(r io.Reader, env Env) *Splitter { return &Splitter{r: r, env: env} }

// NewStringSplitter splits src in place: no reader, no copy. Statement texts are substrings of src.
func NewStringSplitter(src string, env Env) *Splitter {
	return &Splitter{env: env, buf: src, eof: true}
}

// Env returns the environment after the statements read so far.
func (s *Splitter) Env() Env { return s.env }

// fill reads more input, first dropping the part already returned.
func (s *Splitter) fill() {
	if s.off > 0 {
		rest := s.buf[s.off:]
		s.base += s.off
		s.off = 0
		s.b.Reset()
		s.b.WriteString(rest)
	}
	// Reads grow with the pending text, so rescanning a long token stays linear.
	if want := max(32<<10, s.b.Len()); len(s.chunk) < want {
		s.chunk = make([]byte, want)
	}
	n, err := s.r.Read(s.chunk)
	s.b.Write(s.chunk[:n])
	s.buf = s.b.String()
	if err != nil {
		s.eof = true
		if err != io.EOF {
			s.err = err
		}
	}
}

// rest is the unread text from j bytes past the read position.
func (s *Splitter) rest(j int) string { return s.buf[s.off+j:] }

// stmt tracks the statement being read; offsets are relative to s.off.
type stmt struct {
	start, end int // first significant byte and end of the last non-space token; start < 0 until one is seen
	depth      int
	open       bool
	block      bool
	words      [5]string // the first nw words, upper case
	nw         int
	prev       string
}

// Next returns the next statement, or io.EOF after the last one. Statements
// that hold only spaces or comments are skipped.
func (s *Splitter) Next() (Stmt, error) {
	st := stmt{start: -1}
	term := s.env.terminator()
	d := s.env.Dialect
	j := 0
	bol := s.base+s.off == 0 // at the start of a line: an Oracle "/" line ends a statement there
	for {
		for !s.eof && len(s.rest(j)) < lookahead {
			s.fill()
		}
		if s.err != nil {
			return Stmt{}, s.err
		}
		rest := s.rest(j)
		if rest == "" {
			if st.start < 0 {
				s.off += j
				return Stmt{}, io.EOF
			}
			open := st.open || st.depth > 0
			return s.emit(st, j, 0, Stmt{Unterminated: !open, Open: open}), nil
		}
		if d == Oracle && bol && rest[0] == '/' {
			if n := s.slashLine(j); n > 0 {
				if st.start < 0 { // a "/" with nothing before it
					s.off += j + n
					j = 0
					continue
				}
				return s.emit(st, j, n, Stmt{}), nil
			}
			rest = s.rest(j)
		}
		if st.depth == 0 && !(d == Oracle && st.block) && strings.HasPrefix(rest, term) {
			if st.start < 0 { // an empty statement
				s.off += j + len(term)
				j = 0
				continue
			}
			return s.emit(st, j, len(term), Stmt{}), nil
		}
		if rest[0] == '\\' && st.depth == 0 {
			if st.start < 0 {
				return s.meta(j, false), nil
			}
			if n, vertical := s.psqlTerminator(j); n > 0 {
				return s.emit(st, j, n, Stmt{Vertical: vertical}), nil
			}
		}
		k, n := scan(rest, d)
		if len(rest)-n < peek && !s.eof {
			s.fill() // the token, or what scan peeked at after it, may go on past what has been read
			continue
		}
		bol = k == Space && strings.IndexByte(rest[:n], '\n') >= 0
		switch k {
		case Space:
		case Comment:
			if st.start >= 0 {
				st.end = j + n
			}
		default:
			if st.start < 0 {
				if d == MySQL && (k == Word || k == Keyword) && strings.EqualFold(rest[:n], "DELIMITER") &&
					(n == len(rest) || rest[n] <= ' ') {
					return s.meta(j, true), nil
				}
				st.start = j
			}
			st.end = j + n
			st.open = k == Error
			if k == Word || k == Keyword {
				st.word(rest[:n], d)
			}
		}
		if st.start < 0 {
			s.off += j + n // skip spaces and comments between statements
			j = 0
		} else {
			j += n
		}
	}
}

// emit returns the statement, whose terminator of length n is at j, and
// consumes the input up to the end of the terminator.
func (s *Splitter) emit(st stmt, j, n int, out Stmt) Stmt {
	out.Text = s.buf[s.off+st.start : s.off+st.end]
	if s.r != nil { // a copy, so a short statement does not keep the read buffer alive
		out.Text = strings.Clone(out.Text)
	}
	out.Start = s.base + s.off + st.start
	out.End = out.Start + len(out.Text)
	out.term = s.base + s.off + j
	out.next = out.term + n
	s.off += j + n
	return out
}

// slashLine returns the length of the line at j if it holds only "/" (and spaces), else 0.
func (s *Splitter) slashLine(j int) int {
	n := s.line(j)
	if strings.TrimRight(s.rest(j)[1:n], " \t\r") == "" {
		return n
	}
	return 0
}

// line returns the length of the line at j, without its line break.
func (s *Splitter) line(j int) int {
	for !s.eof && strings.IndexByte(s.rest(j), '\n') < 0 {
		s.fill()
	}
	rest := s.rest(j)
	if i := strings.IndexByte(rest, '\n'); i >= 0 {
		return i
	}
	return len(rest)
}

// meta returns the line at j as a Meta statement; a DELIMITER line also sets
// the terminator.
func (s *Splitter) meta(j int, delimiter bool) Stmt {
	n := s.line(j)
	text := strings.TrimRight(s.rest(j)[:n], " \t\r")
	if f := strings.Fields(text); delimiter && len(f) > 1 {
		s.env.Terminator = f[1]
		if f[1] == ";" {
			s.env.Terminator = ""
		}
	}
	return s.emit(stmt{start: j, end: j + len(text)}, j+n, 0, Stmt{Meta: true})
}

// psqlTerminator reports the length of a \g, \G or \gx at j that ends its
// line, and whether it asks for vertical output.
// shortcut: \g with a file argument is deferred to meta-commands
func (s *Splitter) psqlTerminator(j int) (int, bool) {
	n := s.line(j) // may refill the buffer, so read rest after it
	line := s.rest(j)[:n]
	for _, t := range []string{`\gx`, `\g`, `\G`} {
		if strings.HasPrefix(line, t) && strings.TrimRight(line[len(t):], " \t\r") == "" {
			return len(t), t != `\g`
		}
	}
	return 0, false
}

// word tracks the two block forms (rule 3).
// shortcut: block tracking is keyword-based, not a grammar
func (st *stmt) word(raw string, d Dialect) {
	if st.nw == len(st.words) && !st.block {
		return // only the first words and block keywords matter; skip the upper-casing
	}
	w := strings.ToUpper(raw)
	if st.nw < len(st.words) {
		st.words[st.nw] = w
		st.nw++
		st.block = st.block || blockStart(st.words[:st.nw], d)
	}
	if st.block && d != Oracle { // an Oracle block ends at its "/" line, whatever its nesting
		switch {
		case w == "CASE", d == SQLite && w == "BEGIN", d == Postgres && w == "ATOMIC" && st.prev == "BEGIN":
			st.depth++
		case w == "END" && st.depth > 0:
			st.depth--
		}
	}
	st.prev = w
}

func blockStart(w []string, d Dialect) bool {
	at := func(i int, s ...string) bool {
		if i >= len(w) {
			return false
		}
		for _, x := range s {
			if w[i] == x {
				return true
			}
		}
		return false
	}
	if d == Oracle && at(0, "BEGIN", "DECLARE") {
		return true
	}
	if !at(0, "CREATE") {
		return false
	}
	switch d {
	case Oracle: // CREATE [OR REPLACE] [[NON]EDITIONABLE] FUNCTION ...
		i := 1
		if at(1, "OR") && at(2, "REPLACE") {
			i = 3
		}
		if at(i, "EDITIONABLE", "NONEDITIONABLE") {
			i++
		}
		return at(i, "FUNCTION", "PROCEDURE", "PACKAGE", "TRIGGER", "TYPE", "LIBRARY")
	case SQLite:
		return at(1, "TRIGGER") || at(1, "TEMP", "TEMPORARY") && at(2, "TRIGGER")
	case Postgres:
		return at(1, "FUNCTION", "PROCEDURE") || at(1, "OR") && at(2, "REPLACE") && at(3, "FUNCTION", "PROCEDURE")
	}
	return false
}

// Complete reports whether src ends with a finished statement or meta line,
// so the REPL can run it on Enter.
func Complete(src string, env Env) bool {
	sp := NewStringSplitter(src, env)
	var last Stmt
	found := false
	for {
		st, err := sp.Next()
		if err != nil {
			break
		}
		last, found = st, true
	}
	return found && !last.Unterminated && !last.Open
}
