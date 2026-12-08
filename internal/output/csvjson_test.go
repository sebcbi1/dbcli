package output

import (
	"bytes"
	sqldriver "database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"math"
	"runtime"
	"strings"
	"testing"
)

func TestGoldenCSVJSON(t *testing.T) {
	for name, d := range cases() {
		for fname, f := range map[string]Format{"csv": FormatCSV, "json": FormatJSON} {
			t.Run(name+"."+fname, func(t *testing.T) {
				var buf bytes.Buffer
				o := Options{Format: f, NullText: "<null>", Footer: true, Hints: pgHints{}}
				if _, err := Render(&buf, query(t, d), o); err != nil {
					t.Fatal(err)
				}
				if f == FormatJSON {
					if !json.Valid(buf.Bytes()) {
						t.Fatalf("invalid JSON:\n%s", &buf)
					}
					if bytes.ContainsRune(buf.Bytes(), 0x7f) || bytes.ContainsRune(buf.Bytes(), 0x85) {
						t.Fatal("raw DEL or C1 in JSON")
					}
				}
				golden(t, name+"."+fname, buf.Bytes())
			})
		}
	}
}

func TestRenderTableEqualsRenderCSVJSON(t *testing.T) {
	for name, d := range cases() {
		if name == "basic" { // typed columns: see TestRenderTableEqualsRender
			continue
		}
		for _, f := range []Format{FormatCSV, FormatJSON} {
			var a, b bytes.Buffer
			Render(&a, query(t, d), Options{Format: f})
			RenderTable(&b, toTable(d), Options{Format: f})
			if a.String() != b.String() {
				t.Errorf("%s format %d:\n%s\nvs\n%s", name, f, &a, &b)
			}
		}
	}
}

func TestCSVTerminalEscapes(t *testing.T) {
	d := &fakeData{cols: []string{"v"}, types: []string{"TEXT"}, rows: [][]sqldriver.Value{{"\x1b[31m"}}}
	var file, term bytes.Buffer
	Render(&file, query(t, d), Options{Format: FormatCSV})
	Render(&term, query(t, d), Options{Format: FormatCSV, Terminal: true})
	if file.String() != "v\n\x1b[31m\n" || term.String() != "v\n\\x1b[31m\n" {
		t.Fatalf("file %q terminal %q", &file, &term)
	}
}

func TestJSONTypes(t *testing.T) {
	d := &fakeData{
		cols:  []string{"num", "jb", "js", "bad", "f4", "inf"},
		types: []string{"NUMERIC", "JSONB", "JSON", "JSON", "FLOAT4", "FLOAT8"},
		rows: [][]sqldriver.Value{{
			"12345678901234567890.0123456789", []byte(`{"a": [1, 2]}`), `{"b":"<&>"}`, "not json", float64(float32(0.1)), math.Inf(1),
		}},
	}
	var buf bytes.Buffer
	if _, err := Render(&buf, query(t, d), Options{Format: FormatJSON, Hints: pgHints{}}); err != nil {
		t.Fatal(err)
	}
	want := "[\n{\"num\":\"12345678901234567890.0123456789\",\"jb\":{\"a\":[1,2]},\"js\":{\"b\":\"<&>\"},\"bad\":\"not json\",\"f4\":0.1,\"inf\":\"+Inf\"}\n]\n"
	if buf.String() != want {
		t.Fatalf("got  %s\nwant %s", &buf, want)
	}
}

// heapMeter samples the live heap while output is written.
type heapMeter struct {
	n    int
	peak uint64
}

func (h *heapMeter) Write(p []byte) (int, error) {
	h.n += len(p)
	if h.n > 1<<20 {
		h.n = 0
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		h.peak = max(h.peak, m.HeapAlloc)
	}
	return len(p), nil
}

func TestCSVJSONConstantMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("1M rows")
	}
	for _, f := range []Format{FormatCSV, FormatJSON} {
		d := &fakeData{cols: []string{"i", "s"}, types: []string{"INT8", "TEXT"}, n: 1_000_000,
			gen: func(i int) []sqldriver.Value { return []sqldriver.Value{int64(i), "some text value"} }}
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		h := &heapMeter{}
		info, err := Render(h, query(t, d), Options{Format: f})
		if err != nil || info.Rows != 1_000_000 {
			t.Fatalf("%+v %v", info, err)
		}
		if growth := int64(h.peak) - int64(m.HeapAlloc); growth > 50<<20 {
			t.Fatalf("format %d: heap grew %d MB", f, growth>>20)
		}
	}
}

type closedPipe struct{}

func (closedPipe) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestClosedPagerIsNotAnError(t *testing.T) {
	for _, f := range []Format{FormatTable, FormatCSV, FormatJSON} {
		if _, err := RenderTable(closedPipe{}, Table{Columns: []string{"a"}, Rows: [][]any{{strings.Repeat("x", 9000)}}}, Options{Format: f}); err != nil {
			t.Errorf("format %d: %v", f, err)
		}
	}
	if !isClosedPipe(errors.New("write |1: broken pipe")) || isClosedPipe(nil) {
		t.Fatal("isClosedPipe")
	}
}

// A pager quit after the last row was read must not interrupt anything.
func TestClosedPipeAfterLastRowNoStop(t *testing.T) {
	stops := 0
	d := &fakeData{cols: []string{"a"}, types: []string{"TEXT"}, rows: [][]sqldriver.Value{{"x"}}}
	if _, err := Render(closedPipe{}, query(t, d), Options{Format: FormatCSV, Stop: func() { stops++ }}); err != nil || stops != 0 {
		t.Fatalf("err %v, stops %d", err, stops)
	}
}
