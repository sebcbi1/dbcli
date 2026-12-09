package main

import (
	"testing"

	"github.com/sebcbi1/dbcli/internal/completion"
	"github.com/sebcbi1/dbcli/internal/meta"
)

// metaCommands converts meta.ArgKind to completion.ArgKind by value.
func TestArgKinds(t *testing.T) {
	pairs := [][2]int{
		{int(meta.ArgNone), int(completion.ArgNone)},
		{int(meta.ArgRelation), int(completion.ArgRelation)},
		{int(meta.ArgDatabase), int(completion.ArgDatabase)},
		{int(meta.ArgFree), int(completion.ArgFree)},
	}
	for i, p := range pairs {
		if p[0] != p[1] {
			t.Errorf("kind %d: meta %d, completion %d", i, p[0], p[1])
		}
	}
	got := map[string]completion.ArgKind{}
	for _, c := range metaCommands() {
		got[c.Name] = c.Arg
	}
	if got[`\dt`] != completion.ArgRelation || got[`\connect`] != completion.ArgDatabase || got[`\quit`] != completion.ArgNone {
		t.Errorf("converted: %v", got)
	}
}
