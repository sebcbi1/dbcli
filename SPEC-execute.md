# Spec: execute (module id `execute`)

Part of `SPEC.md`. Depends on: `connection` (`Conn.Session`, `Conn.Interrupt`, `Driver`), `output` (`Render`, `Options`), `safety` (`Guard`), `sqllex` (`Stmt`, `Classify`, `Tokenize`). Used by: `non-interactive` and `repl`, which loop over statements and call `Run` once for each.

## Objective

Run exactly one statement on the session and hand its rows to `output`. It is the only place that sends SQL to a server, so it is where the safety check, the interrupt path, the timing and the schema invalidation live once, instead of twice (repl and non-interactive).

Success looks like: `DELETE FROM t` under `read_only` never reaches the driver; Ctrl+C during `SELECT pg_sleep(60)` returns the prompt in under 2 seconds with the session still usable, on all three drivers; a result over the row limit stops the server and keeps the session; `CREATE TABLE` followed by the next prompt shows the new table in completion.

## Scope

In:

- The safety check, before anything is sent.
- Query vs Exec, the statement context, and the interrupt wiring.
- Calling `output.Render` with the options the caller built, plus the two it owns: `Stop` and `Hints`.
- Elapsed time, the status text of a statement that returns no rows, and error classification.
- Schema invalidation after a successful DDL or session statement.

Out (decided elsewhere):

- Reading input and splitting it into statements (`sqllex`, `non-interactive`, `repl`).
- Meta-commands (`meta-commands`), the confirm prompt (`tui`, passed in through `safety.New`), the pager and viewer choice (`repl`), the `\o` file (the caller passes a writer that creates the file on its first byte).
- Transaction tracking, reconnecting, and where status, timing and errors are printed. `execute` returns data and errors; the callers print.

## Tech Stack

- Go standard library (`database/sql`, `database/sql/driver`, `context`, `sync`, `time`), plus the four internal packages above.
- No new dependency. Does not import `tui` or `schema`; the caller passes a `func()` for invalidation.

## Design

```go
package execute

var (
	ErrInterrupted = errors.New("canceled")         // the caller's Interrupt stopped the statement
	ErrConnLost    = errors.New("connection lost")  // wraps driver.ErrBadConn; session state is gone
	ErrBusy        = errors.New("a statement is already running")
)

type Runner struct{ /* unexported: conn, guard, dialect, invalidate, mu, cancel, interrupted, stopped */ }

// New builds a runner for one connection. invalidate is called after a successful DDL or
// session statement (schema.Cache.Invalidate); nil is allowed.
func New(c *connection.Conn, g safety.Guard, invalidate func()) *Runner

type Kind int // Rows, Command

type Result struct {
	Kind      Kind          // Rows: the statement returned a result set. Command: it did not.
	Verb      string        // first keyword, upper-case (from sqllex.Classify)
	Rows      int           // Rows: rows rendered
	Truncated bool          // Rows: the row limit stopped the statement
	Affected  int64         // Command: rows affected, -1 when unknown
	Elapsed   time.Duration // from sending to the end of Render (or of Exec)
	// Interrupt was called but the statement ended without an error (an interrupted MySQL
	// SLEEP() returns 1). The REPL prints InterruptedNote dim after the result; batch prints it
	// to stderr and stops with ErrInterrupted (exit 130). Added 2026-12-09 (open question T20).
	Interrupted bool
}

// Status is "OK", "OK, 1 row affected" or "OK, 3 rows affected". The count is shown only for
// INSERT, UPDATE, DELETE, MERGE and REPLACE, and only when Affected >= 0.
func (r Result) Status() string
// Timing is "Time: 0.012s". The caller decides whether to print it (config `timing`).
func (r Result) Timing() string

// Run checks, sends and renders one statement. Nothing is written to w until the server has
// returned the column list, so a failed statement leaves a file destination untouched.
func (r *Runner) Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (Result, error)

// Interrupt stops the running statement through Conn.Interrupt. It is the only way anyone
// stops a statement. No statement running: nil, nothing happens. Safe to call from another
// goroutine (the REPL's Ctrl+C handler).
func (r *Runner) Interrupt(ctx context.Context) error
```

