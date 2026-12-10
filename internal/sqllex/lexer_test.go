package sqllex

import (
	"reflect"
	"strings"
	"testing"
)

func TestDialectFor(t *testing.T) {
	for name, want := range map[string]Dialect{"postgres": Postgres, "postgresql": Postgres, "mysql": MySQL,
		"mariadb": MySQL, "sqlite": SQLite, "SQLite3": SQLite, "oracle": Generic, "": Generic,
		"cockroachdb": Postgres, "tidb": MySQL, "mssql": MSSQL, "clickhouse": Generic} {
		if got := DialectFor(name); got != want {
			t.Errorf("DialectFor(%q) = %v, want %v", name, got, want)
		}
	}
	if (Env{}).terminator() != ";" || (Env{Terminator: "//"}).terminator() != "//" {
		t.Fatal("terminator")
	}
}

func TestIsKeyword(t *testing.T) {
	if !IsKeyword("select") || !IsKeyword("SELECT") || !IsKeyword("SeLeCt") || IsKeyword("orders") || IsKeyword("") {
		t.Fatal("IsKeyword")
	}
	if IsKeyword("ſelect") || IsKeyword(strings.Repeat("a", 30)) { // ASCII folding only; longer than any keyword
		t.Fatal("IsKeyword: non-ASCII or long word")
	}
	if n := testing.AllocsPerRun(10, func() { IsKeyword("where") }); n != 0 {
		t.Errorf("IsKeyword allocates %.0f times", n)
	}
}

type tk struct {
	k Kind
	s string
}

func toks(src string, d Dialect) []tk {
	var out []tk
	for _, t := range Tokenize(src, d) {
		if t.Kind != Space {
			out = append(out, tk{t.Kind, t.Text})
		}
	}
	return out
}

