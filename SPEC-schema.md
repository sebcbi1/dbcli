# Spec: schema (module id `schema`)

Part of `SPEC.md`. Depends on: `connection` (the `DB` pool, one scope read on `Session`, `Conn.Interrupt`, and `Driver.Name()`). Used by: `completion` (names and columns), `meta-commands` (`\dt`, `\d`, `\l`), `repl` (`Kick` at each prompt), `meta-commands` (`Refresh` for `\refresh`, `\dt` and `\d`), and `execute` (`Invalidate` after DDL and after session-state statements).

## Objective

Know what relations exist in the database the user is working in (tables, views, their columns, indexes and foreign keys), keep a snapshot of that in memory, and let completion and meta-commands read it without waiting for the database.

Success looks like: after `Connect` and the first prompt, completion for table and column names works within a second or two on a normal database; typing never waits for a catalog query; after `USE shop` or `SET search_path`, the next prompt uses the new scope; and a table created in the session and committed appears after the next prompt.

## Scope

- **In:** relations and their columns, indexes and foreign keys, for PostgreSQL, MySQL/MariaDB and SQLite; the scope that decides how an unqualified name resolves (search path, or current database); the list of databases for `\l`.
- **Out:** functions, sequences, triggers, comments, privileges, statistics, row counts. `SPEC-meta-commands.md` (amendment, 2026-12-10) adds sequences, routines, roles, schemas and definitions as on-demand reads that are not in the snapshot; this spec does not change the snapshot. Session temporary tables are also out (see Decisions).
- **Two reads of the user's state, both bounded:**
  - Bulk loads use `Conn.DB` only. They never touch the user's transaction, and they see committed data only.
  - One scope read on `Conn.Session` at the start of each load, to learn the session's current database or search path. It is one small query, runs synchronously at a prompt while no statement is running, and is limited to 2 s by a timer that calls `Conn.Interrupt`, never a context deadline. It is the only use of `Session` in this package. It amends the connection rule that schema never uses `Session` (Open Question 3).

## Tech Stack

- Go standard library: `database/sql`, `sync/atomic`, `context`, `time`.
- Depends on `connection` for `*Conn`. Does not import a driver library.
- No new dependency.

## Design

### Snapshot

```go
package schema

type Kind int // Table, View, MaterializedView, ForeignTable

type Column struct {
	Name       string
	Type       string // as the database reports it, e.g. "integer", "varchar(40)", "INTEGER"
	Nullable   bool
	Default    string // SQL text of the default, "" if none
	PrimaryKey bool
}

type Index struct {
	Name    string
	Columns []string
	Unique  bool
	Primary bool
}

type ForeignKey struct {
	Name       string
	Columns    []string
	RefSchema  string
	RefTable   string
	RefColumns []string
}

type Relation struct {
	Schema      string // database name for MySQL, "main" for SQLite
	Name        string
	Kind        Kind
	Columns     []Column
	Indexes     []Index
	ForeignKeys []ForeignKey
}

// Snapshot is immutable once built. Readers never lock.
type Snapshot struct {
	Loaded     time.Time
	SearchPath []string // the scope it was built for: the session's search path (PostgreSQL), current database (MySQL), or "main" (SQLite)
}

// Relations returns every relation, sorted by schema then name.
func (s *Snapshot) Relations() []*Relation

// Lookup resolves one name (SearchPath order, first match wins) or two (schema, name). Names are
// compared exactly; the caller handles quoting and case.
func (s *Snapshot) Lookup(parts ...string) (*Relation, bool)

// NewSnapshot is the one constructor: it sorts rels by schema then name and sets Loaded to now.
// The loader builds every snapshot with it, and tests of completion, meta and schema use it for
// fakes. There is no Databases field: \l is a live ListDatabases query.
func NewSnapshot(searchPath []string, rels []*Relation) *Snapshot
```

### Cache

