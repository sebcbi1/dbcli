package meta

import (
	"errors"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
)

// cmdDatabases is \l: live, never cached.
// shortcut: SQLite \l shows main only; attached databases belong to the session and the pool cannot see them, use PRAGMA database_list. Upgrade when a user attaches often.
func cmdDatabases(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(0); err != nil {
		return repl.MetaResult{}, err
	}
	if c.h.d.Databases == nil {
		return repl.MetaResult{}, errors.New("listing databases is not available for driver " + c.h.d.Driver)
	}
	dbs, err := c.h.d.Databases(c.ctx)
	if err != nil {
		return repl.MetaResult{}, err
	}
	t := output.Table{Columns: []string{"Name", "Current"}}
	if c.h.dia.file {
		t.Columns[1] = "File"
	}
	for _, db := range dbs {
		mark := ""
		switch {
		case c.h.dia.file && db == "main":
			mark = c.s.Settings.Database
		case !c.h.dia.file && db == c.s.Settings.Database:
			mark = "*"
		}
		t.Rows = append(t.Rows, []any{db, mark})
	}
	_, err = output.RenderTable(c.out, t, c.opts)
	return repl.MetaResult{}, err
}

// cmdConnect is \c [database [user]]. The returned Reconnect is pure.
// shortcut: \c takes a database and a user only, not a host or port; open a new dbcli for another server, upgrade if a user needs it.
func cmdConnect(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(2); err != nil {
		return repl.MetaResult{}, err
	}
	args := make([]string, len(c.args))
	for i, a := range c.args {
		if a.Text == "" {
			return repl.MetaResult{}, c.usage("empty name")
		}
		args[i] = a.Text
	}
	if len(args) == 2 && c.h.dia.file {
		return repl.MetaResult{}, c.usage("SQLite has no users")
	}
	return repl.MetaResult{Reconnect: func(s config.Settings) config.Settings {
		if len(args) > 0 {
			s.Database = args[0]
		}
		if len(args) == 2 && args[1] != s.User {
			s.User, s.Password = args[1], "" // the old user's password must not be tried for the new one
		}
		return s
	}}, nil
}
