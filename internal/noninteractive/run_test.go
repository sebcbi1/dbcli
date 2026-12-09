package noninteractive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// fake records what it is sent; a statement's text picks what it writes and returns.
type fake struct {
	sent []sqllex.Stmt
	opts []output.Options
	out  map[string]string
	errs map[string]error
	bad  string // a statement starting with it fails
	res  execute.Result
}

func (f *fake) Run(_ context.Context, s sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error) {
	f.sent = append(f.sent, s)
	f.opts = append(f.opts, o)
	if s.Meta {
		return execute.Result{}, safety.ErrNotSQL
	}
	if text, ok := f.out[s.Text]; ok {
		if _, err := io.WriteString(w, text); err != nil {
			return execute.Result{}, err
		}
	}
	if f.bad != "" && strings.HasPrefix(s.Text, f.bad) {
		return execute.Result{}, errors.New("syntax error")
	}
	return f.res, f.errs[s.Text]
}

func (f *fake) texts() []string {
	var t []string
	for _, s := range f.sent {
		t = append(t, s.Text)
	}
	return t
}

type run struct {
	code           int
	stdout, stderr string
}

func start(t *testing.T, f *fake, in Input, edit func(*Deps)) run {
	t.Helper()
	var out, errb bytes.Buffer
	d := Deps{Runner: f, Output: output.Options{Format: output.FormatTable}, Stdout: &out, Stderr: &errb}
	if edit != nil {
		edit(&d)
	}
	code := Run(context.Background(), in, d)
	return run{code, out.String(), errb.String()}
}

func cmd(s string) Input   { return Input{Command: s, HasCommand: true} }
func stdin(s string) Input { return Input{Stdin: strings.NewReader(s)} }

func TestStopAtFirstError(t *testing.T) {
	f := &fake{errs: map[string]error{"select 2": errors.New("no such table: x")}}
	r := start(t, f, stdin("select 1;\n\nselect 2;\nselect 3;\n"), nil)
	if r.code != 1 {
		t.Errorf("code = %d, want 1", r.code)
	}
	if got := f.texts(); len(got) != 2 {
		t.Errorf("sent %q, want the first two", got)
	}
	if want := "ERROR: statement 2, line 3: no such table: x\n"; r.stderr != want {
		t.Errorf("stderr = %q, want %q", r.stderr, want)
	}
}

func TestExitCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
	}{
		{nil, 0},
		{execute.ErrInterrupted, 130},
		{context.Canceled, 130},
		{execute.ErrConnLost, 3},
		{safety.ErrReadOnly, 1},
		{safety.ErrDeclined, 1},
		{errors.New("syntax error"), 1},
	} {
		f := &fake{errs: map[string]error{"x": c.err}}
		if r := start(t, f, cmd("x"), nil); r.code != c.code {
			t.Errorf("%v: code = %d, want %d", c.err, r.code, c.code)
		}
	}
}

// A statement that ended normally after SIGINT prints the note and stops the script with 130.
func TestInterruptedButFinished(t *testing.T) {
	f := &fake{res: execute.Result{Interrupted: true}}
	r := start(t, f, cmd("select sleep(5); select 2"), nil)
	if r.code != 130 || len(f.sent) != 1 || !strings.Contains(r.stderr, execute.InterruptedNote) {
		t.Fatalf("%+v, sent %q", r, f.texts())
	}
}

func TestCommandWinsOverStdin(t *testing.T) {
	f := &fake{}
	start(t, f, Input{Command: "a; b", HasCommand: true, Stdin: strings.NewReader("c;")}, nil)
	if got := strings.Join(f.texts(), ","); got != "a,b" {
		t.Errorf("sent %q", got)
	}
}

func TestOpenRefused(t *testing.T) {
	f := &fake{}
	r := start(t, f, stdin("select 1;\nselect 'abc"), nil)
	if r.code != 1 || len(f.sent) != 1 {
		t.Fatalf("code %d, sent %q", r.code, f.texts())
	}
	if want := "ERROR: unterminated string, comment or block at line 2\n"; r.stderr != want {
		t.Errorf("stderr = %q", r.stderr)
	}
}

