# Third-party modules

Modules compiled into `dbcli`, from `go list -deps ./...` (test-only modules excluded). All are used unmodified. Each module's license text ships in its source; read it in the Go module cache or on pkg.go.dev.

| Module | Version | License |
|---|---|---|
| github.com/go-sql-driver/mysql | v1.11.0 | **MPL-2.0**: file-level copyleft. Used unmodified, which MPL-2.0 permits in a differently licensed work; if its files are ever changed, those files must stay MPL-2.0 and their source must be offered. |
| github.com/BurntSushi/toml | v1.6.0 | MIT |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/jackc/pgpassfile | v1.0.0 | MIT |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT |
| github.com/dustin/go-humanize | v1.1.0 | MIT |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause |
| modernc.org/libc | v1.80.1 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| filippo.io/edwards25519 | v1.2.0 | BSD-3-Clause |
| golang.org/x/crypto | v0.60.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause |
| golang.org/x/text | v0.44.0 | BSD-3-Clause |

Regenerate the list when `go.mod` changes:

```
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./... | sort -u
```
