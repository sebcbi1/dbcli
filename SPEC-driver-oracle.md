# Spec: driver-oracle (module id `driver-oracle`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

**Status: approved 2026-12-10** (with the decisions below). Build plan: `tasks/plan.md` Phase 15, tasks T88–T97.

## Objective

Connect dbcli to Oracle Database with a pure-Go client, so the default binary stays `CGO_ENABLED=0` and needs no Oracle Instant Client.

Success looks like: `dbcli oracle://app@dbhost:1521/ORCLPDB1` connects with the password prompt on a terminal, `\dt` lists the user's tables, Ctrl+C stops a running statement and keeps the session, and a wrong password exits 3.

## Tech Stack

- `github.com/sijms/go-ora/v3` (MIT, pure Go). Approved 2026-12-10.
- Checked on GitHub on 2026-12-10: latest release v3.0.1 (2026-07-24), last push 2026-12-09, not archived, about 1,000 stars.
- `v3/go.mod` is `module github.com/sijms/go-ora/v3`, `go 1.24`, with **no `require` lines**, so the library adds no transitive modules to the build (checked; the earlier note on this was not confirmed).
- The repository holds three modules: the root `github.com/sijms/go-ora` (v1), `v2/` (`github.com/sijms/go-ora/v2`, `go 1.18`, "Requires Oracle server 10.2+" per the root README) and `v3/`. **v3 is the one to use**: it adds Oracle 23ai types. The v3 README states no minimum server version, so whether v3 works with 19c and 21c (most production servers) is a spike question; if it does not, v2 is the fallback.
- Everything else is stdlib and existing dbcli code.

## Design

