# Changelog

## Unreleased

- New drivers: SQL Server (`mssql`, `sqlserver://`), ClickHouse, Cassandra (CQL), BigQuery, Snowflake and Vertica; CockroachDB, YugabyteDB and Redshift through the PostgreSQL driver, TiDB through the MySQL one. Snowflake, Vertica and Redshift are not tested against a server.
- New config keys for Snowflake: `account`, `warehouse`, `role` (also `?warehouse=` and `?role=` in a URL). BigQuery takes the project as `host` and the dataset as `database`, and logs in with the Google application default credentials.
- New driver: Oracle (`oracle://user@host:1521/SERVICE`) through go-ora v3, pure Go; `database` is the service name. Tested against Oracle Free 23ai, and connect and values against 21c. Read-only is the statement guard (PL/SQL blocks count as writes); Ctrl+C stops a query and keeps the session, but a PL/SQL call returns only when the server call ends. Known limits from go-ora v3.0.1: `INTERVAL` values show as dates, and a bare `NULL` column (`SELECT NULL FROM dual`) gives no rows or an error; cast it (`CAST(NULL AS VARCHAR2(1))`).
- New meta commands on PostgreSQL, from pgcli: `\ds \df \du \dn \di \dp \dD \dE \dF \dT \dTS \db \ddp \dx`, `\dv`, `\dm`, and a `+` form of each (owner, size, description). `\d` also lists sequences, routines, domains, types, text search configurations and extensions of the search path, and `\d <name>` finds them. `\d+ <name>` prints the DDL of the object on PostgreSQL, MySQL, MariaDB and SQLite (in csv and json, one row per definition in the column `ddl`); a table or type that dbcli rebuilds from the catalog starts with a `-- built by dbcli` comment. MySQL and SQLite say `not available for driver <name>` for the listings that need a PostgreSQL catalog.
- Built with Go 1.27.5; every dependency updated.
- Stripped binaries grow from about 18 MB to 57-62 MB, most of it the BigQuery client (about 22 MB) and Snowflake (about 7 MB). Oracle adds 14 MB more (linux/amd64: 75.2 MB), most of it the library's character set tables.

## v1 (2026-12-10)

### Release notes

- Builds: Linux, macOS, Windows and FreeBSD, each for amd64 and arm64, with `CGO_ENABLED=0`. Stripped binary sizes (2026-12-09, `-trimpath -ldflags "-s -w"`): linux/amd64 18.8 MB, linux/arm64 17.8 MB, darwin/amd64 19.0 MB, darwin/arm64 18.1 MB, windows/amd64 19.1 MB, windows/arm64 17.8 MB, freebsd/amd64 18.5 MB, freebsd/arm64 17.5 MB.
- Statement splitter benchmark (`BenchmarkSplit`, 10 MB of mixed PostgreSQL statements, AMD Ryzen 7 8745H, Go 1.27): 97 ms from a reader (108 MB/s, 75 MB allocated), 91 ms from a string (115 MB/s, 53 MB allocated).
- Each target has its own `.zip` (`dbcli_<version>_<os>_<arch>.zip`) holding the executable, `LICENSE` and `THIRD_PARTY_LICENSES.txt` (the license text of every compiled-in module). `checksums.txt` lists the SHA-256 of each archive.
- Tested in CI on Linux (amd64 and arm64), macOS (arm64 and amd64) and Windows (amd64 and arm64); the database-server integration tests run on Linux only. Checked by hand on Linux and macOS. The macOS zips are not signed or notarized: Gatekeeper needs `xattr -d com.apple.quarantine dbcli` once (see README). FreeBSD and darwin/amd64 are built, not run.

### Added

- GitHub Actions: `ci.yml` runs the tests on Linux, macOS and Windows, the integration tests on Linux and the cross-build of every release target; `release.yml` builds the release archives on a `v*` tag (and publishes them), or by hand from the Actions tab (artifacts only).
- `url` in a profile takes the same text as the command-line argument (`postgres://me@host/app`, `mysql://...`, `sqlite:x.db`, a `.db` file), so a profile can be one line. Keys beside it, such as `password`, override its parts. A password inside the url triggers the `chmod 600` warning.
- `continuation_prompt` in the config file sets the prefix of the later lines of a multi-line input. `"none"` removes the `->` prefix and its padding, so text copied from the terminal is clean SQL; any other text is used as typed; the default is unchanged.
- Completion: with an item selected in the popup, typing a character that cannot be part of a word (space, comma, parenthesis, semicolon, dot, quote) accepts the item and then types the character. Letters and digits still narrow the list.
- `vi = true` in the config file edits the interactive input line with vi keys. The prompt starts in insert mode (emacs keys still work there); Esc enters normal mode with motions, `i a I A o O`, `x X D C s S`, `dd cc yy`, operators with motions, `p P`, `r`, `~`, `u` and counts. The cursor shape shows the mode.
- `dbcli skill setup` installs an Agent Skills folder for Claude Code (`~/.claude/skills/dbcli`) and for Codex, opencode, pi, Gemini CLI, Copilot, Goose and Windsurf (`~/.agents/skills/dbcli`); `--agent`, `--user`, `--project`, `--dir`, `--dry-run` and `--force` choose where. `dbcli skill show [file]` prints the embedded skill. The skill teaches an agent to use `-c`, `--format json` and `--read-only`, and has references for the command line, the config file, output formats, meta commands, SQL per database and troubleshooting. Run `dbcli skill setup` again after an upgrade.
- `dbcli --preview-themes` prints every colour theme (`none` and each chroma style) as a `theme = "..."` line, a highlighted sample query and a sample result table. It reads no config and connects to nothing. It writes colour even into a pipe, so `dbcli --preview-themes | less -R` works; `NO_COLOR` gives the plain styles.
- `dbcli --list-profiles` prints the profile names of the config file, one per line. It reads the file only, so no password is shown, and it never opens the REPL or reads stdin.

### Fixed

- Windows: quitting the pager early ("The pipe has been ended") is no longer reported as an error.
- JSON output writes an invalid UTF-8 byte as the raw replacement character U+FFFD with every supported Go version (Go 1.26 wrote the `�` escape).
- `dbcli -c "select 1"` with no profile, URL, file or `--driver` now exits 2 (`no database driver`), not 3.
