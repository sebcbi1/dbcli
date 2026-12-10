package sqllex

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
)

var update = flag.Bool("update", false, "rewrite the corpus .want files")

func split(t testing.TB, r io.Reader, env Env) []Stmt {
	t.Helper()
	return drain(t, NewSplitter(r, env))
}

func drain(t testing.TB, sp *Splitter) []Stmt {
	t.Helper()
	var out []Stmt
	for {
		st, err := sp.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, st)
	}
}

func show(st Stmt) string {
	s := strconv.Quote(st.Text)
	for _, f := range []struct {
		on   bool
		name string
	}{{st.Meta, "meta"}, {st.Vertical, "vertical"}, {st.Unterminated, "unterminated"}, {st.Open, "open"}} {
		if f.on {
			s += " " + f.name
		}
	}
	return s
}

func shows(sts []Stmt) []string {
	var out []string
	for _, st := range sts {
		out = append(out, show(st))
	}
	return out
}

func TestSplit(t *testing.T) {
	pg, my, lite, gen := Env{Dialect: Postgres}, Env{Dialect: MySQL}, Env{Dialect: SQLite}, Env{}
	ora := Env{Dialect: Oracle}
	cases := []struct {
		src  string
		envs []Env
		want []string
	}{
		{"SELECT 1; SELECT 2", []Env{pg, my, lite, gen}, []string{`"SELECT 1"`, `"SELECT 2" unterminated`}},
		{`SELECT 'a;b'; SELECT "x;y"`, []Env{pg, my, lite, gen}, []string{`"SELECT 'a;b'"`, `"SELECT \"x;y\"" unterminated`}},
		{"SELECT $$a;b$$; SELECT $t$ ; $t$;", []Env{pg}, []string{`"SELECT $$a;b$$"`, `"SELECT $t$ ; $t$"`}},
		{"SELECT 1;", []Env{pg}, []string{`"SELECT 1"`}},
		{"SELECT 1 \\G", []Env{my}, []string{`"SELECT 1" vertical`}},
		{"SELECT 1 \\gx  \nSELECT 2\\g", []Env{pg}, []string{`"SELECT 1" vertical`, `"SELECT 2"`}},
		{"SELECT 1 \\g file", []Env{pg}, []string{`"SELECT 1 \\g file" unterminated`}},
		{"SELECT 1 \\gexec", []Env{pg}, []string{`"SELECT 1 \\gexec" unterminated`}},
		{"DELIMITER //\nSELECT 1//\nDELIMITER ;\nSELECT 2;", []Env{my}, []string{`"DELIMITER //" meta`, `"SELECT 1"`, `"DELIMITER ;" meta`, `"SELECT 2"`}},
		{"delimiter $$\r\nSELECT 1;2$$", []Env{my}, []string{`"delimiter $$" meta`, `"SELECT 1;2"`}},
		{"DELIMITER //", []Env{pg}, []string{`"DELIMITER //" unterminated`}},
		{"  \\dt;\n\\x \\G\nSELECT 1", []Env{pg}, []string{`"\\dt;" meta`, `"\\x \\G" meta`, `"SELECT 1" unterminated`}},
		{"SELECT 1 \\ 2;", []Env{pg}, []string{`"SELECT 1 \\ 2"`}},
		{"; ;; -- only a comment\n/* x */;", []Env{pg}, nil},
		{"/* c */ SELECT 1 /* d */ ;", []Env{pg}, []string{`"SELECT 1 /* d */"`}},
		{"SELECT 'a", []Env{pg}, []string{`"SELECT 'a" open`}},
		{"SELECT 1 /* x", []Env{pg}, []string{`"SELECT 1 /* x" open`}},
		{"CREATE TRIGGER t BEGIN SELECT 1; END", []Env{lite}, []string{`"CREATE TRIGGER t BEGIN SELECT 1; END" unterminated`}},
		{"CREATE TRIGGER t BEGIN SELECT 1;", []Env{lite}, []string{`"CREATE TRIGGER t BEGIN SELECT 1;" open`}},
		{"CREATE TRIGGER t BEGIN SELECT 1; END; x", []Env{pg}, []string{`"CREATE TRIGGER t BEGIN SELECT 1"`, `"END"`, `"x" unterminated`}},
		{"BEGIN; SELECT 1;", []Env{lite}, []string{`"BEGIN"`, `"SELECT 1"`}},
		{"CREATE PROCEDURE p() BEGIN ATOMIC SELECT 1; END;", []Env{pg}, []string{`"CREATE PROCEDURE p() BEGIN ATOMIC SELECT 1; END"`}},
		{"CREATE FUNCTION f() BEGIN SELECT 1; END;", []Env{pg}, []string{`"CREATE FUNCTION f() BEGIN SELECT 1"`, `"END"`}},
		{"/*!40014 SET FOREIGN_KEY_CHECKS=0 */;", []Env{my}, []string{`"/*!40014 SET FOREIGN_KEY_CHECKS=0 */"`}},
		// Oracle: a PL/SQL block ends only at a line holding "/" (SQL*Plus); the block keeps its last ";".
		{"SELECT 1 FROM dual; SELECT 2 FROM dual", []Env{ora}, []string{`"SELECT 1 FROM dual"`, `"SELECT 2 FROM dual" unterminated`}},
		{"BEGIN x; END;\n/\nSELECT 1 FROM dual;", []Env{ora}, []string{`"BEGIN x; END;"`, `"SELECT 1 FROM dual"`}},
		{"declare n number; begin n := 1; end;\n/", []Env{ora}, []string{`"declare n number; begin n := 1; end;"`}},
		{"CREATE OR REPLACE PROCEDURE p AS BEGIN NULL; END;\n  /  \n", []Env{ora}, []string{`"CREATE OR REPLACE PROCEDURE p AS BEGIN NULL; END;"`}},
		{"CREATE PACKAGE p AS PROCEDURE x; END p;\n/", []Env{ora}, []string{`"CREATE PACKAGE p AS PROCEDURE x; END p;"`}},
		{"BEGIN x; END;", []Env{ora}, []string{`"BEGIN x; END;" unterminated`}},
		{"SELECT 1 FROM dual\n/\n/\n", []Env{ora}, []string{`"SELECT 1 FROM dual"`}},
		{"SELECT 4\n/ 2 FROM dual;", []Env{ora}, []string{`"SELECT 4\n/ 2 FROM dual"`}},
		{"SELECT q'[a;b]', Nq'{c'd}' FROM dual; SELECT 1 FROM dual", []Env{ora}, []string{`"SELECT q'[a;b]', Nq'{c'd}' FROM dual"`, `"SELECT 1 FROM dual" unterminated`}},
		{"SELECT q'!x", []Env{ora}, []string{`"SELECT q'!x" open`}},
		{"CREATE TABLE t (a int); SELECT 1 FROM dual;", []Env{ora}, []string{`"CREATE TABLE t (a int)"`, `"SELECT 1 FROM dual"`}},
	}
	for _, c := range cases {
		for _, env := range c.envs {
			if got := shows(checkSplit(t, c.src, env)); !reflect.DeepEqual(got, c.want) {
				t.Errorf("split(%q, %v)\n got %v\nwant %v", c.src, env.Dialect, got, c.want)
			}
		}
	}
}

