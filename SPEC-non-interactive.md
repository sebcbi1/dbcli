# Spec: non-interactive (module id `non-interactive`)

Part of `SPEC.md`. Depends on: `execute` (and through it `connection`, `output`, `safety`, `sqllex`). Used by: `cmd/dbcli`. Package: `internal/noninteractive`. It does not import `tui`, `config` or `schema`: `cmd/dbcli` passes in everything it needs (styles, base output options, the settings it already resolved).

## Objective

Run statements from `-c "..."` or from standard input with no prompt, print the results, and exit with a code a script can test.

Success looks like: `dbcli prod -c "select count(*) from orders" --format csv | tail -1` gives a number; `dbcli prod < dump.sql` stops at the first failing statement and exits 1 with its line number; `DELETE FROM t` from a script is refused unless `--yes`, and nothing sent while `read_only` is on.

## Scope

In:

- **Mode selection** (below), the flags this module defines, and the exit codes.
- Reading statements from `-c` or stdin through `sqllex.Splitter`, one at a time, in bounded memory.
- Calling `execute.Runner.Run` for each, and writing the results to stdout, `--output`, or a pager command.
- Where status, timing and errors are printed.

Out:

- Connecting, config resolution and flag definitions for settings (`config`, `cmd/dbcli`).
- The interactive session (`repl`), the viewer and the confirm prompt program (`tui`).
- What a backslash command does (`meta-commands`). A hook runs them.

## Tech Stack

Go standard library, plus `execute`, `output`, `sqllex` and `safety` types. No new dependency.

## Design

### Mode selection (in `cmd/dbcli`, stated here)

| `-c` given | stdin | stdout | Mode |
|---|---|---|---|
| yes | any | any | batch, statements from `-c`; stdin is ignored |
| no | not a terminal | any | batch, statements from stdin |
| no | terminal | terminal | `repl` |
| no | terminal | not a terminal | error: `interactive mode needs a terminal; use -c or pipe a script`, exit 2 |

### Flags defined here (parsed in `cmd/dbcli`)

| Flag | Meaning |
|---|---|
| `-c`, `--command <sql>` | run this text, which may hold several statements, and exit |
| `-o`, `--output <file>` | write results to the file (mode 0600, truncated); no styling, no pager |
| `-y`, `--yes` | confirm destructive statements for this run; never lifts `read_only` |
| `-v`, `--verbose` | also print each statement's status line and the timing to stderr |

`--format`, `--read-only`, `--config`, `--list-profiles`, `--preview-themes` and the connection flags belong to `SPEC-config.md`. `--version`, `--list-profiles` and `--preview-themes` are handled before the mode table above: they print and exit 0 whatever `-c` and stdin are, so an agent running any of them never blocks on stdin. `--preview-themes` is the one command that writes colour into a pipe (`SPEC-tui.md`). There is no `-f file`: `dbcli < file.sql` does the same.

### Entry point

```go
package noninteractive

type Runner interface {
	Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error)
}

// Meta runs one backslash line. quit is true for \q. A non-empty runSQL is SQL to run in place of
// the line (a saved query). Setting both quit and runSQL is an error. nil Deps.Meta: every meta
// line is an error. cmd/dbcli builds it from saved.Batch, then meta.Batch (each returns
// quit, runSQL, handled, err; handled == false for a command they do not own), then returns
// "unknown command \x" when neither owns the line.
type Meta func(ctx context.Context, line string, w io.Writer) (quit bool, runSQL string, err error)

type Deps struct {
	Runner   Runner
	Meta     Meta           // may be nil
	Env      sqllex.Env     // dialect and starting terminator
	Output   output.Options // Format, NullText, AutoExpand, Styles, Terminal, Width; RowLimit is ignored (see Decisions)
	Pager    string         // config `pager`; only a command is used here
	Dest     string         // --output, "" = stdout
	Verbose  bool
	Stdout   io.Writer
	Stderr   io.Writer
}

type Input struct {
	Command    string    // -c text, used when HasCommand
	HasCommand bool
	Stdin      io.Reader // used when !HasCommand
}

// Run returns the exit code. It never calls os.Exit.
func Run(ctx context.Context, in Input, d Deps) int
```

### Run loop

