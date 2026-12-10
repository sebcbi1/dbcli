# Spec: config (module id `config`)

Part of `SPEC.md`. Depends on: nothing. Used by: connection, safety, non-interactive, repl, saved-queries.

## Objective

Load one TOML file, resolve a named connection profile, and merge the result with environment variables and command-line flags into a single typed `Settings` value. Nothing else in dbcli reads the file, env or flags directly.

Precedence, highest first: **flags > `DBCLI_*` env > profile table > `[main]` > psql/mysql compatibility env > built-in default**. The compatibility variables (`PGHOST`, `MYSQL_PWD`, ...) only fill gaps; see "Compatibility environment variables".

`read_only` is the one exception: it is one-way. It is `true` when any layer sets `true`, and a `false` in a higher layer does not clear it (see `SPEC-safety.md`).

Success looks like: any module asks `config` for a `Settings` and never worries where a value came from.

## Tech Stack

- Go, stdlib `flag`, `net/url`, `os`.
- TOML parser: **`github.com/BurntSushi/toml` (approved).** It is the only dependency of this module.
  - A short spike must still confirm: TOML 1.0 conformance, current release and maintenance status, minimum Go version, and how the encoder handles writes (see "Behavior and errors"). If it fails, the fallback is `github.com/pelletier/go-toml/v2`, and I'd come back to you first.
  - No realistic own-parser fallback exists. TOML (nested tables, typed values, escapes, multi-line strings) is too large to hand-roll in a few dozen lines.

## File format

Location: `os.UserConfigDir()/dbcli/config.toml`. Override with `--config <path>` or `DBCLI_CONFIG`.

```toml
[main]
smart_completion = true
multi_line = false
vi = false                    # true: edit the input line with vi keys; starts in insert mode, Esc for normal mode (SPEC-repl.md)
prompt = "\\u@\\h:\\d\\t> "   # REPL prompt, escapes in SPEC-repl.md
continuation_prompt = "default"  # "default" = "->" under the prompt | "none" = no prefix on later lines (clean to copy) | any other text
pager = "viewer"              # viewer (default on a terminal) | "off" | a command such as "less -SRXF"
output_format = "fancy_grid"  # fancy_grid | table | csv | json | vertical
theme = "auto"                # auto | dark | light | none | a syntax style name such as "monokai"
null_string = "<null>"        # how NULL is shown in table and vertical output
auto_expand = false           # switch a too-wide table to vertical
row_limit = 1000             # interactive sessions only; batch ignores it (SPEC-non-interactive.md)
max_cell_width = 128          # cut a longer text value in table output and end it with "⋯"; 0 = never
timing = true
history_file = "default"      # "default" = os.UserConfigDir()/dbcli/history
read_only = false
confirm_destructive = true
connect_timeout = 10          # seconds, default 10
create = false                # sqlite: create a missing database file (also --create)
default_profile = "local"     # optional

[profile.local]
url = "postgres://me@localhost:5432/app"   # optional; same forms as the command-line argument, see "The url key"
driver = "postgres"
host = "localhost"
port = 5432
user = "me"
database = "app"
password = "secret"           # optional, see "Passwords"
ssl_mode = "require"          # disable | allow | prefer | require | verify-ca | verify-full
ssl_ca = "/path/ca.pem"
ssl_cert = "/path/client.pem" # client certificate, optional
ssl_key = "/path/client.key"
read_only = true              # overrides [main] for this profile

[profile.notes]
url = "sqlite:notes.db"       # the url key: one line for a whole connection, see "The url key"

[profile.prod-ssh]
driver = "mysql"
host = "db.internal"
user = "ro"
database = "shop"
ssh_host = "bastion.example.com"
ssh_port = 22
ssh_user = "me"
ssh_key = "~/.ssh/id_ed25519"

[named_queries]               # owned by the saved-queries module
top = "select * from t limit 10"
```

- Comments use `#` only, which is the TOML form.
- Booleans are TOML booleans: `true` or `false`, lowercase. A quoted `"true"` is a type error that names the key.
- Strings are quoted. Integers (`port`, `row_limit`, `ssh_port`) are unquoted.
- Key names follow pgcli/mycli/litecli where one exists. Keys needed by later modules are added in that module's spec, which amends this table. `vi` (bool, default false, `[main]` and profiles, no flag or env var; added 2026-12-09) is read by `SPEC-repl.md` ("Vi mode"). `prompt` (string, default `\u@\h:\d\t> `, `[main]` and profiles, no flag or env var) is in the table above for `SPEC-repl.md`. `row_limit` applies to interactive sessions only. `max_cell_width` (integer columns, default 128, 0 = no cut, negative is an error; `[main]` and profiles, no flag or env var) is read by `SPEC-output.md`.

