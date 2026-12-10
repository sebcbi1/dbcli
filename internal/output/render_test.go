package output

import (
	"bytes"
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
)

var update = flag.Bool("update", false, "rewrite golden files")

// fakeData is what the fake driver serves for a DSN.
type fakeData struct {
	cols  []string
	types []string
	rows  [][]sqldriver.Value
	gen   func(i int) []sqldriver.Value // rows generated on demand when rows is nil
	n     int                           // number of generated rows
	read  atomic.Int64                  // rows handed out
}

var (
	fakeMu   sync.Mutex
	fakeSets = map[string]*fakeData{}
	fakeSeq  int
)

type fakeDriver struct{}
type fakeConn struct{ d *fakeData }
type fakeRows struct {
	d *fakeData
	i int
}

func (fakeDriver) Open(dsn string) (sqldriver.Conn, error) {
	fakeMu.Lock()
	defer fakeMu.Unlock()
	return &fakeConn{fakeSets[dsn]}, nil
}
func (c *fakeConn) Prepare(string) (sqldriver.Stmt, error) { return nil, fmt.Errorf("no prepare") }
func (c *fakeConn) Close() error                           { return nil }
func (c *fakeConn) Begin() (sqldriver.Tx, error)           { return nil, fmt.Errorf("no tx") }
func (c *fakeConn) QueryContext(context.Context, string, []sqldriver.NamedValue) (sqldriver.Rows, error) {
	return &fakeRows{d: c.d}, nil
}
func (r *fakeRows) Columns() []string                       { return r.d.cols }
func (r *fakeRows) Close() error                            { return nil }
func (r *fakeRows) ColumnTypeDatabaseTypeName(i int) string { return r.d.types[i] }
func (r *fakeRows) Next(dest []sqldriver.Value) error {
	var row []sqldriver.Value
	switch {
	case r.d.rows != nil && r.i < len(r.d.rows):
		row = r.d.rows[r.i]
	case r.d.rows == nil && r.i < r.d.n:
		row = r.d.gen(r.i)
	default:
		return io.EOF
	}
	r.i++
	r.d.read.Add(1)
	copy(dest, row)
	return nil
}

func init() { sql.Register("output-fake", fakeDriver{}) }

// query returns live rows over d.
func query(t *testing.T, d *fakeData) *sql.Rows {
	t.Helper()
	fakeMu.Lock()
	fakeSeq++
	dsn := fmt.Sprint(fakeSeq)
	fakeSets[dsn] = d
	fakeMu.Unlock()
	db, err := sql.Open("output-fake", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	rows, err := db.Query("x")
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name+".golden")
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

// The golden cases: name -> data. Types follow PostgreSQL names.
func cases() map[string]*fakeData {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 600000000, time.FixedZone("", 3600))
	return map[string]*fakeData{
		"basic": {
			cols:  []string{"id", "name", "price", "ok", "born", "at", "raw"},
			types: []string{"INT8", "TEXT", "NUMERIC", "BOOL", "DATE", "TIMESTAMPTZ", "BYTEA"},
			rows: [][]sqldriver.Value{
				{int64(1), "alice", "12.50", true, ts, ts, []byte{0, 0xff}},
				{int64(22), nil, "3", false, nil, ts, []byte("ab")},
			},
		},
		"empty": {cols: []string{"a", "b"}, types: []string{"INT4", "TEXT"}, rows: [][]sqldriver.Value{}},
		"one":   {cols: []string{"n"}, types: []string{"INT4"}, rows: [][]sqldriver.Value{{int64(7)}}},
		"wide": {
			cols:  []string{"word", "n"},
			types: []string{"TEXT", "INT4"},
			rows:  [][]sqldriver.Value{{"宇宙", int64(1)}, {"🙂ok", int64(10)}, {"abc", int64(100)}},
		},
		"control": {
			cols:  []string{"v"},
			types: []string{"TEXT"},
			rows: [][]sqldriver.Value{
				{"line1\nline2\tx"}, {"\x1b[31mred"}, {"del\x7f c1\u0085"}, {"bad\xffutf8"},
				{strings.Repeat("long", 30)},
			},
		},
		"dupes": {cols: []string{"a", "a", "a"}, types: []string{"INT4", "INT4", "TEXT"}, rows: [][]sqldriver.Value{{int64(1), int64(2), "x"}}},
	}
}