```go
// Cache holds the snapshot for one Conn. The zero value is not usable; use NewCache.
type Cache struct{ /* unexported */ }

// NewCache calls onErr(ErrUnsupported) once, at once, if the driver has no catalog.
func NewCache(c *connection.Conn, onErr func(error)) *Cache

// Snapshot returns the current snapshot without blocking. It is nil until the first load finishes.
func (k *Cache) Snapshot() *Snapshot

// Kick starts a background load if there is no snapshot, or the snapshot is stale (Invalidate ran
// since it was built), and no load is running and the last load did not fail. Only then does it
// read the session's scope. It never waits for the load. It returns the error of the scope read,
// and starts nothing on error. repl calls it at each prompt, only outside a transaction.
func (k *Cache) Kick(ctx context.Context) error

// Invalidate marks the snapshot stale, and clears a failed load's block on retry. execute calls it
// after a DDL statement succeeds, and after a session-state statement (USE, SET, RESET, DISCARD).
// An Invalidate during a running load marks that load's result stale too.
func (k *Cache) Invalidate()

// Refresh reads the scope and loads now, waiting for a running background load first. For
// \refresh and meta's \dt and \d. On error it keeps the previous snapshot and returns the error.
// Cancelling ctx stops the wait for a running load and the pool load; it never reaches the scope
// read, which only its 2 s timer and Conn.Interrupt stop. Refresh returns only after an in-flight
// scope read has ended, so no read on Session outlives the call (a cancel can take up to 2 s).
func (k *Cache) Refresh(ctx context.Context) error

// Close cancels a running load. It is called before Conn.Close.
func (k *Cache) Close()

// ListDatabases returns the database names for \l. It is not cached: it is one query on demand.
func ListDatabases(ctx context.Context, c *connection.Conn) ([]string, error)
```

Rules:

- **One load at a time.** A `Kick` while a load runs starts nothing. The next prompt catches up.
- **A failed load** keeps the previous snapshot (or stays nil) and calls `onErr` once, with a message that names the step. `Kick` does not retry until `Invalidate` or `Refresh` runs. A broken catalog reports once, not at every prompt.
- **A load** takes one connection from `Conn.DB`, so all its queries see one consistent view, and returns it when the load ends. It has a 30-second timeout. `// shortcut: fixed 30 s catalog timeout, not a setting, until a user needs one`.
- **The scope read** has a 2-second limit, enforced by a timer that calls `Conn.Interrupt`, the approved stop path. A context deadline is not used, because on MySQL a cancelled statement closes the pinned session. `// shortcut: 2 s limit on the scope read; on a slow link, the prompt shows no new names until the next one`.
- **Steady state reads nothing from the session.** A prompt with a fresh snapshot costs no round trip.

### Catalog per driver

Catalog SQL lives in this package, one file per driver, selected by `Conn.Driver.Name()`:

```go
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type catalog interface {
	scope(ctx context.Context, s queryer) ([]string, error)                       // run on Session
	relations(ctx context.Context, q queryer, scope []string) ([]*Relation, error) // run on one pool connection
	databases(ctx context.Context, q queryer) ([]string, error)                   // run on the pool
}
```

An unknown driver name gives `ErrUnsupported`, reported once by `NewCache`. `Kick` then starts nothing and returns nil. `Refresh` returns the error. Completion reports that it is unavailable for this driver. A v2 driver adds one file.

| Fact | PostgreSQL | MySQL / MariaDB | SQLite |
|---|---|---|---|
| scope (Session) | `current_schemas(false)` | `DATABASE()`; NULL gives an empty scope and no load | no query: `main` |
| relations (pool) | `pg_class` with `relkind` r, p, v, m, f, joined to `pg_namespace` | `information_schema.TABLES` where `TABLE_SCHEMA` is the scope | `sqlite_master` with `type` table or view, excluding names `sqlite_%` |
| columns | `pg_attribute` (`attnum > 0`, not dropped), `format_type`, defaults from `pg_attrdef`, primary key from `pg_constraint` | `information_schema.COLUMNS` | `pragma_table_xinfo(m.name)` joined to `sqlite_master` |
| indexes | `pg_index`, with `indkey` unnested | `information_schema.STATISTICS` | `pragma_index_list(m.name)`, joined to `pragma_index_info(il.name)` |
| foreign keys | `pg_constraint` with `contype = 'f'`, `conkey` and `confkey` unnested | `information_schema.KEY_COLUMN_USAGE` where `REFERENCED_TABLE_NAME` is not null | `pragma_foreign_key_list(m.name)` |
| databases (`\l`, pool) | `pg_database` where not `datistemplate` | `information_schema.SCHEMATA` | `main` only |
| excluded | `pg_catalog`, `information_schema`, `pg_toast*`, `pg_temp*` | none (current database only) | `sqlite_%` names |

