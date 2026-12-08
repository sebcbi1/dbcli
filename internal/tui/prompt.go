package tui

import (
	"errors"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// ErrCanceled is returned when the user leaves a prompt with Esc or Ctrl+C.
var ErrCanceled = errors.New("canceled")

// newProgram starts each prompt; tests swap it to feed input and capture output.
var newProgram = func(m tea.Model) *tea.Program { return tea.NewProgram(m) }

type promptModel struct {
	input          textinput.Model
	done, canceled bool
}

func newPromptModel(t Theme, prompt string, secret bool) promptModel {
	in := textinput.New()
	in.Prompt = prompt
	if secret {
		in.EchoMode = textinput.EchoPassword
	}
	st := in.Styles()
	st.Focused.Prompt = t.Prompt
	in.SetStyles(st)
	in.Focus()
	return promptModel{input: in}
}

func (m promptModel) Init() tea.Cmd { return nil }

func (m promptModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "enter":
			m.done = true
			return m, tea.Quit
		case "esc", "ctrl+c":
			m.canceled = true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m promptModel) View() tea.View {
	if m.done || m.canceled {
		m.input.Blur() // no cursor left in scrollback
	}
	return tea.NewView(m.input.View() + "\n")
}

// Prompter returns a func that runs one short program on the terminal. It has the
// connection.Prompter signature, so cmd/dbcli can pass it without tui importing connection.
func Prompter(t Theme) func(prompt string, secret bool) (string, error) {
	return func(prompt string, secret bool) (string, error) {
		res, err := newProgram(newPromptModel(t, prompt, secret)).Run()
		if err != nil {
			return "", err
		}
		m := res.(promptModel)
		if !m.done {
			return "", ErrCanceled
		}
		return m.input.Value(), nil
	}
}

type confirmModel struct {
	t        Theme
	question string
	yes, end bool
}

func (m confirmModel) Init() tea.Cmd { return nil }

func (m confirmModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		m.yes, m.end = k.String() == "y", true // only y is yes
		return m, tea.Quit
	}
	return m, nil
}

func (m confirmModel) View() tea.View {
	a := ""
	if m.end {
		a = "n"
		if m.yes {
			a = "y"
		}
	}
	return tea.NewView(m.t.Prompt.Render(m.question+" [y/N] ") + a + "\n")
}

// Confirm asks a yes/no question. The default is no.
func Confirm(t Theme, question string) (bool, error) {
	res, err := newProgram(confirmModel{t: t, question: question}).Run()
	if err != nil {
		return false, err
	}
	return res.(confirmModel).yes, nil
}
