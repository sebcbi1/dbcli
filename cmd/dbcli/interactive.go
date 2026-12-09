package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
	"github.com/sebcbi1/dbcli/internal/execute"
	"github.com/sebcbi1/dbcli/internal/repl"
	"github.com/sebcbi1/dbcli/internal/safety"
	"github.com/sebcbi1/dbcli/internal/schema"
	"github.com/sebcbi1/dbcli/internal/tui"
)

// version is set at release time with -ldflags "-X main.version=...".
var version = "dev"

// interactive runs the REPL: exit 3 when the first connection fails (the terminal is untouched),
// 130 after a second Ctrl+C, SIGTERM, or SIGINT during that connection, 1 when the terminal program fails.
func interactive(ctx context.Context, s config.Settings, theme tui.Theme, stderr io.Writer) int {
	hist, err := historyPath(s.HistoryFile)
	if err != nil {
		fmt.Fprintf(stderr, "dbcli: warning: history: %v\n", err)
	}
	term := make(chan os.Signal, 1) // Bubble Tea quits on SIGTERM; the exit code still says so
	signal.Notify(term, syscall.SIGTERM)
	defer signal.Stop(term)
	exit, err := repl.Run(ctx, s, repl.Deps{
		Open:        openBackend(tui.Prompter(theme)),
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
func openBackend(prompt connection.Prompter) func(context.Context, config.Settings, safety.Confirmer) (repl.Backend, error) {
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
		return repl.Backend{
			Runner: execute.New(conn, safety.New(s, ask), cache.Invalidate),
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
			Settings: s,
			Close: func() error {
				cache.Close()
				return conn.Close()
			},
		}, nil
	}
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
