# Changelog

## Unreleased

### Added

- `url` in a profile takes the same text as the command-line argument (`postgres://me@host/app`, `mysql://...`, `sqlite:x.db`, a `.db` file), so a profile can be one line. Keys beside it, such as `password`, override its parts. A password inside the url triggers the `chmod 600` warning.
- `continuation_prompt` in the config file sets the prefix of the later lines of a multi-line input. `"none"` removes the `->` prefix and its padding, so text copied from the terminal is clean SQL; any other text is used as typed; the default is unchanged.
- Completion: with an item selected in the popup, typing a character that cannot be part of a word (space, comma, parenthesis, semicolon, dot, quote) accepts the item and then types the character. Letters and digits still narrow the list.
- `vi = true` in the config file edits the interactive input line with vi keys. The prompt starts in insert mode (emacs keys still work there); Esc enters normal mode with motions, `i a I A o O`, `x X D C s S`, `dd cc yy`, operators with motions, `p P`, `r`, `~`, `u` and counts. The cursor shape shows the mode.
- `dbcli skill setup` installs an Agent Skills folder for Claude Code (`~/.claude/skills/dbcli`) and for Codex, opencode, pi, Gemini CLI, Copilot, Goose and Windsurf (`~/.agents/skills/dbcli`); `--agent`, `--user`, `--project`, `--dir`, `--dry-run` and `--force` choose where. `dbcli skill show [file]` prints the embedded skill. The skill teaches an agent to use `-c`, `--format json` and `--read-only`, and has references for the command line, the config file, output formats, meta commands, SQL per database and troubleshooting. Run `dbcli skill setup` again after an upgrade.
- `dbcli --preview-themes` prints every colour theme (`none` and each chroma style) as a `theme = "..."` line, a highlighted sample query and a sample result table. It reads no config and connects to nothing. It writes colour even into a pipe, so `dbcli --preview-themes | less -R` works; `NO_COLOR` gives the plain styles.
- `dbcli --list-profiles` prints the profile names of the config file, one per line. It reads the file only, so no password is shown, and it never opens the REPL or reads stdin.

### Fixed

- `dbcli -c "select 1"` with no profile, URL, file or `--driver` now exits 2 (`no database driver`), not 3.
