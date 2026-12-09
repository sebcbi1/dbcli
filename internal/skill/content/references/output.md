# dbcli output

Choose the format with `--format` (or `DBCLI_OUTPUT_FORMAT`, or `output_format` in the config). From an agent, use `json`: it is the only format whose NULLs, numbers and strings cannot be confused.

The examples below run against a small `orders` table:

| id | customer | total | shipped_at |
|---|---|---|---|
| 1 | Ana | 19.90 | 2026-01-03 |
| 2 | Ben | NULL | NULL |
| 3 | Ana | 5 | 2026-01-04 |

## The five formats

| Format | For | Footer | Buffers all rows |
|---|---|---|---|
| `json` | programs and agents | none | no |
| `csv` | files and spreadsheets | none | no |
| `table` | reading in a terminal, psql style | `(N rows)` | yes |
| `fancy_grid` | reading in a terminal, box drawing (the default) | `(N rows)` | yes |
| `vertical` | one record per block, for wide rows | none | yes |

`table`, `fancy_grid` and `vertical` are for people. Do not parse them.

## json

An array of objects, one object per line, keys in column order. An empty result is `[]`.

```sh run out
dbcli shop.db --read-only --format json -c 'select id, customer, total, shipped_at from orders order by id'
```

```text
[
{"id":1,"customer":"Ana","total":19.9,"shipped_at":"2026-01-03"},
{"id":2,"customer":"Ben","total":null,"shipped_at":null},
{"id":3,"customer":"Ana","total":5,"shipped_at":"2026-01-04"}
]
```

Rules:

- NULL is `null`. An empty string is `""`. The two are never mixed up.
- Duplicate column names get a suffix: `a`, `a_2`, `a_3`, so no value is lost.
- `JSON` and `JSONB` columns are embedded as JSON, not as an escaped string.
- `NUMERIC` and `DECIMAL` on PostgreSQL and MySQL are strings (`"19.90"`), so no digit is lost. SQLite gives a number.
- Binary values are the string `\x` followed by lowercase hex (in JSON text `"\\xff"`).
- Times are RFC 3339. Booleans are `true`/`false` where the server has a boolean type (PostgreSQL); SQLite has none and gives 0/1.
- DEL and the C1 control characters are always written as `\u00XX`, so any output is safe to print.
- No value is ever cut: `max_cell_width` does not apply.

**Several statements give several arrays**, one after another, each its own JSON document. A statement that returns no rows (`INSERT`, `CREATE`) prints nothing on stdout. To get one document, run one statement per call.

```sh run out
dbcli shop.db --read-only --format json -c 'select 1 as a, 2 as a; select 3 as n'
```

```text
[
{"a":1,"a_2":2}
]
[
{"n":3}
]
```

```sh run out
dbcli shop.db --read-only --format json -c 'select id from orders where id > 9'
```

```text
[]
```

## csv

A header row, then one row per line, `\n` line ends, standard quoting (`"a,b"`, `"say ""hi"""`, a value with a newline is quoted and spans lines).

```sh run out
dbcli shop.db --read-only --format csv -c 'select id, customer, total, shipped_at from orders order by id'
```

```text
id,customer,total,shipped_at
1,Ana,19.9,2026-01-03
2,Ben,,
3,Ana,5,2026-01-04
```

- **NULL and an empty string are both an empty field.** If the difference matters, use `json`.
- A value starting with `=`, `+`, `-` or `@` is written as it is. If the file is opened in a spreadsheet, that is a formula risk the user must handle.
- Nothing is cut and nothing is escaped, so the file holds the real value.

## table and fancy_grid

```sh run out
dbcli shop.db --read-only --format table -c 'select id, customer, total, shipped_at from orders order by id'
```

```text
+----+----------+--------+------------+
| id | customer |  total | shipped_at |
|----+----------+--------+------------|
|  1 | Ana      |   19.9 | 2026-01-03 |
|  2 | Ben      | <null> | <null>     |
|  3 | Ana      |      5 | 2026-01-04 |
+----+----------+--------+------------+
(3 rows)
```

- NULL is shown as `<null>` (config key `null_string`). A text value that is literally `<null>` looks the same: another reason to use `json`.
- Numbers are right-aligned, text left-aligned. A real boolean prints as `t` or `f`.
- A newline in a value is shown as `\n`, a tab as `\t`, other control characters and invalid UTF-8 as `\xNN`, so one row stays one line.
- **A text value longer than `max_cell_width` (default 128 columns) is cut and ends with `⋯`.** The full value is not in the output. Raise `max_cell_width`, or use `json` or `csv`, which never cut. Numbers and NULL are never cut.
- `fancy_grid` has the same content with box-drawing borders (`╒═╤╕`).

## vertical

One block per row, names padded to the longest. No footer. A statement can also ask for it by ending with `\G` instead of `;`.

```sh run out
dbcli shop.db --read-only -c 'select id, customer from orders where id = 1 \G'
```

```text
-[ RECORD 1 ]
id       | 1
customer | Ana
```

## Writing to a file

`--output <file>` (or `-o`) writes the results there instead of stdout: mode 0600, truncated, no styling, no pager. The file is only touched when the first statement succeeds, so a failing run leaves an older file as it was. stdout is then empty.

```sh run
dbcli shop.db --read-only --format csv -o orders.csv -c 'select * from orders'
```

## What goes where

| Output | Goes to |
|---|---|
| result rows and the `(N rows)` footer | stdout, or the `--output` file |
| `ERROR: ...` lines, warnings | stderr |
| status lines (`OK, 3 rows affected`) and timing | stderr, only with `--verbose` |

So `dbcli ... --format json -c '...' | jq` is safe: stdout holds data only. Read stderr and the exit code to know whether the run worked.
