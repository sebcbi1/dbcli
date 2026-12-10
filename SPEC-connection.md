# Spec: connection (module id `connection`)

Part of `SPEC.md`. Depends on: `config`. Used by: every driver module, output, safety, schema, non-interactive, repl.

## Objective

Turn a resolved `config.Settings` into a ready, authenticated database session, for any registered driver, with TLS, an optional SSH tunnel and an optional interactive password prompt. Driver modules plug in through a small registry; nothing outside `connection` and the driver packages knows how a particular database is opened.

Success looks like: `Connect(ctx, settings, prompt)` returns a `*Conn` or a clear error, and adding a database means writing one driver package and nothing else in this module.

## Tech Stack

- Go stdlib: `database/sql`, `crypto/tls`, `net`, `context`.
- `golang.org/x/crypto/ssh` and its `knownhosts` and `agent` subpackages, for the SSH tunnel (approved).
- `golang.org/x/term` is approved here but not imported by this package. `output` and `tui` use it for terminal detection and the password prompt (`SPEC-tui.md`).
- Driver libraries (pgx, mysql, sqlite, ...) are not dependencies of this module; each driver spec owns its own.

## Design

### Driver interface and registry

```go
type Driver interface {
	Name() string                    // "postgres"
	Schemes() []string               // URL schemes: "postgres", "postgresql"
	Network() bool                   // false for file databases (sqlite, duckdb)
	DefaultPort() int                // 0 if none
	Open(ctx context.Context, t Target) (*sql.DB, error)
	IsAuthError(err error) bool      // wrong or missing password
}

type Target struct {
	config.Settings                  // host/port already rewritten if tunnelled
	TLS     *tls.Config              // nil when ssl_mode is disable, allow or prefer
	Timeout time.Duration
}

func Register(d Driver)              // called from each driver package's init(); duplicate name panics
func Lookup(nameOrScheme string) (Driver, error)
```

- `cmd/dbcli` blank-imports the driver packages. DuckDB sits behind a build tag, so a default build simply does not list it. An unknown driver error lists the names registered in this binary.
- `Open` returns a `*sql.DB` without pinging. `connection` pings.
- `Target.ReadOnly` (inherited from `Settings`) tells the driver to apply its native read-only mode where one exists. Each driver spec defines how (SQLite `mode=ro`, PostgreSQL `default_transaction_read_only`, MySQL `SET SESSION TRANSACTION READ ONLY`).

### Connect

```go
type Prompter func(prompt string, secret bool) (string, error)  // secret = no echo; nil means non-interactive

func Connect(ctx context.Context, s config.Settings, prompt Prompter) (*Conn, error)

type Conn struct {
	Session   *sql.Conn // pinned connection for the user's statements
	DB        *sql.DB   // pool for schema introspection and other background work
	Driver    Driver
	SessionID string    // set only for drivers that implement SessionDriver
}
func (c *Conn) Close() error // closes the session, then the pool, then the tunnel

// Optional. A driver implements it when cancelling a statement's context would close the
// session (MySQL: the library closes the connection and sends no KILL QUERY).
type SessionDriver interface {
	// InitSession runs once on the pinned session: apply session settings (e.g. read-only)
	// and return an id for Interrupt ("" if none).
	InitSession(ctx context.Context, s *sql.Conn, t Target) (sessionID string, err error)
	// Interrupt stops the statement running on that session without closing it.
	// It runs on the pool, i.e. on a second connection.
	Interrupt(ctx context.Context, db *sql.DB, sessionID string) error
}

// Optional. Tells the output module how to render a column by its DatabaseTypeName().
// A driver without it gets the fallback: []byte that is valid UTF-8 is text, else hex; floats 64-bit.
type ValueHints interface {
	IsBinary(typeName string) bool  // render []byte as \x hex
	IsFloat32(typeName string) bool // format with 32-bit precision
}

// Optional. A library that reports a session the server ended with its own error, not
// driver.ErrBadConn, says so here; execute then returns ErrConnLost.
type ConnLostReporter interface {
	IsConnLost(err error) bool
}

// Interrupt is what the repl calls on Ctrl+C. Callers create the statement context with
// context.WithCancel and hand the CancelFunc here instead of calling it themselves.
// A SessionDriver interrupts the statement and the CancelFunc is not called;
// any other driver gets its CancelFunc called (SQLite only; PostgreSQL and MySQL are SessionDrivers).
func (c *Conn) Interrupt(ctx context.Context, cancelStmt context.CancelFunc) error
```

