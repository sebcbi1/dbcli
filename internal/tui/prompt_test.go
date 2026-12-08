package tui

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

var (
	keyEnter = tea.KeyPressMsg{Code: tea.KeyEnter}
	keyEsc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	keyCtrlC = tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
)

func typed(s string) []tea.Msg {
	var ms []tea.Msg
	for _, r := range s {
		ms = append(ms, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return ms
}

func drive(m tea.Model, msgs ...tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	for _, msg := range msgs {
		m, cmd = m.Update(msg)
	}
	return m, cmd
}

func isQuit(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

func TestPromptSecret(t *testing.T) {
	th, _ := NewTheme("dark", true)
	m0 := newPromptModel(th, "Password: ", true)
	if m0.input.EchoMode != textinput.EchoPassword {
		t.Fatal("secret prompt must set EchoPassword")
	}
	m, _ := drive(m0, typed("hunter2")...)
	if v := m.View().Content; strings.Contains(v, "hunter2") || !strings.Contains(v, "Password: ") {
		t.Fatalf("view leaks the secret or lacks the prompt: %q", v)
	}
	m, cmd := drive(m, keyEnter)
	pm := m.(promptModel)
	if !isQuit(cmd) || !pm.done || pm.input.Value() != "hunter2" {
		t.Fatalf("enter: quit=%v done=%v value=%q", isQuit(cmd), pm.done, pm.input.Value())
	}
	if strings.Contains(m.View().Content, "hunter2") {
		t.Fatal("final view leaks the secret")
	}
}

func TestPromptCancel(t *testing.T) {
	th, _ := NewTheme("none", true)
	for _, k := range []tea.Msg{keyEsc, keyCtrlC} {
		m, cmd := drive(newPromptModel(th, "user: ", false), append(typed("bob"), k)...)
		if pm := m.(promptModel); !isQuit(cmd) || !pm.canceled || pm.done {
			t.Errorf("%v: want canceled and quit", k)
		}
	}
	m, _ := drive(newPromptModel(th, "user: ", false), typed("bob")...)
	if !strings.Contains(m.View().Content, "bob") {
		t.Error("a plain prompt echoes the text")
	}
}

func TestConfirmModel(t *testing.T) {
	th, _ := NewTheme("none", true)
	for _, c := range []struct {
		key tea.Msg
		yes bool
	}{
		{typed("y")[0], true},
		{typed("Y")[0], false},
		{typed("n")[0], false},
		{keyEnter, false},
		{keyEsc, false},
		{keyCtrlC, false},
	} {
		m, cmd := drive(confirmModel{t: th, question: "Trust?"}, c.key)
		if cm := m.(confirmModel); !isQuit(cmd) || cm.yes != c.yes {
			t.Errorf("%v: yes=%v quit=%v, want yes=%v", c.key, cm.yes, isQuit(cmd), c.yes)
		}
	}
	m, cmd := drive(confirmModel{t: th, question: "Trust?"}, tea.WindowSizeMsg{Width: 80})
	if cmd != nil || m.(confirmModel).end {
		t.Error("a non-key message must not answer")
	}
	if v := m.View().Content; !strings.Contains(v, "Trust? [y/N]") {
		t.Errorf("view = %q", v)
	}
}

// withInput runs the next programs on in, capturing their output.
func withInput(t *testing.T, in string) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	old := newProgram
	newProgram = func(m tea.Model) *tea.Program {
		return tea.NewProgram(m, tea.WithInput(strings.NewReader(in)), tea.WithOutput(&out), tea.WithoutSignals())
	}
	t.Cleanup(func() { newProgram = old })
	return &out
}

func TestPrompterRun(t *testing.T) {
	th, _ := NewTheme("none", true)
	out := withInput(t, "s3cret\r")
	got, err := Prompter(th)("Password: ", true)
	if err != nil || got != "s3cret" {
		t.Fatalf("got %q, %v", got, err)
	}
	if strings.Contains(out.String(), "s3cret") {
		t.Fatal("the secret reached the terminal")
	}
	withInput(t, "ab\x1b")
	if _, err := Prompter(th)("user: ", false); !errors.Is(err, ErrCanceled) {
		t.Fatalf("esc: err = %v, want ErrCanceled", err)
	}
}

func TestConfirmRun(t *testing.T) {
	th, _ := NewTheme("none", true)
	for in, want := range map[string]bool{"y": true, "\r": false, "x": false} {
		withInput(t, in)
		if got, err := Confirm(th, "Trust?"); err != nil || got != want {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
}
