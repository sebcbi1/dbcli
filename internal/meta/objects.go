package meta

import (
	"context"
	"errors"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
)

// objectKinds is the \dX table (SPEC-meta-commands.md, amendment 2026-12-10). letters follow \d and key the
// schema.Objects kind; plain is a snapshot command that already exists (\dt) or is added in table.go;
// plus is the help of the \dX+ word, "" when there is none.
var objectKinds = []struct {
	letters, help, plus string
	snapshot            bool // the plain word is a snapshot list, in table.go; only the + word is generated here
}{
	{"s", "list sequences", "list sequences with owner, size and description", false},
	{"f", "list functions and procedures", "list functions and procedures with owner, language, volatility and description", false},
	{"u", "list roles", "list roles with descriptions", false},
	{"n", "list schemas", "list schemas with owner and description", false},
	{"i", "list indexes", "list indexes with owner, size and description", false},
	{"p", "list access privileges", "", false},
	{"D", "list domains", "list domains with owner and description", false},
	{"E", "list foreign tables", "list foreign tables with owner, size and description", false},
	{"F", "list text search configurations", "list text search configurations with owner and description", false},
	{"T", "list data types", "list data types with owner and description", false},
	{"TS", "list data types, system ones too", "list data types, system ones too, with owner and description", false},
	{"b", "list tablespaces", "list tablespaces with size and description", false},
	{"dp", "list default access privileges", "", false},
	{"x", "list extensions", "list the objects each extension holds", false},
	{"t", "", "list tables with owner, size and description", true},
	{"v", "", "list views with owner and description", true},
	{"m", "", "list materialized views with owner, size and description", true},
}

// objectCommands builds the command rows of objectKinds: \dX and \dX+.
func objectCommands() []entry {
	var out []entry
	for _, k := range objectKinds {
		word := `\d` + k.letters
		if !k.snapshot {
			out = append(out, entry{Command{Name: word, Usage: word + " [pattern]", Help: k.help, Arg: ArgFree, Batch: true}, cmdObjects(k.letters, false)})
		}
		if k.plus != "" {
			out = append(out, entry{Command{Name: word + "+", Usage: word + "+ [pattern]", Help: k.plus, Arg: ArgFree, Batch: true}, cmdObjects(k.letters, true)})
		}
	}
	return out
}

// cmdObjects is one on-demand \dX or \dX+: the listing comes from Deps.Objects, formatted here, with no SQL.
func cmdObjects(kind string, plus bool) func(c *call) (repl.MetaResult, error) {
	return func(c *call) (repl.MetaResult, error) {
		schemaPat, pattern, err := c.pattern()
		if err != nil {
			return repl.MetaResult{}, err
		}
		l, err := c.objects(kind, schemaPat, pattern, plus)
		if err != nil {
			return repl.MetaResult{}, err
		}
		return repl.MetaResult{}, c.render(l)
	}
}

// pattern parses the optional argument as [schema.]name, folding unquoted parts as \dt does.
// shortcut: a name that holds * or ? is always a pattern here; quote-aware wildcards when a user has one.
func (c *call) pattern() (schemaPat, namePat string, err error) {
	if err := c.maxArgs(1); err != nil || len(c.args) == 0 {
		return "", "", err
	}
	parts, err := parseName(c.args[0].Raw)
	if err != nil {
		return "", "", c.usage(err.Error())
	}
	fold := func(p part) string {
		if c.h.dia.fold && !p.quoted {
			return c.h.dia.folded(p.name)
		}
		return p.name
	}
	if len(parts) == 2 {
		return fold(parts[0]), fold(parts[1]), nil
	}
	return "", fold(parts[0]), nil
}

// objects asks Deps.Objects, bounded and cancellable like \l; other drivers are "not available".
func (c *call) objects(kind, schemaPat, pattern string, plus bool) (schema.Listing, error) {
	if c.h.d.Objects == nil {
		return schema.Listing{}, c.h.notAvailable()
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.h.bound)
	defer cancel()
	l, err := c.h.d.Objects(ctx, kind, schemaPat, pattern, plus)
	switch {
	case errors.Is(err, schema.ErrUnsupported):
		return schema.Listing{}, c.h.notAvailable()
	case c.ctx.Err() != nil:
		return schema.Listing{}, c.ctx.Err()
	case err != nil:
		return schema.Listing{}, err
	}
	return l, nil
}

// unavailableErr is "not available for driver <name>"; \d asks for it by type to fall back to the snapshot.
type unavailableErr struct{ driver string }

func (e unavailableErr) Error() string { return "not available for driver " + e.driver }

func (h *Handler) notAvailable() error { return unavailableErr{h.d.Driver} }

// try is objects for a caller that has a fallback: ok is false when the driver has no such listing.
func (c *call) try(kind, schemaPat, pattern string, plus bool) (l schema.Listing, ok bool, err error) {
	l, err = c.objects(kind, schemaPat, pattern, plus)
	var un unavailableErr
	if errors.As(err, &un) {
		return schema.Listing{}, false, nil
	}
	return l, err == nil, err
}

// render prints a listing through the usual output path.
func (c *call) render(l schema.Listing) error { return c.renderWith(l, c.opts) }

func (c *call) renderWith(l schema.Listing, o output.Options) error {
	t := output.Table{Columns: l.Columns}
	for _, row := range l.Rows {
		cells := make([]any, len(row))
		for i, v := range row {
			cells[i] = v
		}
		t.Rows = append(t.Rows, cells)
	}
	_, err := output.RenderTable(c.out, t, o)
	return err
}
