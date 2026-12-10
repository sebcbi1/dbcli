package config

import (
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
)

// Settings is the resolved configuration every other module reads.
type Settings struct {
	Driver, Host, User, Password, Database string
	Account, Warehouse, Role               string // Snowflake
	Port                                   int
	SSLMode, SSLCA, SSLCert, SSLKey        string
	SSHHost, SSHUser, SSHKey               string
	SSHPort                                int
	ReadOnly, ConfirmDestructive, Create   bool
	ConnectTimeout                         int // seconds
	SmartCompletion, MultiLine, AutoExpand bool
	Vi                                     bool
	Timing                                 bool
	Pager, OutputFormat, Theme, NullString string
	HistoryFile, Prompt                    string
	ContinuationPrompt                     string
	RowLimit, MaxCellWidth                 int
}

// plain has Settings' fields without its methods, so Format does not recurse.
type plain Settings

// Format prints Settings with the password replaced by ***, for every verb.
func (s Settings) Format(f fmt.State, verb rune) {
	if s.Password != "" {
		s.Password = "***"
	}
	fmt.Fprintf(f, fmt.FormatString(f, verb), plain(s))
}

// String is Settings with the password replaced by ***.
func (s Settings) String() string { return fmt.Sprintf("%+v", s) }

// Flags are the command-line values; a nil pointer was not given.
type Flags struct {
	Profile                                        string // --profile
	Positional                                     string // first positional argument: profile, URL or SQLite path
	Driver, Host, User, Password, Database, Format *string
	Port                                           *int
	ReadOnly, Create                               *bool
}

const defaultPrompt = `\u@\h:\d\t> `

func defaults() Section {
	return Section{
		ConnectTimeout: ptrTo(10), SmartCompletion: ptrTo(true), MultiLine: ptrTo(false), Vi: ptrTo(false), AutoExpand: ptrTo(false),
		Timing: ptrTo(true), Pager: ptrTo("viewer"), OutputFormat: ptrTo("fancy_grid"), Theme: ptrTo("auto"),
		NullString: ptrTo("<null>"), HistoryFile: ptrTo("default"), Prompt: ptrTo(defaultPrompt), ContinuationPrompt: ptrTo("default"), RowLimit: ptrTo(1000), MaxCellWidth: ptrTo(128),
	}
}

func ptrTo[T any](v T) *T { return &v }

// Resolve merges, highest first: flags > positional URL or path > DBCLI_* env >
// profile > [main] > compatibility env > defaults. read_only is true when any
// layer sets it. Resolve never touches the process environment: getenv is passed in.
func Resolve(file *File, flags Flags, getenv func(string) string) (Settings, error) {
	profile, target, err := pickProfile(file, flags, getenv)
	if err != nil {
		return Settings{}, err
	}
	envSec, err := envSection(getenv)
	if err != nil {
		return Settings{}, err
	}
	flagSec := Section{Driver: flags.Driver, Host: flags.Host, User: flags.User, Password: flags.Password,
		Database: flags.Database, OutputFormat: flags.Format, Port: flags.Port, ReadOnly: flags.ReadOnly, Create: flags.Create}
	if flags.Format != nil && !contains(OutputFormats, *flags.Format) {
		return Settings{}, fmt.Errorf("--format %q: must be one of %s", *flags.Format, strings.Join(OutputFormats, ", "))
	}

	main, err := expandURL(file.Main.Section)
	if err != nil {
		return Settings{}, fmt.Errorf("[main] url: %w", err)
	}
	layers := []Section{main, profile, envSec, target, flagSec} // lowest first
	var merged Section
	readOnly := false
	for _, l := range layers {
		overlay(&merged, l)
		readOnly = readOnly || (l.ReadOnly != nil && *l.ReadOnly)
	}
	compat, err := compatSection(merged.Driver, getenv)
	if err != nil {
		return Settings{}, err
	}
	fill(&merged, compat)
	fill(&merged, defaults())

	s := Settings{ConfirmDestructive: true, ReadOnly: readOnly}
	if file.Main.ConfirmDestructive != nil {
		s.ConfirmDestructive = *file.Main.ConfirmDestructive
	}
	copyInto(&s, merged)
	s.ReadOnly = readOnly
	return s, nil
}

