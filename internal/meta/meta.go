// Package meta runs the backslash commands: listing and describing relations,
// databases, reconnecting and the session switches. One table drives parsing,
// dispatch, \? and the names completion offers.
package meta

import (
	"context"
	"fmt"
	"io"
	"time"
	"unicode/utf8"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/schema"
)

// Schema is what the commands need from schema.Cache.
type Schema interface {
	Snapshot() *schema.Snapshot
	Refresh(ctx context.Context) error
}

type Deps struct {
	Driver     string                                                                                            // "postgres", "mysql", "sqlite"
	Cache      Schema                                                                                            // may be nil: \dt, \d and \refresh then say so
	Databases  func(ctx context.Context) ([]string, error)                                                       // closure over schema.ListDatabases
	Objects    func(ctx context.Context, kind, schemaPattern, pattern string, plus bool) (schema.Listing, error) // closure over schema.Objects
	Definition func(ctx context.Context, schemaName, name string) ([]string, error)                              // closure over schema.Definitions
	ExtraHelp  []string                                                                                          // lines \? appends; may be nil
}

// Handler implements repl.MetaHandler. Run is called from one goroutine at a time.
type Handler struct {
	d       Deps
	dia     dialect
	bound   time.Duration // Refresh wait for \dt and \d
	reBound time.Duration // Refresh wait for \refresh: the 30 s load plus the 2 s scope read
	xPrev   output.Format // the format \x off goes back to
}

func New(d Deps) *Handler {
	return &Handler{d: d, dia: dialectOf(d.Driver), bound: 10 * time.Second, reBound: 32 * time.Second}
}

type call struct {
	ctx  context.Context
	h    *Handler
	e    *entry
	s    *repl.Session
	out  io.Writer
	opts output.Options
	args []arg
}

// Run implements repl.MetaHandler.
func (h *Handler) Run(ctx context.Context, line string, s *repl.Session, out io.Writer) (repl.MetaResult, bool, error) {
	return h.run(ctx, line, s, out, s.RenderOptions(), false)
}

// Batch returns the adapter cmd/dbcli composes into noninteractive.Deps.Meta. It renders
// with o as given, runs only commands marked Batch and writes notices to stderr.
func (h *Handler) Batch(st config.Settings, o output.Options, stderr io.Writer) func(ctx context.Context, line string, w io.Writer) (quit bool, runSQL string, handled bool, err error) {
	return func(ctx context.Context, line string, w io.Writer) (bool, string, bool, error) {
		res, handled, err := h.run(ctx, line, &repl.Session{Settings: st, Output: o}, w, o, true)
		if res.Notice != "" {
			fmt.Fprintln(stderr, res.Notice)
		}
		return res.Quit, "", handled, err
	}
}

func (h *Handler) run(ctx context.Context, line string, s *repl.Session, out io.Writer, o output.Options, batch bool) (repl.MetaResult, bool, error) {
	word, rest := commandWord(cleanLine(line))
	e := lookup(word)
	if e == nil {
		return repl.MetaResult{}, false, nil
	}
	if batch && !e.Batch {
		return repl.MetaResult{}, true, fmt.Errorf("%s is not available in batch mode", word)
	}
	c := &call{ctx: ctx, h: h, e: e, s: s, out: out, opts: o}
	c.opts.RowLimit = 0 // meta lists never truncate
	var err error
	if c.args, err = splitArgs(rest); err != nil {
		return repl.MetaResult{}, true, c.usage(err.Error())
	}
	res, err := e.run(c)
	return res, true, err
}

// usage is every argument error: the problem, then the usage line.
func (c *call) usage(msg string) error {
	return fmt.Errorf("%s: %s. usage: %s", c.e.Name, msg, c.e.Usage)
}

// maxArgs checks the argument count.
func (c *call) maxArgs(n int) error {
	if len(c.args) > n {
		return c.usage("too many arguments")
	}
	return nil
}

// show quotes user text for a message: at most 40 runes, control characters escaped.
func show(s string) string {
	if utf8.RuneCountInString(s) > 40 {
		s = string([]rune(s)[:40]) + "…"
	}
	return `"` + output.EscapeText(s) + `"`
}
