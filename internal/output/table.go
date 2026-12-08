package output

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"charm.land/lipgloss/v2"
)

type cell struct {
	text  string
	right bool
}

// renderTable writes the psql-style table or vertical records. Both need every
// row to measure widths.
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
				row[i] = cell{text: EscapeText(o.NullText)}
				continue
			}
			row[i] = cell{EscapeText(formatValue(v, src.cols[i].typ, o.Hints)), isNumeric(v, src.cols[i].typ)}
		}
		rows = append(rows, row)
	}
	names := make([]string, len(src.cols))
	for i, c := range src.cols {
		names[i] = EscapeText(c.name)
	}
	bw := bufio.NewWriter(w)
	vertical := o.Format == FormatVertical || (o.AutoExpand && o.Width > 0 && tableWidth(names, rows) > o.Width)
	if vertical {
		writeVertical(bw, names, rows)
	} else {
		writeTable(bw, names, rows)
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

func writeTable(w *bufio.Writer, names []string, rows [][]cell) {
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
	line := func(edge, mid string) {
		w.WriteString(edge)
		for i, cw := range ws {
			if i > 0 {
				w.WriteString(mid)
			}
			w.WriteString(strings.Repeat("-", cw+2))
		}
		w.WriteString(edge + "\n")
	}
	line("+", "+")
	w.WriteString("|")
	for i, n := range names {
		w.WriteString(" " + pad(n, ws[i], right[i]) + " |")
	}
	w.WriteString("\n")
	line("|", "+")
	for _, r := range rows {
		w.WriteString("|")
		for i, c := range r {
			w.WriteString(" " + pad(c.text, ws[i], c.right) + " |")
		}
		w.WriteString("\n")
	}
	line("+", "+")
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
