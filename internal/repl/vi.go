package repl

import (
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

// viState is the vi editing mode (the vi setting). The prompt starts in insert mode, where the
// emacs keys still work; Esc enters normal mode.
type viState struct {
	normal    bool
	inserting bool   // the insert session in progress already has an undo snapshot
	count     int    // digits typed so far
	op        byte   // pending operator: d, c or y
	opCount   int    // the count typed before the operator
	pend      byte   // pending character command: r, f, F, t or T
	reg       string // the unnamed register
	regLine   bool   // reg holds whole lines
	undo      []snap
}

type snap struct {
	buf string
	pos int
}

// maxCount bounds a count, so 99999999999p can neither overflow nor allocate gigabytes.
const maxCount = 9999

// reset starts a new prompt: insert mode, no pending command, no undo. The register stays, so
// text yanked in one statement can be pasted into the next.
func (v *viState) reset() { *v = viState{reg: v.reg, regLine: v.regLine} }

func (v *viState) clearPending() { v.count, v.op, v.opCount, v.pend = 0, 0, 0, 0 }

// viKey handles k when the vi setting is on and reports whether it consumed it. Insert mode
// passes every key on except Esc; normal mode consumes all but the few keys that mean the same
// in both modes (Enter, Ctrl+C, Ctrl+D, Ctrl+L, Ctrl+R).
func (m *model) viKey(k tea.KeyPressMsg) bool {
	key := k.String()
	if !m.vi.normal {
		switch {
		case key == "esc":
			m.pop.open = false
			m.vi.normal, m.vi.inserting = true, false
			m.vi.clearPending()
			if m.ed.pos > m.ed.lineStart() {
				m.ed.pos = m.ed.prev()
			}
			return true
		case k.Mod&tea.ModAlt != 0 && k.Mod&tea.ModCtrl == 0 && k.Code > ' ' && k.Code < 0x7f:
			// Esc then a key typed fast arrives as Alt+key (Alt+Shift+key, lower-case, for a capital): replay it as the two keys.
			c := k.Code
			if k.Mod&tea.ModShift != 0 && c >= 'a' && c <= 'z' {
				c = unicode.ToUpper(c)
			}
			m.viKey(tea.KeyPressMsg{Code: tea.KeyEscape})
			return m.viKey(tea.KeyPressMsg{Code: c, Text: string(c)})
		case key == "enter" || key == "ctrl+c":
			return false
		}
		if !m.vi.inserting {
			m.vi.push(m.ed)
			m.vi.inserting = true
		}
		return false
	}
	switch key {
	case "ctrl+d":
		if m.ed.buf != "" {
			m.vi.push(m.ed)
			m.viOperate('d', 'l', 1) // like x; the popup stays closed
			m.pop.open = false
			m.ed.clamp()
			return true
		}
		return false // exit
	case "enter", "ctrl+c", "ctrl+l", "ctrl+r":
		if key == "enter" || key == "ctrl+c" {
			m.vi.normal = false // a new line, a submit or a cleared buffer starts in insert mode
			m.vi.clearPending()
		}
		return false
	case "esc":
		m.vi.clearPending()
		return true
	case "up", "down":
		m.viVertical(map[string]int{"up": -1, "down": 1}[key])
		return true
	}
	m.pop.open = false
	m.ed.clamp()
	if r, _ := utf8.DecodeRuneInString(k.Text); k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt) == 0 && r != utf8.RuneError {
		m.viNormal(r)
	}
	if m.vi.normal {
		m.ed.clamp() // an insert command leaves the cursor where the text goes
	}
	return true
}

func (m *model) viVertical(dir int) {
	if !m.ed.vertical(dir) {
		if e, ok := m.hist.step(dir, m.ed.buf); ok {
			m.ed.set(e)
		}
	}
	m.ed.clamp()
}

func (v *viState) push(e editor) { v.undo = append(v.undo, snap{e.buf, e.pos}) }

