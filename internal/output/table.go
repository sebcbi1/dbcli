package output

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
)

// ellipsis is U+22EF, the midline horizontal ellipsis.
const ellipsis = "⋯"

type cell struct {
	text        string
	right, null bool
	cut         bool // text ends with the ellipsis
}

// border is a table frame: top, header separator and bottom lines, each as
// left, middle, right and fill; then the column rule.
type border struct {
	top, sep, bot [4]string
	v             string
}

var (
	psqlBorder = border{[4]string{"+", "+", "+", "-"}, [4]string{"|", "+", "|", "-"}, [4]string{"+", "+", "+", "-"}, "|"}
	gridBorder = border{[4]string{"╒", "╤", "╕", "═"}, [4]string{"╞", "╪", "╡", "═"}, [4]string{"╘", "╧", "╛", "═"}, "│"}
)

// renderTable writes the fancy grid, the psql-style table or vertical records.
// All need every row to measure widths.
// shortcut: table buffers every row when the limit is 0, add a streaming mode with fixed widths when someone needs it.
func renderTable(w io.Writer, src source, o Options, info *Info) error {
	var rows [][]cell
	for {
		vals, err := src.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		row := make([]cell, len(vals))
		for i, v := range vals {
			if v == nil {
				row[i] = cell{text: EscapeText(o.NullText), null: true}
				continue
			}
			num := isNumeric(v, src.cols[i].typ)
			text := EscapeText(formatValue(v, src.cols[i].typ, o.Hints))
			cut := false
			if o.MaxCellWidth > 0 && !num {
				short := xansi.Truncate(text, o.MaxCellWidth, ellipsis)
				text, cut = short, short != text
			}
			row[i] = cell{text: text, right: num, cut: cut}
		}
		rows = append(rows, row)
	}
	names := make([]string, len(src.cols))
	for i, c := range src.cols {
		names[i] = EscapeText(c.name)
	}
	bw := bufio.NewWriter(w)
	vertical := o.Format == FormatVertical || (o.AutoExpand && o.Width > 0 && tableWidth(names, rows) > o.Width)
	switch {
	case vertical:
		writeVertical(bw, names, rows)
	case o.Format == FormatTable:
		writeTable(bw, names, rows, psqlBorder, Styles{}) // psql output stays plain
	default:
		writeTable(bw, names, rows, gridBorder, o.Styles)
	}
	if o.Footer {
		if !vertical {
			if info.Rows == 1 {
				bw.WriteString("(1 row)\n")
			} else {
				fmt.Fprintf(bw, "(%d rows)\n", info.Rows)
			}
		}
		if info.Truncated {
			fmt.Fprintf(bw, "(limited to %d rows; use \\limit 0 or row_limit = 0 to remove)\n", o.RowLimit)
		}
	}
	return bw.Flush()
}

func widths(names []string, rows [][]cell) []int {
	ws := make([]int, len(names))
	for i, n := range names {
		ws[i] = lipgloss.Width(n)
	}
	for _, r := range rows {
		for i, c := range r {
			ws[i] = max(ws[i], lipgloss.Width(c.text))
		}
	}
	return ws
}

func tableWidth(names []string, rows [][]cell) int {
	total := 1
	for _, w := range widths(names, rows) {
		total += w + 3
	}
	return total
}

func pad(s string, w int, right bool) string {
	gap := strings.Repeat(" ", w-lipgloss.Width(s))
	if right {
		return gap + s
	}
	return s + gap
}

func writeTable(w *bufio.Writer, names []string, rows [][]cell, b border, st Styles) {
	if len(names) == 0 {
		return
	}
	ws := widths(names, rows)
	// A header is right-aligned over a column holding numbers; NULL cells stay left.
	right := make([]bool, len(names))
	for i := range names {
		for _, r := range rows {
			if r[i].right {
				right[i] = true
				break
			}
		}
	}
	line := func(l [4]string) {
		var s strings.Builder
		s.WriteString(l[0])
		for i, cw := range ws {
			if i > 0 {
				s.WriteString(l[1])
			}
			s.WriteString(strings.Repeat(l[3], cw+2))
		}
		w.WriteString(st.Border.Render(s.String()+l[2]) + "\n")
	}
	v := st.Border.Render(b.v)
	line(b.top)
	w.WriteString(v)
	for i, n := range names {
		w.WriteString(" " + pad(st.Header.Render(n), ws[i], right[i]) + " " + v)
	}
	w.WriteString("\n")
	line(b.sep)
	for _, r := range rows {
		w.WriteString(v)
		for i, c := range r {
			cs := st.String
			if c.null {
				cs = st.Null
			} else if c.right {
				cs = st.Number
			}
			styled := cs.Render(c.text)
			if c.cut { // the ellipsis is drawn like NULL: a mark, not data
				styled = cs.Render(strings.TrimSuffix(c.text, ellipsis)) + st.Null.Render(ellipsis)
			}
			w.WriteString(" " + pad(styled, ws[i], c.right) + " " + v)
		}
		w.WriteString("\n")
	}
	line(b.bot)
}

func writeVertical(w *bufio.Writer, names []string, rows [][]cell) {
	nw := 0
	for _, n := range names {
		nw = max(nw, lipgloss.Width(n))
	}
	for i, r := range rows {
		fmt.Fprintf(w, "-[ RECORD %d ]\n", i+1)
		for j, c := range r {
			w.WriteString(pad(names[j], nw, false) + " | " + c.text + "\n")
		}
	}
}