func TestGolden(t *testing.T) {
	for name, d := range cases() {
		for fname, f := range map[string]Format{"table": FormatTable, "vertical": FormatVertical, "fancy_grid": FormatFancyGrid} {
			t.Run(name+"."+fname, func(t *testing.T) {
				var buf bytes.Buffer
				o := Options{Format: f, NullText: "<null>", Footer: true, Hints: pgHints{}}
				if _, err := Render(&buf, query(t, d), o); err != nil {
					t.Fatal(err)
				}
				golden(t, name+"."+fname, buf.Bytes())
			})
		}
	}
}

// pgHints mirrors the postgres driver.
type pgHints struct{}

func (pgHints) IsBinary(n string) bool  { return n == "BYTEA" }
func (pgHints) IsFloat32(n string) bool { return n == "FLOAT4" }

// toTable copies a fake data set into an in-memory Table.
func toTable(d *fakeData) Table {
	t := Table{Columns: d.cols}
	for _, r := range d.rows {
		row := make([]any, len(r))
		for i, v := range r {
			row[i] = v
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}

func TestRenderTableEqualsRender(t *testing.T) {
	for name, d := range cases() {
		for _, f := range []Format{FormatTable, FormatVertical, FormatFancyGrid} {
			o := Options{Format: f, NullText: "∅", Footer: true}
			var a, b bytes.Buffer
			if _, err := Render(&a, query(t, d), o); err != nil {
				t.Fatal(err)
			}
			o.RowLimit, o.Stop = 1, func() { t.Error("Stop called by RenderTable") }
			info, err := RenderTable(&b, toTable(d), o)
			if err != nil || info.Truncated || info.Rows != len(d.rows) {
				t.Fatalf("RenderTable: %+v %v", info, err)
			}
			// Render sees DatabaseTypeName; RenderTable aligns by Go type only, so
			// compare the cases where that gives the same output.
			if name == "basic" {
				continue
			}
			if a.String() != b.String() {
				t.Errorf("%s format %d:\nRender:\n%s\nRenderTable:\n%s", name, f, &a, &b)
			}
		}
	}
}

func TestErrorText(t *testing.T) {
	for in, want := range map[string]string{
		"ERROR: relation \"t\" does not exist (SQLSTATE 42P01)": "relation \"t\" does not exist (SQLSTATE 42P01)",
		"Error 1146 (42S02): no table":                          "Error 1146 (42S02): no table",
		"no ERROR: here":                                        "no ERROR: here",
	} {
		if got := ErrorText(errors.New(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestEscapeText(t *testing.T) {
	for in, want := range map[string]string{
		"plain é 宇宙 🙂": "plain é 宇宙 🙂",
		"a\nb":         `a\nb`,
		"a\tb":         `a\tb`,
		"\x1b[31m":     `\x1b[31m`,
		"\x7f":         `\x7f`,
		"\u0085":       `\x85`,
		"\x00":         `\x00`,
		"a\xffb":       `a\xffb`,
		"\r":           `\x0d`,
	} {
		if got := EscapeText(in); got != want {
			t.Errorf("EscapeText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEscOnTerminalAndFile(t *testing.T) {
	d := &fakeData{cols: []string{"v"}, types: []string{"TEXT"}, rows: [][]sqldriver.Value{{"\x1b[31mred"}}}
	var buf bytes.Buffer
	Render(&buf, query(t, d), Options{Format: FormatTable, Terminal: true})
	if strings.Contains(buf.String(), "\x1b") || !strings.Contains(buf.String(), `\x1b[31mred`) {
		t.Fatalf("terminal table:\n%q", buf.String())
	}
}

func TestRowLimit(t *testing.T) {
	d := &fakeData{cols: []string{"i"}, types: []string{"INT8"}, n: 1_000_000, gen: func(i int) []sqldriver.Value { return []sqldriver.Value{int64(i)} }}
	stops := 0
	var buf bytes.Buffer
	info, err := Render(&buf, query(t, d), Options{Format: FormatTable, RowLimit: 5, Footer: true, Stop: func() { stops++ }})
	if err != nil || info.Rows != 5 || !info.Truncated || stops != 1 {
		t.Fatalf("info %+v err %v stops %d", info, err, stops)
	}
	if got := d.read.Load(); got > 6 {
		t.Fatalf("read %d rows", got)
	}
	if !strings.Contains(buf.String(), "(limited to 5 rows;") {
		t.Fatalf("no limit note:\n%s", &buf)
	}
	// Exactly at the limit: not truncated, Stop not called.
	d2 := &fakeData{cols: []string{"i"}, types: []string{"INT8"}, rows: [][]sqldriver.Value{{int64(1)}, {int64(2)}}}
	info, err = Render(io.Discard, query(t, d2), Options{Format: FormatTable, RowLimit: 2, Stop: func() { t.Error("Stop called") }})
	if err != nil || info.Truncated || info.Rows != 2 {
		t.Fatalf("at limit: %+v %v", info, err)
	}
}

func TestAutoExpand(t *testing.T) {
	d := &fakeData{cols: []string{"a", "b"}, types: []string{"TEXT", "TEXT"}, rows: [][]sqldriver.Value{{"x", strings.Repeat("y", 50)}}}
	var buf bytes.Buffer
	Render(&buf, query(t, d), Options{Format: FormatTable, AutoExpand: true, Width: 40, Footer: true})
	if !strings.HasPrefix(buf.String(), "-[ RECORD 1 ]") || strings.Contains(buf.String(), "(1 row)") {
		t.Fatalf("not expanded:\n%s", &buf)
	}
	buf.Reset()
	Render(&buf, query(t, d), Options{Format: FormatTable, AutoExpand: true, Width: 200})
	if !strings.HasPrefix(buf.String(), "+---") {
		t.Fatalf("expanded a narrow table:\n%s", &buf)
	}
}

func TestValueFormatting(t *testing.T) {
	ts := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, c := range []struct {
		v    any
		typ  string
		h    bool
		want string
	}{
		{[]byte("text"), "BLOB", false, "text"},        // no hints: valid UTF-8 is text
		{[]byte{0xff}, "BLOB", false, `\xff`},          // no hints: invalid UTF-8 is hex
		{[]byte("ab"), "BYTEA", true, `\x6162`},        // hint says binary
		{float32(0.1), "", false, "0.1"},               // float32 keeps 32-bit precision
		{float64(float32(0.1)), "FLOAT4", true, "0.1"}, // pg FLOAT4 arrives as float64
		{float64(float32(0.1)), "FLOAT8", true, "0.10000000149011612"},
		{ts, "TIME", false, "03:04:05"},
		{ts, "DATETIME", false, "2024-01-02 03:04:05"},
		{ts, "TIMESTAMPTZ", false, "2024-01-02 03:04:05+00"},
		{uint8(3), "", false, "3"},
	} {
		var h pgHints
		var got string
		if c.h {
			got = formatValue(c.v, c.typ, h)
		} else {
			got = formatValue(c.v, c.typ, nil)
		}
		if got != c.want {
			t.Errorf("formatValue(%v, %s) = %q, want %q", c.v, c.typ, got, c.want)
		}
	}
	// MySQL BIT: a binary literal without leading zeros, as mycli shows it.
	for v, want := range map[string]string{"\x0a": "b'1010'", "\x00": "b'0'", "\x01\x00": "b'100000000'", "\x80": "b'10000000'"} {
		if got := formatValue([]byte(v), "BIT", myHints{}); got != want {
			t.Errorf("BIT %x = %q, want %q", v, got, want)
		}
	}
}

// myHints mirrors the mysql driver's binary types.
type myHints struct{}

func (myHints) IsBinary(n string) bool  { return n == "BLOB" || n == "BIT" }
func (myHints) IsFloat32(n string) bool { return n == "FLOAT" }

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestFancyGridStyles(t *testing.T) {
	d := cases()["basic"]
	plain := Options{Format: FormatFancyGrid, NullText: "<null>", Footer: true, Hints: pgHints{}}
	var a, b bytes.Buffer
	if _, err := Render(&a, query(t, d), plain); err != nil {
		t.Fatal(err)
	}
	if bytes.IndexByte(a.Bytes(), 0x1b) >= 0 {
		t.Fatal("zero Styles wrote an escape byte")
	}
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000"))
	styled := plain
	styled.Styles = Styles{Border: red, Header: red.Bold(true), Null: red.Italic(true), Number: red, String: red}
	if _, err := Render(&b, query(t, d), styled); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[1;38;2;255;0;0mid", "\x1b[3;38;2;255;0;0m<null>", "\x1b[38;2;255;0;0m╒"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("styled grid lacks %q:\n%s", want, b.String())
		}
	}
	if got := ansi.ReplaceAllString(b.String(), ""); got != a.String() {
		t.Errorf("styled grid without escapes differs from plain:\n%s\n%s", got, a.String())
	}
	var c bytes.Buffer
	styled.Format = FormatTable
	Render(&c, query(t, d), styled)
	if bytes.IndexByte(c.Bytes(), 0x1b) >= 0 {
		t.Error("the psql table must stay unstyled")
	}
}

func TestFancyGridAutoExpand(t *testing.T) {
	var buf bytes.Buffer
	Render(&buf, query(t, cases()["basic"]), Options{Format: FormatFancyGrid, AutoExpand: true, Width: 40})
	if !strings.HasPrefix(buf.String(), "-[ RECORD 1 ]") {
		t.Errorf("a grid wider than the terminal must expand:\n%s", &buf)
	}
}

func TestMaxCellWidth(t *testing.T) {
	long := strings.Repeat("a", 20)
	d := &fakeData{cols: []string{"n", "s", "u"}, types: []string{"INT8", "TEXT", "TEXT"},
		rows: [][]sqldriver.Value{{int64(1234567890), long, nil}, {int64(1), "表表表表表表", "short"}}}
	var buf bytes.Buffer
	if _, err := Render(&buf, query(t, d), Options{Format: FormatTable, MaxCellWidth: 8, NullText: "<null>"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"1234567890", "aaaaaaa⋯", "表表表⋯", "<null>", "short"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in:\n%s", want, &buf)
		}
	}
	d = &fakeData{cols: []string{"s"}, types: []string{"TEXT"}, rows: [][]sqldriver.Value{{long}}}
	buf.Reset()
	if _, err := Render(&buf, query(t, d), Options{Format: FormatTable}); err != nil || !strings.Contains(buf.String(), long) {
		t.Fatalf("0 must not cut: %v\n%s", err, &buf)
	}
}

func TestEllipsisUsesNullStyle(t *testing.T) {
	d := &fakeData{cols: []string{"s"}, types: []string{"TEXT"}, rows: [][]sqldriver.Value{{strings.Repeat("a", 20)}}}
	green := lipgloss.NewStyle().Foreground(lipgloss.Color("#00ff00"))
	red := lipgloss.NewStyle().Foreground(lipgloss.Color("#ff0000"))
	var buf bytes.Buffer
	o := Options{Format: FormatFancyGrid, MaxCellWidth: 8, Styles: Styles{String: green, Null: red}}
	if _, err := Render(&buf, query(t, d), o); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[38;2;0;255;0maaaaaaa", "\x1b[38;2;255;0;0m⋯"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in %q", want, buf.String())
		}
	}
}

// upperHints converts every GUID value, as a driver's ValueConverter does.
type upperHints struct{ pgHints }

func (upperHints) ConvertValue(typ string, v any) any {
	if b, ok := v.([]byte); ok && typ == "GUID" {
		return strings.ToUpper(string(b))
	}
	return v
}

func TestValueConverter(t *testing.T) {
	d := &fakeData{cols: []string{"g", "t"}, types: []string{"GUID", "TEXT"}, rows: [][]sqldriver.Value{{[]byte("ab"), []byte("ab")}, {nil, nil}}}
	var buf bytes.Buffer
	if _, err := Render(&buf, query(t, d), Options{Format: FormatCSV, Hints: upperHints{}}); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); got != "g,t\nAB,ab\n,\n" {
		t.Fatalf("got %q", got)
	}
}