func (m *model) viUndo() {
	for len(m.vi.undo) > 0 {
		s := m.vi.undo[len(m.vi.undo)-1]
		m.vi.undo = m.vi.undo[:len(m.vi.undo)-1]
		if s.buf != m.ed.buf {
			m.ed.buf, m.ed.pos = s.buf, min(s.pos, len(s.buf))
			return
		}
	}
}

// insertMode leaves normal mode; the insert session shares the undo snapshot of the change
// that began it, if any.
func (m *model) insertMode(snapped bool) {
	m.vi.normal, m.vi.inserting = false, snapped
	m.vi.clearPending()
}

// clamp puts the normal-mode cursor on a character: not past the end of its line, except on
// an empty line.
func (e *editor) clamp() {
	e.pos = min(e.pos, len(e.buf))
	if e.pos > e.lineStart() && e.pos == e.lineEnd() {
		e.pos = e.prev()
	}
}

func (e *editor) firstNonBlank() int {
	i, end := e.lineStart(), e.lineEnd()
	for i < end && (e.buf[i] == ' ' || e.buf[i] == '\t') {
		i++
	}
	return i
}

func (m *model) viNormal(r rune) {
	v := &m.vi
	if v.pend != 0 {
		p := v.pend
		v.pend = 0
		m.viChar(p, r)
		return
	}
	if r >= '1' && r <= '9' || r == '0' && v.count > 0 {
		v.count = min(v.count*10+int(r-'0'), maxCount)
		return
	}
	n := min(max(v.count, 1)*max(v.opCount, 1), maxCount)
	count := v.count
	switch r {
	case 'd', 'c', 'y':
		if v.op == 0 {
			v.op, v.opCount, v.count = byte(r), count, 0
			return
		}
		if v.op == byte(r) {
			m.viLines(v.op, n)
		}
		v.clearPending()
		return
	case 'f', 'F', 't', 'T':
		v.pend = byte(r)
		return
	case 'r':
		if v.op == 0 {
			v.pend = 'r'
			return
		}
	}
	op := v.op
	v.clearPending()
	if op == 0 {
		m.viCommand(r, n)
		return
	}
	m.viOperate(op, r, n)
}

// viCommand runs a command that has no operator pending.
func (m *model) viCommand(r rune, n int) {
	e := &m.ed
	changed := func() { m.vi.push(*e) }
	switch r {
	case 'i':
		m.insertMode(false)
	case 'a':
		if e.pos < e.lineEnd() {
			e.pos = e.next()
		}
		m.insertMode(false)
	case 'I':
		e.pos = e.firstNonBlank()
		m.insertMode(false)
	case 'A':
		e.pos = e.lineEnd()
		m.insertMode(false)
	case 'o':
		changed()
		e.pos = e.lineEnd()
		e.insert("\n")
		m.insertMode(true)
	case 'O':
		changed()
		e.pos = e.lineStart()
		e.insert("\n")
		e.pos--
		m.insertMode(true)
	case 'x':
		m.viOperate('d', 'l', n)
	case 'X':
		m.viOperate('d', 'h', n)
	case 'D':
		m.viOperate('d', '$', 1)
	case 'C':
		m.viOperate('c', '$', 1)
	case 's':
		m.viOperate('c', 'l', n)
	case 'S':
		m.viLines('c', n)
	case 'p', 'P':
		changed()
		m.viPaste(r == 'p', n)
	case 'u':
		m.viUndo()
	case '~':
		changed()
		for range n {
			c, size := utf8.DecodeRuneInString(e.buf[e.pos:])
			if e.pos >= e.lineEnd() || c == utf8.RuneError {
				break
			}
			sw := string(unicode.ToUpper(c))
			if sw == string(c) {
				sw = string(unicode.ToLower(c))
			}
			e.buf = e.buf[:e.pos] + sw + e.buf[e.pos+size:]
			e.pos += len(sw)
		}
		e.clamp()
	default:
		if dest, _, ok := m.viMotion(r, n); ok {
			e.pos = dest
		} else if r == 'j' || r == 'k' {
			m.viVertical(map[rune]int{'j': 1, 'k': -1}[r])
		}
	}
	if m.vi.normal {
		e.clamp()
	}
}