1. Build a `sqllex.Splitter` over the `-c` text or stdin, with `d.Env`.
2. For each `Stmt` from `Next()`:
   - **Meta:** with a handler, call it with `stmt.Text` and `w`; `quit` stops the run with code 0. A `DELIMITER` line is already applied by the splitter (`Splitter.Env`) and is skipped here. Without a handler: `ERROR: line N: meta-commands are not available in this mode`, code 1. On a handler error: `ERROR: line N: <error>` (an unknown command reads `ERROR: line N: unknown command \x`), code 1. Both `quit` and a non-empty `runSQL` is an error, code 1.
   - **`runSQL`:** split with `sqllex.Env{Dialect: d.Env.Dialect}` (terminator `;`, no inherited `DELIMITER`), and each statement goes through `Runner.Run` exactly like a script statement, with the same `opts`. Safety applies, and a meta line inside it is refused by `execute` with `safety.ErrNotSQL`; `runSQL` never reaches `Meta`. The first error stops the run with code 1, and the message names the line number of the meta line that produced it: `ERROR: line N: <message>`.
   - A statement with `Open` set (a string, comment or block still open at end of input): error `unterminated string, comment or block at line N`, code 1, nothing sent.
   - Otherwise `Runner.Run(ctx, stmt, w, opts)`, where `opts` is `d.Output` with `RowLimit = 0` and `Footer = true` for `table` and `fancy_grid`.
3. The first error stops the run. Statements before it have already run and are not rolled back (no implicit transaction). `// shortcut: no --continue-on-error, add it when a user restoring a dump asks`.
4. End of input: code 0.

`w` is a lazy writer: it opens the destination (stdout, `--output`, or a pager through `output.Open`) at its first write, and closes it after the run, or after the statement when a pager is used. A failed statement therefore leaves an existing `--output` file alone, as `SPEC-output.md` requires.

Between two results in `table`, `fancy_grid` and `vertical`, one blank line is written. `csv` and `json` get no separator. Only a single result-producing statement is a supported input for `csv` and `json`; several are written one after another. `// shortcut: no framing for several machine-readable results, wrap them in one statement or run one dbcli per query.`

### Printing rules

| What | Where |
|---|---|
| Result rows and the `(N rows)` footer | stdout, or `--output`, or the pager |
| Errors, warnings (loose config permissions, `--password`) | stderr |
| Status (`OK, 3 rows affected`) and timing (`Time: 0.012s`) | stderr, only with `--verbose` |
| A row-limit notice | never: batch has no row limit |
| A meta handler's notice (`Saved <name>`, `Timing on`...) | stderr, written by the adapter from `Deps.Stderr`; `w` carries result data only |

Errors read `ERROR: statement 3, line 12: <message>`, with `execute`'s error text, minus a leading `ERROR: ` that PostgreSQL's own text carries (`output.ErrorText`, added 2026-12-09). Neither the line nor the message contains statement text. The line number comes from a counting reader that keeps only the newline offsets after the last reported statement, and is the line where `Stmt.Start` falls, so comments skipped by the splitter still count.

Styling: `d.Output.Styles` is set by `cmd/dbcli` only when stdout is a terminal, and `Terminal` is true then. Piped output and `--output` have no escape bytes. A `pager` command is used only when stdout is a terminal; `viewer` and `off` both mean "print". The viewer never opens in this mode (`SPEC-tui.md`).

### Exit codes

| Code | Meaning |
|---|---|
| 0 | every statement ran, or `\q` |
| 1 | a statement failed, was refused (`ErrReadOnly`, `ErrDeclined`, `ErrNotSQL`), or the input is unterminated |
| 2 | usage or config error: bad flag, unknown profile, invalid value, no database driver (no profile, URL, file or `--driver`), no terminal for interactive mode |
| 3 | could not connect, or `execute.ErrConnLost` during the run |
| 130 | interrupted (SIGINT or SIGTERM) |

`Run` returns 0, 1, 3 or 130. `cmd/dbcli` produces 2 and the connect part of 3 before calling `Run`.

### Signals

`cmd/dbcli` passes a context cancelled by SIGINT and SIGTERM (`signal.NotifyContext`). `execute.Run` turns a cancelled context into `Interrupt` (`SPEC-execute.md`), so the running statement is stopped on the server and `Run` returns `ErrInterrupted`, which maps to 130. `// shortcut: SIGTERM also gives 130, not 143.` SIGPIPE keeps Go's default (a closed stdout ends the process). The statement may run on until the server notices the dropped session. Stdin is read through a context-aware reader, so a SIGINT while the splitter waits on a slow pipe also ends the run with 130 (added 2026-12-09).

