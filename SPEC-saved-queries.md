# Spec: saved-queries (module id `saved-queries`, package `internal/saved`)

Part of `SPEC.md`. Depends on: `config` (the `[named_queries]` table), `repl` (the `MetaHandler`, `MetaResult` and `Session` types), `sqllex` (tokens and splitting), `output` (`EscapeText`). Used by: `cmd/dbcli`, which chains the handler before the meta-commands handler (`repl.Chain(saved, meta)`) and, in batch, tries `Batch` first, then meta's, then reports `unknown command` (`non-interactive` `Meta` hook). Its help lines are passed to meta's `\?` by `cmd/dbcli`. `repl` does not import this package.

## Objective

Let a user keep SQL under a short name and run it later, with positional arguments: `\ns top SELECT * FROM t ORDER BY n DESC LIMIT $1`, then `\n top 5`. The saved text is only a source of SQL. What it produces is split with `sqllex.Env{Dialect}` and every statement goes through `Runner` as if typed, so read-only mode and destructive confirmation apply exactly as for typed SQL.

"Favorites" (pgcli) and "named queries" (mycli) are the same feature here. dbcli has one name for it: saved queries, stored in `[named_queries]`.

Success looks like: `\ns top SELECT ... LIMIT $1` then `\n top 5` yields `RunSQL = "SELECT ... LIMIT 5"`; `\n top` (missing argument) sends nothing and says `query top takes 1 argument, got 0`; a saved `DELETE FROM t` still asks for confirmation when run; `config.toml.bak` exists after the first save and other tables are unchanged.

## Scope

In: the commands `\n`, `\n <name> [args]`, `\ns`, `\ns!`, `\nd`; name rules; parsing the text and the arguments; `$1` to `$9` substitution; reading and writing the table through `config`; the interactive handler and the batch adapter.

Out, on purpose:

- Sending SQL, checking it, confirming it, history. The REPL (or the batch loop) does these when it runs `RunSQL`. This package imports neither `execute` nor `safety`, and a test checks that on direct imports (see Testing Strategy).
- Completion of saved names. `// shortcut: the completer does not offer saved names, add a Names() source to completion when a user asks.`
- Per-profile or per-driver sets. There is one global table. A saved query that names tables the current database lacks fails at the server like any typed query.
- A query editor, saving the REPL buffer, import and export. A multi-line saved text is possible only by editing the config file by hand (see Persistence).
- A check that saved text holds no meta line, separate from `ErrNotSQL` (see Query text).
- Locks between two dbcli processes (see Persistence).

## Tech Stack

- Go standard library, plus `config`, `repl`, `sqllex`.
- No new dependency. File locking is not used (it would need an OS-specific package or a new dependency; see Open Questions).

## Design

```go
package saved

// Store is the config module's named-table read and write, seen through a small interface
// so tests can fake it. cmd/dbcli adapts config.ReadTable and config.WriteTable (path bound).
type Store interface {
	// Load returns the whole [named_queries] table. A missing table or file is an empty map.
	Load() (map[string]string, error)
	// Save replaces the whole table. backedUp is true when this call made config.toml.bak.
	Save(map[string]string) (backedUp bool, err error)
}

// Handler implements repl.MetaHandler. Session may be nil (batch).
type Handler struct{ /* unexported: store, dialect */ }

// New builds a handler. dialect is sqllex.DialectFor(settings.Driver).
func New(store Store, dialect sqllex.Dialect) *Handler

func (h *Handler) Run(ctx context.Context, line string, s *repl.Session, out io.Writer) (repl.MetaResult, bool, error)

// HelpLines are the \? lines for the commands below; cmd/dbcli passes them to meta's Deps.ExtraHelp.
func HelpLines() []string

// Batch is the batch adapter. runSQL is the text to run, split and run by the caller through
// Runner; handled is false when line is not a saved-query command, so cmd/dbcli can try meta.
// Only `\n <name> [args]` is supported; `\n`, `\ns`, `\ns!` and `\nd` return an error (see
// Batch). Notices (the "Backed up" line) go to stderr; w is unused (no result text here).
func (h *Handler) Batch(ctx context.Context, line string, w io.Writer, stderr io.Writer) (quit bool, runSQL string, handled bool, err error)
```

### Commands

The first word of the line decides. `handled` is false for any other word, including `\nx` and `\N`.