// viMotion gives where motion r (n times) takes the cursor and whether the character there is
// part of an operator's range (e, $, f and t).
func (m *model) viMotion(r rune, n int) (dest int, inclusive, ok bool) {
	e := &m.ed
	dest = e.pos
	step := func(f func(int) int) {
		for range n {
			dest = f(dest)
		}
	}
	switch r {
	case 'h':
		if e.pos == e.lineStart() {
			return 0, false, false
		}
		for i := 0; i < n && dest > e.lineStart(); i++ {
			dest = e.prevAt(dest)
		}
	case 'l':
		if e.pos >= e.lineEnd() {
			return 0, false, false
		}
		for i := 0; i < n && dest < e.lineEnd(); i++ {
			dest = e.nextAt(dest)
		}
	case '0':
		dest = e.lineStart()
	case '^':
		dest = e.firstNonBlank()
	case '$':
		dest, inclusive = e.lineEnd(), true
		if dest > e.lineStart() {
			dest = e.prevAt(dest)
		}
	case 'w':
		step(e.viWordRight)
	case 'b':
		step(e.viWordLeft)
	case 'e':
		step(e.viWordEnd)
		inclusive = true
	default:
		return 0, false, false
	}
	return dest, inclusive, true
}

// viOperate applies operator op (d, c or y) over motion r.
func (m *model) viOperate(op byte, r rune, n int) {
	e := &m.ed
	if op == 'c' && r == 'w' && !isSpaceAt(e.buf, e.pos) {
		r = 'e' // cw changes the word, not the space after it
	}
	dest, incl, ok := m.viMotion(r, n)
	if !ok {
		return
	}
	from, to := e.pos, dest
	if to < from {
		from, to = to, from
	} else if incl && to < len(e.buf) {
		to = e.nextAt(to)
	}
	if r == 'w' || r == 'l' {
		to = min(to, e.lineEnd()) // dw on the last word of a line stops at the newline
	}
	if from == to {
		return
	}
	m.vi.reg, m.vi.regLine = e.buf[from:to], false
	if op == 'y' {
		e.pos = from
		return
	}
	m.vi.push(*e)
	e.cut(from, to)
	if op == 'c' {
		m.insertMode(true)
	}
}

// viLines applies dd, cc or yy over n lines.
func (m *model) viLines(op byte, n int) {
	e := &m.ed
	from, to := e.lineStart(), e.lineEnd()
	for i := 1; i < n && to < len(e.buf); i++ {
		to = e.nextLineEnd(to)
	}
	m.vi.reg, m.vi.regLine = e.buf[from:to], true
	if op == 'y' {
		return
	}
	m.vi.push(*e)
	switch {
	case op == 'c':
		e.cut(from, to)
		m.insertMode(true)
	case to < len(e.buf):
		e.cut(from, to+1)
	case from > 0:
		e.cut(from-1, to)
		e.pos = e.lineStart()
	default:
		e.cut(from, to)
	}
}

// viPaste puts the register after (p) or before (P) the cursor, n times.
func (m *model) viPaste(after bool, n int) {
	e, v := &m.ed, &m.vi
	if v.reg == "" {
		return
	}
	if v.regLine {
		text := strings.Repeat("\n"+v.reg, n)
		if after {
			e.pos = e.lineEnd()
			e.insert(text)
			e.pos = e.pos - len(text) + 1
		} else {
			e.pos = e.lineStart()
			e.insert(text[1:] + "\n")
			e.pos = e.pos - len(text)
		}
		return
	}
	if after && e.pos < e.lineEnd() {
		e.pos = e.next()
	}
	e.insert(strings.Repeat(v.reg, n))
	e.pos = e.prev()
}

