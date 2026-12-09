# Spec: skill (module id `skill`)

Part of `SPEC.md`. Depends on: nothing at run time (`embed` and the standard library). `cmd/dbcli` calls it before it reads config or connects. Package: `internal/skill`. Status: approved 2026-12-09.

## Objective

Teach AI coding agents (Claude Code, Codex, opencode, pi, and the other agents that read the Agent Skills format) how to use `dbcli` well, with one command: `dbcli skill setup`. The skill is a small folder of Markdown that ships inside the binary, so it always matches the dbcli version the user runs.

An agent is a different user from a person at a prompt. It has no terminal, so interactive mode is not available to it; it reads stdout as data; it must not guess at passwords or at the safety flags. The skill's job is to make the right use the easy one: `dbcli -c "..." --format json`, read-only by default, one result per call, check the exit code, look at the schema before writing SQL.

Success looks like: on a machine with Claude Code and Codex installed, `dbcli skill setup` writes `~/.claude/skills/dbcli/` (Claude Code) and `~/.agents/skills/dbcli/` (Codex, and every other agent that reads that shared folder) and prints one line for each; the user asks the agent "how many orders did we get last week?"; the agent loads the skill, runs `dbcli prod --read-only --format json -c "select count(*) ..."`, and reads the JSON. Running `dbcli skill setup` again after an upgrade replaces the files, and prints `up to date` when nothing changed.

## Scope

In:

- The two commands `dbcli skill setup` and `dbcli skill show`, and their flags.
- The list of supported agents, where each keeps its skills, and how an agent is found on the machine.
- The skill's content: what it covers, how it is laid out, and the rules that keep it true.
- How files are written: staged, atomic, never over something dbcli did not write.

Out:

- Anything the agents do with the skill. dbcli does not start, configure or call an agent, and writes nothing but the skill folder.
- Agent permission settings (`allowed-tools`, allow-lists, MCP). The skill gives no pre-approval; permission is the user's decision.
- An MCP server for dbcli. A skill and the CLI are enough for v1 (see Decisions).
- `dbcli skill remove`, a picker, and an automatic "your skill is out of date" notice (Open Questions).
- Any change to what dbcli itself does. This spec only describes it.

## Tech Stack

Go standard library: `embed`, `io/fs`, `os`, `flag`. No new dependency.

## Design

### Commands

```
dbcli skill setup [--agent <name>[,<name>...]|all] [--user] [--project] [--dir <path>] [--force] [--dry-run]
dbcli skill show [<file>]
```

`skill` is a subcommand only when it is the **first** argument. It runs before `cmd/dbcli` loads config, so it never reads or writes the config file (the first-launch default file of `SPEC-config.md` is not created by it), never connects, and works with no driver, profile or terminal. A profile that is itself named `skill` is selected with `--profile skill`.

**`setup`**

| Flag | Meaning |
|---|---|
| `--agent` | which agents to install for: a comma list of the names in the table below, or `all`. Default: every agent found on this machine. A named agent is installed whether or not it was found. Agents that read the same folder share one install |
| `--user` | install into the user-level skills folder (under the home directory). This is the default when neither `--user` nor `--project` is given; the flag makes it explicit and can be combined with `--project` |
| `--project` | install into the current directory's project skills folder, so the skill travels with a repository. Alone it replaces the user-level install; with `--user` it does both |
| `--dir <path>` | install into `<path>/dbcli/` and nothing else. For an agent not in the table (Cursor, a moved config directory). Cannot be combined with `--agent`, `--user` or `--project` |
| `--force` | replace a `dbcli` folder that dbcli did not write |
| `--dry-run` | print what would be done, write nothing |

One line per **folder** on stdout (agents that read the same folder get one install), naming the agents it serves, then exit. The agents that were not found are one `skipped` line:

```
claude                installed   /home/me/.claude/skills/dbcli
codex, opencode, pi   updated     /home/me/.agents/skills/dbcli
pi, goose, windsurf   skipped     not found (use --agent <name> to install anyway)
```