### The `Settings` fields

No spec named the struct before; these are the names other specs use (`SPEC-connection.md`, `SPEC-safety.md`, `SPEC-meta-commands.md`, `SPEC-repl.md`). One field per key, Go-cased, tags omitted:

```go
type Settings struct {
	Driver, Host, User, Password, Database string
	Port                                   int
	SSLMode, SSLCA, SSLCert, SSLKey        string
	SSHHost, SSHUser, SSHKey               string
	SSHPort                                int
	ReadOnly, ConfirmDestructive, Create   bool
	ConnectTimeout                         int // seconds
	SmartCompletion, MultiLine, AutoExpand bool
	Timing                                 bool
	Pager, OutputFormat, Theme, NullString string
	HistoryFile, Prompt                    string
	Account, Warehouse, Role               string // Snowflake (v2)
	RowLimit, MaxCellWidth                 int
}
```

`meta-commands` uses `Driver`, `User`, `Database` and `Password` exactly as spelled here.
- Profile names are TOML bare keys (letters, digits, `-`, `_`), so `prod-ssh` works without quotes.
- `connect_timeout` (seconds, positive integer; zero or negative is an error), `ssl_cert` and `ssl_key` are file-only: no flag and no environment variable. They were added for `SPEC-connection.md`.
- `create` (boolean, default false) is valid in a profile or `[main]`, has the `--create` flag and no env var. It is used only by the SQLite driver. Added for `SPEC-driver-sqlite.md`.
- `config` only parses the TLS and SSH keys and passes them through. The `connection` module validates combinations.
- pgcli, mycli and litecli config files are not valid TOML as they are and are not imported (out of scope).

## Environment variables and flags

| Setting | Env | Flag |
|---|---|---|
| config path | `DBCLI_CONFIG` | `--config` |
| profile | `DBCLI_PROFILE` | `--profile` or first positional |
| driver | `DBCLI_DRIVER` | `--driver` |
| host | `DBCLI_HOST` | `--host` / `-h` |
| port | `DBCLI_PORT` | `--port` / `-p` |
| user | `DBCLI_USER` | `--user` / `-u` |
| password | `DBCLI_PASSWORD` | `--password` (warns) |
| database | `DBCLI_DATABASE` | `--database` / `-d` |
| output format | `DBCLI_OUTPUT_FORMAT` | `--format` |
| read-only | `DBCLI_READ_ONLY` | `--read-only` |
| create a missing SQLite file | — | `--create` |
| list the profile names | — | `--list-profiles` |
| preview the themes | — | `--preview-themes` |

`--help` is the only help flag, so `-h` is free for host. `--version` prints `dbcli <version>` to stdout and exits 0, before any config or connection is read.

`--list-profiles` prints the names of the `[profile.<name>]` tables of the config file, sorted, one per line, to stdout, and exits 0 (added 2026-12-09). It follows `--version`: it is handled before the mode choice, so it never starts the REPL, never reads stdin and ignores `-c` and every connection flag. It finds the file as any run does (`--config`, `DBCLI_CONFIG`, the default path) and calls `Load` only: no `Resolve`, no connection, no password read or printed. Differences from a normal run: it never writes the first-launch template (a listing has no side effect), a missing default file gives an empty list and exit 0, a missing `--config` or `DBCLI_CONFIG` file is exit 2 naming the path, and the file's warnings go to stderr. Profile names are not secret, so they are the only thing it prints; it does not mark `default_profile`.

`--preview-themes` prints every value `theme` takes that names a distinct look (see `SPEC-tui.md`, "Theme preview"), added 2026-12-09. It is handled beside `--version`: no config file is read, nothing is connected to, and `-c` and stdin are ignored.

### Compatibility environment variables

Read as a **fallback only**, and only for the matching driver, so an ambient `PGHOST` never leaks into a MySQL connection or overrides an explicit profile. They apply once the driver is known (from a flag, `DBCLI_DRIVER`, the profile, or a URL scheme).

