// Package tui holds the Bubble Tea programs and the colour theme.
package tui

import (
	"fmt"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/styles"

	"github.com/sebcbi1/dbcli/internal/output"
)

// Theme holds the styles every program draws with.
type Theme struct {
	Prompt, Header, Border, Null, Number, String, Error lipgloss.Style
	Keyword, Comment                                    lipgloss.Style // for highlighting
}

// NewTheme resolves a theme value: auto, dark, light, none or a chroma style name.
// isDark picks dark or light for auto. main passes "none" when NO_COLOR is set.
func NewTheme(mode string, isDark bool) (Theme, error) {
	name, colour := mode, true
	switch mode {
	case "auto":
		name = "github"
		if isDark {
			name = "monokai"
		}
	case "dark":
		name = "monokai"
	case "light":
		name = "github"
	case "none":
		name, colour = "monokai", false // keep the attributes, drop the colour
	}
	s, ok := styles.Registry[name]
	if !ok {
		return Theme{}, fmt.Errorf("unknown theme %q: use auto, dark, light, none or a chroma style name", mode)
	}
	role := func(t chroma.TokenType) lipgloss.Style {
		e := s.Get(t)
		st := lipgloss.NewStyle().Underline(e.Underline == chroma.Yes)
		if !colour { // none: only bold (header) and underline survive
			return st
		}
		st = st.Bold(e.Bold == chroma.Yes).Italic(e.Italic == chroma.Yes)
		if e.Colour.IsSet() {
			st = st.Foreground(lipgloss.Color(e.Colour.String()))
		}
		return st
	}
	kw := role(chroma.Keyword)
	return Theme{
		Prompt:  kw,
		Keyword: kw,
		Header:  kw.Bold(true),
		String:  role(chroma.LiteralString),
		Number:  role(chroma.LiteralNumber),
		Null:    role(chroma.Comment).Italic(colour),
		Border:  role(chroma.Punctuation),
		Comment: role(chroma.Comment),
		Error:   role(chroma.GenericError),
	}, nil
}

// Output gives the styles the output package renders with.
func (t Theme) Output() output.Styles {
	return output.Styles{Border: t.Border, Header: t.Header, Null: t.Null, Number: t.Number, String: t.String}
}
