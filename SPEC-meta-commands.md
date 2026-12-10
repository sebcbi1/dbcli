# Spec: meta-commands (module id `meta-commands`)

Part of `SPEC.md`. Depends on: `schema` (`Snapshot`, `NewSnapshot` in tests, `Cache.Refresh`, `ListDatabases`), `repl` (the `MetaHandler`, `MetaResult` and `Session` types it implements), `config` (`Settings`) and `output` (`Options`, `Format`, `Table`, `RenderTable`, `EscapeText`). Used by: `cmd/dbcli`, which wires it into `repl.Backend.Meta` (chained after saved: `repl.Chain(saved, meta)`) and, through `Batch`, into the batch `noninteractive.Deps.Meta` (saved first, then meta, then "unknown command"). It also passes `Commands()` on to completion. Neither `repl` nor `non-interactive` imports it. Package: `internal/meta`.

## Objective

The backslash commands a pgcli, mycli or litecli user types without thinking: list tables, describe one, list databases, switch database or user, quit, and flip the session switches (vertical output, timing, output file, row limit, format). One command table drives parsing, dispatch, the `\?` text and (exported) completion of command names.

Success looks like: on PostgreSQL, MySQL and SQLite, `\dt` lists the tables, `\d child` shows its columns, indexes, foreign keys and the tables that reference it, `\l` lists databases, `\c other` moves the session to another database, `\c` after the server killed the connection recovers, and `\q` ends the session. In `dbcli -c '\dt'` the same listing prints and `\x` is an error.

## Scope

In (v1):

| Command | Aliases | Arguments | What it does | Batch |
|---|---|---|---|---|
| `\dt` | | `[pattern]` | list tables | Y |
| `\d` | | `[name\|pattern]` | no name: every object kind of the family (amendment, below). With a name: describe that object | Y |
| `\l` | `\list` | none | list databases | Y |
| `\c` | `\connect` | `[database [user]]` | reconnect, optionally to another database and user | N |
| `\q` | `\quit` | none | end the session or the batch run | Y |
| `\?` | `\help` | none | the command list, generated from this table | Y |
| `\x` | | `[on\|off\|auto]` | vertical output | N |
| `\timing` | | `[on\|off]` | print `Time: ...` after each statement | N |
| `\o` | | `[file]` | send result text to a file; no argument: back to the terminal | N |
| `\limit` | | `[N]` | `row_limit` for this session, 0 = unlimited | N |
| `\format` | | `[name]` | output format for this session | N |
| `\refresh` | | none | reload the schema now | N |
| `\dX` | | `[pattern]` | list one object kind, for `X` in `D E F T b dp dn dt dv dx df di m s u` (see the amendment for the words each means) | Y |
| `\dX+` | | `[pattern]` | the same listing with the extra columns (owner, size, description) | Y |
| `\d+` | | `[name]` | no name: the same rows with extra columns. With a name: the description and the DDL of that object (amendment, below) | Y |

Out of scope (each is a later addition, not a v1 gap): `\i file` (needs a file reader and the splitter; `repl` owns running text), `\e` (editor), `\copy`, function bodies (`\sf`, psql's source view), `\pset` (only `null` was a candidate and `null_string` in the config already covers it), `\g` and `\G` (the splitter handles them, `SPEC-sqllex.md`), `\password` (`SPEC-repl.md` keeps it out of history, but no spec defines the command; it needs a prompt and a per-driver `ALTER USER`, so it is a separate small spec), `\u`/`use` (mycli's `USE` is plain SQL here), named-query commands (`saved-queries`; its names must not reuse the ones above).

## Tech Stack

- Standard library only: `context`, `io`, `strings`, `sort`, `time`, `unicode/utf8`.
- `internal/schema`, `internal/repl`, `internal/output`, `internal/config`. No new dependency.

## Design

### Types and wiring

```go
package meta

// Schema is what the commands need from schema.Cache. Declared here so tests use a fake.
type Schema interface {
	Snapshot() *schema.Snapshot
	Refresh(ctx context.Context) error
}

type Deps struct {
	Driver    string                                        // Conn.Driver.Name(): "postgres", "mysql", "sqlite"
	Cache     Schema                                        // may be nil: \dt, \d and \refresh then say so
	Databases func(ctx context.Context) ([]string, error) // closure over schema.ListDatabases(ctx, conn)
	ExtraHelp []string                                      // lines \? appends, from saved's exported help lines; may be nil
}

type ArgKind int // ArgNone, ArgRelation, ArgDatabase, ArgFree: same meaning as completion.ArgKind, no import

// Command is one row of the command table, exported read-only through Commands().
type Command struct {
	Name    string   // `\dt`
	Aliases []string
	Usage   string   // `\dt [pattern]`
	Help    string   // one-line summary
	Arg     ArgKind  // ArgNone, ArgRelation, ArgDatabase, ArgFree
	Batch   bool
}

// Commands returns a copy of the table. cmd/dbcli converts it to []completion.MetaCommand
// (Name and Arg, one entry per name and alias).
func Commands() []Command

// Handler implements repl.MetaHandler. Run is called from one goroutine at a time.
type Handler struct{ /* unexported: deps, xPrev output.Format */ }

func New(d Deps) *Handler
func (h *Handler) Run(ctx context.Context, line string, s *repl.Session, out io.Writer) (repl.MetaResult, bool, error)

// Batch returns the adapter cmd/dbcli composes into noninteractive.Deps.Meta. It builds a
// repl.Session{Settings: st, Output: o} per call, renders with o as given (never s.RenderOptions(),
// which assumes a terminal), and runs only commands marked Batch. Any other
// known command returns the error `\x is not available in batch mode` (handled = true). A word
// not in the table returns handled = false and no error; cmd/dbcli then reports `unknown command`.
// Notices (MetaResult.Notice) are written to stderr. runSQL is always "". It does not import
// noninteractive.
func (h *Handler) Batch(st config.Settings, o output.Options, stderr io.Writer) func(ctx context.Context, line string, w io.Writer) (quit bool, runSQL string, handled bool, err error)
```

The dialect is `Deps.Driver`, one switch in one function (`dialect.go`); a v2 driver adds a case. An unknown driver still gets every command that does not need a dialect rule (`\q`, `\?`, session switches, `\c` with one argument).

### The key problem: showing catalog data through `output`

`output.Render` takes a `*sql.Rows`. `\dt`, `\d` and `\l` produce rows that are not the result of a statement on the user's session. Options:

