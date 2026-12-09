package highlight

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"unsafe"

	"charm.land/lipgloss/v2"

	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// fake has readable markers per role: <k>..</k> keyword, <s> string, <n> number, <c> comment, <h> header, <e> error.
func fake(d sqllex.Dialect) *Highlighter {
	h := &Highlighter{d: d}
	for r, c := range map[role]string{keyword: "k", str: "s", number: "n", comment: "c", header: "h", errRole: "e"} {
		h.styles[r] = style{"<" + c + ">", "</" + c + ">"}
	}
	return h
}

var markers = regexp.MustCompile(`</?[ksnche]>`)

const (
	gen  = sqllex.Generic
	pg   = sqllex.Postgres
	my   = sqllex.MySQL
	lite = sqllex.SQLite
)

// Success 1-5: each token kind per dialect, open constructs, meta lines, multi-line runs.
func TestGolden(t *testing.T) {
	for _, tc := range []struct {
		d       sqllex.Dialect
		in, out string
	}{
		{gen, "select 1 -- x", "<k>select</k> <n>1</n> <c>-- x</c>"},
		{pg, "select name, 'a' from t", "<k>select</k> name, <s>'a'</s> <k>from</k> t"},
		{pg, "select 'a''b', E'a\\'b', $t$ x $t$", "<k>select</k> <s>'a''b'</s>, <s>E'a\\'b'</s>, <s>$t$ x $t$</s>"},
		{pg, `select "Col" from t where a = $1`, `<k>select</k> "Col" <k>from</k> t <k>where</k> a = $1`},
		{my, `select "a", 'b\'c' # x`, `<k>select</k> <s>"a"</s>, <s>'b\'c'</s> <c># x</c>`},
		{my, "select `a`, @v", "<k>select</k> `a`, @v"},
		{my, "/*!40014 SET x=1 */", "<c>/*!40014</c> <k>SET</k> x=<n>1</n> <c>*/</c>"},
		{my, "/*M!100101 SET x=1*/", "<c>/*M!100101</c> <k>SET</k> x=<n>1</n><c>*/</c>"},
		{lite, "select [a b], :p from t", "<k>select</k> [a b], :p <k>from</k> t"},
		{gen, "/* a */ select null, true", "<c>/* a */</c> <k>select</k> <k>null</k>, <k>true</k>"},
		// open constructs: shown as what they open, never as an error
		{pg, "select 'a", "<k>select</k> <s>'a</s>"},
		{pg, `select "a`, `<k>select</k> "a`},
		{my, `select "a`, `<k>select</k> <s>"a</s>`},
		{pg, "/* x", "<c>/* x</c>"},
		{pg, "select $$ x", "<k>select</k> <s>$$ x</s>"},
		{my, "/*! x", "<c>/*! x</c>"},
		{lite, "select [abc", "<k>select</k> [abc"},
		// meta lines
		{pg, `\dt`, `<h>\dt</h>`},
		{pg, "  \\d+ t", "  <h>\\d+</h> t"},
		{pg, "\\d 'it\nselect 1", "<h>\\d</h> 'it\n<k>select</k> <n>1</n>"},
		{pg, "select 1;\n\\dt", "<k>select</k> <n>1</n>;\n<h>\\dt</h>"},
		{pg, "select 1\n\\dt", "<k>select</k> <n>1</n>\n\\dt"},
		{pg, `select 1\G`, `<k>select</k> <n>1</n>\G`},
		{my, "DELIMITER //\nselect 1//", "<h>DELIMITER</h> //\n<k>select</k> <n>1</n>//"},
		{my, "delimiter ;", "<h>delimiter</h> ;"},
		// multi-line: one run per line
		{pg, "/* a\nb\nc */", "<c>/* a</c>\n<c>b</c>\n<c>c */</c>"},
		{pg, "select 'a\nb'", "<k>select</k> <s>'a</s>\n<s>b'</s>"},
		{pg, "$$\n\nx\n$$", "<s>$$</s>\n\n<s>x</s>\n<s>$$</s>"},
		// tabs kept, controls shown
		{pg, "select\t1", "<k>select</k>\t<n>1</n>"},
		{pg, "select '\x1b[31m'", "<k>select</k> <s>'\u241b[31m'</s>"},
	} {
		if got := fake(tc.d).Highlight(tc.in); got != tc.out {
			t.Errorf("%v %q:\n got %q\nwant %q", tc.d, tc.in, got, tc.out)
		}
	}
}

