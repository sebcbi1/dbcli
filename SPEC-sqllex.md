# Spec: sqllex (module id `sqllex`)

Part of `SPEC.md`. Depends on: nothing (stdlib only). Used by: `safety` (classification), `execute` (splitting), `repl` and `non-interactive` (splitting, completeness), `completion` (context), `highlighting` (tokens), `meta-commands` (the meta lines it returns).

## Objective

Understand SQL text well enough to split it into statements, classify each statement, and tokenize it for colour and completion. It never talks to a database and never validates SQL: a statement the server would reject is still split and classified.

Success looks like: `SELECT 1; DELETE FROM t` splits into two statements; `WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d` is classified as a write; a `;` inside a PostgreSQL `$$` body or a SQLite trigger `BEGIN ... END` does not split; `dbcli < dump.sql` runs the `/*!...*/` statements that mysqldump writes; and a 10 MB script splits in well under a second.

## Scope

`sqllex` is a guard and a convenience, not the only protection. Read-only mode has two layers:

1. **The server** enforces read-only for the session (`default_transaction_read_only` on PostgreSQL, `SET SESSION TRANSACTION READ ONLY` on MySQL, `mode=ro` on SQLite; see the driver specs).
2. **`sqllex`** classifies statements that could lift that setting, or write, so `safety` can refuse them before they reach the server. The approved driver specs already say that a user can lift the PostgreSQL and MySQL settings, which is why this layer exists.

The server stays the authority for everything `Classify` calls a read. `execute` sends exactly one `Stmt` per driver call. The guard holds only if the driver rejects a second statement in one call (spike 1).

## Tech Stack

- Go standard library only (`unicode`, `unicode/utf8`, `io`, `strings`).
- Hand-written lexer. No SQL parser library. Full parsers are large and bound to one dialect, and dbcli needs only the lexical facts below.

## Design

### Dialects and environment

```go
type Dialect int // Generic, Postgres, MySQL, SQLite

// DialectFor maps a connection driver name to a dialect. Unknown names give Generic.
func DialectFor(driverName string) Dialect

// Env is what the text alone cannot tell the lexer: the dialect, and the terminator set
// by a MySQL DELIMITER line typed earlier in the session.
type Env struct {
	Dialect    Dialect
	Terminator string // "" means ";"
}
```

The REPL stores an `Env` for the session and passes it to every call. `Splitter.Env()` returns the `Env` after the statements read so far, with any `DELIMITER` applied.

Differences the lexer honours:

| Feature | Generic | Postgres | MySQL | SQLite |
|---|---|---|---|---|
| `'...'` strings | `''` escape, no backslash | same; `E'...'` has backslash escapes | backslash escapes | `''` escape only |
| `"..."` | identifier | identifier | string | identifier |
| `` `...` `` | identifier | identifier (tolerated) | identifier | identifier |
| `[...]` | none | none (array subscript) | none | identifier |
| `$tag$ ... $tag$` | none | dollar-quoted body | none | none |
| `/* */` | not nested | nested | not nested | not nested |
| `#` to end of line | none | none | comment | none |
| `/*! ... */`, `/*M! ... */` | none | none | executable comment | none |
| `@name`, `:name` | none | none (`@` is an operator) | parameter | parameter |
| `$` + digits (`$1`, `$10`) | `Param` | `Param` | `Param` | `Param` |
| `DELIMITER x` line | none | none | changes the terminator | none |

`--` starts a comment in every dialect. In MySQL it must be followed by a space or control character, as the server requires.

### Tokens

```go
type Kind int // Space, Comment, ExecComment, Keyword, Word, QuotedIdent, String, Number, Param, Op, Punct, Error

type Token struct {
	Kind Kind
	Text string
	Pos  int // byte offset in the source
}

// Tokenize returns every token, including spaces and comments, so the concatenation of
// Text equals the source. An unterminated string or comment is a single Error token.
func Tokenize(src string, d Dialect) []Token

// Tokens yields the tokens of Tokenize one at a time, without building the slice.
// Callers that only range over the tokens use it (highlighting, classify, safety, saved).
func Tokens(src string, d Dialect) iter.Seq[Token]
```

