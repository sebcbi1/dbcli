# Implementation Plan: dbcli v1

Source: `SPEC.md` and the seventeen approved v1 module specs (`SPEC-config`, `-connection`, `-driver-postgres`, `-driver-mysql`, `-driver-sqlite`, `-output`, `-sqllex`, `-tui`, `-safety`, `-schema`, `-execute`, `-non-interactive`, `-repl`, `-completion`, `-highlighting`, `-meta-commands`, `-saved-queries`), and `SPEC-skill` (approved 2026-12-09, planned in Phase 12b, T57-T65). Task state lives in `tasks/todo.md`; this file holds the reasoning. Nothing is built yet: no `go.mod`, no code.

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
                                           └── wiring (T55) ──┬── skill (T58-T64, T57 manual) → T65 ──┐
                                                              └──────────────────────────────────────┴── release (T56)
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
| 12b skill | T57-T65 | `dbcli skill show` and `setup`; the embedded agent skill; needs only T55 |
| 13 release | T56 | v1 criteria end to end, README, third-party notes |

Checkpoints are in `todo.md` after T3, T5, T9, T14, T20, T23, T27, T31, T36, T38, T40, T46, T55, T61, T65 and T56.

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

## Phase 12b: skill (`SPEC-skill.md`)

**What it adds.** `dbcli skill setup` writes an embedded Agent Skills folder into `~/.claude/skills/dbcli` and `~/.agents/skills/dbcli` (or the project folders, or `--dir`); `dbcli skill show` prints it. `SPEC.md` lists `skill` as v1, so it goes before T56. It depends on nothing but `embed`, and `cmd/dbcli` calls it before `settings()`, so it can start now. T3 and T5 stay blocked on the user and do not affect it.

**Order, and why.**

1. **T58 first.** It fixes the two shared things: the `go:embed` content API that Apply, Plan and the references all use, and the dispatch rule (`skill` only as `args[0]`, before config). `skill show` is the first thing a user can run, and its cli test proves the "never touches config" criterion early, when it is cheapest to fix.
2. **T59 next.** The tests that stop the skill lying (front matter, length, links, `sh run` examples, exit codes) exist before the references, so each reference is written against a test, not reviewed afterwards. The `sh run` harness is built once here.
3. **T60 then T61.** The writer is pure file work in a temp folder and is the risky code (it deletes and renames a directory), so it gets its own task and tests. T61 adds the agent table and the flags on top and is the checkpoint: after it, `dbcli skill setup` works end to end.
4. **T62-T64, the six references,** in the order the agent needs them: flags and config, then output and meta-commands, then SQL differences and errors. Each task adds its own link line to `SKILL.md`, so the "every linked file exists, every reference is linked" test never goes red between tasks. They edit the same `SKILL.md` section, so they run one after another. T60-T61 and T62-T64 touch different files and can run in parallel sessions.
5. **T57 (manual) beside T58-T61.** It needs the user's agents. It only corrects data (the table), so no code waits for it, but T65 does.
6. **T65 closes** with the criteria audit and feeds T56.

**Decisions made while planning (small, reversible).**

- The keep-it-true test for environment variables scans the string literals `DBCLI_*`, `PG*` and `MYSQL_*` in `internal/config/*.go` (non-test), not the tables in `SPEC-config.md`. The program is the source of truth, and the test does not depend on where the spec file is. (The spec says "in the tables"; the effect is the same and stricter.)
- The flag test reads `PrintDefaults` output from `--help` (lines starting `  -name`), so `parseFlags` is not refactored. If that proves brittle, split out a `newFlagSet` in the same task.
- Front matter is parsed by hand in tests, because the spec forbids a new dependency. `// shortcut: handles only the name and a folded description; use a YAML parser if the front matter grows.`
- `sh run exit=N` marks a block the test runs; blocks that need a server are plain `sh`.
- T57's two spikes do not gate code. A wrong path in the table is a data fix.

**Risks specific to this phase.**

| Risk | Impact | Mitigation |
|---|---|---|
| An agent path in the table is wrong or an agent moved its folder (the Cursor, Goose and Windsurf paths are not confirmed from official pages) | Medium | T57 checks the agents the user has; the rest are marked "not tested" in the table; `--dir` covers a wrong path. |
| `Apply` removes then renames a folder: a crash between the two leaves no skill | Low | Staging folder next to the target, so the window is two syscalls; the next `setup` repairs it; the skill folder holds no user data. |
| Replacing a symlink or a folder someone owns | High | `Lstat` check before anything, marker check, tests for both; `--force` never follows a symlink. |
| The skill text drifts from the program | High (an agent obeys it) | T59, T62, T63 and T64 tie every flag, variable, key, command, exit code and error text to a test. |
| `sql-by-database.md` states a wrong fact about PostgreSQL or MySQL | Medium | The SQLite lines run in `cli` tests; the other two run once against the compose servers in T64. |
| Windows: `os.Rename` onto a path just removed, home from `USERPROFILE`, no Unix modes | Medium | T60 and T61 tests set `HOME` and `USERPROFILE` and assert modes only on Unix; T65 runs the matrix. |
| A skill that is too long is skipped by the agent | Medium | `SKILL.md` under 200 lines (tested); detail in references. |

**Open questions.** None block this phase. The spec's five (no picker, no stale-skill notice, no `skill remove`, no plugin marketplace, hand-written references) stand as recommended. For the user: T57 needs them to run each agent they use.

## Not planned (later than v1)

- **Driver modules:** `driver-oracle` and `driver-duckdb`. The other v2 drivers were built on 2026-12-10 (`tasks/todo.md` Phase 14).
- **Meta-commands:** `\dv`, `\di`, `\df`, `\dn`, `\du` and `\password`, and `\o` append or pipe (`SPEC-meta-commands.md`).
- **Completion:** `\c <db>` (no cached database list), and CTE, derived-table, function and type completion (`SPEC-completion.md`).
- **REPL:** automatic reconnect (`SPEC-repl.md`).

## Phase 15: driver-oracle (`SPEC-driver-oracle.md`, go-ora v3 only)

Source: `SPEC-driver-oracle.md` (draft, 2026-12-10). Tasks T88–T97 live in `tasks/todo.md`. Gates: the go-ora v3 dependency (T88) and the Oracle test image in `testdata/compose-v2.yml` and CI (T89) are ask-first under SPEC.md Boundaries; nothing in this phase starts before the user approves them.

Dependency order:

```
T88 spike (needs dependency approval, docker)
 ├── T89 compose service + CI wait (needs CI approval)
 │     └── T94 catalog (integration)
 ├── T90 driver: name, DSN, auth error, Network, unit tests
 │     ├── T91 cancel / SessionDriver (uses T88 answers)
 │     ├── T92 value conversion + ValueHints
 │     └── T93 sqllex + meta dialect (fold upper, pathOnly, read-only)
 └── T95 read-only and TLS integration (needs T89, T91)
T96 docs, THIRD_PARTY, skill refs (after all code)
T97 binary size and checkpoint (last)
```

Slices are vertical (each task ends with a passing test and one commit). Each task stages only its own files. Stop points: T88 result (spike answers may change the design; the user reviews before T90), and any ORA code or behaviour not in the spec.

Risks: the cancel path may need a server privilege (`ALTER SYSTEM`), which the spec forbids by default, so T91 stops and asks if the spike shows it is the only option. Oracle Free image is about 2 GB, so CI time grows. TLS with a PEM CA may not be supported by go-ora v3 (then T95 narrows to wallets and says so).
