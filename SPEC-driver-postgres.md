# Spec: driver-postgres (module id `driver-postgres`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import), integration tests.

## Objective

Implement the `connection.Driver` interface for PostgreSQL using pgx v5 through `database/sql`. The driver turns a `connection.Target` into an open `*sql.DB`; it never parses config, prompts, tunnels or pings (all in `connection`).

Success looks like: `dbcli` connects to PostgreSQL 14 and later over TCP, TLS and Unix sockets, tunnelled or not, applies read-only mode natively, cancels a running query on Ctrl+C, and reports wrong passwords in a way `connection` can recognize.

## Tech Stack

- `github.com/jackc/pgx/v5` and its `stdlib` and `pgconn` subpackages. **New dependency, needs your approval** (it brings small transitive modules such as pgpassfile and pgservicefile).
- Reported by a documentation check, to confirm against the module proxy before pinning: pure Go (no cgo), minimum Go 1.25, PostgreSQL 14 and later supported.
- Everything else is stdlib.

## Design

```go
func init() { connection.Register(driver{}) }

func (driver) Name() string      { return "postgres" }
func (driver) Schemes() []string { return []string{"postgres", "postgresql"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 5432 }
```

### Building the pgx config (`buildConfig(Target) (*pgx.ConnConfig, error)`)

`pgx.ParseConfig` is the only supported way to get a `ConnConfig`, and it reads libpq environment variables, `~/.pgpass` and the service file by itself. Our settings were already merged with the right precedence in `config`, so every field dbcli manages is passed **explicitly** and cannot be overridden by the environment:

1. Build a URL with `net/url`, which handles escaping: scheme `postgres`, the user (no password), `host:port` (IPv6 via `net.JoinHostPort`), the database as the path, and `sslmode`. A host beginning with `/` goes in the `host` query parameter instead (Unix socket directory).
2. Call `pgx.ParseConfig(url)`.
3. Set `cfg.Password` from `Target.Password` only when it is non-empty. The password never goes into the URL string, so it cannot show up in a parse error.
4. Set `RuntimeParams["application_name"] = "dbcli"`, and `RuntimeParams["default_transaction_read_only"] = "on"` when `Target.ReadOnly`.
5. Open with `stdlib.OpenDB(*cfg)`.

Because the user is in the URL, pgx's `~/.pgpass` lookup (which happens at parse time when the password is empty) matches on the right user, host, port and database.

### TLS

| `Target` state | `sslmode` in the URL | After parsing |
|---|---|---|
| `ssl_mode` unset | `prefer` (explicit, so a stray `PGSSLMODE` cannot interfere) | pgx builds TLS and the plaintext fallback itself |
| `disable` | `disable` | no TLS, no fallbacks |
| `allow`, `prefer` | the same value | pgx builds the fallbacks itself |
| `require`, `verify-ca`, `verify-full` | `disable` | `cfg.TLSConfig = Target.TLS` (built by `connection`, with the original host as `ServerName`); `cfg.Fallbacks` must be empty |

- pgx documents that stale fallbacks must not remain when `TLSConfig` is set by hand; a unit test asserts the fallback list is empty in the last row.
- For a Unix socket host, TLS is ignored (libpq and pgx do the same), whatever `ssl_mode` says.

### Auth errors

`IsAuthError(err)` is true when `errors.As(err, *pgconn.PgError)` finds SQLSTATE `28P01` (invalid password) or `28000` (invalid authorization specification). Wrapped errors count.

The behavior when the server asks for a password and none was supplied is **not confirmed** by the docs. The integration test against a password-protected server decides it. If pgx returns a client-side error there instead of a `PgError`, `IsAuthError` matches that error type too.

### Query behavior

- **Cancel:** by default pgx handles a cancelled context by setting a deadline on the network connection, which closes it (`DeadlineContextWatcherHandler`, the default in current pgx v5; confirm the version in the spike). With the pinned `Session`, that would destroy `SET`s and open transactions, and the next statement would fail with `driver.ErrBadConn`. So this driver implements `connection.SessionDriver`, as `driver-mysql` does (see "Session id and interrupt" below), and a caller never cancels a statement's context.
- **No stale plans:** a long interactive session must keep working after DDL (`ALTER TABLE t ADD COLUMN ...` then `SELECT * FROM t`). The server-side prepared-statement cache would raise "cached plan must not change result type". The query mode is `QueryExecModeExec`, which avoids the cache and uses the extended protocol. `QueryExecModeSimpleProtocol` is rejected: it accepts `a; b` in one call, which would let a second statement pass the read-only guard in `SPEC-sqllex.md` (spike 1). A test proves the DDL case, and that `a; b` is refused.
- **One statement per call.** Splitting `a; b;` input into statements is the job of the repl and non-interactive modules, which need a tokenizer anyway.
- **Value types** come from the pgx stdlib adapter. A documentation check reports, and a test must confirm: bool → `bool`; int2/int4/int8 → `int64`; float4/float8 → `float64`; numeric, uuid, text and arrays → `string`; bytea, json and jsonb → `[]byte`; date, timestamp and timestamptz → `time.Time`; SQL NULL → `nil`. `ColumnTypeDatabaseTypeName` returns the uppercased type name (e.g. `BYTEA`, `JSONB`), or the OID as a string for unknown types. The `output` spec relies on these names to print `bytea` as hex and `json` as text, so the confirmed table is committed to this spec.

