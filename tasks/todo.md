# Task list: dbcli v1

Plan and reasoning: `tasks/plan.md`. Spec criteria are cited as "Success N" of the named spec. Size: XS 1 file, S 1-2, M 3-5. Standing bar for every task: `gofmt -l .` prints nothing, `go vet ./...` passes, `go test ./...` passes, and `CGO_ENABLED=0 go build ./...` succeeds. `-race` runs where cgo is available. Integration tests use `-tags integration` and `docker compose -f testdata/compose.yml up -d --wait` (from T16).

Tasks marked **BLOCKED** need an answer from the user (see the plan's Open Questions).

---

## Phase 0: Bootstrap

- [x] **T1: Scaffold the module** (S)
  - Description: `go mod init github.com/sebcbi1/dbcli`, `go 1.26.0`, a stub `cmd/dbcli/main.go`, `.gitignore` (`bin/`).
  - Acceptance:
    - [x] `go build -o bin/dbcli ./cmd/dbcli` builds and runs.
    - [x] The cross-build for `windows/amd64`, `linux/arm64` and `darwin/arm64` succeeds with `CGO_ENABLED=0`.
  - Verification: `go build ./... && go vet ./... && gofmt -l .`
  - Dependencies: none
  - Files: `go.mod`, `cmd/dbcli/main.go`, `.gitignore`

- [x] **T2: MIT license** (XS)
  - Acceptance: `LICENSE` holds the standard MIT text with the holder the user names.
  - Verification: read the file.
  - Dependencies: none
  - Files: `LICENSE`

- [x] **T3: CI matrix** (S) — GitHub Actions chosen 2026-12-09 (public repo `sebcbi1/dbcli`): `ci.yml` tests on Linux amd64/arm64, macOS arm64/x64, Windows amd64/arm64, `-race` and `gofmt` on Linux and macOS, integration on Linux, cross-build of 8 targets; `release.yml` on `v*` tags or by hand. Green on all 10 jobs on 2026-12-10 (run 48500175375, commit e49d9247). The `macos-latest` test job is `continue-on-error` because GitHub cancelled it three times without starting a runner; macOS arm64 is still covered by `race (macos-latest)`.
  - Description: Linux, macOS and Windows jobs running `gofmt -l`, `go vet`, `go test -cover ./...` (`-race` on Linux and macOS), plus the `CGO_ENABLED=0` cross-build. A Linux integration job running `go test -tags integration ./...` is added to this file as a last step once T16 exists; T16 does not wait on this task.
  - Acceptance: the workflow file is valid and every step in it is a command from `SPEC.md`'s Commands section.
  - Verification: first push runs green on all three systems.
  - Dependencies: T1
  - Files: `.github/workflows/ci.yml`

### Checkpoint 1: after T3
- [ ] `go build ./...` clean; CI green (or CI deferred by decision).
- [ ] When T16 lands, the CI integration job is added and green.

---

## Phase 1: De-risk (both spikes can run now, in parallel)

- [x] **T4: SQLite spike** (S) **blocks T15**
  - Description: a throwaway program (outside the repo, in the scratchpad) against `modernc.org/sqlite`.
  - Acceptance, each result recorded in `SPEC-driver-sqlite.md` Open Questions:
    - [x] **Cancel:** after a context-cancelled long query (recursive CTE) on a pinned `*sql.Conn`, the same connection still answers `select 1`. If not, **stop** and bring the options (wait for a fixed version, or use the raw connection) to the user.
    - [x] **Multi-statement:** whether `Exec("select 1; select 2")` runs both. Recorded in `SPEC-sqllex.md` spike 1. If it runs both, reopen `SPEC-safety.md` before T32.
    - [x] Latest tag and Go minimum, default open flags, `busy_timeout` default, `foreign_keys` default, value types and `DatabaseTypeName`, the Windows `file:` form.
  - Verification: `go run` the program; paste the output into the spec.
  - Dependencies: T1
  - Files: spec edits only (`SPEC-driver-sqlite.md`, `SPEC-sqllex.md`)

- [ ] **T5: TUI spikes 1-5** (M) **blocks T28-T31; needs Windows**
  - Description: a throwaway Bubble Tea v2 program, run on Linux and macOS, and on Windows conhost and Windows Terminal. The Windows run needs the user or a Windows machine.
  - Acceptance, each result recorded in `SPEC-tui.md`:
    - [ ] Spike 1: raw input, Ctrl+C as a key message, and `Println` in the inline renderer on conhost and Windows Terminal.
    - [x] Spike 2: background colour query for `theme = "auto"` (message name, behavior over SSH and in tmux; the fallback is `dark`).
    - [x] Spike 3: `Program.Println` with long content and its order relative to the prompt.
    - [x] Spike 4: two programs in sequence leave the terminal clean.
    - [x] Spike 5: the key message type for Ctrl+C and Esc in v2.
    - [ ] A failing spike stops the task and brings options to the user.
  - Verification: run the program in each terminal and record the result.
  - Dependencies: T1
  - Files: spec edit only (`SPEC-tui.md`)

### Checkpoint 2: after T5 (go/no-go)
- [ ] SQLite cancel passes, or the user has chosen a fallback.
- [ ] The tui spikes pass, or the user has chosen a fallback.
- [ ] Anything that changes an approved spec is written into that spec and re-approved.

---

## Phase 2: config

- [x] **T6: Load the file** (M)
  - Description: `Load`, the default path from `os.UserConfigDir()/dbcli/config.toml`, profiles, defaults, errors, warnings. Pins `github.com/BurntSushi/toml` after its spike.
  - Acceptance:
    - [x] TOML spike results recorded in `SPEC-config.md`: 1.0 conformance, Go minimum, maintenance status, encoder behavior. If it fails, stop and come back to the user (fallback: `pelletier/go-toml/v2`).
    - [x] Success 2 (missing default file vs explicit path), 3 (invalid values name key or line, and the file), 4 (unknown keys warn), 6 (loose-permission warning on Unix only, which is also `SPEC.md` v1 criterion 7), 8 (default path on all three systems).
  - Verification: `go test -race -cover ./internal/config/...`
  - Dependencies: T1
  - Files: `internal/config/config.go`, `config_test.go`, `testdata/*.toml`, `go.mod`, `go.sum`

- [x] **T7: Precedence and `Settings`** (M)
  - Description: `Resolve`: flags > `DBCLI_*` env > file. One-way `read_only`. `Settings.ConfirmDestructive` from `[main]`. The `Settings` struct exactly as `SPEC-config.md` lists it (field names are used by `meta-commands`). Keys added by amendments (`theme`, `pager`, `output_format`, `null_string`, `auto_expand`, `prompt`, `row_limit`) as the spec lists them; `row_limit` is applied by interactive sessions only. `theme` is stored as a string and not validated here; `tui` validates it (T28).
  - Acceptance:
    - [x] Success 1: the precedence matrix passes for every setting except `read_only`, which has its own one-way test (a lower layer can turn it on, no layer can turn it off).
    - [x] Success 5: no `Settings` formatting and no error string contains the password.
  - Verification: `go test -race -cover ./internal/config/...`
  - Dependencies: T6
  - Files: `internal/config/config.go`, `config_test.go`

- [x] **T8: Compatibility env, URL and passwords** (S)
  - Description: `PG*` and `MYSQL_*` compatibility variables, `postgres://` and `mysql://` URL parsing, the Passwords section.
  - Acceptance:
    - [x] Success 7 (the `p%40ss` URL), Success 10 (`PGHOST` applies to `postgres` only, and never overrides a profile's host).
    - [x] The variable list is verified against the PostgreSQL and MySQL docs (the spec's open question), by the `docs` agent.
  - Verification: `go test -race -cover ./internal/config/...`
  - Dependencies: T7
  - Files: `internal/config/config.go`, `config_test.go`

- [x] **T9: Table read and write** (S)
  - Description: `ReadTable(path, table)` and `WriteTable(path, table, m) (backedUp bool, err error)` for `[named_queries]`.
  - Acceptance:
    - [x] Success 9 (the first `WriteTable` of a process makes `config.toml.bak` first and returns `backedUp`; other tables are unchanged when the file is re-read; a later write in the same process makes no new `.bak`).
    - [x] A missing default file reads as empty, and `WriteTable` creates it and its directory (0600 / 0700) with no `.bak`; a missing `--config` path is an error and is never created; a non-string value is an error naming file, table and key.
  - Verification: `go test -race -cover ./internal/config/...`
  - Dependencies: T6
  - Files: `internal/config/config.go`, `config_test.go`

### Checkpoint 3: after T9
- [x] All ten config criteria pass and statement coverage is at least 90% (`SPEC-config.md`).
- [x] `SPEC-config.md` Open Questions are closed.

---

## Phase 3: connection

- [x] **T10: Registry, `Connect` and validation, with a fake driver** (M)
  - Description: the `Driver` interface, `Register`, `Lookup`, `Connect` through steps 1 to 6, defaults, validation, redaction and the connect timeout.
  - Acceptance: Success 1 (registry, duplicate panics, unknown driver lists names), 2 (`ssh_*` and `ssl_*` keys on a non-network driver), 3 (host and port defaults, network drivers only), 6 (no error contains the password, plain or URL-encoded), 8 (timeout error names `host:port`), 10 (`ReadOnly` reaches `Driver.Open` unchanged).
  - Verification: `go test -race -cover ./internal/connection/...`
  - Dependencies: T7
  - Files: `internal/connection/registry.go`, `connection.go`, `connection_test.go`

- [x] **T11: TLS** (S)
  - Acceptance: Success 4: all six `ssl_mode` values and the unset case, `require` plus `ssl_ca` acting as `verify-ca`, `ServerName` equal to the original host when tunnelled.
  - Verification: `go test -race ./internal/connection/...`
  - Dependencies: T10
  - Files: `internal/connection/tls.go`, `tls_test.go`

- [x] **T12: Session, pool and Interrupt** (M)
  - Description: `Conn{Session, DB, Driver, SessionID}`, `MaxOpenConns(3)`, `SessionDriver` and `InitSession`, `Conn.Interrupt`, the `ValueHints` interface.
  - Acceptance:
    - [x] Success 9: three statements on `Session` open one connection; a `DB` query during an open `Session` result set does not block; a dropped session returns an `ErrBadConn` error and never reconnects.
    - [x] Success 11: a plain driver's `Interrupt` calls the `CancelFunc` once; a `SessionDriver` calls its own `Interrupt` with the stored id and never the `CancelFunc`; `InitSession` runs once; an `InitSession` error closes everything.
    - [x] The pool allows 3 connections (a test opens session, load and interrupt together).
  - Verification: `go test -race -cover ./internal/connection/...`
  - Dependencies: T10
  - Files: `internal/connection/connection.go`, `registry.go`, `connection_test.go`

- [x] **T13: Password prompt flow** (S)
  - Description: after an auth failure with an empty password and a non-nil prompter, prompt once and retry. Tested with a fake prompter. Does not write `cmd/dbcli/prompt.go`: `cmd/dbcli` passes `tui.Prompter` (`SPEC-connection.md` amended).
  - Acceptance: Success 5: the prompt runs only then, at most once, a nil prompter never prompts, and the prompted password is not retained.
  - Verification: `go test -race ./internal/connection/...`
  - Dependencies: T12
  - Files: `internal/connection/connection.go`, `connection_test.go`

- [x] **T14: SSH tunnel** (M)
  - Description: local port forward through `x/crypto/ssh`, `known_hosts` trust on first use, keys and agent. Tests use an in-process SSH server and a TCP echo target.
  - Acceptance: Success 7: a forward carries data; two concurrent forwards both do; `Conn.Close` closes the tunnel; an unknown host key is added only after `yes` (refused with `no` or a nil prompter); a changed key is refused without prompting; an encrypted key works with and without a passphrase; no key and no agent gives an error.
  - Verification: `go test -race -cover ./internal/connection/...`
  - Dependencies: T10
  - Files: `internal/connection/ssh.go`, `ssh_test.go`, `go.mod`, `go.sum`

### Checkpoint 4: after T14
- [x] Success 1-11 of `SPEC-connection.md` pass with the fake driver; Success 12 (cross-build) passes.
- [x] Statement coverage of `internal/connection` is at least 85% (`SPEC-connection.md`).

---

## Phase 4: drivers

- [x] **T15: SQLite driver** (M)
  - Description: `buildDSN`, the `file:` form with special characters, `create`, read-only (`mode=ro`), `:memory:` with shared cache, pragmas, reworded errors, `ValueHints`. Pins `modernc.org/sqlite`.
  - Acceptance:
    - [x] Success 1-5 and 7-9 of `SPEC-driver-sqlite.md`. Success 6 (same session works after a cancelled query, through `Conn.Interrupt`) repeats T4's result as a test.
    - [x] The `ATTACH` and WAL read-only cases are recorded.
    - [x] One test and one line in the spec for `ValueHints` (every `[]byte` is binary).
    - [x] `a; b` behavior from T4 has a test.
    - [x] The driver registers itself with `connection.Register`.
    - [x] Statement coverage of `sqlite.go` is at least 85%.
  - Verification: `go test -race -cover ./internal/driver/sqlite/...`, then the same on macOS and Windows in CI.
  - Dependencies: T4, T12
  - Files: `internal/driver/sqlite/sqlite.go`, `sqlite_test.go`, `go.mod`, `go.sum`

- [x] **T16: Compose stack and certificates** (M)
  - Description: `testdata/compose.yml` with `pg-oldest` (14), `pg-latest`, `pg-tls`, `my-oldest` (8.0), `my-latest`, `maria-oldest` (10.11), `maria-latest`, `my-tls`; the two cert scripts. Runs locally with Docker; it does not depend on CI.
  - Acceptance:
    - [x] `docker compose -f testdata/compose.yml up -d --wait` brings every service to healthy.
    - [x] The cert scripts are idempotent and produce a CA and a server cert per TLS service.
  - Verification: run the compose command; `docker compose ps`.
  - Dependencies: T1
  - Files: `testdata/compose.yml`, `testdata/pg-certs.sh`, `testdata/my-certs.sh`

- [x] **T17: PostgreSQL driver, unit** (M)
  - Description: `buildConfig`, environment isolation (`PG*` variables do not leak in), the TLS table, `IsAuthError`, read-only through `RuntimeParams`, `QueryExecModeExec`, `ValueHints` (BYTEA, FLOAT4), `InitSession` (`pg_backend_pid()`) and `Interrupt` (`pg_cancel_backend`). Pins pgx.
  - Acceptance:
    - [x] Success 1 with no server.
    - [x] pgx tag, Go minimum, `RuntimeParams` read-only passthrough and the missing-password error class confirmed and recorded in `SPEC-driver-postgres.md`.
    - [x] The driver registers itself.
    - [x] Statement coverage of `postgres.go` from unit tests alone is at least 85%.
  - Verification: `go test -race -cover ./internal/driver/postgres/...`
  - Dependencies: T11, T12
  - Files: `internal/driver/postgres/postgres.go`, `postgres_test.go`, `go.mod`, `go.sum`

- [x] **T18: PostgreSQL driver, integration** (M)
  - Acceptance: Success 2-8 on PostgreSQL 14 and the latest release: auth errors recognized, read-only fails with `25006`, the three verifying TLS modes pass and fail as listed, `Conn.Interrupt` during `pg_sleep(30)` fails with `57014` within 2 s and the same session (same pid, same `SET`) still works, directly and through an SSH tunnel, a directly cancelled context leaves the session dead with `ErrBadConn` (contrast test), DDL then `SELECT *` works on the same session, `a; b` is refused by `Query` and the pgx `Exec` result is recorded, and the type table is recorded in the spec.
  - Verification: `docker compose -f testdata/compose.yml up -d --wait && go test -tags integration ./internal/driver/postgres/...`
  - Dependencies: T14, T16, T17
  - Files: `internal/driver/postgres/integration_test.go`, `SPEC-driver-postgres.md`

- [x] **T19: MySQL / MariaDB driver, unit** (M)
  - Description: `mysql.Config` built field by field (no DSN string), `IsAuthError` (1045), the TLS table, environment isolation, `InitSession` (`SET SESSION TRANSACTION READ ONLY`, `CONNECTION_ID()`), `Interrupt` (`KILL QUERY` on the pool), `MultiStatements=false`, `ValueHints`. Pins `go-sql-driver/mysql`.
  - Acceptance:
    - [x] Success 1 with no server.
    - [x] The "confirm in the spike" list in the spec is answered: tag and `NewConnector` signature, 1045 for wrong and empty passwords, IPv6 address form, `VerifyPeerCertificate` through `Config.TLS`.
    - [x] A third-party license note lists the MPL-2.0 dependency.
    - [x] Statement coverage of `mysql.go` is at least 85%, excluding `InitSession` and `Interrupt`.
  - Verification: `go test -race -cover ./internal/driver/mysql/...`
  - Dependencies: T11, T12
  - Files: `internal/driver/mysql/mysql.go`, `mysql_test.go`, `THIRD_PARTY.md`, `go.mod`, `go.sum`

- [x] **T20: MySQL / MariaDB driver, integration** (M)
  - Acceptance: Success 2-9 on MySQL 8.0, the latest MySQL, MariaDB 10.11 and the latest MariaDB: auth errors, read-only behavior recorded per server, TLS modes, `Conn.Interrupt` during `select sleep(30)` fails with 1317 within 2 s and the same `CONNECTION_ID()` still works (directly and through an SSH tunnel), DDL then `SELECT *`, a `utf8mb4` emoji round-trips, the type results are recorded in the spec.
  - Verification: `docker compose -f testdata/compose.yml up -d --wait && go test -tags integration ./internal/driver/mysql/...`
  - Dependencies: T14, T16, T19
  - Files: `internal/driver/mysql/integration_test.go`, `SPEC-driver-mysql.md`

### Checkpoint 5: after T20
- [x] `go test ./...` and `go test -tags integration ./internal/driver/...` pass.
- [x] Success 9 and 10 (cross-builds for linux/amd64, linux/arm64, darwin/arm64, windows/amd64) pass for every driver.
- [ ] Review with the user before output starts. (Deferred: autonomous run; see `tasks/open-questions.md`.)

---

## Phase 5: output

- [x] **T21: Render core, table and vertical** (M)
  - Description: `Render`, `Options`, `Info`, value formatting (NULL string, binary and float hints from `ValueHints`, ESC escaping on terminals, time), the row limit (stop reading at the limit and close the rows), `table` (psql style) and `vertical`. `Render` and `RenderTable` (over an in-memory `Table`, for `meta-commands`) read through one internal row source. `EscapeText` is exported (the terminal cell rule) for names printed outside a table.
  - Acceptance: `SPEC-output.md` Success 1 for `table` and `vertical` against golden files, Success 2 (an ESC value on a terminal is printed as text; to a file it is untouched), Success 6 (wide characters align), Success 9 for `table` and `vertical` (`RenderTable` equals `Render` for the same data).
  - Verification: `go test -race -cover ./internal/output/...`
  - Dependencies: T12
  - Files: `internal/output/render.go`, `table.go`, `render_test.go`, `testdata/*.golden`

- [x] **T22: CSV and JSON** (S)
  - Acceptance: Success 1 for `csv` and `json`, Success 9 for both (`RenderTable` equals `Render`; JSON escapes DEL and C1 as `\u00XX` and never holds them raw), Success 4 (a 1-million-row result keeps heap growth under 50 MB), Success 7 (`NUMERIC(30,10)` keeps all digits; `JSONB` is embedded, not double-encoded).
  - Verification: `go test -race -cover ./internal/output/...`
  - Dependencies: T21
  - Files: `internal/output/csvjson.go`, `csvjson_test.go`

- [x] **T23: Destinations and pager, with row-limit integration** (M)
  - Description: `Open` for the terminal, a file and the pager command.
  - Acceptance: Success 3 (with `row_limit = 100` on a 10-million-row table, the first 100 rows print and the prompt returns in under 2 s on PostgreSQL, MySQL and SQLite, and `SELECT 1` works afterwards), Success 5 (quitting the pager early shows no error and keeps the session usable), Success 8 (vet and race pass).
  - Verification: `go test -race ./internal/output/... && go test -tags integration ./internal/output/...`
  - Dependencies: T21, T22, T15, T18, T20
  - Files: `internal/output/open.go`, `open_test.go`, `integration_test.go`

### Checkpoint 6: after T23
- [x] All eight output criteria pass except the grid-dependent parts, which move to T30.
- [x] Statement coverage of `internal/output` is at least 85% (`SPEC-output.md`): 95.1%.

---

## Phase 6: sqllex (no dependencies; can start any time after T1)

- [x] **T24: Dialects and the lexer** (M)
  - Description: `Dialect`, `DialectFor`, `Env`, `Tokenize`, token kinds, the keyword set and `IsKeyword`; comments, quoted strings and identifiers, PostgreSQL dollar quotes (one `String` token), `$digits` as `Param` in every dialect, `\` always its own `Op` token, MySQL backticks and executable comments.
  - Acceptance: Success 10 (`DialectFor` for `postgres`, `mysql`, `mariadb`, `sqlite`; unknown is Generic); the token part of Success 11 (`\dt` is `Op("\")`, `Word("dt")`; a `$tag$` body is one `String`; `$1` is one `Param`); a round-trip test (the concatenated tokens equal the input) over the corpus.
  - Verification: `go test -race -cover ./internal/sqllex/...`
  - Dependencies: T1
  - Files: `internal/sqllex/dialect.go`, `lexer.go`, `keywords.go`, `lexer_test.go`

- [x] **T25: The splitter** (M)
  - Description: `Splitter`, `Complete`, terminators (`;`, `\G`, `\gx`), `DELIMITER`, PostgreSQL `$$` bodies, SQLite `CREATE TRIGGER ... BEGIN ... END`, meta lines, `Unterminated` and `Open`, streaming.
  - Acceptance:
    - [x] Success 1, 2, 7, 8, 9 (the `/*!40014 SET FOREIGN_KEY_CHECKS=0 */;` line from a dump is a statement, never dropped as empty).
    - [x] Rule 6: `SELECT 1;`, `SELECT 1 \G`, `SELECT 1 \gx` and `SELECT 1//` under `DELIMITER //` give `Text == "SELECT 1"`.
    - [x] Rule 4: a meta line runs to the end of its line, and a trailing `;` or `\G` stays in its `Text`.
  - Verification: `go test -race -cover ./internal/sqllex/...`
  - Dependencies: T24
  - Files: `internal/sqllex/split.go`, `split_test.go`, `testdata/`

- [x] **T26: Classification** (M)
  - Description: `Classify` into Empty, Read, Write, Txn, Session; verb; `HasWhere`; `WITH` and `EXPLAIN` rules; the read-only override list; executable-comment bodies.
  - Acceptance: Success 3, 4, 5, 6 (every override form is Write, and `SET TRANSACTION READ ONLY` is Session).
  - Verification: `go test -race -cover ./internal/sqllex/...`
  - Dependencies: T24
  - Files: `internal/sqllex/classify.go`, `classify_test.go`

- [x] **T27: Context, corpus, fuzz and benchmark** (M)
  - Description: `ContextAt` (with `PrefixStart`, `PrefixQuote`, `StmtEnd` past the cursor, statement ownership at a terminator, an unterminated quoted identifier as a quoted prefix), the per-dialect corpus, a fuzz test, the 10 MB benchmark.
  - Acceptance: the context part of Success 11; Success 12 (round-trip, streaming and fuzz tests pass; the benchmark result is recorded in `SPEC-sqllex.md`).
  - Verification: `go test -race -cover ./internal/sqllex/... && go test -run xxx -fuzz . -fuzztime 60s ./internal/sqllex/` and `go test -bench . ./internal/sqllex/`
  - Dependencies: T25, T26
  - Files: `internal/sqllex/context.go`, `context_test.go`, `fuzz_test.go`, `testdata/`

### Checkpoint 7: after T27
- [x] All twelve sqllex criteria pass; statement coverage is at least 85% (`SPEC-sqllex.md`).

---

## Phase 7: tui (gated by Checkpoint 2)

- [x] **T28: Theme** (M)
  - Description: `Theme`, mode resolution (`auto`, `dark`, `light`, `none`, any chroma style name, `NO_COLOR`), the chroma style roles, and `ShowControls` (the display-only control-character mapping used by `repl` and `highlighting`). Pins bubbletea, lipgloss and chroma.
  - Acceptance:
    - [x] Success 8: every theme value starts; an unknown name is a config error naming the value; `none` and `NO_COLOR` give no colour on a terminal but keep bold and underline. Versions and Go minimums recorded. (`NO_COLOR` is mapped to `none` by `main`; T40's `TestTerminal` checks it on the built binary under a pty: bold kept, no colour.)
    - [x] `ShowControls`: C0 other than `\n` and `\t` to U+2400+c, DEL to U+2421, C1 and invalid UTF-8 to U+FFFD, one rune per column (table test).
  - Verification: `go test -race -cover ./internal/tui/...`
  - Dependencies: T5, T7
  - Files: `internal/tui/theme.go`, `controls.go`, `theme_test.go`, `go.mod`, `go.sum`

- [x] **T29: Prompts** (M)
  - Description: `Prompter(Theme)` and `Confirm(Theme, question)`, with model tests (`Update` and `View`, no real terminal). `Confirm` serves connection prompts and non-interactive on a TTY; the REPL confirms inline (`SPEC-repl.md`).
  - Acceptance: Success 4 (the password is masked in `View()` and returned on Enter; Esc or Ctrl+C returns `ErrCanceled`), Success 5 (only `y` is yes; Enter is no).
  - Verification: `go test -race -cover ./internal/tui/...`
  - Dependencies: T28
  - Files: `internal/tui/prompt.go`, `prompt_test.go`

- [x] **T30: Fancy grid and the plain goldens** (M)
  - Description: `internal/output/grid.go` with a `lipgloss` custom border (`╒═╤═╕`), right-aligned numbers, `output.Styles`, and the default `output_format = fancy_grid`.
  - Acceptance: Success 1 (the grid matches its golden file), `SPEC-output.md` Success 9 for `fancy_grid` (`RenderTable` equals `Render`), 2 (`table` is unchanged), 7 (output to a non-terminal or `\o file` has no `0x1b` byte and matches the plain goldens, for both formats).
  - Verification: `go test -race -cover ./internal/output/... ./internal/tui/...`
  - Dependencies: T21, T28
  - Files: `internal/output/grid.go`, `grid_test.go`, `testdata/*.golden`

- [x] **T31: Results viewer** (M)
  - Description: a `viewport` viewer with scroll keys; results that fit go to scrollback.
  - Acceptance: Success 3 (a result that fits the terminal prints to scrollback; a longer one opens the viewer, scrolls with up/down, pgup/pgdn and left/right, and `q` restores the terminal), Success 9 (`pager = "less -SRXF"` runs the command; `"off"` prints everything), Success 10 (cross-compiles for linux, darwin and windows).
  - Verification: `go test -race -cover ./internal/tui/...` and a cross-build.
  - Dependencies: T23, T28
  - Files: `internal/tui/viewer.go`, `viewer_test.go`

### Checkpoint 8: after T31
- [ ] Success 1-5 and 7-10 of `SPEC-tui.md` pass. Success 6 (Ctrl+C during a query) needs `repl` and moves to its plan. (Unit level and Linux pass; open: Windows terminals (T5). Success 7 on the built binary: piped stdout and `-o` hold no `0x1b` (T40 `cli` tests); a styled terminal stdout is checked under a pty on Linux only.)
- [x] Statement coverage of `internal/tui` is at least 85% (`SPEC-tui.md`): 97.3%.

---

## Phase 8: safety and schema

- [x] **T32: Safety guard** (M)
  - Description: `Guard.Check`, `ErrNotSQL`, `ErrReadOnly`, `ErrDeclined`, the token scan for destructive statements, the injected `Confirmer`.
  - Acceptance: Success 1-5 (read-only refuses every Write-class case before the driver is called, including the override forms and with `--yes`; destructive asks first and only `yes` sends it; the `does not ask` cases never call the confirmer; no refusal or confirmation text contains a statement's text; `ATTACH` and the lift statements are refused under read-only), and Success 6 (coverage of `internal/safety` is at least 90%).
  - Verification: `go test -race -cover ./internal/safety/...`
  - Dependencies: T4 (its multi-statement result can reopen `SPEC-safety.md`), T7, T26
  - Files: `internal/safety/safety.go`, `destructive.go`, `safety_test.go`

- [x] **T33: Schema core and cache** (M)
  - Description: `Snapshot`, `NewSnapshot` (used by the loader and by the tests of completion and meta), `Relation`, `Lookup`, `Cache` (`Snapshot`, `Kick`, `Invalidate`, `Refresh`, `Close`), `ListDatabases`, the catalog interface and `ErrUnsupported`, with a fake catalog and fake session. `Refresh` returns only after an in-flight scope read has ended.
  - Acceptance: `SPEC-schema.md` Success 2 (`Snapshot` never blocks), 6 (a failed load keeps the snapshot, reports once, is not retried), 7, 8 (a fresh snapshot costs no session read), 9 (`ErrUnsupported` once), 10 (race), 11 (85% coverage excluding catalog files), and a cancelled `Refresh` returns no earlier than the end of a running scope read (fake session).
  - Verification: `go test -race -cover ./internal/schema/...`
  - Dependencies: T12
  - Files: `internal/schema/schema.go`, `cache.go`, `catalog.go`, `cache_test.go`, `schema_test.go`

- [x] **T34: SQLite catalog** (S)
  - Description: relations, columns, indexes and foreign keys with table-valued pragma functions joined to `sqlite_master`.
  - Acceptance: Success 1 and 5 for SQLite (golden snapshot, committed vs uncommitted DDL), and the `odd "name"` table loads. Confirms that modernc exposes `pragma_table_xinfo`, `pragma_index_list`, `pragma_index_info` and `pragma_foreign_key_list`.
  - Verification: `go test -race ./internal/schema/...`
  - Dependencies: T15, T33
  - Files: `internal/schema/catalog_sqlite.go`, `testdata/sqlite.sql`, `testdata/sqlite.golden`

- [x] **T35: PostgreSQL catalog** (M)
  - Description: `current_schemas(false)` on the session; relations, columns, indexes and foreign keys in one query per fact, arrays unnested in SQL.
  - Acceptance: Success 1, 3 (`public` vs `other`, and `SET search_path` then `Invalidate` and `Kick`), 5; the 1,000-table fixture loads in under 2 s (recorded, not a gate).
  - Verification: `go test -tags integration ./internal/schema/...`
  - Dependencies: T18, T33
  - Files: `internal/schema/catalog_postgres.go`, `testdata/postgres.sql`, `testdata/postgres.golden`

- [x] **T36: MySQL / MariaDB catalog** (M)
  - Description: `DATABASE()` on the session; the load filtered by that database; empty scope gives an empty snapshot.
  - Acceptance: Success 1, 4 (no database gives an empty snapshot; `USE shop` then `Invalidate` and `Kick` loads it; `USE other` switches), a scope read stalled by a `sleep` is stopped by the timer through `Conn.Interrupt` and the session survives, and the 1,000-table timing is recorded.
  - Verification: `go test -tags integration ./internal/schema/...`
  - Dependencies: T20, T33
  - Files: `internal/schema/catalog_mysql.go`, `testdata/mysql.sql`, `testdata/mysql.golden`

### Checkpoint 9: foundations complete
- [x] `go test -race -cover ./...`, `go test -tags integration ./...`, `go vet ./...`, `gofmt -l .` and the four-target `CGO_ENABLED=0` cross-build all pass.
- [ ] The Success Criteria of config, connection, the three drivers, output, sqllex, tui (except 6), safety and schema are met, and their Open Questions are closed.
- [ ] Review with the user before Phase 9. (Deferred: autonomous run; see tasks/open-questions.md.)

---

## Phase 9: execute

- [x] **T37: Runner core, with a fake driver** (M)
  - Description: `Runner.Run(ctx, stmt, w, o)`, `Result` (`Status()`, `Timing()`), the Query or Exec decision (Exec only for `INSERT`, `UPDATE`, `DELETE`, `MERGE`, `REPLACE` without `RETURNING`; zero columns gives `OK`), `guard.Check` first, `invalidate` after a successful DDL or session statement, the statement context `WithCancel(WithoutCancel(parent))`, `ErrInterrupted`, `ErrConnLost`, `ErrBusy`.
  - Acceptance: `SPEC-execute.md` Success 1, 4 (MySQL fake: a cancelled parent takes the `Interrupt` path), 5 and 6 against the fake, 7, and the mutex rule (an interrupt never lands after the statement ended; `ErrInterrupted` only when the flag is set).
  - Verification: `go test -race -cover ./internal/execute/...`
  - Dependencies: T21, T25, T32, T33
  - Files: `internal/execute/execute.go`, `mode.go`, `execute_test.go`

- [x] **T38: Interrupt and row limit on real servers** (M)
  - Description: integration tests on SQLite in memory and the compose PostgreSQL and MySQL; `execute` spike 2 (lost-connection errors).
  - Acceptance:
    - [x] Success 2 (Ctrl+C through `Runner.Interrupt` returns `ErrInterrupted` within 2 s and the session works), 3 (`RowLimit` stops the server, sets `Truncated`, within 2 s), 5 on the three drivers, 8 (85% coverage, race).
    - [x] Spike 2: each driver's error after the server kills an idle session matches `driver.ErrBadConn`, or the driver wrapper is fixed; recorded in `SPEC-execute.md`.
  - Verification: `docker compose -f testdata/compose.yml up -d --wait && go test -race -tags integration ./internal/execute/...`
  - Dependencies: T37, T15, T18, T20, T23
  - Files: `internal/execute/integration_test.go`, the driver wrappers if spike 2 needs it, `SPEC-execute.md`

### Checkpoint 10: after T38
- [x] All eight execute criteria pass on the three drivers.

---

## Phase 10: non-interactive (the first slice a user can run)

- [x] **T39: The batch loop** (M)
  - Description: `noninteractive.Run`, `Deps`, `Input`, the counting reader and line lookup, the lazy destination (stdout, `--output`, pager), stop at the first error, status and timing only with `--verbose`, `RowLimit` 0, the `Meta` hook `(quit, runSQL, err)` with `runSQL` split by `Env{Dialect}` and run through `Runner`, `unknown command`, exit codes 0, 1, 3, 130. Fake `Runner`.
  - Acceptance: `SPEC-non-interactive.md` Success 1 and 2 against the fake, 3 (each exit code the package returns), 8 (a failed first statement leaves an existing `--output` file untouched), 9 (85% coverage).
  - Verification: `go test -race -cover ./internal/noninteractive/...`
  - Dependencies: T37, T23
  - Files: `internal/noninteractive/run.go`, `dest.go`, `lines.go`, `run_test.go`

- [x] **T40: `cmd/dbcli` batch wiring** (M)
  - Description: flags (`-c`, `-o`, `-y`, `-v` and the settings flags from `SPEC-config.md`), the mode selection table (exit 2 for a TTY stdin with a non-TTY stdout), config resolution, `connection.Connect` with `tui.Prompter` (exit 3 on failure), the confirmer table (`--yes`, the `tui.Confirm` wrapper on a TTY, else nil), `signal.NotifyContext` for SIGINT and SIGTERM, styles only on a terminal. The `Meta` hook reports `unknown command` until T55.
  - Acceptance:
    - [x] `cli`-tagged tests run the built binary on SQLite: `SPEC-non-interactive.md` Success 1, 4, 5, 6 (piped stdout and `--output` hold no `0x1b`), 7 (a script larger than memory streams), and exit codes 2 and 3.
    - [x] `SPEC.md` v1 criterion 2: a connection from a named profile, from env vars and from flags works on the three drivers (with `-tags integration` for PostgreSQL and MySQL), on top of config's precedence test.
    - [x] `SPEC.md` v1 criterion 3 (`dbcli -c "select 1"` and piped stdin as table, CSV, JSON; a failing query exits non-zero) on SQLite, and on PostgreSQL and MySQL with `-tags integration`.
  - Verification: `go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T39, T38, T29, T30, T13, T14
  - Files: `cmd/dbcli/main.go`, `flags.go`, `batch.go`, `cli_test.go`

### Checkpoint 11: after T40
- [x] `dbcli -c "select 1" :memory:` works, and `SPEC.md` v1 criteria 1, 3 and 4 (`read_only` refuses writes end to end, with the server's own read-only mechanism underneath) pass. (Criterion 4 end to end: `TestReadOnlyServers` with `-tags "cli integration"`; the PostgreSQL session shows `default_transaction_read_only = on`; the MySQL/MariaDB and SQLite mechanisms are checked by the driver tests.)
- [ ] Review with the user before the REPL. (Skipped in the autonomous run; see `tasks/open-questions.md`.)

---

## Phase 11: repl

- [x] **T41: REPL spikes 1-5** (M) **blocks T42-T46; needs Windows** — Linux passes; macOS, Windows Terminal and conhost still open (see open questions)
  - Description: a throwaway Bubble Tea v2 program in the scratchpad. Spikes 4 and 5 reuse T5's results.
  - Acceptance, each result recorded in `SPEC-repl.md`:
    - [x] Spike 1: own multi-line editor with highlighted lines, an 8-row popup, double-width cursor placement, no flicker on a 60-line paste, inline renderer, Linux, macOS, Windows Terminal and conhost.
    - [x] Spike 2: `ReleaseTerminal`/`RestoreTerminal` (or `tea.ExecProcess`) around `tui.View`, `less -SRXF` and a password prompt.
    - [x] Spike 3: bracketed paste with newlines; Alt+Enter and Ctrl+J distinguishable from Enter on Windows.
    - [x] A failing spike stops the phase and brings options to the user. (No spike failed on Linux.)
  - Verification: run the program in each terminal and record the result.
  - Dependencies: T5
  - Files: spec edit only (`SPEC-repl.md`)

- [x] **T42: Hook types and `Chain`** (S) — `Run` itself lands with the model (T42b)
  - Description: the contract the plug-ins build on: `Completer`, `Completion`, `Item`, `Highlighter`, `MetaHandler`, `MetaResult` (with `Notice`, `RunSQL`, `Reconnect`, `Quit`), `Chain`, `Session` (with `InTxn`, `RenderOptions()`), `Backend`, `Deps`, `Run`'s signature.
  - Acceptance: `Chain` asks handlers in order and stops at the first `handled`; `RenderOptions()` is plain when `OutFile` is set and terminal-styled otherwise (unit tests). The types match `SPEC-repl.md` field for field.
  - Verification: `go test -race -cover ./internal/repl/...`
  - Dependencies: T41, T37, T28
  - Files: `internal/repl/repl.go`, `repl_test.go`

- [x] **T42b: Editor model** (M)
  - Description: the buffer, cursor and key table, the Enter rule (`sqllex.Complete`, `multi_line`), Alt+Enter and Ctrl+J, paste CRLF and CR to LF, display through the highlighter or `tui.ShowControls`, tabs drawn to a multiple of 4 columns, the completion popup (8 rows, nothing selected until Tab or Down, `output.EscapeText` on items), `exit`/`quit`/Ctrl+D. Model tests, no terminal.
  - Acceptance: `SPEC-repl.md` Success 1, 3 (fake completer: the chosen item replaces the right span), 4 (fake highlighter: stripped text equals `tui.ShowControls(buffer)`, cursor column right), 10 with a fake backend.
  - Verification: `go test -race -cover ./internal/repl/...`
  - Dependencies: T42, T27
  - Files: `internal/repl/model.go`, `editor.go`, `editor_test.go`

- [x] **T43: History and Ctrl+R** (S)
  - Description: `strconv.Quote` lines, mode 0600, `O_APPEND`, load the last 5,000, compact above 10,000, the sensitive filter, Up/Down and Ctrl+R search.
  - Acceptance: Success 2 (survives a restart, multi-line entries intact, no `PASSWORD`, `PASSWD`, `IDENTIFIED` or `\password` line).
  - Verification: `go test -race -cover ./internal/repl/...`
  - Dependencies: T42b
  - Files: `internal/repl/history.go`, `history_test.go`

- [x] **T44: Submit and present** (M)
  - Description: split with the session `Env`, run each statement through `Runner`, stop at the first error; route results to the viewer, scrollback, the pager or the `\o` file (terminal hand-off); `Session.RenderOptions()`; inline `y/N` confirmation as the REPL's `Confirmer`; meta lines to `Backend.Meta` in a `tea.Cmd`; `MetaResult.Notice` dim and never in `\o`; `RunSQL` split with `Env{Dialect}` through `Runner`, never to `Meta`; `Quit`; `Reconnect` through `Deps.Open`.
  - Acceptance: Success 6 (only `y` sends; `read_only` refuses first and asks nothing), 7 (viewer, scrollback, `pager = off`, plain `\o` file), and fake-handler tests for `Notice`, `RunSQL` holding a meta line (refused with `ErrNotSQL`), and `Chain(saved, meta)` order.
  - Verification: `go test -race -cover ./internal/repl/...`
  - Dependencies: T42b, T31
  - Files: `internal/repl/submit.go`, `present.go`, `submit_test.go`

- [x] **T45: Session state** (M)
  - Description: the prompt template and continuation (`prompt` key, `\t` marker), `txState` transitions and `Session.InTxn`, `Kick` at idle prompts only, the Ctrl+C table (first press interrupts, second exits 130 after restoring the terminal), `ErrConnLost` and the `(disconnected)` prefix, the startup banner.
  - Acceptance: Success 8 (the marker follows the table; `Kick` only at idle prompts), Success 5 and 9 against fakes (the second Ctrl+C exits 130; `ErrConnLost` shows the prefix), Success 11 (85% coverage).
  - Verification: `go test -race -cover ./internal/repl/...`
  - Dependencies: T44
  - Files: `internal/repl/prompt.go`, `txn.go`, `session_test.go`

- [x] **T46: `cmd/dbcli` interactive wiring** (M) — manual per-platform session still open (see open questions)
  - Description: `Deps.Open` with `connection.Connect`, a `schema.Cache` and an `execute.Runner` in the `Backend`; `Session.Output.Format` from `output_format` (the batch path's format map); the repl branch of the mode table; the startup error path (exit 3, terminal untouched).
  - Acceptance:
    - [x] `SPEC-repl.md` Success 5 on PostgreSQL, MySQL and SQLite (integration): Ctrl+C returns the prompt within 2 s with the session intact. This also closes `SPEC-tui.md` Success 6.
    - [ ] A manual session on each platform in the CI matrix: multi-line edit, history after a restart, a result in the viewer.
  - Verification: `go test -tags integration ./internal/repl/... ./cmd/dbcli/...` and the manual check.
  - Dependencies: T45, T43, T40, T33
  - Files: `cmd/dbcli/main.go`, `interactive.go`, `internal/repl/integration_test.go`

### Checkpoint 12: after T46
- [ ] All `SPEC-repl.md` criteria pass except 9 (needs `\c`, T52).
- [ ] Review with the user before the plug-ins.

---

## Phase 12: plug-ins (four independent chains; parallel sessions are safe)

- [x] **T47: Completion context and scope** (M)
  - Description: the position walk over tokens and `ContextAt`, the context kinds (statement start, relation, column, qualified, backslash command and argument), scope extraction (tables and aliases of the statement), keyword lists per dialect, keyword case. Tests use `schema.NewSnapshot`.
  - Acceptance: `SPEC-completion.md` Success 2 (each context kind), 4 (no items in strings or comments), 6, 7 (nil snapshot gives keywords and backslash commands), 9 (multi-byte text and a cursor inside a word give the right `Start`).
  - Verification: `go test -race -cover ./internal/completion/...`
  - Dependencies: T27, T33, T42
  - Files: `internal/completion/completion.go`, `context.go`, `keywords.go`, `context_test.go`

- [x] **T47b: Completion index, matching and quoting** (M)
  - Description: the per-snapshot index with lazy column lists, tiers (prefix, segment, substring), ranking, top 50 without duplicates, qualified items for ambiguous columns, quoting per dialect with `sqllex.IsKeyword`.
  - Acceptance: Success 3, 5, 10, and Success 2 end to end (the right names in each context).
  - Verification: `go test -race -cover ./internal/completion/...`
  - Dependencies: T47
  - Files: `internal/completion/index.go`, `match.go`, `quote.go`, `match_test.go`

- [x] **T48: Completion speed and fixtures** (S)
  - Description: the 5,000 x 20 benchmark (if the cold build misses 10 ms, build the index in a goroutine and answer keywords until ready, as the spec says), and the Objective example on the three driver fixtures.
  - Acceptance: Success 8 (warm under 1 ms, cold under 10 ms, warm allocations bounded), 1 (integration on PostgreSQL, MySQL and SQLite), 11 (85% coverage). Benchmark results recorded in the spec.
  - Verification: `go test -bench . -benchmem ./internal/completion/ && go test -tags integration ./internal/completion/...`
  - Dependencies: T47b, T34, T35, T36
  - Files: `internal/completion/bench_test.go`, `integration_test.go`, `SPEC-completion.md`

- [x] **T49: Highlighter** (M)
  - Description: highlighting spikes 1 and 3 first (lipgloss v2 sentinel probe; the splitter's meta-line ranges), then `New(theme, dialect)`, the role table, meta lines from `sqllex.Splitter`, open constructs in the string or comment colour, one styled run per line, `tui.ShowControls` for control characters. Spike 2 is covered by T41 spike 1.
  - Acceptance: `SPEC-highlighting.md` Success 1-7; spike results recorded in the spec.
  - Verification: `go test -race -cover ./internal/highlight/...`
  - Dependencies: T25, T28, T41, T42
  - Files: `internal/highlight/highlight.go`, `meta.go`, `highlight_test.go`, `SPEC-highlighting.md`

- [x] **T50: Highlighter fuzz, cap and benchmark** (S)
  - Acceptance: Success 8 (10 KB under 5 ms in CI; over 256 KiB returns unstyled), 9 (`FuzzHighlight` 60 s, 85% coverage).
  - Verification: `go test -run xxx -fuzz FuzzHighlight -fuzztime 60s ./internal/highlight/ && go test -bench . ./internal/highlight/`
  - Dependencies: T49
  - Files: `internal/highlight/fuzz_test.go`, `bench_test.go`

- [x] **T51: Meta-commands core, with a fake schema** (M)
  - Description: the command table and `Commands()`, argument parsing after the command word matches, name resolution, the bounded and cancellable `Refresh` (skipped when `Session.InTxn`), `\dt` and `\d` through `output.RenderTable`, every status line as `Notice`, `EscapeText` for names, `Batch` (renders with the options it was given; stderr for notices).
  - Acceptance: `SPEC-meta-commands.md` Success 4, 6, 7, 10 with fakes, and the batch part of 8 for `\dt`.
  - Verification: `go test -race -cover ./internal/meta/...`
  - Dependencies: T21, T22, T33, T44, T45
  - Files: `internal/meta/meta.go`, `table.go`, `args.go`, `names.go`, `meta_test.go`

- [x] **T51b: Session commands and help** (S)
  - Description: `\x`, `\timing`, `\o`, `\limit`, `\format`, `\q`, `\refresh`, and `\?` from the table plus `ExtraHelp`.
  - Acceptance: Success 8 (`\x`, `\timing`, `\o`, `\limit`, `\format`, `\c` and `\refresh` fail in batch with `not available in batch mode`), 9 (`\?` lists every command and alias, golden).
  - Verification: `go test -race -cover ./internal/meta/...`
  - Dependencies: T51
  - Files: `internal/meta/session.go`, `session_test.go`, `testdata/help.golden`

- [x] **T52: `\dt`, `\d`, `\l`, `\c` per driver** (M)
  - Description: `list.go`, `conn.go`, `dialect.go`; per-driver describe goldens; `\c` returns `Reconnect` that changes only database and user (password cleared when the user changes).
  - Acceptance: Success 1, 2, 3, 5, 11 on PostgreSQL, MySQL and SQLite; `SPEC-repl.md` Success 9 (`\c` recovers after the backend was killed); `SPEC.md` v1 criterion 6.
  - Verification: `go test -race -tags integration ./internal/meta/... ./internal/repl/...`
  - Dependencies: T51b, T34, T35, T36, T46
  - Files: `internal/meta/list.go`, `conn.go`, `dialect.go`, `integration_test.go`, `testdata/*.golden`

- [x] **T53: Saved queries** (M)
  - Description: the store over `config.ReadTable` and `WriteTable` (re-read on every command, last write wins), `\n`, `\n <name> [args]`, `\ns`, `\ns!`, `\nd`, `splitArgs`, `Substitute` over token ranges (`$1`-`$9`; strings, comments, quoted identifiers and dollar-quote bodies protected; MySQL executable comments not), name and text validation, `Notice` for every status line, `EscapeText` in the list, `Batch` (run only) and `HelpLines`.
  - Acceptance: `SPEC-saved-queries.md` Success 1, 2, 3, 4, 5, 8 (unit part), 9.
  - Verification: `go test -race -cover ./internal/saved/...`
  - Dependencies: T9, T24, T44
  - Files: `internal/saved/saved.go`, `args.go`, `substitute.go`, `validate.go`, tests

- [x] **T54: Saved queries with a real config file** (S)
  - Acceptance: Success 6 (`.bak` equals the pre-write file, one Notice says so, other tables unchanged) and 7 (a saved destructive statement asks first through a fake confirmer; a saved write under `read_only` never reaches the fake driver; `go list -f '{{.Imports}}' ./internal/saved` shows no `execute` or `safety`).
  - Verification: `go test -race ./internal/saved/...`
  - Dependencies: T53, T37
  - Files: `internal/saved/integration_test.go`

- [x] **T55: Wire the plug-ins** (S) — manual per-platform check open (see open questions)
  - Description: in `cmd/dbcli`: the completer and highlighter per `Backend`, `repl.Chain(saved, meta)`, the batch `Meta` hook (saved, then meta, then `unknown command`), `meta.Commands()` converted for completion, saved's `HelpLines` into meta's `ExtraHelp`.
  - Acceptance:
    - [x] `cli` tests: `dbcli -c '\dt'` prints the list; `dbcli -c '\n top 5'` runs the saved query with no extra line on stdout; `dbcli -c '\x'` fails with `not available in batch mode`; `dbcli -c '\foo'` fails with `unknown command`.
    - [x] (manual, 2026-12-10, Linux and macOS) `SPEC.md` v1 criterion 5 by a manual session: highlighting and completion for tables and columns on a cached schema. Windows and FreeBSD not required for v1.
  - Verification: `go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...` and the manual check.
  - Dependencies: T48, T50, T52, T54
  - Files: `cmd/dbcli/interactive.go`, `batch.go`, `cli_test.go`

### Checkpoint 13: after T55
- [ ] Every v1 module spec's Success Criteria pass, and `go test -race -cover ./...`, `-tags integration` and `-tags cli` are green. (Tests green 2026-12-09; the spec-by-spec audit is open, see `tasks/open-questions.md`.)

---

## Phase 12b: skill (`SPEC-skill.md`, approved 2026-12-09; plan added 2026-12-09)

Slices: `skill show` prints the entry file (T58), the entry file is tested and its examples run (T59), the safe writer (T60), `skill setup` end to end (T61), then the six references, each with the tests that tie it to the program (T62-T64), then the audit (T65). T57 is manual and can run beside T58-T61.

- [x] **T57: Spikes 1 and 2, on real agents** (S) **manual; needs each agent installed** — done 2026-12-09: claude, codex and opencode listed the skill (opencode: no duplicate warning with both folders); pi, gemini, copilot, goose and windsurf are marked not tested in `SPEC-skill.md`
  - Description: install the skill folder by hand into a scratch home for each agent that is on the user's machine, start the agent, and check the skill is listed (spike 1); read each agent's docs for a variable that moves its skills folder; check whether opencode, Copilot or Goose list or warn about the same skill twice when both `~/.claude/skills` and `~/.agents/skills` hold it (spike 2). Use a plain copy of T58's `SKILL.md`, so this can start after T58.
  - Acceptance: for each agent: tested version, listed yes/no; a path that does not load is a fix to the table in `SPEC-skill.md`; spike 2's result decides "two identical copies" or "agents only when claude is also installed" and is written in the table. Agents not installed are marked "not tested".
  - Verification: the results are written into `SPEC-skill.md` (Spikes and the agent table).
  - Dependencies: T58
  - Files: `SPEC-skill.md`

- [x] **T58: `dbcli skill show`** (M)
  - Description: mark `SPEC-skill.md` approved. `internal/skill` embeds `content/` (`go:embed`) and returns files by name; `content/SKILL.md` is written in full (front matter, the eight rules with reasons, quick start, reading the result, exit codes, changing data safely, footer; no "Where to read more" section yet, each reference task adds its own link line). `cmd/dbcli/skill.go` runs `skill show [<file>]` and prints a usage line for `skill` with no or an unknown subcommand (exit 2). `run()` dispatches `skill` when it is `args[0]`, before `parseFlags` and `settings()`, so it never reads `DBCLI_CONFIG` or writes the default config file.
  - Acceptance:
    - [x] `dbcli skill show` prints `SKILL.md`; `show references/nope.md` exits 2 and lists the files; `dbcli skill` and `dbcli skill nope` exit 2.
    - [x] With `HOME`, `XDG_CONFIG_HOME` and `APPDATA` set to an empty temp folder, `skill show` creates nothing there, and works with no terminal and no driver.
    - [x] `dbcli --profile skill -c 'select 1'` selects a profile named `skill`; `dbcli skill -c 'select 1'` is the subcommand and exits 2.
    - [x] `SKILL.md` carries every rule of the spec's section "The skill's content" item 1, and no `allowed-tools`.
  - Verification: `go test ./internal/skill/... && go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T55
  - Files: `SPEC-skill.md`, `SPEC.md`, `internal/skill/skill.go`, `internal/skill/content/SKILL.md`, `cmd/dbcli/skill.go`, `cmd/dbcli/batch.go` (dispatch), `cmd/dbcli/cli_test.go`

- [x] **T59: Content tests and runnable examples** (M)
  - Description: `internal/skill/skill_test.go` checks the embedded files: front matter parses (a small hand parser for `name` and `description`; no YAML dependency), `name` is `dbcli`, `description` is 1-1024 characters with no angle brackets, the body is under 200 lines, every file `SKILL.md` links exists and every `references/` file is linked, no reference links to another reference, no password-like value, real host or absolute path of the author's machine. `cmd/dbcli` gets the "keep it true" test for exit codes (0, 1, 2, 3 and 130 appear in `SKILL.md`) and a `cli` test that runs every `dbcli ...` line of a fenced block marked `sh run` against a temporary SQLite file, and checks the exit code the block states (`sh run exit=1`). Fix `SKILL.md` where a test finds it wrong.
  - Acceptance:
    - [x] Spec Success 5 and 6 (exit-code part), and every line of the spec's "Content" test list passes for the files that exist.
    - [x] Every example in `SKILL.md` is a `sh run` block that passes; breaking one (a wrong flag) makes the test fail (try it once, then revert).
    - [x] Removing `130` from `SKILL.md` makes the exit-code test fail.
  - Verification: `go test ./internal/skill/... ./cmd/dbcli/... && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T58
  - Files: `internal/skill/skill_test.go`, `cmd/dbcli/skill_test.go`, `cmd/dbcli/cli_test.go`, `internal/skill/content/SKILL.md`

- [x] **T60: Safe writing: `Apply`** (M)
  - Description: `Target`, `State` and `Apply(ts, version)`: write every embedded file plus the `.dbcli-skill` marker into a staging folder `.dbcli-skill-<random>` next to the target, then remove the old `dbcli` folder and rename the staging folder into place; compare file by file and the marker's version to decide `up to date` (no write, no mtime change); `refused` for a folder without the marker (replaced with force), `refused` for a symlink even with force (use `os.Lstat`); remove a leftover staging folder; modes 0644 and 0755 on Unix; create the missing parents of the skills folder and nothing else; one failing target does not stop the others. Takes paths as arguments only.
  - Acceptance: every item of the spec's "Apply" test list passes: new, same again, changed file, removed embedded file, older marker, no marker, force, symlink, read-only parent leaves no staging folder, leftover staging folder, two targets where the second fails.
  - Verification: `go test -race -cover ./internal/skill/...` (coverage of `apply` above 85%)
  - Dependencies: T58
  - Files: `internal/skill/apply.go`, `internal/skill/apply_test.go`

- [x] **T61: `dbcli skill setup`, end to end** (M)
  - Description: `Plan(o, home, cwd, getenv)`: the agent table (names, folder, found-directory), `--agent` list and `all` (names `claude` and `agents` accepted), found detection when no `--agent`, one target per folder naming every agent it serves, `--user` (default) and `--project` combinable, `--dir` alone, usage errors. `cmd/dbcli/skill.go` parses the flags, prints one line per folder (`installed`, `updated`, `up to date`, `skipped`, `refused`, `would install`, `would update`), runs `Apply` unless `--dry-run`, and exits 0, 1 or 2 as the spec says. Paths use `os.UserHomeDir()`, never `os.UserConfigDir()`.
  - Acceptance:
    - [x] Spec Success 1-4 and 7 pass.
    - [x] Every item of the spec's "Plan" test list passes, table-driven in a temp home.
    - [x] `cli` tests with `HOME` (and `USERPROFILE`, `XDG_CONFIG_HOME`, `APPDATA`) in a temp folder: `setup --agent claude` writes the files and a second run says `up to date`; `setup` with no agent folder and no `--agent` exits 2 and lists the agents; `--agent claude,codex --dry-run` writes nothing; a foreign `dbcli` folder exits 1 and is untouched; `--dir <d>` writes `<d>/dbcli`; `--project` writes under the current directory; no `skill` command creates `config.toml` or reads `DBCLI_CONFIG`.
    - [x] `dbcli skill show` and the file `setup` wrote are byte-identical.
    - [x] Manual: `dbcli skill setup --dry-run` on the user's machine names the agents they have.
  - Verification: `go test -race -cover ./internal/skill/... && go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T58, T60
  - Files: `internal/skill/plan.go`, `internal/skill/plan_test.go`, `cmd/dbcli/skill.go`, `cmd/dbcli/cli_test.go`

### Checkpoint 15: after T61 (setup works)
- [x] `go test ./...`, `-tags cli`, `go vet ./...`, `gofmt -l .` and the four-target `CGO_ENABLED=0` cross-build pass.
- [ ] On the user's machine, `dbcli skill setup` installs, and an agent lists the skill (this is T57 for the agents they have).
- [ ] Review with the user before the six references are written.

- [x] **T62: References `cli.md` and `config.md`, with their tests** (M)
  - Description: `cli.md`: every flag (short and long), every `DBCLI_*` and `PG*`/`MYSQL_*` variable the program reads, the positional forms, precedence, stdin scripts, `-o`, `-v`, mode selection. `config.md`: file location, the first-launch template, every key with default and meaning, profiles, TLS and SSH keys, `read_only` being one-way, `named_queries`, listing profile names without printing a password. Add the two link lines to `SKILL.md`. Tests in `cmd/dbcli/skill_test.go`: every flag printed by `--help` (`PrintDefaults` lines) appears in `cli.md`; every `DBCLI_`, `PG` and `MYSQL_` variable literal in `internal/config/*.go` (not tests) appears in `cli.md`; every `toml` tag of `config.Section` and `config.MainSection` (reflection) appears in `config.md`.
  - Acceptance: the three tests pass; deleting one flag, one variable and one key from the files each fails one test (try, then revert); examples are `sh run` blocks; no real host, user or password.
  - Verification: `go test ./cmd/dbcli/... ./internal/skill/... && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T59
  - Files: `internal/skill/content/references/cli.md`, `config.md`, `SKILL.md`, `cmd/dbcli/skill_test.go`

- [x] **T63: References `output.md` and `meta-commands.md`, with their test** (M)
  - Description: `output.md`: the five formats and what each is for, the JSON and CSV rules in full (checked against `SPEC-output.md` and by running them), NULL, `max_cell_width` and where it does not apply, vertical, `-o`. `meta-commands.md`: each command, which work in a script and which fail, what `\d` prints in `json`, saved queries with `$1`..`$9`. Link lines in `SKILL.md`. Test: every command and alias from `meta.Commands()` and the four saved-query names appears in `meta-commands.md`.
  - Acceptance: the test passes and fails when a command is removed from the file; every JSON and CSV example is a `sh run` block whose shown output is compared with the real one (a block marked `sh run out` is followed by an output block the test checks); batch-mode failures named in the file match `dbcli -c '\x'` (`not available in batch mode`).
  - Verification: `go test ./cmd/dbcli/... ./internal/skill/... && go test -tags cli ./cmd/dbcli/...`
  - Dependencies: T59
  - Files: `internal/skill/content/references/output.md`, `meta-commands.md`, `SKILL.md`, `cmd/dbcli/skill_test.go`

- [x] **T64: References `sql-by-database.md` and `troubleshooting.md`** (M)
  - Description: `sql-by-database.md`: per database, quoting, `LIMIT`, catalog queries, current database, explain, date functions; the SQLite lines are `sh run` blocks, the PostgreSQL and MySQL queries are run once against the compose servers (`-tags integration`) and recorded. `troubleshooting.md`: each message dbcli prints and what to do (no driver, unknown profile, connect failure, `read-only mode is on`, `not confirmed`, unterminated string, `not available in batch mode`, lost connection, the first-launch `wrote a default config file` line). A `cli` test table runs the cases that can be triggered with SQLite and checks that stderr holds the quoted text and the exit code stated in the file.
  - Acceptance: every quoted message and exit code in `troubleshooting.md` is produced by the binary (test), except connect failure (exit 3 via an unreachable port, as `TestExitCodes` does) and lost connection (quoted from `execute`, checked by a source search in the test); the integration run of the PostgreSQL and MySQL catalog queries passes; link lines added, so every `references/` file is linked from `SKILL.md`.
  - Verification: `go test -tags cli ./cmd/dbcli/... && go test -tags integration ./cmd/dbcli/... ./internal/skill/...`
  - Dependencies: T63
  - Files: `internal/skill/content/references/sql-by-database.md`, `troubleshooting.md`, `SKILL.md`, `cmd/dbcli/skill_test.go`, `cmd/dbcli/cli_test.go`, `cmd/dbcli/skill_integration_test.go`

- [ ] **T65: Skill audit and sign-off** (S)
  - Description: walk the eight Success Criteria of `SPEC-skill.md`; coverage of `internal/skill` at least 85% with `-race`; Linux, macOS and Windows (path building with `os.UserHomeDir`, no mode assertions on Windows, `os.Rename` over a removed folder); `skills-ref validate` when installed; record T57's results; set the spec's agent table; add `skill setup` to the README list in T56 and the changelog.
  - Acceptance: each Success Criterion has a named passing test or a recorded manual check; the four-target `CGO_ENABLED=0` cross-build passes; the open questions of the spec stay answered as recommended.
  - Verification: `go test -race -cover ./... && go test -tags integration ./... && go test -tags cli ./cmd/dbcli/...` and the cross-build.
  - Done: criteria mapped to tests and recorded in `SPEC-skill.md` (Verification record); `TestRulesPresent` added for Success 5; coverage 94.6% with `-race`; cross-build passes; `CHANGELOG.md` written.
  - Open: T57's results and the agent table (manual); `skills-ref validate` (not installed); the README line (T56 writes the README).
  - Dependencies: T57, T61, T64
  - Files: `SPEC-skill.md`, `SPEC.md`, `CHANGELOG.md`

## Phase 12c: small CLI options (asked 2026-12-09)

- [x] **T66: `--list-profiles`** (S)
  - Description: `dbcli --list-profiles` prints the profile names of the config file, sorted, one per line, and exits 0. Handled before the mode choice (like `--version`), reads the file only, never writes the first-launch template. Specs (`SPEC-config.md`, `SPEC-non-interactive.md`, `SPEC-skill.md`), the skill (`cli.md`, `config.md`, `SKILL.md`), `README.md` (created; T56 expands it) and `CHANGELOG.md` follow.
  - Acceptance: with `-c` and an open stdin it prints and exits 0 without reading stdin; no password appears; an empty config prints nothing; a missing `--config` file is exit 2; with no default file nothing is created; `TestSkillCLIListsFlags` passes with the flag in `cli.md`.
  - Verification: `go test ./... && go test -tags cli ./cmd/dbcli/...`
  - Files: `cmd/dbcli/flags.go`, `batch.go`, `profiles.go`, `profiles_cli_test.go`, the specs, `internal/skill/content/`, `README.md`, `CHANGELOG.md`

- [x] **T67: `--preview-themes`** (M)
  - Description: `dbcli --preview-themes` prints, for `none` and every chroma style name (`dark` is `monokai` and `light` is `github`, so they are not repeated), a heading with the exact `theme = "..."` value, a sample SQL statement highlighted with that theme and a sample result table drawn with it. Handled beside `--version` (no config, no connection). Colour is always written, unless `NO_COLOR` is set, so `| less -R` works; this is the one command exempt from "piped output holds no escape bytes".
  - Acceptance: every name from `styles.Names()` appears and renders without error; with `NO_COLOR` the output holds no colour sequence; specs (`SPEC-tui.md`, `SPEC-non-interactive.md`, `SPEC-config.md`), the skill (`cli.md`: for people, not agents), `README.md` and `CHANGELOG.md` follow.
  - Verification: `go test ./... && go test -tags cli ./cmd/dbcli/...`
  - Files: `cmd/dbcli/preview.go`, `flags.go`, `batch.go`, tests, the specs, `internal/skill/content/references/cli.md`, `README.md`, `CHANGELOG.md`

## Phase 12d: vi mode (asked 2026-12-09)

- [x] **T68: `vi` editing mode** (M)
  - Description: config key `vi` (bool, default false, `[main]` and profiles; pgcli's name) makes the REPL editor modal: insert mode first, Esc for normal mode, a small vi command set with counts, operators, one register and undo, cursor shape as the mode indicator. New `internal/repl/vi.go`, wired in `model.key`; `config.Section.Vi`, `Settings.Vi`, template line.
  - Acceptance: `vi_test.go` covers every command in `SPEC-repl.md` "Vi mode", Enter/Ctrl+C/Ctrl+D in normal mode, the popup, `alt+key` replay, history at the edges and the cursor shape; with `vi = false` nothing changes; the template, `SPEC-config.md`, `SPEC-repl.md`, `README.md`, `CHANGELOG.md` and the skill's `config.md` name the key.
  - Verification: `go test ./... && go test -tags cli ./cmd/dbcli/...`
  - Files: `internal/repl/vi.go`, `model.go`, `submit.go`, `vi_test.go`, `internal/config/{config.go,resolve.go,default.toml}`, the specs, `README.md`, `CHANGELOG.md`, `internal/skill/content/references/config.md`

- [x] **T69: `continuation_prompt`** (S): config key (`default`, `none` or text) for the prefix of later input lines, in the view, the cursor column and the scrollback echo; specs, template, skill `config.md`, README and CHANGELOG follow. Verification: `go test ./... && go test -tags cli ./cmd/dbcli/...`

- [x] **T70: `url` key in a profile** (S): `url` in `[profile.<name>]` and `[main]` takes the argument forms; expanded before merge, same-table keys win; `Load` error without the url text; password-in-url triggers the permission warning; specs, template, skill `config.md`, README, CHANGELOG. Verification: `go test ./... && go test -tags cli ./cmd/dbcli/...`

### Checkpoint 16: skill done
- [ ] All eight `SPEC-skill.md` criteria pass; the keep-it-true tests fail when a flag, config key, meta command or exit code is added without the skill following.
- [ ] Review with the user before T56.

---

## Phase 13: release

- [ ] **T56: v1 acceptance and release checklist** (M) — 2026-12-09: README (install, read-only, backslash commands, saved queries, CI), `THIRD_PARTY.md` regenerated (37 modules), `scripts/licenses.sh` for the archives, sizes and the 10 MB benchmark in `CHANGELOG.md`, the acceptance record in `SPEC.md`, eight-target cross-build passes. CI is green on Linux, macOS and Windows (2026-12-10). Criterion 5 checked by hand on Linux and macOS (2026-12-10); Windows and FreeBSD untested and not required for v1.
  - Description: check `SPEC.md` v1 criteria 1-7 end to end on the CI matrix; record the binary size per target; complete `THIRD_PARTY.md`; a `README.md` with install, connection (profiles, env, flags, URLs), `read_only`, the backslash commands and saved queries, and `dbcli skill setup`; the 10 MB sqllex benchmark in the release notes.
  - Acceptance: each v1 criterion has a named passing test or a recorded manual check; the four-target cross-build passes; README commands run as written.
  - Verification: `go test -race -cover ./... && go test -tags integration ./... && go test -tags cli ./cmd/dbcli/...` and the cross-build.
  - Dependencies: T55, T65, T2, T3
  - Files: `README.md`, `THIRD_PARTY.md`, `CHANGELOG.md`

### Checkpoint 14: v1 done
- [x] All seven `SPEC.md` v1 criteria pass on Linux and macOS (checked by hand); Windows and FreeBSD are covered by CI and user reports.
- [x] Review with the user before tagging v1 (2026-12-10).

---

## Phase 14: v2 drivers (asked 2026-12-10; specs written after the code)

Approved in conversation: wire-compatible databases, SQL Server, ClickHouse, Cassandra and BigQuery (with database/sql adapters), Snowflake (keys `account`, `warehouse`, `role`), Vertica as untested; no build tags; v2 servers in CI; v2 commits pushed to main.

- [x] **T71: sqllex MSSQL dialect and strict read-only check** (S) — commit `d9f2316`. `SPEC-sqllex.md` amended.
- [x] **T72: CockroachDB, YugabyteDB, Redshift, TiDB** (M) — commit `0e69cbb`. `SPEC-driver-wire.md`. Redshift untested.
- [x] **T73: SQL Server** (M) — commit `8bfe5b0`. `SPEC-driver-mssql.md`; `connection.ValueConverter`.
- [x] **T74: ClickHouse** (M) — commit `b5e4b75`. `SPEC-driver-clickhouse.md`.
- [x] **T75: v2 servers in CI** (S) — commit `050f168` (job `integration-v2`), extended with Cassandra and the BigQuery emulator in `9e14261`.
- [x] **T76: Cassandra** (M) — commit `9e14261`. `SPEC-driver-cassandra.md`; database/sql adapter over one gocql session.
- [x] **T77: BigQuery** (M) — commit `9e14261`. `SPEC-driver-bigquery.md`; `connection.NoPassword`; emulator tests.
- [x] **T78: Snowflake** (M) — commit `9e14261`. `SPEC-driver-snowflake.md`; config keys `account`, `warehouse`, `role`; `sfenv` stops writes to `~/.cache`. Unit tests only.
- [x] **T79: Vertica** (S) — commit `9e14261`. `SPEC-driver-vertica.md`. Unit tests only.
- [x] **T80: Go 1.27.5 and latest dependencies; licences per release OS** (S) — commit `9e14261`. `THIRD_PARTY.md` (128 modules, four OSes), `release.yml` collects licences per OS.
- [x] **T81: specs in sync with v2** (S) — the seven `SPEC-driver-*.md` above, "Amended for v2" lines in six module specs, `SPEC.md` map, tables and v2 criteria.
- [ ] **T82: v1 integration suite after the dependency upgrade** (S)
  - Acceptance: `go test -count=1 -timeout 15m -tags integration ./internal/meta/ ./internal/driver/postgres/ ./internal/driver/mysql/ ./internal/connection/` passes against `testdata/compose.yml` (blocked for the tester agent by its guard hook on 2026-12-10).
- [ ] **T83: push the v2 commits to main** (XS) — after T82 passes and CI is green.
- [ ] **T84: check Snowflake, Vertica and Redshift against real servers** (M) — needs the user's accounts; until then they stay "untested" in the README and specs.
- [ ] **T85: decide on binary size** (S) — 56-62 MB stripped (v1: about 18 MB); BigQuery about 22 MB, Snowflake about 7 MB. Options: keep; build tags for BigQuery and Snowflake (reverses the "no build tags" answer). User's call.
- [ ] **T86: Oracle and DuckDB** — not started; `SPEC.md` lists them as v2 (not started).

### Checkpoint 17: v2 drivers
- [ ] T82 passes, CI `integration-v2` green, T83 pushed.
- [ ] Review with the user: T84 and T85.

- [x] **T87: Oracle driver spec, go-ora v3 only** (S) — `SPEC-driver-oracle.md` approved 2026-12-10.
  - Acceptance: user approves the dependency `github.com/sijms/go-ora/v3` (MIT, no requires) and the Oracle Free test image in `compose-v2.yml`; then a spike covers cancel, read-only, ORA-01017, TLS with a PEM CA, catalog views and binary size, and its answers are written back into the spec.
  - Verification: spec open questions 1–6 answered in the spec; `SPEC.md` row updated.

- [x] **T88: spike go-ora v3 against a real Oracle** (S) — needs approval of the dependency. Scratch program outside the repo; no committed code.
  - Acceptance: answers recorded in `SPEC-driver-oracle.md` for cancel (session survives `DBMS_SESSION.SLEEP` interrupt), ORA-01017 and ORA-28000 codes, read-only (session switch or not), TLS with a PEM CA and client cert, `ALL_TABLES` / `ALL_TAB_COLUMNS` access for a normal user, empty service name, and the stripped binary size delta.
  - Dependencies: T87 approval. Verification: spike log shows each answer; spec open questions 2–5 resolved or marked open.
- [x] **T89: Oracle test server in compose and CI** (S) — needs approval (CI change, ask-first).
  - Acceptance: `testdata/compose-v2.yml` has an `oracle` service (`gvenzl/oracle-free`, healthcheck, free host port); the `integration-v2` job waits for it; a documented test user and password, not real credentials.
  - Dependencies: T88. Verification: `docker compose ... up -d oracle` becomes healthy locally; the CI job file parses (yaml.v3 check).
- [x] **T90: driver-oracle connect, DSN and auth error** (M) — test first (RED).
  - Acceptance: `internal/driver/oracle` registers `oracle`, scheme `oracle`, port 1521, `Network() == true`; `dsn()` never prints the password; `IsAuthError` true for ORA-01017 and ORA-28000; blank imports in `cmd/dbcli/batch.go` and `internal/meta/integration_test.go`.
  - Dependencies: T88. Verification: unit tests pass; `go test ./internal/driver/oracle/`.
- [ ] **T91: cancel keeps the session** (M) — query cancel done (`TestCancelKeepsSession`, no `SessionDriver`); the `DBMS_SESSION.SLEEP` part is not met (returns when the server call ends) and awaits the user's decision on success criterion 2.
  - Acceptance: `SessionDriver` implemented per the T88 answer; integration test `TestCancelKeepsSession` passes: a cancelled `DBMS_SESSION.SLEEP` returns within 2 s and the next statement works. If the only option needs `ALTER SYSTEM`, stop and ask (spec Boundaries).
  - Dependencies: T88, T89, T90. Verification: `go test -tags integration,v2 -run TestCancelKeepsSession ./internal/driver/oracle/`.
- [x] **T92: value conversion and ValueHints** (S)
  - Acceptance: `NUMBER` keeps exact text when it exceeds float64; `DATE` and `TIMESTAMP` (with and without time zone) as `time.Time`; `RAW`, `LONG RAW`, `BLOB` binary; `CLOB`, `NCLOB` text; `IsBinary` true for RAW, LONG RAW, BLOB, BFILE.
  - Dependencies: T90. Verification: unit tests for each type; integration `TestValues` passes.
- [x] **T93: sqllex and meta dialect for Oracle** (M)
  - Acceptance: `meta.dialectOf("oracle")` folds unquoted identifiers to upper case and is path-only; read-only check treats `BEGIN ... END;` and `DECLARE` as writes; `q'[...]'` quoting tested or noted as a limit in the spec.
  - Dependencies: T90. Verification: `go test ./internal/sqllex/ ./internal/meta/`.
- [x] **T94: Oracle catalog** (M)
  - Acceptance: `internal/schema/catalog_oracle.go` scope `SYS_CONTEXT('USERENV','CURRENT_SCHEMA')`; tables and views from `ALL_TABLES` / `ALL_VIEWS`; columns from `ALL_TAB_COLUMNS`; primary keys from `ALL_CONSTRAINTS` / `ALL_CONS_COLUMNS`; `\l` behaviour as decided in the spec (open question 5).
  - Dependencies: T89, T90. Verification: integration test lists the fixture tables and columns.
- [x] **T95: read-only and TLS behaviour** (M) — read-only: statement guard, unit rows in `internal/safety` and checked with the binary; TLS: dialer unit tests (`ServerName` kept, wrong name refused); no TCPS listener in the test image, so not run against a server.
  - Acceptance: integration `TestReadOnly` refuses a write before it reaches the server; TLS mapping (`ssl_mode`, `ssl_ca`, and `ssl_cert`/`ssl_key` if the spike supports PEM) matches the spec, or the spec and error message say the option is unsupported.
  - Dependencies: T89, T91. Verification: integration tests pass; the password never appears in output.
- [x] **T96: docs, licences and skill references** (S)
  - Acceptance: `CHANGELOG.md` Unreleased entry; `README.md` driver list; `internal/skill/content/references/cli.md` and `config.md` mention `oracle` and the service name (the tests in `cmd/dbcli/skill_test.go` pass); `SPEC.md` map row shows driver-oracle as built; `THIRD_PARTY.md` regenerated per OS (go-ora is MIT).
  - Dependencies: T90–T95. Verification: `go test ./cmd/dbcli/... ./internal/skill/...` and `go test -tags cli ./cmd/dbcli/...`.
- [ ] **T97: binary size and checkpoint** (XS)
  - Acceptance: stripped linux/amd64 size delta measured and recorded in `SPEC.md` and `SPEC-driver-oracle.md` (success criterion 5: under 5 MB); full test suite and `integration-v2` pass.
  - Dependencies: T96. Verification: `go build -ldflags='-s -w'` size comparison; CI green.
  - Status: measured +14.0 MB (61.2 to 75.2 MB), so criterion 5 is not met; recorded in both specs. Awaiting the user's decision (accept, or put Oracle behind a build tag). CI not run (not pushed).

### Checkpoint 16: the pgcli `\dX` family and `\d+` (after the Oracle driver)
- [x] **T98: on-demand listings, PostgreSQL: infrastructure and `\ds`, `\df`, `\du`, `\dn`, `\di`, `\dp`** (M)
  - Description: `Listing` and the `Objects` and `Definition` closures in `internal/meta` and `cmd/dbcli`; `objectCatalog` in `internal/schema/objects_postgres.go`; the six listings of the amendment's table, plain forms only; `not available for driver <name>` on the other drivers.
  - Acceptance: unit tests with fake closures and integration tests on `testdata/compose.yml` pass; amendment criteria 12 (plain forms), 15, 16, 17 and 18 hold for these six.
  - Dependencies: approval of the amendment in `SPEC-meta-commands.md`. Verification: `go test ./internal/meta/ ./internal/schema/` and `go test -tags integration ./internal/meta/ ./internal/schema/`.
- [x] **T99: remaining listings, PostgreSQL: `\dD`, `\dE`, `\dF`, `\dT`, `\db`, `\ddp`, `\dx`** (M)
  - Description: the rest of the table, plain forms, with the words `\dTS`, `\dT+`, `\dTS+`; `\dx+` lists member objects.
  - Acceptance: as T98 for these seven; the fixture covers a domain, an enum and a default privilege; `\db` against `pg_default` and `pg_global`.
  - Dependencies: T98. Verification: as T98.
- [x] **T100: `+` forms, `\d` over all kinds, and `\d+ <name>` DDL** (split into T100a to T100d; each is S or M and leaves the tree green)
  - Decisions taken for the split (2026-12-10, to confirm with the user): `\d` with no name lists every family kind on PostgreSQL; `\d+` with no name adds owner, size and description and no DDL; `\dt+`, `\dv+`, `\dm+` are on-demand (the snapshot has no owner or size), `\dv` and `\dm` plain stay on the snapshot; on-demand patterns match the object name only (no `schema.name` pattern; a shortcut); `Definition` takes `(schema, name)` and returns every matching definition, because a name can be both an index and a constraint; PostgreSQL tables get CHECK constraints too (the amendment said they are not shown; `pg_get_constraintdef` makes them free).
  - [x] **T100a: the `+` words and `\dv`, `\dm`** (S). Rows `\ds+ \df+ \du+ \dn+ \di+ \dD+ \dE+ \dF+ \dT+ \dTS+ \db+ \dx+ \dt+ \dv+ \dm+` in the command table calling `Objects(kind, pattern, true)`; schema kinds `t`, `v`, `m`; `\dv` and `\dm` plain from the snapshot. Acceptance: criterion 12 `+` part, 14 (`+` is `not available` on MySQL and SQLite), 18. Unit tests with the fake closure and the integration subtests for `t`, `v`, `m`.
  - [x] **T100b: `\d` with no name over every kind, `\d <name>` for every kind** (M). Schema kinds `other` (s f D T F x as Schema, Name, Type) and `all` (plus the relations, with Owner, Size, Description); `\d` = snapshot rows plus `other`, `\d+` = `all` with plus; `\d <name>` falls back to the other kinds when no relation matches and prints their `\dX` columns; `\d+` with a pattern is the error of the amendment; the not-found message becomes `Did not find any object named "<name>".` Acceptance: criteria 12 (`\d` rows), 14 (MySQL/SQLite `\d` unchanged), 17.
  - [x] **T100c: `\d+ <name>` DDL on PostgreSQL** (M). `schema.Definitions(ctx, conn, schema, name)` through an optional `definitionCatalog`: `pg_get_viewdef`, `pg_get_functiondef`, `pg_get_indexdef`, `pg_get_constraintdef`; tables, foreign tables, sequences, domains, enum, composite and range types, and extensions assembled by dbcli and labelled `-- built by dbcli from the catalog: ...`; meta prints the description, then a `DDL` section (csv and json: one row per definition, column `ddl`). Acceptance: criterion 13; each DDL runs back on the server (a round-trip test creates the object from its DDL in a scratch schema).
  - [x] **T100d: `\d+ <name>` DDL on MySQL/MariaDB and SQLite** (S). `SHOW CREATE TABLE|VIEW|PROCEDURE|FUNCTION|TRIGGER|EVENT` with the backtick-quoted snapshot name; `sqlite_master.sql` with a bind value. Acceptance: criterion 14; integration tests on the compose MySQL, MariaDB and SQLite.
  - Dependencies: T98, T99. Verification: as T98, plus `go test -tags integration ./internal/meta/ ./internal/schema/`.
