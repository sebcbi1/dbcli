# When dbcli fails

Read the exit code first (the table in `SKILL.md`), then stderr. Error lines start with `ERROR:` (a statement or script problem, exit 1) or `dbcli:` (a start-up, config or connection problem, exit 2 or 3). A statement error also names the place: `ERROR: statement 2, line 1: ...`.

## Messages and what to do

| Message (stderr) | Exit | What it means and what to do |
|---|---|---|
| `no database driver` | 2 | Nothing says which database. Give a profile, a URL, a SQLite file or `--driver`. |
| `unknown profile "nope"` | 2 | The name is not in the config file. The message lists the known profiles; choose one, or ask the user. |
| `--format "nope": must be one of` | 2 | A bad format name. Use `fancy_grid`, `table`, `csv`, `json` or `vertical`. |
| `does not exist (use --create to create it)` | 3 | The SQLite file is not there. Check the path. Add `--create` only if the user wants a new empty database. |
| `failed to connect` | 3 | The server did not answer, or refused the login. Check the host, the port and the user; a wrong or missing password shows here too, as the server's own text. Do not retry in a loop; ask the user. |
| `read-only mode is on` | 1 | A write was refused. Nothing ran. This is `--read-only`, or `read_only` in the config or a profile, and `--yes` does not lift it. Tell the user; do not change their config to get around it. |
| `not confirmed` | 1 | A destructive statement (`DROP`, `TRUNCATE`, `DELETE` or `UPDATE` without `WHERE`) needs a yes and a script cannot ask. Nothing ran. Add a `WHERE`, or if the user has approved this exact statement, run it again with `--yes`. |
| `unterminated string, comment or block` | 1 | A quote or a `/*` comment is not closed, so the script was not split or run. Look at the quoting; in a shell, a single quote inside a single-quoted `-c` ends it early. |
| `is not available in batch mode` | 1 | A `\` command that only works interactively (`\x`, `\timing`, `\o`, `\c`, `\limit`, `\format`, `\refresh`, `\n`, `\ns`, `\ns!`, `\nd`). Use the flag in `meta-commands.md`. |
| `unknown command \zzz` | 1 | Not a dbcli command. Write SQL instead. |
| `no such table` | 1 | The server's own error for a missing table (the wording differs per database: `relation "x" does not exist` on PostgreSQL, `Table 'db.x' doesn't exist` on MySQL). Look with `\dt`. |
| `wrote a default config file to` | 0 | Harmless. The first run on a machine writes a commented config template and says so once on stderr. It is not a failure and the run goes on. |

## Things that look like another error

- **A typo in a statement under `--read-only`** is reported as `read-only mode is on: SELEC`: dbcli cannot tell an unknown word from a write, so it refuses it. Fix the spelling.
- **A script stops at the first error.** The statements before it already ran and stay applied; the ones after did not run. The `statement N` in the message says which one failed.
- **Empty stdout and exit 0** is a statement that returns no rows, like `INSERT` or `CREATE`, or a `select` with no match when the format is `csv` (it still prints the header; `json` prints `[]`).
- **`interactive mode needs a terminal; use -c or pipe a script`** (exit 2) means no `-c` was given and stdin is a terminal with stdout redirected. Pass `-c`.

## Lost connection

If the connection drops in the middle of a run, the statement fails with `connection lost (session state such as SET, USE, transactions and temp tables is gone)` and exit 3. A `begin` that was open is gone and nothing was committed. Check what was applied with a read-only call before you run anything again.

## When a message is not here

Do not guess. Show the user the exact stderr line and the exit code. Never repeat a failing write to see if it works the second time.
