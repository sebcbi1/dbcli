// Command dbcli is a terminal client for PostgreSQL, MySQL/MariaDB and SQLite.
package main

import "os"

func main() { os.Exit(run(os.Args[1:])) }
