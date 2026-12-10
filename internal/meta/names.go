package meta

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/schema"
)

// glob compiles a \dt pattern: * any run, ? one character, the rest literal.
func glob(p string, ci bool) *regexp.Regexp {
	var b strings.Builder
	b.WriteString("^(?s)")
	if ci {
		b.WriteString("(?i)")
	}
	for _, r := range p {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteByte('$')
	return regexp.MustCompile(b.String())
}

// filter returns the relations of snap that a list shows for the pattern parts (none: all in scope).
// MySQL and SQLite: an exact match wins, else unquoted parts match case-insensitively.
func (d dialect) filter(snap *schema.Snapshot, parts []part, keep func(*schema.Relation) bool) []*schema.Relation {
	for _, ci := range []bool{false, true} {
		if ci && d.fold {
			break
		}
		var re [2]*regexp.Regexp // schema, name
		for i, p := range parts {
			name := p.name
			if d.fold && !p.quoted {
				name = d.folded(name)
			}
			re[i+2-len(parts)] = glob(name, ci && !p.quoted)
		}
		var out []*schema.Relation
		for _, r := range snap.Relations() {
			inScope := re[0] != nil || !d.pathOnly || slices.Contains(snap.SearchPath, r.Schema)
			if keep(r) && inScope && (re[0] == nil || re[0].MatchString(r.Schema)) && (re[1] == nil || re[1].MatchString(r.Name)) {
				out = append(out, r)
			}
		}
		if len(out) > 0 || len(parts) == 0 {
			return out
		}
	}
	return nil
}

// resolve finds the one relation the parts of a \d name (typed as raw) name.
func (d dialect) resolve(snap *schema.Snapshot, raw string, parts []part) (*schema.Relation, error) {
	names := make([]string, len(parts))
	for i, p := range parts {
		names[i] = p.name
		if d.fold && !p.quoted {
			names[i] = d.folded(p.name)
		}
	}
	if r, ok := snap.Lookup(names...); ok {
		return r, nil
	}
	var found []*schema.Relation
	if !d.fold {
		for _, r := range snap.Relations() {
			got := []string{r.Schema, r.Name}[2-len(parts):]
			if len(parts) == 1 && !slices.Contains(snap.SearchPath, r.Schema) {
				continue
			}
			ok := true
			for i, p := range parts {
				ok = ok && (got[i] == p.name || !p.quoted && strings.EqualFold(got[i], p.name))
			}
			if ok {
				found = append(found, r)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, notFoundErr(fmt.Sprintf("Did not find any relation named %s.", show(raw)))
	case 1:
		return found[0], nil
	}
	list := make([]string, len(found))
	for i, r := range found {
		list[i] = output.EscapeText(strings.Join([]string{r.Schema, r.Name}[2-len(parts):], "."))
	}
	return nil, fmt.Errorf("%s is ambiguous: %s", show(raw), strings.Join(list, ", "))
}

// notFoundErr is a relation lookup that found nothing; \d then looks in the other object kinds.
type notFoundErr string

func (e notFoundErr) Error() string { return string(e) }
