---
name: dbcli
description: >-
  Run SQL and inspect the schema of PostgreSQL, MySQL/MariaDB, SQLite, SQL
  Server, ClickHouse, Cassandra, BigQuery, Snowflake, Vertica and Oracle databases
  from the shell with the dbcli command. Use when the user asks to
  query, explore or export data from a database, to list tables or columns, to
  check what a query returns, or mentions dbcli, a database profile or a
  .sqlite file. Covers non-interactive use, JSON and CSV output, read-only and
  safety flags, exit codes and the config file.
---

# dbcli

`dbcli` is a command line client for PostgreSQL, MySQL/MariaDB and SQLite. You use it from a shell, with no terminal: you give the SQL with `-c`, it prints the result to stdout and exits with a code.

## Rules that never change

1. **Give the SQL with `-c "<sql>"`, or from a file: `dbcli ... < file.sql`.** Never start `dbcli` bare, and never with an inherited stdin. With no `-c` it reads stdin until it closes, and your stdin may never close, so the call hangs. Interactive mode is for people.
2. **Pass `--format json` when a program reads the output.** Use `--format csv` with `-o <file>` for a large result. Never parse `fancy_grid` or `table`: they are for eyes, and they cut long text.
3. **Pass `--read-only` on every call** unless the user asked you to change data. It refuses every write, and `--yes` does not lift it.
4. **Never pass `--yes` on your own.** A destructive statement (`DROP`, `TRUNCATE`, or a `DELETE` or `UPDATE` with no `WHERE`) is refused with `not confirmed` and exit 1. That is a question for the user, not an obstacle: show them the exact statement and ask.
5. **Never put a password in an argument, a URL or a command you print.** Use a profile from the config file, `DBCLI_PASSWORD`, or the standard `PGPASSWORD` and `MYSQL_PWD`. If the connection fails with an authentication error (exit 3), stop and ask the user.
6. **Look before you write SQL.** Run `\dt` for the tables and `\d <table>` for the columns. Do not guess names.
7. **Add `LIMIT`.** A script has no row limit: `select * from big_table` returns every row.
8. **Check the exit code and read stderr.** stdout holds data only. Errors, notices and timing go to stderr.

## Quick start

A profile is a name in the user's config file; `dbcli --list-profiles` prints the names. A URL or a SQLite file path works with no config. Examples use a database called `shop`.

```sh
dbcli prod --read-only --format json -c "select count(*) as n from orders"
dbcli postgres://app@db.example.com/shop --read-only --format json -c "select 1"
```

Name the database as a profile, a URL or a SQLite file. The commands you use most are the same on all three (SQLite here):

```sh run
dbcli shop.db --read-only --format json -c "select id, total from orders order by id limit 5"
```

```sh run
dbcli shop.db --read-only --format json -c '\dt'
```

```sh run
dbcli shop.db --read-only --format json -c '\d orders'
```

A SQLite file that does not exist is an error (exit 3); `--create` makes it, and is a write.

To see which profiles exist without printing a password, list the section names only (`references/config.md` says where the file is).

## Reading the result

`--format json` prints an array of objects, one object per line, columns in query order:

```sh run
dbcli shop.db --read-only --format json -c "select id, customer, total from orders order by id"
```

- SQL `NULL` is `null`. An empty result is `[]`.
- Numbers are JSON numbers. `NUMERIC` and `DECIMAL` are JSON **strings**, so no digit is lost; convert them yourself.
- Binary values are hex strings. JSON and JSONB columns are embedded as JSON.
- Duplicate column names get a suffix (`id`, `id_2`). Alias your columns.
- Each statement that returns rows prints its own array, one after another. That is not one JSON document: **run one query per call** when a program parses the output.
- `\dt` prints `Schema`, `Name` and `Type`. `\d <table>` prints `Column`, `Type`, `Nullable` (`not null` or empty) and `Default`.

## Exit codes

| Code | Meaning | What to do |
|---|---|---|
| 0 | every statement ran | read stdout |
| 1 | a statement failed, was refused (`read-only mode is on`, `not confirmed`) or the SQL is unterminated | read stderr: `ERROR: statement N, line L: ...` names the statement. Fix the SQL, or ask the user for a refused write |
| 2 | usage or config error: bad flag, unknown profile, no database given, bad value | fix the command; stderr says what |
| 3 | could not connect, or the connection was lost during the run | check the host, the port and the credentials; do not retry in a loop; ask the user |
| 130 | interrupted | the run was stopped on purpose |

## Changing data safely

Only when the user asked for it. Then:

- Drop `--read-only` and show the user the statements first. A `DELETE ... WHERE` or `UPDATE ... WHERE` is not asked about: without `--read-only` it just runs.
- Add `--yes` only when the user has said yes to those exact statements; it is for the destructive ones above.
- A script stops at the first error with exit 1. Statements before it **stay applied**.
- One `dbcli` call is one session. `-c "begin; ...; commit;"` is one transaction; two separate calls are two sessions, so a `begin` in one is gone in the next.
- Check the result afterwards with a read-only call.

## Where to read more

Open a file only when the task needs it. Each one is complete on its own topic.

- [references/cli.md](references/cli.md): every flag, the positional forms, environment variables, modes, passwords.
- [references/config.md](references/config.md): the config file, every key, profiles, `read_only`.
- [references/output.md](references/output.md): the five formats, the JSON and CSV rules, NULL, cut values, `--output`.
- [references/meta-commands.md](references/meta-commands.md): which `\` commands work in a script, `\d` in json, saved queries.
- [references/sql-by-database.md](references/sql-by-database.md): quoting, `LIMIT`, catalog queries, dates and `explain` for PostgreSQL, MySQL/MariaDB and SQLite.
- [references/troubleshooting.md](references/troubleshooting.md): every error message, its exit code and what to do.

## Version

This skill was written by `dbcli skill setup` for the dbcli build that carries it. `dbcli skill setup` replaces this folder with a newer one; copy the folder to another name to keep edits. `dbcli skill show` prints this file.
