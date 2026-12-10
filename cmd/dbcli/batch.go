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
	"github.com/sebcbi1/dbcli/internal/meta"
	"github.com/sebcbi1/dbcli/internal/noninteractive"
	"github.com/sebcbi1/dbcli/internal/output"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/saved"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"

	_ "github.com/sebcbi1/dbcli/internal/driver/bigquery"
	_ "github.com/sebcbi1/dbcli/internal/driver/cassandra"
	_ "github.com/sebcbi1/dbcli/internal/driver/clickhouse"
	_ "github.com/sebcbi1/dbcli/internal/driver/mssql"
	_ "github.com/sebcbi1/dbcli/internal/driver/mysql"
	_ "github.com/sebcbi1/dbcli/internal/driver/oracle"
	_ "github.com/sebcbi1/dbcli/internal/driver/postgres"
	_ "github.com/sebcbi1/dbcli/internal/driver/snowflake"
	_ "github.com/sebcbi1/dbcli/internal/driver/sqlite"
	_ "github.com/sebcbi1/dbcli/internal/driver/vertica"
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
	if len(args) > 0 && args[0] == "skill" { // before any config is read; a profile named skill needs --profile
		return runSkill(args[1:], os.Stdout, stderr)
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
	if o.version {
		fmt.Fprintln(os.Stdout, "dbcli", version)
		return 0
	}
	if o.previewThemes { // reads no config and connects to nothing
		return previewThemes(os.Getenv("NO_COLOR") != "", os.Stdout)
	}
	if o.listProfiles { // before the mode choice: it must not start the REPL or read stdin
		return listProfiles(o, os.Stdout, stderr)
	}
	inTTY, outTTY := term.IsTerminal(os.Stdin.Fd()), term.IsTerminal(os.Stdout.Fd())
	repl := !o.hasCommand && inTTY
	if repl && !outTTY {
		return fail(exitUsage, errors.New("interactive mode needs a terminal; use -c or pipe a script"))
	}

	s, cfgPath, err := settings(o, stderr)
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

	if p := output.MissingPager(s.Pager); p != "" && outTTY {
		fmt.Fprintf(stderr, "dbcli: warning: pager %q not found; results are printed without a pager\n", p)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if repl {
		return interactive(ctx, s, cfgPath, theme, stderr)
	}
	var prompt connection.Prompter
	if inTTY && outTTY {
		prompt = tui.Prompter(theme)
	}
	conn, err := connection.Connect(ctx, s, prompt)
	if err != nil && ctx.Err() != nil {
		return 130 // SIGINT or SIGTERM while connecting
	}
	if errors.Is(err, connection.ErrNoDriver) {
		return fail(exitUsage, err)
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
	opts := output.Options{Format: formats[s.OutputFormat], NullText: s.NullString, AutoExpand: s.AutoExpand, MaxCellWidth: s.MaxCellWidth, Terminal: outTTY}
	if outTTY {
		opts.Styles = theme.Output()
		opts.Width, _, _ = term.GetSize(os.Stdout.Fd())
	}
	cache := schema.NewCache(conn, nil)
	defer cache.Close()
	sv := saved.New(fileStore{cfgPath}, sqllex.DialectFor(s.Driver))
	metaOpts := opts
	if o.output != "" { // the same rule noninteractive.Run applies to SQL results
		metaOpts.Styles, metaOpts.Terminal, metaOpts.Width = output.Styles{}, false, 0
	}
	mb := newMeta(conn, cache).Batch(s, metaOpts, stderr)
	metaHook := func(ctx context.Context, line string, w io.Writer) (bool, string, error) {
		if quit, sql, ok, err := sv.Batch(ctx, line, w, stderr); ok {
			return quit, sql, err
		}
		if quit, sql, ok, err := mb(ctx, line, w); ok {
			return quit, sql, err
		}
		return unknownMeta(ctx, line, w)
	}
	return noninteractive.Run(ctx,
		noninteractive.Input{Command: o.command, HasCommand: o.hasCommand, Stdin: os.Stdin},
		noninteractive.Deps{
			Runner:  execute.New(conn, safety.New(s, ask), cache.Invalidate),
			Meta:    metaHook,
			Env:     sqllex.Env{Dialect: sqllex.DialectFor(s.Driver)},
			Output:  opts,
			Pager:   s.Pager,
			Dest:    o.output,
			Verbose: o.verbose,
			Stdout:  os.Stdout,
			Stderr:  stderr,
		})
}

// configLocation is the config file path: --config, then DBCLI_CONFIG, then the default.
// explicit is true for the first two, where a missing file is an error.
func configLocation(o options) (path string, explicit bool, _ error) {
	if o.configPath != "" {
		return o.configPath, true, nil
	}
	if p := os.Getenv("DBCLI_CONFIG"); p != "" {
		return p, true, nil
	}
	p, err := config.DefaultPath()
	return p, false, err
}

// settings loads the config file and resolves the connection settings, printing its warnings.
// path is the config file used, which saved queries write back to.
func settings(o options, stderr io.Writer) (_ config.Settings, path string, _ error) {
	path, explicit, err := configLocation(o)
	if err != nil {
		return config.Settings{}, "", err
	}
	if !explicit {
		// First launch: leave a documented file to edit. Failing to write it is not an error.
		if ok, _ := config.WriteDefault(path); ok {
			fmt.Fprintf(stderr, "dbcli: wrote a default config file to %s\n", path)
		}
	}
	file, err := config.Load(path, explicit)
	if err != nil {
		return config.Settings{}, "", err
	}
	for _, w := range file.Warnings {
		fmt.Fprintf(stderr, "dbcli: warning: %s\n", w)
	}
	if o.cfg.Password != nil {
		fmt.Fprintln(stderr, "dbcli: warning: --password can leak through shell history and the process list")
	}
	st, err := config.Resolve(file, o.cfg, os.Getenv)
	return st, path, err
}

// fileStore is saved.Store on the config file dbcli loaded.
type fileStore struct{ path string }

func (f fileStore) Load() (map[string]string, error) {
	return config.ReadTable(f.path, "named_queries")
}
func (f fileStore) Save(m map[string]string) (bool, error) {
	return config.WriteTable(f.path, "named_queries", m)
}

// newMeta builds the backslash commands for one connection.
func newMeta(conn *connection.Conn, cache *schema.Cache) *meta.Handler {
	return meta.New(meta.Deps{
		Driver:    conn.Driver.Name(),
		Cache:     cache,
		Databases: func(ctx context.Context) ([]string, error) { return schema.ListDatabases(ctx, conn) },
		Objects: func(ctx context.Context, kind, schemaPattern, pattern string, plus bool) (schema.Listing, error) {
			return schema.Objects(ctx, conn, kind, schemaPattern, pattern, plus)
		},
		Definition: func(ctx context.Context, schemaName, name string) ([]string, error) {
			return schema.Definitions(ctx, conn, schemaName, name)
		},
		ExtraHelp: saved.HelpLines(),
	})
}

// unknownMeta answers a backslash line neither saved nor meta knows.
func unknownMeta(_ context.Context, line string, _ io.Writer) (bool, string, error) {
	return false, "", fmt.Errorf("unknown command %s", strings.Fields(line)[0])
}
