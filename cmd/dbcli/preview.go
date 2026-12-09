package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/alecthomas/chroma/v2/styles"

	"github.com/sebcbi1/dbcli/internal/highlight"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

const previewSQL = "select c.name, o.total, o.status, o.note -- last orders\n" +
	"from orders o join customers c on c.id = o.customer_id\n" +
	"where o.status = 'paid' and o.total > 10\n" +
	"order by o.total desc limit 3;"

var previewTable = output.Table{
	Columns: []string{"name", "total", "status", "note"},
	Rows: [][]any{
		{"Ada", 120.5, "paid", "gift wrap"},
		{"Grace", 42, "paid", nil},
		{"Linus", 17.25, "paid", "call before delivery"},
	},
}

// previewThemes prints `none` and then every chroma style, in the order styles.Names() gives, each as a `theme = "name"`
// line, the highlighted sample SQL and the sample result table. Colour is written even when stdout
// is not a terminal, so `dbcli --preview-themes | less -R` works; NO_COLOR gives the plain styles.
func previewThemes(noColor bool, stdout io.Writer) int {
	var b strings.Builder
	for _, name := range append([]string{"none"}, styles.Names()...) {
		mode := name
		if noColor {
			mode = "none"
		}
		th, err := tui.NewTheme(mode, true)
		if err != nil {
			continue // a name the registry lists but cannot resolve: nothing to show
		}
		fmt.Fprintf(&b, "theme = %q\n\n", name)
		b.WriteString(highlight.New(th, sqllex.Postgres).Highlight(previewSQL))
		b.WriteString("\n\n")
		_, _ = output.RenderTable(&b, previewTable, output.Options{Format: output.FormatFancyGrid, Styles: th.Output(), NullText: "<null>"})
		b.WriteString("\n")
	}
	_, _ = io.WriteString(stdout, b.String())
	return 0
}
