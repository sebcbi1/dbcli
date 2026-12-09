package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"github.com/BurntSushi/toml"
)

var (
	backupMu      sync.Mutex
	backedUpPaths = map[string]bool{} // paths written (and backed up) by this process
)

// isDefault reports whether path is the default config path, which may be
// created; an explicit --config path never is.
func isDefault(path string) bool {
	d, err := DefaultPath()
	return err == nil && filepath.Clean(d) == filepath.Clean(path)
}

func readAll(path string) (map[string]any, error) {
	all := map[string]any{}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && isDefault(path) {
		return all, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	if _, err := toml.Decode(string(data), &all); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	return all, nil
}

// ReadTable returns the string values of [table]. A missing default file or
// table reads as empty.
func ReadTable(path, table string) (map[string]string, error) {
	all, err := readAll(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	raw, ok := all[table]
	if !ok {
		return out, nil
	}
	t, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("config file %s: %s must be a table", path, table)
	}
	for k, v := range t {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("config file %s: [%s] %s must be a string", path, table, k)
		}
		out[k] = s
	}
	return out, nil
}

// WriteTable replaces [table] with m. Only that table's text is rewritten, so
// comments elsewhere survive; when that splice would not decode to the same
// values (a dotted or quoted table name, say), the whole file is re-encoded,
// which drops its comments. The first write of a process copies the file to path+".bak" first;
// backedUp reports that this call made it.
func WriteTable(path, table string, m map[string]string) (backedUp bool, err error) {
	backupMu.Lock()
	defer backupMu.Unlock()
	all, err := readAll(path)
	if err != nil {
		return false, err
	}
	all[table] = m
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	enc.Indent = ""
	if err := enc.Encode(all); err != nil {
		return false, fmt.Errorf("config file %s: encode: %w", path, err)
	}

	mode := os.FileMode(0o600)
	old, err := os.ReadFile(path)
	switch {
	case err == nil:
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
		// The rename below would replace a read-only file in a writable directory.
		if mode&0o200 == 0 {
			return false, fmt.Errorf("config file %s is read-only", path)
		}
		if !backedUpPaths[path] {
			if err := os.WriteFile(path+".bak", old, mode); err != nil {
				return false, fmt.Errorf("backup %s.bak: %w", path, err)
			}
			backedUp = true
		}
	case errors.Is(err, fs.ErrNotExist): // the default file; readAll refused any other
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return false, fmt.Errorf("config directory: %w", err)
		}
	default:
		return false, fmt.Errorf("config file %s: %w", path, err)
	}
	backedUpPaths[path] = true
	out := buf.Bytes()
	if s, ok := splice(old, table, m, all); ok {
		out = s
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	if err := os.Chmod(tmp.Name(), mode); err != nil {
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	return backedUp, nil
}

// splice replaces the [table] section of old with m, or appends it, keeping
// every other line. The comment and blank lines just above the next header stay
// with that header. ok is false when the result does not decode to want.
func splice(old []byte, table string, m map[string]string, want map[string]any) ([]byte, bool) {
	var tb bytes.Buffer
	enc := toml.NewEncoder(&tb)
	enc.Indent = ""
	if err := enc.Encode(map[string]any{table: m}); err != nil {
		return nil, false
	}
	lines := strings.SplitAfter(string(old), "\n")
	start, end := -1, len(lines)
	for i, l := range lines {
		h := strings.TrimSpace(l)
		if start < 0 {
			if h == "["+table+"]" {
				start = i
			}
		} else if strings.HasPrefix(h, "[") {
			end = i
			break
		}
	}
	var out string
	if start < 0 {
		out = string(old)
		if out != "" && !strings.HasSuffix(out, "\n") {
			out += "\n"
		}
		if out != "" {
			out += "\n"
		}
		out += tb.String()
	} else {
		keep := end
		for keep > start+1 && (strings.TrimSpace(lines[keep-1]) == "" || strings.HasPrefix(strings.TrimSpace(lines[keep-1]), "#")) {
			keep--
		}
		tail := strings.Join(lines[keep:], "")
		if tail != "" && !strings.HasPrefix(tail, "\n") {
			tail = "\n" + tail
		}
		out = strings.Join(lines[:start], "") + tb.String() + tail
	}
	got := map[string]any{}
	if _, err := toml.Decode(out, &got); err != nil {
		return nil, false
	}
	gt, _ := got[table].(map[string]any)
	if len(gt) != len(m) {
		return nil, false
	}
	for k, v := range m {
		if gt[k] != v {
			return nil, false
		}
	}
	rest := func(a map[string]any) map[string]any {
		c := maps.Clone(a)
		delete(c, table)
		return c
	}
	if !reflect.DeepEqual(rest(got), rest(want)) {
		return nil, false
	}
	return []byte(out), true
}
