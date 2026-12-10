# Spec: driver-mssql (module id `driver-mssql`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

Written after the code (commit `8bfe5b0`, 2026-12-10) to record what was built; the driver and dependency were approved in conversation.

## Objective

Implement `connection.Driver` for Microsoft SQL Server and Azure SQL with a pure-Go library, keeping `CGO_ENABLED=0`.

Success looks like: `dbcli sqlserver://sa@host/master` connects, TLS follows `ssl_mode`, Ctrl+C stops a statement and keeps the session, a `UNIQUEIDENTIFIER` prints as a GUID, and `\dt`, `\d`, `\l` work.

## Tech Stack

- `github.com/microsoft/go-mssqldb` (BSD-3-Clause), through `database/sql`. Approved.

## Design

- Name `mssql`, schemes `mssql` and `sqlserver`, port 1433, `Network() == true` (TLS and SSH tunnel apply).
- `buildConfig(Target) (msdsn.Config, error)` parses a DSN **without** the password (so msdsn fills its defaults), then sets `cfg.Password` and `cfg.TLSConfig` on the result: the password never enters a string. `app name = dbcli`, `dial timeout` from `connect_timeout`.
- TLS: `require`, `verify-ca`, `verify-full` → `encrypt=true` with dbcli's TLS config; `disable` → `encrypt=disable`; unset, `allow`, `prefer` → `encrypt=false` with `trustservercertificate` (the login is encrypted, unverified, as SQL Server clients do by default).
- Auth error: error number 18456 ("Login failed for user").
- `ConnLostReporter`: severity (class) 20 and above ends the session.
- Not a `SessionDriver`: cancelling a statement's context sends an attention packet and the session survives, so `Conn.Interrupt` calls the `CancelFunc`.
- `ValueConverter` (new optional interface in `connection`, called by `output` on each scanned value): a `UNIQUEIDENTIFIER` arrives in SQL Server's byte order and is shown as its GUID text.
- `ValueHints`: binary types `BINARY`, `VARBINARY`, `IMAGE`; `REAL` is float32.
- Read-only: no server-side switch; the statement guard is the check. `sqllex` has an `MSSQL` dialect (`[bracketed]` names, `@params`, `@@globals`) and a strict check: a statement with a write word anywhere is a write, because T-SQL runs `SELECT 1 DELETE FROM t` as two statements.
- Catalog (`internal/schema/catalog_mssql.go`): `sys.objects`, `sys.columns`, `sys.indexes`, `sys.foreign_keys` for every schema of the current database; the scope is the user's default schema. `\#` uses `IS_SRVROLEMEMBER('sysadmin')`. `meta.dialectOf("mssql")` lists the scope only (`pathOnly`).

## Testing Strategy

- Unit: `TestBuildConfig` (TLS mapping, no password in the DSN), `TestConvertValue`.
- Integration (`-tags integration,v2`, `mcr.microsoft.com/mssql/server:2022-latest` in `testdata/compose-v2.yml`): `TestConnect`, `TestAuthError`, `TestTLSRequire`, `TestCancelKeepsSession`, `TestValueTypes`; `TestV2Drivers` in `internal/meta`.

## Boundaries

- **Never:** put the password in the DSN string.
- **Ask first:** `ApplicationIntent=ReadOnly` or another server-side read-only path.

## Success Criteria

1. The integration tests pass on the CI `integration-v2` job.
2. A cancelled `WAITFOR DELAY` returns and the session's `#temp` table is still there.
3. With `read_only`, writes (including `SELECT 1 DELETE FROM t`) are refused before they reach the server.

## Decisions

- Default TLS encrypts the login only, unverified, matching `sqlcmd`; `verify-full` is the safe choice and is documented as such.
- `ValueConverter` is optional, so other drivers are unchanged.
