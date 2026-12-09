package repl

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/sebcbi1/dbcli/internal/tui"
)

// editor is the input buffer. It is a string with a byte cursor, so every byte typed or
// pasted (an invalid one included) is submitted and stored unchanged.
// shortcut: the cursor moves by rune, not by grapheme cluster, and a line wider than the
// terminal scrolls instead of wrapping. Fix when a user with combining marks or very long
// single-line queries complains.
type editor struct {
	buf string
	pos int // byte offset into buf
}

func (e *editor) set(s string) { e.buf, e.pos = s, len(s) }

func (e *editor) insert(s string) {
	e.buf = e.buf[:e.pos] + s + e.buf[e.pos:]
	e.pos += len(s)
}

// cut deletes buf[from:to] and puts the cursor at from.
func (e *editor) cut(from, to int) {
	e.buf = e.buf[:from] + e.buf[to:]
	e.pos = from
}

func (e *editor) lineStart() int { return strings.LastIndexByte(e.buf[:e.pos], '\n') + 1 }

func (e *editor) lineEnd() int {
	if i := strings.IndexByte(e.buf[e.pos:], '\n'); i >= 0 {
		return e.pos + i
	}
	return len(e.buf)
}

func (e *editor) prev() int {
	_, n := utf8.DecodeLastRuneInString(e.buf[:e.pos])
	return e.pos - n
}

func (e *editor) next() int {
	_, n := utf8.DecodeRuneInString(e.buf[e.pos:])
	return e.pos + n
}

func isWord(r rune) bool { return r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordLeft is the start of the word before the cursor, skipping separators first.
func (e *editor) wordLeft() int {
	i := e.pos
	for _, word := range []bool{false, true} {
		for i > 0 {
			r, n := utf8.DecodeLastRuneInString(e.buf[:i])
			if isWord(r) != word {
				break
			}
			i -= n
		}
	}
	return i
}

// wordRight is the end of the word after the cursor, skipping separators first.
func (e *editor) wordRight() int {
	i := e.pos
	for _, word := range []bool{false, true} {
		for i < len(e.buf) {
			r, n := utf8.DecodeRuneInString(e.buf[i:])
			if isWord(r) != word {
				break
			}
			i += n
		}
	}
	return i
}

// edit applies an editing or movement key. It reports whether the key was one and
// whether the text changed.
func (e *editor) edit(key string) (known, changed bool) {
	before := e.buf
	switch key {
	case "left", "ctrl+b":
		e.pos = e.prev()
	case "right", "ctrl+f":
		e.pos = e.next()
	case "alt+b", "ctrl+left":
		e.pos = e.wordLeft()
	case "alt+f", "ctrl+right":
		e.pos = e.wordRight()
	case "home", "ctrl+a":
		e.pos = e.lineStart()
	case "end", "ctrl+e":
		e.pos = e.lineEnd()
	case "backspace", "ctrl+h":
		e.cut(e.prev(), e.pos)
	case "delete", "ctrl+d":
		p := e.pos
		e.cut(p, e.next())
	case "ctrl+k":
		p, end := e.pos, e.lineEnd()
		if end == p && end < len(e.buf) {
			end++ // at the end of a line, join the next one
		}
		e.cut(p, end)
	case "ctrl+u":
		e.cut(e.lineStart(), e.pos)
	case "ctrl+w":
		e.cut(e.wordLeft(), e.pos)
	default:
		return false, false
	}
	return true, e.buf != before
}

// vertical moves to the line above (dir -1) or below (+1) at the same display column.
// It returns false on the first or last line.
func (e *editor) vertical(dir int) bool {
	col := column(e.buf[e.lineStart():e.pos])
	var start int
	if dir < 0 {
		s := e.lineStart()
		if s == 0 {
			return false
		}
		start = strings.LastIndexByte(e.buf[:s-1], '\n') + 1
	} else {
		end := e.lineEnd()
		if end == len(e.buf) {
			return false
		}
		start = end + 1
	}
	e.pos = start
	end := e.lineEnd()
	for e.pos < end && column(e.buf[start:e.next()]) <= col {
		e.pos = e.next()
	}
	return true
}

// row and col give the cursor's line index and display column.
func (e *editor) row() int { return strings.Count(e.buf[:e.pos], "\n") }
func (e *editor) col() int { return column(e.buf[e.lineStart():e.pos]) }

// column is the display width of one line as drawn: tui.ShowControls, wide runes two
// columns, a tab to the next multiple of 4 (counted from the start of the buffer line,
// not the prompt).
func column(line string) int {
	w := 0
	for _, r := range tui.ShowControls(line) {
		if r == '\t' {
			w += 4 - w%4
		} else {
			w += ansi.StringWidth(string(r))
		}
	}
	return w
}

// expandTabs replaces each tab in styled, the display form of plain, by the spaces that
// reach the next multiple of 4. Style escapes hold no tab, so the nth tab of styled is the
// nth tab of plain.
func expandTabs(plain, styled string) string {
	if !strings.Contains(plain, "\t") {
		return styled
	}
	var pads []string
	w := 0
	for _, r := range tui.ShowControls(plain) {
		if r == '\t' {
			n := 4 - w%4
			pads = append(pads, strings.Repeat(" ", n))
			w += n
		} else {
			w += ansi.StringWidth(string(r))
		}
	}
	var b strings.Builder
	for i, part := range strings.Split(styled, "\t") {
		if i > 0 && i-1 < len(pads) {
			b.WriteString(pads[i-1])
		}
		b.WriteString(part)
	}
	return b.String()
}
