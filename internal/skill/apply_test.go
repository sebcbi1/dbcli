package skill

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const ver = "test-1"

// install inspects dir and applies the result, like `dbcli skill setup` does for one folder.
func install(t *testing.T, dir string, force bool) (State, string, error) {
	t.Helper()
	st, why := Inspect(dir, ver, force)
	ts := []Target{{Dir: dir, State: st, Why: why}}
	return st, why, Apply(ts, ver)[0]
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyNewFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b", "skills", "dbcli") // missing parents are created
	if st, _, err := install(t, dir, false); st != Installed || err != nil {
		t.Fatalf("state %v, err %v", st, err)
	}
	for _, f := range Files() {
		want, _ := Read(f)
		if got := readFile(t, filepath.Join(dir, filepath.FromSlash(f))); got != string(want) {
			t.Errorf("%s differs from the embedded file", f)
		}
	}
	if got := readFile(t, filepath.Join(dir, Marker)); got != "dbcli "+ver+"\n" {
		t.Errorf("marker = %q", got)
	}
	if runtime.GOOS != "windows" {
		for p, mode := range map[string]os.FileMode{dir: 0o755, filepath.Join(dir, Main): 0o644, filepath.Join(dir, Marker): 0o644} {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != mode {
				t.Errorf("%s: mode %v (%v), want %v", p, fi.Mode().Perm(), err, mode)
			}
		}
	}
	if ents, _ := os.ReadDir(filepath.Dir(dir)); len(ents) != 1 {
		t.Errorf("parent holds %d entries, want only dbcli", len(ents))
	}
}

func TestApplyUpToDateTouchesNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dbcli")
	install(t, dir, false)
	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{dir, filepath.Join(dir, Main), filepath.Join(dir, Marker)} {
		os.Chtimes(p, old, old)
	}
	st, _, err := install(t, dir, false)
	if st != UpToDate || err != nil {
		t.Fatalf("state %v, err %v", st, err)
	}
	for _, p := range []string{dir, filepath.Join(dir, Main), filepath.Join(dir, Marker)} {
		if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
			t.Errorf("%s was touched", p)
		}
	}
}

func TestApplyUpdates(t *testing.T) {
	for name, damage := range map[string]func(dir string){
		"changed file": func(dir string) { os.WriteFile(filepath.Join(dir, Main), []byte("edited"), 0o644) },
		"deleted file": func(dir string) { os.Remove(filepath.Join(dir, Main)) },
		"extra file":   func(dir string) { os.WriteFile(filepath.Join(dir, "references-old.md"), []byte("x"), 0o644) },
		"older marker": func(dir string) { os.WriteFile(filepath.Join(dir, Marker), []byte("dbcli 0.0.1\n"), 0o644) },
		"extra subfolder": func(dir string) {
			os.MkdirAll(filepath.Join(dir, "gone"), 0o755)
			os.WriteFile(filepath.Join(dir, "gone", "x.md"), []byte("x"), 0o644)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "dbcli")
			install(t, dir, false)
			damage(dir)
			st, _, err := install(t, dir, false)
			if st != Updated || err != nil {
				t.Fatalf("state %v, err %v", st, err)
			}
			if st, _ := Inspect(dir, ver, false); st != UpToDate {
				t.Errorf("after the update the folder is %v", st)
			}
		})
	}
}

func TestApplyForeignFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dbcli")
	os.MkdirAll(dir, 0o755)
	mine := filepath.Join(dir, "notes.txt")
	os.WriteFile(mine, []byte("mine"), 0o644)

	st, why, err := install(t, dir, false)
	if st != Refused || err != nil || !strings.Contains(why, "--force") {
		t.Fatalf("state %v (%s), err %v", st, why, err)
	}
	if readFile(t, mine) != "mine" {
		t.Error("a refused folder was changed")
	}
	if ents, _ := os.ReadDir(dir); len(ents) != 1 {
		t.Errorf("refused folder now holds %d entries", len(ents))
	}

	if st, _, err := install(t, dir, true); st != Updated || err != nil {
		t.Fatalf("with force: state %v, err %v", st, err)
	}
	if _, err := os.Stat(mine); !errors.Is(err, os.ErrNotExist) {
		t.Error("force kept the foreign file")
	}
	if _, err := os.Stat(filepath.Join(dir, Marker)); err != nil {
		t.Error("no marker after force")
	}
}

func TestApplyRefusesSymlinkAndFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	root := t.TempDir()
	elsewhere := filepath.Join(root, "dotfiles", "dbcli")
	os.MkdirAll(elsewhere, 0o755)
	os.WriteFile(filepath.Join(elsewhere, "keep.md"), []byte("keep"), 0o644)
	link := filepath.Join(root, "skills", "dbcli")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	for _, force := range []bool{false, true} {
		if st, _, err := install(t, link, force); st != Refused || err != nil {
			t.Errorf("force=%v: state %v, err %v", force, st, err)
		}
		if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("force=%v: the link was replaced", force)
		}
		if readFile(t, filepath.Join(elsewhere, "keep.md")) != "keep" || len(Files()) > 0 && fileExists(filepath.Join(elsewhere, Main)) {
			t.Errorf("force=%v: the link's target was changed", force)
		}
	}

	file := filepath.Join(root, "skills", "plain")
	os.WriteFile(file, []byte("x"), 0o644)
	if st, _ := Inspect(file, ver, true); st != Refused {
		t.Errorf("a plain file is %v, want refused", st)
	}
}

func fileExists(p string) bool { _, err := os.Lstat(p); return err == nil }

// A link made between Inspect and Apply is still not followed.
func TestApplyRechecksSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "other")
	os.MkdirAll(target, 0o755)
	dir := filepath.Join(root, "dbcli")
	os.Symlink(target, dir)
	errs := Apply([]Target{{Dir: dir, State: Installed}}, ver)
	if errs[0] == nil {
		t.Error("Apply replaced a link")
	}
	if fi, _ := os.Lstat(dir); fi.Mode()&os.ModeSymlink == 0 {
		t.Error("the link is gone")
	}
	if ents, _ := os.ReadDir(root); len(ents) != 2 {
		t.Errorf("staging folder left behind: %v", ents)
	}
}

func TestApplyReadOnlyParentLeavesNothing(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a non-root Unix user")
	}
	parent := filepath.Join(t.TempDir(), "skills")
	os.MkdirAll(parent, 0o755)
	os.Chmod(parent, 0o555)
	defer os.Chmod(parent, 0o755)
	st, _, err := install(t, filepath.Join(parent, "dbcli"), false)
	if st != Installed || err == nil {
		t.Fatalf("state %v, err %v: want an error", st, err)
	}
	if ents, _ := os.ReadDir(parent); len(ents) != 0 {
		t.Errorf("left %v", ents)
	}
}

func TestApplyRemovesStaleStaging(t *testing.T) {
	parent := t.TempDir()
	stale := filepath.Join(parent, stagingPrefix+"crashed")
	os.MkdirAll(filepath.Join(stale, "x"), 0o755)
	other := filepath.Join(parent, ".keep-me")
	os.Mkdir(other, 0o755)
	if _, _, err := install(t, filepath.Join(parent, "dbcli"), false); err != nil {
		t.Fatal(err)
	}
	if fileExists(stale) {
		t.Error("stale staging folder was not removed")
	}
	if !fileExists(other) {
		t.Error("a folder that is not a staging folder was removed")
	}
}

func TestApplyOneFailureKeepsTheOthers(t *testing.T) {
	root := t.TempDir()
	blocker := filepath.Join(root, "file")
	os.WriteFile(blocker, []byte("x"), 0o644) // a parent that is a file: MkdirAll fails
	good1, bad, good2 := filepath.Join(root, "one", "dbcli"), filepath.Join(blocker, "dbcli"), filepath.Join(root, "two", "dbcli")
	errs := Apply([]Target{{Dir: good1}, {Dir: bad}, {Dir: good2}, {Dir: filepath.Join(root, "up"), State: UpToDate}}, ver)
	if errs[0] != nil || errs[1] == nil || errs[2] != nil || errs[3] != nil {
		t.Fatalf("errors = %v", errs)
	}
	for _, d := range []string{good1, good2} {
		if !fileExists(filepath.Join(d, Main)) {
			t.Errorf("%s was not installed", d)
		}
	}
	if fileExists(filepath.Join(root, "up")) {
		t.Error("an up to date target was written")
	}
}

func TestStateString(t *testing.T) {
	var got []string
	for _, s := range []State{Installed, Updated, UpToDate, Skipped, Refused} {
		got = append(got, s.String())
	}
	if want := "installed updated up to date skipped refused"; strings.Join(got, " ") != want {
		t.Errorf("%q", got)
	}
}

// Files in a folder dbcli keeps must stay byte-identical to the embedded ones after an update.
func TestApplyUpdateReplacesWholeFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dbcli")
	install(t, dir, false)
	os.WriteFile(filepath.Join(dir, Main), []byte("edited"), 0o644)
	install(t, dir, false)
	want, _ := Read(Main)
	if !bytes.Equal([]byte(readFile(t, filepath.Join(dir, Main))), want) {
		t.Error("an edited file was not restored")
	}
}
