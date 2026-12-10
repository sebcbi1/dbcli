# Spec: driver-vertica (module id `driver-vertica`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

Written after the code (commit `9e14261`, 2026-12-10) to record what was built; the driver was approved in conversation as "untested". **Not tested against a server:** no Vertica image can be pulled for the tests.

## Objective

Connect to OpenText Vertica with a pure-Go library and the usual dbcli connection settings.

## Tech Stack

- `github.com/vertica/vertica-sql-go` (Apache-2.0). Approved. Small: under 1 MB of the binary.

## Design

- Name `vertica`, scheme `vertica`, port 5433, `Network() == true` (TLS and SSH tunnel apply).
- `dsn(Target)` builds `vertica://user:pass@host:port/db?tlsmode=...`. The library takes only a DSN string, so the password is in it; the string is never printed.
- TLS: `require`, `verify-ca`, `verify-full` → a config registered with `vertigo.RegisterTLSConfig` under a unique name (`dbcli-N`) and passed as `tlsmode`; `prefer`/`allow` → `tlsmode=prefer`; otherwise `none`.
- Auth error: SQLSTATE class 28.
- The library logs to stdout (which holds the results) and its Fatal level exits, so its log level is set to `NONE` at init.
- `// shortcut:` the library dials without a timeout, so `connect_timeout` bounds only the ping.
- `ValueHints`: `BINARY`, `VARBINARY`, `LONG VARBINARY` are binary; `FLOAT` is 64-bit.
- Not a `SessionDriver`; cancel behaviour is untested.
- Read-only: the statement guard (Generic dialect, strict check).
- Catalog (`catalog_vertica.go`): scope `CURRENT_SCHEMA()`; databases from `v_catalog.databases`; tables and views from `v_catalog.tables` and `v_catalog.views`; columns from `v_catalog.columns` and `v_catalog.view_columns`. Constraints are not read.

## Testing Strategy

- Unit: `TestDSN` (TLS mapping; a password with `@`, `/`, `:` survives the URL), `TestIsAuthError`.
- No integration test.

## Success Criteria

1. Unit tests pass.
2. Checked by a user against a real server (connect, cancel, `\dt`, `\d`) before Vertica is called supported.

## Open Questions

- Whether a cancelled statement keeps the session (decides `SessionDriver`).
