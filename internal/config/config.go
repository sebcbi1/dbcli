// Package config loads the TOML file, resolves a profile and merges it with
// environment variables and flags into one Settings value.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Section holds the keys valid in [main] and in a [profile.<name>] table.
// A nil field was not set in the file.
type Section struct {
	URL      *string `toml:"url"` // same forms as the command-line argument; the keys below override its parts
	Driver   *string `toml:"driver"`
	Host     *string `toml:"host"`
	Port     *int    `toml:"port"`
	User     *string `toml:"user"`
	Password *string `toml:"password"`
	Database *string `toml:"database"`

	Account   *string `toml:"account"`   // Snowflake account identifier
	Warehouse *string `toml:"warehouse"` // Snowflake
	Role      *string `toml:"role"`      // Snowflake

	SSLMode *string `toml:"ssl_mode"`
	SSLCA   *string `toml:"ssl_ca"`
	SSLCert *string `toml:"ssl_cert"`
	SSLKey  *string `toml:"ssl_key"`

	SSHHost *string `toml:"ssh_host"`
	SSHPort *int    `toml:"ssh_port"`
	SSHUser *string `toml:"ssh_user"`
	SSHKey  *string `toml:"ssh_key"`

	ReadOnly       *bool `toml:"read_only"`
	Create         *bool `toml:"create"`
	ConnectTimeout *int  `toml:"connect_timeout"`

	SmartCompletion    *bool   `toml:"smart_completion"`
	MultiLine          *bool   `toml:"multi_line"`
	Vi                 *bool   `toml:"vi"`
	AutoExpand         *bool   `toml:"auto_expand"`
	Timing             *bool   `toml:"timing"`
	Pager              *string `toml:"pager"`
	OutputFormat       *string `toml:"output_format"`
	Theme              *string `toml:"theme"`
	NullString         *string `toml:"null_string"`
	HistoryFile        *string `toml:"history_file"`
	Prompt             *string `toml:"prompt"`
	ContinuationPrompt *string `toml:"continuation_prompt"`
	RowLimit           *int    `toml:"row_limit"`
	MaxCellWidth       *int    `toml:"max_cell_width"`
}

// MainSection is [main]: every Section key plus the [main]-only keys.
type MainSection struct {
	Section
	DefaultProfile     *string `toml:"default_profile"`
	ConfirmDestructive *bool   `toml:"confirm_destructive"`
}

// File is a loaded config file. A missing default file loads as empty.
type File struct {
	Path     string
	Main     MainSection
	Profiles map[string]Section
	// Warnings are for the user (unknown keys, loose permissions); main prints them.
	Warnings []string
}

type rawFile struct {
	Main     MainSection        `toml:"main"`
	Profile  map[string]Section `toml:"profile"`
	NamedQry map[string]any     `toml:"named_queries"` // owned by saved-queries (ReadTable)
}

// OutputFormats are the valid output_format values.
var OutputFormats = []string{"fancy_grid", "table", "csv", "json", "vertical"}

// DefaultPath is os.UserConfigDir()/dbcli/config.toml.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("config directory: %w", err)
	}
	return filepath.Join(dir, "dbcli", "config.toml"), nil
}

//go:embed default.toml
var defaultFile []byte

// WriteDefault creates path with the documented template (every key commented
// out at its default), 0600 in a 0700 directory. An existing file is left alone
// and gives created == false.
func WriteDefault(path string) (created bool, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.Write(defaultFile); err != nil {
		f.Close()
		os.Remove(path)
		return false, err
	}
	return true, f.Close()
}

// Load reads the file at path. explicit is true when the path came from
// --config or DBCLI_CONFIG; then a missing file is an error.
func Load(path string, explicit bool) (*File, error) {
	f := &File{Path: path, Profiles: map[string]Section{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && !explicit {
		return f, nil
	}
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	var raw rawFile
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	f.Main = raw.Main
	if raw.Profile != nil {
		f.Profiles = raw.Profile
	}
	for _, k := range md.Undecoded() {
		f.Warnings = append(f.Warnings, fmt.Sprintf("%s: unknown key %q ignored", path, k.String()))
	}
	if err := validate("main", &f.Main.Section, path); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(f.Profiles))
	for n := range f.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	hasPassword := hasSecret(f.Main.Section)
	for _, n := range names {
		p := f.Profiles[n]
		if err := validate("profile."+n, &p, path); err != nil {
			return nil, err
		}
		hasPassword = hasPassword || hasSecret(p)
	}
	if hasPassword && runtime.GOOS != "windows" {
		if st, err := os.Stat(path); err == nil && st.Mode().Perm()&0o077 != 0 {
			f.Warnings = append(f.Warnings, fmt.Sprintf(
				"%s contains a password and is readable by other users (mode %04o); run: chmod 600 %s",
				path, st.Mode().Perm(), path))
		}
	}
	return f, nil
}

// hasSecret reports a password in the key or in the url.
func hasSecret(s Section) bool {
	e, err := expandURL(s)
	return err == nil && e.Password != nil
}

func validate(table string, s *Section, path string) error {
	bad := func(key string, v any, why string) error {
		return fmt.Errorf("config file %s: [%s] %s = %v: %s", path, table, key, v, why)
	}
	// The url text is left out of the message: it may hold a password.
	if _, err := expandURL(*s); err != nil {
		return fmt.Errorf("config file %s: [%s] url: %w", path, table, err)
	}
	if s.OutputFormat != nil && !contains(OutputFormats, *s.OutputFormat) {
		return bad("output_format", fmt.Sprintf("%q", *s.OutputFormat), "must be one of "+strings.Join(OutputFormats, ", "))
	}
	for key, p := range map[string]*int{"port": s.Port, "ssh_port": s.SSHPort} {
		if p != nil && (*p < 1 || *p > 65535) {
			return bad(key, *p, "must be between 1 and 65535")
		}
	}
	if s.ConnectTimeout != nil && *s.ConnectTimeout <= 0 {
		return bad("connect_timeout", *s.ConnectTimeout, "must be a positive number of seconds")
	}
	if s.RowLimit != nil && *s.RowLimit < 0 {
		return bad("row_limit", *s.RowLimit, "must be 0 (no limit) or more")
	}
	if s.MaxCellWidth != nil && *s.MaxCellWidth < 0 {
		return bad("max_cell_width", *s.MaxCellWidth, "must be 0 (no truncation) or more")
	}
	return nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
