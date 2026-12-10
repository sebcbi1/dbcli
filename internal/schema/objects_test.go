package schema

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
)

// \dX patterns: * and ? are the wildcards, % _ and \ match only themselves.
func TestLikePattern(t *testing.T) {
	for in, want := range map[string]string{
		"":          "%",
		"*":         "%",
		"pa*":       "pa%",
		"a?c":       "a_c",
		"a_b":       `a\_b`,
		"100%":      `100\%`,
		`a\b`:       `a\\b`,
		`a\*`:       `a\\%`,
		"my table*": "my table%",
	} {
		if got := likePattern(in); got != want {
			t.Errorf("likePattern(%q) = %q, want %q", in, got, want)
		}
	}
}

// Success 16: no query selects a password column.
func TestObjectQueriesSelectNoSecret(t *testing.T) {
	if len(pgObjects) < 6 {
		t.Fatalf("only %d listings", len(pgObjects))
	}
	for kind, o := range pgObjects {
		q := strings.ToLower(o.query)
		for _, bad := range []string{"rolpassword", "passwd", "usesysid"} {
			if strings.Contains(q, bad) {
				t.Errorf("listing %q reads %s", kind, bad)
			}
		}
		// the catalog name 'pg_authid' as an argument of shobj_description is fine; a read of the table is not.
		if regexp.MustCompile(`(from|join)\s+pg_authid`).MatchString(q) {
			t.Errorf("listing %q reads pg_authid", kind)
		}
		if !strings.Contains(o.query, "LIKE $1 ESCAPE '\\'") {
			t.Errorf("listing %q does not bind the pattern with ESCAPE", kind)
		}
		if o.plain < 1 || o.plain > len(o.columns) {
			t.Errorf("listing %q shows %d of %d columns", kind, o.plain, len(o.columns))
		}
	}
}

// A driver without an object catalog answers ErrUnsupported (meta prints "not available").
func TestObjectsUnsupportedKind(t *testing.T) {
	_, err := postgresCatalog{}.objects(context.Background(), nil, "zz", "", false)
	if !errors.Is(err, ErrUnsupported) {
		t.Errorf("unknown kind: %v", err)
	}
	if _, ok := objectCatalogs["sqlite"]; ok {
		t.Error("sqlite has an object catalog")
	}
}

// A schema pattern keeps the rows whose Schema column matches; a listing with no such column refuses it.
func TestInSchemas(t *testing.T) {
	l := Listing{Columns: []string{"Schema", "Name"}, Rows: [][]string{{"public", "a"}, {"pub_x", "b"}, {"app", "c"}, {"a.b", "d"}}}
	for pat, want := range map[string]int{"public": 1, "pub*": 2, "pub?x": 1, "pub_x": 1, "*": 4, "a.b": 1, "a?b": 1, "zz": 0} {
		got, err := inSchemas(l, "s", pat)
		if err != nil || len(got.Rows) != want {
			t.Errorf("schema %q: %d rows, want %d (%v)", pat, len(got.Rows), want, err)
		}
	}
	if _, err := inSchemas(Listing{Columns: []string{"Name"}}, "n", "x"); err == nil {
		t.Error(`\dn takes a schema part`)
	}
}

// The DDL queries read definitions and nothing of the account tables (Success 16 in SPEC-meta-commands.md).
func TestDefinitionQueriesSelectNoSecret(t *testing.T) {
	if len(pgDefinitionQueries) < 4 {
		t.Fatalf("only %d definition queries", len(pgDefinitionQueries))
	}
	queries := map[string]string{"mysql kinds": mysqlKindsQuery}
	for _, d := range pgDefinitionQueries {
		queries["postgres "+d.step] = d.query
	}
	for name, query := range queries {
		q := strings.ToLower(query)
		for _, bad := range []string{"rolpassword", "passwd", "usesysid", "authentication_string", "mysql.user", "pg_shadow"} {
			if strings.Contains(q, bad) {
				t.Errorf("%s reads %s", name, bad)
			}
		}
		if regexp.MustCompile(`(from|join)\s+pg_authid`).MatchString(q) {
			t.Errorf("%s reads pg_authid", name)
		}
		if !strings.Contains(q, "$1") && !strings.Contains(q, "?") {
			t.Errorf("%s binds no schema or name", name)
		}
	}
}
