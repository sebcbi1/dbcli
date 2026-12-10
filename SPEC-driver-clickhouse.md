# Spec: driver-clickhouse (module id `driver-clickhouse`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

Written after the code (commit `b5e4b75`, 2026-12-10) to record what was built; the driver and dependency were approved in conversation.

## Objective

Implement `connection.Driver` for ClickHouse over its native protocol, pure Go.

Success looks like: `dbcli clickhouse://default@host/default` connects, read-only is enforced by the server, Ctrl+C kills the running query and keeps the session with its temporary tables, and values print as `clickhouse-client` shows them.

## Tech Stack

- `github.com/ClickHouse/clickhouse-go/v2` (Apache-2.0), through `database/sql`. Approved. Pulls in `ch-go`, `paulmach/orb`, `shopspring/decimal`, compression libraries and OpenTelemetry.

## Design

- Name `clickhouse`, scheme `clickhouse`, port 9000, `Network() == true`. `// shortcut:` TLS goes to the given port; servers serve native TLS on 9440, so `-p 9440` is needed with `ssl_mode` require or verify-*.
- Read-only: setting `readonly = 2`. The server refuses writes, still allows `SETTINGS` clauses, and refuses changing `readonly` itself. `sqllex` counts a `readonly` setting in a statement as lifting read-only.
- `SessionDriver`: clickhouse-go closes the connection when a statement's context is cancelled. Each connection gets a random tag (`dbcli-<hex>`) sent as the `query_id` of every statement; `InitSession` returns the tag and `Interrupt` runs `KILL QUERY WHERE query_id = ? ASYNC` from the pool. Equality on `query_id` needs no grant on `system.processes`; code 785 (NOTHING_TO_KILL) is not an error. `// shortcut:` behind a load balancer over several replicas the kill can land on another node.
- A statement with no result (SET, CREATE through Query) ends before any data block and clickhouse-go reports `ErrBadConn`; the connection wrapper returns empty rows when the connection still answers a ping, so database/sql does not drop the session.
- Auth errors: codes 516 (AUTHENTICATION_FAILED) and 192 (UNKNOWN_USER, older servers).
- `ValueConverter`: `Array(UInt8)` (scans as `[]byte`) is printed as a list, big integers as decimal text, `Date`/`Date32` as `YYYY-MM-DD`. `IsBinary` is false (a String is shown as text); `Float32` is float32.
- Catalog (`catalog_clickhouse.go`): `system.tables` and `system.columns` of the current database; the sorting key shows as the primary key; no foreign keys; skip indexes left out.

## Testing Strategy

- Integration (`-tags integration,v2`, `clickhouse/clickhouse-server:latest`, `testdata/clickhouse-users.xml` adds a SELECT-only user): `TestConnect`, `TestAuthError`, `TestReadOnly`, `TestCancelKeepsSession` (also read-only and as the SELECT-only user), `TestConvertValue`, `TestQueryWithoutResult`; `TestV2Drivers` in `internal/meta`.

## Success Criteria

1. The integration tests pass on the CI `integration-v2` job.
2. A cancelled `sleepEachRow` query returns and the session still answers, also in read-only mode and for a user with SELECT only.
3. With `read_only`, `INSERT` fails on the server and `SETTINGS readonly = 0` is refused.

## Decisions

- Kill by `query_id` rather than closing the connection: the session and its temporary tables survive.
- The classifier no longer counts a write word inside a qualified name (`system.tables`) as a write, and `EXISTS` is a read verb.