| Line | Effect |
|---|---|
| `\n` | List (result text in `out`): one line per query, sorted by name: `<name>  <first line, at most 60 runes, then "...">`, with name and first line passed through `output.EscapeText`. With none: `No saved queries. Save one with \ns <name> <query>`. |
| `\n <name> [args]` | Run (below). |
| `\ns <name> <query>` | Save. Error `query <name> exists, use \ns! <name> <query> to replace it` when the name exists. Nothing is written. |
| `\ns! <name> <query>` | Save, replacing an existing name. Notice `Replaced <name>` or `Saved <name>`. |
| `\nd <name>` | Delete. Notice `Deleted <name>`. Error `no saved query <name>` when absent. No confirmation: `config.toml.bak` is the only undo, and it holds the file as it was before dbcli's first write. |

A missing or extra word gives a usage line (`usage: \ns <name> <query>`), and nothing is written. Every confirmation or status line ("Saved", "Replaced", "Deleted", the backup line, "Running saved query") is `MetaResult.Notice` (`SPEC-repl.md`): shown dim in the terminal, never in the `\o` file or the viewer. In batch it is written to `stderr`. `out` carries only the `\n` list. The `\n` family is handled here first (`Chain(saved, meta)`); meta never claims it. Names in errors are escaped with `output.EscapeText`.

### Names

- A name matches `[A-Za-z0-9_-]{1,64}`, case-sensitive. These are TOML bare-key characters, so the key is written without quotes.
- A name outside the rule is an error on save and on delete: `invalid name "<name>": use letters, digits, _ and - (1 to 64 characters)`. Nothing is written.
- A key that is already in the file and breaks the rule (hand-edited, a quoted TOML key such as `"my query"`) is listed with the suffix `(unusable name, rename it in the config file)`. Run and delete refuse it, because the line parser cannot spell it.
- The command words `s`, `d` and `s!` are not reserved: `\n s` runs a query named `s`, because `\ns` is a different first word.

### Query text (save)

