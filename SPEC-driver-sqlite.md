# Spec: driver-sqlite (module id `driver-sqlite`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

## Objective

Implement the `connection.Driver` interface for SQLite files and in-memory databases using `modernc.org/sqlite`, a pure-Go port that keeps the default build `CGO_ENABLED=0`. SQLite has no server, host, user or password, so most of this spec is about files: opening the right one safely, never creating a stray empty database by accident, and keeping the user's session when they press Ctrl+C.

Success looks like: `dbcli mydata.db` opens an existing database, `--create` makes a new one, read-only mode is enforced by the operating system rather than by convention, and `:memory:` databases are visible to both the session and the schema pool.

## Tech Stack

- `modernc.org/sqlite`. **New dependency, needs your approval.**
- Reported by a documentation check, to confirm on the module proxy before pinning: latest v1.64.0, `go 1.26.0` in its `go.mod`, bundled SQLite 3.54.1 (a second page mentions 3.53.4, so unsettled), pure Go, and listed for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64. License to confirm (I expect BSD-3-Clause).
- Binary size impact has not been measured; the release checklist should record it.
- Everything else is stdlib.

## Required changes to approved specs

These small amendments are part of this approval.

1. **`SPEC-config.md`: new key `create`** (boolean, default false), valid in a profile or `[main]`, with a `--create` flag and no env var. It is the only way to create a new database file.
2. **`SPEC-config.md`: positional argument.** An argument that is `:memory:` or ends in `.db`, `.db3`, `.sqlite` or `.sqlite3` (case-insensitive) selects driver `sqlite` with that path as the database, unless it matches a profile name (a profile wins). Also accepted: `sqlite:relative.db` and `sqlite:///absolute/path.db`; `sqlite://name` (a host) is an error. `Resolve` stays free of `os` calls, so there is no "does the file exist" check; a file without those extensions uses `--driver sqlite --database <path>`.
3. **`SPEC-connection.md`: error wording.** For a driver with `Network() == false`, errors name the `Database` instead of `host:port`.

## Design

```go
func init() { connection.Register(driver{}) }

func (driver) Name() string      { return "sqlite" }
func (driver) Schemes() []string { return []string{"sqlite"} }
func (driver) Network() bool     { return false }
func (driver) DefaultPort() int  { return 0 }
func (driver) IsAuthError(error) bool { return false } // no authentication
```

### Opening (`buildDSN(Target) (string, error)`)

`Target.Database` is the path. `Host`, `Port`, `User` and `Password` are ignored (so an ambient `DBCLI_HOST` cannot break a SQLite connection). An empty path is an error.

- **Always a `file:` URI**, built with `net/url` so `?`, `#`, `%` and spaces in a path are escaped. Plain paths cannot carry the `mode=` parameter.
- The path is made absolute with `filepath.Abs`, converted with `filepath.ToSlash`, and on Windows a drive path such as `C:/x.db` gets a leading `/` (`file:///C:/x.db`). The Windows form is unconfirmed by the docs and tested on the Windows CI runner.
- **Mode:**

| State | Parameter |
|---|---|
| `ReadOnly` | `mode=ro`: opened read-only by SQLite itself, so even DDL fails, and a missing file is an error instead of a new file |
| `create = true` | `mode=rwc` |
| otherwise | `mode=rw`: opens an existing file for writing and **never creates one**, so a typo does not silently become an empty database |

- If the file does not exist and `create` is off, `Open` returns `database file "x.db" does not exist (use --create to create it)` after an `os.Stat`, before SQLite's terse "unable to open database file". A "not a database" result (code 26) is reworded as `"x.db" is not a SQLite database`.
- **Pragmas** passed in the URI: `_pragma=busy_timeout(5000)`, and `foreign_keys` pinned to the sqlite3 shell's default (off) so behavior is the same whatever the library's default is. `journal_mode` is **never** set, because `WAL` rewrites the user's file.
- **Times:** no `_time_format`, `_inttotime` or `_texttotime` options. Values stay in the form SQLite stored them (see "Value types").

### In-memory databases

`:memory:` gives every pooled connection its own empty database, so the pinned `Session` and the schema pool (`DB`) would see different databases. For `:memory:` the driver therefore opens `file:dbcli-<pid>-<counter>?mode=memory&cache=shared`: one shared database per `Connect`, with a unique name so two connections in one process never collide. SQLite discourages shared-cache mode because of table-level locking; the integration test covers the session-plus-pool case, and the risk is accepted for an in-memory convenience feature.

### Cancel (a blocking spike)

