# dbcli command line

```
dbcli [flags] [profile | URL | file.db]
```

Without `-c`, a script is read from stdin when stdin is not a terminal. From an agent, always use `-c` or a redirected file; the interactive mode needs a terminal and fails with exit 2 otherwise.

## Which mode runs

| `-c` | stdin | stdout | Mode |
|---|---|---|---|
| given | any | any | batch: the statements of `-c`; stdin is ignored |
| not given | not a terminal | any | batch: the statements from stdin |
| not given | terminal | terminal | interactive (do not use) |
| not given | terminal | not a terminal | error, exit 2 |

In batch mode stdout holds only result data. Status lines and timing go to stderr and only with `--verbose`. A script stops at the first error (exit 1); statements before it stay applied.

## Flags

Every flag works with one or two dashes: `--format json` and `-format json` are the same.

| Flag | Short | Meaning |
|---|---|---|
| `--command <sql>` | `-c` | run this text, which may hold several statements, and exit |
| `--output <file>` | `-o` | write results to this file (mode 0600, truncated); an existing file is left alone when the first statement fails |
| `--yes` | `-y` | confirm destructive statements for this run; never lifts `read_only` |
| `--verbose` | `-v` | print each statement's status and timing to stderr |
| `--version` | | print `dbcli <version>` and exit 0; reads no config |
| `--config <path>` | | config file; a missing file given here is an error |
| `--profile <name>` | | connection profile |
| `--preview-themes` | | print every colour theme with a sample query and result table, and exit; for people choosing a `theme`, not for agents; no config, no connection, always coloured unless `NO_COLOR` is set |
| `--list-profiles` | | print the profile names of the config file, one per line, and exit; no connection, no passwords |
| `--driver <name>` | | `postgres`, `mysql`, `sqlite`, `cockroachdb`, `yugabytedb`, `redshift`, `tidb`, `mssql`, `clickhouse`, `cassandra`, `bigquery`, `snowflake`, `vertica` or `oracle` |
| `--host <host>` | `-h` | server host (`-h` is host, not help; `--help` prints the usage) |
| `--port <n>` | `-p` | server port |
| `--user <name>` | `-u` | user name |
| `--password <pw>` | | password; leaks into shell history and the process list, so do not use it |
| `--database <name>` | `-d` | database name, or the SQLite file |
| `--format <f>` | | `fancy_grid`, `table`, `csv`, `json` or `vertical`; use `json` |
| `--read-only` | | refuse every write |
| `--create` | | create a missing SQLite file (otherwise a missing file is an error) |

## The positional argument

One argument, after or between the flags:

| Form | Meaning |
|---|---|
| `shop` | the profile `[profile.shop]` of the config file |
| `postgres://me@localhost:5432/app` | a URL; the scheme picks the driver: a driver name, or `postgresql`, `mariadb`, `cockroach`, `crdb`, `yugabyte`, `sqlserver` |
| `shop.db` | a SQLite file; `:memory:` and names ending in `.db`, `.db3`, `.sqlite` or `.sqlite3` count, unless a profile has that name |
| `sqlite:relative.db`, `sqlite:///abs/path.db` | SQLite with an explicit scheme |

URL query parameters `sslmode`, `sslrootcert`, `sslcert` and `sslkey` set the TLS keys, `warehouse` and `role` the Snowflake keys; any other parameter is an error. Put no password in a URL you show or log.

```sh run
dbcli shop.db --read-only --format json -c 'select count(*) as n from orders'
dbcli shop.db --read-only --format csv -o ids.csv -c 'select id from orders'
dbcli --driver sqlite --database shop.db --read-only -c 'select 1'
```

To see which profiles exist, list them. The names are not secret and nothing else from the file is printed:

```sh run
dbcli --list-profiles
```

An unknown profile is exit 2 and the message lists the known profile names too:

```sh run exit=2
dbcli nope --read-only -c 'select 1'
```

With no profile, URL, file or `--driver`, the run fails with exit 2 (`no database driver`).

## Environment variables

Precedence, highest first: flags, the positional argument, `DBCLI_*`, the profile, `[main]`, the `PG*` and `MYSQL_*` variables, the built-in default. `read_only` is one-way: `true` anywhere wins over every `false`.

| Variable | Setting |
|---|---|
| `DBCLI_CONFIG` | config file path (like `--config`) |
| `DBCLI_PROFILE` | profile |
| `DBCLI_DRIVER` | driver |
| `DBCLI_HOST` | host |
| `DBCLI_PORT` | port |
| `DBCLI_USER` | user |
| `DBCLI_PASSWORD` | password; prefer this to `--password` |
| `DBCLI_DATABASE` | database |
| `DBCLI_OUTPUT_FORMAT` | output format |
| `DBCLI_READ_ONLY` | read-only (`true` or `false`) |

Fallbacks, used only when the matching driver is chosen and nothing above set the value:

| Driver | Variables |
|---|---|
| postgres | `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE`, `PGSSLMODE`, `PGSSLROOTCERT`, `PGSSLCERT`, `PGSSLKEY` |
| mysql | `MYSQL_HOST`, `MYSQL_TCP_PORT`, `MYSQL_PWD` |

A bad value (`PGPORT=abc`) is exit 2 and the message names the variable, never a password's value.

## Passwords

dbcli asks for a missing password only when stdin and stdout are both terminals. In a script or from an agent it never prompts: a server that needs a password and has none gives exit 3. Ask the user to set `DBCLI_PASSWORD` or a profile; do not put the password in a command you write.