### Confirmation and `--yes` (wired in `cmd/dbcli`, stated here)

| `--yes` | stdin and stdout are terminals | Confirmer given to `safety.New` |
|---|---|---|
| set | any | always yes |
| not set | yes (only `-c` on a terminal) | a wrapper around `tui.Confirm(theme, q)` |
| not set | no | `nil`: a destructive statement is refused with `ErrDeclined` |

`--yes` never changes `read_only`.

## Commands

```
go test ./internal/noninteractive/...
go test -race ./internal/noninteractive/...
go build -o bin/dbcli ./cmd/dbcli && go test -tags cli ./cmd/dbcli/...    # runs the built binary (SQLite, no server)
```

## Project Structure

```
internal/noninteractive/run.go          Run, Deps, Input, exit codes, the loop
internal/noninteractive/dest.go         lazy writer: stdout, file or pager
internal/noninteractive/lines.go        counting reader and line lookup
internal/noninteractive/run_test.go     fake Runner, table-driven
cmd/dbcli/cli_test.go                   //go:build cli: the built binary, SQLite
```

## Code Style

```go
for {
	stmt, err := sp.Next()
	if errors.Is(err, io.EOF) {
		return exitOK
	}
	if err != nil {
		return fail(d.Stderr, lines.at(stmt.Start), err, exitFailed)
	}
	if code, done := d.step(ctx, stmt, lines.at(stmt.Start), w); done {
		return code
	}
}
```

## Testing Strategy

- **Unit tests** with a fake `Runner` that records statements and returns chosen results and errors:
  - Order and stop: three statements, the second fails: the third is never sent, the code is 1, stderr names `statement 2` and its line.
  - Meta: no handler gives code 1; a handler is called with the line; `quit` stops with 0 and later statements are not sent; `quit` with `runSQL` gives code 1.
  - `runSQL`: `select 1; select 2` is sent as two statements through the fake `Runner`, with `Env{Dialect}` and `;` even after `DELIMITER //`; the first failing one stops the run with code 1 and stderr `line L` of the meta line; a meta line inside it reaches `execute` (fake returning `ErrNotSQL`) and not `Meta`; an unknown command gives `ERROR: line L: unknown command \x`, code 1.
  - `Open` statements are refused with code 1 and nothing sent.
  - Exit codes: `ErrInterrupted` gives 130, `ErrConnLost` gives 3, any other error 1, `ErrReadOnly` and `ErrDeclined` 1.
  - Options: `RowLimit` is 0 even when the caller set 1000; `Footer` is true for `table` and `fancy_grid` and false for `csv`; `Vertical` passes through the statement.
  - Output: with `--verbose` off, stderr holds nothing for a successful run; with it on, status and timing appear on stderr only, and stdout is unchanged.
  - Separators: a blank line between two table results, none between two CSV results.
  - Line numbers: the error line is right after leading comments, blank lines, a `--` comment statement, a multi-line statement, and a `DELIMITER //` block.
  - Lazy destination: a first statement that fails never creates `--output`; a successful run creates it with mode 0600 (Unix).
- **CLI tests** (`-tags cli`, the built binary, SQLite file in `t.TempDir()`):
  - `--preview-themes` with no config file and a stdin that is never closed exits 0 and prints a section for every theme, with colour; with `NO_COLOR` it holds no colour sequence.
  - `--list-profiles` with `-c` and a stdin that is never closed prints the sorted profile names and exits 0 without reading stdin; a password in the file never appears; an empty config prints nothing; a missing `--config` file is exit 2; with no default file it creates nothing.
  - `-c "select 1 as a"` in `table`, `fancy_grid`, `csv`, `json` equals the golden output; stdout piped holds no byte `0x1b`.
  - A stdin script with three statements; one that fails in the middle gives exit 1 and the file shows only the first two effects.
  - `read_only = true` (config, then `--read-only`) refuses `insert`, creates no row, and exits 1, also with `--yes`.
  - `delete from t` from stdin without `--yes` exits 1 (`ErrDeclined`) and deletes nothing; with `--yes` it deletes.
  - `-c` wins over piped stdin.
  - A missing profile exits 2, and so does no driver at all (`-c "select 1"` with no profile, URL or file); an unreachable PostgreSQL port exits 3.
  - `SIGINT` to a long SQLite recursive CTE exits 130 within 2 s (skipped on Windows).
  - `SIGINT` while stdin is a pipe that never writes exits 130 within 3 s (skipped on Windows).
  - `-o out.csv`: file mode 0600 on Unix, contents equal the stdout result, no styling.
  - Streaming: a generated 50 MB script of `insert`s runs with peak memory under 100 MB (recorded, not a hard gate).