func TestTokenize(t *testing.T) {
	all := []Dialect{Generic, Postgres, MySQL, SQLite}
	cases := []struct {
		src  string
		ds   []Dialect
		want []tk
	}{
		{`\dt`, all, []tk{{Op, `\`}, {Word, "dt"}}},
		{`a\\b`, all, []tk{{Word, "a"}, {Op, `\`}, {Op, `\`}, {Word, "b"}}},
		{`$1 $10 $0`, all, []tk{{Param, "$1"}, {Param, "$10"}, {Param, "$0"}}},
		{`$$ a; $$ $1`, []Dialect{Postgres}, []tk{{String, "$$ a; $$"}, {Param, "$1"}}},
		{`$body$ x $1 $body$`, []Dialect{Postgres}, []tk{{String, "$body$ x $1 $body$"}}},
		{`$$ a; `, []Dialect{Postgres}, []tk{{Error, "$$ a; "}}},
		{`$$`, []Dialect{MySQL}, []tk{{Op, "$"}, {Op, "$"}}},
		{`'it''s'`, all, []tk{{String, `'it''s'`}}},
		{`'a\'b'`, []Dialect{MySQL}, []tk{{String, `'a\'b'`}}},
		{`'a\' b`, []Dialect{Postgres, SQLite, Generic}, []tk{{String, `'a\'`}, {Word, "b"}}},
		{`E'a\'b'`, []Dialect{Postgres}, []tk{{String, `E'a\'b'`}}},
		{`"x;y"`, []Dialect{Postgres, SQLite, Generic}, []tk{{QuotedIdent, `"x;y"`}}},
		{`"x;y"`, []Dialect{MySQL}, []tk{{String, `"x;y"`}}},
		{"`a``b`", all, []tk{{QuotedIdent, "`a``b`"}}},
		{`[a b]`, []Dialect{SQLite}, []tk{{QuotedIdent, "[a b]"}}},
		{`[a]]; b] @p @@rowcount`, []Dialect{MSSQL}, []tk{{QuotedIdent, "[a]]; b]"}, {Param, "@p"}, {Param, "@@rowcount"}}},
		{`$$ a; $$`, []Dialect{Generic}, []tk{{String, "$$ a; $$"}}},
		{`a[1]`, []Dialect{Postgres}, []tk{{Word, "a"}, {Punct, "["}, {Number, "1"}, {Punct, "]"}}},
		{`[a`, []Dialect{SQLite}, []tk{{Error, "[a"}}},
		{`'abc`, all, []tk{{Error, "'abc"}}},
		{"/* a /* b */ c */", []Dialect{Postgres}, []tk{{Comment, "/* a /* b */ c */"}}},
		{"/* a /* b */ c */", []Dialect{MySQL}, []tk{{Comment, "/* a /* b */"}, {Word, "c"}, {Op, "*/"}}},
		{"/* a", all, []tk{{Error, "/* a"}}},
		{"# c\nx", []Dialect{MySQL}, []tk{{Comment, "# c"}, {Word, "x"}}},
		{"# c", []Dialect{Postgres}, []tk{{Op, "#"}, {Word, "c"}}},
		{"-- c\nx", all, []tk{{Comment, "-- c"}, {Word, "x"}}},
		{"1--2", []Dialect{MySQL}, []tk{{Number, "1"}, {Op, "--"}, {Number, "2"}}},
		{"1--2", []Dialect{Postgres}, []tk{{Number, "1"}, {Comment, "--2"}}},
		{"a+--c", []Dialect{SQLite}, []tk{{Word, "a"}, {Op, "+"}, {Comment, "--c"}}},
		{"/*!40014 SET X=0 */;", []Dialect{MySQL}, []tk{{ExecComment, "/*!40014 SET X=0 */"}, {Punct, ";"}}},
		{"/*M!100000 x */", []Dialect{MySQL}, []tk{{ExecComment, "/*M!100000 x */"}}},
		{"/*!40014 x */", []Dialect{Postgres}, []tk{{Comment, "/*!40014 x */"}}},
		{"@v @@global.x :n", []Dialect{MySQL}, []tk{{Param, "@v"}, {Param, "@@global"}, {Punct, "."}, {Word, "x"}, {Param, ":n"}}},
		{":n @a", []Dialect{SQLite}, []tk{{Param, ":n"}, {Param, "@a"}}},
		{"a::int @> b", []Dialect{Postgres}, []tk{{Word, "a"}, {Op, "::"}, {Keyword, "int"}, {Op, "@>"}, {Word, "b"}}},
		{"x:=1", []Dialect{MySQL}, []tk{{Word, "x"}, {Op, ":="}, {Number, "1"}}},
		{"1 1.5 .5 1e10 2E-3 0xFF 1e", all, []tk{{Number, "1"}, {Number, "1.5"}, {Number, ".5"}, {Number, "1e10"}, {Number, "2E-3"}, {Number, "0xFF"}, {Number, "1"}, {Word, "e"}}},
		{"select café_1 from é", all, []tk{{Keyword, "select"}, {Word, "café_1"}, {Keyword, "from"}, {Word, "é"}}},
		{"(a,b);{}", all, []tk{{Punct, "("}, {Word, "a"}, {Punct, ","}, {Word, "b"}, {Punct, ")"}, {Punct, ";"}, {Punct, "{"}, {Punct, "}"}}},
		{"a$b", []Dialect{Postgres}, []tk{{Word, "a$b"}}},
		{"\x00", all, []tk{{Op, "\x00"}}},
	}
	for _, c := range cases {
		for _, d := range c.ds {
			if got := toks(c.src, d); !reflect.DeepEqual(got, c.want) {
				t.Errorf("Tokenize(%q, %v)\n got %v\nwant %v", c.src, d, got, c.want)
			}
		}
	}
}

// TestRoundTrip checks that tokens cover the source exactly, in order.
func TestRoundTrip(t *testing.T) {
	srcs := []string{
		"SELECT 'a;b', \"x\" FROM t -- c\n/* d */ WHERE x = $1;",
		"CREATE FUNCTION f() RETURNS int AS $$ select 1; $$ LANGUAGE sql;",
		"/*!40014 SET FOREIGN_KEY_CHECKS=0 */;\n# dump\nINSERT INTO `t` VALUES (1,'a\\'b');",
		"unterminated 'string", "café ünïcode \xff\xfe bytes", "",
	}
	for _, src := range srcs {
		for d := Generic; d <= SQLite; d++ {
			checkRoundTrip(t, src, d)
		}
	}
}

func checkRoundTrip(t testing.TB, src string, d Dialect) {
	t.Helper()
	var b strings.Builder
	for _, tok := range Tokenize(src, d) {
		if tok.Pos != b.Len() || tok.Text == "" {
			t.Fatalf("%v %q: token %+v at %d", d, src, tok, b.Len())
		}
		b.WriteString(tok.Text)
	}
	if b.String() != src {
		t.Fatalf("%v: round trip %q != %q", d, b.String(), src)
	}
}

func FuzzTokenize(f *testing.F) {
	for _, s := range []string{"select 'a' from t;", "$$ x $$", "/* /* */ */", "`a` [b] \"c\"", "E'\\''"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		for d := Generic; d <= SQLite; d++ {
			checkRoundTrip(t, src, d)
		}
	})
}

func TestLongDollarTag(t *testing.T) {
	long := "$" + strings.Repeat("a", 70) + "$ x $" + strings.Repeat("a", 70) + "$"
	if got := toks(long, Postgres); got[0] != (tk{Op, "$"}) {
		t.Fatalf("a tag past the lookahead must not be a tag: %v", got[0])
	}
	ok := "$" + strings.Repeat("a", 61) + "$ x $" + strings.Repeat("a", 61) + "$"
	if got := toks(ok, Postgres); len(got) != 1 || got[0].k != String {
		t.Fatalf("62-byte tag: %v", got)
	}
}
