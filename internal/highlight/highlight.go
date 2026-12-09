// Package highlight colours the REPL input buffer by token, with styles probed once from the theme.
package highlight

import (
	"strings"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

type role int

const (
	none role = iota
	keyword
	str
	number
	comment
	header
	errRole
	nRoles
)

type style struct{ prefix, suffix string }

// Highlighter implements repl.Highlighter. It is immutable after New and safe for concurrent use.
type Highlighter struct {
	d      sqllex.Dialect
	styles [nRoles]style
	plain  bool // every role unstyled
}

// maxHighlight is the size above which the source is returned unstyled.
// shortcut: no incremental or cached highlighting, the whole buffer is re-tokenized on every redraw and anything over 256 KiB is not coloured; upgrade (cache by buffer hash, or highlight only the visible lines) if a user reports lag on large pastes.
const maxHighlight = 256 << 10

// New builds the highlighter for one theme and one dialect.
func New(t tui.Theme, d sqllex.Dialect) *Highlighter {
	h := &Highlighter{d: d, plain: true}
	for r, s := range map[role]lipgloss.Style{keyword: t.Keyword, str: t.String, number: t.Number, comment: t.Comment, header: t.Header, errRole: t.Error} {
		h.styles[r] = probe(s)
		if h.styles[r] != (style{}) {
			h.plain = false
		}
	}
	return h
}

// probe renders a one-byte sentinel and splits at it.
// shortcut: styles are probed once with a one-byte sentinel, so a theme style that depends on the text (a width, a margin, a transform) is not supported; fine for foreground, bold, italic and underline, upgrade when a theme needs more.
func probe(s lipgloss.Style) style {
	out := s.Render("x")
	i := strings.IndexByte(out, 'x')
	if i < 0 || !escOnly(out[:i]) || !escOnly(out[i+1:]) {
		return style{} // padding, margins or a transform: not a plain wrap
	}
	return style{out[:i], out[i+1:]}
}

// escOnly: s is nothing but CSI sequences.
func escOnly(s string) bool {
	for s != "" {
		if !strings.HasPrefix(s, "\x1b[") {
			return false
		}
		j := strings.IndexFunc(s[2:], func(r rune) bool { return r >= 0x40 && r <= 0x7e })
		if j < 0 {
			return false
		}
		s = s[2+j+1:]
	}
	return true
}

// Highlight returns src with style escapes added. Stripped of them, the result is
// tui.ShowControls(src); no style is open at a "\n" or at the end.
func (h *Highlighter) Highlight(src string) string {
	if h.plain || len(src) > maxHighlight {
		if clean(src) {
			return src
		}
		return tui.ShowControls(src)
	}
	var b strings.Builder
	b.Grow(len(src) + len(src)/2)
	pos := 0
	for _, m := range metaLines(src, h.d) {
		h.sql(&b, src[pos:m[0]], true)
		h.meta(&b, src[m[0]:m[1]])
		pos = m[1]
	}
	h.sql(&b, src[pos:], true)
	return b.String()
}

// sql writes SQL text token by token. exec is false inside an executable comment's body (one level only).
func (h *Highlighter) sql(b *strings.Builder, text string, exec bool) {
	if text == "" {
		return
	}
	for _, t := range sqllex.Tokenize(text, h.d) {
		switch t.Kind {
		case sqllex.Keyword:
			h.emit(b, keyword, t.Text)
		case sqllex.Comment:
			h.emit(b, comment, t.Text)
		case sqllex.String:
			h.emit(b, str, t.Text)
		case sqllex.Number:
			h.emit(b, number, t.Text)
		case sqllex.ExecComment:
			if !exec {
				h.emit(b, comment, t.Text)
				continue
			}
			// shortcut: one level of executable-comment recursion, upgrade if a dump shows nesting.
			open, body, end := splitExec(t.Text)
			h.emit(b, comment, open)
			h.sql(b, body, false)
			h.emit(b, comment, end)
		case sqllex.Error:
			h.emit(b, h.openRole(t.Text), t.Text)
		default:
			h.emit(b, none, t.Text)
		}
	}
}

// openRole is the role of an unterminated construct: the user is still typing it, so it is not an error.
func (h *Highlighter) openRole(s string) role {
	switch {
	case strings.HasPrefix(s, "/*"):
		return comment
	case s[0] == '\'' || s[0] == '$' || len(s) > 1 && s[1] == '\'' || s[0] == '"' && h.d == sqllex.MySQL:
		return str
	case s[0] == '"' || s[0] == '`' || s[0] == '[':
		return none
	}
	return errRole
}

// splitExec splits "/*!40014 body */" into its opener, body and closer.
func splitExec(s string) (open, body, end string) {
	i := strings.IndexByte(s, '!') + 1
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	open, body = s[:i], s[i:]
	if strings.HasSuffix(body, "*/") {
		body, end = body[:len(body)-2], "*/"
	}
	return open, body, end
}

// meta writes a meta line: the command word in the header role, the rest plain.
func (h *Highlighter) meta(b *strings.Builder, line string) {
	i := len(line) - len(strings.TrimLeft(line, " \t"))
	j := i + strings.IndexAny(line[i:]+" ", " \t\n")
	h.emit(b, none, line[:i])
	h.emit(b, header, line[i:j])
	h.emit(b, none, line[j:])
}

// emit writes text in one role, one run per line so no style spans a "\n".
func (h *Highlighter) emit(b *strings.Builder, r role, text string) {
	st := h.styles[r]
	if st == (style{}) {
		writeShown(b, text)
		return
	}
	for text != "" {
		line, rest, hadNL := strings.Cut(text, "\n")
		if line != "" {
			b.WriteString(st.prefix)
			writeShown(b, line)
			b.WriteString(st.suffix)
		}
		if hadNL {
			b.WriteByte('\n')
		}
		text = rest
	}
}

// writeShown writes s through tui.ShowControls, without the copy when nothing needs replacing.
func writeShown(b *strings.Builder, s string) {
	if clean(s) {
		b.WriteString(s)
		return
	}
	b.WriteString(tui.ShowControls(s))
}

// clean: s has no byte tui.ShowControls would replace.
func clean(s string) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			if c < 0x20 && c != '\n' && c != '\t' || c == 0x7f {
				return false
			}
			i++
			continue
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 || r <= 0x9f {
			return false
		}
		i += n
	}
	return true
}
