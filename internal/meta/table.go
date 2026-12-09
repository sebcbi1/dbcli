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
		{Command{Name: `\d`, Usage: `\d [name]`, Help: "list relations, or describe one", Arg: ArgRelation, Batch: true}, cmdDescribe},
		{Command{Name: `\refresh`, Usage: `\refresh`, Help: "reload the schema now"}, cmdRefresh},
	}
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
