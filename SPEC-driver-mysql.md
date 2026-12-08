# Spec: driver-mysql (module id `driver-mysql`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import), integration tests.

## Objective

Implement the `connection.Driver` interface for MySQL and MariaDB using `github.com/go-sql-driver/mysql` through `database/sql`. As with PostgreSQL, the driver only turns a `connection.Target` into an open `*sql.DB`. It does not parse config, prompt, tunnel or ping.

Success looks like: `dbcli` connects to MySQL 8.0+ and MariaDB 10.11+ over TCP, TLS and Unix sockets, applies read-only mode, stops a running query on Ctrl+C **without losing the session**, and reports wrong passwords in a way `connection` recognizes.

## Tech Stack

- `github.com/go-sql-driver/mysql`. **New dependency, needs your approval.**
- Reported by a documentation check, to confirm against the module proxy before pinning: pure Go (no cgo), latest v1.11.0 (the pkg.go.dev page was contradictory about whether a newer one exists), Go 1.25 minimum, and MySQL 8.0+ and MariaDB 10.11+ supported by its maintainers. TiDB is supported by PingCAP; Percona and cloud variants are described as working but unsupported.
- The library's license is MPL-2.0 (to confirm). That is compatible with an MIT project when used unmodified as a dependency, but the license note should list it.
- Everything else is stdlib.

## The cancellation problem, and the required change to `connection`

The driver's documented behavior is that when the context of a running query is cancelled, **the connection is closed**. No `KILL QUERY` is sent. With the pinned `Session` from `SPEC-connection.md`, Ctrl+C would destroy the session, and with it any `SET`, `USE`, transaction or temporary table. PostgreSQL does not have this problem, because pgx sends a cancel request on a second connection.

So MySQL needs an interrupt that does not touch the statement's context. This is an **amendment to `SPEC-connection.md`** (approved, and applied there):

```go
// Optional. A driver implements it when cancelling a statement's context would close the session.
type SessionDriver interface {
	// InitSession runs once on the pinned session. It applies session settings (e.g. read-only)
	// and returns an id that Interrupt can use ("" if none).
	InitSession(ctx context.Context, s *sql.Conn, t Target) (sessionID string, err error)
	// Interrupt stops the statement running on that session without closing it.
	// It runs on the pool, i.e. on a second connection.
	Interrupt(ctx context.Context, db *sql.DB, sessionID string) error
}

type Conn struct {
	// ... existing fields
	SessionID string
}

// Interrupt is what the repl calls on Ctrl+C. Callers create the statement context with
// context.WithCancel and hand the CancelFunc here instead of calling it themselves.
// If the driver is a SessionDriver, the CancelFunc is not called and the driver interrupts
// the statement; otherwise the CancelFunc is called (PostgreSQL).
func (c *Conn) Interrupt(ctx context.Context, cancelStmt context.CancelFunc) error
```

- `Connect` calls `InitSession` right after pinning the session, when the driver implements the interface, and stores the id in `Conn.SessionID`.
- Callers call their `CancelFunc` only after the result set is fully read or closed, as cleanup.
- `repl` and `non-interactive` specs must follow this rule. Without a Ctrl+C handler (a plain timeout), a cancelled context ending the session is acceptable only when the process is about to exit.
- PostgreSQL implements `SessionDriver` too (amended after `SPEC-execute.md`; see `SPEC-driver-postgres.md`).

## Design

```go
func init() { connection.Register(driver{}) }

func (driver) Name() string      { return "mysql" }
func (driver) Schemes() []string { return []string{"mysql", "mariadb"} }
func (driver) Network() bool     { return true }
func (driver) DefaultPort() int  { return 3306 }
```

### Building the config (`buildConfig(Target) (*mysql.Config, error)`)

The driver builds a `mysql.Config` struct directly. No DSN string is ever created, so no escaping is needed and no password can end up in a string or an error. The library reads no `MYSQL_*` variable and no `~/.my.cnf` (not found in the DSN code and the README; not a full package search).

| Field | Value |
|---|---|
| `User`, `Passwd`, `DBName` | from `Target` |
| `Net`, `Addr` | `tcp` and `net.JoinHostPort(host, port)` (so IPv6 becomes `[::1]:3306`); a host beginning with `/` means `unix` and `Addr` is the socket **file** path |
| `Timeout` | `Target.Timeout` (dial) |
| `ReadTimeout`, `WriteTimeout` | 0, so long queries are not cut |
| `ParseTime` | **false**: dates and times arrive as the exact text the server sent, with no time-zone relabeling and no `0000-00-00` problem |
| `MultiStatements` | false |
| `AllowAllFiles` (LOAD DATA LOCAL INFILE), `AllowCleartextPasswords`, `AllowOldPasswords` | false |
| `AllowNativePasswords`, `CheckConnLiveness` | the library defaults (true) |