### Run, step by step

1. **Busy.** A second `Run` while one is in progress returns `ErrBusy`. One `Runner` is one session, and one session runs one statement.
2. **Check.** `guard.Check(stmt)`. Any error is returned unchanged (`safety.ErrNotSQL`, `ErrReadOnly`, `ErrDeclined`), with a zero `Result`. Nothing is sent, and `invalidate` is not called. A meta or open statement is refused here, so `execute` never sends one.
3. **Mode.** `Command` through `Session.ExecContext` for a DML statement that cannot return rows, `Rows` through `Session.QueryContext` for everything else (below).
4. **Statement context.** `sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))`, and `cancel` is stored in the runner for `Interrupt`. While a statement runs, only `Conn.Interrupt` may call it. The deferred `end` releases it after the rows are closed and the statement is over, when nothing is left to cancel. Why: cancelling a MySQL statement's context closes the session (`SPEC-connection.md`), so a cancelled parent must not cancel the statement.
5. **Parent cancellation.** A parent already cancelled when `Run` starts (SIGINT between two statements) returns `ErrInterrupted` and sends nothing, so no kill lands on an idle session. Otherwise, a goroutine waits on `ctx.Done()` and the statement's end. If `ctx` is cancelled first, it calls `Interrupt` with a fresh context bounded to 5 s. So SIGINT in `-c` mode takes the same path as Ctrl+C. The result is `ErrInterrupted`.
6. **Send** with `time.Now()` taken just before.
7. **Rows mode:** if the result has no columns (`CREATE`, `BEGIN`, `SET`, `USE`, a `CALL` or `PRAGMA` that returns nothing), call `rows.Next()` once so a driver that runs a statement lazily has run it, check `rows.Err()`, close it, and return a `Command` result with `Affected = -1`. Otherwise copy `o`, set `o.Stop = r.stop`, set `o.Hints` from `Conn.Driver` when it implements `connection.ValueHints` and the caller left it nil, set `o.Format = output.FormatVertical` when `stmt.Vertical`, and call `output.Render(w, rows, o)`. Only the first result set is shown (see Decisions). `defer rows.Close()` runs on every path.
8. **Command mode:** `Affected` from `Result.RowsAffected()`, `-1` on an error from it (not a statement error).
9. **Elapsed** is taken when Render or Exec returns.
10. **After a success**, call `invalidate` when the class is `Session` or the verb is in the DDL list: `CREATE ALTER DROP TRUNCATE RENAME COMMENT ATTACH DETACH`, plus `SET RESET USE DISCARD`. A failed statement does not invalidate. `GRANT`, `VACUUM` and the like do not change names, so they do not.

### Query or Exec

