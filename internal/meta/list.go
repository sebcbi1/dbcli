package meta

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
)

var kindNames = map[schema.Kind][2]string{ // list type, describe title
	schema.Table:            {"table", "Table"},
	schema.View:             {"view", "View"},
	schema.MaterializedView: {"materialized view", "Materialized view"},
	schema.ForeignTable:     {"foreign table", "Foreign table"},
}

func (h *Handler) unavailable() error {
	return fmt.Errorf("schema introspection is not available for driver %s", h.d.Driver)
}

const txnNotice = "schema may be stale: inside a transaction"

// snapshot refreshes the schema (bounded, cancellable, never inside a transaction) and
// returns the snapshot to read, with a notice when it may be stale.
// shortcut: temporary tables are not listed, schema loads from the pool and cannot see them (SPEC-schema.md).
func (c *call) snapshot() (*schema.Snapshot, string, error) {
	k := c.h.d.Cache
	if k == nil {
		return nil, "", c.h.unavailable()
	}
	if c.s.InTxn {
		if snap := k.Snapshot(); snap != nil {
			return snap, txnNotice, nil
		}
		return nil, "", errors.New("schema not loaded yet")
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.h.bound)
	err := k.Refresh(ctx)
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
	cancel()
	snap := k.Snapshot()
	switch {
	case errors.Is(err, schema.ErrUnsupported):
		return nil, "", c.h.unavailable()
	case c.ctx.Err() != nil:
		return nil, "", c.ctx.Err()
	case err == nil && snap != nil:
		return snap, "", nil
	case err == nil:
		err = errors.New("no snapshot")
	}
	cause := output.EscapeText(err.Error())
	if timedOut {
		cause = fmt.Sprintf("refresh took longer than %g s", c.h.bound.Seconds())
	}
	switch {
	case snap != nil:
		return snap, fmt.Sprintf("schema may be stale (loaded %s): %s", snap.Loaded.Format(time.TimeOnly), cause), nil
	case timedOut:
		return nil, "", errors.New("schema is still loading, try again")
	}
	return nil, "", fmt.Errorf("schema not available: %s", cause)
}

func cmdTables(c *call) (repl.MetaResult, error) {
	return c.list(func(r *schema.Relation) bool { return r.Kind == schema.Table }, false)
}

func cmdViews(c *call) (repl.MetaResult, error) {
	return c.list(func(r *schema.Relation) bool { return r.Kind == schema.View }, false)
}

func cmdMatViews(c *call) (repl.MetaResult, error) {
	return c.list(func(r *schema.Relation) bool { return r.Kind == schema.MaterializedView }, false)
}

func cmdDescribe(c *call) (repl.MetaResult, error)     { return c.describeCmd(false) }
func cmdDescribePlus(c *call) (repl.MetaResult, error) { return c.describeCmd(true) }

// ref names one object whose definition \d+ asks for.
type ref struct{ schema, name string }

// inScope keeps the rows of a listing (Schema first) that \d shows: on PostgreSQL the search path, as the snapshot rows are.
func (c *call) inScope(snap *schema.Snapshot, rows [][]string) [][]string {
	if !c.h.dia.pathOnly {
		return rows
	}
	var out [][]string
	for _, r := range rows {
		if slices.Contains(snap.SearchPath, r[0]) {
			out = append(out, r)
		}
	}
	return out
}

