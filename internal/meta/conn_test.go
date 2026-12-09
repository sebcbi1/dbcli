package meta

import (
	"context"
	"errors"
	"testing"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
)

func TestConnect(t *testing.T) {
	in := config.Settings{Driver: "postgres", Host: "h", Port: 5, User: "ann", Password: "pw", Database: "db", ReadOnly: true}
	with := func(f func(*config.Settings)) config.Settings { s := in; f(&s); return s }
	for _, c := range []struct {
		driver, line string
		want         config.Settings
		err          string
	}{
		{"postgres", `\c`, in, ""},
		{"postgres", `\connect other`, with(func(s *config.Settings) { s.Database = "other" }), ""},
		{"postgres", `\c "my db" bob`, with(func(s *config.Settings) { s.Database, s.User, s.Password = "my db", "bob", "" }), ""},
		{"mysql", `\c other ann`, with(func(s *config.Settings) { s.Database = "other" }), ""}, // same user keeps the password
		{"sqlite", `\c /tmp/x.db`, with(func(s *config.Settings) { s.Database = "/tmp/x.db" }), ""},
		{"sqlite", `\c x.db bob`, config.Settings{}, `\c: SQLite has no users. usage: \c [database [user]]`},
		{"postgres", `\c ""`, config.Settings{}, `\c: empty name. usage: \c [database [user]]`},
		{"postgres", `\c a b c`, config.Settings{}, `\c: too many arguments. usage: \c [database [user]]`},
	} {
		h := New(Deps{Driver: c.driver})
		_, res, ok, err := do(t, h, nil, c.line)
		if !ok || fmtErr(err) != c.err {
			t.Errorf("%s %s: %v", c.driver, c.line, err)
			continue
		}
		if err != nil {
			continue
		}
		before := in
		got, again := res.Reconnect(in), res.Reconnect(in)
		if got != c.want || again != got || in != before {
			t.Errorf("%s %s: got %+v, want %+v", c.driver, c.line, got, c.want)
		}
	}
}

func TestDatabases(t *testing.T) {
	list := func(dbs ...string) func(context.Context) ([]string, error) {
		return func(context.Context) ([]string, error) { return dbs, nil }
	}
	for _, c := range []struct {
		driver, current string
		dbs             func(context.Context) ([]string, error)
		want, err       string
	}{
		{"postgres", "b", list("a", "b"), "Name,Current\na,\nb,*\n", ""},
		{"mysql", "", list("a"), "Name,Current\na,\n", ""},
		{"sqlite", "/x/my.db", list("main"), "Name,File\nmain,/x/my.db\n", ""},
		{"postgres", "", func(context.Context) ([]string, error) { return nil, errors.New("denied") }, "", "denied"},
		{"duck", "", nil, "", "listing databases is not available for driver duck"},
	} {
		h := New(Deps{Driver: c.driver, Databases: c.dbs})
		s := &repl.Session{Settings: config.Settings{Database: c.current}, Output: plain(output.FormatCSV), OutFile: "x"}
		out, _, ok, err := do(t, h, s, `\list`)
		if !ok || out != c.want || fmtErr(err) != c.err {
			t.Errorf("%s: %q %v", c.driver, out, err)
		}
	}
}
