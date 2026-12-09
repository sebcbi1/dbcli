package tui

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/output"
)

func grid(t testing.TB, rows int, word string, o output.Options) string {
	t.Helper()
	tb := output.Table{Columns: []string{"id", "word"}}
	for i := range rows {
		tb.Rows = append(tb.Rows, []any{i, word})
	}
	var b bytes.Buffer
	o.Footer = true
	if _, err := output.RenderTable(&b, tb, o); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestUseViewer(t *testing.T) {
	long := strings.Repeat("x", 60)
	for _, c := range []struct {
		name  string
		pager string
		s     string
		want  bool
	}{
		{"short and narrow prints", "viewer", grid(t, 3, "a", output.Options{}), false},
		{"more lines than the height", "viewer", grid(t, 30, "a", output.Options{}), true},
		{"5 rows wider than the terminal", "viewer", grid(t, 5, long, output.Options{}), true},
		{"auto_expand prints vertical", "viewer", grid(t, 1, strings.Repeat("x", 38), output.Options{AutoExpand: true, Width: 45}), false},
		{"the same grid without auto_expand", "viewer", grid(t, 1, strings.Repeat("x", 38), output.Options{}), true},
		{"double width measured in columns", "viewer", grid(t, 2, strings.Repeat("宇", 15), output.Options{}), false},
		{"double width too wide", "viewer", grid(t, 2, strings.Repeat("宇", 22), output.Options{}), true},
		{"pager off prints everything", "off", grid(t, 30, long, output.Options{}), false},
		{"a pager command is output.Open's", "less -SRXF", grid(t, 30, long, output.Options{}), false},
		{"unknown size prints", "viewer", "", false},
	} {
		w, h := 45, 20
		if c.s == "" {
			w, h = 0, 0
		}
		if got := UseViewer(c.pager, c.s, w, h); got != c.want {
			t.Errorf("%s: got %v, want %v\n%s", c.name, got, c.want, c.s)
		}
	}
}

func TestViewerModel(t *testing.T) {
	var lines []string
	for i := range 100 {
		lines = append(lines, fmt.Sprintf("%03d %s", i, strings.Repeat("abcdefghij", 10)))
	}
	m := tea.Model(newViewer(strings.Join(lines, "\n")))
	m, _ = drive(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	vm := func() *viewerModel { v := m.(viewerModel); return &v }
	if !m.View().AltScreen || !strings.Contains(m.View().Content, "000 ") {
		t.Fatalf("viewer must open on the alt screen at the top: %q", m.View().Content)
	}
	m, _ = drive(m, tea.KeyPressMsg{Code: tea.KeyRight})
	if vm().vp.XOffset() == 0 {
		t.Error("right must scroll horizontally")
	}
	m, _ = drive(m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	if vm().vp.YOffset() == 0 {
		t.Error("pgdn must move the offset")
	}
	// The cached cut draws what the viewport would, without its padding.
	for range 2 { // the second View reads the cache
		got := strings.Split(m.View().Content, "\n")
		want := strings.Split(vm().vp.View(), "\n")
		for i := range want {
			want[i] = strings.TrimRight(want[i], " ")
		}
		if !slices.Equal(got, want) {
			t.Fatalf("view %q, want %q", got, want)
		}
	}
	if m.View().MouseMode != tea.MouseModeCellMotion {
		t.Fatal("the viewer must ask for mouse wheel events")
	}
	x := vm().vp.XOffset()
	m, _ = drive(m, tea.MouseWheelMsg{Button: tea.MouseWheelRight})
	if vm().vp.XOffset() <= x {
		t.Error("a sideways wheel must scroll right")
	}
	m, _ = drive(m, tea.MouseWheelMsg{Button: tea.MouseWheelLeft})
	if vm().vp.XOffset() != x {
		t.Error("a sideways wheel must scroll left")
	}
	y := vm().vp.YOffset()
	m, _ = drive(m, tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if vm().vp.YOffset() <= y {
		t.Error("the wheel must scroll down")
	}
	m, _ = drive(m, typed("G")...)
	if !vm().vp.AtBottom() {
		t.Error("G goes to the bottom")
	}
	m, _ = drive(m, typed("g")...)
	if vm().vp.YOffset() != 0 {
		t.Error("g goes to the top")
	}
	for _, k := range []tea.Msg{typed("q")[0], keyEsc, keyCtrlC} {
		if _, cmd := drive(m, k); !isQuit(cmd) {
			t.Errorf("%v must quit", k)
		}
	}
}

func TestViewRun(t *testing.T) {
	withInput(t, "jq")
	if err := View("a\nb\n"); err != nil {
		t.Fatal(err)
	}
}

// A fancy grid's header (border, names, separator) stays on top while the rows scroll.
func TestViewerPinsGridHeader(t *testing.T) {
	text := grid(t, 40, "a", output.Options{})
	head := strings.Split(text, "\n")[:3]
	m := tea.Model(newViewer(text))
	m, _ = drive(m, tea.WindowSizeMsg{Width: 40, Height: 10})
	top := strings.Split(m.View().Content, "\n")
	m, _ = drive(m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	low := strings.Split(m.View().Content, "\n")
	if len(low) != 10 || !slices.Equal(low[:3], head) || low[3] == top[3] {
		t.Fatalf("header not pinned or rows not scrolled:\n%s\n---\n%s", strings.Join(top, "\n"), strings.Join(low, "\n"))
	}
	m, _ = drive(m, tea.WindowSizeMsg{Width: 40, Height: 2})
	if got := m.View().Content; got != head[0]+"\n"+head[1] {
		t.Fatalf("a terminal shorter than the header shows its top: %q", got)
	}
}

// The header is found on the terminal's styled lines too, which start with colour codes.
func TestViewerPinsStyledGridHeader(t *testing.T) {
	th, err := NewTheme("monokai", true)
	if err != nil {
		t.Fatal(err)
	}
	text := grid(t, 40, "a", output.Options{Styles: th.Output()})
	if headerLines(strings.Split(text, "\n")) != 3 {
		t.Fatalf("styled header not found: %q", strings.Split(text, "\n")[0])
	}
	m := tea.Model(newViewer(text))
	m, _ = drive(m, tea.WindowSizeMsg{Width: 80, Height: 10})
	top := strings.Split(m.View().Content, "\n")
	m, _ = drive(m, tea.KeyPressMsg{Code: tea.KeyPgDown})
	if low := strings.Split(m.View().Content, "\n"); !slices.Equal(low[:3], top[:3]) || low[3] == top[3] {
		t.Fatalf("styled header not pinned:\n%s\n---\n%s", strings.Join(top, "\n"), strings.Join(low, "\n"))
	}
}