func TestSplitterEnv(t *testing.T) {
	sp := NewStringSplitter("DELIMITER //\nSELECT 1//", Env{Dialect: MySQL})
	sp.Next()
	if got := sp.Env(); got.Terminator != "//" {
		t.Fatalf("Env after DELIMITER: %+v", got)
	}
	// The session keeps the terminator across inputs.
	got := shows(split(t, strings.NewReader("SELECT 1; SELECT 2//"), sp.Env()))
	if !reflect.DeepEqual(got, []string{`"SELECT 1; SELECT 2"`}) {
		t.Fatal(got)
	}
}

func TestComplete(t *testing.T) {
	env := Env{Dialect: Postgres}
	for src, want := range map[string]bool{
		"SELECT 1;": true, "SELECT 1\\G": true, "\\dt": true, "SELECT 1; -- done": true,
		"SELECT 1": false, "SELECT 'a;": false, "": false, "SELECT 1; SELECT 2": false, "  ": false,
	} {
		if got := Complete(src, env); got != want {
			t.Errorf("Complete(%q) = %v", src, got)
		}
	}
}

func TestReadError(t *testing.T) {
	boom := errors.New("boom")
	sp := NewSplitter(io.MultiReader(strings.NewReader("SELECT 1"), iotest.ErrReader(boom)), Env{})
	if _, err := sp.Next(); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

// TestCorpus checks each testdata/<dialect>/<name>.sql against <name>.want,
// the token round trip, the offsets and byte-at-a-time streaming.
func TestCorpus(t *testing.T) {
	files, _ := filepath.Glob("testdata/*/*.sql")
	if len(files) == 0 {
		t.Fatal("no corpus")
	}
	for _, f := range files {
		t.Run(f, func(t *testing.T) {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			env := Env{Dialect: DialectFor(filepath.Base(filepath.Dir(f)))}
			sts := checkSplit(t, string(src), env)
			got := strings.Join(shows(sts), "\n") + "\n"
			want := strings.TrimSuffix(f, ".sql") + ".want"
			if *update {
				os.WriteFile(want, []byte(got), 0o644)
			}
			w, _ := os.ReadFile(want)
			if got != string(w) {
				t.Errorf("got\n%s\nwant\n%s", got, w)
			}
		})
	}
}

// checkSplit asserts the properties every input must have and returns the statements.
func checkSplit(t testing.TB, src string, env Env) []Stmt {
	t.Helper()
	checkRoundTrip(t, src, env.Dialect)
	whole := split(t, strings.NewReader(src), env)
	last := 0
	for _, st := range whole {
		if st.Start < last || st.End < st.Start || st.End > len(src) || src[st.Start:st.End] != st.Text {
			t.Fatalf("%q: bad offsets %+v", src, st)
		}
		last = st.End
	}
	if bytewise := split(t, iotest.OneByteReader(strings.NewReader(src)), env); !reflect.DeepEqual(bytewise, whole) {
		t.Fatalf("%q: streaming differs\n got %v\nwant %v", src, shows(bytewise), shows(whole))
	}
	if inPlace := drain(t, NewStringSplitter(src, env)); !reflect.DeepEqual(inPlace, whole) {
		t.Fatalf("%q: NewStringSplitter differs\n got %v\nwant %v", src, shows(inPlace), shows(whole))
	}
	return whole
}

func FuzzSplit(f *testing.F) {
	for _, s := range []string{"SELECT 1; SELECT 'a;b'", "DELIMITER //\nx//", "$$;$$;", "\\dt\nx \\G\n",
		"CREATE TRIGGER t BEGIN x; END;", "/*!1 x */;", "CREATE FUNCTION f() BEGIN ATOMIC x; END;"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for d := Generic; d <= SQLite; d++ {
			checkSplit(t, src, Env{Dialect: d})
		}
	})
}

