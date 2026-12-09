# SQL that differs between databases

dbcli sends your SQL to the server as it is, so each database's own dialect applies. Find the database first: the `driver` of the profile, or the scheme of the URL (`postgres://`, `mysql://`, a `.db` file).

Examples marked `sh run` are run against a SQLite file `shop.db` with an `orders` table. Blocks marked `sql postgres` and `sql mysql` are one statement each, tested against PostgreSQL and against MySQL and MariaDB. Pass them with `-c`.

## At a glance

| | PostgreSQL | MySQL / MariaDB | SQLite |
|---|---|---|---|
| quote an identifier | `"name"` | `` `name` `` | `"name"` |
| a string | `'text'` | `'text'` | `'text'` |
| join strings | `a \|\| b` | `concat(a, b)` | `a \|\| b` |
| first N rows | `LIMIT n OFFSET m` | `LIMIT n OFFSET m` or `LIMIT m, n` | `LIMIT n OFFSET m` |
| current database | `current_database()` | `database()` | `\l`, or `pragma_database_list` |
| list tables | `\dt` or `information_schema.tables` | `\dt`, `show tables` or `information_schema.tables` | `\dt` or `sqlite_master` |
| describe a table | `\d name` or `information_schema.columns` | `\d name`, `describe name` or `information_schema.columns` | `\d name` or `pragma_table_info('name')` |
| now | `now()` | `now()` | `datetime('now')` (UTC, text) |
| show the plan | `explain` | `explain` | `explain query plan` |

`\dt`, `\d` and `\l` work in a script on all three and are the easiest way to look around (`meta-commands.md`). Use the catalog queries below when you need to filter or join the answer.

## Quoting

- Double quotes mean an **identifier** in PostgreSQL and SQLite and a **string** in MySQL (unless the server runs in ANSI mode). Write strings with single quotes everywhere.
- A name with capitals or spaces must be quoted: PostgreSQL folds an unquoted `Orders` to `orders`, so `"Orders"` and `orders` are different tables.
- SQLite quietly turns a double-quoted word that is not a column into a string: `select "nope"` returns the text `nope` and no error. A typo in a column name can pass unnoticed, so quote identifiers only when you must.
- To put a single quote in a string, double it: `'it''s'`.

## PostgreSQL

```sql postgres
select current_database() as db, current_user as who
```

```sql postgres
select table_schema as schema, table_name as name from information_schema.tables where table_schema not in ('pg_catalog', 'information_schema') order by 1, 2
```

```sql postgres
select column_name as name, data_type as type, is_nullable as nullable from information_schema.columns where table_schema = 'public' and table_name = 'orders' order by ordinal_position
```

```sql postgres
select now() - interval '7 days' as week_ago, date_trunc('month', now()) as month_start, current_date as today
```

```sql postgres
explain select table_name from information_schema.tables where table_schema = 'public'
```

```sql postgres
select pg_size_pretty(pg_database_size(current_database())) as size
```

- A table lives in a schema (`public` by default). `schema.table` names it exactly.
- `explain` only plans. **`explain analyze` runs the statement**, including an `UPDATE` or `DELETE`: use it only on a `select`.
- Text types sort by the database collation; add `order by` when the order matters.

## MySQL and MariaDB

```sql mysql
select database() as db, current_user() as who
```

```sql mysql
select table_schema as db, table_name as name from information_schema.tables where table_schema = database() order by 1, 2
```

```sql mysql
select column_name as name, data_type as type, is_nullable as nullable from information_schema.columns where table_schema = database() and table_name = 'orders' order by ordinal_position
```

```sql mysql
select now() - interval 7 day as week_ago, date_format(now(), '%Y-%m') as month, curdate() as today
```

```sql mysql
explain select table_name from information_schema.tables where table_schema = database()
```

```sql mysql
show tables
```

- **MySQL 8 returns `information_schema` column names in capitals** (`TABLE_NAME`), MariaDB in lower case. Always give the columns an alias (`as name`) so the JSON keys are the same on both.
- `||` is a logical OR unless the server is in ANSI mode: use `concat()`.
- `USE otherdb` changes the database for the rest of that one call. Each `dbcli` call is its own session; to start in another database, use `--database`.
- A database is a schema: `table_schema = database()` limits to the current one.

## SQLite

```sh run
dbcli shop.db --read-only --format json -c '\dt'
dbcli shop.db --read-only --format json -c "select name, type from sqlite_master where type in ('table', 'view') and name not like 'sqlite_%' order by name"
dbcli shop.db --read-only --format json -c "select name, type, pk from pragma_table_info('orders')"
dbcli shop.db --read-only --format json -c 'pragma table_info(orders)'
dbcli shop.db --read-only --format json -c 'select * from pragma_database_list'
dbcli shop.db --read-only --format json -c 'explain query plan select * from orders where id = 1'
dbcli shop.db --read-only --format json -c "select date('now') as today, datetime('now', '-7 days') as week_ago, strftime('%Y-%m', 'now') as month"
```

- SQLite has no date type. A date is text (`'2026-01-03'`), a number or a Unix time, and the date functions read the text form `YYYY-MM-DD HH:MM:SS`. Compare dates as text in that form.
- A column's declared type is only a hint: `total numeric` can hold text. `typeof(total)` shows what is stored.
- `pragma table_info(t)` and `pragma_table_info('t')` give the columns; the second form can be filtered and joined like a table.
- A file given to dbcli must already exist, or add `--create`. A missing file with no `--create` is exit 3.

## Row counts and limits

- `LIMIT n` is the same everywhere. Without it a script returns every row, so a `select *` on a large table prints everything; add `LIMIT` and `ORDER BY`.
- `select count(*) as n from t` is the cheap way to size a table before reading it.
