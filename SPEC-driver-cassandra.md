# Spec: driver-cassandra (module id `driver-cassandra`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

Written after the code (2026-12-10) to record what was built; the driver, its database/sql adapter and the dependency were approved in conversation.

## Objective

Run CQL against Apache Cassandra (and CQL-compatible servers) from dbcli, with the same output, safety and meta commands as the SQL databases.

Success looks like: `dbcli cassandra://cassandra@host/shop` connects to keyspace `shop`, `SELECT` results print with cqlsh-style values, Ctrl+C stops a statement, and `\dt`, `\d` list the keyspace's tables.

## Tech Stack

- `github.com/apache/cassandra-gocql-driver/v2` (Apache-2.0). Approved. It has no `database/sql` driver, so dbcli has a small adapter.

## Design

- Name `cassandra`, scheme `cassandra`, port 9042, `Network() == true`. `database` is the keyspace (optional).
- Cluster: only the given address (`DisableInitialHostLookup`, one connection): through an SSH tunnel or a port mapping the addresses in `system.peers` cannot be reached. No client statement timeout (the server's apply; Ctrl+C cancels). `PasswordAuthenticator` when a user or password is set; TLS from dbcli's config.
- Adapter (`sqlconn.go`): every `database/sql` connection shares one gocql session, which pools its own connections. No transactions, no prepared statements. `Keyspace()` exposes the session keyspace to the schema catalog through `sql.Conn.Raw` (CQL has no query for it; gocql refuses `USE`).
- Values are written as cqlsh does: a time of day as `08:09:10.123000000`, a duration as `1mo2d1h30m0s`; collections and UDTs as text. `ColumnTypeDatabaseTypeName` names the types output treats apart (`BLOB` is binary; a `float` arrives as float32).
- Auth error: protocol code 0x0100 (bad credentials), or the server's / gocql's message text when session creation flattened the error.
- Not a `SessionDriver`: a cancelled context abandons the request and the shared session stays.
- Read-only: no server-side switch; the statement guard (Generic dialect, strict check; `BEGIN BATCH` counts as a write) is the check.
- Catalog (`catalog_cassandra.go`): the session keyspace through `driverConn`, or every non-system keyspace when none is set; tables and materialized views from `system_schema`, sorted in Go (CQL cannot `ORDER BY` there). Every column but the primary key is nullable.

## Testing Strategy

- Unit: `TestText` (value formatting).
- Integration (`-tags integration,v2`, `cassandra:latest` with password auth): `TestConnect`, `TestAuthError`, `TestValues`, `TestCancelKeepsSession`; `TestV2Drivers` in `internal/meta`.

## Success Criteria

1. The integration tests pass on the CI `integration-v2` job.
2. A wrong password exits 3 (auth error), not 1.
3. `\d <table>` shows the primary key columns as not null.

## Decisions

- One shared session per connect rather than one per `database/sql` connection: gocql pools internally and a session is expensive.
- `IsAuthError` is nil-safe and matches text as a fallback, because gocql wraps the error with `%v`.