// check is properties 1, 2, 3 and 5 for one source.
func check(t *testing.T, h *Highlighter, src string) {
	t.Helper()
	out := h.Highlight(src)
	if got := markers.ReplaceAllString(out, ""); got != tui.ShowControls(src) {
		t.Fatalf("%q: visible %q", src, got)
	}
	if strings.Count(out, "\n") != strings.Count(src, "\n") {
		t.Fatalf("%q: newlines changed: %q", src, out)
	}
	for _, line := range strings.Split(out, "\n") {
		open := ""
		for _, m := range markers.FindAllString(line, -1) {
			switch {
			case open == "" && m[1] != '/':
				open = m[1:2]
			case open != "" && m == "</"+open+">":
				open = ""
			default:
				t.Fatalf("%q: unbalanced %q in %q", src, m, line)
			}
		}
		if open != "" {
			t.Fatalf("%q: style open at line end: %q", src, line)
		}
	}
	for _, c := range []byte(markers.ReplaceAllString(out, "")) {
		if c < 0x20 && c != '\n' && c != '\t' || c == 0x7f {
			t.Fatalf("%q: control byte %#x in output", src, c)
		}
	}
}

var fragments = []string{"select", " ", "from", "t", "'a", "'", `"`, "`", "[", "]", "$$", "$x$", "/*", "*/", "/*!40014", "--", "#", "\n", "\\dt", "\\", ";", "1", "1.5e3", "E'", "\x1b", "\xff", "\x9b", "\t", "é", "delimiter", "//", "(", ")", "\r", "\x00"}

// Properties over 10,000 random SQL-like sources per dialect.
func TestProperties(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, d := range []sqllex.Dialect{gen, pg, my, lite} {
		h := fake(d)
		for range 10000 {
			var b strings.Builder
			for range r.IntN(20) {
				b.WriteString(fragments[r.IntN(len(fragments))])
			}
			check(t, h, b.String())
		}
	}
}

// Success 7: escapes in the source never reach the terminal.
func TestInjection(t *testing.T) {
	th, err := tui.NewTheme("monokai", true)
	if err != nil {
		t.Fatal(err)
	}
	real := New(th, pg)
	var own []string
	for _, s := range real.styles {
		own = append(own, s.prefix, s.suffix)
	}
	for _, src := range []string{"\x1b[2J", "\x1b]52;c;ZXZpbA==\x07", "select '\x1b[31m", "\x9b31m", "\xc2\x9b31m", "-- \x1b[H", "select 1\x1b", "a\rb", "a\x00b", "\xff", "select '\xc3'", "select é\xe2\x82", "\x80"} {
		check(t, fake(pg), src)
		out := real.Highlight(src)
		for _, o := range own {
			if o != "" {
				out = strings.ReplaceAll(out, o, "")
			}
		}
		if out != tui.ShowControls(src) || strings.ContainsAny(out, "\x1b\x07") || strings.Contains(out, "\u009b") {
			t.Errorf("%q: %q", src, out)
		}
	}
}

// Success 6 and the probe: an all-empty theme returns the input itself; none keeps bold.
func TestThemes(t *testing.T) {
	h := New(tui.Theme{}, pg)
	src := "select 'a' from t -- x"
	if !h.plain || unsafe.StringData(h.Highlight(src)) != unsafe.StringData(src) {
		t.Errorf("empty theme copied a clean source")
	}
	if got := h.Highlight("a\x1bb"); got != "a\u241bb" {
		t.Errorf("empty theme, control: %q", got)
	}
	if h.Highlight("") != "" {
		t.Error("empty source")
	}
	none, _ := tui.NewTheme("none", true)
	n := New(none, pg)
	if n.plain || n.styles[keyword] != (style{}) || n.styles[header].prefix == "" {
		t.Errorf("none: plain %v, styles %q", n.plain, n.styles)
	}
	mono, _ := tui.NewTheme("monokai", true)
	if New(mono, pg).styles[keyword].prefix == "" {
		t.Error("monokai keyword unstyled")
	}
	only := New(tui.Theme{Keyword: lipgloss.NewStyle().Bold(true)}, pg)
	if got := only.Highlight("select 'a'"); !strings.HasPrefix(got, only.styles[keyword].prefix+"select") || !strings.HasSuffix(got, " 'a'") {
		t.Errorf("keyword only: %q", got)
	}
	if probe(lipgloss.NewStyle().Width(5)) != (style{}) {
		t.Error("a padded style probed as a prefix and suffix")
	}
}

// Success 8: the cap.
func TestCap(t *testing.T) {
	h := fake(pg)
	if out := h.Highlight(strings.Repeat("select 1;", 300<<10/9)); strings.Contains(out, "<k>") {
		t.Error("300 KiB styled")
	}
	if out := h.Highlight(strings.Repeat("select 1;", 255<<10/9)); !strings.Contains(out, "<k>") {
		t.Error("255 KiB unstyled")
	}
	if out := h.Highlight(strings.Repeat("\x1b", maxHighlight+1)); strings.Contains(out, "\x1b") {
		t.Error("over the cap, controls kept")
	}
}

func TestManyMetaLines(t *testing.T) {
	src := strings.Repeat("\\dt\n", 200)
	if got := strings.Count(fake(pg).Highlight(src), "<h>"); got != 200 {
		t.Errorf("%d of 200 meta lines coloured", got)
	}
}
