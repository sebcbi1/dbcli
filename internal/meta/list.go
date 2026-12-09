package meta

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	return c.list(func(r *schema.Relation) bool { return r.Kind == schema.Table })
}

func cmdDescribe(c *call) (repl.MetaResult, error) {
	if len(c.args) == 0 {
		return c.list(func(*schema.Relation) bool { return true })
	}
	parts, err := c.name()
	if err != nil {
		return repl.MetaResult{}, err
	}
	snap, notice, err := c.snapshot()
	if err != nil {
		return repl.MetaResult{}, err
	}
	if strings.ContainsAny(c.args[0].Raw, "*?") { // a pattern, as in \dt: describe every match (psql)
		return repl.MetaResult{Notice: notice}, c.describeAll(snap, c.h.dia.filter(snap, parts, func(*schema.Relation) bool { return true }))
	}
	r, err := c.h.dia.resolve(snap, c.args[0].Raw, parts)
	if err != nil {
		return repl.MetaResult{}, err
	}
	return repl.MetaResult{Notice: notice}, describe(c.out, snap, r, c.opts)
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

// list is \dt and \d with no name: Schema, Name, Type.
func (c *call) list(keep func(*schema.Relation) bool) (repl.MetaResult, error) {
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
	if c.h.dia.needsDB && len(snap.SearchPath) == 0 {
		notice = strings.TrimPrefix(notice+"\nno database selected; use \\c <database>", "\n")
	}
	_, err = output.RenderTable(c.out, t, c.opts)
	return repl.MetaResult{Notice: notice}, err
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
