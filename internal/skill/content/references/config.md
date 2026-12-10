# dbcli config file

A TOML file. Read it only when the user asks about the configuration; it may hold a password, so do not print it into your answer.

## Location

- Default: `dbcli/config.toml` in the user config folder (`~/.config` on Linux, `~/Library/Application Support` on macOS, `%AppData%` on Windows).
- Override with `--config <path>` or `DBCLI_CONFIG`. A missing file given this way is an error and is never created.
- On the first launch with no file, dbcli writes a commented template to the default path (mode 0600) and prints `dbcli: wrote a default config file to <path>` to stderr. Every key in it is commented out at its default.
- An unknown key is a warning, not an error. A wrong type or value is an error that names the key, the section and the file.
- On Unix, a file with a `password` key, or a password inside a `url`, and group or other permission bits gets a warning: `chmod 600` it.

## Sections

`[main]` holds defaults. `[profile.<name>]` holds one connection and may override any key. A profile name is a bare key: letters, digits, `-` and `_`. `[named_queries]` holds saved queries and is written by dbcli itself (`\ns name query`).

Precedence, highest first: flags, the positional argument, `DBCLI_*`, the profile, `[main]`, `PG*`/`MYSQL_*`, the default.

`default_profile` in `[main]` names the profile used when no profile, URL, file or driver is given.

## Connection keys (profile or `[main]`)

| Key | Default | Meaning |
|---|---|---|
| `url` | | the command-line URL or file form (`postgres://me@localhost/db`, `sqlite:x.db`); the keys below override its parts; may hold a password |
| `driver` | | `postgres`, `mysql`, `sqlite`, `cockroachdb`, `yugabytedb`, `redshift`, `tidb`, `mssql`, `clickhouse`, `cassandra`, `bigquery`, `snowflake`, `vertica` or `oracle` |
| `host` | | server host; BigQuery: the project (default: the one of the Google credentials); Snowflake: the account when `account` is unset |
| `port` | driver default | server port |
| `user` | | user name |
| `password` | | optional; left out, the connection asks only on a terminal |
| `database` | | database name, or the SQLite file; Cassandra: the keyspace; BigQuery: the dataset; Snowflake: `db` or `db/schema`; Oracle: the service name (required), e.g. `FREEPDB1` |
| `account` | | Snowflake account identifier (`orgname-account`) |
| `warehouse` | | Snowflake warehouse |
| `role` | | Snowflake role |
| `ssl_mode` | unset (no verification) | `disable`, `allow`, `prefer`, `require`, `verify-ca` or `verify-full` |
| `ssl_ca` | | CA certificate file |
| `ssl_cert` | | client certificate file |
| `ssl_key` | | client key file |
| `ssh_host` | | connect through this SSH host |
| `ssh_port` | 22 | SSH port |
| `ssh_user` | | SSH user |
| `ssh_key` | | SSH private key file; without it the SSH agent is used |
| `read_only` | false | refuse every write; see below |
| `create` | false | SQLite: create a missing database file (also `--create`) |
| `connect_timeout` | 10 | seconds, a positive integer |

`ssl_cert`, `ssl_key`, `connect_timeout`, `account`, `warehouse` and `role` have no flag and no environment variable. BigQuery ignores `user` and `password` and logs in with the Google application default credentials (`gcloud auth application-default login`). An unknown host key over SSH needs `ssh <ssh_host>` run once by the user; dbcli does not trust it blindly in a script.

## Behaviour keys (`[main]`, and a profile may override them)

| Key | Default | Meaning |
|---|---|---|
| `output_format` | `fancy_grid` | `fancy_grid`, `table`, `csv`, `json` or `vertical`; always pass `--format json` instead of relying on it |
| `null_string` | `<null>` | how NULL is shown in table and vertical output (not in `json` or `csv`) |
| `max_cell_width` | 128 | cut a longer text in table output; 0 = never |
| `row_limit` | 1000 | interactive sessions only; a script is not limited, so add `LIMIT` |
| `auto_expand` | false | interactive: switch a wide table to vertical |
| `timing` | true | interactive: show the time per statement |
| `pager` | `viewer` | interactive only; a script and `-o` never use a pager |
| `theme` | `auto` | interactive colours |
| `prompt` | `\u@\h:\d\t> ` | interactive prompt |
| `continuation_prompt` | `default` | interactive: the prefix of later lines of a multi-line input; `none` for no prefix, so a selection copied from the terminal is clean SQL; for people, not agents |
| `smart_completion` | true | interactive completion |
| `multi_line` | false | interactive input |
| `vi` | false | interactive input: edit the line with vi keys (starts in insert mode, Esc for normal mode); for people, not agents |
| `history_file` | `default` | interactive history |
| `confirm_destructive` | true | ask before `DROP`, `TRUNCATE`, and `DELETE` or `UPDATE` without `WHERE`; in a script the answer is `--yes` |
| `default_profile` | | see above |

## `read_only` is one-way

`read_only` is true when any layer says true: a flag, `DBCLI_READ_ONLY`, a profile or `[main]`. A `false` in a higher layer does not clear it, and `--yes` does not lift it. If a write is refused and the user wants it, they must change the config themselves; do not edit it to get around the refusal.

## Example profiles

```toml
[profile.local]
driver = "postgres"
host = "localhost"
port = 5432
user = "me"
database = "app"
read_only = true

[profile.prod-ssh]
driver = "mysql"
host = "db.internal"
user = "ro"
database = "shop"
ssh_host = "bastion.example.com"
ssh_user = "me"
ssh_key = "~/.ssh/id_ed25519"

[profile.notes]
driver = "sqlite"
database = "/path/notes.db"

[profile.reports]
url = "postgres://ro@db.example.com/shop?sslmode=verify-full"
```

A profile can be one line with `url`: it takes the same text as the command-line argument. Keys beside it override its parts, so a password can stay out of the file's URL: `url = "mysql://ro@db.example.com/shop"` with `password = "..."` on the next line.

Use one with `dbcli local --format json -c '\dt'`.

## Listing profiles

Run `dbcli --list-profiles`: the profile names, sorted, one per line, with `--config` or `DBCLI_CONFIG` honoured. It reads the file only: no connection, and no host, user or password is printed. A config with no profiles prints nothing and exits 0; a `--config` file that does not exist is exit 2. Use it before `dbcli <name> ...` when the user has not said which profile.