| Driver | Variable → setting |
|---|---|
| postgres | `PGHOST` → host, `PGPORT` → port, `PGUSER` → user, `PGPASSWORD` → password, `PGDATABASE` → database, `PGSSLMODE` → ssl_mode, `PGSSLROOTCERT` → ssl_ca, `PGSSLCERT` → ssl_cert, `PGSSLKEY` → ssl_key |
| mysql | `MYSQL_HOST` → host, `MYSQL_TCP_PORT` → port, `MYSQL_PWD` → password |

- An invalid value (e.g. `PGPORT=abc`) is an error naming the variable, never silently ignored. Its value is not printed if it is a password variable.
- dbcli itself does not read `~/.pgpass`, `~/.my.cnf` or other client config files. The PostgreSQL driver's library (pgx) does read `~/.pgpass`, `PGSERVICE`, `PGOPTIONS` and `PGTZ` on its own, and that is accepted (see `SPEC-driver-postgres.md`).
- The variable list above must be checked against the PostgreSQL and MySQL docs during the spike.

**Positional argument:** (`skill` as the first argument is the subcommand `dbcli skill ...` of `SPEC-skill.md`, handled before any config is read; a profile named `skill` is selected with `--profile skill`.) A name matching `[profile.<name>]` selects that profile; a value containing `://` is parsed as a URL (`postgres://user:pa%40ss@host:5432/db`) into the same fields, with the scheme choosing the driver. Query parameters `sslmode`, `sslrootcert`, `sslcert` and `sslkey` (libpq names, for every scheme) fill `ssl_mode`, `ssl_ca`, `ssl_cert` and `ssl_key`, and `warehouse` and `role` (v2) fill those keys; any other parameter, or one given twice, is an error that names the parameter and never echoes the URL. An argument that is `:memory:` or ends in `.db`, `.db3`, `.sqlite` or `.sqlite3` (case-insensitive) selects driver `sqlite` with that path as the database, unless a profile has that name (a profile wins). Also accepted: `sqlite:relative.db` and `sqlite:///absolute/path.db`; `sqlite://name` (a host) is an error. `Resolve` stays free of `os` calls, so there is no "does the file exist" check; a file without those extensions uses `--driver sqlite --database <path>`. Anything else is an error that lists the known profiles. A profile's `url` key accepts the same forms (see "The url key" below).

## The url key

`url` in a profile (or `[main]`) is a shorter way to write the connection: the same text the command-line argument takes (`postgres://u:pw@h:5432/db?sslmode=require`, `mysql://...`, `sqlite:rel.db`, `sqlite:///abs.db`, `:memory:`, or a file name ending in `.db`, `.db3`, `.sqlite`, `.sqlite3`), parsed by the same code, so a profile can be one line. Added 2026-12-09.

- `Load` and `Resolve` replace `url` by the keys it stands for (`driver`, `user`, `password`, `host`, `port`, `database`, `ssl_mode`, `ssl_ca`, `ssl_cert`, `ssl_key`) before the layers are merged. A key set in the same table wins over the same part of the url, so a password can stay out of it (`url` plus `password = ...`). Other keys (`read_only`, `ssh_host`, ...) are not part of a url and apply as usual. The layer order is unchanged: flags and the command-line argument still win over the profile.
- A `url` that is not a connection URL or has an unknown scheme or parameter is a `Load` error: `config file <path>: [profile.<name>] url: <reason>`. The url text is never in the message (it may hold a password).
- A password inside the `url` counts as a password for the loose-permissions warning below.

## Passwords

- Sources in order: flag, `DBCLI_PASSWORD`, profile, `[main]`, then `PGPASSWORD` / `MYSQL_PWD` for the matching driver. If none, `Settings.Password` is empty and the `connection` module decides whether to prompt.
- `--password` works but prints a one-line warning to stderr that flags can leak through shell history and the process list.
- `Settings` implements `fmt.Formatter`/`String()` so the password prints as `***`. Error messages never include it.
- On Unix, if the file contains a `password` key and its mode has any group/other bits (`mode & 0077 != 0`), print a warning naming the file and suggesting `chmod 600`. The check is skipped on Windows.

## Behavior and errors

