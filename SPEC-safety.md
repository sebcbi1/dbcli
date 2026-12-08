# Spec: safety (module id `safety`)

Part of `SPEC.md`. Depends on: `config` (the settings), `sqllex` (classification and tokens). Used by: `execute`, which checks every statement before it is sent.

## Objective

Decide, before a statement reaches the server, whether dbcli may send it. With read-only mode on, a write is refused without asking. With destructive confirmation on, a statement that can remove or rewrite many rows or objects asks first, and sends only on `y`.

Success looks like: with `read_only = true`, `SET default_transaction_read_only = off` and `ATTACH` never reach the driver; `DELETE FROM t` asks first and sends nothing unless the user answers `y`; `UPDATE t SET ... WHERE id = 1` and `INSERT ... ON CONFLICT DO UPDATE` never ask.

## Scope

Read-only has two layers:

1. **The driver** sets the database's own read-only mode (see the driver specs). The server then refuses writes in that session.
2. **`safety`** refuses write-class statements from `sqllex` before they are sent. This is needed because a user can lift the PostgreSQL and MySQL settings with a statement, and because SQLite's `mode=ro` does not cover an `ATTACH`ed database.

`safety` does not make a database read-only, does not decide what a write is (`sqllex` does), and does not prompt. The caller passes in a confirmation function. The server stays the authority for every statement `safety` allows.

Known gap, accepted for v1: a statement that `sqllex` classes as a read can still call a function with a side effect outside the database, such as `SELECT pg_terminate_backend(pid)`, `SELECT load_extension(...)` or `SELECT GET_LOCK(...)`. These are allowed in read-only mode. The server's own read-only mode still blocks table writes made through them where it applies.

## Tech Stack

- Go standard library, plus `config` and `sqllex`.
- No new dependency.

## Design

```go
package safety

// Confirmer asks a yes/no question and returns true only for yes. nil means no one can be asked.
type Confirmer func(question string) (bool, error)

var (
	ErrNotSQL   = errors.New("not a SQL statement") // meta line, open text or empty: never sent
	ErrReadOnly = errors.New("read-only mode is on")
	ErrDeclined = errors.New("not confirmed")
)

// Guard holds the settings for one session.
type Guard struct{ /* unexported: dialect, read-only, confirm, ask */ }

// New builds the guard from resolved settings. The dialect comes from s.Driver.
func New(s config.Settings, ask Confirmer) Guard

// Check returns nil when stmt may be sent. Otherwise the error wraps one sentinel and
// names the statement's first keyword (WITH, DELETE, ...), never its text.
func (g Guard) Check(stmt sqllex.Stmt) error
```

`Check` runs in this order:

1. `stmt.Meta`, `stmt.Open`, or a statement `Classify` calls `Empty` gives `ErrNotSQL`. A meta line never reaches `safety` as SQL, and an open statement is refused (`sqllex` rule 5).
2. If `read_only` is on and `Classify` gives `Write`, the result is `ErrReadOnly`. The confirmer is **not** called. Confirmation never lifts read-only.
3. If `confirm_destructive` is on and the statement is destructive, the confirmer is called with `Run <KW>? It can change many rows or remove objects.`, where `<KW>` is the first keyword. Only a `true` answer continues. A `false` answer, an error from the confirmer, or a nil confirmer gives `ErrDeclined`.
4. Otherwise `nil`.

**Destructive** (private, `destructive.go`) is decided on tokens, not on `Info.Verb` and `Info.HasWhere` alone. A statement is destructive when any of these holds:

- A `DROP` or `TRUNCATE` keyword appears anywhere outside strings and quoted identifiers. This covers `DROP TABLE`, `ALTER TABLE ... DROP COLUMN`, and `EXPLAIN` of either.
- A `DELETE` or `UPDATE` keyword appears at any depth, is not preceded by `ON`, `KEY`, `DO` or `FOR`, and has no `WHERE` at its own parenthesis depth before the statement or the enclosing parenthesis ends. This covers `DELETE FROM t`, `UPDATE t SET ...`, `WITH d AS (DELETE FROM t RETURNING *) SELECT ...` and `EXPLAIN ANALYZE DELETE FROM t`.
- A MySQL executable comment body is scanned as code, so `/*!DELETE FROM t */` counts.

The exempt predecessors are: `ON` (`ON DELETE CASCADE`, `ON UPDATE CASCADE`), `KEY` (MySQL `ON DUPLICATE KEY UPDATE`, `FOR NO KEY UPDATE`), `DO` (PostgreSQL `ON CONFLICT ... DO UPDATE`) and `FOR` (`SELECT ... FOR UPDATE`).

