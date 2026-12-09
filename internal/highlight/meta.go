package highlight

import (
	"strings"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// metaLines is the [start, end) of every meta statement (backslash line, MySQL DELIMITER line)
// as sqllex.Splitter finds them, so the rule lives in one place.
// shortcut: a MySQL DELIMITER set earlier in the session is unknown here, so text ended by a custom terminator does not start a meta line after it; upgrade by giving the highlighter an Env when repl exposes one.
func metaLines(src string, d sqllex.Dialect) [][2]int {
	if !strings.Contains(src, `\`) && (d != sqllex.MySQL || !strings.Contains(strings.ToLower(src), "delimiter")) {
		return nil // the common case: no splitting pass
	}
	var out [][2]int
	sp := sqllex.NewSplitter(strings.NewReader(src), sqllex.Env{Dialect: d})
	for {
		st, err := sp.Next()
		if err != nil {
			return out
		}
		if st.Meta {
			out = append(out, [2]int{st.Start, st.End})
		}
	}
}
