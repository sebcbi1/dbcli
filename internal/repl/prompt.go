package repl

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// expandPrompt fills the prompt template: \u user, \h host, \p port, \d database
// (SQLite: the file's base name; empty: "(none)"), \t the transaction marker, \\ a
// backslash. An unknown escape is kept as typed; the password has no escape.
func expandPrompt(tmpl string, s config.Settings, tx txState) string {
	var b strings.Builder
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] != '\\' || i+1 == len(tmpl) {
			b.WriteByte(tmpl[i])
			continue
		}
		i++
		switch tmpl[i] {
		case 'u':
			b.WriteString(tui.ShowControls(s.User))
		case 'h':
			b.WriteString(tui.ShowControls(s.Host))
		case 'p':
			b.WriteString(strconv.Itoa(s.Port))
		case 'd':
			b.WriteString(tui.ShowControls(dbName(s)))
		case 't':
			b.WriteString(tx.marker())
		case '\\':
			b.WriteByte('\\')
		default:
			b.WriteByte('\\')
			b.WriteByte(tmpl[i])
		}
	}
	return b.String()
}

func dbName(s config.Settings) string {
	switch {
	case s.Database == "":
		return "(none)"
	case sqllex.DialectFor(s.Driver) == sqllex.SQLite:
		return filepath.Base(s.Database)
	}
	return s.Database
}

// summary names a connection for the banner and "Connected to": user@host:port/database,
// or the database alone when there is no host (SQLite). It never holds the password.
func summary(s config.Settings) string {
	if s.Host == "" {
		return s.Database
	}
	h := s.Host
	if s.Port != 0 {
		h += ":" + strconv.Itoa(s.Port)
	}
	if s.User != "" {
		h = s.User + "@" + h
	}
	return h + "/" + s.Database
}

// banner is the start line: version, driver, connection and read-only.
func banner(version string, s config.Settings) string {
	b := "dbcli " + version + " · " + s.Driver + " " + summary(s)
	if s.ReadOnly {
		b += " · read-only"
	}
	return tui.ShowControls(b) + "\n" + `\? for help, \q or Ctrl+D to exit`
}