func pickProfile(file *File, flags Flags, getenv func(string) string) (Section, Section, error) {
	name, from := flags.Profile, "--profile"
	var target Section
	if flags.Positional != "" {
		if _, ok := file.Profiles[flags.Positional]; ok && name == "" {
			name, from = flags.Positional, "argument"
		} else {
			t, ok, err := parseTarget(flags.Positional)
			if err != nil {
				return Section{}, Section{}, err
			}
			if !ok {
				return Section{}, Section{}, fmt.Errorf("unknown profile %q (known profiles: %s)", flags.Positional, knownProfiles(file))
			}
			target = t
		}
	}
	if name == "" {
		if v := getenv("DBCLI_PROFILE"); v != "" {
			name, from = v, "DBCLI_PROFILE"
		} else if file.Main.DefaultProfile != nil {
			name, from = *file.Main.DefaultProfile, "default_profile in "+file.Path
		}
	}
	if name == "" {
		return Section{}, target, nil
	}
	p, ok := file.Profiles[name]
	if !ok {
		return Section{}, Section{}, fmt.Errorf("unknown profile %q from %s (known profiles: %s)", name, from, knownProfiles(file))
	}
	p, err := expandURL(p)
	if err != nil {
		return Section{}, Section{}, fmt.Errorf("[profile.%s] url: %w", name, err)
	}
	return p, target, nil
}

func knownProfiles(file *File) string {
	if len(file.Profiles) == 0 {
		return "none"
	}
	names := make([]string, 0, len(file.Profiles))
	for n := range file.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

func envSection(getenv func(string) string) (Section, error) {
	var s Section
	str := func(k string) *string {
		if v := getenv(k); v != "" {
			return &v
		}
		return nil
	}
	s.Driver, s.Host, s.User = str("DBCLI_DRIVER"), str("DBCLI_HOST"), str("DBCLI_USER")
	s.Password, s.Database, s.OutputFormat = str("DBCLI_PASSWORD"), str("DBCLI_DATABASE"), str("DBCLI_OUTPUT_FORMAT")
	if s.OutputFormat != nil && !contains(OutputFormats, *s.OutputFormat) {
		return s, fmt.Errorf("DBCLI_OUTPUT_FORMAT=%q: must be one of %s", *s.OutputFormat, strings.Join(OutputFormats, ", "))
	}
	var err error
	if s.Port, err = envPort("DBCLI_PORT", getenv); err != nil {
		return s, err
	}
	if v := getenv("DBCLI_READ_ONLY"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return s, fmt.Errorf("DBCLI_READ_ONLY=%q: not a boolean", v)
		}
		s.ReadOnly = &b
	}
	return s, nil
}

func envPort(name string, getenv func(string) string) (*int, error) {
	v := getenv(name)
	if v == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("%s=%q: not a port number (1-65535)", name, v)
	}
	return &n, nil
}

// overlay sets every field of dst that src sets.
func overlay(dst *Section, src Section) {
	d, s := reflect.ValueOf(dst).Elem(), reflect.ValueOf(src)
	for i := 0; i < s.NumField(); i++ {
		if !s.Field(i).IsNil() {
			d.Field(i).Set(s.Field(i))
		}
	}
}

// fill sets the fields of dst that are still unset.
func fill(dst *Section, src Section) {
	d, s := reflect.ValueOf(dst).Elem(), reflect.ValueOf(src)
	for i := 0; i < s.NumField(); i++ {
		if d.Field(i).IsNil() && !s.Field(i).IsNil() {
			d.Field(i).Set(s.Field(i))
		}
	}
}

// copyInto copies each set Section field into the Settings field of the same name.
func copyInto(s *Settings, sec Section) {
	dst, src := reflect.ValueOf(s).Elem(), reflect.ValueOf(sec)
	for i := 0; i < src.NumField(); i++ {
		if f := src.Field(i); !f.IsNil() {
			dst.FieldByName(src.Type().Field(i).Name).Set(f.Elem())
		}
	}
}
