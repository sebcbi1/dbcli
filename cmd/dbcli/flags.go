package main

import (
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/sebcbi1/dbcli/internal/config"
	"github.com/sebcbi1/dbcli/internal/connection"
)

// options are the parsed command line. Settings flags left unset stay nil in cfg,
// so config.Resolve can tell them from an explicit value.
type options struct {
	command       string
	hasCommand    bool
	output        string
	yes           bool
	verbose       bool
	version       bool
	listProfiles  bool
	previewThemes bool
	configPath    string
	cfg           config.Flags
}

func parseFlags(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("dbcli", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: dbcli [flags] [profile | URL | file.db]")
		fs.PrintDefaults()
	}
	twice := func(p *string, short, long, usage string) {
		fs.StringVar(p, long, "", usage)
		if short != "" {
			fs.StringVar(p, short, "", "same as --"+long)
		}
	}
	var driver, host, user, password, database, format string
	var port int
	var readOnly, create bool
	twice(&o.command, "c", "command", "run this SQL (one or more statements) and exit")
	twice(&o.output, "o", "output", "write results to this file (mode 0600)")
	fs.BoolVar(&o.yes, "y", false, "same as --yes")
	fs.BoolVar(&o.yes, "yes", false, "confirm destructive statements; never lifts read_only")
	fs.BoolVar(&o.verbose, "v", false, "same as --verbose")
	fs.BoolVar(&o.verbose, "verbose", false, "print each statement's status and timing to stderr")
	fs.BoolVar(&o.version, "version", false, "print the version and exit")
	fs.BoolVar(&o.listProfiles, "list-profiles", false, "print the profile names in the config file, one per line, and exit")
	fs.BoolVar(&o.previewThemes, "preview-themes", false, "print every theme with a sample query and result table, and exit")
	fs.StringVar(&o.configPath, "config", "", "config file (default: the user config directory)")
	fs.StringVar(&o.cfg.Profile, "profile", "", "connection profile")
	twice(&driver, "", "driver", strings.Join(connection.Names(), ", "))
	twice(&host, "h", "host", "server host")
	fs.IntVar(&port, "port", 0, "server port")
	fs.IntVar(&port, "p", 0, "same as --port")
	twice(&user, "u", "user", "user name")
	twice(&password, "", "password", "password (leaks into shell history; prefer the prompt)")
	twice(&database, "d", "database", "database name or SQLite file")
	twice(&format, "", "format", "fancy_grid, table, csv, json or vertical")
	fs.BoolVar(&readOnly, "read-only", false, "refuse every write")
	fs.BoolVar(&create, "create", false, "create a missing SQLite file")

	// flag stops at the first positional argument; parse what follows it too.
	// shortcut: arguments after "--" are still parsed as flags, handle "--" when a user needs a positional starting with "-".
	var pos []string
	for rest := args; ; {
		if err := fs.Parse(rest); err != nil {
			return o, err
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		rest = fs.Args()[1:]
	}
	if len(pos) > 1 {
		return o, argsError(fmt.Sprintf("one profile, URL or file expected, got %d arguments", len(pos)))
	}
	if len(pos) == 1 {
		o.cfg.Positional = pos[0]
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "c", "command":
			o.hasCommand = true
		case "driver":
			o.cfg.Driver = &driver
		case "h", "host":
			o.cfg.Host = &host
		case "p", "port":
			o.cfg.Port = &port
		case "u", "user":
			o.cfg.User = &user
		case "password":
			o.cfg.Password = &password
		case "d", "database":
			o.cfg.Database = &database
		case "format":
			o.cfg.Format = &format
		case "read-only":
			o.cfg.ReadOnly = &readOnly
		case "create":
			o.cfg.Create = &create
		}
	})
	return o, nil
}

// argsError is a usage error flag has not printed.
type argsError string

func (e argsError) Error() string { return string(e) }