Steps:

1. Look up the driver. Apply defaults for network drivers: empty host becomes `localhost`, port 0 becomes `DefaultPort()`.
2. Validate: for a driver with `Network() == false`, any `ssh_*` or `ssl_*` key is an error naming the key and the driver.
3. If `ssh_host` is set, open the tunnel (below) and rewrite host and port to the local listener.
4. Build the TLS config from `ssl_mode` (below).
5. `driver.Open`, then `PingContext` under `connect_timeout` (default 10 s).
6. If the ping fails with `IsAuthError`, the password is empty and `prompt != nil`: ask once for the password (`secret = true`) and retry once. The prompted password is used for that retry only and is not stored anywhere.
7. `db.SetMaxOpenConns(3)`, then pin `Session` with `db.Conn(ctx)`. One slot is the session, one is for schema loads, and one is for `Interrupt` (MySQL runs `KILL QUERY` on the pool, so it must not wait behind a load).
8. If the driver implements `SessionDriver`, call `InitSession` on the pinned session and store the id in `Conn.SessionID`. An error here closes everything and is returned.

**Why two handles.** A pool limited to one connection does not guarantee one session: if the driver marks the connection bad (network blip, some context cancels), `database/sql` quietly opens a new one and `SET`, `USE`, open transactions and temp tables vanish without an error. Schema refreshes would also queue behind a long query or an open result set held by the pager. So:

- User statements run on `Session`. If the session drops, the next statement returns an error for which `errors.Is(err, driver.ErrBadConn)` is true. Nothing reconnects silently; the repl spec decides the message and whether `\c` or an announced auto-reconnect recovers.
- Schema work uses `DB`, which gets its own connection. It does not see session state (temp tables, `USE`), so the schema module must qualify names explicitly.

Switching database in the REPL (`\c`) is a new `Connect` call with changed settings.

### TLS

| `ssl_mode` | Result |
|---|---|
| unset | the driver's own default; `TLS = nil` |
| `disable` | `TLS = nil` |
| `allow`, `prefer` | `TLS = nil`; the mode is left in `Settings` for the driver to apply (libpq semantics, which pgx implements). A driver without support returns an error. |
| `require` | encrypted, certificate not verified. With `ssl_ca` set it behaves as `verify-ca`, matching libpq. |
| `verify-ca` | chain verified against `ssl_ca` (or the system pool), hostname not checked |
| `verify-full` | chain and hostname verified |

`tls.Config.ServerName` is always the **original** host, even when the connection goes through a tunnel to `127.0.0.1`. Client certificates come from `ssl_cert` and `ssl_key`.

### SSH tunnel

- Local port forward: listen on `127.0.0.1:0`, forward each connection through the SSH client to the target `host:port`, then point the driver at the local port. This works for every driver, with no driver-specific dial hooks. The listener must carry several forwarded connections at once: the schema pool opens a second connection, and PostgreSQL cancel requests open a new TCP connection to the same host and port.
- Auth: key file from `ssh_key` (passphrase prompted through the `Prompter` if the key is encrypted), else the SSH agent (`SSH_AUTH_SOCK`). SSH password auth is not supported.
- Host keys are verified against `known_hosts` in the `.ssh` folder under `os.UserHomeDir()` (so it also works on Windows). `InsecureIgnoreHostKey` is never used.
  - **Unknown host** (trust on first use): when a prompter is available, show the key's SHA256 fingerprint and ask `yes/no` (`secret = false`). On `yes`, append the key to `known_hosts` (creating `.ssh` with mode 0700 and the file with 0600 if missing) and continue. On `no`, or with a nil prompter, return an error that tells the user to run `ssh <ssh_host>` once.
  - **Changed key** (host is known but the key differs): always a hard error that names the `known_hosts` line, with no prompt and no override.
- `shortcut: the Windows OpenSSH agent named pipe is not supported; key files only on Windows, add the pipe when a Windows user needs it.`
- A host starting with `/` (Unix socket) combined with `ssh_host` is an error.

### Errors and secrets

