package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/sebcbi1/dbcli/internal/completion"
	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/highlight"
	"github.com/sebcbi1/dbcli/internal/meta"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/saved"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/sqllex"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

// interactive runs the REPL: exit 3 when the first connection fails (the terminal is untouched),
// 130 after a second Ctrl+C, SIGTERM, or SIGINT during that connection, 1 when the terminal program fails.
func interactive(ctx context.Context, s config.Settings, cfgPath string, theme tui.Theme, stderr io.Writer) int {
	hist, err := historyPath(s.HistoryFile)
	if err != nil {
		fmt.Fprintf(stderr, "dbcli: warning: history: %v\n", err)
	}
	term := make(chan os.Signal, 1) // Bubble Tea quits on SIGTERM; the exit code still says so
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	exit, err := repl.Run(ctx, s, repl.Deps{
		Open:        openBackend(tui.Prompter(theme), cfgPath),
		Highlighter: highlight.New(theme, sqllex.DialectFor(s.Driver)),
		Theme:       theme,
		HistoryPath: hist,
		Version:     version,
		Format:      formats[s.OutputFormat],
	})
	if exit == 3 && ctx.Err() != nil || len(term) > 0 {
		return 130 // SIGINT or SIGTERM while connecting, or SIGTERM later; a SIGINT in a pager is not one
	}
	if err != nil {
		fmt.Fprintf(stderr, "dbcli: %v\n", err)
	}
	return exit
}

// openBackend connects and builds everything that belongs to one connection.
func openBackend(prompt connection.Prompter, cfgPath string) func(context.Context, config.Settings, safety.Confirmer) (repl.Backend, error) {
	return func(ctx context.Context, s config.Settings, ask safety.Confirmer) (repl.Backend, error) {
		conn, err := connection.Connect(ctx, s, prompt)
		if err != nil {
			return repl.Backend{}, err
		}
		// A failed load reports through onErr from a background goroutine; Kick hands the
		// error to the REPL at the next idle prompt.
		var mu sync.Mutex
		var loadErr error
		cache := schema.NewCache(conn, func(err error) { mu.Lock(); loadErr = err; mu.Unlock() })
		dia := sqllex.DialectFor(s.Driver)
		sv := saved.New(fileStore{cfgPath}, dia)
		sv.Names() // read the file now, so the first Tab in a name position does no I/O
		return repl.Backend{
			Runner:    execute.New(conn, safety.New(s, ask), cache.Invalidate),
			Completer: completion.New(completion.Options{Dialect: dia, Snapshot: cache.Snapshot, Meta: metaCommands(), Saved: sv.Names}),
			Meta:      repl.Chain(sv, newMeta(conn, cache)),
			Kick: func(ctx context.Context) error {
				mu.Lock()
				err := loadErr
				loadErr = nil
				mu.Unlock()
				if err != nil {
					return fmt.Errorf("schema: %w", err)
				}
				return cache.Kick(ctx)
			},
			Settings:  s,
			PID:       conn.SessionID,
			Superuser: isSuperuser(ctx, conn),
			Close: func() error {
				cache.Close()
				return conn.Close()
			},
		}, nil
	}
}

// isSuperuser asks the server once at connect, for the \# prompt escape. PostgreSQL: is_superuser.
// SQL Server: the sysadmin role. MySQL and MariaDB: a global grant (ON *.*) of ALL PRIVILEGES or SUPER in SHOW GRANTS.
// shortcut: privileges that come through a role are not seen, and SQLite is never one; upgrade if asked.
func isSuperuser(ctx context.Context, c *connection.Conn) bool {
	switch c.Driver.Name() {
	case "postgres", "cockroachdb", "yugabytedb", "redshift":
		var v string
		return c.Session.QueryRowContext(ctx, "select current_setting('is_superuser')").Scan(&v) == nil && v == "on"
	case "mssql":
		var v int
		return c.Session.QueryRowContext(ctx, "SELECT IS_SRVROLEMEMBER('sysadmin')").Scan(&v) == nil && v == 1
	case "mysql", "tidb":
		rows, err := c.Session.QueryContext(ctx, "SHOW GRANTS")
		if err != nil {
			return false
		}
		defer rows.Close()
		for rows.Next() {
			var g string
			if rows.Scan(&g) == nil && globalSuper(g) {
				return true
			}
		}
	}
	return false
}

// globalSuper reports whether one SHOW GRANTS line grants ALL PRIVILEGES or SUPER on *.*.
func globalSuper(g string) bool {
	g = strings.ToUpper(g)
	list, rest, ok := strings.Cut(strings.TrimPrefix(g, "GRANT "), " ON *.* TO ")
	if !ok || !strings.HasPrefix(g, "GRANT ") || rest == "" {
		return false
	}
	for _, p := range strings.Split(list, ",") {
		if p = strings.TrimSpace(p); p == "ALL PRIVILEGES" || p == "ALL" || p == "SUPER" {
			return true
		}
	}
	return false
}

// metaCommands converts meta's table for completion; the ArgKind values match (TestArgKinds).
func metaCommands() []completion.MetaCommand {
	var out []completion.MetaCommand
	for _, c := range meta.Commands() {
		for _, n := range append([]string{c.Name}, c.Aliases...) {
			out = append(out, completion.MetaCommand{Name: n, Arg: completion.ArgKind(c.Arg)})
		}
	}
	// The saved-query commands (internal/saved); \ns takes a new name, so none is offered.
	return append(out,
		completion.MetaCommand{Name: `\n`, Arg: completion.ArgSaved},
		completion.MetaCommand{Name: `\ns`, Arg: completion.ArgFree},
		completion.MetaCommand{Name: `\ns!`, Arg: completion.ArgSaved},
		completion.MetaCommand{Name: `\nd`, Arg: completion.ArgSaved})
}

// historyPath maps history_file: "default" is the config directory's dbcli/history, "" none.
func historyPath(setting string) (string, error) {
	if setting != "default" {
		return setting, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", errors.Join(errors.New("no config directory"), err)
	}
	return filepath.Join(dir, "dbcli", "history"), nil
}