// describeCmd is \d and \d+. Without a name it lists; with one it describes the relation or the other
// object of that name, and \d+ adds the DDL of each object described.
func (c *call) describeCmd(plus bool) (repl.MetaResult, error) {
	if len(c.args) == 0 {
		if plus { // the same rows as \d with owner, size and description, all from the server
			snap, notice, err := c.snapshot() // the search path decides which schemas \d shows
			if err != nil {
				return repl.MetaResult{}, err
			}
			l, err := c.objects("all", "", "", true)
			if err != nil {
				return repl.MetaResult{}, err
			}
			l.Rows = c.inScope(snap, l.Rows)
			return repl.MetaResult{Notice: notice}, c.render(l)
		}
		return c.list(func(*schema.Relation) bool { return true }, true)
	}
	parts, err := c.name()
	if err != nil {
		return repl.MetaResult{}, err
	}
	pattern := strings.ContainsAny(c.args[0].Raw, "*?") // as in \dt: describe every match (psql)
	if plus && pattern {
		return repl.MetaResult{}, c.usage(`\d+ takes one object; use \d+ with no name to list`)
	}
	snap, notice, err := c.snapshot()
	if err != nil {
		return repl.MetaResult{}, err
	}
	res := repl.MetaResult{Notice: notice}
	if pattern {
		rels := c.h.dia.filter(snap, parts, func(*schema.Relation) bool { return true })
		if len(rels) == 0 {
			print, _, err := c.otherObjects(false, notFoundErr(fmt.Sprintf("Did not find any relation named %s.", show(c.args[0].Raw))))
			if err != nil {
				return res, err
			}
			return res, print()
		}
		return res, c.describeAll(snap, rels)
	}
	var (
		refs  []ref
		print func() error
	)
	r, err := c.h.dia.resolve(snap, c.args[0].Raw, parts)
	var nf notFoundErr
	switch {
	case err == nil:
		refs = []ref{{r.Schema, r.Name}}
		print = func() error { return describe(c.out, snap, r, c.opts) }
	case errors.As(err, &nf):
		if print, refs, err = c.otherObjects(plus, nf); err != nil {
			return res, err
		}
	default:
		return repl.MetaResult{}, err
	}
	if !plus {
		return res, print()
	}
	defs, err := c.definitions(refs)
	if err != nil {
		return res, err
	}
	if c.opts.Format == output.FormatCSV || c.opts.Format == output.FormatJSON { // one table a script can parse: the DDL
		t := output.Table{Columns: []string{"ddl"}}
		for _, d := range defs {
			t.Rows = append(t.Rows, []any{d})
		}
		_, err = output.RenderTable(c.out, t, c.opts)
		return res, err
	}
	if err := print(); err != nil {
		return res, err
	}
	return res, c.printDDL(defs)
}

// definitions asks Deps.Definition for each object, bounded and cancellable like \l.
func (c *call) definitions(refs []ref) ([]string, error) {
	if c.h.d.Definition == nil {
		return nil, c.h.notAvailable()
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.h.bound)
	defer cancel()
	var out []string
	seen := map[ref]bool{}
	for _, r := range refs {
		if seen[r] {
			continue
		}
		seen[r] = true
		d, err := c.h.d.Definition(ctx, r.schema, r.name)
		switch {
		case errors.Is(err, schema.ErrUnsupported):
			return nil, c.h.notAvailable()
		case c.ctx.Err() != nil:
			return nil, c.ctx.Err()
		case err != nil:
			return nil, err
		}
		out = append(out, d...)
	}
	return out, nil
}

// printDDL writes the DDL section of \d+ after the description. On a terminal each line is escaped, so a
// definition cannot carry a control sequence; to a file the text is exact.
func (c *call) printDDL(defs []string) error {
	if _, err := io.WriteString(c.out, "\nDDL:\n"); err != nil {
		return err
	}
	if len(defs) == 0 {
		_, err := io.WriteString(c.out, "-- dbcli has no definition for this object\n")
		return err
	}
	for i, d := range defs {
		if i > 0 {
			if _, err := io.WriteString(c.out, "\n"); err != nil {
				return err
			}
		}
		if c.opts.Terminal {
			lines := strings.Split(strings.TrimRight(d, "\n"), "\n")
			for j, l := range lines {
				lines[j] = output.EscapeText(l)
			}
			d = strings.Join(lines, "\n")
		}
		if _, err := io.WriteString(c.out, strings.TrimRight(d, "\n")+"\n"); err != nil {
			return err
		}
	}
	return nil
}

// name parses the optional single name argument before any wait, so a typo fails at once.
func (c *call) name() ([]part, error) {
	if err := c.maxArgs(1); err != nil || len(c.args) == 0 {
		return nil, err
	}
	parts, err := parseName(c.args[0].Raw)
	if err != nil {
		return nil, c.usage(err.Error())
	}
	return parts, nil
}

// describeAll writes \d <pattern>: each match, separated by a blank line.
// shortcut: a relation with * or ? in its name is described with a pattern, so it may match others too; quote-aware wildcards when a user has one.
func (c *call) describeAll(snap *schema.Snapshot, rels []*schema.Relation) error {
	switch {
	case len(rels) == 0:
		return fmt.Errorf("Did not find any relation named %s.", show(c.args[0].Raw))
	case len(rels) > 1 && (c.opts.Format == output.FormatCSV || c.opts.Format == output.FormatJSON):
		return fmt.Errorf("%s matches %d relations; csv and json output describe one, name a single relation", show(c.args[0].Raw), len(rels))
	}
	for i, r := range rels {
		if i > 0 {
			if _, err := io.WriteString(c.out, "\n"); err != nil {
				return err
			}
		}
		if err := describe(c.out, snap, r, c.opts); err != nil {
			return err
		}
	}
	return nil
}

