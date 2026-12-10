package config

import (
	"fmt"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// layers builds a File whose [main] and [profile.p] set key to the given values
// ("" = unset), selecting profile p.
func layered(set func(*Section, string), mainV, profV string) *File {
	f := &File{Profiles: map[string]Section{}}
	if mainV != "" {
		set(&f.Main.Section, mainV)
	}
	var p Section
	if profV != "" {
		set(&p, profV)
	}
	f.Profiles["p"] = p
	return f
}

func TestPrecedenceMatrix(t *testing.T) {
	type field struct {
		name   string
		envKey string
		setSec func(*Section, string)
		setFlg func(*Flags, string)
		get    func(Settings) string
		vals   [4]string // flag, env, profile, main
		def    string
	}
	atoi := func(s string) int { var n int; fmt.Sscan(s, &n); return n }
	fields := []field{
		{"driver", "DBCLI_DRIVER", func(s *Section, v string) { s.Driver = &v }, func(f *Flags, v string) { f.Driver = &v },
			func(s Settings) string { return s.Driver }, [4]string{"mysql", "sqlite", "postgres", "mysql"}, ""},
		{"host", "DBCLI_HOST", func(s *Section, v string) { s.Host = &v }, func(f *Flags, v string) { f.Host = &v },
			func(s Settings) string { return s.Host }, [4]string{"hf", "he", "hp", "hm"}, ""},
		{"port", "DBCLI_PORT", func(s *Section, v string) { s.Port = ptr(atoi(v)) }, func(f *Flags, v string) { f.Port = ptr(atoi(v)) },
			func(s Settings) string { return fmt.Sprint(s.Port) }, [4]string{"1", "2", "3", "4"}, "0"},
		{"user", "DBCLI_USER", func(s *Section, v string) { s.User = &v }, func(f *Flags, v string) { f.User = &v },
			func(s Settings) string { return s.User }, [4]string{"uf", "ue", "up", "um"}, ""},
		{"database", "DBCLI_DATABASE", func(s *Section, v string) { s.Database = &v }, func(f *Flags, v string) { f.Database = &v },
			func(s Settings) string { return s.Database }, [4]string{"df", "de", "dp", "dm"}, ""},
		{"output_format", "DBCLI_OUTPUT_FORMAT", func(s *Section, v string) { s.OutputFormat = &v }, func(f *Flags, v string) { f.Format = &v },
			func(s Settings) string { return s.OutputFormat }, [4]string{"csv", "json", "table", "vertical"}, "fancy_grid"},
	}
	for _, fd := range fields {
		// i = highest layer set; every layer from i down holds its own value.
		for i := 0; i <= 4; i++ {
			flags := Flags{Profile: "p"}
			e := map[string]string{}
			mainV, profV := "", ""
			if i <= 0 {
				fd.setFlg(&flags, fd.vals[0])
			}
			if i <= 1 {
				e[fd.envKey] = fd.vals[1]
			}
			if i <= 2 {
				profV = fd.vals[2]
			}
			if i <= 3 {
				mainV = fd.vals[3]
			}
			s, err := Resolve(layered(fd.setSec, mainV, profV), flags, env(e))
			if err != nil {
				t.Fatalf("%s layer %d: %v", fd.name, i, err)
			}
			want := fd.def
			if i < 4 {
				want = fd.vals[i]
			}
			if got := fd.get(s); got != want {
				t.Errorf("%s with top layer %d: got %q want %q", fd.name, i, got, want)
			}
		}
	}
}

func TestReadOnlyIsOneWay(t *testing.T) {
	prof := &File{Profiles: map[string]Section{"p": {ReadOnly: ptr(true)}}}
	for name, tc := range map[string]struct {
		f     *File
		flags Flags
		env   map[string]string
		want  bool
	}{
		"flag false over profile true": {prof, Flags{Profile: "p", ReadOnly: ptr(false)}, nil, true},
		"env false over profile true":  {prof, Flags{Profile: "p"}, map[string]string{"DBCLI_READ_ONLY": "false"}, true},
		"profile false over main true": {&File{Main: MainSection{Section: Section{ReadOnly: ptr(true)}},
			Profiles: map[string]Section{"p": {ReadOnly: ptr(false)}}}, Flags{Profile: "p"}, nil, true},
		"env true":  {&File{}, Flags{}, map[string]string{"DBCLI_READ_ONLY": "1"}, true},
		"flag true": {&File{}, Flags{ReadOnly: ptr(true)}, nil, true},
		"none":      {&File{}, Flags{}, nil, false},
		"all false": {&File{Main: MainSection{Section: Section{ReadOnly: ptr(false)}}}, Flags{ReadOnly: ptr(false)}, nil, false},
	} {
		s, err := Resolve(tc.f, tc.flags, env(tc.env))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.ReadOnly != tc.want {
			t.Errorf("%s: ReadOnly = %v", name, s.ReadOnly)
		}
	}
}

func TestDefaults(t *testing.T) {
	s, err := Resolve(&File{}, Flags{}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Settings{ConfirmDestructive: true, ConnectTimeout: 10, SmartCompletion: true, Timing: true,
		Pager: "viewer", OutputFormat: "fancy_grid", Theme: "auto", NullString: "<null>",
		HistoryFile: "default", Prompt: `\u@\h:\d\t> `, ContinuationPrompt: "default", RowLimit: 1000, MaxCellWidth: 128}
	if s != want {
		t.Fatalf("defaults:\n got %+v\nwant %+v", s, want)
	}
}

func TestMainOnlyAndFileOnlyKeys(t *testing.T) {
	f := &File{
		Main: MainSection{ConfirmDestructive: ptr(false), Section: Section{SSLCert: ptr("c.pem"), Timing: ptr(false)}},
		Profiles: map[string]Section{"p": {SSLKey: ptr("k.pem"), ConnectTimeout: ptr(3), Create: ptr(true),
			SSHHost: ptr("b"), SSHPort: ptr(2222), SSHUser: ptr("me"), SSHKey: ptr("~/.ssh/k"), SSLMode: ptr("require"), SSLCA: ptr("ca")}},
	}
	s, err := Resolve(f, Flags{Profile: "p"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.ConfirmDestructive || s.SSLCert != "c.pem" || s.SSLKey != "k.pem" || s.ConnectTimeout != 3 || !s.Create ||
		s.SSHHost != "b" || s.SSHPort != 2222 || s.SSHUser != "me" || s.SSHKey != "~/.ssh/k" || s.Timing ||
		s.SSLMode != "require" || s.SSLCA != "ca" {
		t.Fatalf("got %+v", s)
	}
	s, _ = Resolve(f, Flags{Profile: "p", Create: ptr(false)}, env(nil))
	if s.Create {
		t.Error("--create=false should override the profile")
	}
}

func TestProfileSelection(t *testing.T) {
	f := &File{Main: MainSection{DefaultProfile: ptr("a")},
		Profiles: map[string]Section{"a": {Host: ptr("ha")}, "b": {Host: ptr("hb")}, "c": {Host: ptr("hc")}}}
	for name, tc := range map[string]struct {
		flags Flags
		env   map[string]string
		want  string
	}{
		"default_profile": {Flags{}, nil, "ha"},
		"env":             {Flags{}, map[string]string{"DBCLI_PROFILE": "b"}, "hb"},
		"positional":      {Flags{Positional: "c"}, map[string]string{"DBCLI_PROFILE": "b"}, "hc"},
		"flag":            {Flags{Profile: "b"}, nil, "hb"},
	} {
		s, err := Resolve(f, tc.flags, env(tc.env))
		if err != nil || s.Host != tc.want {
			t.Errorf("%s: host %q err %v", name, s.Host, err)
		}
	}
	for name, tc := range map[string]struct {
		flags Flags
		env   map[string]string
	}{
		"unknown flag":       {Flags{Profile: "zz"}, nil},
		"unknown env":        {Flags{}, map[string]string{"DBCLI_PROFILE": "zz"}},
		"unknown positional": {Flags{Positional: "zz"}, nil},
	} {
		_, err := Resolve(f, tc.flags, env(tc.env))
		if err == nil || !strings.Contains(err.Error(), "a, b, c") {
			t.Errorf("%s: want error listing profiles, got %v", name, err)
		}
	}
	_, err := Resolve(&File{Main: MainSection{DefaultProfile: ptr("x")}}, Flags{}, env(nil))
	if err == nil || !strings.Contains(err.Error(), "default_profile") {
		t.Errorf("bad default_profile: %v", err)
	}
}

func TestEnvErrorsNameVariable(t *testing.T) {
	for k, v := range map[string]string{"DBCLI_PORT": "abc", "DBCLI_READ_ONLY": "maybe", "DBCLI_OUTPUT_FORMAT": "xml"} {
		_, err := Resolve(&File{}, Flags{}, env(map[string]string{k: v}))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
	_, err := Resolve(&File{}, Flags{Format: ptr("xml")}, env(nil))
	if err == nil || !strings.Contains(err.Error(), "--format") {
		t.Errorf("--format xml: %v", err)
	}
}

func TestPasswordRedacted(t *testing.T) {
	const pw = "hunter2-secret"
	s, err := Resolve(&File{}, Flags{Password: ptr(pw)}, env(nil))
	if err != nil || s.Password != pw {
		t.Fatalf("password not resolved: %v", err)
	}
	for _, out := range []string{fmt.Sprintf("%v %+v %s %#v %q", s, s, s, s, s), s.String(), fmt.Sprint(&s)} {
		if strings.Contains(out, pw) {
			t.Fatalf("password leaked: %s", out)
		}
		if !strings.Contains(out, "***") {
			t.Fatalf("no redaction marker: %s", out)
		}
	}
	if s.Password != pw {
		t.Fatal("formatting changed the value")
	}
	// Empty password prints empty, not ***.
	if strings.Contains(fmt.Sprint(Settings{}), "***") {
		t.Error("empty password shown as ***")
	}
}

func TestURLArgument(t *testing.T) {
	s, err := Resolve(&File{}, Flags{Positional: "postgres://u:p%40ss@h:5433/d"}, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if s.Driver != "postgres" || s.User != "u" || s.Password != "p@ss" || s.Host != "h" || s.Port != 5433 || s.Database != "d" {
		t.Fatalf("got %+v (password %q)", s, s.Password)
	}
	s, err = Resolve(&File{}, Flags{Positional: "mysql://root@db/shop", Host: ptr("other")}, env(map[string]string{"DBCLI_DATABASE": "x"}))
	if err != nil || s.Driver != "mysql" || s.Port != 0 || s.Host != "other" || s.Database != "shop" || s.User != "root" {
		t.Fatalf("flag over URL over env: %+v %v", s, err)
	}
	for arg, d := range map[string]string{"crdb://root@h/d": "cockroachdb", "yugabyte://h/d": "yugabytedb", "tidb://h/d": "tidb", "mariadb://h/d": "mysql", "oracle://app@h:1521/FREEPDB1": "oracle"} {
		if s, err := Resolve(&File{}, Flags{Positional: arg}, env(nil)); err != nil || s.Driver != d {
			t.Errorf("%s: driver %q, %v", arg, s.Driver, err)
		}
	}
	s, err = Resolve(&File{}, Flags{Positional: "mysql://h/d?sslmode=verify-full&sslrootcert=ca.pem&sslcert=c.pem&sslkey=c.key"}, env(nil))
	if err != nil || s.SSLMode != "verify-full" || s.SSLCA != "ca.pem" || s.SSLCert != "c.pem" || s.SSLKey != "c.key" {
		t.Fatalf("URL ssl parameters: %+v %v", s, err)
	}
	for arg, want := range map[string]string{
		"postgres://u:pw@h/d?sslmode=requre&x=1":  `unknown URL parameter "x"`,
		"postgres://u:pw@h/d?sslmode=a&sslmode=b": `URL parameter "sslmode" is given twice`,
		"db2://u@h/d":           "unknown URL scheme",
		"postgres://u:pw@h:x/d": "not a valid URL",
		"postgres://u:pw@h:0/d": "port",
		"sqlite://name":         "has a host",
	} {
		_, err := Resolve(&File{}, Flags{Positional: arg}, env(nil))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %q, got %v", arg, want, err)
		} else if strings.Contains(err.Error(), "pw") {
			t.Errorf("%s: error leaks the password: %v", arg, err)
		}
	}
}

func TestSQLiteArgument(t *testing.T) {
	for arg, want := range map[string]string{
		"data.db": "data.db", "X.SQLITE3": "X.SQLITE3", "a.db3": "a.db3", "b.sqlite": "b.sqlite", ":memory:": ":memory:",
		"sqlite:rel.db": "rel.db", "sqlite:///abs/path.db": "/abs/path.db",
	} {
		s, err := Resolve(&File{}, Flags{Positional: arg}, env(map[string]string{"DBCLI_DRIVER": "postgres"}))
		if err != nil || s.Driver != "sqlite" || s.Database != want {
			t.Errorf("%s: %+v %v", arg, s, err)
		}
	}
	// A profile with that name wins.
	f := &File{Profiles: map[string]Section{"data.db": {Driver: ptr("mysql")}}}
	if s, _ := Resolve(f, Flags{Positional: "data.db"}, env(nil)); s.Driver != "mysql" {
		t.Errorf("profile should win: %+v", s)
	}
}

func TestCompatEnv(t *testing.T) {
	pg := map[string]string{"PGHOST": "pghost", "PGPORT": "6543", "PGUSER": "pgu", "PGPASSWORD": "pgpw-secret",
		"PGDATABASE": "pgdb", "PGSSLMODE": "verify-full", "PGSSLROOTCERT": "ca.pem",
		"PGSSLCERT": "client.pem", "PGSSLKEY": "client.key",
		"MYSQL_HOST": "myhost", "MYSQL_TCP_PORT": "3307", "MYSQL_PWD": "mypw"}
	s, err := Resolve(&File{}, Flags{Driver: ptr("postgres")}, env(pg))
	if err != nil {
		t.Fatal(err)
	}
	if s.Host != "pghost" || s.Port != 6543 || s.User != "pgu" || s.Password != "pgpw-secret" || s.Database != "pgdb" ||
		s.SSLMode != "verify-full" || s.SSLCA != "ca.pem" || s.SSLCert != "client.pem" || s.SSLKey != "client.key" {
		t.Fatalf("postgres compat: %+v", s)
	}
	if strings.Contains(fmt.Sprintf("%v%+v", s, s), "pgpw-secret") {
		t.Fatal("PGPASSWORD leaked")
	}
	s, _ = Resolve(&File{}, Flags{Driver: ptr("mysql")}, env(pg))
	if s.Host != "myhost" || s.Port != 3307 || s.Password != "mypw" || s.User != "" || s.Database != "" {
		t.Fatalf("mysql compat: %+v", s)
	}
	// Never over a profile's host or [main]; never with no driver.
	f := &File{Main: MainSection{Section: Section{Port: ptr(1)}}, Profiles: map[string]Section{"p": {Driver: ptr("postgres"), Host: ptr("profhost")}}}
	s, _ = Resolve(f, Flags{Profile: "p"}, env(pg))
	if s.Host != "profhost" || s.Port != 1 || s.User != "pgu" {
		t.Fatalf("compat over profile: %+v", s)
	}
	if s, _ = Resolve(&File{}, Flags{}, env(pg)); s.Host != "" {
		t.Fatalf("compat with no driver: %+v", s)
	}
	_, err = Resolve(&File{}, Flags{Driver: ptr("postgres")}, env(map[string]string{"PGPORT": "abc"}))
	if err == nil || !strings.Contains(err.Error(), "PGPORT") {
		t.Fatalf("PGPORT=abc: %v", err)
	}
}

func TestProfileURL(t *testing.T) {
	file := &File{
		Main: MainSection{Section: Section{User: ptr("main-user")}},
		Profiles: map[string]Section{
			"a":    {URL: ptr("postgres://u:p%40ss@h:5433/d?sslmode=require")},
			"b":    {URL: ptr("mysql://root@db/shop"), Password: ptr("pw"), Database: ptr("other"), ReadOnly: ptr(true)},
			"lite": {URL: ptr("shop.db")},
			"bad":  {URL: ptr("nope")},
		},
	}
	s, err := Resolve(file, Flags{Profile: "a"}, env(nil))
	if err != nil || s.Driver != "postgres" || s.User != "u" || s.Password != "p@ss" || s.Host != "h" || s.Port != 5433 || s.Database != "d" || s.SSLMode != "require" {
		t.Fatalf("url profile: %+v %v", s, err)
	}
	// keys beside the url win over its parts; other keys still apply
	s, err = Resolve(file, Flags{Profile: "b"}, env(nil))
	if err != nil || s.Driver != "mysql" || s.User != "root" || s.Password != "pw" || s.Database != "other" || !s.ReadOnly {
		t.Fatalf("url with keys: %+v %v", s, err)
	}
	// a flag still wins over the profile's url
	s, err = Resolve(file, Flags{Profile: "a", Host: ptr("x")}, env(nil))
	if err != nil || s.Host != "x" || s.Database != "d" {
		t.Fatalf("flag over url: %+v %v", s, err)
	}
	if s, err = Resolve(file, Flags{Positional: "lite"}, env(nil)); err != nil || s.Driver != "sqlite" || s.Database != "shop.db" {
		t.Fatalf("sqlite url: %+v %v", s, err)
	}
	_, err = Resolve(file, Flags{Profile: "bad"}, env(nil))
	if err == nil || !strings.Contains(err.Error(), "[profile.bad] url") || strings.Contains(err.Error(), "nope") {
		t.Fatalf("bad url: %v", err)
	}
}