### Session id and interrupt (`SessionDriver`)

- `InitSession` runs `SELECT pg_backend_pid()` on the pinned session and returns the pid as the session id. Read-only is already set by the `RuntimeParams` above, so nothing else runs.
- `Interrupt(ctx, db, id)` runs `SELECT pg_cancel_backend($1)` on the pool (a second connection, which `connection` already allows to tunnel). The running statement fails with SQLSTATE `57014` (query canceled) and the session stays open; inside a transaction, the transaction is aborted, as on any statement error. A `false` result (no such backend, so the session is gone) is returned as an error.
- `pg_cancel_backend` on your own session is allowed for the same role, with no extra privilege.
- `// shortcut: a pooler in transaction mode (pgbouncer) hides the real backend, so the pid can name another client's backend or none. Not supported in v1; add a check when someone uses one.`

### Out of scope for v1

`COPY ... FROM STDIN` and `\copy`, LISTEN/NOTIFY, large objects, and showing server `NOTICE` messages (see Open Questions). PostgreSQL-compatible servers (CockroachDB, Redshift, Materialize) work on a best-effort basis with `driver = "postgres"` and an explicit port; they are not tested in CI and have no alias names. Per-database catalog queries for completion and `\d` commands belong to the `schema` and `meta-commands` specs, which decide where they live.

## Commands

```
Test:         go test ./internal/driver/postgres/...
Integration:  docker compose -f testdata/compose.yml up -d pg-oldest pg-latest pg-tls
              go test -tags integration ./internal/driver/postgres/...
Vet:          go vet ./internal/driver/postgres/...
Format:       gofmt -l internal/driver/postgres
Cross:        CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/driver/postgres/...
```

## Project Structure

```
internal/driver/postgres/postgres.go          → driver, buildConfig, IsAuthError
internal/driver/postgres/postgres_test.go     → unit tests, no server
internal/driver/postgres/integration_test.go  → build tag integration
testdata/compose.yml                          → pg-oldest (14), pg-latest, pg-tls (ssl=on)
testdata/pg-certs.sh                          → generates the test CA and server certs
```

## Code Style

`buildConfig` is a pure function of `Target`, which makes the environment-isolation test possible:

```go
func buildConfig(t connection.Target) (*pgx.ConnConfig, error) {
	u := url.URL{Scheme: "postgres", Path: "/" + t.Database}
	// host, port, user, sslmode ...
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}
	if t.Password != "" {
		cfg.Password = t.Password
	}
	return cfg, nil
}
```

## Testing Strategy

**Unit (no server):**
- `buildConfig` table: special characters in user, password and database (space, `@`, `/`, `'`, `%`, unicode), IPv6 host, Unix socket host, port.
- Environment isolation: with `t.Setenv` for `PGHOST`, `PGPORT`, `PGUSER`, `PGDATABASE`, `PGSSLMODE`, the resulting config uses the `Target` values.
- TLS rows of the table above, including empty fallbacks when `TLSConfig` is set, and TLS ignored for a socket host.
- Read-only and `application_name` runtime parameters.
- `IsAuthError`: `PgError` with 28P01 and 28000 are true (also wrapped with `%w`); 42P01 and plain errors are false.