func BenchmarkSplit(b *testing.B) {
	var sb strings.Builder
	for i := 0; sb.Len() < 10<<20; i++ {
		fmt.Fprintf(&sb, "INSERT INTO t VALUES (%d, 'it''s; %d', $$x;y$$); -- note %d\n/* block; */ SELECT * FROM t WHERE id = %d;\n", i, i, i, i)
	}
	src := sb.String()
	b.Run("reader", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		for b.Loop() {
			split(b, strings.NewReader(src), Env{Dialect: Postgres})
		}
	})
	b.Run("string", func(b *testing.B) {
		b.SetBytes(int64(len(src)))
		for b.Loop() {
			drain(b, NewStringSplitter(src, Env{Dialect: Postgres}))
		}
	})
}

// TestStreamingPeek covers tokens that end where scan still looks past them.
func TestStreamingPeek(t *testing.T) {
	for _, c := range []struct {
		src string
		d   Dialect
	}{
		{strings.Repeat("1", 63) + "e5;", Postgres},
		{strings.Repeat("1", 62) + "e+5;", Postgres},
		{"x" + strings.Repeat("+", 62) + "--c\n;", MySQL},
		{"x" + strings.Repeat("+", 62) + "/* c */;", Postgres},
		{strings.Repeat("a", 62) + "é;", SQLite},
		{strings.Repeat(" ", 62) + "E'a\\'';", Postgres},
	} {
		checkSplit(t, c.src, Env{Dialect: c.d})
	}
}