- **(a) Catalog SQL on `Conn.DB`, then `Render` the `*sql.Rows`.** Works with no output change. But it adds a second copy of the catalog queries next to `schema` (which decided one query per fact, loaded once, for completion), and a `\d` would need several queries per call. Two sources of truth for "what columns does `child` have" drift apart: completion says one thing and `\d` another. It also repeats the per-driver SQL in a second package.
- **(b) A renderer over in-memory rows in `output`.** `output` already has formatters that buffer rows (table, fancy grid, vertical) or stream them (CSV, JSON). Feeding them from `[][]any` instead of `*sql.Rows` is a small refactor of an internal row source, not a new format. Everything the user configured keeps working: format, NULL text, escaping, styles, width, auto-expand.
- **(c) A fake `database/sql` driver that returns the rows.** Works with no output change, but it registers a global driver, implements `driver.Rows` and column type metadata for a one-off, and fails in obscure ways (`DatabaseTypeName`, `ScanType`). A hack; rejected.

**Chosen: (b), with the data from the `schema` snapshot.** One source of truth, no second SQL set, no query on the user's session. `SPEC-output.md` now holds it (applied):

```go
// Table is an in-memory result. A cell is a string, an integer, a bool, nil (NULL) or any
// value fmt.Sprint can print. Columns have no database type name, so alignment follows the Go type.
type Table struct {
	Columns []string
	Rows    [][]any
}

// RenderTable renders t with the same formats, escaping, NULL text, styles and AutoExpand as
// Render. RowLimit and Stop are ignored: the data is already in memory.
func RenderTable(w io.Writer, t Table, o Options) (Info, error)
```

`Render` and `RenderTable` share one internal row-source interface, so formatting code is written once. The output spec's test for this: the same grid rendered through `Render` (fake driver) and `RenderTable` is byte-identical for every format.

`meta` builds a `Table` per list or section and calls `RenderTable(out, t, opts)` with `opts = s.RenderOptions()` (`SPEC-repl.md`, below) in `Run`, or the `o` it was given in `Batch`, with `RowLimit = 0`. The meta commands never truncate.

### Where the data comes from, and when it is fresh

`\dt` and `\d <name>` need the snapshot to match the database now, not "some prompt ago": the common sequence is `create table t (...)` then `\d t`. `Cache.Snapshot()` has no staleness flag, and the background `Kick` may not have finished. So:

1. Outside a transaction, `\dt`, `\d` and `\refresh` call `Cache.Refresh(ctx)` **synchronously**. It reads the scope, loads on the pool, and replaces the snapshot, so completion benefits too.
2. The wait is bounded and cancellable. `Refresh` gets `context.WithTimeout(ctx, 10 s)` (`\refresh`: 32 s, the 30 s load limit plus the 2 s scope read, because it is the explicit command and a slow catalog must still finish), so the call returns on the first Ctrl+C (`repl` cancels `ctx`) as well as on the bound. No goroutine is left reading after `Run` returns. `SPEC-schema.md`: a cancelled ctx stops the wait and the pool load, never the scope read, which its own 2 s timer bounds, and `Refresh` returns only after an in-flight scope read has ended, so Ctrl+C can take up to 2 s. On Ctrl+C the command returns `ctx.Err()` and prints nothing else.
3. If `Refresh` times out or fails and `Cache.Snapshot()` is not nil, the command uses that snapshot and returns a notice: `schema may be stale (loaded 14:02:11): <error or "refresh took longer than 10 s">`. If the snapshot is nil: the error `schema not available: <cause>` (`schema is still loading, try again` on the timeout).
4. `\refresh` waits for the full result. On success it prints a notice `Schema refreshed: 12 tables, 3 views.` On failure it returns the error.
5. `Cache == nil`, or `schema.ErrUnsupported` (the driver has no catalog): `\dt`, `\d` and `\refresh` return `schema introspection is not available for driver <name>`. `\l` uses `Deps.Databases` and returns its error.

**Inside a transaction** (`Session.InTxn`, set by `repl` from its `txState` for the open and the failed states; a `repl` amendment). Meta does **not** refresh: `Refresh` runs its scope read on the session, which would join the user's transaction (on PostgreSQL a read past the 2 s timer aborts it, and in a failed transaction it errors). It uses the current snapshot with the notice `schema may be stale: inside a transaction`, or returns the error `schema not loaded yet` when there is none. `\refresh` takes the same path (no refresh, same notice). What the user sees is the snapshot of the last load: a table created in the open transaction is not listed until after `COMMIT` and the next refresh (a test proves it). On MySQL DDL commits implicitly, so there is nothing to hide, but `repl`'s flag may be wrong until reset (`SPEC-schema.md`).
`// shortcut: temporary tables are not listed, schema loads from the pool and cannot see them (SPEC-schema.md).`

**Batch** does not track transactions, so `InTxn` is always false there. `// shortcut: batch does not track transactions; a \d inside an explicit BEGIN on PostgreSQL whose scope read passes the 2 s timer aborts that transaction; upgrade when non-interactive tracks txn state`.

### How output is presented

- The handler writes **result text** (the lists, the descriptions, the help) to `out`. `repl` presents that text the way it presents a `Rows` result: viewer or scrollback by size and `pager`, or the `\o` file. `SPEC-repl.md` states this (below). `repl` runs `Handler.Run` inside a `tea.Cmd`, because handlers do I/O.
- **Every status or confirmation line** (`Timing is on.`, `Row limit is 1000.`, `Output goes to <file>.`, `Expanded display is on.`, `Schema refreshed...`, the stale-schema notice) goes in `MetaResult.Notice`, which `repl` prints to the terminal in the dim style and never to the `\o` file or the viewer (`SPEC-repl.md`, below). `out` carries result data only.
- **Render options** are `s.RenderOptions()`: `Session.Output` plus `Terminal`, `Footer`, `Width` and `Styles`, or plain when `\o` is set, exactly what `repl` computes for statements (`SPEC-repl.md`). Without it, a handler would render CSV with `Terminal = false` and a table named with an ESC byte would reach the terminal unescaped.
- In **batch**, `Batch` receives the options once (`Output` from `non-interactive`: `Terminal`, `Styles`, `Width`) and `w` is the lazy stdout, `--output` or pager writer. The adapter writes each `Notice` text, plain, to the `stderr` it was given (`Deps.Stderr`), so stdout stays data only.
- `\d` with `csv` or `json` prints only the column list, because several sections are not one valid CSV or JSON document. `// shortcut: \d in csv/json shows columns only; use table or vertical for indexes and foreign keys. Add a sectioned JSON object when a script needs it.`

