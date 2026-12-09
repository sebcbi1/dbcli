package skill

import (
	"errors"
	"strings"
	"testing"
)

func TestFilesAndRead(t *testing.T) {
	files := Files()
	if len(files) == 0 || files[0] != Main {
		t.Fatalf("Files() = %v, want SKILL.md first", files)
	}
	for _, f := range files {
		if b, err := Read(f); err != nil || len(b) == 0 {
			t.Errorf("Read(%q): %d bytes, %v", f, len(b), err)
		}
	}
	for _, bad := range []string{"", ".", "nope.md", "../skill.go", "/SKILL.md", "content/SKILL.md", "references"} {
		if _, err := Read(bad); !errors.Is(err, ErrNotFound) {
			t.Errorf("Read(%q) = %v, want ErrNotFound", bad, err)
		}
	}
	if b, _ := Read(Main); !strings.HasPrefix(string(b), "---\nname: dbcli\n") {
		t.Errorf("SKILL.md does not start with its front matter")
	}
}