`Command` (Exec) only when the verb is `INSERT`, `UPDATE`, `DELETE`, `MERGE` or `REPLACE` **and** no `RETURNING` word appears among the tokens outside strings and quoted identifiers. That is the one case where the affected-row count is worth having. Everything else is `Rows` (Query): `SELECT`, `WITH` (its verb is the main verb), `SHOW`, `EXPLAIN`, `CALL`, `COPY`, `PRAGMA`, DDL, transactions, session statements, an unknown verb, and any `INSERT ... RETURNING`. A statement that returns no columns, such as `CREATE` or `BEGIN`, becomes a `Command` result with `OK` (step 7). A wrong guess toward Exec would drop rows silently (MySQL `ANALYZE TABLE` and `OPTIMIZE TABLE` return a result set, and go-sql-driver's `Exec` throws it away), so every doubt goes to Query.

`// shortcut: RETURNING is found by a token scan, not a parse. A RETURNING word inside a trigger body or a comment of an INSERT sends it down the Query path, which only loses the "N rows affected" count.`

### Interrupt and stop

- `Interrupt(ctx)` marks the running statement `interrupted`, then calls `Conn.Interrupt(ctx, cancel)` with the stored `CancelFunc`. A `SessionDriver` (MySQL) runs `KILL QUERY` on the pool and the `CancelFunc` is not called; any other driver gets it called. PostgreSQL and MySQL are both `SessionDriver`s (pgx's default context handling closes the connection too), so only SQLite takes the `CancelFunc` path, and its behaviour is spike 1.
- `r.stop` is the `Options.Stop` that `output` calls when the row limit is reached or a pager quits. It runs the same `Conn.Interrupt` call but does not mark `interrupted`, and it sets `stopped`. `Run` does not return before the call has returned.
- **No late interrupt.** `Interrupt` holds the runner's mutex while it calls `Conn.Interrupt`, and `end` takes the same mutex. So `Run` never returns while an interrupt is in flight, and an `Interrupt` that arrives after `end` finds no statement and does nothing. Without this, a Ctrl+C racing the end of a statement could deliver `KILL QUERY` or a cancel to the user's next statement.
- **Errors after an interrupt.** If `interrupted` is set and the statement failed, the result is `ErrInterrupted` (message `canceled`). If only `stopped` is set, an error from closing `rows` or from `rows.Err()` is expected and dropped, and `Truncated` is whatever `Render` reported. An error that arrives with neither flag set is a real error, even when it reads "interrupted" or "canceled": someone else killed the query, and the user should see that.
- Partial output stays: a streamed CSV or JSON result keeps the rows already written. A buffered table writes nothing.

### Errors

- `errors.Is(err, driver.ErrBadConn)` becomes `fmt.Errorf("%w: %w", ErrConnLost, err)`. So does `sql.ErrConnDone`, which `database/sql` returns for every later call on the closed session, so those calls fail the same way. Nothing retries, and nothing reconnects (`SPEC-connection.md`). Later calls fail the same way until the caller makes a new `Connect` (`\c`). The message says that session state (`SET`, `USE`, open transactions, temp tables) is gone.
- Every other error is returned as the driver gave it, unwrapped, so `repl` can show the server's message (and the position hint, where a driver has one). `execute` never adds the statement text, and never logs it (`SPEC-safety.md`).
- The check's errors keep their sentinels, so callers use `errors.Is`.

### Elapsed

`Result.Elapsed` runs from just before the send to the end of `Render` (Rows) or of `ExecContext` (Command). It includes fetching and rendering, because that is the wait the user feels. It also includes a pager's back-pressure when `w` is a pager pipe; the repl and non-interactive callers render into a buffer, so that only happens for `pager = <command>`. `// shortcut: pager command back-pressure counts as time, fix by timing the reads when someone complains.`

## Commands

```
go test ./internal/execute/...
go test -race ./internal/execute/...
go test -tags integration ./internal/execute/...    # needs compose (T16); SQLite alone runs without it
```

## Project Structure

```
internal/execute/execute.go       Runner, Run, Interrupt, Result, sentinels
internal/execute/mode.go          Query or Exec decision, the DDL and DML verb lists, the RETURNING scan
internal/execute/execute_test.go  fake driver, table-driven
internal/execute/integration_test.go   //go:build integration: SQLite in memory, PostgreSQL and MySQL from compose
```

## Code Style

```go
func (r *Runner) Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (Result, error) {
	if err := r.guard.Check(stmt); err != nil {
		return Result{}, err
	}
	sctx, end, err := r.begin(ctx) // ErrBusy; stores the CancelFunc; starts the parent-cancel watcher
	if err != nil {
		return Result{}, err
	}
	defer end()

	info := sqllex.Classify(stmt.Text, r.dialect)
	start := time.Now()
	res, err := r.send(sctx, stmt, info, w, o)
	res.Elapsed = time.Since(start)
	err = r.classify(err) // ErrInterrupted, ErrConnLost, or the driver's error
	if err == nil && changesScope(info) {
		r.invalidate()
	}
	return res, err
}
```

Conventions: errors are sentinels wrapped with `%w`; the unexported verb lists are `map[string]struct{}` in `mode.go` with one test each; no goroutine outlives `Run`.

## Testing Strategy

- **Fake driver** (`database/sql/driver` connector, built into a `*connection.Conn` by struct literal, no network): records every `Query` and `Exec` call with its text, can block until its context is done or until released, can return a chosen error, can return a chosen column list and rows, and counts calls to `Interrupt` for a fake `SessionDriver`.
- **Table-driven**, one row per case with the SQL, dialect, settings and expectations:
  - Mode: `INSERT INTO t VALUES (1)`, `UPDATE`, `DELETE`, `MERGE` and `REPLACE` are Exec; `INSERT ... RETURNING id` is Query; `WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d` is Query; `SELECT`, `CALL p()`, `CREATE TABLE`, `BEGIN`, `SET x = 1`, `USE db`, `ANALYZE TABLE t` and `FROBNICATE t` are Query; `SELECT 'RETURNING'` and `UPDATE "returning" SET a = 1` are decided by the verb, not by the string. A Query that returns no columns gives a `Command` result, and the fake sees `Next` called once on it.
  - Safety: with `read_only`, a write records no driver call and returns `ErrReadOnly`; a destructive statement asks once, and only `yes` records a call; a meta line and an `Open` statement record no call and return `ErrNotSQL`. A refused statement does not call `invalidate`.
  - Status: `Command` results give `OK`, `OK, 1 row affected`, `OK, 3 rows affected`; `Affected = -1` gives `OK`; a `CREATE` (zero-column Query) shows `OK` and no count.
  - Invalidate: called once after `CREATE`, `ALTER`, `DROP`, `SET`, `USE`, `RESET`, `DISCARD`, `ATTACH`; not after `SELECT`, `INSERT`, `GRANT`, `BEGIN`; not after a failed `CREATE`.
  - Vertical: `stmt.Vertical` renders vertical for that statement only; the next call with the same options renders the configured format.
  - Hints: a driver implementing `ValueHints` reaches `Options.Hints`; a caller-set value is kept.
- **Interrupt** (fake driver blocks until its context ends):
  - Plain driver: `Interrupt` during a running statement calls its `CancelFunc` once; `Run` returns `ErrInterrupted`; the next `Run` works.
  - `SessionDriver`: `Interrupt` calls the driver's `Interrupt` with the stored id once, never cancels the statement's context directly, and the fake's blocked statement returns its "interrupted" error, which maps to `ErrInterrupted`.
  - `Interrupt` with no statement running returns nil and calls nothing.
  - A parent `ctx` cancelled mid-statement takes the `Interrupt` path (asserted on the `SessionDriver` fake: the context the driver saw is not cancelled).
  - A fake whose `Interrupt` blocks: `Run` does not return until that call returns. An `Interrupt` after `Run` returned calls nothing.
  - A fake that returns an "interrupted" error with no `Interrupt` call made: `Run` returns that error as it is, not `ErrInterrupted`.
  - `ErrBusy`: a second `Run` during a blocked one returns `ErrBusy` and sends nothing.
- **Row limit:** with `RowLimit = 2` and a fake of 1,000 rows, `Stop` is called once, the fake sees one `Interrupt`, `Truncated` is true, an error from `rows.Close` after it is dropped, and the next `Run` works.
- **Errors:** a `driver.ErrBadConn` from the fake gives `errors.Is(err, ErrConnLost)` and `errors.Is(err, driver.ErrBadConn)`, and the next `Run` is not retried or reconnected (the fake counts connects: still one). A server error comes back unchanged and does not contain the statement text unless the fake's own message did. Nothing is written to `w` when the query fails.
- **Race:** `go test -race` with `Interrupt` called from another goroutine while `Run` blocks, and with 100 `Run`/`Interrupt` pairs back to back.
- **Integration** (`-tags integration`): the three real drivers (SQLite in memory with no server; PostgreSQL and MySQL from compose):
  - Ctrl+C path: `SELECT pg_sleep(60)`, `SELECT SLEEP(60)`, and SQLite's long recursive CTE, interrupted after 200 ms, return `ErrInterrupted` in under 2 s, and `SELECT 1` then works on the same session, which still has a `SET` made before it (a `SET` variable, `USE`, or a temp table).
  - Row limit: `SELECT generate_series(1, 10000000)` (and the MySQL and SQLite equivalents) with `RowLimit = 10` returns in under 2 s with `Truncated`, and the session is usable.
  - Late interrupt (MySQL and PostgreSQL): 200 `SELECT 1` statements, each with `Interrupt` called from another goroutine at a random 0 to 2 ms delay; a `SELECT 1` after the loop always succeeds, and the session still has its `SET`.
  - SQLite lazy statements: `CREATE TABLE` sent through `Query` exists afterwards, and so does a `PRAGMA user_version = 3`.
  - Lost connection: `pg_terminate_backend` on the session's own pid from `Conn.DB`, `KILL CONNECTION` for MySQL; the next `Run` returns `ErrConnLost`. SQLite has no case.
  - A `CREATE TABLE` then `Invalidate` and `Kick` of a real `schema.Cache` shows the table (the schema spec's test, driven through `Run`).
- **Targets:** at least 85% statement coverage for this package. Runs on Linux, macOS and Windows; the integration tests need Docker and run on Linux in CI (`T3`).

## Boundaries

- **Always:** call `guard.Check` first; send exactly one `Stmt` per driver call; stop a statement only through `Conn.Interrupt`; close `rows` on every path; wrap `driver.ErrBadConn` and never retry it; say nothing about the statement text in an error.
- **Ask first:** sending a statement `Check` refused; reconnecting inside `execute`; adding a verb to the Exec list; a statement timeout.
- **Never:** call a statement's `CancelFunc` directly, or pass a caller's cancellable context to the driver; send a `Meta` or `Open` statement; write to `w` before the column list is known; log statement text or bound values.

## Success Criteria

1. A statement refused by `safety` never reaches the driver, in every mode, and `--yes` does not lift read-only (the fake records zero calls).
2. Ctrl+C (`Runner.Interrupt`) during a blocked statement returns `ErrInterrupted` and the session stays usable, on a plain driver and on a `SessionDriver`; on PostgreSQL, MySQL and SQLite within 2 s (integration).
3. A result over `RowLimit` stops the server, sets `Truncated`, and keeps the session, within 2 s on the three drivers.
4. The statement's context is never cancelled by `execute` itself, and a cancelled parent context takes the `Interrupt` path (MySQL fake test).
5. `INSERT ... RETURNING` and a `CTE` with a `DELETE ... RETURNING` print rows; a plain `INSERT` prints `OK, N rows affected`; `CREATE TABLE` runs on all three drivers and prints `OK`; a failed statement prints nothing to `w`.
6. `invalidate` runs after each successful DDL and session statement in the list and after nothing else.
7. A lost connection gives `ErrConnLost` with `driver.ErrBadConn` inside, and no reconnect happens.
8. Coverage of `internal/execute` is at least 85%, and `go test -race` passes.

## Spikes

1. **SQLite cancel.** (the only driver left on the `CancelFunc` path) `SPEC-driver-sqlite.md` already holds the spike (T4): does cancelling the context of a running statement on a pinned `sql.Conn` stop it and leave the connection usable, with the pure-Go driver? `Runner.Interrupt` depends on the answer for SQLite. If it closes the connection, the driver spec adds a `SessionDriver` for SQLite and `execute` does not change.
2. **Lost-connection errors.** Do the three drivers return something that `errors.Is(err, driver.ErrBadConn)` matches when the server kills the session during an idle period? If a driver returns another error, the fix is in that driver's wrapper (`SPEC-connection.md`), not in `execute`. The integration test above is the spike.
   **Result (T38):** no. On the first call after the server ends the session, pgx returns the server's `FATAL 57P01` `PgError`, and go-sql-driver returns `mysql.ErrInvalidConn` ("invalid connection"). Both return `driver.ErrBadConn` on later calls. Fix: the optional `connection.ConnLostReporter` (`IsConnLost(err) bool`), implemented by the postgres driver (severity FATAL or PANIC) and the mysql driver (`ErrInvalidConn`, server errors 1053, 1927 and 4031). `execute` wraps an error the driver reports as lost with `driver.ErrBadConn`, so it becomes `ErrConnLost`. Wrapping every `driver.Conn` instead would have meant forwarding a dozen optional interfaces.

## Decisions

- **PostgreSQL is a `SessionDriver`.** The first draft assumed pgx sends a cancel request on context cancel. A documentation check of pgx v5 says its default is to set a deadline that closes the connection. `SPEC-driver-postgres.md`, `SPEC-connection.md` and `SPEC-driver-mysql.md` are amended (`pg_cancel_backend` on the pool, like `KILL QUERY`). Open Question 5 asks whether to take the alternative.
- **Exec is limited to DML, and pgx `Exec` with no arguments is a simple-protocol call that accepts `a; b`.** Under `read_only` those verbs are refused before the call, and the destructive scan reads the whole text, so the hidden-second-statement gap is closed for every case `safety` guards. `SPEC-sqllex.md` spike 1 is amended to say so.
- **The caller never holds the `CancelFunc`.** `Runner.Interrupt` is the one stop path, for Ctrl+C, the row limit and a cancelled parent context. This keeps `SPEC-connection.md`'s rule in one place. `SPEC-tui.md`'s Ctrl+C routing needs no change: the REPL's handler calls `Runner.Interrupt`, which calls `Conn.Interrupt(ctx, cancel)` once.
- **`execute` does not import `tui` or `schema`.** The confirmer reaches `safety.New` from `cmd/dbcli` as a one-line wrapper around `tui.Confirm(theme, q)`, and `invalidate` is `schema.Cache.Invalidate`. The capability map keeps its dependencies.
- **Exec only for DML.** A wrong guess toward Query costs the affected-row count. A wrong guess toward Exec drops rows without a message (MySQL `ANALYZE TABLE`). DDL, transactions and session statements go through Query and, with no columns, become `OK`; this also keeps the Exec path (and its protocol rules, see spike 3) to five verbs.
- **Status text is mycli's** (`OK, 3 rows affected`), not psql's command tag (`INSERT 0 3`): `database/sql` does not expose the tag, and `pgx`'s stdlib adapter returns only the count.
- **No `LastInsertId`.** MySQL's value and SQLite's rowid are not shown. `// shortcut: add "last insert id" to Status when someone asks.`
- **One result set.** A `CALL` returning several result sets shows the first; the rest are drained and dropped. `// shortcut: loop on rows.NextResultSet when someone needs a MySQL procedure with several results.`
- **No statement timeout in v1.** Ctrl+C and the row limit are the only ways a statement stops.
- **`Stmt.Text` is sent as `sqllex` produced it, and it must not contain the terminator** (`;`, a `DELIMITER` terminator, or `\G`). `SPEC-sqllex.md` did not say this. This amends it with one line in the rules and one test (`\G` is not valid SQL, and a `//` terminator is not accepted by the server).
- **MySQL DDL commits implicitly.** `execute` does not know about transactions. The `repl` spec owns the transaction state and the warning.

## Open Questions

None. All five were answered "yes" (the recommended choice) and are recorded in Decisions: status text is `OK, 3 rows affected`; elapsed runs to the end of rendering; only the first result set is shown; no statement timeout in v1; PostgreSQL is a `SessionDriver`.
