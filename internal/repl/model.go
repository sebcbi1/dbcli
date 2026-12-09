package repl

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

const popupRows = 8

type printedMsg struct{}

type popup struct {
	open bool
	c    Completion
	sel  int // -1: nothing selected
}

func (p popup) selected() bool { return p.open && p.sel >= 0 }

type model struct {
	ed       editor
	vi       viState // used only when Settings.Vi
	pop      popup
	hist     history
	histErr  bool // a history write failed and was reported
	be       Backend
	sess     *Session
	env      sqllex.Env
	hl       Highlighter
	theme    tui.Theme
	width    int
	height   int
	busy     bool // an input is running or its results are still being shown
	cancel   context.CancelFunc
	queue    []string // lines waiting for the one Println in flight
	printing bool
	quitting bool
	closed   bool
	outFile  string // the \o file last truncated

	tx          txState
	lost        bool            // execute.ErrConnLost: the prompt says (disconnected) until \c
	interrupted bool            // Ctrl+C was pressed while this input runs
	aborted     bool            // a second Ctrl+C: exit 130
	ctrlC       bool            // the last key at the prompt was Ctrl+C: a second one exits
	kickErrs    map[string]bool // Kick error texts already printed: each prints once

	pending      []piece
	handing      bool // the viewer or a pager command has the terminal
	reconnect    func(config.Settings) config.Settings
	reconnecting bool
	asking       chan<- bool // a y/N question is on the prompt line
	question     string

	// seams for tests
	println func(string) tea.Cmd
	exec    func(run func() error, done func(error) tea.Msg) tea.Cmd
	page    func(pager, text string) error
	open    func(context.Context, config.Settings) (Backend, error)
}

func newModel(s config.Settings, d Deps, be Backend) model {
	return model{
		be: be,
		sess: &Session{
			Settings: s,
			Output:   output.Options{Format: d.Format, NullText: s.NullString, AutoExpand: s.AutoExpand, RowLimit: s.RowLimit, MaxCellWidth: s.MaxCellWidth},
			Timing:   s.Timing,
			Pager:    s.Pager,
			theme:    d.Theme,
		},
		env:     sqllex.Env{Dialect: sqllex.DialectFor(s.Driver)},
		hl:      d.Highlighter,
		theme:   d.Theme,
		println: func(s string) tea.Cmd { return tea.Println(s) },
		exec:    execOut,
		page:    pageOut,
	}
}

type (
	startMsg   struct{}
	kickErrMsg struct{ err error }
)

func (m model) Init() tea.Cmd { return func() tea.Msg { return startMsg{} } }

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	cmd := m.update(msg)
	return m, cmd
}

func (m *model) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height // sess gets them at submit: a handler may be reading it now
	case tea.PasteMsg:
		if !m.busy {
			m.ctrlC = false
			m.ed.insert(strings.ReplaceAll(strings.ReplaceAll(msg.Content, "\r\n", "\n"), "\r", "\n"))
			m.pop.open = false
		}
	case tea.KeyPressMsg:
		switch {
		case m.asking != nil:
			return m.answer(msg)
		case m.cancel != nil && msg.String() == "ctrl+c":
			return m.interrupt()
		case !m.busy:
			return m.key(msg)
		}
	case startMsg:
		return tea.Batch(m.pump(), m.kick())
	case kickErrMsg:
		if t := msg.err.Error(); !m.kickErrs[t] {
			if m.kickErrs == nil {
				m.kickErrs = map[string]bool{}
			}
			m.kickErrs[t] = true
			return m.print(m.theme.Comment.Render(msg.err.Error()))
		}
	case confirmMsg:
		m.asking, m.question = msg.reply, msg.q
	case doneMsg:
		return m.done(msg)
	case handedMsg:
		return m.handed(msg)
	case reconnectedMsg:
		return m.reconnected(msg)
	case printedMsg:
		m.printing = false
		return m.present()
	case histErrMsg:
		if !m.histErr {
			m.histErr = true
			return m.print(m.theme.Comment.Render("history: " + msg.err.Error()))
		}
	}
	return nil
}