### Command parsing

`Run` receives the whole line (`Stmt.Text`, already without a terminator that `sqllex` took, `DELIMITER` lines never arrive).

1. Trim spaces. Remove **one** trailing `;` and the spaces before it. `// shortcut: a \o path that really ends in ';' cannot be written; quote-free parsing, upgrade if it happens`.
2. The **command word** is everything from `\` up to the first space, tab or end. Matching is **case-sensitive** and exact against names and aliases. `\dZ`, `\d"x"`, `\X` and saved's `\n`, `\ns`, `\ns!`, `\nd` do not match, so `handled = false` (and the caller prints `unknown command`). Arguments are parsed **only after** the word matched, so `\foo "x` is `unknown command`, not a quote error. (Case-sensitive keeps `\D` and `\L` free for later.) A line that is only `\` is unknown.
3. **Arguments** are the rest, split on runs of spaces and tabs, with quoting:
   - `"..."` and `` `...` `` quote one token; inside, the same quote doubled is one literal quote (`"a""b"` is `a"b`). `'...'` quotes too, with `''` for a quote. No backslash escapes, so `\o C:\out\f.txt` works.
   - An unterminated quote is an error with the usage line.
   - Each token keeps a `Quoted` flag (any quote used). Identifiers use it for case rules, below.
4. A known command with the wrong argument count or value returns an error that is the problem plus the usage from the table: `\limit: "abc" is not a whole number >= 0. usage: \limit [N]`. It returns `handled = true`. The error never echoes more than 40 runes of the argument (passed through `output.EscapeText`), and never a password (no command takes one).

**Names** (`\d`, `\dt` patterns). A name is one or two parts split on a `.` that is outside quotes; three or more parts is an error. Quoted parts keep their dots. Case:

| Dialect | Unquoted | Quoted |
|---|---|---|
| PostgreSQL | folded to lower case, then exact | exact |
| MySQL, SQLite | exact match first; if none, the one case-insensitive match; more than one is an error `"T" is ambiguous: T, t` | exact |

`schema.Snapshot.Lookup` compares exactly, so the fold is done here, by scanning `Relations()` when needed. A schema part names the database on MySQL and `main` on SQLite.

**`\dt` pattern.** `*` matches any run, `?` one character, everything else is literal. Quotes protect case only (wildcards stay active). One part matches the name; two parts match schema then name. Scope when the pattern has no schema part: PostgreSQL, the schemas of `Snapshot.SearchPath` (as psql does, so `\dt` of a database with many schemas is not flooded); MySQL and SQLite, everything in the snapshot (the current database, `main`). `\dt *.*` lists every loaded schema. System schemas (`pg_catalog`, `information_schema`, `sqlite_%`) are not loaded, so they are never listed. On MySQL with no database selected (empty `SearchPath`) the list is empty and the notice says `no database selected; use \c <database>`.

### Per-command behaviour

Every name this module prints outside a rendered table (the title `Table "<name>"`, `Did not find any relation named "<name>"`, the ambiguity error) goes through `output.EscapeText`; inside tables `RenderTable` escapes.

**`\dt [pattern]`** — a table with columns `Schema`, `Name`, `Type` (`table`), sorted as `Snapshot.Relations()` sorts, tables only (`Kind` Table; foreign tables and views are in `\d`). No match prints the empty table (so CSV and JSON stay valid).

**`\d`** — same columns and filter rules, for all four kinds, `Type` = `table`, `view`, `materialized view`, `foreign table`.

**`\d <name>`** — one relation by `Lookup` (search path order for one part). Not found: `Did not find any relation named "<name>".`. In table, fancy grid and vertical formats it prints, separated by a blank line:

```
Table "public.child"                       (or View, Materialized view, Foreign table)
 Column     | Type    | Nullable | Default
 id         | integer | not null |
 parent_id  | integer |          |

Indexes:
 Name           | Kind        | Columns
 child_pkey     | primary key | id
 child_parent_id_id_key | unique | parent_id, id

Foreign keys:
 Name              | Columns   | References
 child_parent_fk   | parent_id | public.parent (id)

Referenced by:
 Table         | Constraint | Columns
 public.other  | other_fk   | child_id
```

(Drawn here as text; the real tables use the session format.) Rules: `Nullable` is `not null` or empty; `Default` is `Column.Default`; the column order is the snapshot's; primary-key columns are the `primary key` index row, not a column flag. A section with no rows is omitted. "Referenced by" is computed by scanning `Snapshot.Relations()` for foreign keys whose `RefSchema` and `RefTable` equal this relation. Each section is one `RenderTable` call, with `Footer = false`; section titles (`Indexes:`) are plain lines in the table formats. A view or materialized view shows the columns section only (plus indexes for a materialized view).
`// shortcut: \d shows no index method or predicate, CHECK constraints, ON DELETE/UPDATE actions, triggers, view definitions, inheritance or partitions; schema does not load them (SPEC-schema.md). Add a catalog fact in schema first, then a line here.`
`// shortcut: MySQL \d <other_db>.<t> is "not found" because schema loads the current database only; use \c <other_db>.`

**`\d <pattern>`** — a name argument containing `*` or `?` (anywhere, quoted or not, as in `\dt`) is a pattern: the matches are found with the `\dt` pattern rules and scope (all four kinds), and each is described as above, in `Snapshot.Relations()` order, separated by one blank line (psql behaviour). No match is the error `Did not find any relation named "<pattern>".`. In `csv` and `json`, a pattern matching more than one relation is the error `"<pattern>" matches N relations; csv and json output describe one, name a single relation`, because concatenated CSV headers or JSON arrays would not parse; one match prints as `\d <name>` does. `// shortcut: a relation with * or ? in its name is described with a pattern, so it may match others too; quote-aware wildcards when a user has one.`

**`\l`** — `Deps.Databases(ctx)`, a table with `Name` and `Current` (`*` for `Settings.Database`). PostgreSQL: non-template databases (the user may not be able to connect to all). MySQL: `SCHEMATA`. SQLite: one row, `main`, and the columns are `Name`, `File` (the path in `Settings.Database`, `:memory:` as is). Attached databases do not show: `// shortcut: SQLite \l shows main only; attached databases belong to the session and the pool cannot see them, use PRAGMA database_list. Upgrade when a user attaches often.` Not cached, so `\l` is always live.

