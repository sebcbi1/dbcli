package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestWriteDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.toml")
	if ok, err := WriteDefault(p); !ok || err != nil {
		t.Fatalf("first write: %v %v", ok, err)
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(p)
		dir, _ := os.Stat(filepath.Dir(p))
		if st.Mode().Perm() != 0o600 || dir.Mode().Perm() != 0o700 {
			t.Fatalf("modes %o %o", st.Mode().Perm(), dir.Mode().Perm())
		}
	}
	if err := os.WriteFile(p, []byte("[main]\ntiming = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ok, err := WriteDefault(p); ok || err != nil {
		t.Fatalf("existing file: %v %v", ok, err)
	}
	if b, _ := os.ReadFile(p); string(b) != "[main]\ntiming = false\n" {
		t.Fatalf("existing file changed: %q", b)
	}
}

// The template, as written and with every [main] key uncommented, gives the
// built-in defaults, and it names every key the file accepts.
func TestDefaultTemplateMatchesDefaults(t *testing.T) {
	resolve := func(text string) Settings {
		t.Helper()
		p := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := Load(p, true)
		if err != nil || len(f.Warnings) > 0 {
			t.Fatalf("load: %v %v\n%s", err, f, text)
		}
		s, err := Resolve(f, Flags{}, func(string) string { return "" })
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	tmpl := string(defaultFile)
	want := resolve("")
	if got := resolve(tmpl); got != want {
		t.Fatalf("template as written:\n got %+v\nwant %+v", got, want)
	}
	i := strings.Index(tmpl, "# A profile")
	main, rest := tmpl[:i], tmpl[i:]
	main = regexp.MustCompile(`(?m)^# ([a-z_]+ = )`).ReplaceAllString(main, "$1")
	if !strings.Contains(main, "\nmax_cell_width = 128") {
		t.Fatal("nothing was uncommented")
	}
	main = strings.Replace(main, `default_profile = "local"`, "", 1) // no such profile here
	if got := resolve(main + rest); got != want {
		t.Fatalf("defaults uncommented:\n got %+v\nwant %+v", got, want)
	}
	for _, typ := range []reflect.Type{reflect.TypeOf(Section{}), reflect.TypeOf(MainSection{})} {
		for i := range typ.NumField() {
			if key := typ.Field(i).Tag.Get("toml"); key != "" && !strings.Contains(tmpl, "# "+key+" = ") {
				t.Errorf("template does not document %q", key)
			}
		}
	}
}

func TestWriteTableKeepsTemplateComments(t *testing.T) {
	resetBackups()
	p := filepath.Join(t.TempDir(), "config.toml")
	if _, err := WriteDefault(p); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteTable(p, "named_queries", map[string]string{"top": "select 1"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "# max_cell_width = 128") {
		t.Fatalf("comments lost:\n%s", b)
	}
}

func TestSplice(t *testing.T) {
	want := func(text string, m map[string]string) map[string]any {
		all := map[string]any{}
		if _, err := toml.Decode(text, &all); err != nil {
			t.Fatal(err)
		}
		all["named_queries"] = m
		return all
	}
	m := map[string]string{"top": "select 1"}
	for _, c := range []struct{ name, in, out string }{
		{"middle", "# head\n[main]\ntiming = false\n\n[named_queries]\nold = \"x\"\n# old note\n\n# ssh\n[profile.a]\nport = 1\n",
			"# head\n[main]\ntiming = false\n\n[named_queries]\ntop = \"select 1\"\n\n# old note\n\n# ssh\n[profile.a]\nport = 1\n"},
		{"last", "[main]\n# keep\ntiming = false\n[named_queries]\nold = \"x\"\n",
			"[main]\n# keep\ntiming = false\n[named_queries]\ntop = \"select 1\"\n"},
		{"append", "[main]\ntiming = false # keep", "[main]\ntiming = false # keep\n\n[named_queries]\ntop = \"select 1\"\n"},
		{"empty", "", "[named_queries]\ntop = \"select 1\"\n"},
	} {
		got, ok := splice([]byte(c.in), "named_queries", m, want(c.in, m))
		if !ok || string(got) != c.out {
			t.Errorf("%s: ok=%v\n got %q\nwant %q", c.name, ok, got, c.out)
		}
	}
	dotted := "[main]\ntiming = false\nnamed_queries.old = \"x\"\n"
	if _, ok := splice([]byte(dotted), "named_queries", m, map[string]any{"main": map[string]any{"timing": false}, "named_queries": m}); ok {
		t.Error("a splice that would not decode to the same values must be refused")
	}
}
