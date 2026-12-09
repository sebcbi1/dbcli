package repl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// submit echoes the buffer to scrollback and runs it off the Update goroutine.
func (m *model) submit(src string) tea.Cmd {
	echo := m.echo(src)
	save := m.hist.add(src, m.env.Dialect)
	m.ed.set("")
	m.pop.open = false
	if isExit(src) {
		m.quitting = true
		return tea.Sequence(save, m.print(echo)) // the append lands before quit and compaction
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.busy, m.cancel = true, cancel
	m.sess.Width, m.sess.Height = m.width, m.height
	// The model does not touch sess while busy, so the goroutine may hand it to meta handlers.
	be, sess, env, opts, errStyle := m.be, m.sess, m.env, m.sess.RenderOptions(), m.theme.Error
	return tea.Batch(save, m.print(echo), func() tea.Msg {
		defer cancel()
		return run(ctx, src, env, be, sess, opts, errStyle)
	})
}

// run splits src and runs each statement or meta line, stopping at the first error.
func run(ctx context.Context, src string, env sqllex.Env, be Backend, s *Session, o output.Options, errStyle lipgloss.Style) doneMsg {
	sp := sqllex.NewSplitter(strings.NewReader(src), env)
	var d doneMsg
	for !d.quit {
		st, err := sp.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		var buf bytes.Buffer
		switch {
		case err != nil:
		case st.Meta && !strings.HasPrefix(st.Text, `\`):
			continue // DELIMITER: the splitter applies it
		case st.Meta:
			var res MetaResult
			res, err = meta(ctx, be.Meta, st.Text, s, &buf)
			d.quit = res.Quit
		default:
			_, err = be.Runner.Run(ctx, st, &buf, o)
		}
		d.out = append(d.out, buf.String())
		if err != nil {
			d.out = append(d.out, errStyle.Render("ERROR: "+err.Error()))
			break
		}
	}
	d.env = sp.Env()
	return d
}

func meta(ctx context.Context, h MetaHandler, line string, s *Session, out io.Writer) (MetaResult, error) {
	if h != nil {
		if res, ok, err := h.Run(ctx, line, s, out); ok {
			return res, err
		}
	}
	return MetaResult{}, fmt.Errorf("unknown command %s", strings.Fields(line)[0])
}
