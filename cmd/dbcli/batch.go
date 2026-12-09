package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/noninteractive"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"

	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
)

const (
	exitUsage   = 2
	exitConnect = 3
)

var formats = map[string]output.Format{
	"fancy_grid": output.FormatFancyGrid, "table": output.FormatTable, "csv": output.FormatCSV,
	"json": output.FormatJSON, "vertical": output.FormatVertical,
}

// run returns the exit code: 2 for usage and config errors, 3 when the
// connection fails, otherwise what noninteractive.Run returns.
func run(args []string) int {
	stderr := os.Stderr
	fail := func(code int, err error) int {
		fmt.Fprintf(stderr, "dbcli: %v\n", err)
		return code
	}
	o, err := parseFlags(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if errors.As(err, new(argsError)) {
		return fail(exitUsage, err)
	}
	if err != nil {
		return exitUsage // flag has printed the error and the usage
	}
	inTTY, outTTY := term.IsTerminal(os.Stdin.Fd()), term.IsTerminal(os.Stdout.Fd())
	if !o.hasCommand && inTTY {
		if !outTTY {
			return fail(exitUsage, errors.New("interactive mode needs a terminal; use -c or pipe a script"))
		}
		return fail(exitUsage, errors.New("interactive mode is not built yet; use -c or pipe a script"))
	}

	s, err := settings(o, stderr)
	if err != nil {
		return fail(exitUsage, err)
	}
	themeName := s.Theme
	if os.Getenv("NO_COLOR") != "" {
		themeName = "none"
	}
	dark := true // what lipgloss assumes when the terminal does not answer
	if themeName == "auto" && inTTY && outTTY {
		dark = lipgloss.HasDarkBackground(os.Stdin, os.Stdout)
	}
	theme, err := tui.NewTheme(themeName, dark)
	if err != nil {
		return fail(exitUsage, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var prompt connection.Prompter
	if inTTY && outTTY {
		prompt = tui.Prompter(theme)
	}
	conn, err := connection.Connect(ctx, s, prompt)
	if err != nil && ctx.Err() != nil {
		return 130 // SIGINT or SIGTERM while connecting
	}
	if err != nil {
		return fail(exitConnect, err)
	}
	defer conn.Close()

	var ask safety.Confirmer // nil: a destructive statement is refused
	switch {
	case o.yes:
		ask = func(string) (bool, error) { return true, nil }
	case inTTY && outTTY:
		ask = func(q string) (bool, error) { return tui.Confirm(theme, q) }
	}
	opts := output.Options{Format: formats[s.OutputFormat], NullText: s.NullString, AutoExpand: s.AutoExpand, Terminal: outTTY}
	if outTTY {
		opts.Styles = theme.Output()
		opts.Width, _, _ = term.GetSize(os.Stdout.Fd())
	}
	return noninteractive.Run(ctx,
		noninteractive.Input{Command: o.command, HasCommand: o.hasCommand, Stdin: os.Stdin},
		noninteractive.Deps{
			Runner:  execute.New(conn, safety.New(s, ask), nil),
			Meta:    unknownMeta,
			Env:     sqllex.Env{Dialect: sqllex.DialectFor(s.Driver)},
			Output:  opts,
			Pager:   s.Pager,
			Dest:    o.output,
			Verbose: o.verbose,
			Stdout:  os.Stdout,
			Stderr:  stderr,
		})
}

// settings loads the config file and resolves the connection settings, printing its warnings.
func settings(o options, stderr io.Writer) (config.Settings, error) {
	path, explicit := o.configPath, o.configPath != ""
	if !explicit {
		if path = os.Getenv("DBCLI_CONFIG"); path != "" {
			explicit = true
		} else if p, err := config.DefaultPath(); err == nil {
			path = p
		} else {
			return config.Settings{}, err
		}
	}
	file, err := config.Load(path, explicit)
	if err != nil {
		return config.Settings{}, err
	}
	for _, w := range file.Warnings {
		fmt.Fprintf(stderr, "dbcli: warning: %s\n", w)
	}
	if o.cfg.Password != nil {
		fmt.Fprintln(stderr, "dbcli: warning: --password can leak through shell history and the process list")
	}
	return config.Resolve(file, o.cfg, os.Getenv)
}

// unknownMeta stands in for the meta-commands hook until T55.
func unknownMeta(_ context.Context, line string, _ io.Writer) (bool, string, error) {
	return false, "", fmt.Errorf("unknown command %s", strings.Fields(line)[0])
}
