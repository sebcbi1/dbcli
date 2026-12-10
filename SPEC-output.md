# Spec: output (module id `output`)

Part of `SPEC.md`. Depends on: `connection` (for `ValueHints`, see below). Used by: `non-interactive`, `repl` (through `execute`, see "Map change"), `meta-commands` (`RenderTable`, `EscapeText`) and `saved-queries` (`EscapeText`).

## Objective

Turn a `*sql.Rows` into text: table (psql style), fancy grid (box-drawing), CSV, JSON and vertical (`-[ RECORD n ]`), sent to stdout, a pager or a file. It has no SQL knowledge and no driver imports. It must be safe to point at a terminal (a hostile value cannot move the cursor or retitle the window), and a `SELECT *` on a 10-million-row table must not hang the session or eat all memory.

Success looks like: the same query renders identically on PostgreSQL, MySQL and SQLite, CSV and JSON can be piped into other tools without corruption, and hitting the row limit returns the prompt in under 2 seconds.

## Tech Stack

- Stdlib: `database/sql`, `encoding/csv`, `encoding/json`, `os/exec` (pager), `io`.
- Display width of CJK and emoji: `lipgloss.Width` from `charm.land/lipgloss/v2` (approved in `SPEC-tui.md`). `go-runewidth` is dropped, so there is one width function. Checked in a prototype: `宇宙` = 4 cells, `🙂` = 2.
- Pager and TTY detection use `golang.org/x/term`, already approved in `SPEC-connection.md`.

## Map change (needs your approval)

Writing this spec shows that two pieces of logic have no owner in the approved map. Both are used by more than one module, so they must not live in `repl` or `non-interactive`.

| Module id | Responsibility | Depends on |
|---|---|---|
| sqllex | Split a script into statements, classify a statement (read, write, DDL, destructive), tokens for completion and highlighting. No database access. | — |
| execute | Run one statement: Query vs Exec, safety check, `Conn.Interrupt` wiring, timing, row limit, calls `output.Render`. | connection, output, safety, sqllex |

Resulting dependencies: `safety` depends on `sqllex` (classification); `completion` and `highlighting` depend on `sqllex` (tokens); `non-interactive` and `repl` depend on `execute`. New build order: config → connection → drivers → output → sqllex → (schema, safety) → execute → (non-interactive, repl) → (completion, highlighting, meta-commands, saved-queries) → v2 drivers. The tokenizer approach (hand-written or a library) is decided in `SPEC-sqllex.md`.

## Required changes to approved specs

1. **`SPEC-connection.md`: optional `ValueHints` interface**, implemented by a driver next to `Driver`:

   ```go
   type ValueHints interface {
   	IsBinary(typeName string) bool  // render []byte as \x hex
   	IsFloat32(typeName string) bool // format with 32-bit precision
   }
   ```

   `typeName` is `sql.ColumnType.DatabaseTypeName()`. `output` looks the interface up on `Conn.Driver`; when a driver lacks it, a `[]byte` that is valid UTF-8 is text and anything else is hex, and floats use 64-bit formatting.
   - postgres: binary `BYTEA`, float32 `FLOAT4`.
   - mysql: binary `BLOB`, `TINYBLOB`, `MEDIUMBLOB`, `LONGBLOB`, `BINARY`, `VARBINARY`, `BIT`; float32 `FLOAT`. A `BIT` value is shown as mycli does, `b'1010'` without leading zeros (`b'0'` for zero), in every format.
   - sqlite: every `[]byte` is binary (a TEXT value arrives as `string`); no float32 types.
   Each driver spec gets one line and one test for this.
2. **`SPEC-config.md`: two `[main]` keys.** `null_string` (default `<null>`) and `auto_expand` (boolean, default false; switch to vertical when a table is wider than the terminal). Both are valid in profiles too. `output_format` accepts `fancy_grid` (default), `table`, `csv`, `json`, `vertical`; anything else is an error naming the valid values. `row_limit`, `pager` and `timing` already exist.

## Design