Then `connector, err := mysql.NewConnector(cfg)` and `sql.OpenDB(connector)`. (The docs show `NewConnector` returning an error; the spike confirms the signature.)

### TLS

MySQL has no `allow` mode, so it is rejected.

| `Target` state | Config |
|---|---|
| unset, `prefer` | `cfg.TLSConfig = "preferred"` (TLS if the server offers it, no verification, falls back to plaintext). This matches the `mysql` client's default. |
| `disable` | no TLS |
| `allow` | error: `ssl_mode "allow" is not supported by the mysql driver` |
| `require`, `verify-ca`, `verify-full` | `cfg.TLS = Target.TLS` (built by `connection`, original host as `ServerName`); `AllowFallbackToPlaintext = false` |

`Config.TLS` takes priority over `TLSConfig` and the library does not override a custom `ServerName`. Whether a custom `VerifyPeerCertificate` is honored was not confirmed; the verify-ca integration test decides. For a Unix socket, TLS is ignored.

The library fetches the server's RSA key to send a `caching_sha2_password` password over a non-TLS TCP connection, and trusts it. That is why the default is `preferred`; the plaintext case is a documented risk for `ssl_mode = "disable"`.

### Read-only and session id (`InitSession`)

- Read-only is applied with `SET SESSION TRANSACTION READ ONLY` on the pinned session. This standard statement works on MySQL and on MariaDB, avoiding the version split in system variables (`transaction_read_only` on MySQL 5.7.20+ and 8.x; `tx_read_only` before that, and on older MariaDB, which only added `transaction_read_only` in 11.1).
- It applies to the user's session only. Pool connections are used only for dbcli's own schema queries.
- The session id comes from `SELECT CONNECTION_ID()`.
- Native read-only blocks DML on ordinary tables. Whether it also blocks DDL (`CREATE`, `DROP`, `TRUNCATE`) is not documented in what I read, so the integration test records which statement classes pass on each server, and the `safety` module covers the rest.

### Interrupt

`Interrupt` runs `KILL QUERY <id>` on the pool (a second connection, which `connection` already allows to tunnel). The running statement then fails with MySQL error 1317 (query interrupted) and the session stays open. `KILL QUERY` on an idle session succeeds; a "no such thread" error (1094) means the session is gone and is returned as an error.

### Auth errors

`IsAuthError(err)` is true for `*mysql.MySQLError` with `Number == 1045` (access denied), also when wrapped. Not auth failures that a prompt can fix: 1044 (database access denied), 1698 (socket auth for root), and the library's plugin-policy errors.

The library sends an empty auth response when the password is empty and returns whatever the server answers. That the server then answers 1045 is inferred; the integration test confirms it.

### Value types (text protocol, no arguments)

The library returns: NULL → `nil`; integer types including `TINYINT(1)` → `int64`; `FLOAT`, `DOUBLE` → `float64`; unsigned `BIGINT` above `MaxInt64` → `[]byte`; and with `ParseTime = false` **everything else** (`DECIMAL`, strings, dates and times, `JSON`, `ENUM`, `SET`, `BLOB`, `BIT`) → `[]byte`. The `output` spec therefore needs a rule, not a type table:

- A `[]byte` is **text** (print as is) unless `ColumnType.DatabaseTypeName()` is one of `BLOB`, `BINARY`, `VARBINARY` (binary collation), where it is **hex**.
- `DatabaseTypeName` was seen to return `BLOB` or `TEXT` by charset, `VARBINARY` or `VARCHAR`, `ENUM`, `SET`, `JSON`, and `UNSIGNED INT` forms. The names for `DECIMAL`, `DATE` and `BIT` were not found; the integration type test records them, and the confirmed list is committed to this spec.

### Out of scope for v1

