// Package skill holds the Agent Skills folder that `dbcli skill` installs and prints.
// It is Markdown embedded in the binary, so it always describes the dbcli that carries it.
package skill

import (
	"embed"
	"errors"
	"io/fs"
	"path"
	"sort"
)

//go:embed content
var content embed.FS

// ErrNotFound is returned by Read for a name that is not an embedded file.
var ErrNotFound = errors.New("no such skill file")

// Main is the entry file of the skill.
const Main = "SKILL.md"

// Files returns the path of every embedded file below the skill folder, sorted,
// with forward slashes (for example "SKILL.md" and "references/cli.md").
func Files() []string {
	var out []string
	fs.WalkDir(content, "content", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p[len("content/"):])
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// Read returns one embedded file by the name Files gives.
func Read(name string) ([]byte, error) {
	if !fs.ValidPath(name) || name == "." {
		return nil, ErrNotFound
	}
	b, err := content.ReadFile(path.Join("content", name))
	if err != nil {
		return nil, ErrNotFound
	}
	return b, nil
}
