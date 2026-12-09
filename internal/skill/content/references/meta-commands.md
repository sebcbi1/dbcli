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
| `\d` | | no argument: list tables and views; `\d name` describes one relation (columns, types, nullability, defaults, and the rest the database reports); a pattern describes each match |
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

`\dv`, `\di`, `\df`, `\dn`, `\du`, `\i`, `\e`, `\copy`, `\d+`, `\dt+`, and `\pset` are not commands here (they give `unknown command`). Views and indexes show in `\d` and `\d name`. For anything else, query the catalog with SQL.
