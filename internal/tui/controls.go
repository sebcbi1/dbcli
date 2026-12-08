package tui

import (
	"strings"
	"unicode/utf8"
)

// ShowControls maps s for display only: each C0 control other than \n and \t becomes
// U+2400+c, 0x7F becomes U+2421, each C1 control and each invalid UTF-8 byte becomes U+FFFD.
// One rune in, one column out, so cursor maths holds. Used by highlight and repl.
func ShowControls(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		i += n
		switch {
		case r == '\n' || r == '\t':
		case r < 0x20:
			r += 0x2400
		case r == 0x7f:
			r = 0x2421
		case r >= 0x80 && r <= 0x9f:
			r = utf8.RuneError
		}
		b.WriteRune(r) // an invalid byte decodes as RuneError already
	}
	return b.String()
}