`// shortcut: destructive is a keyword scan, not a grammar. It also confirms these statements, which the tests pin as asks: a DROP word in ALTER ... DROP DEFAULT or CREATE TEMP TABLE ... ON COMMIT DROP; a DELETE or UPDATE inside a CREATE TRIGGER body; a trigger event such as AFTER DELETE ON t or BEFORE UPDATE OF c ON t; GRANT or REVOKE naming the DELETE or UPDATE privilege. It never confirms a quoted identifier or a string.`

The `sqllex` keyword set must contain `DELETE`, `UPDATE`, `DROP`, `TRUNCATE`, `WHERE`, `ON`, `KEY`, `DO` and `FOR` as keywords. A test asserts this, because the rule depends on it.

### Dialect

`sqllex.DialectFor(s.Driver)` gives the dialect. An unknown driver name falls back to Generic, and that is safe because every verb list is shared.

### `--yes`

The `--yes` flag is handled by the caller, not by `safety`. When the flag is set, `cmd/dbcli` passes a confirmer that always answers yes. `safety` cannot tell that apart from a user answering `y`, and that is intended. With no terminal and no `--yes`, the caller passes nil, and a destructive statement is refused. The flag is defined in `SPEC-non-interactive.md`. The two other confirmers: in the REPL it is repl's inline `y/N` prompt on the prompt line (`SPEC-repl.md`); in batch mode on a terminal it is `tui.Confirm` wrapped to this signature.

## Commands

```
go test ./internal/safety/...
go test ./internal/safety/... -cover
```

## Project Structure

```
internal/safety/safety.go        Guard, New, Check, the sentinel errors
internal/safety/destructive.go   the token scan for destructive statements
internal/safety/safety_test.go   table-driven decisions, error text, keyword-set check
```

## Code Style

```go
func (g Guard) Check(stmt sqllex.Stmt) error {
	if stmt.Meta || stmt.Open {
		return ErrNotSQL
	}
	info := sqllex.Classify(stmt.Text, g.dialect)
	if info.Class == sqllex.Write && g.readOnly {
		return fmt.Errorf("%w: %s", ErrReadOnly, firstKeyword(stmt.Text, g.dialect))
	}
	return g.confirmDestructive(stmt.Text)
}
```

## Testing Strategy

- **Table-driven decisions** (`go test`): one row per case with the SQL, dialect, `read_only`, `confirm_destructive`, the confirmer's answer (`yes`, `no`, `error`, `nil`, `always-yes`), the expected sentinel, and whether the confirmer was asked. Cases:
  - Reads and transactions allowed under read-only: `SELECT 1`, `BEGIN`, `COMMIT`, `SET TRANSACTION READ ONLY` (PostgreSQL), `SET NAMES utf8mb4` (MySQL), `/*!40014 SET FOREIGN_KEY_CHECKS=0 */` (MySQL, Session).
  - Writes refused under read-only, and the confirmer not asked: `INSERT`, `WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d`, `SET default_transaction_read_only = off`, `BEGIN READ WRITE`, `SET SESSION TRANSACTION READ WRITE` (MySQL), `PRAGMA query_only = 0` and `ATTACH 'x.db' AS x` (SQLite), `FROBNICATE t` (unknown verb). The same writes are still refused with the `always-yes` confirmer, so `--yes` does not lift read-only.
  - Asks: `DROP TABLE t`, `TRUNCATE t`, `DELETE FROM t`, `UPDATE t SET a = 1`, `EXPLAIN ANALYZE DELETE FROM t`, `ALTER TABLE t DROP COLUMN c`, `/*!DELETE FROM t */`, `WITH u AS (UPDATE t SET a = 1) SELECT 1`, `MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE`, `MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN UPDATE SET a = s.a`.
  - Pinned false positives, asked on purpose: `CREATE TRIGGER g AFTER DELETE ON t BEGIN SELECT 1; END`, `CREATE TRIGGER g BEFORE UPDATE OF c ON t BEGIN SELECT 1; END`, `GRANT SELECT, UPDATE ON t TO u`, `REVOKE DELETE ON t FROM u`. A later change that stops asking for these must change this table on purpose.
  - Does not ask: `DELETE FROM t WHERE id = 1`, `UPDATE t SET a = 1 WHERE id = 1`, `WITH u AS (UPDATE t SET a = 1 WHERE id = 1) SELECT 1`, `INSERT ... ON CONFLICT (id) DO UPDATE SET a = 1`, `INSERT ... ON DUPLICATE KEY UPDATE a = 1`, `CREATE TABLE t (a int REFERENCES u(id) ON DELETE CASCADE)`, `SELECT * FROM t FOR UPDATE`, `SELECT "DROP" FROM t`, and `DROP TABLE t` with `confirm_destructive = false`.
  - Answers: `no`, `error` and `nil` give `ErrDeclined`. `yes` and `always-yes` send.
  - Not SQL: a meta `\dt` and an `Open` statement give `ErrNotSQL` in every mode.