// list is \dt and \d with no name: Schema, Name, Type. With other, \d adds the kinds that are not in the
// snapshot (sequences, routines, domains, types, text search configurations, extensions) where the driver has them.
func (c *call) list(keep func(*schema.Relation) bool, other bool) (repl.MetaResult, error) {
	parts, err := c.name()
	if err != nil {
		return repl.MetaResult{}, err
	}
	snap, notice, err := c.snapshot()
	if err != nil {
		return repl.MetaResult{}, err
	}
	rels := c.h.dia.filter(snap, parts, keep)
	t := output.Table{Columns: []string{"Schema", "Name", "Type"}}
	for _, r := range rels {
		t.Rows = append(t.Rows, []any{r.Schema, r.Name, kindNames[r.Kind][0]})
	}
	if other {
		l, ok, err := c.try("other", "", "", false)
		switch {
		case err != nil && c.ctx.Err() != nil:
			return repl.MetaResult{}, err
		case err != nil: // the snapshot rows are still right; say what is missing
			notice = strings.TrimPrefix(notice+"\nsequences, routines and other kinds are not listed: "+err.Error(), "\n")
		case ok && len(l.Rows) > 0:
			for _, r := range c.inScope(snap, l.Rows) {
				t.Rows = append(t.Rows, []any{r[0], r[1], r[2]})
			}
			sort.SliceStable(t.Rows, func(i, j int) bool { // schema, then name, as the snapshot lists them
				a, b := t.Rows[i], t.Rows[j]
				return a[0].(string)+"\x00"+a[1].(string) < b[0].(string)+"\x00"+b[1].(string)
			})
		}
	}
	if c.h.dia.needsDB && len(snap.SearchPath) == 0 {
		notice = strings.TrimPrefix(notice+"\nno database selected; use \\c <database>", "\n")
	}
	_, err = output.RenderTable(c.out, t, c.opts)
	return repl.MetaResult{Notice: notice}, err
}

// otherObjects is \d <name> for a name that is not a relation: the \dX rows of every other kind that has it, each
// under a title. It returns the printer and the objects found; the printer is not run here, so \d+ can fail on
// the DDL before anything is written. Where the driver has no such listing the answer stays the relation error.
func (c *call) otherObjects(plus bool, notFound error) (print func() error, refs []ref, err error) {
	schemaPat, pattern, err := c.pattern()
	if err != nil {
		return nil, nil, err
	}
	type section struct {
		title string
		l     schema.Listing
	}
	var found []section
	for _, k := range []struct{ kind, title string }{{"s", "Sequence"}, {"i", "Index"}, {"f", "Routine"}, {"D", "Domain"}, {"T", "Type"}, {"F", "Text search configuration"}, {"x", "Extension"}} {
		l, ok, err := c.try(k.kind, schemaPat, pattern, plus && k.kind != "x") // \dx+ lists members, not the extension
		if err != nil {
			return nil, nil, err
		}
		if !ok {
			return nil, nil, notFound
		}
		if len(l.Rows) > 0 {
			found = append(found, section{k.title, l})
		}
	}
	if len(found) == 0 {
		return nil, nil, fmt.Errorf("Did not find any object named %s.", show(c.args[0].Raw))
	}
	rows := 0
	for _, f := range found {
		rows += len(f.l.Rows)
		sc, nc := slices.Index(f.l.Columns, "Schema"), slices.Index(f.l.Columns, "Name")
		for _, r := range f.l.Rows {
			refs = append(refs, ref{r[sc], r[nc]})
		}
	}
	machine := c.opts.Format == output.FormatCSV || c.opts.Format == output.FormatJSON
	if rows > 1 && machine && !plus { // \d+ prints only the ddl table, which holds one row per definition
		return nil, nil, fmt.Errorf("%s matches %d objects; csv and json output describe one, name a single object", show(c.args[0].Raw), rows)
	}
	o := c.opts
	o.Footer = false
	return func() error {
		for i, f := range found {
			if !machine {
				if i > 0 {
					if _, err := io.WriteString(c.out, "\n"); err != nil {
						return err
					}
				}
				if _, err := fmt.Fprintf(c.out, "%s:\n", f.title); err != nil {
					return err
				}
			}
			if err := c.renderWith(f.l, o); err != nil {
				return err
			}
		}
		return nil
	}, refs, nil
}

