# Spec: driver-snowflake (module id `driver-snowflake`)

Part of `SPEC.md`. Depends on: `connection`, `config`. Used by: `cmd/dbcli` (blank import).

Written after the code (commit `9e14261`, 2026-12-10) to record what was built; the driver, the dependency and the config keys `account`, `warehouse`, `role` were approved in conversation. **Not tested against a server:** Snowflake has no local image.

## Objective

Run Snowflake SQL from dbcli with password login, picking the account, warehouse and role from the config.

Success looks like: a profile with `driver = "snowflake"`, `account`, `user`, `database = "SALES/PUBLIC"`, `warehouse` and `role` connects and `\dt` lists the schema's tables.

## Tech Stack

- `github.com/snowflakedb/gosnowflake/v2` (Apache-2.0). Approved. Pulls in the AWS and Azure storage SDKs and Arrow (about 7 MB of the stripped binary on top of what BigQuery already brings).

## Required changes to approved specs (applied)

1. **`SPEC-config.md`:** keys `account`, `warehouse`, `role` (strings, profile or `[main]`, no flag or env var); URL parameters `warehouse` and `role`; scheme `snowflake`.
2. **`SPEC-connection.md`:** the label of a non-network driver is `account` (or `host`) plus the database.

## Design

- Name `snowflake`, scheme `snowflake`, `Network() == false` (HTTPS API, TLS always on, no SSH tunnel), no default port.
- `sfConfig(Target)`: the account is `account`, else `host` when it has no dot, else the first label of a full host name (which is then used as the host). No account is an error that says what to set. `database` is `db` or `db/schema`. `Application = dbcli`, `LoginTimeout` from `connect_timeout`, `CleanupTimeout` 10 s so a cancelled statement's abort returns quickly.
- Auth error: 390100 ("Incorrect username or password"), or the library's empty-password code.
- Start-up side effects removed: package `internal/driver/snowflake/sfenv` runs before gosnowflake (Go initialises ready packages in import-path order, and `github.com/sebcbi1/...` sorts before `github.com/snowflakedb/...`) and sets, when unset, `SF_TEMPORARY_CREDENTIAL_CACHE_DIR` to the temp folder (otherwise gosnowflake creates `~/.cache/snowflake` on every dbcli run, for any database) and `SF_DISABLE_MINICORE=true` (a native library that cannot load without cgo). No token is written there: password login never uses the cache, and gosnowflake refuses a cache folder whose mode is not 0700. The skill CLI tests fail if a run writes into the home folder.
- gosnowflake's logger output is discarded: dbcli reports the returned error once.
- Not a `SessionDriver`: a cancelled context aborts the request.
- Read-only: no server-side switch; the statement guard (Generic dialect, strict check, `$$` strings) is the check.
- Catalog (`catalog_snowflake.go`): scope `CURRENT_SCHEMA()`; databases from `INFORMATION_SCHEMA.DATABASES`; tables and columns from the current database's `INFORMATION_SCHEMA`. Primary keys (not enforced in Snowflake) are not read.

## Testing Strategy

- Unit: `TestConfig` (account key, host as account, full host name, no account), `TestIsAuthError`.
- No integration test: no local server.

## Success Criteria

1. Unit tests pass.
2. A dbcli run with any driver creates nothing in the home folder (`TestSkill*` CLI tests).
3. Checked by a user against a real account before Snowflake is called supported.

## Decisions

- Password login only; key-pair, OAuth and browser SSO are out of scope until asked for.
- `host` doubles as the account so a URL `snowflake://user@myorg-acct/DB/SCHEMA?warehouse=WH` works without the `account` key.

## Open Questions

- First real-account check (connect, cancel, catalog).