`LOAD DATA LOCAL INFILE`, multi-statement strings (splitting is the repl's job), server-side prepared statements (no arguments are used), authentication via cleartext, ed25519 or PARSEC (untested), `~/.my.cnf` and `~/.mylogin.cnf` (mycli reads them; dbcli does not, per the config spec), and showing server warnings (`SHOW WARNINGS`). TiDB and Percona work best-effort with `driver = "mysql"`.

## Commands

```
Test:         go test ./internal/driver/mysql/...
Integration:  docker compose -f testdata/compose.yml up -d my-oldest my-latest maria-oldest maria-latest my-tls
              go test -tags integration ./internal/driver/mysql/...
Vet:          go vet ./internal/driver/mysql/...
Format:       gofmt -l internal/driver/mysql
Cross:        CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/driver/mysql/...
```

## Project Structure

```
internal/driver/mysql/mysql.go              → driver, buildConfig, IsAuthError, InitSession, Interrupt
internal/driver/mysql/mysql_test.go         → unit tests, no server
internal/driver/mysql/integration_test.go   → build tag integration
testdata/compose.yml                        → my-oldest (8.0), my-latest, maria-oldest (10.11), maria-latest, my-tls
testdata/my-certs.sh                        → test CA and server certs
```

## Code Style

```go
func buildConfig(t connection.Target) (*mysql.Config, error) {
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.DBName = t.User, t.Password, t.Database
	cfg.Net, cfg.Addr = "tcp", net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
	cfg.Timeout = t.Timeout
	// TLS rows, unix socket, ...
	return cfg, nil
}
```

## Testing Strategy

**Unit (no server):**
- `buildConfig` table: special characters in user, password and database; IPv6 host; Unix socket host; port; `ParseTime`, `MultiStatements`, `AllowAllFiles`, `AllowCleartextPasswords` all false; `Timeout`.
- TLS table: every row, including the `allow` error.
- Environment isolation: `t.Setenv` for `MYSQL_HOST`, `MYSQL_TCP_PORT`, `MYSQL_PWD` has no effect on the built config.
- `IsAuthError`: 1045 true (also wrapped); 1044, 1698, 1049 and plain errors false.

**Integration (`-tags integration`):**
- Connect and `select version()` on all four servers.
- Wrong and empty password are recognized by `IsAuthError` (1045).
- Authentication: `caching_sha2_password` over TLS, over a Unix socket and over plain TCP (records whether the plain case works); `mysql_native_password` user; MariaDB native password.
- Read-only: `SELECT` works and `INSERT` fails (error number recorded per server); the test records the result for `UPDATE`, `DELETE`, `CREATE TABLE`, `DROP TABLE`, `TRUNCATE` and `GRANT`, and that `SET SESSION TRANSACTION READ WRITE` lifts it.
- TLS on `my-tls`: `require`, `verify-ca` and `verify-full` succeed with the right CA; `verify-full` fails for a wrong hostname; `preferred` falls back to plaintext on a server without TLS; `disable` fails against a server with `require_secure_transport=ON`.
- **Interrupt:** `select sleep(30)` then `Conn.Interrupt` after 200 ms returns an error 1317 within 2 s, and the same session then answers `select connection_id()` with the **same id**. Repeated through an in-process SSH tunnel. A contrasting test cancels the context instead and asserts the session is gone, which documents why `SessionDriver` exists.
- DDL then `SELECT *` on the same session returns the new column.
- Non-ASCII round trip (accents and an emoji) through `utf8mb4`.
- Type test: INT, BIGINT, BIGINT UNSIGNED above `MaxInt64`, DECIMAL, FLOAT, DOUBLE, VARCHAR, TEXT, BLOB, BINARY, JSON, DATE, DATETIME, TIMESTAMP, TIME, YEAR, TINYINT(1), BIT, ENUM, SET, NULL and the zero date `0000-00-00`: assert the Go type and `DatabaseTypeName`.
- Target: at least 85% statement coverage of `mysql.go` from unit tests, excluding `InitSession` and `Interrupt`, which only run against a server.

## Boundaries

- **Always:** build `mysql.Config` fields directly; classify auth errors by number 1045; give every driver-specific session setting to `InitSession`; keep `ParseTime` false.
- **Ask first:** adding any dependency besides go-sql-driver/mysql; enabling `AllowCleartextPasswords`, `MultiStatements` or `ParseTime`; honoring `MYSQL_*` or option files inside the driver.
- **Never:** build a DSN string; enable `AllowAllFiles`; cancel a statement's context to stop it on a driver that implements `SessionDriver`; log a `Config`; depend on cgo.

## Success Criteria

1. `go test ./internal/driver/mysql/...` passes with no server, including the TLS table, environment isolation and `IsAuthError`.
2. Integration: connect works on MySQL 8.0, the latest MySQL, MariaDB 10.11 and the latest MariaDB.
3. Integration: wrong and empty passwords are recognized by `IsAuthError`.
4. Integration: read-only blocks `INSERT`, and the DDL/`TRUNCATE`/`GRANT` behavior is recorded for each server.
5. Integration: TLS modes pass and fail as listed above.
6. Integration: after `Conn.Interrupt` during `select sleep(30)`, the statement fails with 1317 within 2 s and the same session (same `CONNECTION_ID()`) still works, directly and through an SSH tunnel.
7. Integration: a column added by DDL appears in the next `SELECT *` on the same session.
8. Integration: a `utf8mb4` string with an emoji round-trips.
9. The type test passes and its results (Go types, `DatabaseTypeName`, zero-date text) are recorded in this spec.
10. The cross-build command succeeds with `CGO_ENABLED=0` for linux/amd64, linux/arm64, darwin/arm64 and windows/amd64.

## Decisions

(Approved with the proposed defaults.)

- Dependency `github.com/go-sql-driver/mysql` is approved (MPL-2.0 to be confirmed and listed in the license notes).
- `SPEC-connection.md` is amended with `SessionDriver`, `Conn.SessionID` and `Conn.Interrupt`.
- Unset `ssl_mode` means `preferred`.
- `ParseTime` stays false.
- Supported versions: MySQL 8.0+ and MariaDB 10.11+, TiDB and Percona best effort.
- `~/.my.cnf` and `~/.mylogin.cnf` are not read in v1.
- Amended after `SPEC-output.md`: implements `connection.ValueHints` (`IsBinary`: BLOB, TINYBLOB, MEDIUMBLOB, LONGBLOB, BINARY, VARBINARY; `IsFloat32`: FLOAT), with one unit test.

## Open Questions

- **Confirmed (T19, T20; 2026-12-09)** on MySQL 8.0.46 and 26.10.0, MariaDB 10.11.20 and 13.1.2:
  - go-sql-driver/mysql **v1.11.0**, `go 1.25.0`, license **MPL-2.0** (listed in `THIRD_PARTY.md`); adds `filippo.io/edwards25519` (BSD-3). `NewConnector(cfg *Config) (driver.Connector, error)`; it calls `cfg.normalize()`, which turns `TLSConfig = "preferred"` into skip-verify TLS with plaintext fallback.
  - IPv6: `[::1]:3307` (unit test).
  - Wrong and empty passwords both give 1045 on all four servers.
  - `VerifyPeerCertificate` through `Config.TLS` is honored: `verify-ca` with the wrong CA fails; `verify-full` fails for `127.0.0.1` against a `localhost` certificate; `disable` fails against `require_secure_transport=ON`.
  - Unset `ssl_mode` (`preferred`) uses TLS on MySQL 8.0, MySQL latest and MariaDB latest, and plaintext on MariaDB 10.11 (no TLS by default), so the fallback is exercised.
  - Plain TCP (`disable`) logs in on all four. On MySQL this may have used the fast-auth cache warmed by earlier TLS logins, so the RSA-key path is not proven.
  - Read-only (`SET SESSION TRANSACTION READ ONLY`): `INSERT`, `UPDATE`, `DELETE`, `CREATE TABLE`, `DROP TABLE`, `TRUNCATE` and `GRANT` all fail with 1792 (`25006`) on all four servers; `SET SESSION TRANSACTION READ WRITE` lifts it.
  - Interrupt: `SELECT SLEEP(30)` alone returns 1 when killed (MySQL documents this), so the test uses `select 1 from dual where sleep(30) = 0`, which fails with 1317 within 2 s; the same `CONNECTION_ID()` and user variables survive, directly and through SSH. `KILL QUERY` on an idle session succeeds; on an unknown id it returns **1094, which `Interrupt` reports as "session gone"** (the earlier "ignore 1094" bullet was wrong: an idle session never gives 1094). Cancelling the context instead leaves the session returning `driver: bad connection`.
  - Types (all four servers, text protocol): INT, BIGINT, TINYINT(1), YEAR → `int64`; **FLOAT → `float32`**; DOUBLE → `float64`; BIGINT UNSIGNED above MaxInt64 → `[]byte` (`UNSIGNED BIGINT`); everything else → `[]byte`. Names: `DECIMAL`, `DATE`, `DATETIME`, `TIMESTAMP`, `TIME`, `BIT`, `ENUM`, `SET`, `BLOB`, `BINARY`, `VARBINARY`, `VARCHAR`, `TEXT`, and `JSON` on MySQL but **`TEXT` on MariaDB** (JSON is a LONGTEXT alias there). The zero date reads as `0000-00-00`. NULL → `nil`.
  - **BIT** arrives as raw bytes (`b'1010'` is the byte 0x0a), so `IsBinary` also lists `BIT` (printed as hex). Amends the ValueHints decision above.
  - Not run: Unix socket and `mysql_native_password` users (MySQL 9+ removed the plugin).
