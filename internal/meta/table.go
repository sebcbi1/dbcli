package meta

import (
	"slices"

	"github.com/sebcbi1/dbcli/internal/repl"
)

// ArgKind is what a command's argument names: same values as completion.ArgKind, no import.
type ArgKind int

const (
	ArgNone ArgKind = iota
	ArgRelation
	ArgDatabase
	ArgFree
)

// Command is one row of the command table, exported read-only through Commands().
type Command struct {
	Name    string // `\dt`
	Aliases []string
	Usage   string // `\dt [pattern]`
	Help    string // one-line summary
	Arg     ArgKind
	Batch   bool
}

type entry struct {
	Command
	run func(c *call) (repl.MetaResult, error)
}

var commands []entry

func init() { // init, not a literal: \? reads the table it is part of
	commands = []entry{
		{Command{Name: `\dt`, Usage: `\dt [pattern]`, Help: "list tables", Arg: ArgRelation, Batch: true}, cmdTables},
		{Command{Name: `\dv`, Usage: `\dv [pattern]`, Help: "list views", Arg: ArgRelation, Batch: true}, cmdViews},
		{Command{Name: `\dm`, Usage: `\dm [pattern]`, Help: "list materialized views", Arg: ArgRelation, Batch: true}, cmdMatViews},
		{Command{Name: `\d`, Usage: `\d [name|pattern]`, Help: "list objects, or describe one or each match", Arg: ArgRelation, Batch: true}, cmdDescribe},
		{Command{Name: `\d+`, Usage: `\d+ [name]`, Help: "list objects with owner, size and description, or describe one and print its DDL", Arg: ArgRelation, Batch: true}, cmdDescribePlus},
		{Command{Name: `\l`, Aliases: []string{`\list`}, Usage: `\l`, Help: "list databases", Batch: true}, cmdDatabases},
		{Command{Name: `\c`, Aliases: []string{`\connect`}, Usage: `\c [database [user]]`, Help: "reconnect, optionally to another database and user", Arg: ArgDatabase}, cmdConnect},
		{Command{Name: `\q`, Aliases: []string{`\quit`}, Usage: `\q`, Help: "quit", Batch: true}, cmdQuit},
		{Command{Name: `\?`, Aliases: []string{`\help`}, Usage: `\?`, Help: "this list", Batch: true}, cmdHelp},
		{Command{Name: `\x`, Usage: `\x [on|off|auto]`, Help: "vertical output", Arg: ArgFree}, cmdExpanded},
		{Command{Name: `\timing`, Usage: `\timing [on|off]`, Help: "print the time each statement took", Arg: ArgFree}, cmdTiming},
		{Command{Name: `\o`, Usage: `\o [file]`, Help: "send results to a file; no file: back to the terminal", Arg: ArgFree}, cmdOutput},
		{Command{Name: `\limit`, Usage: `\limit [N]`, Help: "row limit for this session, 0 = unlimited", Arg: ArgFree}, cmdLimit},
		{Command{Name: `\format`, Usage: `\format [name]`, Help: "output format for this session", Arg: ArgFree}, cmdFormat},
		{Command{Name: `\refresh`, Usage: `\refresh`, Help: "reload the schema now"}, cmdRefresh},
	}
	commands = slices.Insert(commands, slices.IndexFunc(commands, func(e entry) bool { return e.Name == `\l` }), objectCommands()...)
}

// Commands returns a copy of the command table.
func Commands() []Command {
	out := make([]Command, len(commands))
	for i, e := range commands {
		out[i] = e.Command
		out[i].Aliases = slices.Clone(e.Aliases)
	}
	return out
}

// lookup finds a command by exact, case-sensitive name or alias.
func lookup(word string) *entry {
	for i := range commands {
		if e := &commands[i]; e.Name == word || slices.Contains(e.Aliases, word) {
			return e
		}
	}
	return nil
}