// describe writes \d <name>: a title, then one table per non-empty section.
// shortcut: \d shows no index method or predicate, CHECK constraints, ON DELETE/UPDATE actions, triggers, view definitions, inheritance or partitions; schema does not load them (SPEC-schema.md). Add a catalog fact in schema first, then a line here.
// shortcut: MySQL \d <other_db>.<t> is "not found" because schema loads the current database only; use \c <other_db>.
func describe(w io.Writer, snap *schema.Snapshot, r *schema.Relation, o output.Options) error {
	o.Footer = false
	cols := output.Table{Columns: []string{"Column", "Type", "Nullable", "Default"}}
	for _, col := range r.Columns {
		null := "not null"
		if col.Nullable {
			null = ""
		}
		cols.Rows = append(cols.Rows, []any{col.Name, col.Type, null, col.Default})
	}
	// shortcut: \d in csv/json shows columns only; use table or vertical for indexes and foreign keys. Add a sectioned JSON object when a script needs it.
	if o.Format == output.FormatCSV || o.Format == output.FormatJSON {
		_, err := output.RenderTable(w, cols, o)
		return err
	}
	idx := output.Table{Columns: []string{"Name", "Kind", "Columns"}}
	for _, i := range r.Indexes {
		kind := "index"
		if i.Primary {
			kind = "primary key"
		} else if i.Unique {
			kind = "unique"
		}
		idx.Rows = append(idx.Rows, []any{i.Name, kind, strings.Join(i.Columns, ", ")})
	}
	fks := output.Table{Columns: []string{"Name", "Columns", "References"}}
	for _, f := range r.ForeignKeys {
		fks.Rows = append(fks.Rows, []any{f.Name, strings.Join(f.Columns, ", "),
			fmt.Sprintf("%s.%s (%s)", f.RefSchema, f.RefTable, strings.Join(f.RefColumns, ", "))})
	}
	refs := output.Table{Columns: []string{"Table", "Constraint", "Columns"}}
	for _, x := range snap.Relations() {
		for _, f := range x.ForeignKeys {
			if f.RefSchema == r.Schema && f.RefTable == r.Name {
				refs.Rows = append(refs.Rows, []any{x.Schema + "." + x.Name, f.Name, strings.Join(f.Columns, ", ")})
			}
		}
	}
	if _, err := fmt.Fprintf(w, "%s \"%s.%s\"\n", kindNames[r.Kind][1], output.EscapeText(r.Schema), output.EscapeText(r.Name)); err != nil {
		return err
	}
	if _, err := output.RenderTable(w, cols, o); err != nil {
		return err
	}
	for _, sec := range []struct {
		title string
		t     output.Table
	}{{"Indexes:", idx}, {"Foreign keys:", fks}, {"Referenced by:", refs}} {
		if len(sec.t.Rows) == 0 {
			continue
		}
		if _, err := fmt.Fprintf(w, "\n%s\n", sec.title); err != nil {
			return err
		}
		if _, err := output.RenderTable(w, sec.t, o); err != nil {
			return err
		}
	}
	return nil
}

// cmdRefresh reloads the schema and waits for the full result.
func cmdRefresh(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(0); err != nil {
		return repl.MetaResult{}, err
	}
	k := c.h.d.Cache
	if k == nil {
		return repl.MetaResult{}, c.h.unavailable()
	}
	if c.s.InTxn {
		_, notice, err := c.snapshot()
		return repl.MetaResult{Notice: notice}, err
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.h.reBound)
	defer cancel()
	switch err := k.Refresh(ctx); {
	case errors.Is(err, schema.ErrUnsupported):
		return repl.MetaResult{}, c.h.unavailable()
	case c.ctx.Err() != nil:
		return repl.MetaResult{}, c.ctx.Err()
	case err != nil:
		return repl.MetaResult{}, err
	}
	var tables, views int
	if snap := k.Snapshot(); snap != nil {
		for _, r := range snap.Relations() {
			if r.Kind == schema.View || r.Kind == schema.MaterializedView {
				views++
			} else {
				tables++
			}
		}
	}
	return repl.MetaResult{Notice: fmt.Sprintf("Schema refreshed: %d tables, %d views.", tables, views)}, nil
}