func TestReadError(t *testing.T) {
	r := start(t, &fake{}, Input{Stdin: iotest.ErrReader(errors.New("boom"))}, nil)
	if r.code != 1 || !strings.Contains(r.stderr, "reading input: boom") {
		t.Errorf("%+v", r)
	}
}

func TestMeta(t *testing.T) {
	t.Run("no handler", func(t *testing.T) {
		f := &fake{}
		r := start(t, f, stdin("select 1;\n\\dt\nselect 2;"), nil)
		if r.code != 1 || len(f.sent) != 1 || r.stderr != "ERROR: line 2: meta-commands are not available in this mode\n" {
			t.Errorf("%+v sent %q", r, f.texts())
		}
	})
	t.Run("handler and quit", func(t *testing.T) {
		f := &fake{}
		var lines []string
		meta := func(_ context.Context, line string, w io.Writer) (bool, string, error) {
			lines = append(lines, line)
			if line == `\dt` {
				io.WriteString(w, "tables\n")
			}
			return line == `\q`, "", nil
		}
		r := start(t, f, stdin("\\dt\n\\q\nselect 2;"), func(d *Deps) { d.Meta = meta })
		if r.code != 0 || len(f.sent) != 0 || strings.Join(lines, ",") != `\dt,\q` {
			t.Errorf("%+v lines %q sent %q", r, lines, f.texts())
		}
		if r.stdout != "tables\n" {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	t.Run("quit and runSQL", func(t *testing.T) {
		meta := func(context.Context, string, io.Writer) (bool, string, error) { return true, "select 1", nil }
		r := start(t, &fake{}, cmd(`\q`), func(d *Deps) { d.Meta = meta })
		if r.code != 1 || !strings.Contains(r.stderr, "line 1:") {
			t.Errorf("%+v", r)
		}
	})
	t.Run("unknown command", func(t *testing.T) {
		meta := func(_ context.Context, line string, _ io.Writer) (bool, string, error) {
			return false, "", errors.New(`unknown command \x`)
		}
		r := start(t, &fake{}, stdin("\n\n\\x"), func(d *Deps) { d.Meta = meta })
		if r.code != 1 || r.stderr != "ERROR: line 3: unknown command \\x\n" {
			t.Errorf("%+v", r)
		}
	})
}

func TestRunSQL(t *testing.T) {
	saved := func(sql string) Meta {
		return func(context.Context, string, io.Writer) (bool, string, error) { return false, sql, nil }
	}
	t.Run("split with semicolons after DELIMITER", func(t *testing.T) {
		f := &fake{}
		in := stdin("DELIMITER //\n\\n q\nselect 3//\n")
		r := start(t, f, in, func(d *Deps) { d.Env = sqllex.Env{Dialect: sqllex.MySQL}; d.Meta = saved("select 1; select 2") })
		if r.code != 0 || strings.Join(f.texts(), ",") != "select 1,select 2,select 3" {
			t.Errorf("%+v sent %q", r, f.texts())
		}
	})
	t.Run("first failure names the meta line", func(t *testing.T) {
		f := &fake{errs: map[string]error{"select 1": errors.New("bad")}}
		r := start(t, f, stdin("select 0;\n\\n q\nselect 3;"), func(d *Deps) { d.Meta = saved("select 1; select 2") })
		if r.code != 1 || r.stderr != "ERROR: line 2: bad\n" || len(f.sent) != 2 {
			t.Errorf("%+v sent %q", r, f.texts())
		}
	})
	t.Run("meta line goes to the runner", func(t *testing.T) {
		f := &fake{}
		calls := 0
		meta := func(context.Context, string, io.Writer) (bool, string, error) {
			calls++
			return false, "\\dt\n", nil
		}
		r := start(t, f, cmd(`\n q`), func(d *Deps) { d.Meta = meta })
		if r.code != 1 || calls != 1 || len(f.sent) != 1 || !f.sent[0].Meta || !strings.Contains(r.stderr, safety.ErrNotSQL.Error()) {
			t.Errorf("%+v calls %d sent %q", r, calls, f.texts())
		}
	})
	t.Run("open text", func(t *testing.T) {
		f := &fake{}
		r := start(t, f, cmd(`\n q`), func(d *Deps) { d.Meta = saved("select 'x") })
		if r.code != 1 || len(f.sent) != 0 || !strings.Contains(r.stderr, "line 1: unterminated") {
			t.Errorf("%+v", r)
		}
	})
}

func TestOptions(t *testing.T) {
	for _, c := range []struct {
		format output.Format
		footer bool
	}{
		{output.FormatTable, true}, {output.FormatFancyGrid, true}, {output.FormatCSV, false},
		{output.FormatJSON, false}, {output.FormatVertical, false},
	} {
		f := &fake{}
		start(t, f, cmd(`select 1 \G`), func(d *Deps) {
			d.Output.Format, d.Output.RowLimit, d.Output.Footer = c.format, 1000, !c.footer
		})
		o := f.opts[0]
		if o.RowLimit != 0 || o.Footer != c.footer || o.Format != c.format {
			t.Errorf("%v: %+v", c.format, o)
		}
		if !f.sent[0].Vertical {
			t.Error("Vertical not passed through")
		}
	}
}

func TestVerbose(t *testing.T) {
	out := map[string]string{"select 1": "1\n"}
	res := execute.Result{Kind: execute.Command, Verb: "INSERT", Affected: 3}
	quiet := start(t, &fake{out: out, res: res}, cmd("select 1"), nil)
	if quiet.stderr != "" || quiet.stdout != "1\n" {
		t.Errorf("quiet: %+v", quiet)
	}
	loud := start(t, &fake{out: out, res: res}, cmd("select 1"), func(d *Deps) { d.Verbose = true })
	if loud.stdout != quiet.stdout || loud.stderr != "OK, 3 rows affected\nTime: 0.000s\n" {
		t.Errorf("verbose: %+v", loud)
	}
}

func TestSeparators(t *testing.T) {
	out := map[string]string{"a": "A\n", "b": "B\n", "c": "C\n"}
	for _, c := range []struct {
		format output.Format
		want   string
	}{
		{output.FormatTable, "A\n\nB\n\nC\n"},
		{output.FormatVertical, "A\n\nB\n\nC\n"},
		{output.FormatCSV, "A\nB\nC\n"},
	} {
		// "x" writes nothing (a command), so it adds no blank line.
		r := start(t, &fake{out: out}, cmd("a; x; b; c"), func(d *Deps) { d.Output.Format = c.format })
		if r.stdout != c.want {
			t.Errorf("%v: stdout %q, want %q", c.format, r.stdout, c.want)
		}
	}
}

func TestLineNumbers(t *testing.T) {
	for _, c := range []struct {
		name, src string
		env       sqllex.Env
		line      int
	}{
		{"leading comments", "/* a\n b */\n-- c\n\nbad;", sqllex.Env{}, 5},
		{"comment-only statement", "select 1;\n-- only a comment;\n\nbad;", sqllex.Env{}, 4},
		{"multi-line statement", "select\n1\n;\n  bad\n  more;", sqllex.Env{}, 4},
		{"delimiter block", "DELIMITER //\ncreate procedure p()\nbegin\n select 1;\nend//\nDELIMITER ;\nbad;",
			sqllex.Env{Dialect: sqllex.MySQL}, 7},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := start(t, &fake{bad: "bad"}, stdin(c.src), func(d *Deps) { d.Env = c.env })
			if want := fmt.Sprintf("line %d:", c.line); r.code != 1 || !strings.Contains(r.stderr, want) {
				t.Errorf("stderr %q, want %q", r.stderr, want)
			}
		})
	}
}

func TestLineCounterLong(t *testing.T) {
	// Many statements: the counter drops the newlines it has passed.
	src := strings.Repeat("select 1;\n", 5000) + "bad;"
	r := start(t, &fake{bad: "bad"}, stdin(src), nil)
	if !strings.Contains(r.stderr, "statement 5001, line 5001:") {
		t.Errorf("stderr %q", r.stderr)
	}
	c := &lineCounter{r: strings.NewReader("a\nb\nc\n")}
	io.ReadAll(c)
	if c.at(0) != 1 || c.at(2) != 2 || len(c.nl) != 2 || c.at(5) != 3 {
		t.Errorf("at: %+v", c)
	}
}

func TestOutputFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.csv")
	if err := os.WriteFile(path, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fake{out: map[string]string{"a": "A\n"}, errs: map[string]error{"bad": errors.New("x")}}
	r := start(t, f, cmd("bad; a"), func(d *Deps) { d.Dest = path })
	if b, _ := os.ReadFile(path); r.code != 1 || string(b) != "keep" {
		t.Fatalf("existing file changed: %q code %d", b, r.code)
	}

	fresh := filepath.Join(dir, "new.csv")
	r = start(t, f, cmd("a; a"), func(d *Deps) { d.Dest = fresh; d.Output.Format = output.FormatCSV })
	b, err := os.ReadFile(fresh)
	if err != nil || r.code != 0 || string(b) != "A\nA\n" || r.stdout != "" {
		t.Fatalf("file %q err %v %+v", b, err, r)
	}
	if st, _ := os.Stat(fresh); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode().Perm())
	}
}