- `ExecComment` (MySQL only): `/*!` or `/*M!`, optional version digits, the body, and `*/`. It is code for the server, not a comment, so it is never empty.
- `Keyword`: a `Word` found in the built-in keyword set. The set is shared by all dialects (a shortcut, recorded in the code: `// shortcut: one keyword set for all dialects, add per-dialect lists when a user sees a wrong colour`).
- `$tag$ ... $tag$` (PostgreSQL) is one token of kind `String`, from the opening tag to the closing tag (an unterminated one is an `Error` token). A tag is empty or starts with a letter or underscore, so `$1` is never a tag; `$` followed by digits is one `Param` token in every dialect. `Pos` plus `len(Text)` give the exact byte range of every token, so a caller can protect ranges by kind. (Added for `SPEC-saved-queries.md`.)
- `\` is never merged into a run of operator characters: it always starts its own `Op` token, so `\dt` is `Op("\")` then `Word("dt")`. A test pins it. (Added for `SPEC-highlighting.md`.)
- `IsKeyword` is exported, so a caller can ask about a word that is not in any source text:

```go
// IsKeyword reports whether word (ASCII letters in any case) is in the shared keyword set.
// It folds ASCII only, as PostgreSQL does for keywords, and allocates nothing.
func IsKeyword(word string) bool
```

- Punctuation `( ) , ; . [ ] { }` is one token each. A run of operator characters (`+ - * / < > = ~ ! @ # % ^ & |`) is one `Op` token, after the comment starts are checked.

### Splitting

```go
type Stmt struct {
	Text         string
	Start, End   int  // byte offsets in the source
	Meta         bool // a backslash line or a DELIMITER line; Text is the whole line; never sent to a server
	Vertical     bool // ended by \G or \gx (vertical output requested)
	Unterminated bool // end of input reached without a terminator; the statement is still runnable
	Open         bool // a string, comment or block is still open at end of input; refuse to run it
}

// Splitter reads statements one at a time. It keeps one statement in memory, and
// bounded lookahead (at most 64 bytes, for a dollar-quote tag), never the whole input.
type Splitter struct{ /* unexported */ }

func NewSplitter(r io.Reader, env Env) *Splitter
// NewStringSplitter splits text already in memory in place: no reader, no read buffer, and
// statement texts are substrings of src (NewSplitter copies each, so a short statement does
// not keep its read buffer alive). The editor buffer, saved text and ContextAt use it.
func NewStringSplitter(src string, env Env) *Splitter
// Next returns the next statement, or io.EOF after the last one. Statements that hold
// only spaces or comments are skipped.
func (s *Splitter) Next() (Stmt, error)
// Env returns the environment after the statements read so far.
func (s *Splitter) Env() Env
```

Rules:

1. **Terminators.** At depth 0, outside strings, identifiers and comments, the terminator ends a statement. The terminator is `;` unless a MySQL `DELIMITER x` line changed it (`DELIMITER //` makes `//` the terminator, and `DELIMITER ;` restores it). The terminator is matched before token rules, so a multi-character terminator works.
2. **psql-style terminators.** `\g`, `\G` and `\gx` end a statement at depth 0 when they are followed only by spaces and then the end of the line or the end of input. `\G` and `\gx` set `Vertical`. Arguments such as `\g file` are not parsed here and stay in the text (`// shortcut: \g with a file argument is deferred to meta-commands`).
3. **Blocks.** Block tracking is on only for two forms, and only in the dialect that has them:
   - SQLite, `CREATE [TEMP] TRIGGER`: `BEGIN` opens a block. `CASE` opens a nested one. Each `END` closes one.
   - PostgreSQL, `CREATE [OR REPLACE] FUNCTION` or `PROCEDURE`: `BEGIN ATOMIC` opens a block, with the same `CASE` and `END` nesting.
   A `;` inside a block does not split. Nothing else opens a block, so MySQL `BEGIN ... END` procedures (with `END IF`, `END LOOP` and so on) are not tracked. They rely on `DELIMITER`, as the mysql client does. `// shortcut: block tracking is keyword-based, not a grammar`.
4. **Meta lines.** A line whose first non-space character is `\`, at the start of a statement and outside any string, comment or block, is a `Meta` statement covering that line, to the end of the line: a trailing `;`, `\G` or `\g` stays in its `Text`, and rules 2 and 6 do not apply to it. A `DELIMITER` line in MySQL is a `Meta` statement too. A `\` that is not at the start of a statement and not a terminator is an ordinary `Op` token.
5. **End of input.** Pending text without a terminator is returned with `Unterminated: true`, and it is runnable. This matches `mysql` and `sqlite3`, which run a final statement with no `;`. An open string, comment or block at end of input is returned with `Open: true`, and `execute` refuses it.
6. **`Text` excludes the terminator.** `Stmt.Text` holds the statement without its terminator (`;`, a `DELIMITER` terminator, or `\G`, `\g`, `\gx`), from the first significant character to the last one before the terminator. Comments inside it stay. `execute` sends `Text` unchanged, and `\G` or `//` is not valid SQL for a server. (Added for `SPEC-execute.md`.)
7. **Executable comments.** In MySQL, a statement that contains an `ExecComment` is never empty. Its text is sent unchanged, because the server executes the body.

```go
// Complete reports whether src ends with a finished statement or meta line, so the REPL
// can run it on Enter. False for empty input, an open string, comment or block, and text
// with no terminator.
func Complete(src string, env Env) bool
```

### Classification

```go
type Class int // Empty, Read, Write, Txn, Session

type Info struct {
	Class    Class
	Verb     string // first significant word, upper-case, e.g. "DELETE"; for WITH, the main verb
	HasWhere bool   // a WHERE at the top level of the statement
}

func Classify(stmt string, d Dialect) Info
```

Rules, applied to the first significant word (comments and spaces skipped):

- **Read:** `SELECT` (without a top-level `INTO`), `VALUES`, `TABLE`, `SHOW`, `DESCRIBE`, `DESC`, `EXPLAIN` without `ANALYZE`, `PRAGMA` as below, and `WITH` as below.
- **Write:** `INSERT`, `UPDATE`, `DELETE`, `MERGE`, `REPLACE`, `SELECT ... INTO`, `EXPLAIN ANALYZE`, `COPY`, `CALL`, `DO`, `LOCK`, and every DDL word: `CREATE`, `ALTER`, `DROP`, `TRUNCATE`, `RENAME`, `COMMENT`, `GRANT`, `REVOKE`, `VACUUM`, `REINDEX`, `CLUSTER`, `OPTIMIZE`, `ATTACH`, `DETACH`, `ANALYZE`.
- **Txn:** `BEGIN`, `START` (`START TRANSACTION`), `COMMIT`, `ROLLBACK`, `SAVEPOINT`, `RELEASE`, `END` (SQLite).
- **Session:** `SET`, `RESET`, `USE`, `DISCARD`.
- **Read-only overrides (Write):** any Txn or Session statement whose words include `READ` followed by `WRITE`, or a word that contains `read_only` in any case, or a `RESET` or `DISCARD` word. Covered forms:
  - PostgreSQL: `SET default_transaction_read_only = off`, `SET SESSION default_transaction_read_only = off`, `BEGIN READ WRITE`, `START TRANSACTION READ WRITE`, `SET TRANSACTION READ WRITE`, `SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE`, `RESET ALL`, `DISCARD ALL`.
  - MySQL: `SET SESSION TRANSACTION READ WRITE`, `SET TRANSACTION READ WRITE`, `SET transaction_read_only = 0`, `SET SESSION tx_read_only = 0`.
  - SQLite: `PRAGMA query_only = 0` is covered by the PRAGMA rule below.
  - `SET TRANSACTION READ ONLY` is not an override. It stays Session.
- **`EXPLAIN`:** `ANALYZE` anywhere in the `EXPLAIN` prefix (including `EXPLAIN (ANALYZE)` in PostgreSQL) makes it Write, because it executes the statement.
- **`PRAGMA`:**
  - Any `=` makes it Write.
  - `PRAGMA name(arg)` is Write unless `name` is on the read allowlist: `table_info`, `table_xinfo`, `index_list`, `index_info`, `index_xinfo`, `foreign_key_list`, `database_list`, `collation_list`, `compile_options`, `pragma_list`.
  - A bare `PRAGMA name` is Read.
- **`WITH`:** the main verb is the first top-level keyword among `SELECT`, `INSERT`, `UPDATE`, `DELETE`, `MERGE`, `VALUES`, `TABLE`. The class is Write if `INSERT`, `UPDATE`, `DELETE` or `MERGE` appears at any depth, because a data-modifying CTE such as `WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d` writes. Otherwise the class is Read. `// shortcut: WITH ... FOR UPDATE is classified as a write (safe direction; the server would also reject it in a read-only session)`.
- **Executable comments (MySQL):** if the statement starts with an `ExecComment`, and has nothing else significant, its inner text is classified and that result is returned. If an `ExecComment` appears anywhere else, the class is Write.
- **Unknown verbs are Write.** This is the fail-safe default.
- `HasWhere` looks only at top-level tokens, so a `WHERE` inside a subquery does not count.

`Destructive` (a statement `safety` should confirm) is not decided here. `safety` decides it from tokens, as `SPEC-safety.md` describes: a `DROP` or `TRUNCATE` word, or a `DELETE` or `UPDATE` with no `WHERE` at its own depth, including nested ones. `HasWhere` is unchanged.

### Context for completion

```go
type Context struct {
	Prefix      string   // the word being typed, up to the cursor, without quotes or escapes; "" if none
	PrefixStart int      // byte offset of the first byte of that word, including an opening quote; equals the cursor if there is no prefix
	PrefixQuote rune     // 0, '"', '`' or '[' : the quote the word was opened with
	Qualifier   []string // "a.b.<cursor>" gives ["a", "b"], each part unquoted
	PrevKeyword string   // the last keyword before the prefix in the same statement, upper-case: FROM, JOIN, UPDATE, ON, ...
	InString    bool
	InComment   bool
	StmtStart, StmtEnd int // the statement that contains the cursor
}

// ContextAt describes byte offset off in src. Statements are split first, so context never
// reaches into a previous statement.
func ContextAt(src string, off int, env Env) Context
```

- `StmtEnd` is the end of the statement's text even when the cursor is before it (for an unterminated last statement, `len(src)`), so a caller can read the `FROM` that follows the cursor in `select | from orders`.
- A cursor at or before the start of a statement's terminator belongs to that statement. A cursor after that start belongs to the next one.
- An unterminated quoted identifier at the cursor (`"us` in PostgreSQL or SQLite, `` `us `` in MySQL, `[us` in SQLite) is a quoted prefix: `PrefixQuote` is set and `InString` is false. `Tokenize` still returns it as one `Error` token, and `ContextAt` makes the difference from the dialect. In MySQL `"us` is a string, so `InString` is true. (Added for `SPEC-completion.md`.)

`completion` decides what to suggest from these fields. This module does not know about tables or columns.

## Commands

```
go test ./internal/sqllex/...
go test ./internal/sqllex/... -run xxx -fuzz FuzzSplit -fuzztime 60s
go test ./internal/sqllex/... -run xxx -bench Split -benchmem
```

## Project Structure

```
internal/sqllex/dialect.go     Dialect, DialectFor, Env
internal/sqllex/lexer.go       Tokenize, token kinds, one scanner shared with the Splitter
internal/sqllex/keywords.go    the keyword set (data only) and IsKeyword
internal/sqllex/split.go       Splitter, Complete, terminators, blocks, meta lines
internal/sqllex/classify.go    Classify, Info, Class, the read-only override rules
internal/sqllex/context.go     ContextAt, Context
internal/sqllex/testdata/      corpus: <dialect>/<name>.sql with <name>.want (one line per statement)
```

## Code Style

```go
func (s *Splitter) atTerminator() bool {
	return s.depth == 0 && strings.HasPrefix(s.rest(), s.env.terminator())
}
```

Small functions over one scanner state. No package-level mutable state. The keyword map is built once at init from a literal slice.

## Testing Strategy

- **Table-driven** tests for each rule: quotes with doubled and backslash escapes per dialect; dollar quotes including `$1` after a `$$` body; nested and flat `/* */`; MySQL `#` and `--` comments; `DELIMITER //` and back; `CREATE TRIGGER ... BEGIN ... CASE ... END; END;`; `BEGIN;` as a transaction; PostgreSQL `BEGIN ATOMIC`; a MySQL `BEGIN IF ... END IF; END` procedure with `DELIMITER`; `SELECT 1\G` and `\gx`; `\g file` left in the text.
- **Classification:** one row per verb above, plus every read-only override form listed, `WITH ... DELETE`, `WITH d AS (DELETE ... RETURNING *) SELECT`, `SELECT ... INTO`, `EXPLAIN ANALYZE DELETE`, `EXPLAIN (ANALYZE) SELECT`, `PRAGMA table_info(t)`, `PRAGMA journal_mode(WAL)`, `PRAGMA query_only = 0`, `/*!40014 SET FOREIGN_KEY_CHECKS=0 */`, and an unknown verb.
- **Terminator excluded:** `SELECT 1;`, `SELECT 1 \G`, `SELECT 1 \gx` and a `DELIMITER //` script with `SELECT 1//` give `Text == "SELECT 1"` (rule 6).
- **Tokens added by the completion, highlighting and saved-queries specs:** `\dt` gives `Op("\")`, `Word("dt")`; `$$ a; $$`, `$body$ x $body$` and `$1` after a `$$` body; `$1`, `$10` and `$0` are one `Param` each in every dialect; `$tag$` is never `$1`; an unterminated `$$ ...` is an `Error` token; `IsKeyword("select")` and `IsKeyword("SELECT")` are true, `IsKeyword("orders")` and `IsKeyword("ſelect")` false, and it allocates nothing; `NewStringSplitter` gives the same statements as `NewSplitter` on every split case and in `FuzzSplit`.
- **Context:** multi-byte text before the cursor (`PrefixStart` is a byte offset); `"us`, `` `us `` and `[us` as quoted prefixes in the dialects that have them, and `"us` as a string in MySQL; `a."b` with qualifier `["a"]`; the cursor before, at and after a `;` (statement ownership); `StmtEnd` with the cursor in front of a later `FROM`; a cursor inside a comment and inside a string.
- **Round trip:** for every corpus file, the concatenation of `Tokenize` texts equals the input, and the statements' `Start`/`End` offsets lie inside the source, in order.
- **Streaming:** the splitter fed through a reader one byte at a time returns the same statements as the splitter fed the whole string.
- **Fuzz** (`FuzzSplit`, `FuzzTokenize`): no panic, the round-trip property holds, and streaming equals whole-string splitting.
- **Benchmark:** a 10 MB generated script (mixed statements, strings, comments, blocks) splits in under 1 s on the CI runner. Recorded, not a hard gate, until measured.
  **Measured (T27, dev machine, 16 threads, Go 1.26):** 10 MB of mixed PostgreSQL statements (strings, `$$` bodies, line and block comments) split in 115 ms (91 MB/s, 108 MB allocated per run, 1.27 M allocations).
  **After Q13 (2026-12-09):** reader 91 ms (114 MB/s, 75 MB, 364 K allocations); `NewStringSplitter` 85 ms (122 MB/s, 53 MB, 182 K allocations). Most of what remains is the benchmark's own slice of every statement; the splitter itself reuses its read buffer and upper-cases only the first four words.
- Target: at least 85% statement coverage for this package, set by the user.
- Runs on Linux, macOS and Windows (pure Go, no build tags).

## Boundaries

- **Always:** keep the round-trip property; treat an unknown verb as a write; keep memory per statement, not per script; send every `Stmt` as one driver call.
- **Ask first:** new keywords in the shared set that change colours or completion; new dialects; a parser library; adding a block form.
- **Never:** send a `Meta` statement to a server; make `Classify` the only guard against writes; make a read-only override a Read to fix a bug without a corpus case that shows the bug.

## Success Criteria

1. `SELECT 1; SELECT 2` splits into two statements; `SELECT 'a;b'; SELECT "x;y"` into two.
2. A `;` inside PostgreSQL `$$ ... $$` and `$body$ ... $body$`, a MySQL `DELIMITER //` body, and a SQLite `CREATE TRIGGER ... BEGIN ... END` does not split.
3. `WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d` classifies as Write with verb `SELECT`; `WITH x AS (SELECT 1) SELECT * FROM x` as Read.
4. `DELETE FROM t WHERE id = 1` has `HasWhere == true`; `DELETE FROM t` has `false`; a `WHERE` inside a subquery does not count.
5. `EXPLAIN SELECT 1` is Read; `EXPLAIN ANALYZE DELETE FROM t` is Write.
6. Each read-only override form in the list is Write, and `SET TRANSACTION READ ONLY` is Session.
7. `Complete("SELECT 1;")`, `Complete("SELECT 1\\G")` are true; `Complete("SELECT 1")`, `Complete("SELECT 'a;")` and `Complete("")` are false.
8. `SELECT 1` at end of input is `Unterminated` and runnable; `SELECT 'a` at end of input is `Open` and refused.
9. `dbcli < mysqldump.sql` runs `/*!40014 SET FOREIGN_KEY_CHECKS=0 */;`, which is Session, and never drops it as an empty statement.
10. `DialectFor("postgres")`, `"mysql"`, `"mariadb"` and `"sqlite"` map to the matching dialects; unknown names map to Generic.
11. `\dt` tokenizes as `Op("\")` then `Word("dt")`; a `$tag$ ... $tag$` body is one `String` token; `$1` is one `Param`; `ContextAt` returns `PrefixStart`, `PrefixQuote` and a `StmtEnd` that covers text after the cursor.
12. Round-trip, streaming and fuzz tests pass; the 10 MB benchmark is recorded in the release notes.

## Spikes (block `execute`, not `sqllex`)

1. **One statement per driver call.** The read-only guard is only as strong as the driver's refusal of a second statement in one call. Check for each driver: pgx `Query` in `QueryExecModeExec` rejects `a; b` (the extended protocol does; `QueryExecModeSimpleProtocol` does not, so `SPEC-driver-postgres.md` uses `QueryExecModeExec`). pgx `Exec` with no arguments always uses the simple protocol, whatever the default mode, and accepts `a; b` (a documentation check of `conn.go`; confirm in the spike). `execute` therefore uses `Exec` only for `INSERT`, `UPDATE`, `DELETE`, `MERGE` and `REPLACE`, which `safety` refuses under read-only, and a hidden second statement is still seen by the destructive scan, which reads the whole text; the MySQL `MultiStatements=false` setting; and modernc `Exec` with `;` in the text (whether it runs every statement in the string).

   **Result (T4, modernc v1.64.0):** modernc runs every statement in the string, in both `Exec` and `Query`. The guard for SQLite therefore rests on `execute` sending one `Stmt` per call and, under `read_only`, on `mode=ro`, which SQLite enforces whatever the text holds. `SPEC-safety.md` was not reopened; whether it should be is an open question for the user.

## Decisions

- Own lexer, stdlib only. Resolves the SPEC.md open question on the tokenizer.
- One keyword set for all dialects in v1 (a shortcut, recorded in the code).
- `Classify` errs toward Write. Read-only lifts are Write, so `safety` refuses them in read-only mode.
- Block tracking covers only SQLite `CREATE TRIGGER` and PostgreSQL `CREATE FUNCTION`/`PROCEDURE` with `BEGIN ATOMIC`. MySQL procedures rely on `DELIMITER`.
- MySQL executable comments are code, kept in the statement and classified by their inner verb.
- `DELIMITER`, `\G`, `\gx` and `\g` are handled here, so `repl` and `meta-commands` see one consistent split.
- The `Env` value is passed explicitly, so `DELIMITER` state survives across REPL inputs.
- Amended for the completion, highlighting and saved-queries specs: `\` is always its own `Op`; a PostgreSQL dollar-quote body is one `String` token; `$digits` is a `Param`; `IsKeyword` is exported; `Context` gains `PrefixStart` and `PrefixQuote`; `StmtEnd` covers text after the cursor; an unterminated quoted identifier at the cursor is a quoted prefix in `ContextAt` while `Tokenize` keeps its `Error` token.
- `Destructive` is decided by `safety` from tokens, not from `Verb` and `HasWhere` alone (amended at the request of `SPEC-safety.md`).
- Amended for v2 (2026-12-10): `DialectFor` maps `cockroachdb`, `yugabytedb`, `redshift` to `Postgres`, `tidb` to `MySQL`, and `mssql`/`sqlserver` to a new `MSSQL` dialect (`[bracketed]` names, `@params`, `@@globals`). For `Generic` and `MSSQL`, which have no grammar here, the read-only check is strict: a write word anywhere (not as a function call, not inside a qualified name such as `system.tables`) makes a write, because T-SQL runs `SELECT 1 DELETE FROM t` as two statements and `BEGIN` can open a block or a CQL batch; `EXEC(...)` always counts; a `readonly` setting (ClickHouse) counts as lifting read-only; `EXISTS` is a read verb. `Generic` also reads `$$ ... $$` strings (Snowflake, CQL).

## Open Questions

None. Approval settled the tokenizer (own lexer, stdlib only), and `DELIMITER`, `\G` and `\gx` are in v1 (see Decisions).