- Name `oracle`; scheme `oracle` (`oracle://user:pass@host:port/service`); default port 1521; `Network() == true` (TLS and SSH tunnel apply).
- `database` is the **service name** (the part after the `/`), not a schema or SID. Whether an empty service name is accepted is a spike question.
- `host`, `port`, `user`, `password` map to the connection; the library's `BuildUrl` / `ParseConfig` builds the connection without the password in a string we print. Build the config with `go_ora.ParseConfig` or the connector, not a logged URL.
- TLS: `ssl_mode` `require`, `verify-ca`, `verify-full` → `SSL=true`; with a CA (`ssl_ca`), `SSL VERIFY=true` and the CA is loaded through the library's wallet or config option (spike: which one accepts a PEM file). `ssl_cert`/`ssl_key` (client certificate) map to the TCPS auth path if the spike shows the library takes PEM (otherwise: wallet only, and `ssl_cert`/`ssl_key` are rejected with a clear error).
- Auth error: `ORA-01017` (invalid username/password, logon denied) and `ORA-28000` (account locked). Both exit 3.
- Read-only: candidate server-side check is `SET TRANSACTION READ ONLY`, which applies to one transaction, so it does not fit autocommit per-statement use. **Open:** if the spike finds no session-level switch, read-only relies on the statement guard (Generic dialect, strict check, with `BEGIN ... END;` PL/SQL counted as a write).
- Cancel: a context cancel must not drop the session. **Open:** how the library stops an in-flight call must be tested with `DBMS_SESSION.SLEEP` or `DBMS_LOCK.SLEEP`; the README does not say. If the session dies on cancel, the driver is a `SessionDriver` that gets the session's `SID,SERIAL#` and interrupts through `ALTER SYSTEM CANCEL SQL` (needs privilege) or closes only that session; the spike decides which, and the privilege needed is recorded.
- Values: `NUMBER` (exact decimal text when it exceeds float64), `DATE` and `TIMESTAMP [WITH [LOCAL] TIME ZONE]` as `time.Time`, `RAW`, `LONG RAW`, `BLOB` binary (`ValueHints.IsBinary`), `CLOB`/`NCLOB` as text. LOB prefetch is the default (`LOB FETCH=pre`).
- `ValueHints`: `IsBinary` true for `RAW`, `LONG RAW`, `BLOB`, `BFILE`; `IsFloat32` false.
- Catalog (`internal/schema/catalog_oracle.go`): scope `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`; tables and views from `ALL_TABLES`, `ALL_VIEWS` for that owner; columns from `ALL_TAB_COLUMNS`; primary keys from `ALL_CONSTRAINTS` and `ALL_CONS_COLUMNS`. `\l` lists the schemas that own tables the user can see (`SELECT DISTINCT owner FROM all_tables`), as Cassandra lists keyspaces and BigQuery lists datasets. All catalog SQL is fixed; bind variables carry values.
- `meta.dialectOf("oracle")`: identifiers fold to upper case unquoted (a new `fold` mode, like PostgreSQL's lower case); `pathOnly` (lists show the current schema).
- `sqllex`: a new `Oracle` dialect is **not** needed for v2 if `Generic` plus the strict read-only check covers `BEGIN ... END;` blocks and `DECLARE`; the spike confirms. `q'[...]'` quoting is an open question for the lexer.

## Testing Strategy

- Unit: DSN/config building (password never in a printed string, service name, TLS mapping), `IsAuthError` on the ORA codes, value conversion for `NUMBER`, `DATE`, `RAW`.
- Integration (`-tags integration,v2`): an Oracle server in `testdata/compose-v2.yml`. Candidate image: `gvenzl/oracle-free` (Oracle Free 23ai, pulls about 2 GB and takes minutes to start, so it needs a healthcheck and a long CI wait). Test cases: `TestConnect`, `TestAuthError` (ORA-01017), `TestCancelKeepsSession`, `TestReadOnly`, `TestValues`; `TestV2Drivers` in `internal/meta`.
- Spike tests before the driver code: connect, cancel during `DBMS_SESSION.SLEEP`, session still answers, read-only behaviour, TLS with a PEM CA, and the binary size with the library linked (expected small: no dependencies).

## Boundaries

- **Ask first:** adding `github.com/sijms/go-ora/v3` (the dependency); the Oracle test image size in CI; any privilege the cancel path needs on the server.
- **Always:** pass the password only through the library's config, never in a logged string or an error message.
- **Never:** run `ALTER SYSTEM` or `KILL` against a session dbcli did not open.

## Success Criteria

1. `go test -tags integration,v2 ./internal/driver/oracle/` passes on the CI `integration-v2` job (after the server is added to `compose-v2.yml`).
2. A cancelled `DBMS_SESSION.SLEEP` returns within 2 s and the session still answers.
3. A wrong password exits 3 with the library's message, and the password appears nowhere in the output.
4. With `read_only`, a write is refused before it reaches the server (or server-side, if the spike finds a switch).
5. The stripped linux/amd64 binary grows by less than 5 MB from the library (measured, recorded in `SPEC.md`).

## Decisions

- Use the **v3** module, not v2, for Oracle 23ai support.
- `database` is the service name, following the Oracle URL form and the library's own examples.

- Approved 2026-12-10: the dependency `github.com/sijms/go-ora/v3`, and `gvenzl/oracle-free` (23ai) in `testdata/compose-v2.yml` with a CI wait.
- Read-only: the statement guard only, unless the spike finds a session-level switch.
- Cancel: no extra server privilege. If cancel kills the session and only `ALTER SYSTEM` would fix it, stop and ask.
- TLS: PEM CA and client certificate if v3 accepts them; otherwise `ssl_cert`/`ssl_key` fail with a clear error. Wallets are out of scope.
- `\l`: schemas that own visible tables.
- Versions: 23ai tested in CI; 21c (`gvenzl/oracle-xe:21`) tried once in the spike; 19c unverified (no free image). If v3 fails on 21c, stop and propose v2.

## Open Questions

Answered by the spike (T88); results below when known.

1. Session-level read-only switch for a normal user?
2. Does cancel keep the session?
3. Does v3 take a PEM CA and client certificate?
4. Does v3 work with 21c?
5. Is an empty service name accepted?
