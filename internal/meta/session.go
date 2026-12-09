package meta

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/repl"
)

// mode is the optional single argument of a switch, "" when absent, checked against valid.
func (c *call) mode(valid ...string) (string, error) {
	if err := c.maxArgs(1); err != nil || len(c.args) == 0 {
		return "", err
	}
	if m := c.args[0].Text; slices.Contains(valid, m) {
		return m, nil
	}
	return "", c.usage(show(c.args[0].Text) + " is not " + strings.Join(valid, " or "))
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// cmdExpanded is \x. xPrev starts as FancyGrid, the fallback, and never holds Vertical.
// shortcut: xPrev lives in the Handler, so \c (which builds a new Handler) forgets it and \x off then goes to fancy_grid. Upgrade by adding a Session field.
func cmdExpanded(c *call) (repl.MetaResult, error) {
	m, err := c.mode("on", "off", "auto")
	if err != nil {
		return repl.MetaResult{}, err
	}
	o := &c.s.Output
	if m == "" {
		m = onOff(o.Format != output.FormatVertical)
	}
	switch m {
	case "on":
		if o.Format != output.FormatVertical {
			c.h.xPrev = o.Format
		}
		o.Format, o.AutoExpand = output.FormatVertical, false
	case "off":
		if o.Format == output.FormatVertical {
			o.Format = c.h.xPrev
		}
		o.AutoExpand = false
	case "auto":
		o.AutoExpand = true
	}
	return repl.MetaResult{Notice: "Expanded display is " + m + "."}, nil
}

func cmdTiming(c *call) (repl.MetaResult, error) {
	m, err := c.mode("on", "off")
	if err != nil {
		return repl.MetaResult{}, err
	}
	c.s.Timing = m == "on" || m == "" && !c.s.Timing
	return repl.MetaResult{Notice: "Timing is " + onOff(c.s.Timing) + "."}, nil
}

func cmdOutput(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(1); err != nil {
		return repl.MetaResult{}, err
	}
	if len(c.args) == 0 {
		c.s.OutFile = ""
		return repl.MetaResult{Notice: "Output goes to the terminal."}, nil
	}
	p := c.args[0].Text
	switch {
	case p == "":
		return repl.MetaResult{}, c.usage("empty file name")
	case strings.HasPrefix(p, "|") || strings.HasPrefix(p, ">"):
		return repl.MetaResult{}, c.usage("pipes and append are not supported")
	}
	c.s.OutFile = p
	return repl.MetaResult{Notice: "Output goes to " + output.EscapeText(p) + "."}, nil
}

func cmdLimit(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(1); err != nil {
		return repl.MetaResult{}, err
	}
	if len(c.args) == 1 {
		n, err := strconv.Atoi(c.args[0].Text)
		if err != nil || n < 0 {
			return repl.MetaResult{}, c.usage(show(c.args[0].Text) + " is not a whole number >= 0")
		}
		c.s.Output.RowLimit = n
	}
	if n := c.s.Output.RowLimit; n > 0 {
		return repl.MetaResult{Notice: fmt.Sprintf("Row limit is %d.", n)}, nil
	}
	return repl.MetaResult{Notice: "Row limit is off."}, nil
}

func cmdFormat(c *call) (repl.MetaResult, error) {
	valid := strings.Join(config.OutputFormats, ", ")
	if err := c.maxArgs(1); err != nil {
		return repl.MetaResult{}, err
	}
	if len(c.args) == 1 {
		i := slices.Index(config.OutputFormats, c.args[0].Text)
		if i < 0 {
			return repl.MetaResult{}, c.usage(show(c.args[0].Text) + " is not a format; valid: " + valid)
		}
		c.s.Output.Format, c.h.xPrev = output.Format(i), output.FormatFancyGrid
	}
	f := int(c.s.Output.Format)
	if f < 0 || f >= len(config.OutputFormats) {
		f = 0
	}
	return repl.MetaResult{Notice: "Output format is " + config.OutputFormats[f] + ". Valid: " + valid + "."}, nil
}

func cmdQuit(c *call) (repl.MetaResult, error) {
	return repl.MetaResult{Quit: true}, c.maxArgs(0)
}

// cmdHelp writes \? from the command table, then ExtraHelp.
func cmdHelp(c *call) (repl.MetaResult, error) {
	if err := c.maxArgs(0); err != nil {
		return repl.MetaResult{}, err
	}
	return repl.MetaResult{}, help(c.out, c.h.d.ExtraHelp)
}

func help(w io.Writer, extra []string) error {
	width := 0
	for _, e := range commands {
		width = max(width, len(e.Usage))
	}
	var b strings.Builder
	var aliases []string
	for _, e := range commands {
		batch := ""
		if e.Batch {
			batch = " (also in batch mode)"
		}
		fmt.Fprintf(&b, "%-*s  %s%s\n", width, e.Usage, e.Help, batch)
		aliases = append(aliases, e.Aliases...)
	}
	for _, l := range extra {
		b.WriteString(l + "\n")
	}
	b.WriteString("Run SQL ending with ; or \\G (vertical).\n")
	b.WriteString("Aliases: " + strings.Join(aliases, " ") + "\n")
	_, err := io.WriteString(w, b.String())
	return err
}
