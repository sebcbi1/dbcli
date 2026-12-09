package skill

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Marker is the file that says dbcli wrote a skill folder. Its text is "dbcli <version>".
const Marker = ".dbcli-skill"

const stagingPrefix = ".dbcli-skill-"

// State is what happened, or with a plan what would happen, to one skill folder.
type State int

const (
	Installed State = iota // new folder
	Updated                // dbcli's own folder with other content, or a foreign one replaced with force
	UpToDate               // byte-identical, nothing written
	Skipped                // not wanted, see Why
	Refused                // somebody else's folder or a symbolic link, see Why
)

func (s State) String() string {
	return [...]string{"installed", "updated", "up to date", "skipped", "refused"}[s]
}

// Target is one <skills-dir>/dbcli folder and every agent that reads it.
type Target struct {
	Agent string // the agents it serves, for display
	Dir   string // <skills-dir>/dbcli
	State State
	Why   string // for Skipped and Refused
}

func marker(version string) []byte { return []byte("dbcli " + version + "\n") }

// Inspect says what Apply would do to dir. A folder without the marker is somebody
// else's: Refused, or Updated when force is set. A symbolic link or a plain file is
// always Refused, even with force: a link is usually a dotfile manager's.
func Inspect(dir, version string, force bool) (State, string) {
	fi, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Installed, ""
	case err != nil:
		return Refused, err.Error()
	case fi.Mode()&fs.ModeSymlink != 0:
		return Refused, "is a symbolic link; replace or remove it yourself"
	case !fi.IsDir():
		return Refused, "exists and is not a folder"
	}
	got, err := os.ReadFile(filepath.Join(dir, Marker))
	if err != nil {
		if force {
			return Updated, ""
		}
		return Refused, "not written by dbcli (no " + Marker + " file); use --force to replace it"
	}
	if bytes.Equal(got, marker(version)) && sameFiles(dir) {
		return UpToDate, ""
	}
	return Updated, ""
}

// sameFiles reports whether dir holds exactly the embedded files, byte for byte, and the marker.
func sameFiles(dir string) bool {
	want := map[string]bool{Marker: true}
	for _, f := range Files() {
		want[f] = true
		b, _ := Read(f)
		if got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f))); err != nil || !bytes.Equal(got, b) {
			return false
		}
	}
	same := true
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if !want[filepath.ToSlash(rel)] {
			same = false
		}
		return nil
	})
	return same
}

// Apply writes every Installed or Updated target and leaves the others alone. The result
// has one entry per target: nil when it was written or nothing was to be done. One failing
// target does not stop the rest. Nothing is written outside <Dir> and a staging folder next to it,
// except the missing parents of Dir.
func Apply(ts []Target, version string) []error {
	errs := make([]error, len(ts))
	for i, t := range ts {
		if t.State == Installed || t.State == Updated {
			errs[i] = write(t.Dir, version)
		}
	}
	return errs
}

// write stages the files next to dir and renames the stage into place, so a reader sees the
// old skill or the new one. // shortcut: a crash between the remove and the rename leaves no
// skill until the next `setup`; the folder holds no user data.
func write(dir, version string) (err error) {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(parent, stagingPrefix+"*"))
	for _, p := range old {
		os.RemoveAll(p)
	}
	stage, err := os.MkdirTemp(parent, stagingPrefix)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(stage)
		}
	}()
	if err := os.Chmod(stage, 0o755); err != nil {
		return err
	}
	put := func(rel string, b []byte) error {
		p := filepath.Join(stage, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			return err
		}
		return os.Chmod(p, 0o644) // WriteFile applies the umask
	}
	for _, f := range Files() {
		b, _ := Read(f)
		if err := put(f, b); err != nil {
			return err
		}
	}
	if err := put(Marker, marker(version)); err != nil {
		return err
	}
	// Look again right before replacing: never follow or remove a link someone made meanwhile.
	if fi, lerr := os.Lstat(dir); lerr == nil {
		if fi.Mode()&fs.ModeSymlink != 0 || !fi.IsDir() {
			return fmt.Errorf("%s is not a folder dbcli may replace", dir)
		}
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
	}
	return os.Rename(stage, dir)
}
