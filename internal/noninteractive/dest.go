package noninteractive

import (
	"io"

	"github.com/sebcbi1/dbcli/internal/output"
)

// dest is the lazy writer: it opens stdout, the --output file or the pager at
// its first write, so a statement that fails before writing leaves an existing
// file alone. A pager is closed after each statement, the rest after the run.
type dest struct {
	d     *Deps
	w     io.WriteCloser
	wrote bool // the current statement wrote something
	gap   bool // write a blank line before the next result
}

func (o *dest) Write(p []byte) (int, error) {
	if o.w == nil {
		w, err := o.open()
		if err != nil {
			return 0, err
		}
		o.w = w
	}
	if o.gap && len(p) > 0 {
		o.gap = false
		if _, err := io.WriteString(o.w, "\n"); err != nil {
			return 0, err
		}
	}
	o.wrote = o.wrote || len(p) > 0
	return o.w.Write(p)
}

func (o *dest) pager() bool {
	p := o.d.Pager
	return o.d.Dest == "" && o.d.Output.Terminal && p != "" && p != "viewer" && p != "off"
}

func (o *dest) open() (io.WriteCloser, error) {
	if o.d.Dest == "" && !o.pager() {
		return nopCloser{o.d.Stdout}, nil
	}
	return output.Open(o.d.Dest, o.d.Pager, o.d.Output.Terminal)
}

// endResult marks the end of one statement's output: the next result in a
// table format is set apart by a blank line; a pager is closed.
// shortcut: no framing for several machine-readable results, wrap them in one statement or run one dbcli per query.
func (o *dest) endResult() error {
	switch o.d.Output.Format {
	case output.FormatTable, output.FormatFancyGrid, output.FormatVertical:
		o.gap = o.gap || o.wrote
	}
	o.wrote = false
	if o.pager() {
		return o.Close()
	}
	return nil
}

func (o *dest) Close() error {
	if o.w == nil {
		return nil
	}
	w := o.w
	o.w = nil
	return w.Close()
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
