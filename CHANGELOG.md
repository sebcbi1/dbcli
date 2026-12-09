# Changelog

## Unreleased

### Added

- `dbcli skill setup` installs an Agent Skills folder for Claude Code (`~/.claude/skills/dbcli`) and for Codex, opencode, pi, Gemini CLI, Copilot, Goose and Windsurf (`~/.agents/skills/dbcli`); `--agent`, `--user`, `--project`, `--dir`, `--dry-run` and `--force` choose where. `dbcli skill show [file]` prints the embedded skill. The skill teaches an agent to use `-c`, `--format json` and `--read-only`, and has references for the command line, the config file, output formats, meta commands, SQL per database and troubleshooting. Run `dbcli skill setup` again after an upgrade.
- `dbcli --preview-themes` prints every colour theme (`none` and each chroma style) as a `theme = "..."` line, a highlighted sample query and a sample result table. It reads no config and connects to nothing. It writes colour even into a pipe, so `dbcli --preview-themes | less -R` works; `NO_COLOR` gives the plain styles.
- `dbcli --list-profiles` prints the profile names of the config file, one per line. It reads the file only, so no password is shown, and it never opens the REPL or reads stdin.

### Fixed

- `dbcli -c "select 1"` with no profile, URL, file or `--driver` now exits 2 (`no database driver`), not 3.
