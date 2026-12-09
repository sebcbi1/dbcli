package meta

import (
	"errors"
	"strings"
)

// arg is one argument: Text unquoted, Raw as typed (names split on dots in Raw), Quoted if any quote was used.
type arg struct {
	Text, Raw string
	Quoted    bool
}

// cleanLine trims the line and removes one trailing ';' with the spaces before it.
// shortcut: a \o path that really ends in ';' cannot be written; quote-free parsing, upgrade if it happens.
func cleanLine(line string) string {
	s := strings.TrimSpace(line)
	if strings.HasSuffix(s, ";") {
		s = strings.TrimRight(s[:len(s)-1], " \t")
	}
	return s
}

// commandWord splits the command word (up to the first space or tab) from the rest.
func commandWord(s string) (word, rest string) {
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

var errUnterminated = errors.New("unterminated quote")

// splitArgs splits on runs of spaces and tabs. "..", `..` and '..' quote, with the quote doubled
// for a literal one; no backslash escapes, so Windows paths work.
func splitArgs(s string) ([]arg, error) {
	var out []arg
	for {
		s = strings.TrimLeft(s, " \t")
		if s == "" {
			return out, nil
		}
		var a arg
		var text strings.Builder
		i := 0
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			q := s[i]
			if q != '"' && q != '`' && q != '\'' {
				text.WriteByte(q)
				i++
				continue
			}
			a.Quoted = true
			for i++; ; i++ {
				if i >= len(s) {
					return nil, errUnterminated
				}
				if s[i] == q {
					if i+1 < len(s) && s[i+1] == q {
						text.WriteByte(q)
						i++
						continue
					}
					i++
					break
				}
				text.WriteByte(s[i])
			}
		}
		a.Text, a.Raw = text.String(), s[:i]
		out = append(out, a)
		s = s[i:]
	}
}

// part is one part of a name.
type part struct {
	name   string
	quoted bool
}

// parseName splits a name on the dots outside quotes: one part or two.
func parseName(raw string) ([]part, error) {
	var parts []part
	cur, quoted := strings.Builder{}, false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; c {
		case '.':
			parts = append(parts, part{cur.String(), quoted})
			cur.Reset()
			quoted = false
		case '"', '`', '\'':
			quoted = true
			for i++; i < len(raw); i++ {
				if raw[i] == c {
					if i+1 < len(raw) && raw[i+1] == c {
						i++
					} else {
						break
					}
				}
				cur.WriteByte(raw[i])
			}
		default:
			cur.WriteByte(c)
		}
	}
	parts = append(parts, part{cur.String(), quoted})
	if len(parts) > 2 {
		return nil, errors.New("a name has at most two parts, schema.name")
	}
	for _, p := range parts {
		if p.name == "" && !p.quoted {
			return nil, errors.New("empty name part")
		}
	}
	return parts, nil
}
