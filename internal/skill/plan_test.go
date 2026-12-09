package skill

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// home makes a temp home holding the named folders.
func home(t *testing.T, dirs ...string) string {
	t.Helper()
	h := t.TempDir()
	for _, d := range dirs {
		if err := os.MkdirAll(filepath.Join(h, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// lines flattens a plan to "agents state path-below-root" so a table can compare it.
func lines(ts []Target, root string) []string {
	var out []string
	for _, t := range ts {
		dir := strings.TrimPrefix(filepath.ToSlash(strings.TrimPrefix(t.Dir, root)), "/")
		out = append(out, strings.TrimSuffix(t.Agent+" | "+t.State.String()+" | "+dir, " | "))
	}
	return out
}

func TestPlan(t *testing.T) {
	cwd := "/work/repo"
	tests := []struct {
		name  string
		dirs  []string
		o     Options
		want  []string
		usage string // a UsageError containing this text
	}{
		{name: "named claude", o: Options{Agents: []string{"claude"}},
			want: []string{"claude | installed | .claude/skills/dbcli"}},
		{name: "named agents that share a folder give one install", o: Options{Agents: []string{"codex", "pi"}},
			want: []string{"codex, pi | installed | .agents/skills/dbcli"}},
		{name: "claude and codex give two", o: Options{Agents: []string{"codex", "claude"}},
			want: []string{"claude | installed | .claude/skills/dbcli", "codex | installed | .agents/skills/dbcli"}},
		{name: "a named agent is planned although not found", dirs: []string{".gemini"}, o: Options{Agents: []string{"opencode"}},
			want: []string{"opencode | installed | .agents/skills/dbcli"}},
		{name: "folder names", o: Options{Agents: []string{"agents", "claude"}},
			want: []string{"claude | installed | .claude/skills/dbcli", "agents | installed | .agents/skills/dbcli"}},
		{name: "all", o: Options{Agents: []string{"all"}},
			want: []string{"claude | installed | .claude/skills/dbcli",
				"codex, opencode, pi, gemini, copilot, goose, windsurf | installed | .agents/skills/dbcli"}},
		{name: "names are trimmed and case-insensitive", o: Options{Agents: []string{" Codex "}},
			want: []string{"codex | installed | .agents/skills/dbcli"}},
		{name: "found agents are installed, the others skipped", dirs: []string{".claude", ".pi", ".config/devin"},
			want: []string{"claude | installed | .claude/skills/dbcli", "pi, windsurf | installed | .agents/skills/dbcli",
				"codex, opencode, gemini, copilot, goose | skipped | "}},
		{name: "the second windsurf directory also counts", dirs: []string{".codeium"}, o: Options{},
			want: []string{"windsurf | installed | .agents/skills/dbcli",
				"claude, codex, opencode, pi, gemini, copilot, goose | skipped | "}},
		{name: "--user is the default", o: Options{Agents: []string{"claude"}, User: true},
			want: []string{"claude | installed | .claude/skills/dbcli"}},
		{name: "--project alone plans only project folders", o: Options{Agents: []string{"claude", "codex"}, Project: true},
			want: []string{"claude | installed | work/repo/.claude/skills/dbcli", "codex | installed | work/repo/.agents/skills/dbcli"}},
		{name: "--user --project plans both, one line per folder", o: Options{Agents: []string{"codex"}, User: true, Project: true},
			want: []string{"codex | installed | .agents/skills/dbcli", "codex | installed | work/repo/.agents/skills/dbcli"}},
		{name: "--dir", o: Options{Dir: "/x/y"}, want: []string{"dir | installed | x/y/dbcli"}},
		{name: "--dir with --agent", o: Options{Dir: "/x", Agents: []string{"claude"}}, usage: "--dir cannot be combined"},
		{name: "--dir with --user", o: Options{Dir: "/x", User: true}, usage: "--dir cannot be combined"},
		{name: "--dir with --project", o: Options{Dir: "/x", Project: true}, usage: "--dir cannot be combined"},
		{name: "unknown agent", o: Options{Agents: []string{"claude", "vim"}}, usage: `unknown agent "vim"`},
		{name: "nothing found and nothing named", usage: "no agent found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := home(t, tt.dirs...)
			ts, err := Plan(tt.o, h, cwd)
			if tt.usage != "" {
				var ue UsageError
				if !errors.As(err, &ue) || !strings.Contains(err.Error(), tt.usage) {
					t.Fatalf("err = %v, want a UsageError with %q", err, tt.usage)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := lines(ts, h)
			want := make([]string, len(tt.want))
			for i, l := range tt.want {
				want[i] = strings.TrimSuffix(l, " | ")
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("plan:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// Where project and user folders are the same (cwd is the home) there is one line, not two.
func TestPlanSameFolderOnce(t *testing.T) {
	h := home(t)
	ts, err := Plan(Options{Agents: []string{"codex"}, User: true, Project: true}, h, h)
	if err != nil || len(ts) != 1 {
		t.Fatalf("%v, %v", ts, err)
	}
}

func TestPlanStates(t *testing.T) {
	h := home(t)
	o := Options{Agents: []string{"codex"}, Version: ver}
	dir := filepath.Join(h, ".agents", "skills", "dbcli")

	ts, _ := Plan(o, h, h)
	if ts[0].State != Installed {
		t.Fatalf("new: %v", ts[0].State)
	}
	Apply(ts, ver)
	if ts, _ = Plan(o, h, h); ts[0].State != UpToDate {
		t.Errorf("again: %v", ts[0].State)
	}
	os.WriteFile(filepath.Join(dir, Marker), []byte("dbcli 0.0.1\n"), 0o644)
	if ts, _ = Plan(o, h, h); ts[0].State != Updated {
		t.Errorf("old marker: %v", ts[0].State)
	}
	os.Remove(filepath.Join(dir, Marker))
	ts, _ = Plan(o, h, h)
	if ts[0].State != Refused || !strings.Contains(ts[0].Why, "--force") {
		t.Errorf("no marker: %v %q", ts[0].State, ts[0].Why)
	}
	o.Force = true
	if ts, _ = Plan(o, h, h); ts[0].State != Updated {
		t.Errorf("force: %v", ts[0].State)
	}
}

func TestPlanNoHome(t *testing.T) {
	if _, err := Plan(Options{Agents: []string{"claude"}}, "", "/w"); err == nil {
		t.Error("want a usage error without a home directory")
	}
	if ts, err := Plan(Options{Dir: "/x"}, "", "/w"); err != nil || len(ts) != 1 {
		t.Errorf("--dir needs no home: %v, %v", ts, err)
	}
}
