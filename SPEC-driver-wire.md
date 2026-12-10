# Spec: driver-wire (module id `driver-wire`)

Part of `SPEC.md`. Depends on: `connection`, `driver-postgres`, `driver-mysql`. Used by: `cmd/dbcli` (through the postgres and mysql packages).

Written after the code (commit `0e69cbb`, 2026-12-10) to record what was built and approved in conversation: "do wire compatible ones, check yugabyte too".

## Objective

Reach the databases that speak the PostgreSQL or MySQL protocol through the v1 drivers, each under its own name so the default port, the cancel path and read-only are right for it, without a new dependency.

Success looks like: `dbcli cockroachdb://root@host/defaultdb` connects on port 26257, Ctrl+C stops a running statement and keeps the session, and `\dt`, `\d`, `\l` work as on the family's server.

## Design

| Driver name | Schemes | Default port | Family | Cancel | Server-side read-only |
|---|---|---|---|---|---|
| `cockroachdb` | `cockroachdb`, `cockroach`, `crdb` | 26257 | postgres | `SHOW session_id`, then `CANCEL QUERIES IF EXISTS (SELECT query_id FROM [SHOW CLUSTER QUERIES] WHERE session_id = $1)` (no `pg_cancel_backend`) | `default_transaction_read_only` |
| `yugabytedb` | `yugabytedb`, `yugabyte` | 5433 | postgres | `pg_cancel_backend` | `default_transaction_read_only` |
| `redshift` | `redshift` | 5439 | postgres | `pg_cancel_backend` | `default_transaction_read_only` |
| `tidb` | `tidb` | 4000 | mysql | `KILL QUERY` | none: TiDB refuses `SET SESSION TRANSACTION READ ONLY` ("only noop implementation"), so the statement guard is the only check |

- The postgres package registers `driver{name, schemes, port}` values beside `postgres`; the mysql package registers `tidb` beside `mysql`. Everything else (DSN, TLS, auth errors, value hints) is the family's code.
- Each name maps to its family in `sqllex.DialectFor`, `meta.dialectOf` and `schema.catalogs` (the family's catalog SQL).
- `--driver` help lists the registered driver names.

## Testing Strategy

- `testdata/compose-v2.yml` runs CockroachDB, YugabyteDB and TiDB (`latest` images). Tests need `-tags integration,v2`.
- `internal/driver/postgres/wire_integration_test.go`: `TestWireConnect`, `TestWireDefaultPort`, `TestWireReadOnly`, `TestWireInterruptKeepsSession` (CockroachDB and YugabyteDB).
- `internal/driver/mysql/tidb_integration_test.go`: `TestTiDBConnect`, `TestTiDBReadOnly` (a read-only connect works; the guard's refusal is covered by the `safety` tests), `TestTiDBInterrupt`.
- `TestV2Drivers` in `internal/meta/v2_integration_test.go` runs `\dt`, `\d`, `\l` on each.
- Redshift has no local server: **untested**.

## Boundaries

- **Always:** reuse the family's code; a difference goes in a `d.name` branch with a comment saying why.
- **Ask first:** a separate package for a wire-compatible database; claiming Redshift support beyond "untested".
- **Never:** send `SET SESSION TRANSACTION READ ONLY` to TiDB (it fails the connect).

## Success Criteria

1. Each name connects with its default port and passes the wire integration tests (Redshift excepted).
2. Ctrl+C during `pg_sleep`/`SLEEP` on CockroachDB, YugabyteDB and TiDB returns and the session still answers.
3. With `read_only`, a write fails server-side on CockroachDB and YugabyteDB; on TiDB a read-only connect works and the statement guard is the check.

## Decisions

- Own driver names rather than a `flavor` key: the URL scheme alone picks the port and the cancel path, and no config key is added.
- YugabyteDB `fresh` in the meta test uses `DROP DATABASE ... WITH (FORCE)`: its background connections otherwise made the drop flaky.

## Open Questions

- Redshift: needs a test cluster before it can be called supported.
