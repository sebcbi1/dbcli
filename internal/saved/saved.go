// Package saved keeps SQL under a short name in the config's [named_queries] table and
// turns `\n name args` into SQL for the caller to run like typed text.
package saved

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/sqllex"
)

// Store is config.ReadTable and config.WriteTable for [named_queries], path bound.
type Store interface {
	// Load returns the whole table. A missing table or file is an empty map.
	Load() (map[string]string, error)
	// Save replaces the whole table. backedUp is true when this call made config.toml.bak.
	Save(map[string]string) (backedUp bool, err error)
}

// Handler implements repl.MetaHandler.
// shortcut: the config file holds saved text in clear, with the permissions the user gave it. Warn or encrypt when a user asks.
// shortcut: no lock and no merge, so two saves at the same instant can drop one. Add a lock file when a user reports lost queries.
type Handler struct {
	store Store
	d     sqllex.Dialect

	mu     sync.Mutex
	names  []string // sorted, usable names only; replaced, never changed in place
	loaded bool
}

// New builds a handler. d is sqllex.DialectFor(settings.Driver).
func New(store Store, d sqllex.Dialect) *Handler { return &Handler{store: store, d: d} }

// Names returns the saved names, sorted, for completion. The file is read on the first call
// only; after that the list is the one the last saved-query command loaded or wrote.
// shortcut: an edit to the file from outside is seen at the next saved-query command, not at the next Tab; re-read on a changed mtime if a user asks.
func (h *Handler) Names() []string {
	h.mu.Lock()
	loaded := h.loaded
	h.mu.Unlock()
	if !loaded {
		m, err := h.store.Load()
		if err != nil {
			m = nil // remembered as empty, so a broken file is not re-read on every Tab
		}
		h.remember(m)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.names
}

func (h *Handler) remember(m map[string]string) {
	names := make([]string, 0, len(m))
	for _, n := range slices.Sorted(maps.Keys(m)) {
		if checkName(n) == nil {
			names = append(names, n)
		}
	}
	h.mu.Lock()
	h.names, h.loaded = names, true
	h.mu.Unlock()
}

const backupNotice = "Backed up config.toml to config.toml.bak (comments in the file are not kept)"

var usages = map[string]string{
	`\n`:   `\n [name [args]]`,
	`\ns`:  `\ns <name> <query>`,
	`\ns!`: `\ns! <name> <query>`,
	`\nd`:  `\nd <name>`,
}

// HelpLines are the \? lines for these commands.
// shortcut: padded to 20, the width of meta's longest usage (\c [database [user]]); align by hand if that changes.
func HelpLines() []string {
	var out []string
	for _, l := range [][2]string{
		{`\n [name [args]]`, "list saved queries, or run one (running also in batch mode)"},
		{`\ns <name> <query>`, "save a query"},
		{`\ns! <name> <query>`, "save a query, replacing one with the same name"},
		{`\nd <name>`, "delete a saved query"},
	} {
		out = append(out, fmt.Sprintf("%-20s  %s", l[0], l[1]))
	}
	return out
}

func (h *Handler) Run(_ context.Context, line string, _ *repl.Session, out io.Writer) (repl.MetaResult, bool, error) {
	return h.run(line, out, false)
}

// Batch runs `\n <name> [args]` only; the list and the edits would touch the config from a script.
// shortcut: batch runs saved queries but cannot list or edit them, allow the list when a script needs it.
func (h *Handler) Batch(_ context.Context, line string, w io.Writer, stderr io.Writer) (quit bool, runSQL string, handled bool, err error) {
	res, handled, err := h.run(line, w, true)
	if res.Notice != "" {
		fmt.Fprintln(stderr, res.Notice)
	}
	return false, res.RunSQL, handled, err
}

// word cuts the first space- or tab-separated word off s.
func word(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

func (h *Handler) run(line string, out io.Writer, batch bool) (repl.MetaResult, bool, error) {
	// One trailing `;` ends the line, as for meta commands (`\;` and `";"` keep it), except in
	// \ns and \ns! whose text is SQL and keeps it.
	trimmed := strings.TrimRight(line, " \t\r")
	if t := strings.TrimSuffix(trimmed, ";"); !strings.HasSuffix(t, `\`) {
		trimmed = t
	}
	cmd, rest := word(trimmed)
	if _, ok := usages[cmd]; !ok {
		return repl.MetaResult{}, false, nil
	}
	if cmd == `\ns` || cmd == `\ns!` {
		_, rest = word(line)
	}
	name, rest := word(rest)
	if batch && (cmd != `\n` || name == "") {
		return repl.MetaResult{}, true, fmt.Errorf("%s is not available in batch mode", cmd)
	}
	m, err := h.store.Load()
	if err != nil {
		return repl.MetaResult{}, true, err
	}
	if m == nil {
		m = map[string]string{}
	}
	h.remember(m)
	var res repl.MetaResult
	switch {
	case cmd == `\n` && name == "":
		err = list(out, m)
	case cmd == `\n`:
		res, err = h.runQuery(m, name, rest, batch)
	case cmd == `\nd`:
		res, err = h.remove(m, name, rest)
	default:
		res, err = h.save(m, cmd, name, rest)
	}
	return res, true, err
}

func usage(cmd string) error { return errors.New("usage: " + usages[cmd]) }

func list(out io.Writer, m map[string]string) error {
	if len(m) == 0 {
		_, err := io.WriteString(out, "No saved queries. Save one with \\ns <name> <query>\n")
		return err
	}
	var b strings.Builder
	for _, name := range slices.Sorted(maps.Keys(m)) {
		first, _, more := strings.Cut(m[name], "\n")
		first = strings.TrimRight(first, "\r")
		if utf8.RuneCountInString(first) > 60 {
			first, more = string([]rune(first)[:60]), true
		}
		if more {
			first += "..."
		}
		b.WriteString(output.EscapeText(name) + "  " + output.EscapeText(first))
		if checkName(name) != nil {
			b.WriteString(" (unusable name, rename it in the config file)")
		}
		b.WriteByte('\n')
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func (h *Handler) runQuery(m map[string]string, name, rest string, batch bool) (repl.MetaResult, error) {
	if err := checkName(name); err != nil {
		return repl.MetaResult{}, err
	}
	text, ok := m[name]
	if !ok {
		return repl.MetaResult{}, fmt.Errorf("no saved query %s", name)
	}
	args, err := splitArgs(rest)
	if err != nil {
		return repl.MetaResult{}, err
	}
	sql, err := Substitute(text, args, h.d)
	if err == nil {
		err = checkText(sql, h.d)
	}
	var arity arityError
	switch {
	case errors.As(err, &arity):
		return repl.MetaResult{}, fmt.Errorf("query %s %w", name, err)
	case err != nil:
		return repl.MetaResult{}, fmt.Errorf("query %s: %w", name, err)
	}
	res := repl.MetaResult{RunSQL: sql}
	if !batch {
		res.Notice = "Running saved query " + name
	}
	return res, nil
}

func (h *Handler) save(m map[string]string, cmd, name, rest string) (repl.MetaResult, error) {
	text := strings.TrimRight(strings.TrimLeft(rest, " \t"), " \t\r")
	if name == "" || text == "" {
		return repl.MetaResult{}, usage(cmd)
	}
	if err := checkName(name); err != nil {
		return repl.MetaResult{}, err
	}
	if err := checkText(text, h.d); err != nil {
		return repl.MetaResult{}, err
	}
	if _, err := placeholders(text, h.d); err != nil {
		return repl.MetaResult{}, err
	}
	_, exists := m[name]
	if exists && cmd == `\ns` {
		return repl.MetaResult{}, fmt.Errorf(`query %s exists, use \ns! %s <query> to replace it`, name, name)
	}
	m[name] = text
	verb := "Saved "
	if exists {
		verb = "Replaced "
	}
	return h.write(m, verb+name)
}

func (h *Handler) remove(m map[string]string, name, rest string) (repl.MetaResult, error) {
	if name == "" || strings.TrimSpace(rest) != "" {
		return repl.MetaResult{}, usage(`\nd`)
	}
	if err := checkName(name); err != nil {
		return repl.MetaResult{}, err
	}
	if _, ok := m[name]; !ok {
		return repl.MetaResult{}, fmt.Errorf("no saved query %s", name)
	}
	delete(m, name)
	return h.write(m, "Deleted "+name)
}

func (h *Handler) write(m map[string]string, notice string) (repl.MetaResult, error) {
	backedUp, err := h.store.Save(m)
	if err != nil {
		return repl.MetaResult{}, err
	}
	h.remember(m)
	if backedUp {
		notice += "\n" + backupNotice
	}
	return repl.MetaResult{Notice: notice}, nil
}