func (m *model) key(k tea.KeyPressMsg) tea.Cmd {
	if m.hist.search.on {
		m.searchKey(k)
		return nil
	}
	key := k.String()
	again := m.ctrlC && key == "ctrl+c"
	m.ctrlC = key == "ctrl+c"
	if m.sess.Settings.Vi && m.viKey(k) {
		return nil
	}
	switch key {
	case "enter":
		if m.pop.selected() {
			m.accept()
			return nil
		}
		return m.enter()
	case "alt+enter", "ctrl+j":
		m.ed.insert("\n")
	case "ctrl+l":
		return tea.ClearScreen
	case "ctrl+r":
		m.pop.open = false
		m.hist.search = search{on: true, match: -1}
	case "ctrl+c":
		switch {
		case again:
			return m.quit()
		case m.pop.open:
			m.pop.open = false
		default:
			m.ed.set("")
		}
	case "ctrl+d":
		if m.ed.buf == "" {
			return m.quit()
		}
		m.ed.edit(key)
		m.complete(false)
	case "esc":
		m.pop.open = false
	case "tab", "ctrl+n":
		if m.pop.open {
			m.move(1)
		} else if key == "tab" {
			m.complete(true)
		}
	case "shift+tab", "ctrl+p":
		if m.pop.open {
			m.move(-1)
		}
	case "up", "down":
		dir := 1
		if key == "up" {
			dir = -1
		}
		if m.pop.open {
			m.move(dir)
		} else if !m.ed.vertical(dir) {
			if e, ok := m.hist.step(dir, m.ed.buf); ok {
				m.ed.set(e)
			}
		}
	default:
		if known, changed := m.ed.edit(key); known {
			if changed {
				m.complete(false)
			} else {
				m.pop.open = false
			}
		} else if k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			if m.endsWord(k.Text) {
				m.accept() // a space, comma, parenthesis...: take the selected item, then type the character
			}
			m.ed.insert(k.Text)
			m.complete(false)
		}
	}
	return nil
}

// endsWord reports whether typing text takes the selected popup item first: an item is selected,
// text starts with a character that cannot be part of a word, and the item does not itself
// continue with that character (a name such as "my table" keeps being typed).
func (m *model) endsWord(text string) bool {
	if !m.pop.selected() || m.pop.c.Start > m.ed.pos {
		return false
	}
	c, _ := utf8.DecodeRuneInString(text)
	if isWord(c) {
		return false
	}
	typed := m.ed.buf[m.pop.c.Start:m.ed.pos] + string(c)
	item := m.pop.c.Items[m.pop.sel].Text
	return len(item) < len(typed) || !strings.EqualFold(item[:len(typed)], typed)
}

// searchKey handles Ctrl+R search: typing narrows, Ctrl+R finds an older match, Enter
// puts the match in the buffer without submitting, Esc or Ctrl+C cancels.
func (m *model) searchKey(k tea.KeyPressMsg) {
	s := &m.hist.search
	switch k.String() {
	case "enter":
		if s.match >= 0 {
			m.ed.set(m.hist.entries[s.match])
		}
		s.on = false
	case "esc", "ctrl+c":
		s.on = false
	case "ctrl+r":
		from := len(m.hist.entries)
		if s.match >= 0 {
			from = s.match
		}
		if i := m.hist.find(s.q, from); i >= 0 {
			s.match = i
		}
	case "backspace":
		_, n := utf8.DecodeLastRuneInString(s.q)
		s.q = s.q[:len(s.q)-n]
		s.match = m.hist.find(s.q, len(m.hist.entries))
	default:
		if k.Text != "" && k.Mod&(tea.ModCtrl|tea.ModAlt) == 0 {
			s.q += k.Text
			s.match = m.hist.find(s.q, len(m.hist.entries))
		}
	}
}

// complete asks the completer after an edit (smart_completion) or on Tab.
func (m *model) complete(tab bool) {
	if m.be.Completer == nil || (!tab && !m.sess.Settings.SmartCompletion) {
		m.pop.open = false
		return
	}
	if r, _ := utf8.DecodeLastRuneInString(m.ed.buf[:m.ed.pos]); !tab && !m.pop.open && !isWord(r) {
		return // nothing typed yet that a popup could complete
	}
	c := m.be.Completer.Complete(m.ed.buf, m.ed.pos)
	if c.Start < 0 || c.Start > m.ed.pos || len(c.Items) == 0 {
		m.pop.open = false
		return
	}
	m.pop = popup{open: true, c: c, sel: -1}
	if tab && len(c.Items) == 1 {
		m.pop.sel = 0
		m.accept()
	}
}

func (m *model) move(d int) {
	n := len(m.pop.c.Items)
	switch {
	case m.pop.sel < 0 && d < 0: // Up or Shift+Tab with nothing selected
		m.pop.sel = n - 1
	default:
		m.pop.sel = (m.pop.sel + d + n) % n
	}
}

// accept replaces [Start, cursor) with the selected item's raw text.
func (m *model) accept() {
	m.ed.cut(m.pop.c.Start, m.ed.pos)
	m.ed.insert(m.pop.c.Items[m.pop.sel].Text)
	m.pop.open = false
}