- Driver errors are wrapped with the driver name and `host:port`; for a driver with `Network() == false` they name the `Database` (the file path) instead.
- Before an error leaves this package, the password (and any prompted password), in plain and URL-encoded form, is replaced with `***`, because some drivers echo connection strings. No DSN is ever logged.

## Commands

```
Test:   go test ./internal/connection/...
Vet:    go vet ./internal/connection/...
Format: gofmt -l internal/connection
Cross:  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build ./internal/connection/...
```

## Project Structure

```
internal/connection/connection.go  → Connect, Conn, defaults, validation, redaction
internal/connection/registry.go    → Driver, Register, Lookup
internal/connection/tls.go         → ssl_mode to tls.Config
internal/connection/ssh.go         → tunnel
internal/connection/*_test.go      → unit tests with a fake driver and an in-process SSH server
```

## Code Style

The prompt is injected, so the package never touches a terminal:

```go
func Connect(ctx context.Context, s config.Settings, prompt Prompter) (*Conn, error) {
	d, err := Lookup(s.Driver)
	if err != nil {
		return nil, err
	}
	// ...
}
```

## Testing Strategy

All of this runs without a real database. Tests register a fake `Driver` whose `Open` uses `sql.OpenDB` with a fake `driver.Connector`.

- **Registry:** lookup by name and by scheme, duplicate name panics, unknown driver error lists registered names.
- **Validation and defaults:** table-driven cases for host and port defaults, and `ssh_*` or `ssl_*` set on a driver with `Network() == false`.
- **TLS:** a table of the six modes checking `InsecureSkipVerify`, `RootCAs`, `ServerName` and the verify-ca callback, using generated test certificates.
- **Password prompt:** auth error with empty password calls the prompter once and retries once; a non-auth error never prompts; a nil prompter never prompts; a second auth error is returned as is.
- **Redaction:** a fake driver returns an error containing the password, once plain and once URL-encoded (e.g. `p@ss/w` as `p%40ss%2Fw`), and the error from `Connect` contains neither.
- **Session:** the fake connector counts opened connections. Three statements on `Session` open exactly one. A query on `DB` while `Session` holds an open result set opens a second connection and does not block. After the fake marks the session's connection bad, the next `Session` statement returns an error where `errors.Is(err, driver.ErrBadConn)` is true, and no new connection is opened.
- **Timeout:** a fake driver that blocks returns within the timeout plus a small margin, with an error naming `host:port`.
- **SSH:** an in-process `x/crypto/ssh` server and a TCP echo target. Cases: successful forward, two concurrent forwards both carrying data, `Conn.Close` closes the tunnel, unknown host key with `yes` appends to `known_hosts` and connects, with `no` or a nil prompter is refused, a changed key is refused without prompting, encrypted key with and without a passphrase, no key and no agent.
- **Read-only:** the fake driver records that `Target.ReadOnly` reached it.
- **Interrupt:** with a plain fake driver, `Conn.Interrupt` calls the `CancelFunc` once. With a fake `SessionDriver`, it calls the driver's `Interrupt` with the stored id, never calls the `CancelFunc`, and `InitSession` ran exactly once on the pinned session. An `InitSession` error makes `Connect` fail and close the pool and tunnel.
- Target: at least 85% statement coverage for this package.

## Boundaries

- **Always:** redact passwords in every returned error; close the tunnel after the DB; verify SSH host keys; use the original host as the TLS `ServerName`.
- **Ask first:** any dependency besides `x/crypto/ssh` and `x/term`; config keys beyond `ssl_cert`, `ssl_key` and `connect_timeout`; SSH password auth; more than one retry on auth failure.
- **Never:** use `InsecureIgnoreHostKey`; accept a changed host key; log or print a DSN; store a prompted password; prompt when `prompt` is nil; hang waiting for input in non-interactive mode; silently replace a lost session with a new one.

## Success Criteria

