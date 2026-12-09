package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// UseViewer reports whether a rendered result opens the viewer on a w×h
// terminal: only with pager "viewer", and only when it has more lines than h or
// a line wider than w. "off" and pager commands never use it; a 0 size prints.
func UseViewer(pager, rendered string, w, h int) bool {
	if pager != "viewer" || w <= 0 || h <= 0 {
		return false
	}
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	if len(lines) > h {
		return true
	}
	for _, l := range lines {
		if lipgloss.Width(l) > w {
			return true
		}
	}
	return false
}

// viewerModel keeps the viewport for its offsets and keys, but draws the lines itself:
// the viewport cuts every visible line again on each key, and a cut measures the line
// from its start, so holding Down over wide rows queued keys and q waited behind them.
type viewerModel struct {
	vp    viewport.Model
	lines []string
	cut   *cutCache
}

// cutCache holds lines already cut to the columns [x, x+w).
type cutCache struct {
	x, w  int
	lines map[int]string
}

func newViewer(rendered string) viewerModel {
	vp := viewport.New()
	vp.SoftWrap = false
	text := strings.TrimSuffix(rendered, "\n")
	vp.SetContent(text)
	return viewerModel{vp: vp, lines: strings.Split(text, "\n"), cut: &cutCache{}}
}

func (m viewerModel) Init() tea.Cmd { return nil }

func (m viewerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.vp.SetWidth(msg.Width)
		m.vp.SetHeight(msg.Height)
		return m, nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "q", "esc", "ctrl+c":
			return m, tea.Quit
		case "g", "home":
			m.vp.GotoTop()
			return m, nil
		case "G", "end":
			m.vp.GotoBottom()
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.vp, cmd = m.vp.Update(msg)
	return m, cmd
}

func (m viewerModel) View() tea.View {
	x, w, y, h := m.vp.XOffset(), m.vp.Width(), m.vp.YOffset(), m.vp.Height()
	if c := m.cut; c.lines == nil || c.x != x || c.w != w {
		*c = cutCache{x: x, w: w, lines: map[int]string{}}
	}
	var rows []string
	for i := y; i < min(len(m.lines), y+h) && w > 0; i++ {
		s, ok := m.cut.lines[i]
		if !ok {
			s = ansi.Cut(m.lines[i], x, x+w)
			m.cut.lines[i] = s
		}
		rows = append(rows, s)
	}
	v := tea.NewView(strings.Join(rows, "\n"))
	v.AltScreen = true
	return v
}

// View shows a rendered result in a scrollable viewer on the alt screen until
// q, Esc or Ctrl+C; nothing is left in scrollback.
func View(rendered string) error {
	_, err := newProgram(newViewer(rendered)).Run()
	return err
}
