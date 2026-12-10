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
- `database` is the **service name** (the part after the `/`), not a schema or SID. It is required: the library rejects an empty one ("empty SID and service name"), so dbcli does too, before connecting.
- `host`, `port`, `user`, `password` map to the connection. The library's connector takes only a URL string, so the password sits in that in-memory string (built with `BuildUrl`, which escapes it) and is never printed: the URL is checked first with `ParseConfig` on a copy without the password, so a parse error cannot quote it.
- `FAST LOGIN=false`: with the library's default fast login, Oracle 23ai answers a wrong password with a bare "message code error: received code 4 and expected code is 1"; without it, both 21c and 23ai return `ORA-01017` (spike).
- TLS (TCPS): dbcli's own `tls.Config` (`ssl_ca`, `ssl_cert`, `ssl_key`, PEM, already loaded by `internal/connection`) is used through the library's dialer hook: dbcli dials TCP and starts TLS itself, and the library's `SSL` option stays off. The library's own TLS path overwrites `ServerName` with the dialled address, which breaks `verify-full` through an SSH tunnel. `require`, `verify-ca`, `verify-full` use TLS; unset, `disable`, `allow`, `prefer` are plain TCP (Oracle has no in-band upgrade). Wallets are out of scope. Not yet tested against a TCPS listener.
- Auth error: `ORA-01017` (invalid username/password, logon denied), `ORA-01005` (empty password; 23ai checked) and `ORA-28000` (account locked; 23ai checked; 1017 on 21c and 23ai). All exit 3, and the empty password asks for one on a terminal.
- Read-only: the library refuses `BeginTx` with `ReadOnly` ("readonly transaction is not supported") and `SET TRANSACTION READ ONLY` lasts one transaction, so read-only relies on the statement guard (`Oracle` dialect, strict check, `BEGIN ... END;` and `DECLARE` blocks counted as writes).
- Cancel: the library stops an in-flight call itself when the statement's context is cancelled (a break marker), and the session survives (same SID, next statement works; no `SessionDriver`, no privilege). A query (`count(*)` over a cross join) returned 0.7 s after the cancel. A PL/SQL call (`DBMS_SESSION.SLEEP(15)`) returned only when the server call ended, with `ENABLE_OOB` on or off: see success criterion 2.
- Values (spike, 21c and 23ai): `NUMBER` arrives as exact decimal text; `BINARY_FLOAT` as `float32`, `BINARY_DOUBLE` as `float64`; `DATE`, `TIMESTAMP` and `TIMESTAMP WITH TIME ZONE` as `time.Time` (the zone kept); `TIMESTAMP WITH LOCAL TIME ZONE` in UTC; `RAW`, `BLOB` as `[]byte`; `CLOB`, `NCLOB`, `VARCHAR2`, `NVARCHAR2`, `CHAR` (padded), `ROWID` as `string`; `BOOLEAN` (23ai only) as `bool`. `INTERVAL DAY TO SECOND` arrives as a `time.Time` in year 1, which is wrong and cannot be told from a `DATE` (known limit: use `TO_CHAR`). LOB prefetch is the default. Library bug in v3.0.1 (fixed or tracked on its master: PR #752, issue #776): a column that is a bare `NULL` (`SELECT NULL FROM dual`) gives no rows when it is the only column and a protocol error (`TTC error`) otherwise, on 21c and 23ai; the session survives. A typed `NULL` (`CAST(NULL AS VARCHAR2(1))`) works.
- `ValueHints`: the library returns an empty `DatabaseTypeName` for every column (v3.0.1; filled on its unreleased master), so hints cannot go by type name. Only binary types arrive as `[]byte`, so `IsBinary` is true for any column; `IsFloat32` is false (`BINARY_FLOAT` is already a `float32`).
- Catalog (`internal/schema/catalog_oracle.go`): scope `SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')`; tables and views from `ALL_TABLES`, `ALL_VIEWS` for that owner; columns from `ALL_TAB_COLUMNS`; primary keys from `ALL_CONSTRAINTS` and `ALL_CONS_COLUMNS`. Indexes from `ALL_INDEXES` / `ALL_IND_COLUMNS` and foreign keys from `ALL_CONSTRAINTS`, as the other catalogs show them; materialized views are marked. `\l` lists the schemas that own tables the user can see, without Oracle-maintained ones (`ALL_USERS.ORACLE_MAINTAINED = 'N'`), as Cassandra lists keyspaces and BigQuery lists datasets. Known limit: `\c NAME` sets the service name (the `database` setting), not the schema, so it does not switch to a schema `\l` lists, and `\l` marks none as current. All catalog SQL is fixed; bind variables carry values.
- `meta.dialectOf("oracle")`: identifiers fold to upper case unquoted (a new `fold` mode, like PostgreSQL's lower case); `pathOnly` (lists show the current schema).
- `sqllex`: a new `Oracle` dialect: `q'[...]'` strings (and `nq'...'`); a PL/SQL block (`BEGIN`, `DECLARE`, `CREATE [OR REPLACE] FUNCTION|PROCEDURE|PACKAGE|TRIGGER|TYPE|LIBRARY`) is not split at its inner `;` and ends at a line holding only `/`, as in SQL*Plus; `BEGIN` is a write (Oracle has no `BEGIN` transaction).

## Testing Strategy

- Unit: DSN/config building (password never in a printed string, service name, TLS mapping), `IsAuthError` on the ORA codes, value conversion for `NUMBER`, `DATE`, `RAW`.
- Integration (`-tags integration,v2`): an Oracle server in `testdata/compose-v2.yml`. Image: `gvenzl/oracle-free:23-slim-faststart` (Oracle Free 23ai; 1.3 GB compressed, 5.1 GB unpacked; the image has a healthcheck script). Test cases: `TestConnect`, `TestAuthError` (ORA-01017), `TestCancelKeepsSession`, `TestReadOnly`, `TestValues`; `TestV2Drivers` in `internal/meta`.
- Spike tests before the driver code: connect, cancel during `DBMS_SESSION.SLEEP`, session still answers, read-only behaviour, TLS with a PEM CA, and the binary size with the library linked (expected small: no dependencies).

## Boundaries

- **Ask first:** adding `github.com/sijms/go-ora/v3` (the dependency); the Oracle test image size in CI; any privilege the cancel path needs on the server.
- **Always:** pass the password only through the library's config, never in a logged string or an error message.
- **Never:** run `ALTER SYSTEM` or `KILL` against a session dbcli did not open.

## Success Criteria

1. `go test -tags integration,v2 ./internal/driver/oracle/` passes on the CI `integration-v2` job (after the server is added to `compose-v2.yml`).
2. A cancelled `DBMS_SESSION.SLEEP` returns within 2 s and the session still answers. **Spike: met for a query (0.7 s), not met for PL/SQL** (returns when the server call ends; session kept). Awaiting the user's decision on the criterion.
3. A wrong password exits 3 with the library's message, and the password appears nowhere in the output.
4. With `read_only`, a write is refused before it reaches the server (or server-side, if the spike finds a switch).
5. The stripped linux/amd64 binary grows by less than 5 MB from the library (measured, recorded in `SPEC.md`). **Not met**: measured 2026-12-10 (`-trimpath -ldflags "-s -w"`, `CGO_ENABLED=0`), 61.2 MB without the driver, 75.2 MB with it: +14.0 MB. Of that, `.rodata` grows 12.7 MB: the character set tables in the library's `converters/string_conversion_new.go`: 1.6 million `int` literals in one function, 8 bytes each (13 MB), linked whatever the server's character set. Awaiting the user's decision on the criterion.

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

Answered by the spike (T88, 2026-12-10, go-ora v3.0.1 against Oracle Free 23ai 23.26.4 and Oracle XE 21c):

1. Session-level read-only switch for a normal user? **No**: `BeginTx(ReadOnly)` is unsupported by the library; the statement guard is the check.
2. Does cancel keep the session? **Yes**, without any privilege. A query stops in under a second; a PL/SQL call only when the server call ends.
3. Does v3 take a PEM CA and client certificate? **Yes, as a `tls.Config`** (`WithTLSConfig` or a dialer); dbcli uses its own dialer to keep `ServerName` (see Design). Not run against a TCPS listener.
4. Does v3 work with 21c? **Yes**: connect, auth errors and values match 23ai (except `BOOLEAN`, new in 23ai). Cancel and the catalog were run on 23ai only; the integration tests run on 23ai.
5. Is an empty service name accepted? **No**: dbcli requires `database`.

Also from the spike: `ALL_TABLES`, `ALL_TAB_COLUMNS` and `SYS_CONTEXT('USERENV','CURRENT_SCHEMA')` work for a normal user. The binary size delta is measured in T97: +14.0 MB (success criterion 5).