```go
type Format int // FormatFancyGrid, FormatTable, FormatCSV, FormatJSON, FormatVertical (prefixed: `Table` is the in-memory result type)

type Options struct {
	Format     Format
	Styles     Styles      // zero value = no colour; tui fills it from the theme
	NullText   string      // table, vertical; CSV always writes an empty field, JSON null
	RowLimit   int         // 0 = unlimited
	Width      int         // terminal columns; 0 = unknown
	AutoExpand bool
	Footer     bool        // "(N rows)"
	Terminal   bool        // destination is a TTY: escape control characters everywhere
	Hints      connection.ValueHints // may be nil
	Stop       func()      // called once when RowLimit is reached; execute passes the interrupt
}

type Info struct {
	Rows      int
	Truncated bool
}

func Render(w io.Writer, rows *sql.Rows, o Options) (Info, error)

// Table is an in-memory result. A cell is a string, an integer, a bool, nil (NULL) or any
// value fmt.Sprint can print. Columns have no database type name, so alignment follows the Go type.
type Table struct {
	Columns []string
	Rows    [][]any
}

// RenderTable renders t with the same formats, escaping, NULL text, styles and AutoExpand as
// Render. RowLimit and Stop are ignored: the data is already in memory.
func RenderTable(w io.Writer, t Table, o Options) (Info, error)

// EscapeText makes one string safe for a terminal: \n -> `\n`, tab -> `\t`, any other control
// character (C0, DEL, C1) and each invalid UTF-8 byte -> `\xNN`. The same rule as table cells.
// meta uses it for names outside a rendered table, saved for names and first lines, repl for
// completion Item.Text and Item.Detail in the popup (inserted text is not escaped).
func EscapeText(s string) string
func Open(dest, pager string, tty bool) (io.WriteCloser, error)
```

`Render` and `RenderTable` share one internal row source, so formatting is written once; the same data renders byte-identically through both in every format (a test).

### Row limit

Read at most `RowLimit` rows. If one more row exists, set `Truncated`, call `Stop` (so the server stops producing rows instead of dbcli draining them), close `rows` without reading further, and print `(limited to N rows; use \limit 0 or row_limit = 0 to remove)` to the footer, not into the data. `Stop` runs the same `Conn.Interrupt` path as Ctrl+C, so the session survives (`SPEC-connection.md`). If the interrupt fails, `Render` still returns `Truncated` plus the error from `rows.Close`.

### Table (psql style)

```
+----+-------+
| id | name  |
|----+-------|
|  1 | alice |
+----+-------+
(1 row)
```

