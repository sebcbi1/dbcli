# Spec: dbcli

One cross-platform, single-binary CLI for many databases, in the style of pgcli / mycli / litecli (https://www.dbcli.com/): smart REPL with autocompletion and highlighting, plus non-interactive mode.

This file holds the approved **capability map** and the **project-wide** spec. Each module gets its own `SPEC-<module-id>.md` (listed below), written and approved in build order.

## Objective

- **What:** `dbcli` connects to PostgreSQL, MySQL/MariaDB, SQLite (v1) and more databases (v2) from one tool, one config file, one set of commands.
- **Users:** developers and ops who live in a terminal and use pgcli/mycli/litecli today.
- **Success:** replacing pgcli, mycli and litecli for daily use, on Linux and macOS (Windows and FreeBSD are built and tested in CI; users report problems on them after v1), with no runtime dependencies (default build is pure Go, `CGO_ENABLED=0`).

## Capability Map

| Module id | Responsibility | Depends on | Release |
|---|---|---|---|
| config | One TOML file, named profiles, boundary settings; precedence flags > env > file | — | v1 |
| connection | Driver registry, DSN building, connect/ping, TLS, SSH tunnel, password resolution | config | v1 |
| driver-postgres | PostgreSQL 14+ | connection | v1 |
| driver-mysql | MySQL 8.0+ / MariaDB 10.11+ (Percona: best effort) | connection | v1 |
| driver-sqlite | SQLite (pure Go, no cgo) | connection | v1 |
| output | Fancy grid, table, CSV, JSON, vertical formats, pager, export to file | connection | v1 |
| sqllex | Statement splitting, classification, tokens for safety, completion, highlighting; no database access | — | v1 |
| execute | Run one statement: Query vs Exec, safety check, interrupt, timing, row limit, calls output | connection, output, safety, sqllex | v1 |
| safety | Read-only mode, write guard, confirm destructive statements | config, sqllex | v1 |
| schema | Tables, columns, indexes, foreign keys for completion and meta-commands | connection | v1 |
| non-interactive | `-c "query"`, stdin, exit codes | execute | v1 |
| tui | Theme (dark, light, named syntax styles), prompts, results viewer, Ctrl+C routing | config, output | v1 |
| repl | Prompt, multi-line editing, history, key bindings | execute, tui, sqllex | v1 |
| completion | Schema-aware autocompletion | schema, sqllex, repl | v1 |
| highlighting | SQL syntax highlighting | sqllex, tui | v1 |
| meta-commands | `\dt`, `\d <table>`, and the rest of the backslash set | schema, output, config, repl | v1 |
| saved-queries | Named queries and favorites | config, sqllex, output, repl | v1 |
| skill | `dbcli skill setup`: installs an Agent Skills folder (how to use dbcli non-interactively, JSON output, safety, config) for Claude Code, Codex, opencode, pi and other agents | — | v1 |
| driver-wire | CockroachDB, YugabyteDB, Redshift (untested) through driver-postgres; TiDB through driver-mysql; own names, ports and cancel paths | connection, driver-postgres, driver-mysql | v2 (built) |
| driver-mssql | SQL Server and Azure SQL (go-mssqldb) | connection | v2 (built) |
| driver-clickhouse | ClickHouse, native protocol (clickhouse-go) | connection | v2 (built) |
| driver-cassandra | Cassandra / CQL (gocql, database/sql adapter) | connection | v2 (built) |
| driver-bigquery | BigQuery (official client, database/sql adapter, Google credentials) | connection | v2 (built) |
| driver-snowflake | Snowflake (gosnowflake); untested, no local server | connection, config | v2 (built) |
| driver-vertica | Vertica (vertica-sql-go); untested, no local server | connection | v2 (built) |
| driver-oracle | Oracle through go-ora v3 (pure Go) | connection | v2 (built) |
| driver-duckdb | DuckDB; needs cgo, so it sits behind a build tag and the default binary stays pure Go | connection | v2 (not started) |

**Build order:** config → connection → (driver-postgres, driver-mysql, driver-sqlite) → output → sqllex → tui → (schema, safety) → execute → (non-interactive, repl) → (completion, highlighting, meta-commands, saved-queries, skill) → v2 drivers (driver-wire, driver-mssql, driver-clickhouse, driver-cassandra, driver-bigquery, driver-snowflake, driver-vertica, driver-oracle built; driver-duckdb not started).

**Out of scope:** non-SQL stores (MongoDB, Redis), migrations, a TUI/GUI, a plugin system, importing existing pgcli/mycli/litecli config files.

### Module specs

| Module id | Spec file | Status |
|---|---|---|
| config | `SPEC-config.md` | approved (amended for `SPEC-safety.md`: `read_only` is one-way; `Settings.ConfirmDestructive`; later `ReadTable`/`WriteTable`, `prompt`, `row_limit` interactive only) |
| connection | `SPEC-connection.md` | approved |
| driver-postgres | `SPEC-driver-postgres.md` | approved (amended for `SPEC-sqllex.md` spike 1: `QueryExecModeExec` only) |
| driver-mysql | `SPEC-driver-mysql.md` | approved (amended `SPEC-connection.md`: `SessionDriver`, `Conn.Interrupt`) |
| driver-sqlite | `SPEC-driver-sqlite.md` | approved (amended `SPEC-config.md`, `SPEC-connection.md`); the cancel spike blocks implementation |
| output | `SPEC-output.md` | approved (amended `SPEC-connection.md`: `ValueHints`; `SPEC-config.md`: `null_string`, `auto_expand`; later `Table`, `RenderTable`, `EscapeText`, JSON escapes DEL and C1) |
| tui | `SPEC-tui.md` | approved; the spikes block implementation (later amended: the REPL uses its own editor, `tui.Confirm` only for non-interactive on a TTY, `ShowControls`, `none` theme keeps bold and underline) |
| sqllex | `SPEC-sqllex.md` | approved (later amended for completion, highlighting and saved-queries: `\` token, `$digits` and dollar-quote tokens, `IsKeyword`, `Context` prefix fields; own-lexer tokenizer; spike 1 sets `SPEC-driver-postgres.md`'s query mode to `QueryExecModeExec`) |
| safety | `SPEC-safety.md` | approved (drops `connection` from its dependencies; token-based destructive check amends `SPEC-sqllex.md`; one-way `read_only` amends `SPEC-config.md`; later: the REPL confirms inline y/N, `tui.Confirm` serves non-interactive) |
| schema | `SPEC-schema.md` | approved (amends `SPEC-connection.md`: `MaxOpenConns(3)`; one scope read on `Session` when a load starts; later `NewSnapshot`) |
| execute | `SPEC-execute.md` | approved (amends `SPEC-sqllex.md`: `Stmt.Text` excludes the terminator, spike 1 wording; `SPEC-driver-postgres.md`, `SPEC-connection.md`, `SPEC-driver-mysql.md`: PostgreSQL is a `SessionDriver`) |
| non-interactive | `SPEC-non-interactive.md` | approved (open questions answered with the recommended options) |
| repl | `SPEC-repl.md` | approved (open questions answered with the recommended options) |
| completion | `SPEC-completion.md` | approved (open questions answered with the recommended options) |
| highlighting | `SPEC-highlighting.md` | approved (open questions answered with the recommended options) |
| meta-commands | `SPEC-meta-commands.md` | approved 2026-12-09; amended 2026-12-10 for the pgcli `\dX` and `\dX+` family and `\d+ <name>` (awaiting approval of the amendment) |
| saved-queries | `SPEC-saved-queries.md` | approved (open questions answered with the recommended options) |
| skill | `SPEC-skill.md` | approved (2026-12-09) |
| driver-wire | `SPEC-driver-wire.md` | written after the code (2026-12-10); approved in conversation |
| driver-mssql | `SPEC-driver-mssql.md` | written after the code (2026-12-10); approved in conversation |
| driver-clickhouse | `SPEC-driver-clickhouse.md` | written after the code (2026-12-10); approved in conversation |
| driver-cassandra | `SPEC-driver-cassandra.md` | written after the code (2026-12-10); approved in conversation |
| driver-bigquery | `SPEC-driver-bigquery.md` | written after the code (2026-12-10); approved in conversation |
| driver-snowflake | `SPEC-driver-snowflake.md` | written after the code (2026-12-10); approved in conversation (keys `account`, `warehouse`, `role`) |
| driver-vertica | `SPEC-driver-vertica.md` | written after the code (2026-12-10); approved in conversation as untested |
| driver-oracle | `SPEC-driver-oracle.md` | approved 2026-12-10 (go-ora v3, Oracle Free test image); built (tasks Phase 15), spike results in the spec |
| driver-duckdb | `SPEC-<module-id>.md` | not written |

The v2 drivers amend `SPEC-config.md`, `SPEC-connection.md`, `SPEC-schema.md`, `SPEC-sqllex.md`, `SPEC-output.md` and `SPEC-meta-commands.md` (each has an "Amended for v2" line).

## Tech Stack

- Go (latest stable; pinned in `go.mod`), `database/sql` as the common interface.
- Pure-Go drivers wherever one exists: pgx (PostgreSQL), go-sql-driver/mysql, modernc.org/sqlite (v1); go-mssqldb, clickhouse-go, gocql, cloud.google.com/go/bigquery, gosnowflake, vertica-sql-go, go-ora v3 (v2). Candidate still to verify: go-duckdb (cgo).
- Flag parsing: stdlib `flag` unless a module spec shows it is not enough.
- TOML parser and line-editor library: chosen in `SPEC-config.md` and `SPEC-repl.md` after checking maintenance status and Windows support.
- Every dependency beyond the above is an "ask first".

## Commands

```
Build:        go build -o bin/dbcli ./cmd/dbcli
Test:         go test ./...
Test (CI):    go test -race -cover ./...
Integration:  go test -tags integration ./...      # needs: docker compose -f testdata/compose.yml up -d
Integration v2: go test -tags integration,v2 ./internal/driver/{mssql,clickhouse,cassandra,bigquery}/ && go test -tags integration,v2 -run 'TestV2|TestWire|TestTiDB' ./internal/meta/ ./internal/driver/postgres/ ./internal/driver/mysql/   # needs: docker compose -f testdata/compose-v2.yml up -d
Vet:          go vet ./...
Format check: gofmt -l .
Cross-build:  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o bin/dbcli.exe ./cmd/dbcli
DuckDB build: CGO_ENABLED=1 go build -tags duckdb -o bin/dbcli ./cmd/dbcli
Run:          go run ./cmd/dbcli [flags] [profile|dsn]
```

## Project Structure

```
cmd/dbcli/          → main package, flag parsing, wiring
internal/config/    → TOML loading, profiles, precedence
internal/connection/→ driver registry, DSN, TLS, SSH tunnel
internal/driver/    → one package per database: postgres (+ cockroachdb, yugabytedb, redshift), mysql (+ tidb), sqlite, (v2) mssql, clickhouse, cassandra, bigquery, snowflake (+ sfenv), vertica, oracle
internal/output/    → result formatters, pager, export
internal/safety/    → read-only and write guards
internal/schema/    → introspection, cached schema
internal/repl/      → prompt, editor, history
internal/completion/→ completion engine
internal/highlight/ → SQL highlighting
internal/meta/      → backslash commands
internal/saved/     → named queries
testdata/           → fixtures, compose.yml for integration databases
docs/               → user documentation
SPEC.md, SPEC-<module-id>.md
```

Config location: `os.UserConfigDir()/dbcli/config.toml` (`~/.config/dbcli/config.toml` on Linux, `%AppData%\dbcli\config.toml` on Windows).

## Code Style

Standard Go: `gofmt`, small interfaces defined where they are used, errors wrapped with `%w` and never containing passwords.

```go
func (c *Config) Profile(name string) (Profile, error) {
	p, ok := c.profiles[name]
	if !ok {
		return Profile{}, fmt.Errorf("profile %q not found in %s", name, c.path)
	}
	return p, nil
}
```

Naming: package names are the module id without the hyphen prefix. Test files sit next to the code (`x_test.go`).

## Testing Strategy

- **Unit tests** (`go test ./...`): every module, table-driven, no network. Config precedence, DSN building, safety statement classification, completion contexts and output formatters are the main targets.
- **Integration tests** (`-tags integration`): each driver against a real server (PostgreSQL and MySQL via `testdata/compose.yml`; SQLite needs nothing). v2 servers (CockroachDB, YugabyteDB, TiDB, SQL Server, ClickHouse, Cassandra, the BigQuery emulator, Oracle Free) are in `testdata/compose-v2.yml` and their tests need `-tags integration,v2`; CI job `integration-v2`. Snowflake, Vertica and Redshift have no local server: unit tests only.
- **CLI tests:** run the built binary for `-c` and stdin modes and check output and exit codes.
- **CI matrix:** Linux, macOS and Windows with `go test -race` where cgo is available.
- Coverage target per module is set in that module's spec.

## Boundaries

- **Always:**
  - Run `gofmt`, `go vet` and the unit tests before calling a task done.
  - Resolve settings in the order flags > `DBCLI_*` env > config file > psql/mysql compatibility env (details in `SPEC-config.md`).
  - Validate all user input at the edges (flags, config, queries).
  - Keep the default build pure Go.
- **Ask first:**
  - Adding any dependency.
  - Changing the config file format or keys.
  - Adding a database not on the map.
  - Enabling cgo in the default build.
  - Changing CI.
- **Never:**
  - Commit credentials.
  - Print or log passwords (errors, history, debug output, process title).
  - Send a write statement when `read_only` is on.
  - Remove or skip a failing test without approval.

## Success Criteria (v1)

1. The default binary builds with `CGO_ENABLED=0` for linux, darwin, windows and freebsd, each on amd64 and arm64 (eight targets; widened from four on 2026-12-09).
2. A connection to PostgreSQL, MySQL/MariaDB and SQLite works from a named profile, from env vars, and from flags, and a test proves the precedence flags > env > file.
3. `dbcli -c "select 1"` and piped stdin print results as table, CSV or JSON; a failing query exits non-zero.
4. With `read_only = true` in the config (TOML), INSERT/UPDATE/DELETE/DDL are refused, and the check also uses the database's own read-only mechanism where one exists (e.g. SQLite `mode=ro`, PostgreSQL `default_transaction_read_only`).
5. Interactive mode offers multi-line editing, persistent history, SQL highlighting, and schema-aware completion for tables and columns that stays responsive on a cached schema. Checked by hand on Linux and macOS for v1; Windows and FreeBSD are not required for v1.
6. `\dt`, `\d <table>`, `\l`, `\c` and `\q` work on all three v1 databases.
7. A config file containing a password with permissions looser than 0600 produces a warning on Unix.

### Acceptance record (T56, 2026-12-09)

| # | Evidence | Platforms |
|---|---|---|
| 1 | Cross-build of the eight targets in CI (`ci.yml`, job `cross-build`) and in `release.yml`; passed locally on 2026-12-09, 17.5-19.1 MB per stripped binary | built for all eight; freebsd and darwin/amd64 are built, not run |
| 2 | `TestPrecedenceMatrix`, `TestProfileSelection`, `TestURLArgument`, `TestProfileURL` (config); the driver integration tests (`internal/driver/*/integration_test.go`) and `TestDrivers` (`internal/meta`) | unit: Linux, macOS, Windows in CI; integration: Linux in CI |
| 3 | `TestFormats`, `TestScriptStopsAtFirstError`, `TestExitCodes`, `TestCommandWinsOverStdin` (`cmd/dbcli`, `cli` tag, the built binary) | Linux, macOS, Windows in CI |
| 4 | `TestReadOnly` (`cmd/dbcli`, `safety`), `TestReadOnlyReachesOpen` (connection), `TestReadOnlyServers` (integration: `mode=ro`, `default_transaction_read_only`, `SET SESSION TRANSACTION READ ONLY`) | unit: all three; servers: Linux |
| 5 | `internal/repl` tests (multi-line, history file, highlighting, completion), `TestHighlightSpeed`, `BenchmarkCompleteWarm`; manual session on Linux and macOS done 2026-12-10 (macOS needs the `xattr` step for the unsigned zip) | unit: all three in CI; manual: Linux and macOS |
| 6 | `meta` tests and `TestDrivers` in `internal/meta/integration_test.go` (`\dt`, `\d`, `\l`, `\c`, `\q` on PostgreSQL, MySQL/MariaDB, SQLite) | unit: all three; servers: Linux |
| 7 | `TestLoadLoosePermissionWarning`, `TestLoadURLKey` (skips the warning on Windows, as specified) | Linux, macOS in CI |

## Success Criteria (v2, drivers built so far)

1. The default binary still builds with `CGO_ENABLED=0` for the eight targets. Measured 2026-12-10 with Oracle linked: 70.1-76.4 MB stripped, all eight targets built (v1: 17.5-19.1 MB); BigQuery adds about 22 MB, Snowflake about 7 MB, Oracle (go-ora v3) 14.0 MB on linux/amd64 (61.2 to 75.2 MB), most of it its character set tables.
2. Each v2 driver with a local server connects, reports a bad password as an auth error (exit 3), and keeps the session after Ctrl+C (`integration-v2` CI job).
3. `\dt`, `\d` and `\l` work on every v2 server (`TestV2Drivers`).
4. With `read_only`, writes are refused on every v2 driver: server-side where the database has a switch (CockroachDB, YugabyteDB, ClickHouse), by the strict statement guard elsewhere.
5. No dbcli run writes into the home folder except the config template and history (the skill CLI tests).
6. Snowflake, Vertica and Redshift are listed as untested until a user checks them against a server.

## Open Questions

- TOML library and line-editor library (decided in the config and repl specs).
- Copyright holder name for the MIT `LICENSE` file.

## Decisions

- Binary name and config directory: `dbcli`.
- License: MIT.
- Config keys mimic pgcli/mycli/litecli names where they exist (e.g. `smart_completion`, `multi_line`, `pager`).
- Config format: TOML at `config.toml`, parsed with BurntSushi/toml (pending a spike).
- Named-query writes lose comments in the config file; a `config.toml.bak` copy is made first.
- Windows config path: `%AppData%\dbcli\config.toml`.
- psql/mysql environment variables (`PGHOST`, `MYSQL_PWD`, ...) are honored as a fallback for the matching driver.
- SQL tokenizer: own lexer, stdlib only (`SPEC-sqllex.md`, approved).
- Destructive statements: with no terminal they are refused unless `--yes`, which confirms them for the run and never lifts read-only. `read_only` is one-way across config layers (`SPEC-safety.md`).
- Go module path: `github.com/sebcbi1/dbcli`.
- Approved dependencies so far: BurntSushi/toml (config), `golang.org/x/crypto/ssh` and `golang.org/x/term` (connection), `github.com/jackc/pgx/v5` (driver-postgres), `github.com/go-sql-driver/mysql` (driver-mysql), `modernc.org/sqlite` (driver-sqlite), `charm.land/bubbletea/v2`, `charm.land/bubbles/v2`, `charm.land/lipgloss/v2`, and `github.com/alecthomas/chroma/v2` with `github.com/dlclark/regexp2` (tui). All MIT. `go-runewidth` is not used.
- v2 dependencies approved in conversation (2026-12-10): `github.com/microsoft/go-mssqldb` (BSD-3-Clause), `github.com/ClickHouse/clickhouse-go/v2`, `github.com/apache/cassandra-gocql-driver/v2`, `cloud.google.com/go/bigquery`, `github.com/snowflakedb/gosnowflake/v2`, `github.com/vertica/vertica-sql-go` (all Apache-2.0, with their transitive modules in `THIRD_PARTY.md`); `github.com/sijms/go-ora/v3` (MIT, no transitive modules; approved with `SPEC-driver-oracle.md`). No build tags: every driver is in the default binary. Go 1.27.5 and every dependency at its latest version.
- `repl` depends on `execute`, `tui` and `sqllex` as modules and also imports `config`, `output` and `safety` for their types.
- Connection: SSH host keys use trust on first use in interactive mode; passwords are tried first and prompted on auth failure; user statements run on a pinned session while schema work uses a separate pool.