// enter submits the buffer, adds a newline, or redraws (blank buffer).
func (m *model) enter() tea.Cmd {
	src := m.ed.buf
	if strings.TrimSpace(src) == "" {
		m.ed.set("")
		return nil
	}
	if !isExit(src) && m.continues(src) {
		m.ed.insert("\n")
		return nil
	}
	return m.submit(src)
}

// continues applies the Enter rule: an open string, comment or block, or with
// multi_line an unfinished statement, takes a newline.
func (m *model) continues(src string) bool {
	sp := sqllex.NewStringSplitter(src, m.env)
	var last sqllex.Stmt
	for {
		st, err := sp.Next()
		if err != nil {
			break
		}
		last = st
	}
	return last.Open || (m.sess.Settings.MultiLine && !sqllex.Complete(src, m.env))
}

func isExit(src string) bool {
	w := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(src), ";")))
	return w == "exit" || w == "quit"
}

// print queues lines for scrollback. Only one Println is in flight, so output keeps its order.
func (m *model) print(lines ...string) tea.Cmd {
	for _, l := range lines {
		if l = trimNL(l); l != "" {
			m.queue = append(m.queue, l)
		}
	}
	return m.pump()
}

func trimNL(s string) string { return strings.TrimSuffix(s, "\n") }

func (m *model) pump() tea.Cmd {
	switch {
	case m.printing:
		return nil
	case len(m.queue) > 0:
		s := strings.Join(m.queue, "\n")
		m.queue, m.printing = nil, true
		return tea.Sequence(m.println(s), func() tea.Msg { return printedMsg{} })
	case m.quitting && !m.closed && !m.busy:
		m.closed = true
		be := m.be
		return func() tea.Msg {
			if be.Close != nil {
				be.Close()
			}
			return tea.QuitMsg{}
		}
	}
	return nil
}

func (m *model) quit() tea.Cmd {
	m.quitting = true
	return m.pump()
}

// promptText is the expanded prompt, after "(disconnected) " when the connection is lost.
func (m *model) promptText() string {
	p := expandPrompt(m.sess.Settings.Prompt, m.sess.Settings, m.tx, m.be)
	if m.lost {
		p = "(disconnected) " + p
	}
	return p
}

// interrupt is Ctrl+C while an input runs: the first press cancels a meta command's
// context and interrupts the statement (bounded to 5 s); the second exits 130.
func (m *model) interrupt() tea.Cmd {
	if m.interrupted {
		m.aborted = true
		return tea.Quit
	}
	m.interrupted = true
	m.cancel()
	r := m.be.Runner
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		r.Interrupt(ctx) // shortcut: an Interrupt error is dropped; the statement's own error says what happened
		return nil
	}
}

// kick asks the schema cache to load at an idle prompt, never inside a transaction.
func (m *model) kick() tea.Cmd {
	k := m.be.Kick
	if k == nil || m.tx != txIdle || m.lost || m.quitting {
		return nil
	}
	mu := &m.sess.conn
	return func() tea.Msg {
		mu.Lock()
		defer mu.Unlock()
		if err := k(context.Background()); err != nil {
			return kickErrMsg{err}
		}
		return nil
	}
}

// echo is the submitted buffer as it stood on screen, for scrollback.
func (m *model) echo(src string) string {
	cont := m.continuation()
	body := tui.ShowControls(src)
	if m.hl != nil {
		body = m.hl.Highlight(src) // as it was drawn while editing
	}
	return m.promptText() + strings.ReplaceAll(body, "\n", "\n"+cont)
}

// continuation is the prefix of the input's later lines: by default spaces to the prompt's
// width minus 3, then "-> "; with continuation_prompt = "none" nothing, so a selection copied
// from the terminal is clean SQL; any other value is used as typed.
func (m *model) continuation() string {
	switch s := m.sess.Settings.ContinuationPrompt; s {
	case "", "default":
		return strings.Repeat(" ", max(0, lipgloss.Width(lastLine(m.promptText()))-3)) + "-> "
	case "none":
		return ""
	default:
		return tui.ShowControls(s)
	}
}

// lastLine is the part of a prompt that sits on the input's row (after a \n escape).
func lastLine(p string) string { return p[strings.LastIndex(p, "\n")+1:] }

// View hides the cursor while lines are printed above the prompt: bubbletea's insertAbove
// leaves the terminal cursor at column 0 and skips the next frame when the view is unchanged,
// so the cursor coming back is what makes it redraw the cursor in place.
// shortcut: works around bubbletea v2.2.0 (also in v2.3.0); drop when insertAbove restores the cursor.
func (m model) View() tea.View {
	v := m.view()
	if m.printing {
		v.Cursor = nil
	}
	return v
}

