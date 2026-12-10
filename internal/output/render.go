// Package output turns query results into text: table, fancy grid, CSV, JSON
// and vertical, written to a terminal, a pager or a file.
package output

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"charm.land/lipgloss/v2"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// Format is an output format.
type Format int

const (
	FormatFancyGrid Format = iota
	FormatTable
	FormatCSV
	FormatJSON
	FormatVertical
)

// Styles are the lipgloss styles used on a terminal; the zero value prints no colour.
type Styles struct {
	Border, Header, Null, Number, String lipgloss.Style
}

// Options control rendering.
type Options struct {
	Format   Format
	Styles   Styles
	NullText string // table, vertical; CSV writes an empty field, JSON null
	RowLimit int    // 0 = unlimited
	// MaxCellWidth cuts a longer text value in table, fancy_grid and vertical output and ends it
	// with "⋯"; 0 = no cut. Numbers, NULL, CSV and JSON are never cut.
	MaxCellWidth int
	Width        int // terminal columns; 0 = unknown
	AutoExpand   bool
	Footer       bool                  // "(N rows)" and the row-limit note
	Terminal     bool                  // destination is a TTY: escape control characters in CSV too
	Hints        connection.ValueHints // may be nil
	Stop         func()                // called once when RowLimit is reached
}

// Info describes what was rendered.
type Info struct {
	Rows      int
	Truncated bool
}

// Table is an in-memory result. A cell is a string, an integer, a bool, nil
// (NULL) or any value fmt.Sprint can print.
type Table struct {
	Columns []string
	Rows    [][]any
}

type column struct{ name, typ string }

// source is the one row reader behind Render and RenderTable.
type source struct {
	cols []column
	next func() ([]any, error) // io.EOF at the end
}

// Render writes rows in o.Format and closes rows. Past o.RowLimit it calls
// o.Stop, closes rows without reading further and sets Info.Truncated; the
// close error is then dropped, because a successful interrupt makes the
// driver report a cancelled statement and the caller sees a failed one itself.
func Render(w io.Writer, rows *sql.Rows, o Options) (info Info, err error) {
	stopped, done := false, false
	defer func() {
		cerr := rows.Close()
		if err == nil && !info.Truncated && !stopped {
			err = cerr
		}
	}()
	cts, err := rows.ColumnTypes()
	if err != nil {
		return info, err
	}
	src := source{cols: make([]column, len(cts))}
	for i, ct := range cts {
		src.cols[i] = column{ct.Name(), ct.DatabaseTypeName()}
	}
	conv, _ := o.Hints.(connection.ValueConverter)
	src.next = func() ([]any, error) {
		if o.RowLimit > 0 && info.Rows == o.RowLimit {
			if rows.Next() {
				info.Truncated = true
				if o.Stop != nil {
					o.Stop()
				}
			}
			return nil, io.EOF
		}
		if !rows.Next() {
			done = true
			if err := rows.Err(); err != nil {
				return nil, err
			}
			return nil, io.EOF
		}
		row := make([]any, len(cts))
		ptrs := make([]any, len(cts))
		for i := range row {
			ptrs[i] = &row[i] // Scan into *any copies []byte
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for i, v := range row {
			if conv != nil && v != nil {
				row[i] = conv.ConvertValue(src.cols[i].typ, v)
			}
		}
		info.Rows++
		return row, nil
	}
	err = render(w, src, o, &info)
	if IsClosedPipe(err) { // the user quit the pager early
		err = nil
		if !done && !info.Truncated && o.Stop != nil {
			stopped = true
			o.Stop() // otherwise Close would drain the rest of the result
		}
	}
	return info, err
}

// RenderTable renders t like Render; RowLimit and Stop are ignored.
func RenderTable(w io.Writer, t Table, o Options) (Info, error) {
	var info Info
	src := source{cols: make([]column, len(t.Columns))}
	for i, n := range t.Columns {
		src.cols[i] = column{name: n}
	}
	src.next = func() ([]any, error) {
		if info.Rows == len(t.Rows) {
			return nil, io.EOF
		}
		info.Rows++
		return t.Rows[info.Rows-1], nil
	}
	o.RowLimit, o.Stop = 0, nil
	err := render(w, src, o, &info)
	if IsClosedPipe(err) {
		err = nil
	}
	return info, err
}

func render(w io.Writer, src source, o Options, info *Info) error {
	var err error
	switch o.Format {
	case FormatFancyGrid, FormatTable, FormatVertical:
		err = renderTable(w, src, o, info)
	case FormatCSV:
		err = renderCSV(w, src, o)
	case FormatJSON:
		err = renderJSON(w, src, o)
	default:
		return fmt.Errorf("output format %d not implemented", o.Format)
	}
	return err
}

// ErrorText is err's message without a leading "ERROR: ". PostgreSQL's error text already starts
// with its severity, and the callers print their own "ERROR: " label.
func ErrorText(err error) string { return strings.TrimPrefix(err.Error(), "ERROR: ") }

// EscapeText makes s safe for a terminal: newline -> `\n`, tab -> `\t`, any
// other control character (C0, DEL, C1) and each invalid UTF-8 byte -> `\xNN`.
func EscapeText(s string) string {
	if !needsEscape(s) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && n == 1:
			fmt.Fprintf(&b, `\x%02x`, s[i])
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case isControl(r):
			fmt.Fprintf(&b, `\x%02x`, r)
		default:
			b.WriteString(s[i : i+n])
		}
		i += n
	}
	return b.String()
}