**`\c [database [user]]`** — returns `MetaResult{Reconnect: f}` with `f(s)` = a copy of `s` with:
- no argument: `s` unchanged (reconnect with the same settings; this is how a lost connection recovers, and `SPEC-repl.md` already routes the failure case);
- one argument: `s.Database = arg`;
- two: also `s.User = arg2` and `s.Password = ""` (a password for the old user must not be tried for the new one; `connection` then prompts or uses its own sources). A changed user with the same name keeps the password.

SQLite: one argument is the file path (`Settings.Database`); a second argument is an error (`SQLite has no users`). `\c ""` (an empty name) is an error. psql's host and port arguments are not supported. `// shortcut: \c takes a database and a user only, not a host or port; open a new dbcli for another server, upgrade if a user needs it.` `f` is pure (no I/O, no shared state), so `repl` can call it more than once. `Reconnect` never changes `Driver`, `Host`, `Port`, `ReadOnly`, TLS or SSH settings. `\c` with no argument also drops session state (`SET`, `USE`, temp tables, an open transaction): a connection the user did not lose is reconnected anyway, which is what the user asked for. `repl` prints `Connected to <summary>` and swaps the whole `Backend`, so the new `Handler`, `Cache` and `Runner` match the new connection.

**`\q`** — `MetaResult{Quit: true}`; in batch, `quit = true`. Arguments are an error.

**`\?`** — writes the table to `out`: one line per command, `\name [args]` padded to the longest, then the help text, with ` (also in batch mode)` where `Batch` is true, then `Deps.ExtraHelp` (saved's commands, filled by `cmd/dbcli` from saved's exported help lines; this module never names `\n`, `\ns`, `\ns!` or `\nd` itself), then two fixed lines: `Run SQL ending with ; or \G (vertical).` and `Aliases: \connect \list \quit \help`. Generated from the table: a test fails if a command in the table is missing from the text. `Commands()` returns the same table.

**`\x [on|off|auto]`** — `Session.Output.Format`: no argument toggles. `on`: `Vertical`, remembering the previous format in `Handler.xPrev`. `off`: back to `xPrev` (when none, or it is itself `Vertical`: `FancyGrid`). `auto`: `Output.AutoExpand = true`, format left alone. Notice: `Expanded display is on.`, `... is off.`, `... is auto.` `// shortcut: xPrev lives in the Handler, so \c (which builds a new Handler) forgets it and \x off then goes to fancy_grid. Upgrade by adding a Session field.`

**`\timing [on|off]`** — sets `Session.Timing`; no argument toggles. Notice `Timing is on.` / `off.`

