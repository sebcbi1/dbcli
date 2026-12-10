# dbcli

[![CI](https://github.com/sebcbi1/dbcli/actions/workflows/ci.yml/badge.svg)](https://github.com/sebcbi1/dbcli/actions/workflows/ci.yml)

A command line client for PostgreSQL, MySQL/MariaDB and SQLite (and, since v2, SQL Server, Oracle, ClickHouse, Cassandra, BigQuery, Snowflake, Vertica, CockroachDB, YugabyteDB, Redshift and TiDB), with a terminal UI for people and a plain, scriptable mode for programs and AI agents.

## Install

Download the `.zip` for your system from [Releases](https://github.com/sebcbi1/dbcli/releases): Linux, macOS, Windows and FreeBSD, each for amd64 and arm64. Unpack it and put `dbcli` (`dbcli.exe` on Windows) on your `PATH`. `checksums.txt` holds the SHA-256 of every archive.

**macOS:** the release binaries are not signed with an Apple Developer ID and not notarized, so Gatekeeper shows "Apple could not verify 'dbcli' is free of malware". The message does not mean a malware scan found anything; Apple has simply not checked this file. To run it, check the archive against `checksums.txt` (`shasum -a 256 -c checksums.txt`), then remove the quarantine flag that the browser added once:

```sh
xattr -d com.apple.quarantine dbcli
```

Building it yourself with `go install` (below) produces a binary that Gatekeeper does not block.

With Go 1.26 or newer (no cgo needed):

```sh
go install github.com/sebcbi1/dbcli/cmd/dbcli@latest
```

or from a clone: `go build -o dbcli ./cmd/dbcli`.

## Connect

One argument names the database. It can be a profile, a URL or a SQLite file:

```sh
dbcli prod                                   # a profile from the config file
dbcli postgres://me@localhost:5432/app       # a URL (postgres, mysql, sqlserver, oracle, clickhouse, ...)
dbcli shop.db                                # a SQLite file (add --create for a new one)
dbcli --driver mysql --host 127.0.0.1 --port 3306 --user me --database app
```

Precedence, highest first: flags, the argument, `DBCLI_*` variables, the profile, `[main]`, `PG*` and `MYSQL_*`, the defaults. A missing password is asked for on a terminal. Do not put it on the command line: use a profile, `DBCLI_PASSWORD`, `PGPASSWORD` or `MYSQL_PWD`.

A profile can be one line: `url = "postgres://me@localhost/app"` takes the same forms as the argument, and keys beside it (for example `password`) override its parts.

The config file is `dbcli/config.toml` in your user config folder (`--config` or `DBCLI_CONFIG` to move it). The first run writes a commented template with every key and example profiles. `dbcli --list-profiles` prints the profile names, one per line, and nothing else from the file.

## Use

With a terminal and no `-c`, dbcli opens the interactive session: syntax highlighting, completion from the schema (Tab or Down selects an item; Enter, or a space, comma or parenthesis typed next, accepts it), a scrollable result viewer, `\` commands (`\?` lists them) and saved queries (`\ns name query`, then `\n name args`). Set `vi = true` in the config file to edit the line with vi keys: the prompt starts in insert mode and Esc enters normal mode (`h l 0 $ w b e f t`, `i a I A o O`, `x D C s`, `dd cc yy` and `d`/`c`/`y` with a motion, `p`, `u`, counts); the cursor is a bar in insert mode and a block in normal mode.

For scripts, give the SQL with `-c` or on stdin. stdout holds only data; errors go to stderr; the exit code tells the outcome (0 ok, 1 statement failed or refused, 2 usage or config, 3 connection, 130 interrupted).

```sh
dbcli shop.db --read-only --format json -c 'select id, total from orders limit 5'
dbcli prod --format csv -o orders.csv -c 'select * from orders'
dbcli prod < restore.sql
```

| Option | Meaning |
|---|---|
| `-c`, `--command` | run this SQL and exit |
| `-o`, `--output` | write results to a file (mode 0600) |
| `--format` | `fancy_grid` (default), `table`, `csv`, `json`, `vertical` |
| `--read-only` | refuse every write; one-way, `--yes` does not lift it |
| `-y`, `--yes` | confirm destructive statements for this run |
| `-v`, `--verbose` | print status and timing to stderr |
| `--config`, `--profile`, `--driver`, `-h/--host`, `-p/--port`, `-u/--user`, `-d/--database`, `--create` | connection and config |
| `--list-profiles` | print the profile names and exit |
| `--preview-themes` | show every `theme` value with a sample query and result table, and exit; pipe it to `less -R` |
| `--version` | print the version and exit |

## Read-only and destructive statements

`read_only = true` in `[main]` or a profile, `DBCLI_READ_ONLY=true` or `--read-only` refuses every write: `INSERT`, `UPDATE`, `DELETE`, DDL, and anything the classifier cannot prove is a read. It is one-way: `true` in any layer wins over every `false`, and `--yes` does not lift it. dbcli also asks the database to enforce it where it can: SQLite opens the file with `mode=ro`, PostgreSQL sets `default_transaction_read_only`, MySQL and MariaDB run `SET SESSION TRANSACTION READ ONLY`.

```toml
[profile.prod]
url = "postgres://me@localhost/app"
read_only = true
```

Destructive statements (`DROP`, `TRUNCATE`, `DELETE` or `UPDATE` without `WHERE`) ask for confirmation on a terminal. A script cannot answer, so they fail with `not confirmed` unless you pass `--yes`.

## Backslash commands

`\?` lists them in a session. The ones marked "batch" also work with `-c` and in scripts.

| Command | Does |
|---|---|
| `\dt [pattern]` | list tables (batch) |
| `\d [name\|pattern]` | list relations, or describe one or each match (batch) |
| `\l` | list databases (batch) |
| `\c [database [user]]` | reconnect, optionally to another database and user |
| `\q` | quit (batch) |
| `\x [on\|off\|auto]` | vertical output |
| `\timing [on\|off]` | print the time each statement took |
| `\o [file]` | send results to a file; no file: back to the terminal |
| `\limit [N]` | row limit for this session, 0 = unlimited |
| `\format [name]` | output format for this session |
| `\refresh` | reload the schema now |
| `\n [name [args]]` | list saved queries, or run one (running works in batch) |
| `\ns <name> <query>`, `\ns!` | save a query (`!` replaces one with the same name) |
| `\nd <name>` | delete a saved query |

End a statement with `\G` instead of `;` to show it vertically.

## Saved queries

Save a query in a session, then run it by name there or from a script. `$1` to `$9` are replaced by the arguments:

```
\ns big select * from orders where total > $1 order by total desc
\n big 100
```

```sh
dbcli shop.db --format json -c '\n big 100'
```

They are stored in the `[named_queries]` table of the config file (a `config.toml.bak` copy is made first; comments in the file are not kept).

## AI agents

`dbcli skill setup` installs an [Agent Skills](https://agentskills.io) folder so that Claude Code, Codex, opencode, pi, Gemini CLI, Copilot, Goose and Windsurf use dbcli the safe way: `-c`, `--format json`, `--read-only`, look at the schema first, leave `--yes` and passwords to you. It installs for the agents it finds on the machine (`--dry-run` shows what it would do; `--agent`, `--user`, `--project` and `--dir` choose where). Run it again after an upgrade. `dbcli skill show` prints the skill.

## Development

```sh
go test ./...                                  # unit tests
go test -tags cli ./cmd/dbcli/...              # runs the built binary (SQLite)
docker compose -f testdata/compose.yml up -d --wait && go test -tags integration ./...
```

CI (GitHub Actions) runs the unit and `cli` tests on Linux, macOS and Windows, the integration tests on Linux, and cross-builds every release target. A tag `v*` builds the release archives; the Release workflow can also be run by hand from the Actions tab to build them without publishing.

The specs are in `SPEC.md` and the `SPEC-*.md` files next to it; `CHANGELOG.md` lists what changed.