1. The registry finds drivers by name and scheme, a duplicate registration panics, and an unknown driver error lists the registered names.
2. `ssh_*` or `ssl_*` keys on a non-network driver produce an error naming the key and the driver.
3. Empty host becomes `localhost` and port 0 becomes the driver default, for network drivers only.
4. All six `ssl_mode` values and the unset case behave as in the TLS table, including `require` plus `ssl_ca` acting as `verify-ca`, and `ServerName` equal to the original host when tunnelled.
5. The password prompt runs only after an auth failure with an empty password and a non-nil prompter, at most once, and the prompted password is not retained.
6. No error returned by `Connect` contains the password, plain or URL-encoded, including when the driver's own error does.
7. A forward through the in-process SSH server carries data, two concurrent forwards through one tunnel both carry data, closing `Conn` closes the tunnel, an unknown host key is added to `known_hosts` only after `yes` at the prompt (and is refused with `no` or no prompter), and a changed host key is always refused without prompting.
8. The connect timeout is honored and the error names `host:port` (or the database path for a driver with `Network() == false`).
9. Statements on `Session` share one underlying connection; a `DB` query during an open `Session` result set does not block; a dropped session returns an `ErrBadConn` error and never reconnects silently.
10. `Settings.ReadOnly` reaches `Driver.Open` unchanged.
11. `Conn.Interrupt` behaves as described for plain drivers and `SessionDriver` drivers, and `InitSession` runs once per `Connect` (see the Interrupt test).
12. The cross-build command above succeeds with `CGO_ENABLED=0`.

## Decisions

- Dependencies `golang.org/x/crypto/ssh` and `golang.org/x/term` are approved.
- Config keys `ssl_cert`, `ssl_key` and `connect_timeout` are added to `SPEC-config.md` (file-only, no flag or env).
- SSH host keys: strict `known_hosts`, plus trust on first use in interactive mode. A changed key is never accepted.
- Password flow: try without a password, prompt once on auth failure.
- Unix sockets: a host beginning with `/` is passed straight to the driver, with no new key. A MySQL socket key is left for later.
- Go module path: `github.com/sebcbi1/dbcli`.
- Amended after `SPEC-driver-mysql.md`: optional `SessionDriver` interface, `Conn.SessionID` and `Conn.Interrupt` (the MySQL library closes the connection when a statement's context is cancelled). Callers never cancel a statement's context directly; they call `Conn.Interrupt`.
- Amended after `SPEC-tui.md`: no `cmd/dbcli/prompt.go`. `cmd/dbcli` passes `tui.Prompter` (or nil when stdin or stdout is not a terminal). `golang.org/x/term` is used by `output` (pager and terminal detection) and `tui`, not here.
- Amended after `SPEC-execute.md`: PostgreSQL is a `SessionDriver` too (pgx's default context handling closes the connection, like MySQL's driver). `Conn.Interrupt` is unchanged; only the comment on which drivers take the `CancelFunc` path changed.
- Amended after `SPEC-schema.md`: pool size is 3, not 2 (step 7). Schema loads and the MySQL `Interrupt` each need a pool slot while the session is pinned, so a load could otherwise block Ctrl+C for up to its 30 s timeout.
- Amended after `SPEC-execute.md` spike 2: optional `ConnLostReporter` interface (`IsConnLost(err error) bool`) for a library that reports a session the server ended with its own error instead of `driver.ErrBadConn` (postgres: a FATAL or PANIC `PgError`; mysql: `ErrInvalidConn` and server errors 1053, 1927, 4031). `execute` consults it; nothing retries.
- Amended after `SPEC-output.md`: optional `ValueHints` interface (postgres: BYTEA, FLOAT4; mysql: BLOB family, BINARY, VARBINARY, FLOAT; sqlite: every `[]byte` is binary). Each driver spec gets one line and one test.
- Amended for v2 (2026-12-10): optional `ValueConverter` interface (`ConvertValue(typeName string, v any) any`, called by `output` on each scanned value; mssql: `UNIQUEIDENTIFIER` as GUID text; clickhouse: `Array(UInt8)`, big integers, `Date`). Optional marker `NoPassword` (`NoPassword()`): the password prompt is skipped (bigquery, which uses Google credentials). The label of a driver with `Network() == false` is `account` or `host` plus the database (Snowflake, BigQuery). ClickHouse is a `SessionDriver` (kill by `query_id`); CockroachDB's `InitSession` reads `SHOW session_id`. SQL Server, Cassandra, BigQuery, Snowflake and Vertica take the `CancelFunc` path. See the `SPEC-driver-*.md` of each.

## Open Questions

- None for this module.