- Missing **default** config file: use defaults, no error. On that launch `WriteDefault` writes the documented template (`internal/config/default.toml`: every key commented out at its default, with example profiles) to the default path, 0600 in a 0700 directory, never over an existing file, and prints `dbcli: wrote a default config file to <path>` to stderr. A write failure is ignored. A `--config`/`DBCLI_CONFIG` path is never created. A test checks that the template, with every `[main]` key uncommented, resolves to the built-in defaults and names every key (added 2026-12-09). Missing file given via `--config`/`DBCLI_CONFIG`: error naming the path.
- Invalid value (wrong type, unknown `output_format`, non-numeric port): error naming the key, section and file path. TOML syntax errors are reported with the parser's line and column.
- Unknown key: warning, not an error, so a newer config file still works with an older binary.
- Unknown profile: error listing the known profiles.
- `config` exposes read and write of a named table (for `[named_queries]`):
  ```go
  func ReadTable(path, table string) (map[string]string, error)
  func WriteTable(path, table string, m map[string]string) (backedUp bool, err error)
  ```
  - `ReadTable`: a missing default file reads as empty; a non-string value is an error naming the file, table and key.
  - `WriteTable` creates a missing default file and its directory (0600 / 0700) and makes no `.bak` then. A missing `--config` path is an error and is never created. A file without owner write permission is refused (`config file <path> is read-only`) and left as it is, even when its directory is writable.
  - Only the written table's text is replaced (or appended), so comments and key order elsewhere survive; comment and blank lines just above the next header stay with it. If that splice would not decode to the same values (a dotted or quoted table name), the whole file is re-encoded, and TOML encoders do not keep comments or key order (amended 2026-12-09, for the documented default file).
  - The `.bak` (`config.toml.bak`) is made on the first write of each process and overwrites an older `.bak`. `backedUp` is true only when this call made it; the caller prints the one-line notice (as `Notice`, `SPEC-repl.md`).
  - Values in other tables are unchanged after a write, and so are comments outside the written table, except in the re-encode case.

## Commands

```
Test:   go test ./internal/config/...
Vet:    go vet ./internal/config/...
Format: gofmt -l internal/config
```

## Project Structure

```
internal/config/config.go       → Load, Settings, Resolve
internal/config/config_test.go  → unit tests
internal/config/testdata/       → sample .toml files (valid, invalid, unknown keys)
cmd/dbcli/main.go               → defines flags and passes them in
```

## Code Style

`Resolve` takes its inputs as arguments so tests never touch the real environment:

```go
func Resolve(file *File, flags Flags, getenv func(string) string) (Settings, error)
```

Only `main` calls `os.Getenv` and `os.Args`; `config` never does.

## Testing Strategy

- Table-driven precedence matrix: for each of driver, host, port, user, database and output_format, every pair of adjacent layers (flag over env, env over profile, profile over `[main]`, `[main]` over default).
- `read_only` is one-way, so it is tested separately: `--read-only=false` and `DBCLI_READ_ONLY=false` over a profile `read_only = true` still give `true`, and a profile `read_only = false` over `[main]` `read_only = true` gives `true`.
- Fixture files under `testdata/` for valid, wrong-type, TOML-syntax-error, unknown-key and password-with-loose-permissions cases (permission test skipped on Windows).
- Compatibility variables: `PGHOST` fills a postgres host that no other layer set; is ignored for mysql; never overrides a profile host; `PGPORT=abc` errors naming the variable; `PGPASSWORD` never appears in output or errors.
- URL parsing: percent-encoded passwords, missing port, unknown scheme.
- `url` key: a profile url resolves like the argument; keys beside it win; a flag wins over it; a bad url is a `Load` error naming the table and not the text; a password in the url triggers the permissions warning.
- Redaction test: `fmt.Sprintf("%v %+v %s", s, s, s)` and every returned error never contain the password.
- Table read and write: `ReadTable` on a missing default file is empty, a non-string value errors naming file, table and key; `WriteTable` on a missing default file creates it (0600, directory 0700) with no `.bak` and `backedUp == false`; on a missing `--config` path it errors and creates nothing; the first write of a process makes the `.bak` (`backedUp == true`, an older `.bak` overwritten), the second does not; other tables' values are unchanged when re-read.
- Target: at least 90% statement coverage for this package.

## Boundaries

- **Always:** keep `Resolve` free of `os` calls; error messages name the key, table and file; redact passwords.
- **Ask first:** adding any dependency besides BurntSushi/toml; new keys outside the table; new compatibility variables; changing a key name already shipped; changing the comment-loss behavior of writes.
- **Never:** write to the user's config file except through the explicit table-write call; log a password; fail on an unknown key.

## Success Criteria

