package schema

import (
	"testing"
	"time"
)

func rel(schema, name string) *Relation { return &Relation{Schema: schema, Name: name} }

func TestNewSnapshot(t *testing.T) {
	before := time.Now()
	s := NewSnapshot([]string{"app", "public"}, []*Relation{rel("public", "b"), rel("app", "z"), rel("public", "a"), rel("app", "b")})
	if s.Loaded.Before(before) || len(s.SearchPath) != 2 {
		t.Fatalf("Loaded %v, SearchPath %v", s.Loaded, s.SearchPath)
	}
	var got []string
	for _, r := range s.Relations() {
		got = append(got, r.Schema+"."+r.Name)
	}
	if want := "app.b app.z public.a public.b"; join(got) != want {
		t.Errorf("Relations = %s, want %s", join(got), want)
	}
	for _, c := range []struct {
		parts []string
		want  string
	}{
		{[]string{"b"}, "app.b"},
		{[]string{"a"}, "public.a"},
		{[]string{"public", "b"}, "public.b"},
		{[]string{"nope"}, ""},
		{[]string{"other", "a"}, ""},
		{[]string{"A"}, ""}, // exact compare
		{nil, ""},
		{[]string{"x", "y", "z"}, ""},
	} {
		r, ok := s.Lookup(c.parts...)
		got := ""
		if ok {
			got = r.Schema + "." + r.Name
		}
		if got != c.want {
			t.Errorf("Lookup(%q) = %q, want %q", c.parts, got, c.want)
		}
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += " "
		}
		out += x
	}
	return out
}