- Target: at least 85% statement coverage for `internal/noninteractive`.
- Linux, macOS and Windows. The signal test is Unix only.

## Boundaries

- **Always:** stop at the first failing statement; send each statement through `execute`; keep stdout for data only; return a code from the table; keep statement text out of every message.
- **Ask first:** a new flag; `--continue-on-error`; a transaction around a script; a default for `row_limit` in this mode; changing an exit code.
- **Never:** open a Bubble Tea program or the viewer; print a prompt; write status, timing or warnings to stdout; confirm anything without `--yes` or a terminal; read `config` or `os` directly (inputs arrive in `Deps`).

## Success Criteria

1. `-c "select 1"` and a piped script print results as `fancy_grid`, `table`, `csv` and `json`, and a failing statement exits 1 with `ERROR: statement N, line L:` on stderr.
2. The run stops at the first error; earlier statements stay applied.
3. Exit codes 0, 1, 2, 3 and 130 each have a test.
4. With `read_only` on, `--yes` or not, a write is refused and the table is unchanged.
5. A destructive statement without a terminal and without `--yes` is refused; with `--yes` it runs.
6. Piped stdout and `--output` contain no `0x1b` byte; stdout holds only result data.
7. A script larger than memory streams statement by statement.
8. A failed first statement leaves an existing `--output` file untouched.
9. Coverage of `internal/noninteractive` is at least 85%.

## Spikes

None. SIGINT behaviour on Windows is covered by the `tui` spike 1 and is not asserted here.

## Decisions

- **Batch is data-only on stdout.** Status lines and timing go to stderr and only with `--verbose`, so restoring a dump does not print one `OK` per statement and a CSV can be piped without filtering.
- **`row_limit` does not apply.** It protects an interactive terminal. A script that silently loses rows is worse. The cap in a script is a SQL `LIMIT`. This amends the meaning of `row_limit` in `SPEC-config.md`: interactive only. `// shortcut: table and fancy_grid buffer every row in batch mode (SPEC-output.md), so a huge result belongs in csv or json.`
- **Stop at the first error**, like `mysql` without `--force`, and unlike `psql`'s default.
- **No implicit transaction** around a script.
- **Line numbers, not statement text,** locate an error.
- **`-c` accepts several statements** (it goes through the splitter), so there is no repeated `-c`.
- **Interactive mode needs both streams on a terminal.** A terminal stdin with a redirected stdout is an error, not a silent batch run.
- **`cmd/dbcli` builds the confirmer** (`--yes`, `tui.Confirm` wrapper or nil) as `SPEC-safety.md` says. The `tui.Confirm` wrapper is used only here and for connection prompts; `repl` has its own inline confirmation (`SPEC-repl.md`), because a second Bubble Tea program cannot run inside the REPL's.
- Meta lines in batch call a hook. `meta-commands` decides which commands work there (`\dt`, `\d`, `\l` are expected; `\c`, `\o`, `\x`, `\timing` are interactive state and are errors).
- **One `Meta` signature.** It returns `runSQL` so a saved query (`\n name`) works in a script. `runSQL` is split with `Env{Dialect}` and sent through `Runner`, never to `Meta` (amended for `SPEC-saved-queries.md` and `SPEC-meta-commands.md`). The adapters `saved.Batch` and `meta.Batch` return `handled`; `cmd/dbcli` tries saved, then meta, then "unknown command". They take `Deps.Stderr` for notices.
- **Batch does not track transactions.** `// shortcut: batch does not track transactions; a \d inside an explicit BEGIN on PostgreSQL whose scope read passes the 2 s timer aborts that transaction; upgrade when non-interactive tracks txn state`

## Open Questions

None. All were answered with the recommended option on 2026-12-09: status and timing only with `--verbose`; stop at the first error; `row_limit` ignored in batch.
