package main

import (
	"fmt"
	"io"
	"sort"

	"github.com/sebcbi1/dbcli/internal/config"
)

// listProfiles prints the profile names of the config file, sorted, one per line. It reads
// the file only: no connection, no password, no first-launch template.
func listProfiles(o options, stdout, stderr io.Writer) int {
	path, explicit, err := configLocation(o)
	if err != nil {
		fmt.Fprintf(stderr, "dbcli: %v\n", err)
		return exitUsage
	}
	file, err := config.Load(path, explicit)
	if err != nil {
		fmt.Fprintf(stderr, "dbcli: %v\n", err)
		return exitUsage
	}
	for _, w := range file.Warnings {
		fmt.Fprintf(stderr, "dbcli: warning: %s\n", w)
	}
	names := make([]string, 0, len(file.Profiles))
	for n := range file.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Fprintln(stdout, n)
	}
	return 0
}
