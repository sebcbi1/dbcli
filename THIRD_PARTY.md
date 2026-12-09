# Third-party modules

Modules compiled into `dbcli`, from `go list -deps ./...` (test-only modules excluded). All are used unmodified. Each release archive holds `THIRD_PARTY_LICENSES.txt`, the full license text of every module below, collected from the module cache at build time.

| Module | Version | License |
|---|---|---|
| charm.land/bubbles/v2 | v2.2.2 | MIT |
| charm.land/bubbletea/v2 | v2.2.0 | MIT |
| charm.land/lipgloss/v2 | v2.1.1 | MIT |
| filippo.io/edwards25519 | v1.2.0 | BSD-3-Clause |
| github.com/alecthomas/chroma/v2 | v2.27.0 | MIT |
| github.com/atotto/clipboard | v0.1.4 | BSD-3-Clause |
| github.com/BurntSushi/toml | v1.6.0 | MIT |
| github.com/charmbracelet/colorprofile | v0.4.3 | MIT |
| github.com/charmbracelet/ultraviolet | v0.0.0-20261008173134-6b8d4baf91b4 | MIT |
| github.com/charmbracelet/x/ansi | v0.12.0 | MIT |
| github.com/charmbracelet/x/termios | v0.1.1 | MIT |
| github.com/charmbracelet/x/term | v0.2.2 | MIT |
| github.com/charmbracelet/x/windows | v0.2.2 | MIT |
| github.com/clipperhouse/displaywidth | v0.11.0 | MIT |
| github.com/clipperhouse/uax29/v2 | v2.7.0 | MIT |
| github.com/dlclark/regexp2/v2 | v2.2.1 | MIT |
| github.com/dustin/go-humanize | v1.1.0 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/go-sql-driver/mysql | v1.11.0 | **MPL-2.0**: file-level copyleft. Used unmodified, which MPL-2.0 permits in a differently licensed work; if its files are ever changed, those files must stay MPL-2.0 and their source must be offered. |
| github.com/jackc/pgpassfile | v1.0.0 | MIT |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT |
| github.com/lucasb-eyer/go-colorful | v1.4.1 | MIT |
| github.com/mattn/go-runewidth | v0.0.31 | MIT |
| github.com/muesli/cancelreader | v0.2.2 | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| github.com/rivo/uniseg | v0.4.8-0.20261110175422-3a370411ca06 | MIT |
| github.com/xo/terminfo | v1.0.0 | MIT |
| golang.org/x/crypto | v0.60.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.50.0 | BSD-3-Clause |
| golang.org/x/text | v0.44.0 | BSD-3-Clause |
| modernc.org/libc | v1.80.1 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause |

Regenerate the list when `go.mod` changes:

```
go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}' ./... | sort -u
```
