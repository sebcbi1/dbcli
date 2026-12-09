package skill

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A skills folder that agents read. Most agents share ~/.agents/skills, so the install is
// by folder and one skill is never written twice into a folder.
type folder struct {
	id   string
	path string // below the home directory (user level) or the working directory (project level)
}

var (
	folderClaude = folder{"claude", ".claude/skills"}
	folderAgents = folder{"agents", ".agents/skills"}
	folders      = []folder{folderClaude, folderAgents}
)

type agent struct {
	name   string
	folder folder
	found  []string // below the home directory; the agent is "found" when any exists
}

// Paths are from each agent's documentation, checked 2026-12-09 (SPEC-skill.md, Sources).
var agents = []agent{
	{"claude", folderClaude, []string{".claude"}},
	{"codex", folderAgents, []string{".codex"}},
	{"opencode", folderAgents, []string{".config/opencode"}},
	{"pi", folderAgents, []string{".pi"}},
	{"gemini", folderAgents, []string{".gemini"}},
	{"copilot", folderAgents, []string{".copilot"}},
	{"goose", folderAgents, []string{".config/goose"}},
	{"windsurf", folderAgents, []string{".config/devin", ".codeium"}},
}

// Names returns the agent names `--agent` accepts, in table order.
func Names() []string {
	var out []string
	for _, a := range agents {
		out = append(out, a.name)
	}
	return out
}

// UsageError is a mistake in how Plan was asked, not a failure to write: exit 2.
type UsageError string

func (e UsageError) Error() string { return string(e) }

// Options is `dbcli skill setup`'s flags.
type Options struct {
	Agents        []string // names, "all", or the folder ids claude and agents; empty means every agent found
	User, Project bool     // neither set means User; both set means both
	Dir           string   // install into <Dir>/dbcli and nothing else
	Force         bool
	Version       string // dbcli's version, for the marker
}

// Plan decides which folders to write and what would happen to each, and touches nothing.
// home and cwd are arguments so tests never use the real ones. No agent's own variable that
// moves its skills folder is honoured; --dir covers that.
func Plan(o Options, home, cwd string) ([]Target, error) {
	if o.Dir != "" {
		if len(o.Agents) > 0 || o.User || o.Project {
			return nil, UsageError("--dir cannot be combined with --agent, --user or --project")
		}
		return []Target{target("dir", filepath.Join(o.Dir, "dbcli"), o)}, nil
	}
	if home == "" {
		return nil, UsageError("no home directory; use --dir")
	}
	chosen, skipped, err := choose(o.Agents, home)
	if err != nil {
		return nil, err
	}
	var ts []Target
	seen := map[string]bool{}
	for _, scope := range []struct {
		on   bool
		base string
	}{{o.User || !o.Project, home}, {o.Project, cwd}} {
		if !scope.on {
			continue
		}
		for _, f := range folders {
			var names []string
			for _, c := range chosen {
				if c.folder == f {
					names = append(names, c.name)
				}
			}
			dir := filepath.Join(scope.base, filepath.FromSlash(f.path), "dbcli")
			if len(names) > 0 && !seen[dir] {
				seen[dir] = true
				ts = append(ts, target(strings.Join(names, ", "), dir, o))
			}
		}
	}
	if len(skipped) > 0 {
		ts = append(ts, Target{Agent: strings.Join(skipped, ", "), State: Skipped,
			Why: "not found (use --agent <name> to install anyway)"})
	}
	return ts, nil
}

func target(who, dir string, o Options) Target {
	st, why := Inspect(dir, o.Version, o.Force)
	return Target{Agent: who, Dir: dir, State: st, Why: why}
}

// choose returns the agents to install for, and the names of agents left out because they
// were not found. A named agent is chosen whether or not it was found.
func choose(names []string, home string) (chosen []agent, skipped []string, err error) {
	known := strings.Join(Names(), ", ")
	if len(names) == 0 {
		for _, a := range agents {
			if exists(home, a.found) {
				chosen = append(chosen, a)
			} else {
				skipped = append(skipped, a.name)
			}
		}
		if len(chosen) == 0 {
			return nil, nil, UsageError("no agent found on this machine; use --agent <name> or --dir <path>; agents: " + known)
		}
		return chosen, skipped, nil
	}
	add := func(a agent) {
		for _, c := range chosen {
			if c.name == a.name {
				return
			}
		}
		chosen = append(chosen, a)
	}
	for _, n := range names {
		switch n = strings.ToLower(strings.TrimSpace(n)); {
		case n == "all":
			for _, a := range agents {
				add(a)
			}
		case n == "agents": // the shared folder, named directly
			add(agent{"agents", folderAgents, nil})
		default:
			i := indexOf(n)
			if i < 0 {
				return nil, nil, UsageError(fmt.Sprintf("unknown agent %q; agents: %s, agents (the shared folder), all", n, known))
			}
			add(agents[i])
		}
	}
	return chosen, nil, nil
}

func indexOf(name string) int {
	for i, a := range agents {
		if a.name == name {
			return i
		}
	}
	return -1
}

func exists(home string, rel []string) bool {
	for _, r := range rel {
		if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(r))); err == nil {
			return true
		}
	}
	return false
}