func TestOutputFilePlain(t *testing.T) {
	f := &fake{}
	st := output.Styles{Header: output.Styles{}.Header.Bold(true)}
	start(t, f, cmd("a"), func(d *Deps) {
		d.Dest = filepath.Join(t.TempDir(), "o")
		d.Output.Styles, d.Output.Terminal, d.Output.Width = st, true, 80
	})
	if o := f.opts[0]; o.Terminal || o.Width != 0 || o.Styles.Header.GetBold() {
		t.Errorf("file options keep terminal settings: %+v", o)
	}
}

func TestOutputFileError(t *testing.T) {
	f := &fake{out: map[string]string{"a": "A\n"}}
	r := start(t, f, cmd("a"), func(d *Deps) { d.Dest = filepath.Join(t.TempDir(), "no", "dir") })
	if r.code != 1 || !strings.Contains(r.stderr, "statement 1, line 1:") {
		t.Errorf("%+v", r)
	}
}

func TestPager(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs cat")
	}
	f := &fake{out: map[string]string{"a": "A\n"}}
	// A short result through a pager command goes to the process stdout, not
	// Deps.Stdout; what is checked is that each statement opens and closes one.
	r := start(t, f, cmd("a; a"), func(d *Deps) { d.Pager = "cat"; d.Output.Terminal = true })
	if r.code != 0 || r.stdout != "" {
		t.Errorf("%+v", r)
	}
	r = start(t, f, cmd("a"), func(d *Deps) { d.Pager = "no-such-pager-dbcli"; d.Output.Terminal = true })
	if r.code != 0 || r.stderr != "" { // printed without a pager (to the process stdout); cmd/dbcli warned at start
		t.Errorf("missing pager: %+v", r)
	}
	r = start(t, f, cmd("a"), func(d *Deps) { d.Pager = "viewer"; d.Output.Terminal = true })
	if r.stdout != "A\n" {
		t.Errorf("viewer means print: %+v", r)
	}
}

// Ctrl-C while the splitter waits on a pipe that never writes ends the run with 130.
func TestCancelWhileReading(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var errb bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- Run(ctx, Input{Stdin: pr}, Deps{Runner: &fake{}, Stdout: io.Discard, Stderr: &errb})
	}()
	cancel()
	select {
	case code := <-done:
		if code != 130 {
			t.Fatalf("code %d, stderr %q", code, errb.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run still blocked on stdin")
	}
}
