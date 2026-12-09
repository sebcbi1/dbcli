package repl

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/sebcbi1/dbcli/internal/sqllex"
)

const (
	histKeep = 5000  // entries loaded, and kept by compaction
	histMax  = 10000 // lines above which the file is compacted at exit
)

// history is the list of submitted entries. The file holds one strconv.Quote'd entry
// per line, so a multi-line entry is one line and no entry can break the format.
type history struct {
	path    string // "" = not saved
	entries []string
	at      int    // browsing position; len(entries) = the unsent buffer
	draft   string // the unsent buffer while browsing
	search  search
}

type search struct {
	on    bool
	q     string
	match int // index of the shown entry, -1 = none
}

type histErrMsg struct{ err error }

func loadHistory(path string) (history, error) {
	h := history{path: path}
	if path == "" {
		return h, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return h, nil
	}
	if err != nil {
		return h, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		if e, err := strconv.Unquote(sc.Text()); err == nil {
			h.entries = append(h.entries, e)
		}
	}
	h.entries = h.entries[max(0, len(h.entries)-histKeep):]
	h.at = len(h.entries)
	return h, sc.Err()
}

// add records a submitted buffer and returns the file append, or nil when the entry is
// not recorded: blank, equal to the previous one, or holding a password.
func (h *history) add(e string, d sqllex.Dialect) tea.Cmd {
	defer func() { h.at, h.draft = len(h.entries), "" }()
	if strings.TrimSpace(e) == "" || (len(h.entries) > 0 && h.entries[len(h.entries)-1] == e) || sensitive(e, d) {
		return nil
	}
	h.entries = append(h.entries, e)
	if h.path == "" {
		return nil
	}
	path, line := h.path, strconv.Quote(e)+"\n"
	return func() tea.Msg {
		if err := appendLine(path, line); err != nil {
			return histErrMsg{err}
		}
		return nil
	}
}

// appendLine writes with O_APPEND, so two sessions do not lose each other's entries.
func appendLine(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}

// sensitive reports a PASSWORD, PASSWD or IDENTIFIED word outside strings and comments.
// It also catches a \password line.
// shortcut: SELECT password FROM users is skipped too (a false positive). Narrow it when a user complains.
func sensitive(e string, d sqllex.Dialect) bool {
	for _, t := range sqllex.Tokenize(e, d) {
		if t.Kind == sqllex.ExecComment { // MySQL runs /*! ... */ as code
			if sensitive(strings.TrimSuffix(strings.TrimPrefix(t.Text, "/*"), "*/"), d) {
				return true
			}
			continue
		}
		if t.Kind != sqllex.Keyword && t.Kind != sqllex.Word {
			continue
		}
		switch strings.ToUpper(t.Text) {
		case "PASSWORD", "PASSWD", "IDENTIFIED":
			return true
		}
	}
	return false
}

// compactHistory rewrites a file of more than histMax lines with its last histKeep,
// through a temp file and a rename in the same directory.
func compactHistory(path string) error {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	lines := strings.SplitAfter(string(b), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= histMax {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".history-*")
	if err != nil {
		return err
	}
	_, werr := tmp.WriteString(strings.Join(lines[len(lines)-histKeep:], ""))
	if err := errors.Join(werr, tmp.Chmod(0o600), tmp.Close()); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// step moves through the entries (dir -1 older, +1 newer) and returns the buffer to show.
// Past the newest entry the unsent buffer comes back.
func (h *history) step(dir int, cur string) (string, bool) {
	n := h.at + dir
	if n < 0 || n > len(h.entries) {
		return "", false
	}
	if h.at == len(h.entries) {
		h.draft = cur
	}
	h.at = n
	if n == len(h.entries) {
		return h.draft, true
	}
	return h.entries[n], true
}

// find is the newest entry before index before that contains q, or -1.
func (h *history) find(q string, before int) int {
	for i := before - 1; i >= 0; i-- {
		if strings.Contains(h.entries[i], q) {
			return i
		}
	}
	return -1
}
