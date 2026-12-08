package sqllex

import (
	"reflect"
	"strings"
	"testing"
)

func TestContextAt(t *testing.T) {
	pg, my, lite := Env{Dialect: Postgres}, Env{Dialect: MySQL}, Env{Dialect: SQLite}
	// | marks the cursor.
	cases := []struct {
		src  string
		env  Env
		want Context
	}{
		{"select * from us|", pg, Context{Prefix: "us", PrefixStart: 14, PrevKeyword: "FROM", StmtStart: 0, StmtEnd: 16}},
		{"select | from orders", pg, Context{PrefixStart: 7, PrevKeyword: "SELECT", StmtStart: 0, StmtEnd: 19}},
		{"select 'é', ü|", pg, Context{Prefix: "ü", PrefixStart: 13, PrevKeyword: "SELECT", StmtStart: 0, StmtEnd: 15}},
		{`select * from "us|`, pg, Context{Prefix: "us", PrefixStart: 14, PrefixQuote: '"', PrevKeyword: "FROM", StmtEnd: 17}},
		{`select * from "a""b|`, lite, Context{Prefix: `a"b`, PrefixStart: 14, PrefixQuote: '"', PrevKeyword: "FROM", StmtEnd: 19}},
		{"select * from `us|", my, Context{Prefix: "us", PrefixStart: 14, PrefixQuote: '`', PrevKeyword: "FROM", StmtEnd: 17}},
		{"select * from [us|", lite, Context{Prefix: "us", PrefixStart: 14, PrefixQuote: '[', PrevKeyword: "FROM", StmtEnd: 17}},
		{`select * from "us|`, my, Context{PrefixStart: 17, InString: true, StmtEnd: 17}},
		{`select a."b|`, pg, Context{Prefix: "b", PrefixStart: 9, PrefixQuote: '"', Qualifier: []string{"a"}, PrevKeyword: "SELECT", StmtEnd: 11}},
		{`select s."T".c| from x`, pg, Context{Prefix: "c", PrefixStart: 13, Qualifier: []string{"s", "T"}, PrevKeyword: "SELECT", StmtEnd: 21}},
		{"select a.|", pg, Context{PrefixStart: 9, Qualifier: []string{"a"}, PrevKeyword: "SELECT", StmtEnd: 9}},
		{"select 'ab|", pg, Context{PrefixStart: 10, InString: true, StmtEnd: 10}},
		{"select $$ab|", pg, Context{PrefixStart: 11, InString: true, StmtEnd: 11}},
		{"select 1 -- no|", pg, Context{PrefixStart: 14, InComment: true, StmtEnd: 14}},
		{"select /* x| */ 1", pg, Context{PrefixStart: 11, InComment: true, StmtEnd: 16}},
		{"select /* x */|", pg, Context{PrefixStart: 14, PrevKeyword: "SELECT", StmtEnd: 14}},
		// Statement ownership around a terminator.
		{"select 1|; select 2", pg, Context{PrefixStart: 8, PrevKeyword: "SELECT", StmtEnd: 8}},
		{"select 1 |; select 2", pg, Context{PrefixStart: 9, PrevKeyword: "SELECT", StmtEnd: 9}},
		{"select 1;| select 2", pg, Context{PrefixStart: 9, StmtStart: 9, StmtEnd: 18}},
		{"select 1; sel|", pg, Context{Prefix: "sel", PrefixStart: 10, StmtStart: 10, StmtEnd: 13}},
		{"select 1; from x where |", pg, Context{PrefixStart: 23, PrevKeyword: "WHERE", StmtStart: 10, StmtEnd: 23}},
		{"select 1;|", pg, Context{PrefixStart: 9, StmtStart: 9, StmtEnd: 9}},
		{"select 1; -- c|", pg, Context{PrefixStart: 14, InComment: true, StmtStart: 14, StmtEnd: 14}},
		{"DELIMITER //\nselect 1; fr|//", my, Context{Prefix: "fr", PrefixStart: 23, PrevKeyword: "SELECT", StmtStart: 13, StmtEnd: 25}},
		{"|", pg, Context{}},
	}
	for _, c := range cases {
		off := strings.Index(c.src, "|")
		src := c.src[:off] + c.src[off+1:]
		if got := ContextAt(src, off, c.env); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ContextAt(%q)\n got %+v\nwant %+v", c.src, got, c.want)
		}
	}
	if got := ContextAt("ab", 99, pg); got.Prefix != "ab" {
		t.Errorf("cursor past the end: %+v", got)
	}
}
