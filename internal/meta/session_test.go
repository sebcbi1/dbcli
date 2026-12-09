package meta

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
)

// TestSwitches runs lines in order on one session and checks the notice or error and the state.
func TestSwitches(t *testing.T) {
	h := New(Deps{})
	s := &repl.Session{Output: output.Options{Format: output.FormatTable}}
	for _, c := range []struct {
		line, want string // notice, or the error
		check      func() bool
	}{
		{`\x`, "Expanded display is on.", func() bool { return s.Output.Format == output.FormatVertical }},
		{`\x`, "Expanded display is off.", func() bool { return s.Output.Format == output.FormatTable }},
		{`\x on`, "Expanded display is on.", nil},
		{`\x on`, "Expanded display is on.", nil},
		{`\x off`, "Expanded display is off.", func() bool { return s.Output.Format == output.FormatTable }}, // xPrev is not overwritten by vertical
		{`\x auto`, "Expanded display is auto.", func() bool { return s.Output.AutoExpand && s.Output.Format == output.FormatTable }},
		{`\x maybe`, `\x: "maybe" is not on or off or auto. usage: \x [on|off|auto]`, nil},
		{`\format vertical`, "Output format is vertical. Valid: fancy_grid, table, csv, json, vertical.", nil},
		{`\x off`, "Expanded display is off.", func() bool { return s.Output.Format == output.FormatFancyGrid && !s.Output.AutoExpand }}, // \format cleared xPrev
		{`\format csv`, "Output format is csv. Valid: fancy_grid, table, csv, json, vertical.", func() bool { return s.Output.Format == output.FormatCSV }},
		{`\format`, "Output format is csv. Valid: fancy_grid, table, csv, json, vertical.", nil},
		{`\format xml`, `\format: "xml" is not a format; valid: fancy_grid, table, csv, json, vertical. usage: \format [name]`, nil},
		{`\timing`, "Timing is on.", func() bool { return s.Timing }},
		{`\timing`, "Timing is off.", func() bool { return !s.Timing }},
		{`\timing on`, "Timing is on.", func() bool { return s.Timing }},
		{`\timing off`, "Timing is off.", func() bool { return !s.Timing }},
		{`\o out.txt`, "Output goes to out.txt.", func() bool { return s.OutFile == "out.txt" }},
		{`\o "C:\my dir\f.txt"`, `Output goes to C:\my dir\f.txt.`, func() bool { return s.OutFile == `C:\my dir\f.txt` }},
		{`\o`, "Output goes to the terminal.", func() bool { return s.OutFile == "" }},
		{`\o |less`, `\o: pipes and append are not supported. usage: \o [file]`, nil},
		{`\o >>f`, `\o: pipes and append are not supported. usage: \o [file]`, nil},
		{`\o ""`, `\o: empty file name. usage: \o [file]`, nil},
		{`\limit`, "Row limit is off.", nil},
		{`\limit 5`, "Row limit is 5.", func() bool { return s.Output.RowLimit == 5 }},
		{`\limit -1`, `\limit: "-1" is not a whole number >= 0. usage: \limit [N]`, func() bool { return s.Output.RowLimit == 5 }},
		{`\limit abc`, `\limit: "abc" is not a whole number >= 0. usage: \limit [N]`, nil},
		{`\limit 0`, "Row limit is off.", func() bool { return s.Output.RowLimit == 0 }},
	} {
		_, res, ok, err := do(t, h, s, c.line)
		got := res.Notice
		if err != nil {
			got = err.Error()
		}
		if !ok || got != c.want || c.check != nil && !c.check() {
			t.Errorf("%s: got %q, want %q; state %+v", c.line, got, c.want, s.Output)
		}
	}
}

func TestQuit(t *testing.T) {
	h := New(Deps{})
	for _, line := range []string{`\q`, `\quit`, `\q;`} {
		if _, res, ok, err := do(t, h, nil, line); !ok || err != nil || !res.Quit {
			t.Errorf("%s: %+v %v", line, res, err)
		}
	}
	quit, _, ok, err := h.Batch(config.Settings{}, output.Options{}, &bytes.Buffer{})(context.Background(), `\q`, &bytes.Buffer{})
	if !quit || !ok || err != nil {
		t.Errorf("batch \\q: %v %v %v", quit, ok, err)
	}
}

func TestHelp(t *testing.T) {
	for name, extra := range map[string][]string{"help": nil, "help_extra": {`\n [name [args]]  run a saved query (also in batch mode)`}} {
		h := New(Deps{ExtraHelp: extra})
		out, _, ok, err := do(t, h, nil, `\?`)
		if !ok || err != nil {
			t.Fatal(err)
		}
		golden(t, filepath.Join("testdata", name+".golden"), out)
		for _, e := range commands {
			for _, n := range append([]string{e.Name}, e.Aliases...) {
				if !strings.Contains(out, n) {
					t.Errorf("%s missing from \\?", n)
				}
			}
		}
		if alias, _, _, _ := do(t, h, nil, `\help`); alias != out {
			t.Error(`\help differs from \?`)
		}
	}
}

func TestBatchRefuses(t *testing.T) {
	h := New(Deps{})
	run := h.Batch(config.Settings{}, output.Options{}, &bytes.Buffer{})
	var w bytes.Buffer
	for _, e := range commands {
		_, _, ok, err := run(context.Background(), e.Name, &w)
		refused := err != nil && err.Error() == e.Name+" is not available in batch mode"
		if !ok || refused == e.Batch {
			t.Errorf("%s: batch %v, err %v", e.Name, e.Batch, err)
		}
	}
	if _, _, _, err := run(context.Background(), `\?`, &w); err != nil || !strings.Contains(w.String(), `\dt [pattern]`) {
		t.Errorf("batch \\?: %v %q", err, w.String())
	}
}
