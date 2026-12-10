# Spec: driver-bigquery (module id `driver-bigquery`)

Part of `SPEC.md`. Depends on: `connection`. Used by: `cmd/dbcli` (blank import).

Written after the code (commit `9e14261`, 2026-12-10) to record what was built; the driver, its database/sql adapter and the dependency were approved in conversation.

## Objective

Run BigQuery SQL from dbcli with Google's own credentials, the same output, safety and meta commands, and no password handling.

Success looks like: `dbcli --driver bigquery --host my-project --database sales -c 'select count(*) from orders'` prints the count, Ctrl+C cancels the job on the server (so it stops billing), and `\dt`, `\d`, `\l` show the dataset's tables and the project's datasets.

## Tech Stack

- `cloud.google.com/go/bigquery` (Apache-2.0). Approved. Pulls in `google.golang.org/api`, gRPC, protobuf, Arrow and OpenTelemetry: about **22 MB** of the stripped binary (measured 2026-12-10; the binary went from about 18 MB at v1 to 57-62 MB with all v2 drivers).

## Design

- Name `bigquery`, scheme `bigquery`, `Network() == false` (an HTTPS API: no SSH tunnel, TLS always on), no default port.
- `host` is the project (empty: the project of the credentials, `bigquery.DetectProjectID`); `database` is the default dataset, `dataset` or `project.dataset`. `user` and `password` are ignored.
- Credentials: Application Default Credentials (`gcloud auth application-default login`, `GOOGLE_APPLICATION_CREDENTIALS`, or the metadata server). The driver implements `connection.NoPassword`, so dbcli never prompts for a password.
- Emulator: `BIGQUERY_EMULATOR_HOST=host:port` points the client at a local emulator without authentication (tests only).
- Adapter (`sqlconn.go`): every `database/sql` connection shares one client (stateless HTTP). Each statement is a query job with the default project and dataset set; no prepared statements; multi-statement transactions are not kept (they need a BigQuery session). `Ping` is a dry-run query (free). A cancelled context calls `job.Cancel`. `ExecContext` reports affected rows for DML; `QueryContext` reads one row ahead to learn the schema.
- Values: scalars keep a Go type; `NUMERIC` (9 digits) and `BIGNUMERIC` (38) are exact decimal text without trailing zeros; arrays and structs become JSON with struct field order kept; `ARRAY<T>` is the type name of a repeated field; `BYTES` is binary; `FLOAT64` is not float32.
- Auth error: HTTP 401, or "could not find default credentials" / "oauth2: cannot fetch token". A 403 is a permission on one resource, not a login failure.
- Read-only: no server-side switch; the statement guard (Generic dialect, strict check) is the check.
- Catalog (`catalog_bigquery.go`): the scope is the bare dataset name from the driver (`Dataset()` through `driverConn`); tables, views and materialized views from `` `project`.`dataset`.INFORMATION_SCHEMA.TABLES `` and `COLUMNS`; `\l` lists datasets through the client (`INFORMATION_SCHEMA.SCHEMATA` without a region covers the US region only). `// shortcut:` column defaults are not read (the emulator lacks `column_default`); unenforced primary keys are not read.

## Testing Strategy

- Integration (`-tags integration,v2`, `ghcr.io/goccy/bigquery-emulator` on port 9050, project `dbcli-test`, dataset `dbcli`): `TestValues`, `TestStatements`, `TestCancelKeepsSession`, `TestAuthError`; `TestV2Drivers` in `internal/meta` (the fixture drops and recreates tables, since the emulator refuses `DROP SCHEMA`).
- Not tested against real BigQuery (needs a billed project).

## Success Criteria

1. The integration tests pass against the emulator on the CI `integration-v2` job.
2. No password prompt ever appears for `bigquery`.
3. Missing credentials exit 3 with Google's message.

## Decisions

- Adapter over the official client rather than a third-party `database/sql` driver: job cancellation and exact numerics need the client API.
- Project as `host` and dataset as `database`: no new config key.

## Open Questions

- Binary size: build tags to leave BigQuery (and Snowflake) out of the default binary were declined before the size was measured; to revisit if size matters.