func needsEscape(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if isControl(r) {
			return true
		}
	}
	return false
}

func isControl(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) }

// isNumeric: right-align these values.
func isNumeric(v any, typ string) bool {
	switch v.(type) {
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return true
	}
	return typ == "NUMERIC" || typ == "DECIMAL"
}

func isBinary(b []byte, typ string, h connection.ValueHints) bool {
	if h != nil {
		return h.IsBinary(typ)
	}
	return !utf8.Valid(b)
}

// bitLiteral shows a MySQL BIT value as mycli does: b'1010', without leading zeros.
func bitLiteral(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		fmt.Fprintf(&s, "%08b", c)
	}
	bits := strings.TrimLeft(s.String(), "0")
	if bits == "" {
		bits = "0"
	}
	return "b'" + bits + "'"
}

// formatValue is the text of a non-NULL value, before escaping.
func formatValue(v any, typ string, h connection.ValueHints) string {
	switch x := v.(type) {
	case []byte:
		if typ == "BIT" && h != nil && h.IsBinary(typ) {
			return bitLiteral(x)
		}
		if isBinary(x, typ, h) {
			return fmt.Sprintf(`\x%x`, x)
		}
		return string(x)
	case string:
		return x
	case bool:
		if x {
			return "t"
		}
		return "f"
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32)
	case float64:
		if h != nil && h.IsFloat32(typ) {
			return strconv.FormatFloat(x, 'g', -1, 32)
		}
		return strconv.FormatFloat(x, 'g', -1, 64)
	case time.Time:
		return formatTime(x, typ)
	}
	return fmt.Sprint(v)
}

func formatTime(t time.Time, typ string) string {
	switch typ {
	case "DATE":
		return t.Format("2006-01-02")
	case "TIME", "TIMETZ":
		return t.Format("15:04:05.999999")
	case "DATETIME", "TIMESTAMP": // no time zone
		return t.Format("2006-01-02 15:04:05.999999")
	}
	return t.Format("2006-01-02 15:04:05.999999-07")
}

// IsClosedPipe reports a write error that means the pager quit early.
func IsClosedPipe(err error) bool {
	if err == nil {
		return false
	}
	// Windows: ERROR_BROKEN_PIPE (109) or ERROR_NO_DATA (232, "The pipe has been ended");
	// its message text is localized, so match the code.
	var errno syscall.Errno
	if runtime.GOOS == "windows" && errors.As(err, &errno) && (errno == 109 || errno == 232) {
		return true
	}
	return errors.Is(err, io.ErrClosedPipe) || strings.Contains(err.Error(), "broken pipe") || strings.Contains(err.Error(), "file already closed")
}
