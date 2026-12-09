package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/sebcbi1/dbcli/internal/skill"
)

const skillUsage = `usage: dbcli skill setup [--agent <name>[,<name>...]|all] [--user] [--project] [--dir <path>] [--force] [--dry-run]
       dbcli skill show [file]`

// runSkill runs `dbcli skill ...`. args excludes the word skill. It never reads the
// config file, connects, or needs a terminal, so run() calls it before settings().
func runSkill(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "setup":
			return skillSetup(args[1:], stdout, stderr)
		case "show":
			return skillShow(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintln(stderr, skillUsage)
	return exitUsage
}

func skillShow(args []string, stdout, stderr io.Writer) int {
	name := skill.Main
	switch len(args) {
	case 0:
	case 1:
		name = args[0]
	default:
		fmt.Fprintf(stderr, "dbcli skill: show takes at most one file name\n%s\n", skillUsage)
		return exitUsage
	}
	b, err := skill.Read(name)
	if errors.Is(err, skill.ErrNotFound) {
		fmt.Fprintf(stderr, "dbcli skill: no file %q; files: %s\n", name, strings.Join(skill.Files(), ", "))
		return exitUsage
	}
	if _, err := stdout.Write(b); err != nil {
		fmt.Fprintf(stderr, "dbcli skill: %v\n", err)
		return 1
	}
	return 0
}

// skillSetup installs the skill. Exit 0 when every folder is installed, updated, up to date
// or skipped; 1 when one is refused or fails to write; 2 for a usage error.
func skillSetup(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("dbcli skill setup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, skillUsage)
		fs.PrintDefaults()
	}
	var o skill.Options
	var agents string
	var dry bool
	fs.StringVar(&agents, "agent", "", "agents to install for: a comma list of names, or all (default: every agent found)")
	fs.BoolVar(&o.User, "user", false, "install into the user-level skills folder (the default)")
	fs.BoolVar(&o.Project, "project", false, "install into the current directory's project skills folder")
	fs.StringVar(&o.Dir, "dir", "", "install into <path>/dbcli and nothing else")
	fs.BoolVar(&o.Force, "force", false, "replace a dbcli folder that dbcli did not write")
	fs.BoolVar(&dry, "dry-run", false, "print what would be done and write nothing")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "dbcli skill setup: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if agents != "" {
		o.Agents = strings.Split(agents, ",")
	}
	o.Version = version
	home, _ := os.UserHomeDir() // an error leaves home empty, which Plan reports unless --dir is given
	cwd, _ := os.Getwd()
	ts, err := skill.Plan(o, home, cwd)
	var usage skill.UsageError
	if errors.As(err, &usage) {
		fmt.Fprintf(stderr, "dbcli skill setup: %v\n", err)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintf(stderr, "dbcli skill setup: %v\n", err)
		return 1
	}

	var errs []error
	if !dry {
		errs = skill.Apply(ts, version)
	}
	code := 0
	width := 0
	for _, t := range ts {
		width = max(width, len(t.Agent))
	}
	for i, t := range ts {
		state, detail := t.State.String(), t.Dir
		switch {
		case errs != nil && errs[i] != nil:
			state, detail, code = "failed", fmt.Sprintf("%s: %v", t.Dir, errs[i]), 1
		case t.State == skill.Refused:
			detail, code = fmt.Sprintf("%s (%s)", t.Dir, t.Why), 1
		case t.State == skill.Skipped:
			detail = t.Why
		case dry && (t.State == skill.Installed || t.State == skill.Updated):
			state = "would " + strings.TrimSuffix(state, "ed")
		}
		fmt.Fprintf(stdout, "%-*s  %-13s  %s\n", width, t.Agent, state, detail)
	}
	return code
}
