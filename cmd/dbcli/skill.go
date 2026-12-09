package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/sebcbi1/dbcli/internal/skill"
)

// runSkill runs `dbcli skill ...`. args excludes the word skill. It never reads the
// config file, connects, or needs a terminal, so run() calls it before settings().
func runSkill(args []string, stdout, stderr io.Writer) int {
	usage := func(msg string) int {
		if msg != "" {
			fmt.Fprintf(stderr, "dbcli skill: %s\n", msg)
		}
		fmt.Fprintln(stderr, "usage: dbcli skill show [file]")
		return exitUsage
	}
	if len(args) == 0 || args[0] != "show" {
		return usage("")
	}
	name := skill.Main
	switch len(args) {
	case 1:
	case 2:
		name = args[1]
	default:
		return usage("show takes at most one file name")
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
