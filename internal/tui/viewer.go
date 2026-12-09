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
	vp     viewport.Model // over the rows below the pinned header
	head   []string       // a fancy grid's top border, column names and separator stay on top
	rows   []string
	height int
	cut    *cutCache
}

// cutCache holds lines already cut to the columns [x, x+w).
type cutCache struct {
	x, w  int
	lines map[int]string
}

func newViewer(rendered string) viewerModel {
	lines := strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")
	n := headerLines(lines)
	vp := viewport.New()
	vp.SoftWrap = false
	vp.SetContent(strings.Join(lines[n:], "\n"))
	return viewerModel{vp: vp, head: lines[:n], rows: lines[n:], cut: &cutCache{}}
}

// headerLines counts a fancy grid's lines above its rows: the top border up to the
// separator under the column names.
// shortcut: only fancy_grid keeps its header; table and vertical scroll whole, upgrade if asked.
func headerLines(lines []string) int {
	if len(lines) == 0 || !strings.HasPrefix(ansi.Strip(lines[0]), "╒") {
		return 0
	}
	for i, l := range lines {
		if strings.HasPrefix(ansi.Strip(l), "╞") {
			return i + 1
		}
	}
	return 0
}

func (m viewerModel) Init() tea.Cmd { return nil }

func (m viewerModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.vp.SetWidth(msg.Width)
		m.height = msg.Height
		m.vp.SetHeight(max(0, msg.Height-len(m.head)))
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
	var out []string
	for _, l := range m.head[:min(len(m.head), m.height)] {
		if w > 0 {
			out = append(out, ansi.Cut(l, x, x+w))
		}
	}
	for i := y; i < min(len(m.rows), y+h) && w > 0; i++ {
		s, ok := m.cut.lines[i]
		if !ok {
			s = ansi.Cut(m.rows[i], x, x+w)
			m.cut.lines[i] = s
		}
		out = append(out, s)
	}
	v := tea.NewView(strings.Join(out, "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion // wheel and trackpad, incl. sideways, reach the viewport
	return v
}

// View shows a rendered result in a scrollable viewer on the alt screen until
// q, Esc or Ctrl+C; nothing is left in scrollback.
func View(rendered string) error {
	_, err := newProgram(newViewer(rendered)).Run()
	return err
}
