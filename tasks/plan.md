# Implementation Plan: dbcli v1

Source: `SPEC.md` and the seventeen approved v1 module specs (`SPEC-config`, `-connection`, `-driver-postgres`, `-driver-mysql`, `-driver-sqlite`, `-output`, `-sqllex`, `-tui`, `-safety`, `-schema`, `-execute`, `-non-interactive`, `-repl`, `-completion`, `-highlighting`, `-meta-commands`, `-saved-queries`). Task state lives in `tasks/todo.md`; this file holds the reasoning. Nothing is built yet: no `go.mod`, no code.

## Overview

Build `dbcli` v1: one pure-Go binary that connects to PostgreSQL, MySQL/MariaDB and SQLite, runs SQL from `-c`, stdin or an interactive REPL with highlighting, schema-aware completion, backslash commands and saved queries, and refuses writes in read-only mode. The work has three stages. The foundations (config to schema, T1-T36) come first. The first slice a user can run is batch mode (`dbcli -c "select 1"`, T37-T40). The interactive layer comes last (the REPL, then four independent plug-ins, T41-T55). T56 is the release check.

## Architecture decisions (from the specs, restated where they shape the order)

- **Pure Go, `CGO_ENABLED=0`.** Every task keeps the cross-build working (`GOOS=windows`, `linux`, `darwin`). The `go` directive is `1.26.0`, the highest minimum among bubbletea and modernc sqlite. Go 1.27.4 is installed.
- **Two handles per connection.** `Conn.Session` is the pinned user session; `Conn.DB` is a pool of 3 (session, schema load, `Interrupt`). Schema reads use the pool, plus one scope read on `Session` that is bounded at 2 s.
- **Interrupt, never cancel.** Callers stop a statement with `Conn.Interrupt`. MySQL closes the connection when a statement's context is cancelled, and pgx's default handler does the same. That is why PostgreSQL is a `SessionDriver` (`pg_cancel_backend`). `execute` runs each statement under `WithCancel(WithoutCancel(parent))` and routes a cancelled parent to `Interrupt`.
- **One statement per driver call.** The read-only guard depends on it. pgx uses `QueryExecModeExec`, and `Exec` is used only for DML without `RETURNING`. MySQL keeps `MultiStatements=false`. SQLite's behaviour is a spike (T4).
- **sqllex is a hand-written lexer, stdlib only**, with no database access. `Stmt.Text` excludes the terminator. A meta line runs to the end of its line.
- **`safety` decides "destructive" from tokens, and `read_only` is one-way** across config layers. Saved-query text and every other path reach the server only through `execute`, so nothing bypasses `safety`.
- **Catalog SQL lives in `schema`**, one query per fact across all relations. `\l` is a live query, and no database list is cached.
- **`output` never imports `tui`.** `tui` owns the fancy grid string builder in `internal/output/grid.go` through the amendment, so the grid task is in the tui phase. `RenderTable` and `EscapeText` are added for `meta-commands`.
- **`repl` owns the hook interfaces** (`Completer`, `Highlighter`, `MetaHandler`) and imports none of the plug-ins. `cmd/dbcli` wires them: `Chain(saved, meta)` in the REPL, and saved, then meta, then `unknown command` in batch.
- **Control characters are mapped for display only** (`tui.ShowControls`). The buffer keeps what was typed. Only a paste turns CRLF and CR into LF.
- **The REPL uses its own editor and confirms inline.** `tui.Confirm` serves connection prompts and non-interactive on a TTY.

## Dependency graph

```
go.mod / scaffold (T1)
 ├── spikes: sqlite cancel (T4), tui (T5)          standalone, run first
 │     └── repl spikes (T41)                       after T5, before any repl code
 ├── sqllex (T24-T27)                               no dependencies; can run in parallel with anything below
 └── config (T6-T9)
       └── connection (T10-T14)
             ├── driver-sqlite (T15)
             ├── compose + certs (T16)
             │     ├── driver-postgres (T17-T18)
             │     └── driver-mysql (T19-T20)
             ├── output (T21-T23)                   needs connection types and a driver for integration
             │     └── tui (T28-T31)                needs config (theme), output (grid); gated by T5
             ├── safety (T32)                       needs config, sqllex
             └── schema (T33-T36)                   needs connection and the drivers
                   └── execute (T37-T38)            needs output, sqllex, safety, schema (invalidate)
                         └── non-interactive (T39) + cmd/dbcli batch (T40)   first runnable slice
                               └── repl (T42-T46)   needs T41, tui, execute; T42 fixes the hook types
                                     ├── completion (T47-T48)      needs sqllex context, schema
                                     ├── highlighting (T49-T50)    needs sqllex, tui
                                     ├── meta-commands (T51-T52)   needs output RenderTable, schema
                                     └── saved-queries (T53-T54)   needs config tables, sqllex
                                           └── wiring (T55) → release (T56)
```

## Slicing

The foundation modules are horizontal layers by nature, so I slice inside a module, one spec Success Criterion group at a time, and each task leaves its package tested and green. The first vertical slice a user can see is T40 (`dbcli -c "select 1" :memory:`, then the same on PostgreSQL and MySQL). From there, each phase adds something a user can try: the REPL (T46), then each plug-in, wired in one small task (T55).

## Phases

