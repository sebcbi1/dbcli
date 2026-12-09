package saved

import (
	"slices"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

func TestSubstitute(t *testing.T) {
	pg, my, lite := sqllex.Postgres, sqllex.MySQL, sqllex.SQLite
	for _, c := range []struct {
		d         sqllex.Dialect
		text      string
		args      []string
		want, err string
	}{
		{pg, "SELECT * FROM t LIMIT $1", []string{"5"}, "SELECT * FROM t LIMIT 5", ""},
		{my, "SELECT * FROM t LIMIT $1", []string{"5"}, "SELECT * FROM t LIMIT 5", ""},
		{lite, "SELECT $1+$1", []string{"2"}, "SELECT 2+2", ""},
		{my, `SELECT 'a$1', "a$1", $1`, []string{"x"}, `SELECT 'a$1', "a$1", x`, ""},
		{pg, `SELECT 'a$1', "a$1", $1`, []string{"x"}, `SELECT 'a$1', "a$1", x`, ""},
		{pg, "SELECT 1 -- $1\n/* $1 */", nil, "SELECT 1 -- $1\n/* $1 */", ""},
		{my, "SELECT 1 # $1", nil, "SELECT 1 # $1", ""},
		{pg, "SELECT $$ SELECT $1 $$, $f$ x $1 $f$, $1", []string{"9"}, "SELECT $$ SELECT $1 $$, $f$ x $1 $f$, 9", ""},
		{my, "SELECT 1 /*!50000 LIMIT $1 */", []string{"3"}, "SELECT 1 /*!50000 LIMIT 3 */", ""},
		{pg, "SELECT $10", []string{"x"}, "", "placeholder $10 is not supported, use $1 to $9"},
		{pg, "SELECT $0", nil, "", "placeholder $0 is not supported, use $1 to $9"},
		{pg, "SELECT $01", nil, "", "placeholder $01 is not supported, use $1 to $9"},
		{pg, "SELECT $1x, a$1", nil, "SELECT $1x, a$1", ""},
		{my, "SELECT $3", []string{"a", "b", "c"}, "SELECT c", ""},
		{my, "SELECT $3", []string{"a"}, "", "takes 3 arguments, got 1"},
		{my, "SELECT $1, $2", []string{"$2", "b"}, "SELECT $2, b", ""},
		{my, "SELECT '$1'", []string{""}, "", "takes 0 arguments, got 1"},
		{my, "SELECT $1", nil, "", "takes 1 argument, got 0"},
		{my, "SELECT $1", []string{""}, "SELECT ", ""},
		{my, "SELECT $1", []string{`5; DROP TABLE t \ '`}, `SELECT 5; DROP TABLE t \ '`, ""},
	} {
		got, err := Substitute(c.text, c.args, c.d)
		gotErr := ""
		if err != nil {
			gotErr = err.Error()
			for _, a := range append([]string{c.text}, c.args...) {
				if len(a) > 2 && strings.Contains(gotErr, a) {
					t.Errorf("%q: error %q leaks %q", c.text, gotErr, a)
				}
			}
		}
		if got != c.want || gotErr != c.err {
			t.Errorf("Substitute(%q, %q) = %q, %q; want %q, %q", c.text, c.args, got, gotErr, c.want, c.err)
		}
	}
}

func TestSplitArgs(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
		err  bool
	}{
		{"a b\tc", []string{"a", "b", "c"}, false},
		{"  ", nil, false},
		{`'a b'`, []string{"a b"}, false},
		{`"a b"`, []string{"a b"}, false},
		{`"a\"b" "c\\d" "e\f"`, []string{`a"b`, `c\d`, `e\f`}, false},
		{`'a\b'`, []string{`a\b`}, false},
		{`\ x`, []string{" x"}, false},
		{`'' ""`, []string{"", ""}, false},
		{`a'b c'd`, []string{"ab cd"}, false},
		{`'x`, nil, true},
		{`"x`, nil, true},
		{`a\`, []string{`a\`}, false},
	} {
		got, err := splitArgs(c.in)
		if (err != nil) != c.err || !slices.Equal(got, c.want) {
			t.Errorf("splitArgs(%q) = %q, %v", c.in, got, err)
		}
	}
}