- **One query per fact, across all relations.** Never one query per table. At 1,000 tables over an SSH tunnel, per-table queries would blow the 2 s budget.
- **PostgreSQL arrays are unnested in SQL**, with `unnest(...) WITH ORDINALITY ... ORDER BY ord`, so every value is a plain row. This package imports no driver library, so it cannot scan a PostgreSQL array through `database/sql`.
- **SQLite uses table-valued pragma functions**, joined to `sqlite_master`, with the table name passed as a value. There are no `PRAGMA` statements and no identifier quoting.
- **Fixed SQL only.** Bind parameters carry values. No user text reaches a catalog query, and every catalog query is a read.

### Scope per database

- **PostgreSQL:** all non-excluded schemas are loaded, so `schema.name` always resolves. The session's search path (`current_schemas(false)`) is only the order `Lookup` uses for unqualified names. It is not a filter. `SET search_path = app, public` takes effect at the next prompt after `execute` invalidates.
- **MySQL/MariaDB:** the session's current database is the scope, and it filters the load. `DATABASE()` NULL gives an empty snapshot with no error and no load query. `USE shop` takes effect at the next prompt after `execute` invalidates. Other databases appear only through `ListDatabases`. `\c` makes a new `Conn`, so it gets a new `Cache`.
- **SQLite:** `main` only. Attached databases belong to the session, and the pool cannot see them.

### On-demand objects (amendment, 2026-12-10)

Listings that are not relations (sequences, routines, roles, schemas, domains, types, extensions, privileges, tablespaces) and the definition of one relation are read on demand, not cached. Each is one exported function in this package, called by `cmd/dbcli` through `Deps` closures in `internal/meta` (`SPEC-meta-commands.md`, amendment). An optional interface, `objectCatalog`, is implemented by the PostgreSQL catalog only; a driver without it gets `ErrUnsupported`, so the other catalog files need no stubs. The functions take the pool (`Conn.DB`) and return `Listing{Columns, Rows}` or the definition text. The same bounds as `ListDatabases` apply: a fixed query per command, a bind value for each pattern with `LIKE ... ESCAPE`, the 10 s refresh bound and `ctx`.

## Commands

```
go test ./internal/schema/...
go test -tags integration ./internal/schema/...     # needs the compose stack for PostgreSQL and MySQL
go test -race ./internal/schema/...
```

## Project Structure

```
internal/schema/schema.go              Snapshot, Relation, Column, Index, ForeignKey, Lookup
internal/schema/cache.go               Cache: Snapshot, Kick, Invalidate, Refresh, Close
internal/schema/catalog.go             catalog interface, registry by driver name, ListDatabases, ErrUnsupported
internal/schema/catalog_postgres.go    PostgreSQL catalog SQL
internal/schema/catalog_mysql.go       MySQL / MariaDB catalog SQL
internal/schema/catalog_sqlite.go      SQLite catalog SQL (table-valued pragma functions)
internal/schema/objects_postgres.go    on-demand listings and definitions for `\dX`, `\d+ <name>` (amendment 2026-12-10, not in the snapshot)
internal/schema/testdata/              fixture.sql per driver, golden snapshot per driver
```

## Code Style

```go
func (k *Cache) Snapshot() *Snapshot { return k.snap.Load() }
```

`snap` is an `atomic.Pointer[Snapshot]`. Readers take no lock.

## Testing Strategy