The library calls SQLite's interrupt when the statement's context is cancelled, and the statement fails with code 9 (`SQLITE_INTERRUPT`). A reported issue (#198, v1.34.1) says the pooled connection then stayed broken. Whether that is fixed in the current version is not verified.

- If the same session still works after a cancel (a temporary table created before is still there, and for `:memory:` the data too), SQLite behaves like PostgreSQL: `Conn.Interrupt` simply calls the `CancelFunc`. No `SessionDriver` is needed.
- If the connection breaks, a Ctrl+C would lose an in-memory database completely, which is unacceptable. In that case implementation stops and I come back to you with options (an interrupt through the raw connection if the library exposes one, or pinning an older fixed version).

This test is the first thing to run after the dependency is approved.

### Read-only gaps to record

`mode=ro` is stronger than the PostgreSQL and MySQL read-only settings. The tests record what it does not cover: `ATTACH DATABASE 'other.db' AS x` followed by a write to `x`, and a WAL-mode database in a directory the user cannot write to (SQLite needs the `-shm` file for WAL readers). The `safety` module covers `ATTACH`.

### Value types

SQLite is dynamically typed, so the Go type follows the stored value, not the column declaration. Documented or expected (confirm in the type test): `INTEGER` → `int64`, `REAL` → `float64`, `TEXT` → `string`, `BLOB` → `[]byte`, `NULL` → `nil`. A `DATE`, `DATETIME` or `TIMESTAMP` column must come back as the stored `string` or `int64`, **never `time.Time`**. For the `output` spec this gives a simple rule: `[]byte` prints as hex, everything else prints as text. `ColumnTypeDatabaseTypeName` is the declared type and may be empty for expressions; the `output` spec must not depend on it for SQLite.

### Out of scope for v1

SQLCipher or other encrypted databases, loading C extensions, custom VFSs, and the `sqlite3` shell's dot-commands (`.tables`, `.schema`), which belong to the `meta-commands` spec.

## Commands

All SQLite tests use temporary files, so there is no server and no build tag.

```
Test:   go test ./internal/driver/sqlite/...
Vet:    go vet ./internal/driver/sqlite/...
Format: gofmt -l internal/driver/sqlite
Cross:  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/driver/sqlite/...
```

## Project Structure

```
internal/driver/sqlite/sqlite.go       → driver, buildDSN, error rewording
internal/driver/sqlite/sqlite_test.go  → all tests (temporary files)
```

## Code Style

```go
func buildDSN(t connection.Target, create bool) (string, error) {
	if t.Database == ":memory:" {
		return fmt.Sprintf("file:dbcli-%d-%d?mode=memory&cache=shared", os.Getpid(), nextMemID()), nil
	}
	p, err := filepath.Abs(t.Database)
	// ...
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(p), RawQuery: query.Encode()}
	return u.String(), nil
}
```

## Testing Strategy

Everything runs in plain `go test`, on the Linux, macOS and Windows CI runners.

- **`buildDSN` table:** spaces, `?`, `#`, `%`, unicode and a relative path; a Windows drive path on the Windows runner; the three `mode` rows; `:memory:` producing different names on two calls.
- **Real files (`t.TempDir()`):**
  - Opening files whose names contain each special character round-trips a row.
  - A missing file without `create` gives the reworded error and leaves **no file** on disk; with `create` it is created; with `ReadOnly` and `create` together it still does not create.
  - A file of random bytes gives the "is not a SQLite database" error; a directory path gives an error.
  - Read-only: `SELECT` works; `INSERT`, `CREATE TABLE` and `DROP TABLE` fail with code 8 (`SQLITE_READONLY`); `PRAGMA query_only=0` does not lift it; the `ATTACH` write and the WAL-in-read-only-directory cases are recorded.
  - Pragmas: `PRAGMA busy_timeout` is 5000, `PRAGMA foreign_keys` is 0, and `PRAGMA journal_mode` is unchanged from the file's own value.
- **In-memory:** a table created on `Session` is visible through `DB`; two `Connect` calls do not share data.
- **Cancel (the blocking spike):** a recursive-CTE query is cancelled after 200 ms, returns code 9 within 2 s, and afterwards the same session still answers, a temporary table made earlier still exists, and for `:memory:` the data is intact.
- **Concurrency:** while `Session` has an open write transaction, a read through `DB` succeeds (it cannot see the uncommitted data, which the `schema` spec must tolerate).
- **Types:** integer, real, text, blob and NULL; a `DATETIME` column holding text and one holding an integer both come back as `string` and `int64`, never `time.Time`; a `BOOLEAN` declared column; the `DatabaseTypeName` values are recorded in this spec.
- **Unicode:** an emoji and accents round-trip, including in the file name.
- `IsAuthError` is always false.
- Target: at least 85% statement coverage of `sqlite.go`.

## Boundaries

- **Always:** build the DSN with `net/url`; open with an explicit `mode`; set `busy_timeout`; keep the default build `CGO_ENABLED=0`.
- **Ask first:** adding any dependency besides modernc.org/sqlite; changing the default `mode` away from `rw`; setting any pragma that writes to the user's file; adding SQLite time or type conversion options.
- **Never:** create a file unless `create` is set; set `journal_mode`; open a user's database in a mode that bypasses locking (`nolock`, `immutable`); log a DSN containing a user path beyond the error messages above.

## Success Criteria

1. `go test ./internal/driver/sqlite/...` passes on Linux, macOS and Windows.
2. Files with special characters in their names open and round-trip data on all three operating systems.
3. A missing file without `create` yields the reworded error and creates nothing, including in read-only mode.
4. With `ReadOnly`, `INSERT`, `CREATE TABLE` and `DROP TABLE` fail with `SQLITE_READONLY`, and the `ATTACH` and WAL cases are recorded.
5. `:memory:` data written on the session is visible through the pool, and two connects are isolated from each other.
6. After a cancelled long query, the same session still works. If it does not, implementation stops and the options come back to you.
7. `PRAGMA foreign_keys` is 0 and `busy_timeout` is 5000 on a fresh connection, and `journal_mode` is never changed.
8. No SQLite value arrives as `time.Time`, and the type results are recorded in this spec.
9. The cross-build succeeds with `CGO_ENABLED=0` for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64.

## Decisions

(Approved with the proposed defaults.)

- Dependency `modernc.org/sqlite` is approved (Go minimum to be confirmed in the spike).
- Missing files are never created unless `create` / `--create` is set.
- The three amendments under "Required changes" are applied to `SPEC-config.md` and `SPEC-connection.md`.
- `Host`, `Port`, `User` and `Password` are silently ignored for SQLite.
- `foreign_keys` stays at the sqlite3 shell default (off).
- Amended after `SPEC-output.md`: implements `connection.ValueHints` (`IsBinary` is true for every type since TEXT arrives as `string`; `IsFloat32` always false), with one unit test.

## Open Questions

Spike T4 ran on 2026-12-09 (linux/amd64, Go 1.27.4) against `modernc.org/sqlite v1.64.0`.

- **Cancel: passes.** A recursive CTE on a pinned `*sql.Conn`, cancelled after 200 ms, returns at 200 ms. The same connection then answers `select 1`, a temp table made before is intact, and for the shared `:memory:` form the pool still sees the data. The error is the context's error (`context deadline exceeded` / `context canceled`), **not** a `*sqlite.Error` with code 9: callers detect an interrupt by the context error. No fallback is needed.
- **Version:** latest v1.64.0, `go 1.26.0` in its `go.mod` (matches ours), bundled SQLite 3.54.1. License: BSD-3-Clause (`LICENSE`, plus `LICENSE-SQLITE` public domain).
- **Defaults without pragmas:** `busy_timeout` 0, `foreign_keys` 0, `journal_mode` unchanged (`delete` for a new file).
- **Value types:** INTEGER → `int64`, REAL → `float64`, TEXT → `string`, BLOB → `[]byte`, NULL → `nil`, BOOLEAN → `int64`, an expression → `int64` with empty `DatabaseTypeName`. `DatabaseTypeName` is the upper-cased declared type.
- **Deviation (open question for the user):** a TEXT value in a column declared `DATE`, `DATETIME` or `TIMESTAMP` that parses as a time arrives as **`time.Time`**, whatever the DSN says (`rows.go`, no option disables it; `_texttotime` only widens it to typeless columns). An integer in such a column stays `int64`. Implemented as a shortcut: such values print through `output`'s `time.Time` formatting, so the stored text form is not preserved exactly. Options: accept; or wrap the driver's rows to re-format; or patch upstream.
- **Multi-statement:** `Exec("a; b; c")` runs every statement, and so does `Query("select 1; insert …")` (the insert ran). See `SPEC-sqllex.md` spike 1.
- **Windows `file:` form:** not run (no Windows machine); stays on the Windows CI runner.
- **T15 results:** `ATTACH DATABASE 'other.db'` under `mode=ro` then a write to the attached database **succeeds** (the gap is real; `safety` refuses `ATTACH`). The WAL-in-read-only-directory case was not run (needs a directory without write permission; root in CI ignores it). `ValueHints`: `IsBinary` is true for every type, `IsFloat32` false (one test). `Exec`/`Query` of `a; b` runs both (test `TestMultiStatementRunsAll`). The URL-encoded `_pragma` values are decoded by the library (`url.ParseQuery`).