func (m model) view() tea.View {
	if m.asking != nil {
		q := m.question + " [y/N] "
		v := tea.NewView(q)
		v.Cursor = tea.NewCursor(lipgloss.Width(q), 0)
		return v
	}
	if m.busy || m.quitting {
		return tea.NewView("") // the prompt is hidden while a statement runs; the final view has no cursor
	}
	if s := m.hist.search; s.on {
		head := "(search)'" + tui.ShowControls(s.q)
		match := ""
		if s.match >= 0 {
			first, rest, more := strings.Cut(m.hist.entries[s.match], "\n")
			match = tui.ShowControls(first)
			if more && rest != "" {
				match += " …"
			}
		}
		v := tea.NewView(head + "': " + match)
		v.Cursor = tea.NewCursor(lipgloss.Width(head), 0)
		return v
	}
	plain := strings.Split(m.ed.buf, "\n")
	display := tui.ShowControls(m.ed.buf)
	if m.hl != nil {
		display = m.hl.Highlight(m.ed.buf)
	}
	styled := strings.Split(display, "\n")

	prompt := m.promptText()
	var head []string // the prompt's lines before the input's row (\n escapes)
	if i := strings.LastIndex(prompt, "\n"); i >= 0 {
		head, prompt = strings.Split(prompt[:i], "\n"), prompt[i+1:]
	}
	pw := lipgloss.Width(prompt)
	cont := m.continuation()
	cw := lipgloss.Width(cont)
	row, col := m.ed.row(), m.ed.col()
	prefix := func(r int) int { // width of what precedes the text on input row r
		if r == 0 {
			return pw
		}
		return cw
	}
	off, avail := 0, 0
	if m.width > 0 {
		lead := pw // the default "->" is as wide as the prompt, bar a prompt narrower than 3
		if s := m.sess.Settings.ContinuationPrompt; s != "" && s != "default" {
			lead = max(pw, cw)
		}
		avail = max(1, m.width-lead-1)
		off = max(0, col-avail)
	}
	rows := make([]string, len(plain))
	for i, p := range plain {
		s := tui.ShowControls(p) // a highlighter that drops a line must not leak raw bytes
		if i < len(styled) {
			s = styled[i]
		}
		s = expandTabs(p, s)
		if avail > 0 {
			s = ansi.Cut(s, off, off+avail+1)
		}
		pre := cont
		if i == 0 {
			pre = prompt
		}
		rows[i] = pre + s
	}

	rows = append(head, rows...)
	cursorX := prefix(row) + col - off
	row += len(head)
	// The popup starts under the word being replaced, shifted like the input row.
	start := min(m.pop.c.Start, len(m.ed.buf))
	wordCol := prefix(strings.Count(m.ed.buf[:start], "\n")) + column(m.ed.buf[strings.LastIndex(m.ed.buf[:start], "\n")+1:start]) - off
	pop := m.popupRows(wordCol)
	top := 0
	if m.height > 0 && len(rows)+len(pop) > m.height {
		visible := max(1, m.height-len(pop))
		top = max(0, row-visible+1)
		rows = rows[top:min(len(rows), top+visible)]
	}
	v := tea.NewView(strings.Join(append(rows, pop...), "\n"))
	v.Cursor = tea.NewCursor(cursorX, row-top)
	if m.sess.Settings.Vi { // the cursor shows the mode: a block in normal mode, a bar in insert mode
		v.Cursor.Shape = tea.CursorBar
		if m.vi.normal {
			v.Cursor.Shape = tea.CursorBlock
		}
	}
	return v
}

// popupRows draws at most 8 items below the input, labels padded by display width. The
// item text starts at column col (the replaced word's column), moved left when the popup
// would run past the terminal's right edge.
func (m model) popupRows(col int) []string {
	if !m.pop.open {
		return nil
	}
	items := m.pop.c.Items
	first := max(0, m.pop.sel-popupRows+1)
	items = items[first:min(len(items), first+popupRows)]
	w, dw := 0, 0
	for _, it := range items {
		w = max(w, lipgloss.Width(output.EscapeText(it.Text)))
		dw = max(dw, lipgloss.Width(output.EscapeText(it.Detail)))
	}
	indent := max(0, col-1) // the row starts with a space, so the text lands on col
	if m.width > 0 {
		indent = max(0, min(indent, m.width-(w+dw+5)))
	}
	rows := make([]string, len(items))
	pad := strings.Repeat(" ", indent)
	for i, it := range items {
		t := output.EscapeText(it.Text)
		s := " " + t + strings.Repeat(" ", w-lipgloss.Width(t)) + "  " + m.theme.Comment.Render(output.EscapeText(it.Detail)) + " "
		if first+i == m.pop.sel {
			s = lipgloss.NewStyle().Reverse(true).Render(ansi.Strip(s))
		}
		rows[i] = pad + s
	}
	return rows
}
