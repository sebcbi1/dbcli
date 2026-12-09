package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/output"
)

func BenchmarkViewerDown(b *testing.B) {
	for _, rep := range []int{8, 100, 400} {
		b.Run(fmt.Sprint(rep), func(b *testing.B) { benchDown(b, rep) })
	}
}

func benchDown(b *testing.B, rep int) {
	th, err := NewTheme("monokai", true)
	if err != nil {
		b.Fatal(err)
	}
	text := grid(b, 1000, strings.Repeat("Автоморга lorem ipsum ", rep), output.Options{Styles: th.Output()})
	var m tea.Model = newViewer(text)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	down := tea.KeyPressMsg{Code: tea.KeyDown}
	b.ResetTimer()
	for range b.N {
		m, _ = m.Update(down)
		_ = m.View()
	}
}