- **Fixture:** the same logical schema on each driver. `parent(id integer primary key, name text not null default 'x')`, `child(id, parent_id references parent(id) on delete cascade, unique (parent_id, id))`, and view `v` over `parent`. Golden snapshots per driver, with the database's own type names.
- **Unit tests** (no server, fake catalog and fake session that counts scope reads): `NewSnapshot` sorts, sets `Loaded` and keeps `SearchPath`; `Lookup` with search-path order, two-part names, and missing names; `Relations` sorting; `Refresh` failure keeps the previous snapshot and calls `onErr`; `Snapshot` returns immediately while a slow fake load runs; `Kick` does not start a second load while one runs; `Kick` with a fresh snapshot reads nothing from the session; `Invalidate` followed by `Kick` reads the scope again and reloads; a failed load is not retried by `Kick` until `Invalidate` or `Refresh`; a failed scope read makes `Kick` return the error and start no load; an unknown driver gives `ErrUnsupported` from `NewCache` once, and `Kick` returns nil.
- **Integration** (`-tags integration`), per driver:
  - the golden snapshot matches the fixture;
  - SQLite: a table named `odd "name"` (a space and a quote) loads with its columns;
  - PostgreSQL: a table with the same name in `public` and in schema `other` resolves unqualified to `public`; after `SET search_path = other, public` on the session, `Invalidate` and `Kick` resolve it to `other`; `other.name` always resolves to the second;
  - MySQL: with no database selected, the snapshot is empty and there is no error; after `USE shop` on the session, `Invalidate` and `Kick` load `shop`; after `USE other`, the same switches to `other`;
  - a table created on `Session` and committed appears after `Invalidate` and `Kick`; inside an open transaction, `Refresh` does not show it yet, on PostgreSQL and SQLite;
  - a scope read stalled on a fake session is stopped by the timer through `Conn.Interrupt`, and the session still answers afterwards (MySQL, with a `sleep`);
  - a 1,000-table fixture loads in under 2 s (recorded, not a gate; runs only with `DBCLI_SLOW=1`, since creating the MySQL fixture takes minutes). Measured on the local compose stack: PostgreSQL 44 ms, MySQL 35 ms.
- **Race:** `go test -race` with concurrent `Snapshot` readers during `Kick` and `Refresh`.
- **Target:** at least 85% statement coverage of the package from unit tests, excluding the catalog files, which the integration tests cover.

## Boundaries

- **Always:** load through `Conn.DB`, one query per fact; read `Session` only for the scope read at the start of a load; bound that read with `Conn.Interrupt`, never a context deadline; use fixed SQL with bind values. Exception (amendment 2026-12-10): MySQL/MariaDB `SHOW CREATE TABLE` and `SHOW CREATE VIEW` take the snapshot's own name, quoted with backticks (inner backticks doubled), never the user's text, because `SHOW` takes no bind value; keep the last good snapshot on failure; keep `Snapshot` non-blocking.
- **Ask first:** new catalog facts that need new SQL (routines, sequences, triggers). The 2026-12-10 amendment asks for them, and the request is approval only once the user has approved that amendment; loading databases other than the current one; using `Session` for anything besides the scope read; a config key for the cache (for example to turn it off); moving catalog SQL into driver packages.
- **Never:** send user text to a catalog query; hold a `DB` connection beyond one load; read `Session` while a user statement is running; cancel a statement's context to stop the scope read; reload while the session is inside a transaction (the caller's job, see `repl`).

## Success Criteria

1. Each v1 driver's integration test produces the golden snapshot for the fixture, including columns (name, type, nullability, default, primary key), indexes and foreign keys.
2. `Snapshot` returns without waiting while a load is running (unit test with a slow fake).
3. PostgreSQL: the unqualified name resolves to `public` by default, and after `SET search_path` on the session, `Invalidate` then `Kick` resolve it to `other`.
4. MySQL: connecting with no database gives an empty snapshot; after `USE shop`, `Invalidate` and `Kick` fill it; after `USE other`, they switch it.
5. A committed `CREATE TABLE` made on the session appears after `Invalidate` and `Kick`, and an uncommitted one does not (PostgreSQL and SQLite).
6. A failed load keeps the previous snapshot, reports the error once, and is not retried at each prompt.
7. A failed scope read makes `Kick` return the error and start no load.
8. A `Kick` with a fresh snapshot performs no session read (unit test with the counting fake).
9. An unknown driver name gives one `ErrUnsupported` report and no panic.
10. `go test -race` passes for the package.
11. The package reaches the coverage target in the Testing Strategy.

## Spikes

None. The SQLite identifier-quoting spike is gone: the table-valued pragma functions take the name as a value, so there is nothing to quote. The table named `odd "name"` stays as an integration test.

## Decisions

