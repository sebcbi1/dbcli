# dbcli meta commands

Meta commands start with a backslash and are not SQL. In a batch run (`-c` or a script on stdin) only a few work. The rest stop the run with exit 1 and this error:

```sh run exit=1
dbcli shop.db --read-only -c '\x'
```

```text
ERROR: line 1: \x is not available in batch mode
```

An unknown command is `ERROR: line N: unknown command \name`, also exit 1.

## Commands that work in a script

| Command | Alias | What it does |
|---|---|---|
| `\dt` | | list tables; `\dt [pattern]` filters |
| `\d` | | no argument: list tables and views, and on PostgreSQL also sequences, functions, domains, types, text search configurations and extensions; `\d name` describes one relation (columns, types, nullability, defaults, and the rest the database reports), or on PostgreSQL shows the sequence, index, function, domain, type, text search configuration or extension of that name; a pattern describes each match |
| `\d+` | | no name: PostgreSQL only, the `\d` list with owner, size and description; `\d+ name` describes one object (no pattern) and then prints its DDL on PostgreSQL, MySQL, MariaDB and SQLite; with `--format json` or `csv` only the DDL prints, one row per definition in the column `ddl`; a built definition starts with `-- built by dbcli from the catalog` |
| `\dv` | | list views; `\dv [pattern]` filters |
| `\dm` | | list materialized views (PostgreSQL; empty elsewhere) |
| `\dt+`, `\dv+`, `\dm+` | | the same lists with owner, size and description on PostgreSQL |
| `\l` | `\list` | list databases (for SQLite, the file) |
| `\?` | `\help` | list every command |
| `\q` | `\quit` | end the run here; the rest of the script is not read |

They use the current `--format`, so with `--format json` they print JSON:

```sh run out
dbcli shop.db --read-only --format json -c '\dt'
```

```text
[
{"Schema":"main","Name":"orders","Type":"table"}
]
```

`\d name` prints one row per column, with the keys `Column`, `Type`, `Nullable` (`"not null"` or `""`) and `Default` (`""` when none):

```sh run out
dbcli shop.db --read-only --format json -c '\d orders'
```

```text
[
{"Column":"id","Type":"INTEGER","Nullable":"not null","Default":""},
{"Column":"customer","Type":"TEXT","Nullable":"","Default":""},
{"Column":"total","Type":"numeric","Nullable":"","Default":""},
{"Column":"shipped_at","Type":"TEXT","Nullable":"","Default":""}
]
```

The meta commands never truncate their lists and never run SQL you typed. Notices (for example a stale schema) go to stderr, so stdout stays data.

## PostgreSQL-only listings

These work in a script on PostgreSQL. On MySQL and SQLite they fail with `not available for driver <name>`. A pattern uses `*` and `?` and may start with a schema (`app.user*`). Each command that has a `+` form (`\ds+`, `\df+`, `\du+`, `\dn+`, `\di+`, `\dD+`, `\dE+`, `\dF+`, `\dT+`, `\dTS+`, `\db+`, `\dx+`) adds owner, size and description columns (`\dx+` lists the objects each extension holds).

| Command | What it lists |
|---|---|
| `\ds` | list sequences; `\ds [pattern]` filters |
| `\df` | list functions and procedures with their result and argument types |
| `\du` | list roles with their attributes and memberships (never a password) |
| `\dn` | list schemas |
| `\di` | list indexes and their tables |
| `\dp` | list access privileges of relations, functions and schemas |
| `\dD` | list domains with their base type, default and checks |
| `\dE` | list foreign tables and their servers |
| `\dF` | list text search configurations |
| `\dT` | list user data types (enum, composite, range, base, domain) |
| `\dTS` | list data types including the system ones |
| `\db` | list tablespaces |
| `\ddp` | list default access privileges |
| `\dx` | list extensions |

## Commands that fail in a script

These change the session or the terminal, so a script cannot use them. Put the setting in a flag instead.

| Command | Alias | Use instead |
|---|---|---|
| `\c` | `\connect` | start `dbcli` again with another profile or `--database` |
| `\x` | | `--format vertical`, or end a statement with `\G` |
| `\timing` | | `--verbose` |
| `\o` | | `--output <file>` |
| `\limit` | | put `LIMIT` in the SQL |
| `\format` | | `--format` |
| `\refresh` | | nothing; start `dbcli` again |

## Saved queries

A saved query is SQL kept under a name in the config file, with `$1` to `$9` for arguments.

| Command | In a script |
|---|---|
| `\n name [args]` | works: runs the saved SQL with the arguments in place of `$1`..`$9`; the SQL then goes through the same checks as typed SQL (`--read-only`, `--yes`) |
| `\n` | fails: lists the saved queries; interactive only |
| `\ns` | fails: `\ns name query` saves; interactive only |
| `\ns!` | fails: saves and replaces an existing name; interactive only |
| `\nd` | fails: `\nd name` deletes; interactive only |

A script never writes the config file, so it cannot create or change a saved query. If the user says a query named `top` exists:

```
dbcli shop --read-only --format json -c '\n top 5'
```

A wrong number of arguments sends nothing and gives an error such as `query top takes 1 argument, got 0`. A name that does not exist is `ERROR: line 1: no saved query nope`. Never save a query for the user on your own; the config file is theirs.

## Not supported

`\i`, `\e`, `\copy`, and `\pset` are not commands here (they give `unknown command`). On MySQL and SQLite the PostgreSQL-only commands fail with `not available for driver <name>`; patterns use `*` and `?`. For anything else, query the catalog with SQL.