- The text is the rest of the line after the name, with leading spaces dropped and trailing spaces and `\r` removed. Nothing else is unquoted or unescaped: quotes are SQL quotes. A meta line is one line, so typed text is one line.
- A trailing `;` is kept as typed. `sqllex` accepts a statement with or without it. A trailing `\G` is kept too, so `\n top` can show vertical output.
- Several statements are allowed: `\ns two SELECT 1; SELECT 2`. When run, the REPL stops at the first failure (`SPEC-repl.md`, Submitting).
- The text is checked by `sqllex.NewSplitter` on save and on run. It is refused when it yields no statement (empty, or only comments) or a statement is `Open` (unterminated string, comment or block). There is no separate meta-in-text check: a `Meta` piece (text starting with `\`, a line starting with `\`, a `DELIMITER` line) is refused when run, by `execute`/`safety` with `safety.ErrNotSQL`, exactly as for any script statement. That blocks `\n a` inside `b`, `\o file`, `\c ...`, since `RunSQL` never reaches a meta handler (`SPEC-repl.md`).
- A placeholder that is not `$1` to `$9` (see below) is refused on save.
- The text is stored as a TOML basic string. Multi-line text exists only when written by hand into the config file. It runs as saved. The list shows its first line.
- Saved text can hold secrets (a literal password in a `CREATE USER`). The history rule that skips `PASSWORD`, `PASSWD`, `IDENTIFIED` applies to the typed `\ns` line like any input. `// shortcut: the config file holds saved text in clear, with the permissions the user gave it. Warn or encrypt when a user asks.`

### Running

1. Load the table. Look up the name. Absent: `no saved query <name>` and nothing is sent.
2. Split the arguments (below). Substitute (below). Any error here stops before anything is returned.
3. Validate the result with the splitter rules above (no `Open`, at least one statement). An argument can turn the text into a backslash line (`$1` as the whole text with the argument `\c db`); that is not checked here: the line becomes a `Meta` statement, and `Runner` refuses it with `ErrNotSQL`.
4. Set `MetaResult.Notice` to `Running saved query <name>` (interactive only; the batch adapter writes none). The SQL text is **not** printed. Typed arguments are not printed either.
5. Return `MetaResult{RunSQL: text, Notice: ...}`. In both modes the caller then splits it with `Env{Dialect}` and sends every statement through `Runner` as typed (so `safety.Check` per statement, a `Meta` statement gets `ErrNotSQL`), and it is not recorded in history (`SPEC-repl.md`). The `\n top 5` line itself is history like any meta line.

Failures from the server show the server's message through `execute`, which never contains statement text (`SPEC-safety.md`). So the text stays out of the screen unless the user lists it.

### Arguments

The argument string is the rest of the line after the name. One trailing unquoted, unescaped `;` (after trailing spaces) ends the line and is dropped before the command word is read, as for meta commands: `\n top 5;` passes `5`, `\n top;` runs `top`, `\n;` lists and `\nd a;` deletes `a`. `"5;"` and `5\;` keep it. `\ns` and `\ns!` keep it, because their text is SQL (below). It is split shell-like, into words:

- Words are separated by spaces and tabs.
- `'...'` keeps everything inside literally (no escapes). `"..."` keeps everything inside, and `\"` and `\\` are the only escapes. A backslash outside quotes escapes the next character. Quotes are removed from the value.
- An unterminated quote is an error: `unterminated quote in arguments`.
- An empty quoted word (`""`) is an argument with an empty value.

A value is inserted as text, exactly like typing it. It is not quoted or escaped for SQL. To pass a string literal, quote it twice: `\n find "'alice'"`. `// shortcut: no automatic SQL quoting of arguments, same as mycli. Add a $1s style (quoted) form when a user asks.`

### Substitution

`Substitute(text string, args []string, d sqllex.Dialect) (string, error)` is a pure function.

1. `sqllex.Tokenize(text, d)`. The byte ranges of every token of kind `String`, `Comment` and `QuotedIdent`, and of an `Error` token, are **protected**: nothing in them is read or replaced. For PostgreSQL this includes a `$tag$ ... $tag$` body, so a `$1` inside a function body is left alone. A MySQL `ExecComment` is code and is **not** protected, so `/*!50000 LIMIT $1 */` is replaced.
2. Scan the raw text outside protected ranges for `$`. A `$` is a placeholder start when the byte before it is not a letter, digit, `_` or `$`, and a run of digits follows it.
3. The maximal digit run decides: one digit `1` to `9` is a placeholder (unless a letter or `_` follows it, in which case it is left alone, as in `$1x`); `$0`, a run of two or more digits (`$10`) or a run with a leading zero is an error: `placeholder $10 is not supported, use $1 to $9`. A `$` with no digit is left alone, so `$$` and `$tag$` (the lexer owns them) are not touched.
4. `n` is the highest placeholder found, or 0. The argument count must equal `n`. Otherwise the error is `query <name> takes <n> argument(s), got <k>`. With `n = 0` and any argument, that same error applies (`takes 0 arguments`). Gaps are allowed: `$3` alone needs three arguments (`$1` and `$2` are then unused but still required, so the call shape is stable).
5. Each placeholder is replaced by its argument in one pass. Replaced text is not scanned again, so an argument `$2` stays `$2`. The same `$1` may appear more than once.
6. No escape form exists. A literal `$1` in code outside a string cannot be saved. It is not valid in the simple query path anyway, since dbcli sends no bind values. `// shortcut: no \$1 escape, add one when a saved query must keep a literal $1 in code.`

Placeholders work the same in every dialect, including PostgreSQL, where `$1` is a native bind marker. dbcli sends statements as text, so a saved query that needs the bind marker cannot exist (the server would reject it for lack of a value).

### Injection and safety

An argument is trusted like typed SQL: the user can type any SQL anyway, and the saved text is the user's own. An argument can add statements (`5; DELETE FROM t`). That is allowed, and every statement is split and checked on its own by `execute` and `safety`. A saved query has no special path: with `read_only`, a saved write is `ErrReadOnly`; a saved `DELETE FROM t` asks `Run DELETE?` every time; `--yes` behaves as for typed SQL. `saved` never calls `execute`, `safety` or a driver.

### Persistence

- Reads and writes go only through `Store`, backed by the `config` module's named-table calls. This package does not parse TOML and does not know the file path.
- **Read on every command.** `\n`, `\ns`, `\ns!`, `\nd` and every run call `Load` first. The table is small, the user may edit the file or another session may save, and a session cache would show stale names. The cost is one small file read per command. Nothing is kept between commands.
- **Write.** `Save` receives the full table: the freshly loaded map with the one change. Before the first write, `config` copies the existing file to `config.toml.bak`. When `Save` reports `backedUp`, this package adds one line to the Notice: `Backed up config.toml to config.toml.bak` (the old text, which said comments are not kept, changed 2026-12-09 when `WriteTable` started keeping them).
- **Missing file.** `Load` gives an empty list. `Save` creates the file and its directory, with no `.bak` (there is nothing to copy). When the path came from `--config` or `DBCLI_CONFIG` and does not exist, `config` returns an error and nothing is created, so a mistyped path is not turned into a file.
- **Read-only or unwritable file or directory.** `Save` returns an error naming the path (a read-only file is refused even in a writable directory); the REPL prints `ERROR: ...`; nothing is saved and the session goes on. A failed `Load` (syntax error, a non-string value under `[named_queries]`) is an error naming the file and key, and nothing is run or written.
- **Two sessions.** Last write wins, with no lock. Each command reads then writes within milliseconds, so the loss window is one other session's save in that moment. `// shortcut: no lock and no merge, so two saves at the same instant can drop one. Add a lock file when a user reports lost queries.`
- Another table, a profile or a comment: not touched by this package. `config` keeps other tables' values; comments are lost on write (decided in `SPEC.md`).

### Batch

`dbcli -c '\n top 5'` and a script line `\n top 5` are supported, because a saved query is useful in scripts. `Batch` returns `runSQL` after the same lookup, substitution and validation; it writes no `Running saved query` line, because stdout may be `csv` or `json`; the "Backed up" notice cannot occur (batch never writes). The batch loop splits `runSQL` with `Env{Dialect}` and runs each statement through its own `Runner` (so safety and `--yes` apply as for typed SQL, and a `Meta` statement is refused with `ErrNotSQL`; `SPEC-non-interactive.md`). `handled` is false for any other command word, so `cmd/dbcli` tries meta next.

Batch changes no interactive state, but it would write a config file from a script, so `\n` (the list), `\ns`, `\ns!` and `\nd` are errors there: `ERROR: line N: \ns is not available in batch mode`. `// shortcut: batch runs saved queries but cannot list or edit them, allow the list when a script needs it.` Notices (none in practice) go to `stderr`.

## Commands

```
go test ./internal/saved/...
go test ./internal/saved/... -cover
go vet ./internal/saved/...
gofmt -l internal/saved
go list -f '{{.Imports}}' ./internal/saved | grep -E 'internal/(execute|safety|connection)'   # direct imports only; must print nothing
```

## Project Structure

```
internal/saved/saved.go         Store, Handler, New, Run, Batch, HelpLines, command parsing, list, save, delete
internal/saved/args.go          splitArgs (shell-like words)
internal/saved/substitute.go    Substitute, protected ranges, the $n rule, placeholder validation
internal/saved/validate.go      name rule, text checks (no Open, not empty)
internal/saved/saved_test.go    commands against a fake Store
internal/saved/substitute_test.go  table-driven parse and substitution
internal/saved/integration_test.go  real temp config file, .bak, safety through a fake runner
```

## Code Style

```go
func Substitute(text string, args []string, d sqllex.Dialect) (string, error) {
	prot := protectedRanges(sqllex.Tokenize(text, d)) // String, Comment, QuotedIdent, Error
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if n, w, ok := placeholderAt(text, i, prot); ok { // n in 1..9, w bytes long
			b.WriteString(args[n-1])
			i += w - 1
			continue
		}
		b.WriteByte(text[i])
	}
	return b.String(), nil // arity is checked before this loop
}
```

Errors name the query, the count and the rule. They never contain the saved text or an argument value.

## Testing Strategy

- Target: at least 85% statement coverage for `internal/saved`. No network, no database, runs on Linux, macOS and Windows.
- **Table-driven `Substitute`** (text, dialect, args, expected text or error). Cases: `$1` in code (all dialects); `'a$1'` and `"a$1"` (MySQL, string; Postgres, identifier) left alone; `-- $1`, `/* $1 */`, `# $1` (MySQL) left alone; PostgreSQL `$$ SELECT $1 $$` and `$f$ ... $1 ... $f$` left alone while a `$1` after the body is replaced; MySQL `/*!50000 LIMIT $1 */` replaced; `$10` and `$0` and `$01` errors; `$1x` and `a$1` left alone; `$$` and `$tag$` untouched; the same `$1` twice; `$3` alone requires three arguments; `$2` inside an argument value is not expanded; an empty argument; an argument containing `;`, a quote and a newline-free backslash; missing, extra and zero-placeholder-with-argument errors that name the count; the error text contains neither the text nor an argument.
- **Table-driven `splitArgs`:** plain words, tabs, `'a b'`, `"a b"`, `"a\"b"`, `\ x`, `''`, `a'b c'd`, unterminated `'` and `"`, trailing backslash.
- **Table-driven commands against a fake `Store`:** list (empty, sorted, first line only, truncation at 60 runes, an unusable key marked); save (new, existing refused with the `\ns!` hint and no `Save` call, `\ns!` replaces, invalid name, empty text, only a comment, open string, a `$10` text, a multi-statement text; a `\q` text and a `DELIMITER` line are saved without a meta-in-text error); delete (present, absent); unknown first word gives `handled == false`; run (not found; text and result; the Notice holds `Running saved query <name>` and neither the SQL nor an argument; a `$1` whole-text with the argument `\c db` returns that text as `RunSQL`, and the pipeline test below shows `ErrNotSQL`); list output escapes a name with an ESC byte (`EscapeText`); confirmations (`Saved`, `Replaced`, `Deleted`, backup line) are in `Notice`, not in `out`; `Load` and `Save` errors pass through and nothing runs.
- **Backup line:** the fake reports `backedUp = true` on the first save and false on the second; the line is in the Notice once.
- **Batch:** `Batch` runs a saved query with no echo and `handled == true`; `\n`, `\ns`, `\ns!`, `\nd` return the batch-mode error; an unrelated line (including `\dt` and `\nx`) gives `handled == false` and no error.
- **Integration with a real temp config file** (`t.TempDir`, the real `config` calls): a file with a comment, `[main]` and `[profile.x]` tables. After `\ns`, `config.toml.bak` exists and equals the original bytes, `[main]` and `[profile.x]` values re-read the same, and the named query reads back. A second save makes no second backup line. A file that is read-only (skipped on Windows) fails with an error naming the path and leaves the file as it was. A missing default file is created; a missing `--config` path is not.
- **Safety through the pipeline:** a test pipeline takes `RunSQL`, splits it with `sqllex`, and runs each statement through `execute` with the wrapper driver that counts calls (as in `SPEC-execute.md`) and `safety.New` with a fake confirmer. A saved `DELETE FROM t` records no call on `no` and one call on `yes`; with `read_only` a saved `INSERT` records no call and the confirmer is not asked; a saved `SELECT` records one call and no confirmer call; an argument `5; DROP TABLE t` produces two statements, with the second asking; a `$1` whole-text with the argument `\c db` gives a statement the runner refuses with `ErrNotSQL`. (If the `execute` fake is not importable from this package, a test-local runner that calls `safety.Guard.Check` then counts is used, and the full chain is covered by the `cmd/dbcli` test.)
- **Dependency check:** `go list -f '{{.Imports}}' ./internal/saved` (direct imports only; transitive ones through `repl` are fine) shows neither `execute`, `safety` nor `connection` (run as a test).

## Boundaries

- **Always:** return SQL through `MetaResult.RunSQL` or `Batch`, never run it here; re-read the table before every command and before every write; put every confirmation in `Notice`; escape names with `output.EscapeText`; name only counts, names and rules in errors.
- **Ask first:** printing the saved SQL on run; a cache of the table; a lock; a second table or file; any argument syntax other than `$1` to `$9`. (Saved names in the completer: decided 2026-12-09, `Handler.Names`, see `SPEC-completion.md`.)
- **Never:** import `execute`, `safety` or a driver; route `RunSQL` to a meta handler; call a driver; skip `safety` for saved text; parse or write TOML here; write to any table other than `[named_queries]`; print or log a statement's text or an argument value in an error; overwrite a name without `\ns!`.

## Success Criteria

1. `\ns top SELECT * FROM t LIMIT $1` then `\n top 5` returns `RunSQL = "SELECT * FROM t LIMIT 5"` and the Notice `Running saved query top`, not the SQL.
2. Placeholders inside strings, comments, quoted identifiers and PostgreSQL dollar-quote bodies are not replaced; one inside a MySQL executable comment is. `$0` and `$10` are errors on save and on run.
3. A wrong argument count sends nothing and says `query top takes N argument(s), got K`.
4. `\ns` on an existing name changes nothing and names `\ns!`; `\ns!` replaces.
5. A name outside `[A-Za-z0-9_-]{1,64}` is refused on save; a saved text or substituted result that holds a backslash command is not run: the runner refuses it with `ErrNotSQL`.
6. After the first save, `config.toml.bak` equals the pre-write file, one line says so, other tables' values are unchanged.
7. A saved destructive statement asks before running; a saved write under `read_only` never reaches the driver; the direct-import check shows no `execute` or `safety`.
8. `dbcli -c '\n top 5'` runs the query and prints no extra line; `\ns` there is an error; `\dt` gives `handled == false`.
9. Coverage of `internal/saved` is at least 85%.

## Spikes

None for this module. It relies on `SPEC-sqllex.md` (applied: dollar-quote bodies are one `String` token) and on the `config` table calls; a test of each fails first if the other module differs.

## Decisions

- Favorites and named queries are one feature, one table `[named_queries]`, one global scope.
- `\ns` refuses to overwrite and `\ns!` replaces. A silent overwrite would lose a query with no `.bak` to recover it after the first write.
- Saved text is never echoed on run, and the list shows only the first line. Saved text can hold secrets, and a run line in a shared terminal or a log should not.
- Substitution is textual on `sqllex` token ranges, so strings, comments, quoted identifiers and dollar-quote bodies are safe, and no argument is SQL-quoted for the user (mycli behaviour).
- The result goes through the normal pipeline. Saved queries have no path of their own to the driver, and no way to bypass `safety`.
- `RunSQL` is split and run through `Runner` in both modes and never reaches a meta handler; a saved text or result with a backslash line is refused by `execute`/`safety` with `ErrNotSQL`, so a saved query cannot call `\o`, `\c` or another `\n`. No recursion exists, and no separate check duplicates `ErrNotSQL`.
- Every status line is `MetaResult.Notice` (stderr in batch). The dependency check counts direct imports, since `repl` may pull `execute` transitively.
- Amended for `SPEC-meta-commands.md`: saved's commands run first (`Chain(saved, meta)`), meta never claims them, and `\?` lists them through `HelpLines`. Amended for `SPEC-output.md`: names and first lines use `EscapeText`.
- The table is re-read on every command, and the write replaces the table. Last write wins; no lock.
- Batch runs a saved query and nothing else of this module.

## Required amendments to other specs

Approved by the user in the merge review; each editor applied its own file.

- `SPEC-config.md`, `[named_queries]`: applied. `ReadTable` and `WriteTable` with the stated rules (missing default file reads empty, a non-string value is an error naming file, table and key, `WriteTable` creates a missing default file 0600 and directory 0700 with no `.bak`, a missing `--config` path is an error and never created, `backedUp` only when this call made the `.bak`, the `.bak` is made on the first write of each process and overwrites an older one).
- `SPEC-non-interactive.md`, `Meta` type and Run loop: applied, changed. `Meta` is `(quit bool, runSQL string, err error)`; both adapters (`saved.Batch`, `meta.Batch`) return `(quit, runSQL, handled, err)` and `cmd/dbcli` composes saved, then meta, then `unknown command`. A non-empty `runSQL` is split with `Env{Dialect}` and each statement goes through `Runner` (`ErrNotSQL` for a Meta line), stopping at the first error with exit 1, naming the meta line.
- `SPEC-repl.md`, Submitting step 4: changed. Dropped as a separate rule ("`ERROR: saved text must be SQL`"): `RunSQL` is split and run through `Runner` and never routed to `Backend.Meta`; `ErrNotSQL` is the only error. Also applied there: `MetaResult.Notice` and the Chain order `Chain(saved, meta)`.
- `SPEC-sqllex.md`, Tokens: applied (dollar-quote body is one `String` token, exact byte ranges).
- `SPEC-meta-commands.md`: applied, so meta never handles `\n`, `\ns`, `\ns!`, `\nd`, and lists saved's commands in `\?` through `ExtraHelp`.

## Open Questions

None. All were answered with the recommended option on 2026-12-09: arguments inserted as typed text; overwrite needs `\ns!`; batch allows run only; no lock, last write wins; saved text stays in `config.toml`.
