package repl

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// expandPrompt fills the prompt template: \u user, \h host, \H host up to its first dot (an IP
// address whole), \p port (empty when 0), \d database (SQLite: the file's base name; empty:
// "(none)"), \i the server's session id (pid), \# "#" for a superuser and ">" otherwise,
// \t the transaction marker, \n a newline (the input is drawn on the last line),
// \\ a backslash. An unknown escape is kept as typed; the password has no escape.
// An empty \u, \h or \p drops the separator ("@", ":" or "/") after it, or else the one
// just before it, so SQLite's default prompt reads "app.db> ", not "@:app.db> ".
func expandPrompt(tmpl string, s config.Settings, tx txState, be Backend) string {
	var b strings.Builder
	port := ""
	if s.Port != 0 {
		port = strconv.Itoa(s.Port)
	}
	sep := func(c byte) bool { return c == '@' || c == ':' || c == '/' }
	lastSep := false // the last byte written is a literal separator
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] != '\\' || i+1 == len(tmpl) {
			b.WriteByte(tmpl[i])
			lastSep = sep(tmpl[i])
			continue
		}
		i++
		field, isField := "", false
		switch tmpl[i] {
		case 'u':
			field, isField = s.User, true
		case 'h':
			field, isField = s.Host, true
		case 'H':
			field, isField = shortHost(s.Host), true
		case 'i':
			field, isField = be.PID, true
		case '#':
			if be.Superuser {
				b.WriteByte('#')
			} else {
				b.WriteByte('>')
			}
		case 'n':
			b.WriteByte('\n')
		case 'p':
			field, isField = port, true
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
		switch {
		case isField && field != "":
			b.WriteString(tui.ShowControls(field))
		case isField && i+1 < len(tmpl) && sep(tmpl[i+1]):
			i++ // drop the separator after the empty part
			continue
		case isField && lastSep:
			t := b.String()[:b.Len()-1] // drop the separator before it
			b.Reset()
			b.WriteString(t)
		}
		lastSep = false
	}
	return b.String()
}

// shortHost is the host name up to its first dot, as psql's %m and pgcli's \h; an IP address is kept whole.
func shortHost(h string) string {
	if net.ParseIP(h) != nil {
		return h
	}
	short, _, _ := strings.Cut(h, ".")
	return short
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
	return tui.ShowControls(b) + "\n" + `\? for help, \q, Ctrl+D or Ctrl+C twice to exit`
}
