# Spec: completion (module id `completion`)

Part of `SPEC.md`. Depends on: `schema` (`Snapshot`, `Relation`, `Column`), `sqllex` (`Tokenize`, `ContextAt`, `Env`, `Dialect`), and `repl` (the `Completer`, `Completion` and `Item` types it implements). Used by: `cmd/dbcli`, which builds one `*Completer` per `Backend` and puts it in `Backend.Completer`. `repl` does not import this package. Package: `internal/completion`.

## Objective

Given the editor's text and cursor, return what can be typed at the cursor: keywords, relation names, column names, schema names, backslash commands and their arguments. It answers from memory in well under the 10 ms that `SPEC-repl.md` allows, never waits for the schema, never errors, and degrades to keywords when it knows nothing.

Success looks like: with `orders(id, customer_id, total)` and `customers(id, name)` loaded, `select o.|  from orders o` offers `id, customer_id, total`; `select * from cu|` offers `customers`; `select * from orders o join customers c on c.|` offers `customers` columns; `selct` offers nothing wrong; with no snapshot, `sel|` still offers `SELECT`; 5,000 tables x 20 columns answer in under 10 ms.

## Scope

In:

- Statement-start keywords, and clause keywords inside a statement.
- Relation names after `FROM`, `JOIN`, `INTO`, `UPDATE`, `TABLE` and similar, with schema names.
- Column names in the select list, `WHERE`, `ON`, `GROUP BY`, `ORDER BY`, `HAVING`, `SET`, `RETURNING`, `USING (...)` and an `INSERT INTO t (...)` column list, for the relations the statement names, with alias resolution.
- Qualification: `alias.`, `table.`, `schema.`, `schema.table.`.
- Quoting an identifier that needs it, in the dialect's style.
- Backslash command names, and their relation arguments.

Out (v1), each a deliberate limit:

- **Functions, types, operators, sequences, roles.** `schema` does not load them (`SPEC-schema.md` Scope). `// shortcut: no function or type completion, upgrade when schema loads routines and a user asks`.
- **Columns of a CTE or a derived table** (`WITH x AS (select ...)`, `from (select ...) d`): the name is known, its columns are not. `// shortcut: CTE and subquery output columns are not inferred, upgrade by reading the select list of the CTE body`.
- **Per-subquery scope.** The tables of a statement are collected from the whole statement, at every depth, as one flat set. A subquery sees the outer tables and the outer query sees the subquery's tables. `// shortcut: flat per-statement scope, upgrade to per-depth scope when a user reports a wrong column offer`.
- **Database names for `\c <db>`.** `schema` keeps no database list (`\l` is a live `ListDatabases` query), so `\c ` offers nothing. `// shortcut: \c <db> gets no items, upgrade by caching the database list in schema if a user asks`.
- Other MySQL databases (`otherdb.` offers nothing, because the snapshot holds the current database only), session temporary tables (`SPEC-schema.md` Decisions), `*` expansion, usage-based ranking, and history-based completion.
- Disabling the popup (`smart_completion = false`): `repl` handles that. This package always answers when asked.

## Tech Stack

- Go standard library plus `sqllex`, `schema` and `repl`. No new dependency.
- Text matching is on lower-cased strings (`strings.ToLower`) and byte prefixes. No fuzzy-matching library.

## Design

### API

```go
package completion

type MetaCommand struct {
	Name string  // "\dt", with the backslash
	Arg  ArgKind // what follows the name
}
type ArgKind int // ArgNone, ArgRelation, ArgDatabase, ArgFree, ArgSaved
// cmd/dbcli builds []MetaCommand from meta's exported Commands (name, argument kind),
// then adds the saved-query commands (\n, \ns!, \nd as ArgSaved; \ns as ArgFree);
// completion does not import meta or saved. ArgDatabase offers nothing in v1.

type Options struct {
	Dialect   sqllex.Dialect
	Snapshot  func() *schema.Snapshot // schema.Cache.Snapshot; may be nil (keywords only)
	Meta      []MetaCommand           // converted from meta.Commands by cmd/dbcli; may be empty
	Saved     func() []string         // saved.Handler.Names, sorted; may be nil (no names)
}

func New(o Options) *Completer

// Complete implements repl.Completer.
func (c *Completer) Complete(src string, cursor int) repl.Completion
```

