package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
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

// WriteTable replaces [table] with m and rewrites the file, which drops its
// comments. The first write of a process copies the file to path+".bak" first;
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

	tmp, err := os.CreateTemp(filepath.Dir(path), ".config-*.toml")
	if err != nil {
		return backedUp, fmt.Errorf("config file %s: %w", path, err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(buf.Bytes()); err != nil {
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
