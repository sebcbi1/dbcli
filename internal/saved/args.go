package saved

import (
	"errors"
	"strings"
)

var errUnterminated = errors.New("unterminated quote in arguments")

// splitArgs splits run arguments shell-like: '...' literal, "..." with \" and \\ escapes,
// a backslash outside quotes escapes the next character. A trailing backslash is kept.
func splitArgs(s string) ([]string, error) {
	var out []string
	var b strings.Builder
	word := false
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == ' ' || c == '\t':
			if word {
				out = append(out, b.String())
				b.Reset()
				word = false
			}
			continue
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return nil, errUnterminated
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			for i++; ; i++ {
				if i >= len(s) {
					return nil, errUnterminated
				}
				if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
					i++
				} else if s[i] == '"' {
					break
				}
				b.WriteByte(s[i])
			}
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		default:
			b.WriteByte(c)
		}
		word = true
	}
	if word {
		out = append(out, b.String())
	}
	return out, nil
}
