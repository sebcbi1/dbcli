package main

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2/styles"
)

func TestPreviewThemes(t *testing.T) {
	var out bytes.Buffer
	if code := previewThemes(false, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	got := out.String()
	names := append([]string{"none"}, styles.Names()...)
	if len(names) < 51 {
		t.Fatalf("only %d chroma styles", len(names))
	}
	for _, n := range names {
		if !strings.Contains(got, fmt.Sprintf("theme = %q\n", n)) {
			t.Errorf("no section for theme %q", n)
		}
	}
	if n := strings.Count(got, "select"); n < len(names) {
		t.Errorf("sample SQL shown %d times for %d themes", n, len(names))
	}
	for _, want := range []string{"\x1b[", "Grace", "<null>", "╞"} {
		if !strings.Contains(got, want) {
			t.Errorf("output has no %q", want)
		}
	}
}

// NO_COLOR: every theme is drawn as none, so no colour sequence appears.
func TestPreviewThemesNoColor(t *testing.T) {
	var out bytes.Buffer
	previewThemes(true, &out)
	if m := regexp.MustCompile(`\x1b\[[0-9;]*3[89];`).FindString(out.String()); m != "" {
		t.Errorf("colour sequence %q with NO_COLOR", m)
	}
	if !strings.Contains(out.String(), `theme = "monokai"`) {
		t.Error("theme sections missing")
	}
}