// viChar finishes r, f, F, t and T with the character typed after them.
func (m *model) viChar(cmd byte, c rune) {
	e := &m.ed
	n := min(max(m.vi.count, 1)*max(m.vi.opCount, 1), maxCount)
	op := m.vi.op
	m.vi.clearPending()
	if cmd == 'r' {
		end := e.pos
		for range n {
			if end >= e.lineEnd() {
				return
			}
			end = e.nextAt(end)
		}
		m.vi.push(*e)
		e.buf = e.buf[:e.pos] + strings.Repeat(string(c), n) + e.buf[end:]
		e.pos += len(string(c)) * (n - 1)
		return
	}
	dest, ok := e.find(cmd, c, n)
	if !ok {
		return
	}
	if op == 0 {
		e.pos = dest
		return
	}
	from, to := e.pos, dest
	if cmd == 'f' || cmd == 't' {
		to = e.nextAt(dest)
	} else {
		from, to = dest, e.pos
	}
	m.vi.reg, m.vi.regLine = e.buf[from:to], false
	if op == 'y' {
		e.pos = from
		return
	}
	m.vi.push(*e)
	e.cut(from, to)
	if op == 'c' {
		m.insertMode(true)
	}
}

// find is the nth c after (f, t) or before (F, T) the cursor on its line.
func (e *editor) find(cmd byte, c rune, n int) (int, bool) {
	line := e.buf[e.lineStart():e.lineEnd()]
	at := e.pos - e.lineStart()
	for range n {
		switch cmd {
		case 'f', 't':
			_, size := utf8.DecodeRuneInString(line[at:])
			from := min(at+size, len(line))
			i := strings.IndexRune(line[from:], c)
			if i < 0 {
				return 0, false
			}
			at = from + i
		default:
			i := strings.LastIndex(line[:at], string(c))
			if i < 0 {
				return 0, false
			}
			at = i
		}
	}
	dest := e.lineStart() + at
	switch cmd {
	case 't':
		dest = e.prevAt(dest)
	case 'T':
		dest = e.nextAt(dest)
	}
	return dest, true
}

func firstRune(s string) rune {
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

func (e *editor) prevAt(i int) int {
	_, n := utf8.DecodeLastRuneInString(e.buf[:i])
	return i - n
}

func (e *editor) nextAt(i int) int {
	_, n := utf8.DecodeRuneInString(e.buf[i:])
	return i + n
}

// nextLineEnd is the end of the line after the one that ends at end.
func (e *editor) nextLineEnd(end int) int {
	if i := strings.IndexByte(e.buf[end+1:], '\n'); i >= 0 {
		return end + 1 + i
	}
	return len(e.buf)
}

// Word classes of vi's w, b and e: a run of word characters, a run of other characters, or space.
func class(r rune) int {
	switch {
	case unicode.IsSpace(r):
		return 0
	case isWord(r):
		return 1
	}
	return 2
}

func isSpaceAt(s string, i int) bool { return i >= len(s) || class(firstRune(s[i:])) == 0 }

func (e *editor) viWordRight(i int) int {
	if i >= len(e.buf) {
		return i
	}
	c := class(firstRune(e.buf[i:]))
	for i < len(e.buf) && c != 0 && class(firstRune(e.buf[i:])) == c {
		i = e.nextAt(i)
	}
	for i < len(e.buf) && class(firstRune(e.buf[i:])) == 0 {
		i = e.nextAt(i)
	}
	return i
}

func (e *editor) viWordLeft(i int) int {
	for i > 0 && class(lastRune(e.buf[:i])) == 0 {
		i = e.prevAt(i)
	}
	if i == 0 {
		return 0
	}
	c := class(lastRune(e.buf[:i]))
	for i > 0 && class(lastRune(e.buf[:i])) == c {
		i = e.prevAt(i)
	}
	return i
}

// viWordEnd is the position of the last character of the word at or after i+1.
func (e *editor) viWordEnd(i int) int {
	if i >= len(e.buf) {
		return i
	}
	i = e.nextAt(i)
	for i < len(e.buf) && class(firstRune(e.buf[i:])) == 0 {
		i = e.nextAt(i)
	}
	if i >= len(e.buf) {
		return e.prevAt(len(e.buf))
	}
	c := class(firstRune(e.buf[i:]))
	for e.nextAt(i) < len(e.buf) && class(firstRune(e.buf[e.nextAt(i):])) == c {
		i = e.nextAt(i)
	}
	return i
}

func lastRune(s string) rune {
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}