**Integration (`-tags integration`):**
- Connect and `select version()` on the oldest (14) and latest PostgreSQL.
- Wrong password and empty password against a password-protected server are both recognized by `IsAuthError`.
- Read-only: `SELECT` works, `INSERT` fails with SQLSTATE `25006`. The test also records that `SET default_transaction_read_only = off` lifts it, which is why the `safety` module also checks statements.
- TLS on `pg-tls`: `require`, `verify-ca` and `verify-full` succeed with the right CA; `verify-full` fails for a wrong hostname; `prefer` falls back to plaintext on a non-TLS server; `disable` fails against a server that only accepts TLS.
- Unix socket connection (Linux CI only).
- Interrupt: `select pg_sleep(30)` then `Conn.Interrupt` after 200 ms fails with SQLSTATE `57014` within 2 s, and the same session then answers `select pg_backend_pid()` with the **same pid** and still has a `SET` made before the sleep. Repeated through an in-process SSH tunnel. A contrasting test cancels the statement's context directly and records that the next call returns `driver.ErrBadConn` (this pins the reason for `SessionDriver`; if pgx changes its default, the test says so).
- DDL: create table, select, add a column, `SELECT *` returns the new column with no error.
- Type table: query every type listed above plus `interval`, `inet`, `int4[]` and `text[]`, and assert the Go type and `DatabaseTypeName`.
- `application_name` is `dbcli` in `pg_stat_activity`.
- Target: at least 85% statement coverage of `postgres.go` from unit tests alone.

## Boundaries

- **Always:** pass every managed field to pgx explicitly; classify auth errors by SQLSTATE; keep the password out of any string passed to `ParseConfig`; reset fallbacks when setting `TLSConfig`.
- **Ask first:** adding any dependency besides pgx; using `pgxpool`; changing the query mode away from the cache-free one; honoring more `PG*` variables than `config` already maps.
- **Never:** cancel a statement's context to stop it (use `Conn.Interrupt`); build a connection string that contains the password; log a DSN or `ConnConfig`; enable server-side prepared-statement caching; depend on cgo.

## Success Criteria

1. `go test ./internal/driver/postgres/...` passes with no server, including the environment-isolation, TLS-table and `IsAuthError` cases.
2. Integration: connect works on PostgreSQL 14 and the latest release.
3. Integration: wrong and empty passwords are both recognized by `IsAuthError`.
4. Integration: with read-only on, `INSERT` fails with SQLSTATE `25006`.
5. Integration: all three verifying TLS modes pass and fail as listed above.
6. Integration: after `Conn.Interrupt` during `pg_sleep(30)`, the statement fails with `57014` within 2 s and the same session (same pid) still works, directly and through an SSH tunnel.
7. Integration: a column added by DDL appears in the next `SELECT *` on the same session.
8. The type table is confirmed against a real server and recorded in this spec.
9. The cross-build command succeeds with `CGO_ENABLED=0` for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64.

## Decisions

(Approved with the proposed defaults.)

- Dependency `github.com/jackc/pgx/v5` is approved.
- `~/.pgpass`, `PGSERVICE`, `PGOPTIONS` and `PGTZ` are honored by pgx for PostgreSQL. `SPEC-config.md` is amended to say dbcli itself does not read them.
- Server `NOTICE` messages are not shown in v1.
- Minimum PostgreSQL version: 14.
- Amended after `SPEC-execute.md`: implements `connection.SessionDriver` (`InitSession` returns `pg_backend_pid()`, `Interrupt` runs `pg_cancel_backend`), because pgx's default context handling closes the connection. This replaces the earlier "pgx opens a second TCP connection and sends a cancel request" bullet, which came from a documentation check and was wrong for the default handler. `SPEC-connection.md` and `SPEC-driver-mysql.md` are amended to match.
- Amended after `SPEC-output.md`: implements `connection.ValueHints` (`IsBinary`: BYTEA; `IsFloat32`: FLOAT4), with one unit test.

## Open Questions

- **Confirmed (T17, T18; 2026-12-09):**
  - pgx **v5.13.0** (MIT), `go 1.25.0` in its go.mod; dbcli's `go 1.26.0` is unchanged. Transitive: pgpassfile, pgservicefile, puddle, x/text, x/sync.
  - `DeadlineContextWatcherHandler` is the default in v5.13.0; `TestCancelContextKillsSession` pins it (the next call returns `driver.ErrBadConn`). Which release first made it the default was not looked up.
  - `default_transaction_read_only` passes through `RuntimeParams`: `INSERT` fails with `25006` on 14.25 and 19.0; `SET default_transaction_read_only = off` lifts it.
  - Missing password: the server answers `28P01` (a `PgError`), the same as a wrong one, so `IsAuthError` needs no extra error type.
  - `Query("a; b")` is refused. **`Exec("a; b")` runs both:** pgx uses the simple protocol for `Exec` with no arguments (`conn.go`, `exec`). The read-only guard in `SPEC-sqllex.md` must not rely on the driver refusing multi-statement `Exec`; split first.
  - Value-type table confirmed on PostgreSQL 19.0 as written above, plus: interval, inet, `int4[]` (`_INT4`) and `text[]` (`_TEXT`) → `string`; uuid → `string`; NULL → `nil`. Array type names are the `_`-prefixed internal names.
  - Not run: Unix socket connection (the compose servers expose no socket to the host; `buildConfig` socket handling is unit-tested).
