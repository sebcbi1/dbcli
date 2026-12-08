# Open questions and skipped items (autonomous build, T1-T55)

Appended as they come up. Each entry: task, question or skip, what was done instead.

- **T2 (LICENSE):** copyright holder not named. Not written. (Suggestion: the git author name.)
- **T3 (CI):** CI system not confirmed. No workflow written.
- **T4 (SQLite types):** modernc always returns `time.Time` for text in DATE/DATETIME/TIMESTAMP columns; no DSN option stops it. The spec says never `time.Time`. Shortcut taken: output formats it like any time value. Options: accept, wrap rows to re-format, or patch upstream.
- **T4 (multi-statement):** modernc runs every statement in one `Exec`/`Query` string. Safety relies on sqllex splitting plus `mode=ro`. `SPEC-safety.md` was not reopened. Should it be?
- **T4 (cancel):** passes, but the error is the context error, not SQLite code 9 (spec text said code 9).
- **T8 (compat env):** libpq also defines `PGSSLCERT` and `PGSSLKEY`. Not read (new variables are "ask first"). Add them?
- **T8 (URL):** query parameters in a connection URL (`?sslmode=...`) are ignored (shortcut).
- **T7/T8:** committed together (one file, `Resolve` calls the compat code).
- **T14 (SSH):** the trust-on-first-use prompt runs inside the 30 s SSH handshake deadline (shortcut). No end-to-end `Connect` test through a tunnel yet; T18 and T20 cover it against real servers.
- **T15 (SQLite):** the WAL-in-read-only-directory case was not run. ATTACH under `mode=ro` can write the attached file, so safety must refuse ATTACH (it does per spec).
- **T18 (PostgreSQL):** `Exec("a; b")` with no arguments runs both statements (pgx switches to the simple protocol); only `Query` refuses. The safety guard must split statements itself and never rely on the driver. Is that acceptable, or should the driver pass a dummy query-mode argument to force the extended protocol on `Exec` too?
- **T18:** the Unix-socket integration case was not run (compose exposes no socket). Unit tests cover the socket config.
- **T18:** added `internal/testutil/sshd`, a shared in-process SSH server for the driver integration tests; `connection`'s own ssh_test.go still has its own copy (not deduplicated).
