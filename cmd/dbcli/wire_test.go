package main

import (
	"context"
	"io"
	"testing"

	"github.com/sebcbi1/dbcli/internal/completion"
	"github.com/sebcbi1/dbcli/internal/meta"
	"github.com/sebcbi1/dbcli/internal/saved"
	"github.com/sebcbi1/dbcli/internal/sqllex"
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
	for _, n := range []string{`\n`, `\ns`, `\ns!`, `\nd`} {
		if _, ok := got[n]; !ok {
			t.Errorf("%s is not completed", n)
		}
		if _, handled, _ := saved.New(fileStore{"/nonexistent/config.toml"}, sqllex.SQLite).Run(context.Background(), n+" x", nil, io.Discard); !handled {
			t.Errorf("%s is not a saved-query command", n)
		}
	}
	if got[`\dt`] != completion.ArgRelation || got[`\connect`] != completion.ArgDatabase || got[`\quit`] != completion.ArgNone {
		t.Errorf("converted: %v", got)
	}
}