`Complete` is safe for concurrent use. It reads the snapshot pointer once per call, so a snapshot swapped mid-call changes nothing. It never returns an error and never panics: a `cursor` past the end, or inside a multi-byte rune, is clamped to the previous rune boundary. When nothing applies it returns `Completion{Start: cursor}` with no items. `Item.Text` and `Item.Detail` are raw names; `repl` escapes them for the popup with `output.EscapeText` and inserts `Text` unescaped.

### Finding the context

1. Clamp `cursor`. If the statement holding the cursor is a meta statement (`sqllex.Stmt.Meta`: its first non-space character is `\` at a statement start), handle it as a backslash line (below).
2. `ctx := sqllex.ContextAt(src, cursor, env)` with `env.Dialect = Options.Dialect` (`Terminator` empty, so the default `;`). If `ctx.InString` or `ctx.InComment`, return no items. This covers `'...'`, `$$...$$`, MySQL `"..."`, `--`, `/* */` and MySQL `#` comments, because `sqllex` already decided what is a string in this dialect.
3. `Start = ctx.PrefixStart`. The replaced span is `[Start, cursor)`, which is the word before the cursor, so text after the cursor in the same word is left alone. `// shortcut: with the cursor inside a word, only the part before the cursor is matched and replaced, and the tail stays; upgrade when repl's Completion gains an End field (not added in v1, see SPEC-repl.md)`.
4. If the statement is longer than 256 KiB, answer with keywords only. `// shortcut: statements over 256 KiB get keywords only to keep the 10 ms bound, upgrade by caching the token slice per statement`.
5. Tokenize `src[ctx.StmtStart:ctx.StmtEnd]` once (`sqllex.Tokenize`) and drop `Space` and `Comment` tokens. This slice is the only per-call allocation besides the result. From it, two things are computed:
   - **Position** (what may go at the cursor), by a backward walk from the prefix, tracking parenthesis depth:
     - No significant token before the prefix: **statement start**.
     - The previous token is `FROM`, `JOIN` (with its `INNER LEFT RIGHT FULL CROSS NATURAL OUTER` modifiers), `INTO`, `UPDATE`, `TABLE`, `TRUNCATE`, `DESCRIBE`, `DESC` (MySQL), `ON` right after `CREATE [UNIQUE] INDEX name`, or a `,` whose clause at the same depth is `FROM`: **relation**.
     - The previous token is a plain word or quoted identifier in a `FROM` or `JOIN` clause (the alias position, for example `from orders |`): **keyword only**.
     - The nearest clause keyword at the same depth is `SELECT`, `WHERE`, `AND`, `OR`, `ON`, `GROUP BY`, `ORDER BY`, `HAVING`, `SET`, `RETURNING`, `USING`, `WHEN`, `THEN`, `ELSE`, or an operator or `,` after one of them: **column**.
     - An unmatched `(` before the prefix: the token before the `(` decides. After `INTO name (` it is a **column** list of that relation; after `USING` or a function name it is **column**; after `IN`, `EXISTS`, `FROM` or a comparison operator the first token inside is a subquery, so the position is **statement start** (keywords); any other `(` is transparent and the outer clause applies.
     - Anything else: **keyword only**.
   - **Scope** (the relations the statement names): every `[schema.]name [[AS] alias]` after `FROM`, `JOIN`, `UPDATE`, `INTO` (and a `,` in a `FROM` list), at any depth. A name followed by `(` is a function or a subquery and adds nothing. An alias is the next word that is not a keyword; `AS` makes it certain. Each name is resolved against the snapshot (below). A name that does not resolve (a CTE, a typo, a table created in an uncommitted transaction) stays in the scope with no columns, so `d.` after it offers nothing rather than something wrong.

6. If `ctx.Qualifier` is not empty, the position is overridden by the qualifier rule (below).

### What is offered

| Position | Sources, in rank order |
|---|---|
| statement start | statement-start keywords of the dialect |
| relation | relations visible by search path; schema names; CTE names of the statement |
| column | columns of the scope relations; aliases and relation names of the scope (as qualifier hints); clause keywords |
| keyword only | clause keywords |
| `schema.` | relations of that schema |
| `x.` | columns of `x` (rule below) |
| `schema.t.` | columns of `schema.t` |
| no snapshot | keywords only; qualifiers and relation positions offer nothing |

- **Relations by search path.** Unqualified relation names are those whose schema is in `Snapshot.SearchPath`; when two search-path schemas hold the same name, only the first is offered, which is `Lookup`'s rule. Relations in other schemas are reached by typing `schema.`, and the schema name itself is offered (`Detail` `schema`), once, only when it is not in the search path. On MySQL and SQLite the search path is one entry, so schema names are not offered and the qualifier `main.` or `<current db>.` works.
- **Qualifier `x.`** resolves `x` in this order: an alias of the scope; a relation of the scope by name; a schema name (then relations of it); a relation by `Lookup` outside the scope (so `select orders.|` works before `from orders` is typed). Two parts `a.b.` resolve to schema `a`, relation `b`.
- **Unqualified column names.** A column name found in exactly one scope relation is offered bare. A name found in two or more is offered once per relation, qualified (`o.id`, `c.id`, using the alias, else the relation name), so the inserted text is never ambiguous.
- **Keywords.** The clause-keyword lists are curated literals in `keywords.go` (about 80 per dialect), not the whole `sqllex` set, so the popup stays useful. They contain the words that follow a relation or an expression: `FROM WHERE JOIN LEFT ON GROUP BY ORDER BY LIMIT AS AND OR NOT IN IS NULL LIKE BETWEEN ASC DESC UNION ALL DISTINCT CASE WHEN THEN ELSE END` and so on, plus dialect words (`ILIKE`, `RETURNING` on PostgreSQL and SQLite; `STRAIGHT_JOIN` on MySQL). Statement-start lists hold the verbs, with the dialect's own: `COPY DO` (PostgreSQL), `USE DESCRIBE CALL` (MySQL), `PRAGMA ATTACH DETACH` (SQLite).
- **Backslash lines** (statement text starts with `\`): while the cursor is inside the first word, offer `Options.Meta` names whose text starts with what is typed, case-sensitive (`\d` is not `\D`), `Start` at the backslash, `Detail` `command`. After the first word, the word's `ArgKind` decides: `ArgRelation` offers relations as in the relation position (a `schema.` prefix works), `ArgSaved` offers, for the first argument only, the names from `Options.Saved` (`saved.Handler.Names`: sorted, read from the config file once at connect, and then kept current by each saved-query command; a file that fails to load gives no names until the next saved-query command, so a Tab never reads the file) whose text starts with what is typed, case-sensitive, `Detail` `saved query`; later arguments are values and get nothing. `ArgDatabase` and the others offer nothing. The argument is the text after the last space, with no quote handling. `// shortcut: backslash arguments are split on spaces, so a table name with a space or a dot in it is not completed; upgrade with meta-commands' own tokenizer`. A command named in `Meta` that this spec does not know is just a name; the table is the meta-commands module's to define.

### Matching and ranking

**Rule: prefix first, then word-segment prefix, then substring. No general fuzzy subsequence.** pgcli's fuzzy match returns many hits for a short prefix, and the order is hard to predict, which matters when `repl` shows 8 rows and Enter accepts. Here:

| Tier | Match (case-insensitive, on the unquoted name) | Example for `oid` |
|---|---|---|
| 0 | the name starts with the prefix | `oidx` |
| 1 | a segment starts with the prefix: after `_`, `$`, or a lower-to-upper change in the original name | `cust_oid`, `custOid` |
| 2 | the prefix is inside the name (only when the prefix is 2 or more runes) | `void_ids` |

Final order: tier, then source rank (the order of the table above), then name in case-insensitive alphabetical order, then original text. An empty prefix matches everything at tier 0, so the first 50 by source and alphabet are returned. The result is cut at 50 items. A name equal to the prefix (same case-insensitive text) is dropped when it is the only match, so Tab on a finished word does not offer the word itself.

Why this ranking: every source list is kept sorted, so tier 0 is a binary search for the start of the range and a copy of at most 50 items, with no sort per keystroke. Tiers 1 and 2 scan a source only while fewer than 50 items are found, and the largest source is the relation list (about 5,000). Usage-based ranking would add state and a policy to choose; it is out of scope.

### Case and quoting

- **Matching** ignores case. `Lookup` compares exactly, so names are resolved by this package's own index: PostgreSQL folds an unquoted name to lower case before resolving; MySQL and SQLite resolve exact first, then case-insensitively. A quoted name is exact (case-insensitive on SQLite).
- **Identifiers** are inserted as stored, never case-converted.
- **Keywords** follow what the user typed. If the prefix has two or more letters, all upper case gives upper case and any lower-case letter gives lower case. Otherwise (empty prefix or a single letter) the case of the last `Keyword` token in the statement decides, and then of the whole buffer; with none, upper case.
- **Quoting.** An identifier is inserted quoted when it does not match the dialect's plain form, or when `sqllex.IsKeyword` says it is a keyword. Plain form: PostgreSQL `[a-z_][a-z0-9_$]*` (upper case folds, so it needs quotes); MySQL and SQLite `[A-Za-z_][A-Za-z0-9_$]*`. Quote character: `"x"` on PostgreSQL and SQLite, `` `x` `` on MySQL; the character is doubled inside the name. Non-ASCII names are quoted (safe on every dialect). `// shortcut: the whole sqllex keyword set (`IsKeyword`) triggers quoting, so a non-reserved word such as "name" or "date" is quoted too (valid, only ugly); upgrade with per-dialect reserved lists`.
- **Already inside a quote** (`ctx.PrefixQuote != 0`, for example `from "Or|`): the name is matched unquoted, `Start` is the opening quote, and `Text` is the full quoted form with its closing quote. If the character at the cursor is already the closing quote, `Text` leaves it out, so no doubled quote appears. A MySQL `"` opens a string, so `ctx.InString` ends the call earlier.
- Quoted forms are built once per snapshot, not per keystroke.

### `Item.Detail`

Dim text, never used for matching: relation `table`, `view`, `matview` or `foreign table`; column `<type>`, plus ` pk` for a primary key, and prefixed with the relation name when two or more relations are in scope (`orders integer pk`); schema `schema`; keyword `keyword`; alias `alias of <relation>`; backslash command `command`; CTE `cte`.

### Index and speed

On the first call with a new `*Snapshot`, the completer builds an index and stores it in an `atomic.Pointer` keyed by that snapshot. The index holds, once: all relations sorted by lower-case name, with lower-case name, quoted form and `Detail`; the schema names; the `map[lowerSchema+"\x00"+lowerName]*Relation` used for resolution. Columns are indexed per relation, lazily on first use of that relation (about 20 names), not for the whole database. A call after the first reads the index with no lock.

Budgets (benchmarked, `Testing Strategy`): 5,000 relations x 20 columns; warm call under 1 ms (target), cold first call after a new snapshot under 10 ms (gate); a warm call allocates only the token slice of the statement and the result slice (at most 50 `Item`s, allocated with exact capacity), and no strings: every `Text` and `Detail` is shared with the index. `// shortcut: the index is built on the Update goroutine at the first keystroke after a reload, not in the background; upgrade if the cold benchmark exceeds 10 ms on a 50,000-table database`.

### Not ready, loading, failed

`Snapshot()` returns nil before the first load, while it runs, and after a first load fails (`SPEC-schema.md`). Then the completer behaves as in the "no snapshot" row: keywords and backslash command names only, no error, no wait, no message. After a later failed or stale load, the last good snapshot is used (it can be stale; the next prompt's `Kick` refreshes it). `Options.Snapshot == nil` means the same. An unsupported driver (`ErrUnsupported`, snapshot always nil) gets keywords only.

### Dialects

| | PostgreSQL | MySQL / MariaDB | SQLite |
|---|---|---|---|
| quote | `"x"` | `` `x` `` | `"x"` |
| unquoted fold | lower | none | case-insensitive match |
| schemas offered | yes (those not in the search path) | no (one database) | no (`main`) |
| relation kinds in `Detail` | table, view, matview, foreign table | table, view | table, view |
| `RETURNING` | yes | no (MariaDB 10.5+ only for INSERT/DELETE, not offered) | yes |
| keyword lists | `ILIKE`, `COPY`, `DO` | `USE`, `DESCRIBE`, `STRAIGHT_JOIN` | `PRAGMA`, `ATTACH` |

`env.Terminator` is not known here (`Complete` receives text only), so a `DELIMITER //` set earlier in the session is not applied. `// shortcut: completion ignores a session DELIMITER, so a statement ended by // is seen as part of the next; upgrade by passing Env in the repl hook`.

## Commands

```
go test ./internal/completion/...
go test -race ./internal/completion/...
go test ./internal/completion/... -cover
go test ./internal/completion/... -run xxx -bench . -benchmem
go test ./internal/completion/... -run xxx -fuzz FuzzComplete -fuzztime 60s
```

## Project Structure

```
internal/completion/completion.go   Options, New, Complete, backslash lines
internal/completion/context.go      position walk and scope extraction over tokens
internal/completion/index.go        per-snapshot index, lazy column lists, resolution
internal/completion/match.go        tiers, ranking, top-50 selection, keyword case
internal/completion/quote.go        plain-form test and quoting per dialect
internal/completion/keywords.go     curated keyword lists per dialect (data only)
internal/completion/*_test.go       table-driven tests with a fake snapshot
```

## Code Style

```go
func (ix *index) relations(prefix string, out []repl.Item) []repl.Item {
	lo := sort.SearchStrings(ix.lower, prefix) // tier 0 is a contiguous range
	for i := lo; i < len(ix.lower) && strings.HasPrefix(ix.lower[i], prefix) && len(out) < maxItems; i++ {
		out = append(out, ix.items[i])
	}
	return out
}
```

Pure functions over `(tokens, snapshot index, prefix)`. No package-level mutable state; the keyword lists are built once from literals.

## Testing Strategy

- Target: **at least 85% statement coverage** for `internal/completion`.
- **Fake snapshot, no database.** Tests build a `*schema.Snapshot` from literal relations (built with `schema.NewSnapshot`, `SPEC-schema.md`) with `SearchPath` set; a PostgreSQL fixture (`public.orders`, `public.customers`, `other.orders`, `public."User"`, view `v`), a MySQL fixture (one schema) and a SQLite fixture. Tests drive `Complete(src, cursor)`; a helper puts the cursor where `|` is in the source text.
- **Table-driven**, each row `(dialect, snapshot, src with |, want items in order, want Start)`. Named cases:
  - Contexts: `|` empty buffer gives statement-start keywords; `sel|` gives `SELECT`; `SEL|` gives `SELECT`, `sel|` gives `select`; `select * from |` relations; `select * from orders |` keywords only (alias position); `select * from orders o, |` relations; `insert into |`, `update |`, `truncate |`; `select |  from orders` columns (the `from` is after the cursor); `select na| from customers`; `... where |`, `... and |`, `... order by |`, `... group by |`, `... having |`, `update t set |`, `insert into orders (|`, `... returning |`, `join ... using (|`.
  - Qualification: `select o.| from orders o` (alias); `select orders.|` before `from`; `select * from other.|` (PostgreSQL schemas); `select * from public.orders.|` is not columns (relation position, nothing); `select other.orders.| from other.orders`; `select x.| from orders o` (unknown qualifier, nothing).
  - Scope and subqueries: join of two tables with a shared column `id` gives `o.id` and `c.id`; a subquery in `where id in (select | from customers)` sees the flat scope (documents the shortcut); a CTE name offered after `from`, its columns not offered.
  - Unresolved names: `from nosuch n where n.|` gives nothing, no panic.
  - **Multi-byte text before the cursor:** `select 'é', ü| from customers` and `select "naïve", na| ...` give `Start` as the byte offset of the word, with `src[Start:cursor]` the typed word; a table named `café` matches `caf|` and is quoted on PostgreSQL.
  - **Cursor in the middle of a word:** `select * from cu|stomers` matches `cu`, `Start` at the word start, and the span `[Start, cursor)` is what is replaced (shortcut noted); cursor right after `.` and right before `.`; cursor at the end, at 0, past the end (clamped), and inside a multi-byte rune (clamped back).
  - **Cursor inside a string or comment gives no items:** `select 'or|der'`, `select $$or|$$` (PostgreSQL), `select "or|" ` (MySQL, a string), `select 1 -- or|`, `/* or| */`, `# or|` (MySQL); also an unterminated string.
  - Multiple statements: `select 1; select * from |` uses only the last statement; the cursor in the first of two statements never sees the second's tables; `select 1;|` starts a new statement.
  - Matching and ranking: prefix before segment before substring; the alphabet order inside a tier; a 1-rune prefix has no tier 2; an exact single match is dropped; the 50 cap with 200 matches; an empty prefix returns 50.
  - Case: keyword case follows the prefix and the last keyword; identifiers keep their stored case; `Orders|` resolves on PostgreSQL by folding.
  - Quoting per dialect: `User`, `order`, a name with a space, a name with a quote (doubled), a leading digit; `` ` `` on MySQL; `from "Us|` replaces from the quote with the closing quote; `from "Us|"` does not double the quote.
  - Backslash: `\d|`, `\dt|`, `\d |` relations, `\d public.|`, `\c |` offers nothing, `\D` is not `\d`, an unknown command offers nothing.
  - Snapshot states: nil snapshot gives keywords only and no relation, column or qualified items; `Options.Snapshot == nil` the same; a snapshot swapped between two calls is picked up; the same snapshot reuses the index (a counter on index builds).
  - Dialects: schema names offered on PostgreSQL only; `RETURNING` offered on PostgreSQL and SQLite only; the keyword lists per dialect.
  - Safety: `FuzzComplete` over random text and cursors: no panic, `0 <= Start <= cursor <= len(src)`, `Start` and `cursor` on rune boundaries, at most 50 items, no duplicate `Text`.
- **Benchmarks** (`go test -bench`): `BenchmarkCompleteWarm` and `BenchmarkCompleteCold` on a generated 5,000 relations x 20 columns database, for four inputs (`sel|`, `select * from or|`, `select o.| from orders o join customers c on c.id = o.customer_id`, an empty prefix after `from`); `testing.AllocsPerRun` asserts the warm call allocates no more than the token slice and the result (a fixed small bound set when measured). **Gate:** warm under 1 ms and cold under 10 ms per call on the CI runner, recorded in the release notes; a failure blocks the module, as `SPEC-repl.md` requires 10 ms.
- `go test -race` with concurrent `Complete` calls while the snapshot function returns alternating snapshots.
- Linux, macOS and Windows (pure Go).

## Boundaries

- **Always:** answer from memory with no I/O and no wait; clamp the cursor; return at most 50 items; keep `Start` on a rune boundary at or before the cursor; return keywords when the schema is unknown; keep the index per snapshot immutable.
- **Ask first:** a fuzzy-matching library or general subsequence matching; loading anything in this package (a catalog query, a file); a function or type source; changing the `repl.Completer` contract (an `End` field, an `Env`); a new dependency.
- **Never:** block on `schema.Cache`; read the database; return an error or print; offer an item that would produce text that does not parse in the dialect (an unquoted name that needs quotes); case-convert identifiers.

## Success Criteria

1. The example in the Objective works on the PostgreSQL, MySQL and SQLite fixtures.
2. Contexts: relation after `FROM`/`JOIN`/`INTO`/`UPDATE`, columns of the statement's tables in every listed clause, alias, `table.`, `schema.` and `schema.table.` qualification.
3. A shared column name in two joined tables is offered qualified, never bare.
4. No items inside a string or comment, in every dialect's own syntax; keywords inside no other place are not offered at an alias position except as the documented list.
5. Identifiers that need quotes are inserted quoted in the dialect's style; the quote already typed is respected.
6. Keyword case follows the user; identifier case is kept.
7. With a nil snapshot, keywords and backslash command names are offered, with no error and no delay.
8. 5,000 x 20: warm call under 1 ms, cold call under 10 ms, warm allocations bounded as tested.
9. Multi-byte text before the cursor and a cursor inside a word give a correct `Start` and a span that `repl` can replace.
10. At most 50 items, best first by the ranking above, no duplicate `Text`.
11. Coverage of `internal/completion` is at least 85%.

## Spikes

None. The speed claims are benchmarked in the first implementation task. If the cold index build misses 10 ms, the fallback is to build it in a goroutine and answer keywords until it is ready.

## Benchmark results (T48, 2026-12-09)

Measured on an AMD Ryzen 7 8745H, Linux, Go 1.26, on 5,000 relations x 20 columns, PostgreSQL dialect:

| Input | ns/op | B/op | allocs/op |
|---|---|---|---|
| warm `sel\|` | 10,000 | 67,500 | 13 |
| warm `select * from or\|` | 153,000 | 68,500 | 31 |
| warm `select o.\| from orders o join customers c ...` | 13,800 | 70,800 | 70 |
| warm `select * from \|` | 13,700 | 68,400 | 26 |
| cold (index build plus call) | 2,300,000 | 3,390,000 | 10,172 |

- The gates pass: warm stays under 1 ms (worst case 0.15 ms) and cold under 10 ms (2.3 ms). The cold build stays on the calling goroutine, so the background-build fallback is not needed.
- The allocation target is missed in two ways:
  - About 64 KiB per call comes from `sqllex.ContextAt`'s splitter buffer, not from this package.
  - The scope's hint and merge slices add tens of small allocations.

**Q13 update (2026-12-09).** `ContextAt` now uses `sqllex.NewStringSplitter` (no read buffer) and `IsKeyword` no longer allocates:

| Input | ns/op | B/op | allocs/op |
|---|---|---|---|
| warm `sel\|` | 1,500 | 1,900 | 4 |
| warm `select * from or\|` | 141,000 | 2,800 | 16 |
| warm `select o.\| from orders o join customers c ...` | 3,300 | 4,700 | 27 |
| warm `select * from \|` | 4,300 | 2,800 | 15 |
| cold (index build plus call) | 2,200,000 | 3,280,000 | 5,155 |

`TestWarmAllocs` bounds a warm call at 40 allocations and 16 KiB.
- The 0.15 ms case (0.14 ms after Q13) is the segment and substring scan over all 5,000 names, which runs when the prefix tier finds fewer than 50 items. It is 70x under the gate, so it is left as is.

## Decisions

- **Prefix, then word segment, then substring, not fuzzy.** Predictable order and no per-keystroke sort (see Matching). pgcli users get `ui` matching `user_id` through the segment tier, which is most of the value of fuzzy matching.
- **Own backward walk over tokens**, not only `Context.PrevKeyword`: the position needs parenthesis depth, the `FROM` list comma and the alias position, which a single previous keyword cannot give. `ContextAt` supplies the prefix, qualifier, statement bounds and the string and comment flags.
- **Flat statement scope** and **no CTE or derived-table columns** in v1: honest limits, stated as shortcuts. They never offer a wrong column for a name that does resolve.
- **Ambiguous columns are offered qualified** so accepting an item can never produce an ambiguous reference.
- **The completer is built with `Options`**, not by importing `meta`: backslash names come from `cmd/dbcli`, which also owns the wiring per `Backend`. `completion` and `meta-commands` stay independent.
- **Curated keyword lists**, not the full `sqllex` keyword set, so the popup is short. The `sqllex` set is used only to decide quoting.
- **Quote when in doubt.** Over-quoting is valid SQL on all three dialects; under-quoting is an error.
- **No hidden I/O, no database list.** `Snapshot` has no `Databases` field and `\l` stays a live query, so `\c <db>` offers nothing in v1 (shortcut above).
- **Raw names out, escaping in `repl`.** `Complete` returns names as stored; `repl` escapes `Text` and `Detail` for the popup with `output.EscapeText`, one escaper for catalog text.
- **The meta command table comes from `meta`'s exported `Commands`,** converted to `[]MetaCommand` by `cmd/dbcli`; `completion` stays independent of `meta`.

## Required amendments to other specs

Applied by the spec merge:

1. **`SPEC-sqllex.md`**: applied as asked. `Context` has `PrefixStart` and `PrefixQuote`; `StmtEnd` covers text after the cursor and statement ownership is defined; an unterminated quoted identifier at the cursor is a quoted prefix; `IsKeyword` is exported.
2. **`SPEC-schema.md`**: `NewSnapshot(searchPath, rels)` applied. The optional `Snapshot.Databases` is dropped: `\l` stays a live query and `\c <db>` completes nothing in v1.
3. **`SPEC-repl.md`**: `Completion.End` and the `Env` setter are not applied in v1 (recorded as later); the two shortcuts stay. `repl` escapes popup text with `output.EscapeText` (`SPEC-output.md`).
4. **`SPEC-meta-commands.md`**: exports `Commands` (name, aliases, argument kind, batch Y/N, summary); `cmd/dbcli` converts it to `[]completion.MetaCommand`.

## Open Questions

None. All were answered with the recommended option on 2026-12-09: prefix, then segment, then substring (no fuzzy); qualified items for ambiguous columns; quote every keyword-set word; build the index on first use.