States: `installed` (new), `updated` (dbcli's own folder, different content), `up to date` (byte-identical, nothing written), `skipped`, `refused` (below), `would install`/`would update` with `--dry-run`. Exit 0 when every target is installed, updated, up to date or skipped; 1 when any is refused or fails to write; 2 for a usage error (unknown agent, `--dir` with `--agent`, `--user` or `--project`, no agent found and none named). With no agent found and none named, the message lists the supported agents and says to use `--agent` or `--dir`.

**`show [<file>]`** prints one embedded file to stdout: `SKILL.md` by default, or a path under it such as `references/config.md`. An unknown name is exit 2 and lists the files. This is for agents and tools that have no skill folder: the text can be pasted into an `AGENTS.md`, a rules file or a system prompt. It writes nothing.

### Supported agents and where they read skills

Paths come from each agent's own documentation (see "Sources", checked 2026-12-09). A user-level path is under `os.UserHomeDir`; a project path is under the current directory. Most agents read a shared folder, `~/.agents/skills`, so the install is by **folder**, not by agent:

| Folder id | User-level skills folder | Project skills folder | Read by |
|---|---|---|---|
| `claude` | `~/.claude/skills` | `.claude/skills` | Claude Code; also opencode, Copilot and Goose |
| `agents` | `~/.agents/skills` | `.agents/skills` | Codex, opencode, pi, Gemini CLI, Copilot, Goose, Windsurf (Devin) |

Agent names for `--agent`, the folder each one installs into, and the directory whose presence means the agent is **found** (user-level, `~` is the home directory):

| Agent | Installs into | Found when exists | Documented in |
|---|---|---|---|
| `claude` | `claude` | `~/.claude` | Claude Code skills docs |
| `codex` | `agents` | `~/.codex` | Codex skills docs |
| `opencode` | `agents` | `~/.config/opencode` | opencode skills docs |
| `pi` | `agents` | `~/.pi` | pi skills docs |
| `gemini` | `agents` | `~/.gemini` | Gemini CLI skills docs |
| `copilot` | `agents` | `~/.copilot` | GitHub Copilot docs |
| `goose` | `agents` | `~/.config/goose` | Goose docs (found-path from third-party sources) |
| `windsurf` | `agents` | `~/.config/devin` or `~/.codeium` | Devin (Windsurf) docs (the second path from older pages) |

- `all` is every row. With no `--agent`, the agents whose "found" directory exists are used, and the folders they map to are installed once each. `claude` and `agents` are also accepted as names, to name a folder directly.
- opencode reads both folders, so a machine with both agents gets two copies that opencode may list twice. They are identical, and spike 2 records whether opencode warns about it.
- **Cursor** has no user-level folder that was confirmed (its project folder is `.cursor/skills`), so it is not in the table. Use `--dir <repo>/.cursor/skills`, which writes `<repo>/.cursor/skills/dbcli`.
- Every path is built from `os.UserHomeDir()` and the literal text in the table, never from `os.UserConfigDir()`: on macOS that returns `~/Library/Application Support`, and the agents above use `~/.config/...` there too. Whether an agent has a variable that moves its skills folder was not checked (spike 1 adds it); none is honoured, and `--dir` covers a moved folder.
- Claude Code does not read `~/.agents/skills` (not documented), which is why `claude` is a separate folder. Codex's documented folder is `~/.agents/skills`, not `~/.codex/skills`.

### What is written

```
<skills-dir>/dbcli/
  SKILL.md                  entry point: loaded when the task matches
  references/               read only when needed
    cli.md
    config.md
    output.md
    meta-commands.md
    sql-by-database.md
    troubleshooting.md
  .dbcli-skill              marker: "dbcli <version>"
```

The folder name is `dbcli`, equal to the skill's `name`, as the Agent Skills format requires.

**Writing is safe.** Each folder is written once, however many agents read it. Files are written to a staging folder next to the target (`.dbcli-skill-<random>`, same filesystem), and the old `dbcli` folder is then removed and the staging folder renamed into place, so an agent that loads skills while `setup` runs sees the old skill or the new one, never half of one. A staging folder left by a crash is ignored by agents (leading dot) and removed by the next `setup`.

**Ownership.** A `dbcli` folder with a `.dbcli-skill` marker was written by dbcli: it is replaced without asking, and any edit in it is lost (to customise, copy the folder to another name; this is stated in `SKILL.md`'s footer and in `--help`). A `dbcli` folder without the marker is somebody else's: it is `refused` and left as it is, unless `--force`. If the `dbcli` entry is a symbolic link it is `refused` with `--force` as well: a link is usually a dotfile manager's, and replacing it would break that. Files are mode 0644 and folders 0755, because the skill holds no secret. Nothing outside `<skills-dir>/dbcli` and its staging folder is created, changed or removed, except the missing parent folders of `<skills-dir>`.

**Up to date** is decided by comparing every embedded file with the installed one, byte for byte, and the marker's version. It does not depend on the clock or on the file's mtime.

### The skill's content

The content is Markdown in `internal/skill/content/`, embedded with `go:embed`, and it is written for an agent, not a person: imperative, concrete, with commands that can be copied.

**`SKILL.md`** has YAML front matter and a body under 200 lines.

```yaml
---
name: dbcli
description: >-
  Run SQL and inspect the schema of PostgreSQL, MySQL/MariaDB and SQLite
  databases from the shell with the dbcli command. Use when the user asks to
  query, explore or export data from a database, to list tables or columns, to
  check what a query returns, or mentions dbcli, a database profile or a
  .sqlite file. Covers non-interactive use, JSON and CSV output, read-only and
  safety flags, exit codes and the config file.
---
```

`description` is at most 1024 characters, third person, and says both what it does and when to use it. There is no `allowed-tools` field (Decisions).

The body, in this order:

1. **Rules that never change** (the part an agent must not skip). Each rule has its reason in a few words:
   - Give the SQL with `-c "<sql>"`, or from a file with `dbcli ... < file.sql`. Never start `dbcli` bare or with an inherited stdin: with no terminal and no `-c` it reads stdin, and an agent's stdin may never close, so the call hangs. Interactive mode is for people.
   - Always pass `--format json` when the output is read by a program; `--format csv` for a large result written to a file with `-o`. Never parse `fancy_grid` or `table`.
   - Use `--read-only` for every call unless the user asked to change data. It refuses every write, and `--yes` does not lift it.
   - Never pass `--yes` on your own. A refused destructive statement (exit 1, `not confirmed`) is a question for the user, not an obstacle. Show the user the exact statement and ask.
   - Never put a password in an argument, a URL or a command you print. Use a profile, `DBCLI_PASSWORD` or the standard `PG*`/`MYSQL_PWD` variable. If the connection fails with an authentication error, stop and ask the user.
   - Look before you write SQL: `\dt` and `\d <table>` first. Do not guess column names.
   - Add `LIMIT`. A script has no row limit, so `select * from big_table` returns every row.
   - Check the exit code and read stderr. stdout holds data only.
2. **Quick start**: the five commands that cover most tasks (connect by profile, by URL, by SQLite file; run a query; list tables; describe a table).
3. **Reading the result**: the JSON shape (array of objects, one object per line, `null`, how numbers, `NUMERIC`/`DECIMAL`, bytes and duplicate column names appear), that only one result-producing statement is valid in `json` and `csv`, and how an empty result looks (`[]`).
4. **Exit codes** (the table from `SPEC-non-interactive.md`) and what to do for each.
5. **Changing data safely**: stop at the first error, earlier statements stay applied, a session lasts one `dbcli` call so a multi-statement `-c` with `begin; ...; commit;` is one transaction and two calls are not, destructive statements are refused without `--yes`.
6. **Where to read more**: one line per file in `references/`, saying when to open it.
7. Footer: "this folder is replaced by `dbcli skill setup`; copy it to keep edits". The text carries no version number, so `show` and the installed file are the same bytes in every build; the version is in the `.dbcli-skill` marker.

**`references/`** holds the detail, one level deep (nothing in it links to another reference), each file with a table of contents when over 100 lines:

| File | Holds |
|---|---|
| `cli.md` | every flag, short and long; every `DBCLI_*` variable and the compatibility `PG*`/`MYSQL_*` variables; the positional argument forms (profile, URL, SQLite path); precedence flags > positional > env > profile > `[main]`; stdin scripts; `-o`; `-v`; mode selection |
| `config.md` | where the file is, the first-launch template, every key with its default and meaning, profiles, TLS and SSH keys, `read_only` being one-way, `named_queries`; how to list profile names without printing a password (`dbcli --list-profiles`) |
| `output.md` | the five formats, which is for what, the JSON and CSV rules in full, NULL handling, `max_cell_width` cutting text in table formats and never in `json` or `csv`, vertical output, `-o` |
| `meta-commands.md` | the backslash commands, which work in a script (`\dt`, `\d`, `\l`, `\q`, `\?`, `\n <name> [args]`) and which are errors there, what `\d` prints in `json` (columns only), saved queries with `$1`..`$9` |
| `sql-by-database.md` | what differs between PostgreSQL, MySQL/MariaDB and SQLite for the things an agent does most: quoting identifiers, `LIMIT`, catalog queries (`information_schema`, `sqlite_master`, `pg_catalog`), current database, explain, date functions |
| `troubleshooting.md` | each error message dbcli prints and what to do: no driver, unknown profile, connect failure (exit 3), `read-only mode is on`, `not confirmed`, unterminated string, `not available in batch mode`, lost connection, and the one-line `dbcli: wrote a default config file to <path>` that the first run on a machine prints to stderr (harmless, printed once, not a failure) |

**Examples use a fictional `shop` database and never a real host, user or password.** Placeholders are written `<like-this>`.

### Keeping the skill true

The skill is documentation that an agent obeys, so a wrong line does damage. These are checked by tests (Testing Strategy), so a change to dbcli that the skill does not follow fails the build:

- Every flag the program defines appears in `references/cli.md`.
- Every `DBCLI_*` and compatibility variable in `SPEC-config.md`'s tables appears in `references/cli.md`.
- Every `Settings` key (every `toml` tag of `config.Section` and `config.MainSection`) appears in `references/config.md`.
- Every command from `meta.Commands()` and `saved` appears in `references/meta-commands.md`.
- Every exit code appears in `SKILL.md`.
- Every `dbcli ...` command line in a fenced block that is marked ` ```sh run ` is executed against a temporary SQLite database by a `cli` test and must exit as the block says. This keeps the examples working.

## Commands

```
go test ./internal/skill/...
go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...    # runs the built binary with HOME set to a temp folder
```

## Project Structure

```
internal/skill/skill.go          Agents, Target, Plan, Apply: where to write and how
internal/skill/content/          SKILL.md and references/*.md, embedded
internal/skill/skill_test.go     Plan and Apply against a temp home
cmd/dbcli/skill.go               `dbcli skill ...`: flags, output lines, exit codes
cmd/dbcli/skill_test.go          the keep-it-true tests (no build tag: they read flag and config definitions)
cmd/dbcli/cli_test.go            //go:build cli: the built binary
```

## Code Style

`internal/skill` takes the home directory and the working directory as arguments, so tests never touch the real home. No environment variable is read, because no agent's variable that moves its skills folder is honoured. It returns a plan (a list of targets with a state) separately from applying it, which is what `--dry-run` prints.

```go
type Target struct {
	Agent string
	Dir   string // <skills-dir>/dbcli
	State State  // Installed, Updated, UpToDate, Skipped, Refused
	Why   string // for Skipped and Refused
}

func Plan(o Options, home, cwd string) ([]Target, error) // Options carries Version; a UsageError is exit 2
func Inspect(dir, version string, force bool) (State, string)
func Apply(ts []Target, version string) []error          // one error per target, nil when written or nothing to do
```

## Testing Strategy

- **Plan** (table-driven, a temp home): each folder's user and project path; an agent is found when its directory exists and skipped when not; a named agent is planned even when not found; agents that share a folder give one target that lists them all (`codex,pi` is one install); `claude` and `codex` give two; `--dir`; `all`; no agent found and none named is a usage error; unknown agent; `--dir` with `--agent`, `--user` or `--project`; no scope flag and `--user` plan the same folders; `--project` alone plans only project folders; `--user --project` plans both, one line per folder.
- **Apply**: a new folder (`installed`, every file present, mode 0644/0755 on Unix); the same again (`up to date`, no file's mtime changed); a changed embedded file or an older marker (`updated`, the old file replaced and a file removed from the embed is removed); a `dbcli` folder with no marker (`refused`, left untouched byte for byte; with `--force` replaced); a symlink (`refused`, also with `--force`); a read-only parent (an error, nothing half-written, no staging folder left); a leftover staging folder from a crash is removed; two agents where the second fails still installs the first.
- **Content**: `SKILL.md` front matter parses; `name` is `dbcli` and matches the folder; `description` is 1..1024 characters and has no angle brackets; the body is under 200 lines; every file linked from `SKILL.md` exists and every `references/` file is linked; no reference links to another reference; no line holds a password-like value, a real host or an absolute path of the author's machine.
- **Keeping the skill true** (above), in `cmd/dbcli`, without a tag.
- **CLI tests** (`-tags cli`, `HOME`, `XDG_CONFIG_HOME` and `APPDATA` set to a temp folder): `skill setup --agent claude` writes the files and exits 0 and the second run says `up to date`; `skill setup` with no agent folders and no `--agent` exits 2; `skill setup --agent claude,codex --dry-run` writes nothing; a foreign `dbcli` folder exits 1 and is untouched; `skill setup --dir <d>` writes `<d>/dbcli`; **no `skill` command creates `~/.config/dbcli/config.toml` or reads `DBCLI_CONFIG`**; `skill show` prints `SKILL.md`; `skill show references/nope.md` exits 2; `--profile skill` still selects a profile named `skill`.
- Target: at least 85% statement coverage for `internal/skill`. Linux, macOS and Windows.

## Boundaries

- **Always:** write only inside `<skills-dir>/dbcli` and its staging folder; leave a folder dbcli did not write alone; keep every example free of real hosts, users and passwords; keep the embedded text in step with the flags, keys, commands and exit codes the tests list.
- **Ask first:** a new agent in the table; adding `allowed-tools` or any other permission field to `SKILL.md`; a command other than `setup` and `show`; a network call of any kind; writing outside the skills folder (an `AGENTS.md`, a settings file, a hook).
- **Never:** read or write the dbcli config file, connect to a database, or start an agent from `dbcli skill`; put a secret in the skill; follow a symlink at `<skills-dir>/dbcli` to replace what it points to; pre-approve commands for the agent.

## Success Criteria

1. `dbcli skill setup --agent claude` creates `~/.claude/skills/dbcli/SKILL.md` and `references/`, `--agent codex` (or `pi`, `opencode`) creates `~/.agents/skills/dbcli/`, and the front matter is valid for the Agent Skills format (`skills-ref validate`, when available, passes).
2. With no `--agent`, only the agents found on the machine are installed, one install per folder, and the rest are listed as `skipped`.
3. A second run changes nothing and says `up to date`; a run after an upgrade says `updated`; a folder dbcli did not write is never overwritten without `--force`, and a symlink never.
4. `dbcli skill ...` never creates the config file, never connects, and needs no terminal.
5. An agent reading only `SKILL.md` knows to use `-c`, `--format json`, `--read-only`, to look at the schema first and to leave `--yes` and passwords to the user.
6. The keep-it-true tests fail when a flag, config key, meta command or exit code is added without the skill following.
7. `dbcli skill show` prints the same text that `setup` writes.
8. Coverage of `internal/skill` is at least 85%.

## Spikes

Results (T57, 2026-12-09). Versions are the ones installed on the development machine. "not tested" is the acceptance's mark for an agent that is not installed or not run.

| Agent | Version | Listed | Duplicate copies |
|---|---|---|---|
| `claude` | 2.1.337 | yes | n/a (one copy) |
| `codex` | codex-cli 0.175.0 | yes | not tested |
| `opencode` | v2.2.5 | yes | one listing, no warning, with both folders |
| `pi`, `gemini`, `copilot`, `goose`, `windsurf` | | not tested | not tested |

1. **Load the skill in each agent.** Also read each agent's documentation for a variable that moves its skills folder. Install into a scratch home and start each agent that is installed on a development machine, then check the skill is listed (Claude Code: `/skills` or asking what skills it has; the others by their own means). Record the version tested. A path from documentation that does not load is a defect in this spec's table, not a reason to drop the agent. Blocks marking this spec approved for the agents that cannot be tested.
2. **Two copies for one agent.** opencode reads `~/.claude/skills` and `~/.agents/skills`; Copilot and Goose read both folders too. Check whether any of them lists or warns about the same skill twice, and whether the first folder wins. If one does, decide between installing only into `agents` when `claude` is also installed, or leaving two identical copies. Record the result in the agent table.

## Decisions

- **A skill, not an MCP server.** The CLI already has a machine-readable mode with exit codes. A skill costs the agent roughly a hundred tokens until the task matches, then loads the rules; an MCP server would need a running process, a configuration step per agent and tool schemas in every conversation. An MCP server can be a separate spec if an agent needs a long-lived connection.
- **Embedded in the binary.** The skill describes this build's flags, so it ships with it and `setup` needs no network. The cost is that an installed skill is stale after an upgrade until `setup` runs again (Open Questions).
- **One entry file, six references.** The entry file holds the rules and the quick start so an agent that reads only it does the right thing; detail loads on demand. References are one level deep because agents may read a nested file only partly.
- **No `allowed-tools`.** Some agents let a skill pre-approve a command pattern. `Bash(dbcli:*)` would also approve `--yes`, `--read-only=false`-style misuse and a connection to production. Approval stays with the user.
- **Read-only first.** The skill tells the agent to pass `--read-only` on every call and to ask before anything else. This is a rule in the skill, not a dbcli default, because a person at a prompt must keep the unrestricted default.
- **`-c` or a redirected file, always.** An agent that runs `dbcli` with no `-c` and an open stdin hangs. The skill makes it a rule, and the exit-2 path for "terminal stdin, redirected stdout" (`SPEC-non-interactive.md`) is not enough, because an agent's stdin is usually a pipe.
- **`skill` is the first argument only.** It keeps `dbcli skill` out of the config and connection path, so it works on a fresh machine and does not create the default config file. The price is a profile named `skill` needing `--profile`.
- **Ownership by a marker file**, not a hash of every file. A marker is enough to tell "dbcli's folder, replace it" from "somebody's, hands off". `// shortcut: an edit inside dbcli's own folder is overwritten without a warning; compare against the recorded content and refuse when someone needs to keep edits.`
- **Install by folder, not by agent.** Documentation shows that Codex, opencode, pi, Gemini CLI, Copilot, Goose and Windsurf all read `~/.agents/skills`, and that Claude Code does not. Two folders cover eight agents, and one skill is never written twice into a folder. The agent names stay in the command because that is what a user knows.
- **Agents found by their config folder.** `setup` with no `--agent` installs for what is there instead of creating `~/.codex` for a user who does not run Codex.
- **`show` instead of an `AGENTS.md` writer.** Agents without skills read an instructions file; writing into a user's or a repository's instructions file is an edit to a file dbcli does not own, so `show` prints the text and the user places it.

## Required amendments to other specs

1. **`SPEC.md`**: add the capability-map row (`skill`, depends on nothing, v1) and the module-spec row; the build order puts it after `saved-queries`; an Objective line says agents are a user group.
2. **`SPEC-config.md`**: positional `skill` is a subcommand only as the first argument; a profile named `skill` is selected with `--profile skill`.
3. **`SPEC-non-interactive.md`**: nothing changes in the spec; the skill's rules restate it. The keep-it-true tests make a later change to its flags or exit codes fail until the skill follows.
4. **`cmd/dbcli`**: `main` dispatches `skill` before `settings()`.
5. **Done, commit 16dbcc97:** with no driver, profile or file, `dbcli -c "select 1"` exited 3 ("could not connect") against `SPEC-non-interactive.md`'s 2 for a usage error. It now exits 2 with a `cli` test, so the skill documents 2 for `no database driver`.

## Verification record

T65, 2026-12-09, on Linux. `go test -race -cover ./...` passes (with the `PG*` variables unset), as do `-tags cli`, `-tags integration` and the `CGO_ENABLED=0` cross-build for linux/amd64, darwin/amd64, darwin/arm64 and windows/amd64. Coverage of `internal/skill` is 94.6%.

| Success | Checked by |
|---|---|
| 1 | `TestSkillSetup` (both folders, `references/`), `TestFrontMatter` (name, description, lengths). `skills-ref validate` is not installed here: **not run**. |
| 2 | `TestSkillSetupFindsAgents`, `TestPlan`, `TestPlanSameFolderOnce` |
| 3 | `TestApplyUpToDateTouchesNothing`, `TestApplyUpdates`, `TestApplyForeignFolder`, `TestApplyRefusesSymlinkAndFile`, `TestApplyRechecksSymlink`, `TestSkillSetupForeignFolder` |
| 4 | `TestSkillShow`, `TestSkillLeavesConfigAlone`, `TestProfileNamedSkill` |
| 5 | `TestRulesPresent`, `TestSkillExamplesRun` |
| 6 | `TestSkillCLIListsFlags`, `TestSkillCLIListsEnvironment`, `TestSkillConfigListsKeys`, `TestSkillMetaCommandsListed`, `TestSkillMetaBatchClaims`, `TestSkillListsExitCodes`, `TestSkillTroubleshooting`; each fails when its line is removed from the file (tried) |
| 7 | `TestSkillShow` and `TestSkillSetup` compare with `skill.Read(skill.Main)` |
| 8 | 94.6% with `-race` |

Spike 1 (T57), reported by the user on 2026-12-09: the skill is listed and loads in Claude Code (2.1.337), Codex (codex-cli 0.175.0) and opencode (v2.2.5). Those are the versions found on the development machine; the user reported the result, the test steps were not recorded here.

Not verified: Windows and macOS were only built and vetted, not run (the CI matrix of T56 runs them); the mode assertions skip on Windows and the symlink tests skip there. Spike 2 for opencode (2026-12-09): with `~/.claude/skills/dbcli` and `~/.agents/skills/dbcli` both present, `opencode run "list your skills"` (v2.2.5) lists `dbcli` once and shows no duplicate warning. The list is the model's answer, not the skill tool's raw output, so this is evidence, not proof. The decision "two identical copies" therefore stands for opencode.

Spike 1 is not done for `pi`, `gemini`, `copilot`, `goose` and `windsurf`: they are **not tested**. Spike 2 is not done for Copilot and Goose, which read both folders too and are not installed here.

## Sources

Checked on 2026-12-09 by reading the pages; "not documented" means the page did not say.

- Claude Code: https://code.claude.com/docs/en/skills (`~/.claude/skills/<name>/SKILL.md`, `.claude/skills/<name>/SKILL.md`; all fields optional, `description` recommended).
- Codex: https://learn.chatgpt.com/docs/build-skills (moved from developers.openai.com/codex/skills): `$HOME/.agents/skills`, `.agents/skills` from the working directory up to the repository root; `SKILL.md` with `name` and `description`; symlinked skill folders are followed.
- opencode: https://opencode.ai/docs/skills/ : `~/.config/opencode/skills`, `.opencode/skills`, and, for compatibility, `~/.claude/skills`, `~/.agents/skills`, `.claude/skills`, `.agents/skills`.
- pi: https://github.com/earendil-works/pi (`packages/coding-agent/docs/skills.md`): `~/.pi/agent/skills`, `~/.agents/skills`, `.pi/skills`, `.agents/skills`; `name` up to 64 characters, `description` up to 1024; a skill without a description is not loaded.
- Agent Skills format: https://agentskills.io/specification (`name` 1-64 characters, lowercase letters, digits and hyphens, equal to the folder name; `description` 1-1024; `SKILL.md` under 500 lines; optional `references/`, `scripts/`, `assets/`). It defines no client folder.
- Gemini CLI: https://geminicli.com/docs/cli/skills/ (`~/.gemini/skills` or `~/.agents/skills`, `.gemini/skills` or `.agents/skills`).
- GitHub Copilot: https://docs.github.com/en/copilot/concepts/agents/about-agent-skills (`~/.copilot/skills`, `~/.agents/skills`, `.github/skills`, `.claude/skills`, `.agents/skills`).
- Goose: https://goose-docs.ai/docs/guides/context-engineering/using-skills (`~/.agents/skills`, `.agents/skills`, `.goose/skills`, `.claude/skills`).
- Windsurf (Devin): https://docs.devin.ai/desktop/cascade/skills (`~/.config/devin/skills`, `.devin/skills`, and `.agents/skills`).
- Not confirmed: Cursor's user-level folder (its official page redirected off-site); Copilot's front matter limits; Gemini CLI's front matter rules; whether Codex reads `~/.claude/skills`.

## Open Questions

Each has a recommended answer. None blocks writing the code.

1. **Should `dbcli skill setup` ask which agents to install for when run on a terminal?** Recommended: no. The default (agents found) is right for most people, and `--agent` and `--dry-run` cover the rest. A picker is more code to test on three platforms.
2. **Should dbcli tell the user the installed skill is out of date?** Recommended: not in v1. A notice on every start is noise, and reading the skill folder on every start costs a file read. `skill setup` in the release notes' upgrade steps is enough. Revisit if people report stale skills.
3. **Should `skill remove` exist?** Recommended: not now. Deleting `<skills-dir>/dbcli` is one command and the marker makes it obviously dbcli's. Add it when someone asks.
4. **Should the skill be published as a plugin or in a marketplace for the agents that have one?** Recommended: not in this spec. That is a release and distribution decision, and `setup` works without it.
5. **Should references be generated from the specs and the code instead of written by hand?** Recommended: hand-written, with the keep-it-true tests. The flag table, the config keys and the meta commands could be generated later if the tests fail often.