- **Error text:** `ALTER USER u IDENTIFIED BY 'hunter2'` under read-only gives an error that does not contain `hunter2`, and the message names `ALTER`.
- **Keyword set:** the words listed in the Design section are keywords in `sqllex`.
- **Integration with `execute`** (when `execute` exists): a wrapper driver counts calls. Refused statements record no call, and allowed ones record one.
- Target: at least 90% statement coverage for this package.
- Runs on Linux, macOS and Windows. No network, no database.

## Boundaries

- **Always:** refuse when unsure about read-only; a confirmer error or any answer other than `yes` refuses; a read-only refusal never asks; error messages name keywords, not statement text.
- **Ask first:** adding a statement class to the destructive set; allowing a write class under read-only; any flag or variable that turns read-only off; any new confirmation prompt.
- **Never:** send a statement that `Check` refused; print or log the text of a refused or confirmed statement; let a confirmation or `--yes` override read-only.

## Success Criteria

1. With `read_only = true`, every `Write`-class case in the table is refused with `ErrReadOnly` before the driver is called, including every read-only override form listed in `SPEC-sqllex.md`, and including when `--yes` is set.
2. With `confirm_destructive = true`, a destructive statement asks first, and only `yes` sends it. An error, no confirmer, or any other answer refuses.
3. The `does not ask` cases in the table never call the confirmer.
4. Neither refusal nor confirmation text contains a statement's text.
5. Under read-only, `ATTACH` and the PostgreSQL and MySQL lift statements are refused here, even though the server would accept some of them.
6. Coverage of `internal/safety` is at least 90%.

## Spikes

None. This module blocks nothing and depends on no database.

## Decisions

- Three outcomes, as sentinels: send (nil), refuse (`ErrReadOnly`, `ErrNotSQL`), or ask (`ErrDeclined` after a refused answer). Read-only refusal never asks.
- Destructive is decided on tokens. `SPEC-sqllex.md` said `safety` uses `Verb` and `HasWhere`. Those miss the nested cases: `DELETE` inside a CTE, `EXPLAIN ANALYZE DELETE`, and `ALTER ... DROP`. `HasWhere` itself stays as specified. This amends the sqllex rule (approved).
- With no terminal and no `--yes`, a destructive statement is refused and the process exits non-zero. Restoring a dump with `DROP` statements therefore needs `--yes` or `confirm_destructive = false`. This applies to `mysqldump` (`DROP TABLE IF EXISTS`, on by default) and `pg_dump --clean`.
- `--yes` confirms every destructive statement for the run, in either mode, and never lifts read-only. The flag belongs to the non-interactive spec.
- The confirmer is injected as a function. `safety` does not import `tui`. The REPL's Confirmer is repl's inline `y/N` prompt (a second Bubble Tea program cannot run inside the REPL's); `tui.Confirm`, wrapped to this signature by `cmd/dbcli`, is the non-interactive TTY Confirmer. Amended for `SPEC-repl.md` and `SPEC-non-interactive.md`.
- `config.Settings` gains `ConfirmDestructive bool`, from the `[main]` key `confirm_destructive` already in `SPEC-config.md` (default `true`). No profile override, environment variable or flag in v1. This is an amendment to `SPEC-config.md`.
- `read_only` is one-way (approved). Any layer that sets `true` wins, so `DBCLI_READ_ONLY=false`, `--read-only=false`, and a profile with `read_only = false` cannot clear a `true` from another layer. This amends the precedence rule in `SPEC-config.md`.
- Meta lines and open statements are never checked as SQL, and `execute` never sends them.
- The dependency row for `safety` drops `connection`, because `safety` needs only the settings and the dialect. This amends the capability map in `SPEC.md` (approved).

## Open Questions

None. The four questions from the first draft were answered and are recorded above: no terminal refuses unless `--yes`; `read_only` is one-way; the destructive check is token-based in `safety`; `connection` is dropped from the dependencies.
