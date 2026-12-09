package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/sebcbi1/dbcli/internal/skill"
)

// An agent obeys SKILL.md, so every exit code the program returns must be in its table.
func TestSkillListsExitCodes(t *testing.T) {
	b, err := skill.Read(skill.Main)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{0, 1, exitUsage, exitConnect, 130} {
		if !strings.Contains(string(b), fmt.Sprintf("| %d |", code)) {
			t.Errorf("SKILL.md has no exit code table row for %d", code)
		}
	}
}