**`\o [file]`** — sets `Session.OutFile` (`""` with no argument); `repl` creates the file, 0600, truncated at the first write (`SPEC-repl.md`). The path must not be empty or start with `|` (`\o |cmd` and `>>file` are errors: `pipes and append are not supported`; `SPEC-output.md` left them to this spec and `repl` owns the file's first-write semantics, so v1 has neither). A leading `~` is not expanded. Notice `Output goes to <file>.` / `Output goes to the terminal.` The file is not touched here, so a bad path fails at the first result, as `repl` reports it.

**`\limit [N]`** — `Session.Output.RowLimit = N`, N a whole number >= 0 (0 = unlimited). No argument returns the Notice `Row limit is 1000.` or `Row limit is off.` Meta result lists ignore the limit.

**`\format [name]`** — name is one of `fancy_grid`, `table`, `csv`, `json`, `vertical` (the config values, `SPEC-output.md`); sets `Session.Output.Format`. No argument returns the current one and the valid names as a Notice. An unknown name is an error listing the valid ones. Setting `\format` clears `xPrev`.

**`\refresh`** — as in "Where the data comes from".

### Interaction with the other modules

- **`repl`:** `MetaResult.Reconnect`, `Quit` and `Notice` as in `SPEC-repl.md`; `Session.InTxn` is read, never written; `RunSQL` is never set by this module. `repl` calls `Run` from a `tea.Cmd`; its Ctrl+C rule stands (the first press cancels `ctx`, a second press while still running exits 130), and every wait here honours `ctx`. `handled = false` for a word that is not in the table, and for nothing else. After `\c` succeeds, `repl` keeps `Session.Output`, so `\format`, `\limit` and `\x` survive.
- **`non-interactive`:** `\dt`, `\d`, `\l`, `\q`, `\?` run; every other command in the table is the error `\x is not available in batch mode` (it stops the run with code 1, as `SPEC-non-interactive.md` decides). An unknown command is `handled = false` from `Run` and from `Batch`; `cmd/dbcli` composes saved first, then meta, then `ERROR: line L: unknown command \x` (`SPEC-non-interactive.md`).
- **`saved-queries`:** runs before this handler (`repl.Chain(saved, meta)`). This module never claims `\n`, `\ns`, `\ns!` or `\nd`; its command names must differ from saved's.
- **`completion`:** `Commands()` feeds `completion.MetaCommand`. `\c <db>` completes nothing in v1 (`SPEC-completion.md`; no `Snapshot.Databases`).
- **`execute` / `safety`:** untouched. No command here sends SQL on the user's session, so read-only and the destructive guard never apply; every catalog read is `schema`'s pool read.

## Amendment: the `\d` family (2026-12-10)

Requested by the user with pgcli's list: `\d` and `\d+` for every object kind (`\dD \dE \dF \dT \db \ddp \df \di \dm \dn \dp \ds \dt \du \dv \dx`). Each `\dX` lists one kind; `\dX+` adds the extra columns. The 2026-12-09 decisions that put `\df`, `\dn` and `\du` later and kept `\d+` out are superseded.

**Words.** `\dT`, `\dTS`, `\dT+`, `\dTS+` (types; `S` includes system types), `\ddp` (default privileges). `\dp` has no `+` form. Any other `\dX` letter is unknown.

**Which source.** The plain `\d`, `\dt`, `\dv` and `\dm` keep the snapshot as today, so criteria 4 and 5 still hold and they work on all three drivers. Every other kind, and every `+` form, is an on-demand query in `internal/schema` (new file `objects_postgres.go`), run on the pool (`Conn.DB`) the way `ListDatabases` runs. It is bounded by the 10 s refresh bound and cancelled by `ctx`, is not cached, and shows committed state with no notice. It works inside a transaction.

**Wiring.** `Deps` gains two closures: `Objects func(ctx context.Context, kind, schemaPattern, pattern string, plus bool) (schema.Listing, error)` and `Definition func(ctx context.Context, schemaName, name string) ([]string, error)`. `kind` is the letters after `\d`, or `other` (the kinds `\d` adds to the snapshot) or `all` (every relation and every other kind, for `\d+`). A name may be `schema.name`: the schema part is a glob on the `Schema` column, and a kind with no `Schema` column rejects it. Unquoted parts fold to lower case on PostgreSQL, as `\dt` does. `Definition` takes one exact schema and name and returns the DDL of every object called so (a range type and its constructor are one object; overloaded functions are several), `schema.ErrUnsupported` where the driver has no source. `cmd/dbcli` sets them from `schema`. `schema.Listing` is `{Columns []string; Rows [][]string}`. Meta formats the listing through the usual output path and adds no SQL. Non-PostgreSQL drivers return `schema.ErrUnsupported`, which meta prints as `not available for driver <name>`.

**Table (PostgreSQL).** Plain columns, then what `+` adds. Pattern rules are `\dt`'s, matched on the name, with `LIKE ... ESCAPE` as a bind value.

| Command | Lists | Plain columns | `+` also adds | Catalog |
|---|---|---|---|---|
| `\dD` | domains | schema, name, base type, default, check | owner, description | `pg_type` (`typtype = 'd'`), `pg_constraint` for checks |
| `\dE` | foreign tables | schema, name, server | owner, size, description | `pg_class` (`relkind = 'f'`), `pg_foreign_server` |
| `\dF` | text search configurations | schema, name, parser | owner, description | `pg_ts_config`, `pg_ts_parser` |
| `\dT` | user types: enum, composite, range, base, domain; no array types or table row types | schema, name, kind | owner, description | `pg_type` |
| `\db` | tablespaces | name, owner | size, description | `pg_tablespace`, `pg_tablespace_size` |
| `\ddp` | default privileges | owner role, schema, object type, access privileges | (none) | `pg_default_acl` |
| `\df` | routines | schema, name, result type, argument types, kind (function, procedure, aggregate, window) | owner, language, volatility, description | `pg_proc` with `pg_get_function_result` and `pg_get_function_arguments` |
| `\di` | indexes | schema, name, table, kind | owner, size, description | `pg_index`, `pg_class` |
| `\dm` (plain: snapshot) | materialized views | schema, name | owner, size, description | `pg_class` (`relkind = 'm'`) |
| `\dn` | schemas | name | owner, description | `pg_namespace`; no `pg_toast*`, `pg_temp*` or `information_schema` |
| `\dp` | access rights of tables, views, sequences, functions, schemas | schema, name, type, access privileges | (no `+` form) | `relacl`, `proacl`, `nspacl` as the server prints them |
| `\ds` | sequences | schema, name | owner, size, description | `pg_class` (`relkind = 'S'`) |
| `\dt` (plain: snapshot) | tables | schema, name | owner, size, description | `pg_class` (`relkind` `r`, `p`) |
| `\du` | roles | name, attributes, member of | description | `pg_roles`, `pg_auth_members`; `rolpassword` is never selected |
| `\dv` (plain: snapshot) | views | schema, name | owner, description | `pg_class` (`relkind = 'v'`) |
| `\dx` | extensions | name, version, schema, description | `+` lists member objects: one row each, with extension, object type and name | `pg_extension`, `pg_depend` (`deptype = 'e'`) |

`+` adds owner, size (`pg_total_relation_size` for relations, `pg_tablespace_size` for tablespaces) and description, where the object has them. Size is shown in psql's human-readable form.

**`\d` with no name** lists every schema object kind the driver supports, with a `Type` column: tables, views, materialized views and foreign tables (from the snapshot, as now), and on PostgreSQL also sequences, routines, domains, types, text search configurations and extensions. Schemas, roles, tablespaces and privileges are not listed by `\d`; each has its own `\dX`. `\d+` with no name lists the same rows with the extra columns (owner, size, description) in one on-demand query (`Objects("all", plus)`), so it is PostgreSQL only and `not available for driver <name>` elsewhere. It prints no DDL: DDL is per object, through `\d+ <name>`. `\d` on PostgreSQL merges the snapshot rows with `Objects("other")`, sorted by schema and name; on other drivers it is the snapshot alone. This is a reading of the user's request, see open question 1.

**`\d <name>`** describes one object as now: for a relation the columns, indexes, foreign keys and referencing tables; for another kind its `\dX` columns. A pattern is an error for `\d+` (`\d+ takes one object; use \d+ with no name to list`). A name that is no relation is looked up among sequences, indexes, routines, domains, types, text search configurations and extensions; each kind that has it prints under a title (`Sequence:`), and in `csv` and `json` more than one row is the error `<name> matches N objects; csv and json output describe one, name a single object`. Not found: `Did not find any object named "<name>".` where the other kinds were searched, and `Did not find any relation named "<name>".` where the driver has none. **`\d+ <name>`** prints the same description, then a `DDL` section with the definition of each object described. The definitions are read before anything is printed, so a driver without a source fails with `not available for driver <name>` and no partial output. Sources: on PostgreSQL, views and materialized views `pg_get_viewdef`, functions `pg_get_functiondef`, indexes `pg_get_indexdef`, constraints `pg_get_constraintdef`; tables, sequences, domains, types and extensions are assembled by dbcli from the catalog and labelled `-- built by dbcli from the catalog: ...` (a built table shows its columns, defaults, identity and generated columns, `NOT NULL`, every constraint including `CHECK` and foreign keys, and its indexes; comments, grants, storage options, triggers, and partition or inheritance children are not shown, and the label says so). On MySQL/MariaDB, `SHOW CREATE TABLE`, `VIEW`, `PROCEDURE`, `FUNCTION`, `TRIGGER` or `EVENT`, exact; the name is the snapshot's own, quoted with backticks (inner backticks doubled), never the user's text, as recorded in `SPEC-schema.md`. On SQLite, `sqlite_master.sql`, exact, the name as a bind value. In `table`, `fancy_grid` and `vertical` the DDL is printed as text after a blank line and `DDL:`, each definition separated by a blank line; on a terminal each line goes through `output.EscapeText`, to a file the text is exact. In `csv` and `json` the description is left out and the output is one table with the column `ddl`, one row per definition, so a script can parse it. An object with no source of DDL (a text search configuration) prints `-- dbcli has no definition for this object`. On MySQL/MariaDB `\d name` finds relations only (the snapshot), so routines, triggers and events are reachable through `Definition` and not yet through `\d+ <name>`. On SQLite a table brings the indexes and triggers made on it.

**Other drivers.** On MySQL/MariaDB and SQLite, `\d` (no name), `\dt`, `\dv` and `\dm` work as now, and `\d <name>` and `\d+ <name>` work for the kinds those servers have. Every other `\dX`, and every `+` listing, prints `not available for driver <name>`.

**Columns and secrets.** Each query lists its columns explicitly. Nothing selects `rolpassword`, `pg_authid` or the MySQL authentication columns. Output passes through `output.EscapeText` in every format.

**Read-only.** Every query is a `SELECT` or `SHOW`, so the commands work with `read_only` and in batch mode. All of them are batch commands.

**Decisions (amendment)**

- **Snapshot kinds stay on the snapshot** (`\d`, `\dt`, `\dv`, `\dm`). The rest are on demand, one round trip each, like `\l`.
- **PostgreSQL first for the new kinds and every `+`.** Other drivers print `not available for driver <name>` until their driver spec adds a row.
- **`\dp` has no `+`**, as in psql.
- **`\dx+` lists member objects** from `pg_depend`, one row per member.
- **`\du` is PostgreSQL only.** MySQL roles need privileges on `mysql.user` that a normal user lacks.
- **`\sf` is out**; `\d+ <function>` prints `pg_get_functiondef`, which includes the body, because that is the definition the user asked for.
- **`\d` lists a range type's constructor function** next to the type (a `function` row and a `range type` row with one name), as the catalog holds both; `\d+ <name>` prints only the type's DDL, because the constructor is part of the type.
- **`\d` and `\d+` with no name show the search path only** on PostgreSQL, for the new kinds as for the relations; `\dX` lists every schema. If the extra kinds fail to load, `\d` keeps the snapshot rows and says so in a notice.

**Tests (amendment).** Unit, with a fake `Objects` and `Definition`: each command's columns, the `+` columns, pattern escaping (`a_b`, `100%`, `a\b` match only themselves), `\d+ <name>` with a pattern as an error, `not available` for MySQL and SQLite, a hostile name escaped in every format, and a check that no query text contains a password column. Integration (`go test -tags integration ./internal/meta/ ./internal/schema/`, server `testdata/compose.yml`, the PostgreSQL service the existing `TestDrivers` uses): the test creates and drops a schema `dbcli_t` with a table and a comment, a sequence, a function, a domain, an enum and a default privilege, and a role `dbcli_test_reader`. The role is cluster-wide, so the test drops it on exit even after a failure; the test user is a superuser in that image. `\db` is checked against `pg_default` and `pg_global`, which always exist. `\dE` and `\dx+` are checked with `file_fdw` if the image has it, otherwise only for the empty result. A `\ds` after `CREATE SEQUENCE` inside an open transaction does not list it until `COMMIT`.

## Commands

```
go test ./internal/meta/...
go test -race ./internal/meta/...
go test -cover ./internal/meta/...
go test -tags integration ./internal/meta/...   # compose for PostgreSQL and MySQL; SQLite alone needs nothing
```

## Project Structure

```
internal/meta/meta.go        Handler, Deps, Schema, Run, dispatch, Batch
internal/meta/table.go       the command table, Command, Commands(), usage text, \? text
internal/meta/args.go        line cleanup, command word, argument and name parsing
internal/meta/names.go       name resolution, case rules, \dt pattern matching
internal/meta/list.go        \dt, \d (list and describe), \l, \refresh, snapshot fetch with the bounded, cancellable Refresh
internal/meta/objects.go     the \dX table: rows, columns and the + columns, formatting only; no SQL (amendment below)
internal/meta/session.go     \x, \timing, \o, \limit, \format
internal/meta/conn.go        \c, \q
internal/meta/dialect.go     the one switch on Deps.Driver
internal/meta/*_test.go      parse, golden and fake-schema tests
internal/meta/testdata/      help.golden, per-driver describe goldens
```

## Code Style

One table row per command. Dispatch, usage errors, batch refusal and `\?` all read it:

```go
var commands = []entry{ // Commands() exports the Command part
	{Command{Name: `\d`, Usage: `\d [name|pattern]`, Help: "list relations, or describe one or each match", Arg: ArgRelation, Batch: true}, cmdDescribe},
	{Command{Name: `\l`, Aliases: []string{`\list`}, Usage: `\l`, Help: "list databases", Batch: true}, cmdDatabases},
	{Command{Name: `\x`, Usage: `\x [on|off|auto]`, Help: "vertical output"}, cmdExpanded},
}

type call struct {
	ctx   context.Context
	h     *Handler
	s     *repl.Session
	out   io.Writer
	args  []arg // Text, Quoted
	batch bool
}
```

A handler returns `(repl.MetaResult, error)`. Usage errors use one helper, `usage(c, msg)`, so every message has the same shape.

## Testing Strategy

Target: at least 85% statement coverage of `internal/meta` from unit tests (no server); the integration tests do not count toward it.

- **Parsing, table-driven** (`args_test.go`): `\dt`, `\dt;`, `\dt ;`, `  \dt  pa*  `, `\DT` (unknown), `\dZ` (unknown), `\d"x"` (unknown), `\d+` and `\dTS+` (known), `\` (unknown), `\c "my db" bob`, `\c 'a''b'`, `\c "a""b"`, an unterminated quote, `\o C:\out\f.txt` (backslashes kept), `\d a.b`, `\d "a.b"`, `\d a."b.c"`, `\d a.b.c` (error), a 100-rune argument in an error (cut at 40).
- **Dispatch:** every row of the command table: a known command with a bad count returns `handled = true` with an error containing the usage; an unknown word returns `handled = false` and no error, and its arguments are not parsed (`\foo "x`); `\n`, `\ns x`, `\ns! x`, `\nd x` are `handled = false`; aliases route to the same command; no handler panics with a nil `Cache`, nil `Databases` or nil `Session.Output` fields.
- **Names and patterns:** PostgreSQL folds unquoted to lower case and keeps quoted; MySQL and SQLite match exactly, else the single case-insensitive match, else the ambiguity error; `*` and `?`; `*.*`; PostgreSQL's default `\dt` honours `SearchPath`; MySQL with an empty snapshot gives the empty table and the `no database selected` notice.
- **Describe**, with a fake `Schema` built from `schema.NewSnapshot` (`SPEC-schema.md`): the fixture from `SPEC-schema.md` (`parent`, `child`, view `v`) gives golden text for `\d child` and `\d parent` (with `Referenced by`), `\d v`, in `table`, `fancy_grid`, `vertical`, and `csv` (columns only) and `json`. Missing relation message. A column default of `''` and a name with a space and a quote.
- **Freshness:** `Refresh` is called once per `\dt` and `\d`, synchronously (it has returned when `Run` returns, no goroutine left); a fake `Refresh` that blocks until its ctx ends, with the bound set to 20 ms by the test, returns the previous snapshot plus the stale notice, or the "still loading" error when the snapshot is nil; cancelling the parent ctx makes `Run` return `ctx.Err()` at once; a failing `Refresh` does the same as a timeout; `Refresh` is not retried inside one command; `InTxn = true` never calls `Refresh`, gives the `inside a transaction` notice with a snapshot and `schema not loaded yet` without; `\refresh` in a transaction does the same; `schema.ErrUnsupported` and a nil `Cache` give the unavailable message.
- **Escaping:** a relation named `a\x1b[31mb` in `\dt` with `Terminal = true` contains no ESC byte in table, grid, vertical and CSV output, nor in the `\d` title, the not-found message and the ambiguity error (`EscapeText`).
- **Session commands:** `\x` toggle, `on`, `off`, `auto`, and the `xPrev` rule; `\timing`; `\o file`, `\o`, `\o |cmd` and `\o >>f` error; `\limit 0`, `\limit 5`, `\limit -1`, `\limit x`, no argument; `\format` each name, an unknown name; `\format` clears `xPrev`; the notices.
- **`\c` and `\l`:** the table of `(args, driver, input Settings, output Settings)` above, including password cleared on a user change and kept on a database change, SQLite one argument and the two-argument error, `Reconnect` is pure (called twice, same result, input unchanged); `\l` with a fake `Databases` for each dialect, the `Current` mark, the SQLite `File` column, and an error passed through.
- **Help:** golden `help.golden` (with and without `ExtraHelp`, which appears after the table lines); a test that every command and alias in the table appears; `Commands()` returns a copy (mutating it changes nothing) and carries the `Arg` kinds.
- **Batch:** `\dt`, `\d t`, `\l`, `\q`, `\?` run and write to `w`, `handled = true`; `\q` returns `quit = true`; `runSQL` is always empty; a notice (stale schema) is written to the stderr writer, not `w`; `\x`, `\timing`, `\o`, `\limit`, `\format`, `\c`, `\refresh` return `not available in batch mode` with `handled = true`; an unknown command returns `handled = false` and no error. (Saved-then-meta composition and the `unknown command` error are `cmd/dbcli`'s test.)
- **Integration** (`-tags integration`, per driver, with a real `connection.Conn`, `schema.Cache`, `execute.Runner` and `Handler`):
  - the fixture from `SPEC-schema.md`: `\dt` lists `parent` and `child` and not `v`; `\dt pa*` lists `parent`; `\d child` shows the columns with their native types, the unique index, the foreign key and `Referenced by` on `parent`; `\l` lists the connected database (`main` on SQLite);
  - **`\c` to another database:** create a second database (a second file on SQLite) with one table; apply `MetaResult.Reconnect` to the live `Settings`, `connection.Connect` with the result, build a new `Handler`: `\dt` shows the other database's table and not the first's; the first connection is closed once;
  - **`\c` after the backend was killed:** PostgreSQL `pg_terminate_backend` of the session's pid from a second connection, MySQL `KILL <connection id>`, SQLite by closing `Conn.Session` (there is no server to kill; recorded). `execute` returns `ErrConnLost`; `\c` with no argument gives a working connection and `select 1` succeeds;
  - **open transaction** (PostgreSQL, SQLite): `BEGIN; CREATE TABLE tx_only (...)` on the session with `Session.InTxn = true`: `\dt` returns at once without calling `Refresh`, does not list `tx_only` and prints the `inside a transaction` notice; after `COMMIT` with `InTxn = false` it lists it; the same for a failed transaction on PostgreSQL (`InTxn` is true);
  - `create table t2 (...)` then `\d t2` on the next command shows it (the `Refresh` rule, no `Kick` needed);
  - batch: `Batch` run over the same fixture prints the same `\dt` text as the interactive handler in `csv`.
- **Race:** `go test -race ./internal/meta/...`.
- Linux, macOS and Windows for unit tests; integration on Linux in CI.

## Boundaries

- **Always:** read catalog data through `schema` (snapshot, `ListDatabases`); render through `output.RenderTable` with the options from `Session.RenderOptions()`; escape names with `output.EscapeText` outside tables; bound every wait and honour `ctx`; call `Refresh` synchronously and never inside a transaction; parse arguments only after the command word matched; return `handled = false` only for an unknown command; keep passwords out of errors and notices; make `Reconnect` a pure function.
- **Ask first:** a new command in the table; a catalog query in this package; any dependency; a flag that changes how a command parses (for example case-insensitive names); `\o` append or pipe; `\i`.
- **Never:** send SQL on `Conn.Session` or any user statement from this package; write to the `\o` file here; print to stdout or stderr directly (everything goes to `out` or `MetaResult.Notice`; the batch adapter writes notices to its `stderr` argument); call `Cache.Kick` or `Invalidate`; start a goroutine that outlives `Run`; claim `\n`, `\ns`, `\ns!` or `\nd`; change `Driver`, `Host`, `Port`, `ReadOnly`, TLS or SSH settings in `Reconnect`; add a Co-Authored-By or any tool mention to output text.

## Success Criteria

1. On PostgreSQL, MySQL and SQLite, `\dt`, `\d <table>`, `\l`, `\c` and `\q` work (`SPEC.md` v1 criterion 6): the integration tests above pass on all three.
2. `\d <table>` shows each column's name, type, nullability and default, the indexes, the foreign keys and the referencing tables, on all three drivers, matching the goldens.
3. `\c <database>` yields a working connection to the other database, and `\c` after the backend was killed recovers, on all three drivers.
4. Inside an open or failed transaction (`Session.InTxn`) `\dt` and `\d` never call `Refresh`, neither block nor fail, and show the last snapshot with a notice.
5. Outside a transaction, a table created a moment ago shows in `\dt` and `\d` without waiting for a prompt `Kick`.
6. A hostile relation name cannot put a control byte on the terminal in any format.
7. With a slow or failing refresh a command returns within 10 s with the last snapshot and a notice, or an error naming the cause; Ctrl+C returns it at once.
8. `dbcli -c '\dt'` prints the list; `\x`, `\timing`, `\o`, `\limit`, `\format`, `\c` and `\refresh` fail with `not available in batch mode`.
9. `\?` lists every command and alias in the table, from the table.
10. An unknown command (and saved's `\n` family) is `handled = false` in `Run` and in `Batch`; a known one with bad arguments is an error with usage.
11. Statement coverage of `internal/meta` is at least 85%.
12. On PostgreSQL every `\dX` in the amendment's table lists the fixture object, and its `+` form adds the listed columns. `\d` with no name lists the object kinds of the amendment, and `\d+` with no name adds the extra columns to the same rows.
13. `\d+ <name>` on PostgreSQL prints the description and then the `DDL` section: `pg_get_viewdef` text for a view, `pg_get_functiondef` for a function, `pg_get_indexdef` for an index, and the built `CREATE TABLE` with its indexes for a table, with the comment line the amendment gives.
14. On MySQL/MariaDB and SQLite, `\d`, `\dt`, `\dv` and `\dm` work as before, `\d+ <name>` prints the server's own `CREATE` statement, and every other `\dX` and every `+` listing prints `not available for driver <name>`.
15. Patterns and names containing `%`, `_` or `\` match only themselves.
16. No query in `internal/schema` selects a password column, and no output contains one.
17. Inside an open transaction the on-demand commands work and show committed state with no notice; the snapshot kinds keep criteria 4 and 5.
18. Every `\dX` and `\dX+` appears in `\?` and in completion, from the command table.

## Spikes

None block this module. Checked: `SPEC-config.md` defines `Settings` with `Driver`, `Host`, `User`, `Password`, `Database` (and the flags `ReadOnly`, TLS and SSH ones that `Reconnect` must not change); the names used here match.

## Decisions

- **In-memory rendering (b)** over catalog SQL (a) and a fake driver (c), for one source of truth with completion, no second SQL set, and no session use (details above). The cost is one small entry point in `output`.
  The amendment of 2026-12-10 keeps this for snapshot facts. Its on-demand facts are queried in `internal/schema`, as `ListDatabases` is, and meta only formats them.
- **Refresh on every `\dt` and `\d` outside a transaction, synchronous, with a 10 s bound, a ctx-cancellable wait and a stale fallback**, because `Snapshot` cannot say whether it is current and the test of any listing command is "I just created it". The price is one catalog load per command; `SPEC-schema.md` targets 2 s for 1,000 tables.
- **Snapshot data only.** `\d` therefore has less than psql (see the shortcuts). Adding a fact is a `schema` change first.
- **`\dt` is tables only; `\d` with no name lists every kind.** This keeps `\dv` and `\di` out of v1 without hiding views.
- **Case-sensitive command words.** Leaves uppercase letters for later commands.
- **`\c` edits `Settings` and nothing else.** All connection work, prompting and the swap stay in `repl` and `connection`.
- **`\o` has no append and no pipe in v1,** and the file stays `repl`'s.
- **No `\pset`.** `null_string` is the config key; `\format`, `\limit` and `\x` cover the other common switches.
- **Notices are separate from result text,** so `\o file` receives data and not "Timing is on.". Every status line is a Notice; batch writes them to stderr.
- **No refresh inside a transaction** (`Session.InTxn`): the scope read would use the user's session. Batch cannot know, so it records the shortcut above.
- **Arguments are parsed after the command word matches;** `Commands()` is exported for `\?` and completion; saved's commands come in through `Deps.ExtraHelp`, never named here.
- **Names printed outside tables go through `output.EscapeText`.**
- Amended for `SPEC-output.md`: `Table`, `RenderTable`, `EscapeText` (applied). Amended for `SPEC-schema.md`: `NewSnapshot`, no `Snapshot.Databases`, `\l` live (applied). Amended for `SPEC-repl.md`: `MetaResult.Notice`, `Session.RenderOptions()`, `Session.InTxn`, handler text presented like `Rows`, `Handler.Run` inside a `tea.Cmd`. Amended for `SPEC-non-interactive.md`: the `Meta` signature and the saved-then-meta composition.
- **No automatic anything:** `\c` does not guess a profile or host; nothing reconnects on its own.
- Amended for v2 (2026-12-10): `dialectOf` maps `cockroachdb`, `yugabytedb`, `redshift` like `postgres`, `tidb` like `mysql`, and `mssql` to `pathOnly` (lists show the default schema). Other v2 drivers use the default dialect. `\#` on SQL Server uses `IS_SRVROLEMEMBER('sysadmin')`. `TestV2Drivers` (`internal/meta/v2_integration_test.go`, `-tags integration,v2`) runs `\dt`, `\d`, `\l` on every v2 server.

## Required amendments to other specs

Approved by the user in the merge review; each editor applied its own file.

1. **`SPEC-output.md`: applied.** `Table`, `RenderTable` (one shared row source with `Render`, byte-identical in every format) and exported `EscapeText`; JSON escapes DEL and C1.
2. **`SPEC-repl.md`: applied by the repl editor.** `Notice string` on `MetaResult`; `Session.RenderOptions()`; text a handler writes to `out` is presented like a `Rows` result without the `(N rows)` line; new `Session.InTxn`; `Run` inside a `tea.Cmd`. Dropped: the line "Ctrl+C is ignored while a meta command runs" (the Ctrl+C rule of `repl` stands and waits are cancellable). Not applied: a `Completion.End` field (later).
3. **`SPEC-schema.md`: applied.** `NewSnapshot(searchPath, rels)`. Changed: no `Snapshot.Databases`; `\l` stays live.
4. **`SPEC-non-interactive.md`: applied by its editor.** `Meta` returns `(quit, runSQL, err)`; the adapters return `handled` too, so meta no longer errors on an unknown command and `cmd/dbcli` composes saved, meta, "unknown command".
5. **`SPEC-completion.md`: no change.** `cmd/dbcli` converts `Commands()` to `completion.MetaCommand`.

## Open Questions

None from 2026-12-09, answered with the recommended option: `\dt` and `\d` refresh on every call; `\o` to a file only; `\d` in csv or json prints columns only; `\password` is a later spec. (`\dv` and `\di` stay later; `\df`, `\dn` and `\du` were later and are now in scope, see the amendment.)

**Open, from the 2026-12-10 amendment:**

1. **Resolved 2026-12-10: `\d+ <name>` prints DDL** (the user's request). Still to confirm: `\d` with no name lists every object kind of the family (the amendment's reading), and `\d+` with no name adds extra columns without DDL.
2. **Exact DDL for PostgreSQL tables.** Only `pg_dump` gives it, and dbcli does not depend on it. The built `CREATE TABLE` is approximate and labelled as such.
3. **`\dp` column privileges and policies** are not shown in v1.
4. **Other pgcli letters**: `\dFd`, `\dFp`, `\dFt` (text search parts) and the `S` variants other than `\dT` are out of v1.