| Phase | Tasks | Purpose |
|---|---|---|
| 0 Bootstrap | T1-T3 | Module, license, CI |
| 1 De-risk | T4-T5 | Two blocking spikes, before any dependent code |
| 2 config | T6-T9 | |
| 3 connection | T10-T14 | |
| 4 drivers | T15-T20 | SQLite first (no server), then compose, PostgreSQL, MySQL |
| 5 output | T21-T23 | Table, vertical, CSV, JSON, `RenderTable`, destinations, pager |
| 6 sqllex | T24-T27 | Independent; can be done any time after T1 |
| 7 tui | T28-T31 | Gated by T5 |
| 8 safety and schema | T32-T36 | |
| 9 execute | T37-T38 | The one path to the server |
| 10 non-interactive | T39-T40 | First runnable slice |
| 11 repl | T41-T46 (with T42b) | Spikes first; gated by T41 |
| 12 plug-ins | T47-T55 (with T47b, T51b) | Four independent chains, then wiring |
| 13 release | T56 | v1 criteria end to end, README, third-party notes |

Checkpoints are in `todo.md` after T3, T5, T9, T14, T20, T23, T27, T31, T36, T38, T40, T46, T55 and T56.

## Parallelization

- **Safe in parallel sessions:**
  - the sqllex chain (T24-T27);
  - the spikes T4 and T5;
  - driver unit tasks T17 and T19 once T16 exists;
  - the four plug-in chains after T46: T47-T48, T49-T50, T51-T52 and T53-T54. T47 and T49 can start after T42, and T53 after T44.
- **Sequential:**
  - config → connection → drivers;
  - tui after T5 and T23;
  - schema after the drivers;
  - execute → non-interactive → repl;
  - T55 after all four plug-in chains.
- **Shared contracts:**
  - `connection.Driver`, `Conn` and `ValueHints` are fixed by T10 and T12. Drivers and output must not start before them.
  - The repl hook interfaces, `Session` and `MetaResult` are fixed by T42, a small task of types only. The plug-ins must not start before it, and a change to them after T47 starts goes to every plug-in spec first.

## Risks and mitigations

| Risk | Impact | Mitigation |
|---|---|---|
| modernc SQLite breaks the connection when a query is cancelled (spike unanswered) | High | T4 runs first. If it fails, stop and bring the options to the user, as the spec says. |
| modernc runs every statement in `a; b` in one `Exec` | High (the guard's premise) | T4 records it. If true, `execute` must split or reject; reopen `SPEC-safety.md` before T32 if needed. |
| tui and the REPL editor on Windows conhost and Windows Terminal | High (Windows is in the CI matrix) | T5 and T41 are hands-on checks I cannot do from Linux. They need the user or a Windows machine. No tui or repl code starts until they pass. |
| The own editor is about 400 lines and the largest UI risk | High | T41 spike 1 proves it in a throwaway program first; T42b is model-tested with no terminal. |
| Lost-connection errors differ by driver | Medium | T38 runs `execute` spike 2 and fixes the driver wrapper if `errors.Is(err, driver.ErrBadConn)` fails. |
| Completion misses 10 ms on a cold 5,000-table index | Medium | T48 benchmarks it; the spec's fallback is a background build with keywords until ready. |
| lipgloss v2 does not render a stable prefix and suffix for a style | Medium | T49 runs highlighting spike 1 before any highlighter code. |
| Dependency versions and Go minimums are reported, not verified | Medium | Each task that adds a dependency pins it with `go get`, reads the module's `go.mod`, and records the result in the spec. |
| Integration tests are slow or need Docker (10M-row tests, 4 MySQL/MariaDB servers) | Medium | Behind `-tags integration`, Linux only; unit tests never need a server. |
| SSH tunnel tests need an in-process SSH server (known_hosts, agent, encrypted keys) | Medium | T14 is its own task and is the largest in phase 3. |
| `go-sql-driver/mysql` is MPL-2.0 | Low | T19 adds the third-party license note; T56 completes it. |
| Specs drift while implementing | Medium | When a task finds a spec wrong, update the spec first, then the code, and ask before changing an approved decision. |

## Open questions (need the user)

1. **LICENSE holder.** The MIT copyright holder name (T2 is blocked on it, and T56 depends on T2).
2. **CI system.** T3 assumes GitHub Actions. Is there a remote, and is that the one?
3. **Windows access for T5 and T41.** Windows conhost and Windows Terminal checks are interactive. Can the user run the spike programs there, or is there a Windows CI runner with a console?

Answered earlier: the prompter (`cmd/dbcli` passes `tui.Prompter`), dependency approval (pgx, go-sql-driver/mysql, modernc sqlite), the tui interpretations, the 85% coverage targets, and every open question of the seventeen module specs (recommended options, recorded in each spec).

## Not planned (later than v1)

- **Driver modules:** the v2 drivers (`driver-mssql`, `driver-oracle`, `driver-clickhouse`, `driver-duckdb`).
- **Meta-commands:** `\dv`, `\di`, `\df`, `\dn`, `\du` and `\password`, and `\o` append or pipe (`SPEC-meta-commands.md`).
- **Completion:** `\c <db>` (no cached database list), and CTE, derived-table, function and type completion (`SPEC-completion.md`).
- **REPL:** automatic reconnect (`SPEC-repl.md`).
