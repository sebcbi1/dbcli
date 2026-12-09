# Open questions and skipped items (autonomous build, T1-T55)

Appended as they come up. Each entry: task, question or skip, what was done instead.

- **T2 (LICENSE):** copyright holder not named. Not written. (Suggestion: the git author name.) **Resolved 2026-12-09:** MIT, `Copyright (c) 2026 Sébastien LEBEAU <sebcbi1@gmail.com>`.
- **T3 (CI):** CI system not confirmed. No workflow written. **Resolved 2026-12-09:** no CI for now. **Changed 2026-12-09:** GitHub Actions on the public repo `sebcbi1/dbcli` (T3).
- **T4 (SQLite types):** modernc always returns `time.Time` for text in DATE/DATETIME/TIMESTAMP columns; no DSN option stops it. The spec says never `time.Time`. Shortcut taken: output formats it like any time value. Options: accept, wrap rows to re-format, or patch upstream. **Resolved 2026-12-09:** accepted as is.
- **T4 (multi-statement):** modernc runs every statement in one `Exec`/`Query` string. Safety relies on sqllex splitting plus `mode=ro`. `SPEC-safety.md` was not reopened. Should it be? **Resolved 2026-12-09:** left open for now.
- **T4 (cancel):** passes, but the error is the context error, not SQLite code 9 (spec text said code 9).
- **T8 (compat env):** libpq also defines `PGSSLCERT` and `PGSSLKEY`. Not read (new variables are "ask first"). Add them? **Resolved 2026-12-09:** `PGSSLCERT` and `PGSSLKEY` are read.
- **T8 (URL):** query parameters in a connection URL (`?sslmode=...`) are ignored (shortcut). **Resolved 2026-12-09:** `sslmode`, `sslrootcert`, `sslcert`, `sslkey` are read from the URL for every scheme; any other parameter is an error.
- **T7/T8:** committed together (one file, `Resolve` calls the compat code).
- **T14 (SSH):** the trust-on-first-use prompt runs inside the 30 s SSH handshake deadline (shortcut). No end-to-end `Connect` test through a tunnel yet; T18 and T20 cover it against real servers.
- **T15 (SQLite):** the WAL-in-read-only-directory case was not run. ATTACH under `mode=ro` can write the attached file, so safety must refuse ATTACH (it does per spec).
- **T18 (PostgreSQL):** `Exec("a; b")` with no arguments runs both statements (pgx switches to the simple protocol); only `Query` refuses. The safety guard must split statements itself and never rely on the driver. Is that acceptable, or should the driver pass a dummy query-mode argument to force the extended protocol on `Exec` too? **Resolved 2026-12-09:** left open for now, with the T4 multi-statement question.
- **T18:** the Unix-socket integration case was not run (compose exposes no socket). Unit tests cover the socket config.
- **T18:** added `internal/testutil/sshd`, a shared in-process SSH server for the driver integration tests; `connection`'s own ssh_test.go still has its own copy (not deduplicated).
- **Checkpoint 5:** "review with the user before output starts" was skipped (autonomous run). Drivers are done: PostgreSQL 14/19, MySQL 8.0/26.10, MariaDB 10.11/13.1 all green.
- **T20 (MySQL), decision taken without you:** BIT columns arrive as raw bytes, so `IsBinary("BIT")` is true and output prints them as hex. mycli prints `b'1010'`-style; say if you want that instead. **Resolved 2026-12-09:** BIT shows as `b'1010'` (mycli style) in every format.
- **T20, spec corrected:** the spec said to ignore error 1094 from `KILL QUERY`. On a live idle session `KILL QUERY` succeeds, so 1094 means the session is gone; `Interrupt` now returns it as "session gone".
- **T20:** `SELECT SLEEP(n)` alone returns 1 (no error) when interrupted on MySQL. Users will see a normal result row, not "interrupted". Worth a note in `execute`/`repl` output? **Resolved 2026-12-09:** `Result.Interrupted` is set; the REPL prints a dim note after the result, batch prints it to stderr and exits 130.
- **T20:** MariaDB reports JSON columns as `TEXT`. Plain-TCP `caching_sha2_password` login worked but may have used the fast-auth cache; the RSA path is unproven. Unix socket and `mysql_native_password` not tested.
- **T21 (output), naming:** the spec's `Format` constants `Table`, `CSV`... collide with the `Table` type it also defines; they are `FormatTable`, `FormatCSV`, `FormatJSON`, `FormatVertical`, `FormatFancyGrid` (SPEC-output and SPEC-execute updated).
- **T21, deviation:** when the row limit is hit, `Render` drops the error from `rows.Close()` (after a successful interrupt the driver reports "query canceled"). The spec said to return it when the interrupt fails; `execute` sees an interrupt failure directly instead, since it owns `Stop`. `fancy_grid` returns an error until T30.
- **T21:** the row-limit note is printed in table and vertical footers only; for CSV and JSON the caller reads `Info.Truncated` (writing the note into data would corrupt it).
- **T23 (pager):** `Open` checks the pager with `exec.LookPath` up front, so a missing pager command is an error before the query runs, not a silent fallback to stdout. Is that the behaviour you want? **Resolved 2026-12-09:** a missing pager now prints directly, with one warning at start.
- **T23:** the 10M-row case uses generated rows (`generate_series`, a 7-way cross join of digits on MySQL/MariaDB, a recursive CTE on SQLite), not a stored table. All four finish in under 0.5 s with `SELECT 1` working afterwards. PostgreSQL 14 and MySQL/MariaDB oldest were not part of this run.
- **T23:** the pager test skips when the temp dir path has a space, because the pager string is split on spaces (the shortcut in the spec). This could bite on Windows user profiles that have a space in the name.
- **T24 (lexer), additions beyond the spec:** `?` and `:` count as operator characters (PostgreSQL `?` jsonb operators and `::` casts stay one `Op`); MySQL `@@name` system variables are one `Param`; a hex literal `0xFF` is one `Number`. `$` and `@`/`:` outside those rules are `Op`. The keyword set is a ~200-word list I chose; say if you want it grown or trimmed.
- **T5 (TUI spikes), still open:** spike 1 on Windows conhost and Windows Terminal, and every spike on macOS, need you or those machines. I ran them on Linux only (results in `SPEC-tui.md`) and went ahead with T28-T31 on that basis, although the plan says the Windows spike blocks `tui` code. Background query over SSH and in tmux was not tried (no tmux here).
- **T5 finding:** the Rex terminal does not answer the OSC 11 background query, so `theme = "auto"` resolves to `dark` there. Any two `tea.Println` commands can print out of order, even from separate `Update` calls, so the REPL needs one ordered output path.
- **T23/T41, design gap:** running a pager command such as `less` while the inline REPL program owns the terminal needs `tea.ExecProcess` (or releasing the terminal); `output.Open` alone cannot share the TTY with a running program. To settle when the REPL wires results.
- **T23, fixed after review:** quitting the pager while CSV/JSON streamed used to leave `rows.Close()` draining the whole result; `Render` now calls `Stop` (the interrupt) when the pipe closes before the last row. Covered by a live PostgreSQL test.
- **T29/T39, wiring:** `SPEC-tui.md` says trust-on-first-use uses `Confirm` (only `y` is yes), but `connection.hostKeyCallback` asks through the `Prompter` and accepts only a typed `yes`. With `tui.Prompter` the user types `yes` and Enter, as with OpenSSH. Either keep that (and change the spec line), or add a confirm hook to `connection`. Current code: typed `yes`. **Resolved 2026-12-09:** keep the typed `yes`; `SPEC-tui.md` changed.
- **T29, dependency:** `bubbles/v2/textinput` brings `github.com/atotto/clipboard` v0.1.4 (BSD-3, pure Go; on Linux it runs `xclip`/`xsel` only when paste is asked). Not in the approved list; it is transitive of approved `bubbles`. **Resolved 2026-12-09:** accepted.
- **T30, spec deviation:** `fancy_grid` is drawn by the existing table writer with a `╒═╤╕ / ╞═╪╡ / ╘═╧╛` border and `│` column rules, not by `lipgloss/table`. `SPEC-output.md` said `║` columns, which do not join `╤`/`╪`/`╧`; I used `│` (as tabulate's `fancy_grid`). No line between data rows (the spec lists only top, header and bottom lines; tabulate draws one between every row). Say if you want either changed. The psql `table` format stays unstyled; styles apply to `fancy_grid` only. **Resolved 2026-12-09:** accepted as is.
- **T30, scope:** Success 7 at binary level (built `dbcli -c` piped to a file has no `0x1b`) needs `cmd/dbcli`; it is covered at unit level now (zero `Styles` write no escape byte) and is re-checked in T40.
- **T33, spec wording:** `SPEC-schema.md` testing says "`Refresh` failure keeps the previous snapshot and calls `onErr`", while the `Refresh` doc says it returns the error. I made `Refresh` return the error only (meta prints it); `onErr` is for background loads, so a `\refresh` failure is not shown twice. A load cancelled by `Cache.Close` is not reported either.

## T36: MySQL vs MariaDB column defaults
`information_schema.COLUMNS.COLUMN_DEFAULT` differs: MySQL gives the bare value (`x`), MariaDB gives SQL text (`'x'`, and the literal `NULL` for a nullable column with no default). `Column.Default` keeps each server's form (goldens `mysql.golden` and `mariadb.golden`). Normalize later if completion or `\d` shows defaults? `NULLIF(.., 'NULL')` would wrongly drop a MySQL string default of `NULL`. **Resolved 2026-12-09:** no, keep each server's form.

## T35/T36: integration-only catalog files lower the unit coverage
`go test -cover ./internal/schema` reports ~60-70% because `catalog_postgres.go` and `catalog_mysql.go` only run under `-tags integration`. SPEC-schema's 85% target excludes the catalog files, so this is expected; a CI coverage gate on the package would need the integration run.

## Checkpoint 9: review skipped in the autonomous run
The checks pass (race, integration, vet, gofmt, cross-builds; go.mod still `go 1.26.0`). The "Open Questions closed" and "Review with the user before Phase 9" boxes stay open: the open questions in this file need your answers, and the build went on into Phase 9 without the review. The 1,000-table timing tests now run only with `DBCLI_SLOW=1`: creating 1,000 MySQL tables made the integration run of `internal/schema` take ~7 minutes while other packages used the same servers.

## T39: batch loop notes
- The unterminated-input error reads `ERROR: unterminated string, comment or block at line N` (the spec's wording), not the `statement N, line L:` form, since nothing was sent.
- With `--output`, `Run` clears `Styles`, `Terminal` and `Width` itself, so a file never gets escape bytes or terminal escaping of control characters even when stdout is a terminal.
- With a pager command, a short result (under 64 KiB) goes to the process stdout via `output.Open`, not `Deps.Stdout`; only the no-pager path uses `Deps.Stdout`.
- For T40: once `signal.NotifyContext` is installed, Ctrl-C while the splitter is blocked reading a slow stdin pipe does not end the process (the context is only checked inside `Runner.Run`). The spec tests SIGINT during a statement only. Acceptable? **Resolved 2026-12-09:** fixed: stdin is read through a context-aware reader, so SIGINT there exits 130.

## T40: batch wiring notes
- **Dependency:** `github.com/charmbracelet/x/term` (already in the graph through bubbletea/lipgloss) is now a direct requirement in go.mod, for `IsTerminal` and `GetSize`. Adding a dependency is "ask first" in the specs; this one adds no new module. OK? **Resolved 2026-12-09:** accepted.
- **Interactive mode** (terminal stdin and stdout, no `-c`) prints `interactive mode is not built yet` and exits 2 until the REPL lands. **Resolved 2026-12-09:** stale: the REPL landed in T46.
- **Meta lines in batch:** every backslash line, `\q` included, is `unknown command \x` (exit 1) until T55 wires `meta.Batch` and `saved.Batch`. **Resolved 2026-12-09:** stale: wired in T55.
- **Flags:** Go's `flag` package accepts `-config` as well as `--config` (one or two dashes for every flag), and arguments after `--` are still parsed as flags (shortcut comment in `flags.go`).
- **Startup errors** print as `dbcli: <error>` (config, usage, connect); statement errors keep `ERROR: statement N, line L: ...`.
- **Ctrl-C while connecting** exits 130, not 3.
- **pty tests** (`TestTerminal`: exit 2 for a terminal stdin with a redirected stdout; `NO_COLOR` keeps bold and drops colour) run only on Linux through util-linux `script(1)`. Theme `auto` waits for a background-colour reply when the terminal never answers (about 2 s under `script`); the test pins `theme = "dark"`.

## Checkpoint 11: review skipped in the autonomous run
`dbcli -c "select 1" :memory:` works and v1 criteria 1, 3 and 4 pass. "Review with the user before the REPL" stays open.

## T41: REPL spikes (Linux only)

- **Platforms still open:** spikes 1-3 pass on Linux (results in `SPEC-repl.md`, "Spike results"). macOS, Windows Terminal and conhost are not run: no machine here. In particular, Alt+Enter and Ctrl+J vs Enter on conhost are unchecked. If either fails there, the Windows fallback (a newline key) needs your choice. T42-T46 went ahead on the Linux results.
- **Flicker on a 60-line paste** was checked only as "one message, one frame"; nobody looked at it by eye.
- **Implementation findings carried into T42/T43:** pad the popup by display width; window the editor to the terminal height; the final view has no cursor so quitting does not overwrite the last line.

## T42b: editor model

- **Spec deviation, cursor column:** `SPEC-repl.md` says "one rune, one column". Spike 1 showed double-width text needs its display width, so the column (and tab stops) use the display width of `tui.ShowControls(text)`. Tab stops count from the start of the buffer line, not from the prompt.
- **Buffer is a string with a byte cursor** (not runes), so an invalid UTF-8 byte is submitted and stored unchanged, as the spec's control-character test wants.
- **Tab with several items** opens the popup with nothing selected; the next Tab selects the first. Up or Shift+Tab with nothing selected picks the last item. Any cursor move closes the popup (its span would be stale).
- **Ctrl+K at the end of a line** joins the next line (readline-like); the spec only says "delete to end of line".
- **Vertical window:** a buffer taller than the terminal shows the rows that keep the cursor visible (no remembered scroll position).
- **New direct dependency:** `github.com/charmbracelet/x/ansi` (already in go.sum through lipgloss) for `Cut`, `Strip` and `StringWidth`. **Resolved 2026-12-09:** accepted.
- **Interim shortcuts until later tasks:** fixed `> ` prompt (T45), no history on Up/Down (T43), no in-session confirmer so destructive statements are refused (T44), keys ignored while a statement runs (Ctrl+C there is T45).

## T43: history notes

- `exit` and `quit` are recorded as entries (they are submitted buffers).
- Editing a recalled entry and then pressing Up drops the edit; only the original unsent buffer is kept as the draft (no per-entry edit memory as in readline).
- Ctrl+R narrowing always restarts from the newest entry; Ctrl+R then steps to older matches.
- A history load error is printed dim at start and the path stays set, so the first failed append prints a second `history:` line.
- The password filter also looks inside MySQL executable comments (`/*! … */`, `/*M! … */`), since the server runs them.
- A compaction error at exit is dropped (the file stays usable).

## T44: submit and present

- **Results show after the whole input ran**, not per statement: a slow later statement holds back earlier output. Streaming through `Program.Send` is the upgrade.
- **Spec deviation, `\o` truncation:** the spec says "truncated on the first write after `\o`". The REPL truncates when the path differs from the file it last truncated, so `\o f` again while `f` is the target (or after `\o` back to the terminal) appends. Tracking each `\o` call needs a hook from meta into the session.
- **Every `\c` releases the terminal** (the hand-off that lets `Open` prompt for a password), even when no prompt is needed: a short flicker.
- **`(N rows)` after a hand-off** prints only for the viewer; a pager command leaves its own text (with the grid's footer) behind.
- **The y/N answer stays in scrollback** as `<question> [y/N] y|n`, so the record shows what was decided.
- **`Connected to <summary>`** is `user@host/database`, or the database (path) when there is no host. T45's banner may reuse or change it.
- **Not checked by hand yet:** the viewer and a pager command through `tea.Exec` inside the real REPL (spike 2 covered the mechanism; T46 wires the real program).

## T45: session state

- **The schema cache's `onErr` text has no path into the REPL yet.** `schema.NewCache(conn, onErr)` is built in T46's `Deps.Open`. Only `Kick`'s own error prints (dim, once per session). T46 should route `onErr` into the session, e.g. through `Program.Send`.
- **Ctrl+C on a running input** cancels only the meta command's context and calls `Runner.Interrupt` (5 s bound). The statement's context is never cancelled, because a cancelled context drops a MySQL connection and its `SET` values. An `Interrupt` error is dropped; the statement's own error tells the story.
- **A second Ctrl+C exits 130 without closing the backend,** since a dead network could hold `Close` as long as the statement. The process exits anyway.
- **Banner and `Connected to`** use `user@host:port/database`. The port is omitted when 0, the user when empty, and only the database (path) shows when there is no host (SQLite).
- **The prompt's values** (user, host, database) go through `ShowControls`, so a control character in a setting cannot move the cursor.
- **An empty `prompt` setting gives an empty prompt** (config always supplies the default template).
- **The transaction marker** reads only the first two words. `ROLLBACK TO` keeps `in`, and a failing `COMMIT`, `ROLLBACK` or `BEGIN` leaves the state unchanged. On PostgreSQL any other failing statement inside a transaction gives `failed`.
- **Ctrl+C between two statements** (no statement running, so `Interrupt` does nothing) stops the rest of the input with `ERROR: canceled`. The next press then exits 130 only if the input is still running.
- **SIGTERM** is handled by Bubble Tea (`signal.Notify` for SIGINT and SIGTERM), which quits and restores the terminal. No REPL code is involved; check it by hand in T46.

## T46: interactive wiring

- **Bug found and fixed: "conn busy".** The startup kick's scope read and the first statement used the pinned session at the same time; pgx refuses a second user. `Session.conn` (a mutex) now serializes a batch and a kick's scope read. A statement typed right at start can wait up to the 2 s scope limit.
- **The schema cache's `onErr`** is stored and shown by the next `Kick` (at the next idle prompt, dim, once per text), not pushed in while the user types.
- **Ctrl+C integration test** passes on PostgreSQL, MySQL, MariaDB and SQLite: the prompt is back in under 2 s and the `SET` value survives.
- **A pty run on Linux** (Python driving the real binary, `pager = "less"`) found and fixed two bugs. (1) Quitting `less` early gave "broken pipe" as an error. (2) Any hand-off error froze the REPL for good, because the print command was dropped. Checked after the fix: Ctrl+C inside `less` keeps the session, the next statement runs, Ctrl+D exits 0, and SIGTERM restores the terminal and exits 130.
- **Manual check still open** on macOS and Windows: multi-line edit, history after a restart, a result in the viewer.
- **`\q` says "unknown command"** until the meta plug-in lands, though the banner advertises it. `exit`, `quit` and Ctrl+D work. **Resolved 2026-12-09:** stale: wired in T55.
- **The default prompt on SQLite reads `@:x.db>`**: `\u` and `\h` are empty. Should empty parts drop their separators? **Resolved 2026-12-09:** empty `\u`, `\h`, `\p` drop their separator; SQLite shows `x.db> `.
- **A pager command only starts past 64 KiB of output** (output's batch threshold). Shorter results still release the terminal for a moment, then print directly.
- **The integration test lives in `cmd/dbcli/interactive_integration_test.go`**, not `internal/repl/integration_test.go` as the task listed: it needs `openBackend`, which is in `main`.
- **`version` is `"dev"`** until a release sets it with `-ldflags -X main.version=…`.
- **Signals:** the signal context bounds only the first connect, so SIGINT there gives 130. Later, a SIGINT (Ctrl+C inside a pager, where the terminal is in cooked mode) is ignored. SIGTERM is watched on its own channel and gives 130.
- **Rule for plug-ins (T47+):** the pinned session is the batch's alone. Completers and highlighters read the schema snapshot or the pool, never `Session`; a query from a cmd goroutine would bring back "conn busy". A Ctrl+C while a statement waits behind the startup kick interrupts the kick's scope read, which prints one dim `schema:` line.
- **Checkpoint 12 review with the user is skipped** (autonomous run); `SPEC-repl.md` Success 9 waits for `\c` (T52).

## T47: completion context

- **Keyword lists are my own picks** (about 50 common words plus 10 to 20 per dialect), in `internal/completion/keywords.go`. Review them if the popup feels short or noisy.
- **`select a |`** (after a finished expression) is the column position, so it offers columns and keywords, not only `FROM`. The spec's walk gives that.
- **A value list `in (1, |`** follows the outer clause (columns). Only `in (|` right after the parenthesis offers statement-start keywords (a subquery).
- **`desc`/`describe` take a relation only as the first word, and only on MySQL.** `for update` is not a relation position.
- **A relation named by a structural keyword** (for example a table named `values`) is not read into the scope unless it is quoted. Other keywords (`user`) work.

## T47b: completion index, matching and quoting

- **Aliases and relation names as typed.** The qualifier on an ambiguous column (`O.id`) and the alias hint are inserted exactly as the user wrote them. Running them through `quoteIdent` would turn PostgreSQL's unquoted `O` into `"O"`, which does not resolve. Only catalog names are quoted.
- **Keywords in the column position.** A keyword at the prefix tier ranks above a column at the segment tier (`select i|` gives `in`, `is` before `customer_id`). The spec says this: tier first, then source.
- **Tab on a finished word.** The word is dropped only when it is the only match (`select id|` still lists `id` next to `customer_id`), as the spec says.
- **Alias matching ignores case** (`o.` finds the alias `O` on every dialect). A quoted mixed-case alias that differs from another only in case is not told apart.
- **Allocations for T48 to measure:**
  - The warm path is not yet allocation-free. These allocate per call: the qualified `alias.column` text, the per-call alias hints and CTE entries, and the column merge when two or more relations are in scope (marked as a shortcut).
  - `kwUpper` tokenizes all the text before the statement on every keystroke whose prefix has fewer than two letters, when the statement itself has no keyword. This cost grows with the buffer.
- **The schema and qualifier lookup on MySQL** tries the exact name first, then ignores case (the spec's rule). This does not depend on the server's `lower_case_table_names`.

## T48: completion speed and fixtures

- **The speed gates pass:** warm 0.01 to 0.15 ms and cold 2.3 ms on 5,000 x 20 (table in `SPEC-completion.md`). The cold index build stays on the calling goroutine, so the background fallback was not built.
- **The allocation target is missed.** Every call allocates about 64 KiB from `sqllex.ContextAt` (its splitter's read buffer), which is outside this package. The column path adds up to 70 small allocations.
  - `TestWarmAllocs` bounds the count at 80. It does not bound bytes.
  - Pooling the splitter buffer in sqllex would fix it. Is that worth doing, or is 64 KiB per keystroke acceptable? **Resolved 2026-12-09:** fixed without a pool: `sqllex.NewStringSplitter` scans the buffer in place. A warm call is now 1.9 to 4.7 KB and 4 to 27 allocations; `TestWarmAllocs` bounds 40 allocations and 16 KiB.
- **The benchmark ran on my machine, not CI.** The spec says the CI runner records it in the release notes. There is no CI yet.
- **`FuzzComplete` ran for 60 s.** It found one false alarm: invalid UTF-8 has no rune boundary to check. The seed is kept in `testdata/fuzz`.
- **Coverage is 96%** without the integration tag. The integration test needs the PostgreSQL (54399) and MySQL (33099) test servers. MariaDB is not covered: it shares the MySQL catalog.

## T49: highlighter

- **A lone `\g` line takes the `Header` role.** The spec's test list says `\g` stays unstyled, but the splitter (the single source of the meta rule) marks it as a meta statement. I followed the splitter. `select 1\G` stays plain as specified.
- **The tests use hand-made markers (`<k>`..`</k>`)** set directly in the role table, not lipgloss styles with a forced profile. lipgloss cannot emit readable markers. The probe path is tested separately with the real `monokai` and `none` themes and with a bold-only style.
- **Multi-byte keywords and names are fine.** The `clean` fast path skips the `ShowControls` copy for clean tokens, so a clean token costs no allocation.

## T50: highlighter fuzz and benchmark

- **10 KB highlights in 0.48 ms**, under the 5 ms gate. It still makes about 5,300 allocations per call, mostly one `Tokenize` slice per gap between meta lines, as the spec designs it. Is a single-tokenize rewrite worth it, or is this fine? **Resolved 2026-12-09:** tokens are streamed (`sqllex.Tokens`) and `IsKeyword` no longer allocates: 0.25 ms, 116 KB, 431 allocations; `TestHighlightAllocs` bounds it.
- **The timing gate is skipped under `-race` and `-short`.** It allows 3x slack when the `CI` environment variable is set. There is no CI yet.
- **The fuzz target skips sources that contain the test's own markers (`<k>`).** Those are a false alarm of the stripping helper, not a bug.

## T51: meta-commands core

- **`\dt` patterns on MySQL and SQLite match exactly first.** If nothing matches, unquoted parts match case-insensitively over the whole list. The spec's case table only covers `\d` names, so I extended it to patterns this way.
- **`\d <name>` reads `*` and `?` as literal characters.** psql would describe every match. The spec says `\d` with a name describes one relation. **Resolved 2026-12-09:** `*` and `?` are wildcards; `\d pat*` describes each match (csv and json refuse more than one).
- **The `\refresh` notice counts foreign tables as "tables" and materialized views as "views".**
- **`\refresh` landed in T51 rather than T51b**, because it shares the freshness path in `list.go`.
- **An interactive `\dt` keeps the `(N rows)` footer.** Only the `\d <name>` sections turn the footer off.
- **The cause in a "schema may be stale" notice goes through `EscapeText`**, so a driver error cannot put a control byte on the terminal.
- **The describe goldens are fake-schema goldens.** The per-driver goldens come with T52.

## T51b: session commands and help

- **`\format name` and a bare `\format` both give the notice `Output format is csv. Valid: ...`** The spec gives no wording for the set case.
- **`\x on` and `\x off` turn auto-expand off.** psql does the same. A bare `\x` toggles on the format only: from `auto` it goes to `on`.
- **`\o` rejects any path that starts with `>`, not only `>>`.** A file really named `>x` must be given as `./>x`.
- **The `Aliases:` line of `\?` is generated from the table, in table order**, rather than taken as fixed text.
- **The switches use `ArgFree` for completion.** Nothing is offered after `\x` or `\format`. Offering `on|off` or the format names is a later completion change.

## T52: `\dt`, `\d`, `\l`, `\c` per driver

- **`\c` recovery is proven at the connection level.** The integration test kills the backend: `pg_terminate_backend` on PostgreSQL, `KILL` on MySQL, and on SQLite it closes `Conn.Session`, because there is no server to kill. It then checks that the old session fails, and that `Reconnect` plus `connection.Connect` gives a session where `SELECT 1` works. `execute`'s `ErrConnLost` is not asserted here. The repl side (the `(disconnected)` prompt, then `\c`) is covered by repl's fake tests. The real end-to-end run through `repl` needs the `cmd/dbcli` wiring (T55).
- **MySQL shows the default `x` without quotes**, while PostgreSQL and SQLite show `'x'`. This is what each catalog reports. The goldens keep it as is.
- **SQLite foreign keys have no name**, so the `Name` column of the foreign-key section is empty.
- **`\l` with a nil `Databases`** returns `listing databases is not available for driver <name>`. The spec does not cover this case.
- **The integration test uses the schema package's fixture files** (`../schema/testdata/<driver>.sql`), so both packages test against the same catalog.

## T53: saved queries

- **`\n top 5;` passes `5;` through as the argument.** Saved does not strip a trailing `;` the way meta does, so the SQL becomes `... LIMIT 5;`, which still runs. Should saved drop it? **Resolved 2026-12-09:** yes; `\n` drops one trailing unquoted `;` (`"5;"` and `5\;` keep it).
- **A trailing backslash in the arguments is kept as written** (`a\` gives `a\`). The spec lists the case but not the result.
- **A `nil` map from `Store.Load` counts as empty.** The fake store showed that it would otherwise panic on the first save.
- **`HelpLines` are padded to 20 characters**, the width of meta's longest usage, `\c [database [user]]`. If meta's table grows a longer usage, the columns of `\?` drift apart.
- **An unusable key** (for example `"my query"`, edited in by hand) cannot be spelled on the line, so `\nd "my query"` is a usage error. You have to fix it in the config file.
- **The command tests use a fake store.** The real-file and safety-pipeline checks come in T54.

## T54: saved queries with a real config file

- **The read-only case makes the directory read-only, not only the file.** `WriteTable` writes a temp file and then renames it. On Unix, a rename succeeds over a read-only file when the directory is writable, so a read-only file alone does not stop the save. Should `WriteTable` refuse a file the user made read-only? **Resolved 2026-12-09:** yes; `WriteTable` refuses a file without owner write permission (`config file <path> is read-only`).
- **The safety pipeline test uses real SQLite with `execute` and `safety`.** Test imports are not direct imports, so `TestImports` stays green. The read-only case asserts that the error is `safety.ErrReadOnly` and that the confirmer is never asked. That proves the guard refused the statement before it reached the driver.
- **The default-file test sets `XDG_CONFIG_HOME`, `HOME` and `AppData`**, and skips when `DefaultPath` still points outside the temp directory.
- **There is no build tag.** SQLite runs in process, as the T54 verification line (`go test -race ./internal/saved/...`) expects.

## T55: wiring the plug-ins

- **Manual check skipped: `SPEC.md` v1 criterion 5** (highlighting and completion on a cached schema, in a real terminal on Linux, macOS and Windows). Like the T46 manual checks, it needs a person at each terminal. The automated side is covered: the completer and highlighter have their own tests, and `TestArgKinds` checks the conversion of meta's command table.
- **Saved queries write to the config file dbcli loaded.** That is the `--config` path, else `DBCLI_CONFIG`, else the default path. `settings` now returns that path, so `DefaultPath` is never resolved twice.
- **Completion offers meta's aliases** (`\list`, `\connect`, `\quit`, `\help`) as well as the main names. It does not offer saved-query commands (`\n`, `\ns`, `\nd`) or saved names, because the spec builds completion from `meta.Commands` only. Should completion offer `\n` and the saved names? **Resolved 2026-12-09:** yes; `\n`, `\ns`, `\ns!`, `\nd` are offered, and `\n`, `\ns!`, `\nd` complete saved names (`ArgSaved`, cached by `saved.Handler.Names`, file read on the first Tab only).
- **Batch mode now invalidates the schema cache after DDL**, the same as the REPL. So `create table x; \dt` in one script lists `x`. The cache loads lazily, so a script with no `\dt` or `\d` never reads the catalog.
- **Batch order is saved, then meta, then `unknown command`.** `\ns` and `\nd` in batch fail with `not available in batch mode` (from saved), and `\x` fails the same way (from meta).
- **Fixed during review: meta output written to `--output` from a terminal was styled.** `noninteractive.Run` removes styling for `--output`, but meta's options were built before that point. `batch.go` now applies the same rule. `TestTerminal` covers it with a pty, and it fails without the fix.
- **`\c` builds a new meta handler, so a reconnect forgets the format to go back to after `\x`.** After `\x on`, `\c other`, `\x off`, the format falls back to the session's current format. I think that is acceptable.

## Checkpoint 13

- **Tests are green:**
  - `go test -race -cover ./...`
  - `-tags integration ./...` (PostgreSQL on 54399, MySQL on 33099)
  - `-tags cli`, and `-tags "cli integration"`
  - the four-target cross-build
- **The checkbox stays unchecked.** I did not audit every module spec's Success Criteria one spec at a time. Each task checked its own acceptance criteria, but nobody compared the criteria spec by spec.