1. The precedence matrix test passes for all seven settings.
2. A missing default file yields defaults with no error; a missing explicit path yields an error naming it.
3. Each invalid value in `testdata/` (wrong type, bad syntax) produces an error naming key or line, and the file.
4. Unknown keys produce warnings and a successful load.
5. No `Settings` formatting and no error string contains the password.
6. The loose-permission warning appears on Unix and is absent on Windows.
7. `postgres://u:p%40ss@h:5433/d` resolves to driver `postgres`, user `u`, password `p@ss`, host `h`, port `5433`, database `d`.
8. The default config path is correct on Linux, macOS and Windows CI runners.
9. The first `WriteTable` of a process on an existing file creates `config.toml.bak` first (`backedUp` true), and the values in other tables are unchanged when the file is re-read.
10. With driver `postgres` and no host in flags, `DBCLI_*` or the profile, `PGHOST` sets the host. The same variable is ignored for driver `mysql`, and never overrides a profile's host.

## Decisions

- TOML library: BurntSushi/toml (spike still to confirm).
- Named-query writes: accept comment loss, write `config.toml.bak` first. Named queries stay in the one config file.
- Windows config path: `%AppData%\dbcli\config.toml`.
- psql/mysql compatibility env vars are supported as a fallback (ranking: below the profile and `[main]`).
- Keys `ssl_cert`, `ssl_key` and `connect_timeout` added at the request of `SPEC-connection.md`.
- Keys `null_string` and `auto_expand` added at the request of `SPEC-output.md`.
- Key `theme` added, and `pager` gains the value `viewer` and `output_format` the value `fancy_grid` (default), at the request of `SPEC-tui.md`. `theme` is stored as a string here; `tui` validates it at startup, so an unknown style name is an error naming the value. The syntax style names come from `github.com/alecthomas/chroma/v2` (approved, see `SPEC-tui.md`).
- Key `create`, `--create`, and the positional `.db` / `sqlite:` rules added at the request of `SPEC-driver-sqlite.md`.
- Key `confirm_destructive` (`[main]` only, default `true`) is added as `Settings.ConfirmDestructive`, at the request of `SPEC-safety.md`. No profile override, environment variable or flag in v1.
- `read_only` is one-way across layers: any `true` wins, at the request of `SPEC-safety.md`. This replaces the plain precedence for this one key.

- Key `prompt` and the `Settings` field list added for `SPEC-repl.md` and `SPEC-meta-commands.md`. `ReadTable` and `WriteTable` signatures added for `SPEC-saved-queries.md`. `row_limit` is interactive only (`SPEC-non-interactive.md`).
- Amended for v2 (2026-12-10): keys `account`, `warehouse` and `role` (strings, profile or `[main]`, no flag or env var; `Settings.Account`, `Warehouse`, `Role`) for `SPEC-driver-snowflake.md`; URL parameters `warehouse` and `role`. URL schemes and driver names for the v2 drivers: `cockroachdb`/`cockroach`/`crdb`, `yugabytedb`/`yugabyte`, `redshift`, `tidb` (`SPEC-driver-wire.md`), `mssql`/`sqlserver`, `clickhouse`, `cassandra`, `bigquery`, `snowflake`, `vertica`. The template's driver comment lists them and has commented `[profile.warehouse]` (Snowflake) and `[profile.bq]` (BigQuery: `host` is the project, `database` the dataset) examples.

## Open Questions

- Spike results (T6, 2026-12-09): BurntSushi/toml v1.6.0 is the latest tag; its `go.mod` says `go 1.18`; the README claims TOML v1.1.0 compatibility (a superset of 1.0); maintained (v1.6.0 is recent). Type errors name the line and the full key (`line 2 (last key "main.timing"): incompatible types`), syntax errors the line. Encoder (T9): keys sorted, comments dropped, a `[profile]` parent header is written before `[profile.<name>]`, indentation off (`Indent = ""`); integers, booleans and escaped strings round-trip.
- Compatibility variables verified (T8, docs agent, 2026-12-09): all ten exist as listed (libpq `libpq-envars.html`; MySQL 8.0 `environment-variables.html`). `MYSQL_PWD` is deprecated since MySQL 8.0 but still read. MySQL has no user or database variable (only `USER` on Windows), so none are read. libpq's `PGSSLCERT` and `PGSSLKEY` were added on 2026-12-09 (user's answer), with the URL's ssl query parameters.
