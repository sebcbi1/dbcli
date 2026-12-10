package schema

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/sebcbi1/dbcli/internal/connection"
)

// Listing is an on-demand result: column names and rows of text, "" for NULL.
type Listing struct {
	Columns []string
	Rows    [][]string
}

// objectCatalog is the optional catalog side of the \dX commands (SPEC-meta-commands.md, amendment
// 2026-12-10): one read per command, never cached, never in the snapshot.
type objectCatalog interface {
	// objects lists one kind (the letters after \d) whose name matches the LIKE pattern;
	// plus adds the extra columns. An unknown kind is ErrUnsupported.
	objects(ctx context.Context, q queryer, kind, like string, plus bool) (Listing, error)
}

var objectCatalogs = map[string]objectCatalog{}

// Objects runs one \dX listing on the pool, as ListDatabases does. pattern matches the object name and
// schemaPattern the schema (both are \dt patterns, * and ?; "" for all). A driver without a listing
// returns ErrUnsupported; a schema pattern on a listing with no Schema column is an error.
func Objects(ctx context.Context, c *connection.Conn, kind, schemaPattern, pattern string, plus bool) (Listing, error) {
	cat, ok := objectCatalogs[c.Driver.Name()]
	if !ok {
		return Listing{}, ErrUnsupported
	}
	l, err := cat.objects(ctx, c.DB, kind, likePattern(pattern), plus)
	if err != nil || schemaPattern == "" {
		return l, err
	}
	return inSchemas(l, kind, schemaPattern)
}

// inSchemas keeps the rows whose Schema column matches the pattern.
func inSchemas(l Listing, kind, pattern string) (Listing, error) {
	col := slices.Index(l.Columns, "Schema")
	if col < 0 {
		return Listing{}, fmt.Errorf(`\d%s has no schema part`, kind)
	}
	var b strings.Builder
	b.WriteString("^(?s)")
	for _, r := range pattern {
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
	re := regexp.MustCompile(b.String())
	out := Listing{Columns: l.Columns}
	for _, r := range l.Rows {
		if re.MatchString(r[col]) {
			out.Rows = append(out.Rows, r)
		}
	}
	return out, nil
}

// likePattern turns a \dt pattern into a LIKE pattern for ESCAPE '\': * is %, ? is _,
// and a literal %, _ or \ is escaped so it matches only itself.
func likePattern(p string) string {
	if p == "" {
		return "%"
	}
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `*`, `%`, `?`, `_`).Replace(p)
}