- Catalog SQL is in `schema`, not in the driver packages. This follows `SPEC-driver-postgres.md`, which left the decision to this spec. It keeps the approved driver specs unchanged. A v2 driver adds one file here. (Open Question 1 is the alternative.)
- **Eager load:** columns, indexes and foreign keys for every relation are loaded at once. `// shortcut: no lazy column loading; a database with tens of thousands of tables loads slowly and uses memory per column, upgrade to per-relation loading when a user reports it`.
- **The first load starts at the first prompt**, through `Kick`. There is no load at `Connect`, so the first query the user runs is not competing with one.
- **Scope changes are invalidations.** `execute` calls `Invalidate` after `USE`, `SET`, `RESET` and `DISCARD`, as well as after DDL. The next prompt reloads, and the reload reads the new scope. Steady-state prompts cost no round trip. `// shortcut: a scope change made by a function call (set_config) is not seen until the next Invalidate or \refresh`.
- **DDL reload:** after a successful DDL statement, `execute` calls `Invalidate`. `repl` calls `Kick` at the next prompt, but only when the session is not in a transaction. So DDL in an open transaction is picked up at the first prompt after `COMMIT` or `ROLLBACK`. (Open Question 2 is whether to do this automatically.)
- **MySQL DDL commits implicitly.** A DDL inside `BEGIN` ends the transaction on the server, so the `repl`'s in-transaction flag is wrong until it is reset. The reload then arrives later than the DDL. This is a note for the `repl` spec, not a change here.
- **Temporary tables are not shown** on PostgreSQL or SQLite, because the pool cannot see the session's temporary objects. `// shortcut: temp tables are missing from completion; fixing it needs catalog queries on the pinned session, which the connection spec rules out`.
- `ListDatabases` is not cached and uses the pool. `\l` is rare, and a stale list would be worse than one query. On SQLite it lists `main` only.
- Amended for `SPEC-meta-commands.md` and `SPEC-completion.md`: `NewSnapshot(searchPath, rels)` is the single constructor, used by the loader (applied once) and by tests of completion, meta and schema. There is no `Snapshot.Databases`: `\l` stays a live `ListDatabases` query and completion of `\c <db>` offers nothing in v1 (shortcut recorded in `SPEC-completion.md`). `Refresh` called by meta is synchronous with a cancellable wait (see `Refresh`).
- A snapshot records `Loaded`, so `\refresh` output and any staleness hint can say how old it is.
- Amended for v2 (2026-12-10): one catalog file per v2 driver (`catalog_mssql.go`, `catalog_clickhouse.go`, `catalog_cassandra.go`, `catalog_bigquery.go`, `catalog_snowflake.go`, `catalog_vertica.go`); the wire-compatible names reuse their family's catalog. Helper `driverConn(ctx, q, fn)` reads the driver's own connection through `sql.Conn.Raw` for drivers whose scope has no SQL query (Cassandra's keyspace, BigQuery's dataset and dataset list); for the scope it runs on `Session`, as the scope read already does, so the "only the scope read on `Session`" rule holds. Snowflake and Vertica catalogs are not tested against a server.

## Open Questions

1. **Where the catalog SQL lives.** The default is `schema`, one file per driver (see Decisions). The alternative is an optional `Introspector` interface that each driver implements. That is cleaner for v2 drivers, but it changes three approved driver specs. **Approved: the default.**
2. **Automatic reload after DDL.** The default is yes: `execute` invalidates after a successful DDL statement, and `repl` reloads at the next prompt outside a transaction. Without it, the user runs `\refresh` after every `CREATE TABLE`. **Approved: the default.**
3. **One scope read on `Session` at the start of each load.** This amends the connection rule that schema never uses `Session`. It runs only when a load starts, so it is at most one small query per scope change or DDL, bounded by a 2 s timer that calls `Conn.Interrupt`. Without it, a user who connects to MySQL without a database, or runs `SET search_path`, gets no completion for that scope until `\refresh`, which breaks the usual mycli `use shop` flow. **Approved.**
4. **Pool size: 2 slots is too few with MySQL `Interrupt`.** `SPEC-connection.md` step 7 sets `MaxOpenConns(2)`: one slot is the session and one is for loads. On MySQL, `Interrupt` runs `KILL QUERY` on the pool, so a Ctrl+C during a load waits for the load's slot, up to 30 s. The default is to amend `SPEC-connection.md` to `MaxOpenConns(3)`: session, load, and interrupt. **Approved; applied in `SPEC-connection.md`.**