- Header and cell padding as above (pgcli's default); `\x`-style vertical below.
- Column width is the display width (`lipgloss.Width`) of the widest cell or header.
- Numbers right-aligned: Go types `int*`, `uint*`, `float*`, and `NUMERIC`/`DECIMAL` by `DatabaseTypeName`. Everything else left-aligned. NULL uses `NullText`, left-aligned.
- Embedded newlines in a cell are shown as `\n`, tabs as `\t`, so one row stays one line. Other control characters (including ESC) are shown as `\xNN`, and invalid UTF-8 bytes as `\xNN`: this is `EscapeText`. This rule applies to table and vertical always, and to CSV only when `Terminal` is true (a file must hold the real value).
- With `AutoExpand` and a known `Width`, a table wider than `Width` is rendered as vertical.
- Table and vertical buffer all rows to measure widths. With `RowLimit == 0` that means all rows in memory. `// shortcut: table buffers every row when the limit is 0, add a streaming mode with fixed widths when someone needs it.`

### Fancy grid

Rendered by the same writer as table, with the border from `SPEC-tui.md` (amended in T30: not `lipgloss/table`, whose width and wrap rules would differ from table's): `│` columns, `╒═╤╕` top, `╞═╪╡` under the header, `╘═╧╛` bottom. Numbers right-aligned, other values left-aligned, NULL as `null_string`, the same escape rules as table. Natural width: no wrapping, and a text value is cut only by `max_cell_width` (below), so a wide result is handled by the viewer or the pager, not here. Like table, it buffers all rows (widths need them), so `row_limit` applies.

```go
// Styles are the lipgloss styles used on a terminal; the zero value prints no colour.
type Styles struct {
	Border, Header, Null, Number, String lipgloss.Style
}
```

### Cell width (`max_cell_width`)

`Options.MaxCellWidth` (config key `max_cell_width`, default 128, 0 = off) cuts a value in table, fancy_grid and vertical output when its display width, after escaping, is over the limit. The cut keeps `max - 1` columns and ends with `⋯` (U+22EF, midline horizontal ellipsis), measured with `ansi.Truncate`, so wide characters are not split. Numbers (and `NUMERIC`/`DECIMAL`) and NULL are never cut. CSV and JSON are data and never cut. The full value is not recoverable from the grid: raise the limit, set 0, or use `csv`/`json`. In the styled fancy grid the `⋯` takes the `Null` style, so it reads as a mark and not as data. It applies to batch output and `\o` files too, as `null_string` does.
// shortcut: it counts every non-numeric value, so a long JSON or bytea cell is cut like text; split by column type when someone needs the difference.

### Vertical

```
-[ RECORD 1 ]
id   | 1
name | alice
```

Names are padded to the longest column name; a multi-line value is shown escaped as in the table. `(N rows)` footer is not printed.

### CSV

`encoding/csv`, header row first, `\n` line endings, NULL as an empty field (an empty string is also an empty field; this is the usual lossy CSV convention and is documented in `--help`). Values that start with `=`, `+`, `-` or `@` are **not** altered (no spreadsheet-injection mangling: it would corrupt data); the doc says so. Streams row by row, no buffering.

### JSON

A streamed array of objects in column order, one object per line, `[` first and `]` last (an empty result is `[]`). Duplicate column names get a suffix `_2`, `_3`, so no value is lost. NULL is `null`. `JSON`/`JSONB` columns (by `DatabaseTypeName`) are embedded as raw JSON when `json.Valid`, otherwise as a string. `[]byte` follows the binary rule (hex string `"\\x…"`). In strings, DEL (0x7F) and C1 (U+0080..U+009F) are always written as `\u00XX` (valid JSON), on top of what `encoding/json` escapes, so any format is safe on a terminal. Numbers keep the driver's Go type; `NUMERIC`/`DECIMAL` arrive as strings or `[]byte` and are written as JSON strings, so no precision is lost. Time values use RFC 3339 with the driver's zone. Streams, no buffering.

### Other value formatting

- `time.Time`: by `DatabaseTypeName`: `DATE` → `2006-01-02`; `TIME` types → `15:04:05.999999`; everything else → `2006-01-02 15:04:05.999999-07` (offset omitted for a type without time zone: `DATETIME`, `TIMESTAMP` in mysql). The type-name list per driver is in its spec's type table.
- `[]byte` binary: `\x` plus lowercase hex, except MySQL `BIT`: `b'1010'`. `[]byte` text: the string.
- `float32` columns: `strconv.FormatFloat(v, 'g', -1, 32)`; others 64-bit. No locale, no thousands separators.
- `bool`: `t` / `f` in table, vertical and CSV (psql style); `true` / `false` in JSON.
- Anything else: `fmt.Sprint`.

### Destinations (`Open`)

- `dest == ""`: stdout, or the pager command when `pager` is a command. A pager command that is not in `PATH` falls back to stdout (decided 2026-12-09); `MissingPager(pager)` names the missing program so `cmd/dbcli` warns once at start, on a terminal: `dbcli: warning: pager "x" not found; results are printed without a pager`.
- Who decides: `repl` and `non-interactive` render into a buffer. On a terminal with `pager = "viewer"` (the default), a result that fits the terminal height is printed to scrollback and a longer one opens the viewer (`SPEC-tui.md`). `pager = "off"` prints everything to scrollback. `pager` set to a command goes through `Open`.
- Pager value: `pager` from the config: `viewer` (default on a terminal), `off`, or a command such as `less -SRXF`. The pager is run without a shell (the string is split on spaces; arguments with spaces are not supported: `// shortcut: no shell quoting, add shlex when a user needs it`).
- Output is buffered in memory only until the first 64 KiB or the end of the result: if it all fits, no pager is started. (`less -F` also exits for a short result, so this only avoids a process.)
- If the user quits the pager early (`q`), the write fails with `EPIPE` / "file already closed"; `Render` swallows that and returns the rows it counted. The pager is waited for in `Close`.
- `dest != ""` (from `\o file` or `--output file`): created with mode 0600, truncating; the pager is not used and `Terminal` is false. The file is created when the query returns its first row or an empty result, so a failed query leaves an existing file alone; an open error is returned at that point. Not set up here: appending (`>>`), and piping into a command (`\o |cmd`); both are `SPEC-meta-commands.md` decisions.

## Commands

```
go test ./internal/output/...
go test -race ./internal/output/...
```

## Project Structure

```
internal/output/render.go      Render, RenderTable, Table, EscapeText, Options, Info, value formatting
internal/output/table.go       table and vertical
internal/output/csvjson.go     csv and json
internal/output/open.go        Open, pager handling
internal/output/*_test.go      table-driven, golden files in testdata/
```

## Code Style

```go
func formatValue(v any, typ string, h connection.ValueHints) string {
	switch x := v.(type) {
	case nil:
		return ""
	case []byte:
		if isBinary(x, typ, h) {
			return fmt.Sprintf("\\x%x", x)
		}
		return string(x)
	}
	return fmt.Sprint(v)
}
```

No package-level state, no `os.Stdout` inside the formatters, every function takes an `io.Writer`.

## Testing Strategy

- **Unit, golden files** (`testdata/*.golden`), fed by a fake `*sql.Rows` from a tiny in-memory `database/sql/driver` implemented in the test (no real database, no cgo): every format with NULL, an empty result, a DEL and a C1 character in JSON (`\u007f`, `\u0085`), one row, wide Unicode, embedded newline and tab, ESC, invalid UTF-8, a very long value, duplicate column names.
- **`RenderTable` and `EscapeText`:** the same grid through `Render` (fake driver) and `RenderTable` is byte-identical for every format; `RowLimit` and `Stop` are ignored; `EscapeText` cases: `\n`, tab, ESC, DEL, C1, invalid UTF-8, plain Unicode untouched, and equal to the table-cell rule.
- **Row limit:** a fake driver that counts rows read: with limit 5 and a million rows available, at most 6 are read and `Stop` is called once.
- **Pager:** `Open` with the pager set to a small helper program built by the test (`go run` is too slow; the test builds it into `t.TempDir()`): early exit does not return an error; no pager is started for a result under 64 KiB; Windows is skipped when `less` is absent (the helper is used instead, so it still runs).
- **Hints:** a fake `ValueHints` and a nil one, covering the fallback.
- **Cross-driver check** (integration tag, uses the compose services from the driver specs): the same query on postgres, mysql and sqlite gives the same table output for `integer`, `text`, `numeric`, `bool`, `date`, `timestamp`, `bytea/blob` and NULL.
- Target: at least 85% statement coverage for this package, set by the user.
- Runs on Linux, macOS and Windows in the regular CI matrix.

## Boundaries

- Always: escape control characters on a terminal; treat `Stop` and closing `rows` as mandatory on every early return; return write errors except a closed pager.
- Ask first: new output formats (markdown, TSV, YAML, HTML are not v1), new dependencies.
- Never: print a password or the connection string; follow a CSV cell as a formula; write the data of a failed query into a file the user already had (see Destinations: the file is truncated only once the query has returned).

## Success Criteria

1. `table`, `csv`, `json` and `vertical` output matches the golden files for the cases listed above.
2. A value with ESC (`\x1b[31m`) shown on a terminal is printed as the text `\x1b[31m`; written to a file it is untouched.
3. With `row_limit = 100` on a 10-million-row table, the first 100 rows are printed and the prompt returns in under 2 s on PostgreSQL, MySQL and SQLite (integration test), and the session still works afterwards (`SELECT 1`).
4. CSV and JSON of a 1-million-row result use constant memory (a test checks that heap growth stays under 50 MB).
5. Quitting the pager early shows no error and leaves the session usable.
6. East Asian wide characters align in the table (a golden file).
7. JSON output for `NUMERIC(30,10)` keeps all digits; `JSONB` is embedded, not double-encoded.
8. `go vet`, `go test -race ./internal/output/...` pass on Linux, macOS, Windows.
9. `RenderTable` output equals `Render` output for the same data in every format; JSON output never holds a raw DEL or C1 character.

## Decisions

(Approved with the proposed defaults.)

- v1 formats are `fancy_grid` (default), `table`, `csv`, `json`, `vertical`.
- Amended after `SPEC-tui.md`: `fancy_grid` format; width via `lipgloss.Width` (`go-runewidth` dropped); pager default `viewer` on a terminal; `Options.Styles`.
- Config keys `null_string` and `auto_expand` are added; no flag or env var for them.
- `ValueHints` is optional so a v2 driver can omit it.
- CSV NULL and empty string are not distinguished.
- Amended for `SPEC-meta-commands.md` (applied): `Table` and `RenderTable` over one shared row source, so catalog lists use every format without a `*sql.Rows`. Amended for the escaper decision: `EscapeText` is exported (the table-cell rule), and JSON escapes DEL and C1 as `\u00XX` always.
- Amended for v2 (2026-12-10): `render` calls the driver's optional `connection.ValueConverter` on each scanned value before formatting (see `SPEC-connection.md`).

## Open Questions

- None. The format, pager, theme and dependency answers are recorded in `SPEC-tui.md`.
