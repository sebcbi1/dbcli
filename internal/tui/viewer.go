package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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

type viewerModel struct{ vp viewport.Model }

func newViewer(rendered string) viewerModel {
	vp := viewport.New()
	vp.SoftWrap = false
	vp.SetContent(strings.TrimSuffix(rendered, "\n"))
	return viewerModel{vp}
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
	v := tea.NewView(m.vp.View())
	v.AltScreen = true
	return v
}

// View shows a rendered result in a scrollable viewer on the alt screen until
// q, Esc or Ctrl+C; nothing is left in scrollback.
func View(rendered string) error {
	_, err := newProgram(newViewer(rendered)).Run()
	return err
}
