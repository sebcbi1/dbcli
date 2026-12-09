# Spec: tui (module id `tui`)

Part of `SPEC.md`. Depends on: `config` (theme), `output` (grid rendering). Used by: `repl` (session program, results), `highlighting` (theme colours), and `cmd/dbcli` (connection prompts through `connection.Prompter`).

## Objective

Every interactive input and output in dbcli is drawn with Bubble Tea or its styling library: the REPL, the password and trust-on-first-use prompts, confirmations, and results on a terminal. On a terminal, results default to a box-drawn fancy grid. Long results open an interactive viewer. Colour comes from a named theme, so the same palettes that pgcli offers work here.

Output whose stdout is not a terminal stays plain: no escape sequences and no program, so scripts and redirects keep working.

Success looks like: a query result appears as a fancy grid with right-aligned numbers and aligned double-width characters; a long result opens a scrollable, horizontally scrollable viewer; a password is masked while typed; Ctrl+C during a query interrupts that query and leaves the session usable; piped output contains no escape byte.

## Tech Stack

- `charm.land/bubbletea/v2` v2.2.0 (MIT, `go 1.26.0`). Approved.
- `charm.land/bubbles/v2` v2.2.2: `viewport` (results viewer), `textinput` (prompts). Approved. The REPL does not use `textarea`: it has its own editor (`SPEC-repl.md`).
- `charm.land/lipgloss/v2` v2.1.1 (MIT, `go 1.26.0`): styles, the `table` package, and `lipgloss.Width` for display width. Approved.
- `github.com/alecthomas/chroma/v2` v2.27.0 (MIT, `go 1.25`): the named syntax styles. Approved. It brings `github.com/dlclark/regexp2/v2` v2.2.1 (MIT, `go 1.25`). Pinned in T28; `go.mod` stays `go 1.26.0`.
- The v1 `github.com/charmbracelet/*` paths are not used.
- `go-runewidth` is dropped: `lipgloss.Width` covers `table`, `fancy_grid` and the viewer.

### Verified (not in the repo)

Prototypes in the scratchpad (`tuiproto/main.go`, `themeprobe/main.go`), Go 1.27.4:

- `lipgloss/v2/table` with `StyleFunc` returning `.Align(lipgloss.Right)` right-aligns numeric columns inside their width.
- A custom `lipgloss.Border` gives `╒═╤═╕` top, `╞═╪═╡` header separator, `╘═╧═╛` bottom, so the fancy grid needs no preset.
- `lipgloss.Width("宇宙") == 4`, `lipgloss.Width("🙂") == 2`, and the table aligns the CJK cell.
- `viewport` with `SoftWrap = false` and `SetXOffset(5)` shows the content from column 5.
- `chroma/v2/styles.Names()` returns 74 names, including pgcli's pygments set (`native`, `monokai`, `friendly`, `vim`, `vs`, `xcode`, ...), `github`, `dracula`, `gruvbox`, `nord`, `solarized-dark`, `solarized-light`, `tokyonight-*`, `rose-pine*` and `catppuccin-latte`, `-frappe`, `-macchiato`, `-mocha`. `styles.Get("monokai")` returns a style with foreground colours.

### Rejected

- `bubbles/table`: no per-column alignment and no horizontal scroll. The approved output spec needs both.
- `evertras/bubble-table`: kept as a fallback only if the viewer fails in the spike.
- Bubble Tea and lipgloss ship no colour palettes. Bubbles only ships default styles for its own components. Chroma provides the palettes.

## Scope

- **Interactive (TTY):** all input goes through Bubble Tea (`textinput` for prompts, the REPL's own editor, `viewport`). Output on a TTY is styled by `lipgloss`.
- **Static output when stdout is a terminal** (`-c`, one-shot input, `\o` into the terminal): `lipgloss` rendering only, no program. A program is only needed for input or a live view.
- **Output whose stdout is not a terminal, and `\o file`:** plain text, byte-identical to the golden files. Never styled, never run through a program.
- Prompts and the viewer run only when stdin and stdout are both terminals. Otherwise `connection` gets a `nil` prompter, as its spec already says.

## Map

| Module id | Responsibility | Depends on |
|---|---|---|
| tui | Theme, prompt and confirm programs, results viewer, Ctrl+C routing | config, output |

`repl` depends on `execute, tui`; `highlighting` depends on `sqllex, tui`. `non-interactive` does not depend on `tui`. Build order is in `SPEC.md`.

## Amendments (applied to the approved specs)

1. **`SPEC-output.md`:** `fancy_grid` is a format (default); width is `lipgloss.Width`; the pager default is `viewer` on a terminal; `Options.Styles`. Applied.
2. **`SPEC-config.md`:** `theme` key (`auto`, `dark`, `light`, `none`, or a syntax style name); `pager` accepts `viewer`; `output_format` default `fancy_grid`. Applied.
3. **`SPEC-repl.md`:** the REPL uses its own editor, not `textarea`; `Confirm` is not used inside the REPL program; `ShowControls` added (below). Applied here.

## Theme (`internal/tui/theme.go`)

`theme` values:

| Value | Meaning |
|---|---|
| `auto` (default) | `dark` or `light`, from the terminal background (Bubble Tea's background query, spike 2). Unknown background means `dark`. |
| `dark` | chroma style `monokai` |
| `light` | chroma style `github` |
| `none` | no colour; bold and underline are kept |
| any of chroma's 74 names | that syntax style, e.g. `native` (pgcli's default), `dracula`, `catppuccin-mocha`, `solarized-light` |

- `NO_COLOR` set (read in `main` through `getenv`) behaves as `none`: no colour, bold and underline kept.
- The style's background is ignored: the table paints only foreground colours, so the user's terminal background stays.
- An unknown name is a startup error that names the value and the config file.

Roles, taken from the chroma style's token entries (foreground, bold and italic):

| Role | chroma token |
|---|---|
| Prompt, Keyword | `Keyword` |
| Header | `Keyword`, bold |
| String | `LiteralString` |
| Number | `LiteralNumber` |
| Null | `Comment`, italic |
| Border | `Punctuation` |
| Comment (highlighting) | `Comment` |
| Error | `GenericError` |

```go
type Theme struct {
	Prompt, Header, Border, Null, Number, String, Error lipgloss.Style
	Keyword, Comment lipgloss.Style // for highlighting
}
func NewTheme(mode string, isDark bool) (Theme, error) // "none" and NO_COLOR: no foreground or background colour, bold and underline kept
func (t Theme) Output() output.Styles                  // fills output.Styles
```

`none` returns styles with no colour whose only attributes are bold (header) and underline where a role has one, so every render path is the same code. The styles are not zero-value.

## Theme preview (`cmd/dbcli/preview.go`)

`dbcli --preview-themes` helps choose a `theme` value (added 2026-12-09). It lives in `cmd/dbcli`, not in `tui`, because `highlight` imports `tui`. It prints one section for `none` and then one for each name of `styles.Names()` in that order (`dark` is `monokai` and `light` is `github`, so they are not repeated). A section is:

1. the exact config line, `theme = "<name>"`;
2. a fixed sample query (keyword, identifier, string, number and comment), highlighted with `highlight.New(theme, sqllex.Postgres)`;
3. a fixed sample table (text, numbers, a NULL) drawn by `output.RenderTable` in the `fancy_grid` format with `theme.Output()`.

Rules:

- It reads no config and connects to nothing, so it runs the same everywhere; `-c` and stdin are ignored.
- **Colour is written even when stdout is not a terminal.** This is the one exemption from "piped output holds no escape byte": the output is only meaningful with colour, and `dbcli --preview-themes | less -R` is how a long list is read. Escapes are full-colour; the terminal or `less` downsamples.
- `NO_COLOR` set: every section is drawn with `none`, so no colour sequence is written (bold and underline stay). The headings still list every name.
- A name that `NewTheme` cannot resolve is skipped; a test asserts every name resolves.
- Exit 0.

## Prompts (`internal/tui/prompt.go`)

```go
// Prompter returns a func that runs one short program on the terminal. It has the
// connection.Prompter signature, so cmd/dbcli can pass it without tui importing connection.
func Prompter(t Theme) func(prompt string, secret bool) (string, error)
// Confirm asks a yes/no question. The default is no.
func Confirm(t Theme, question string) (bool, error)

// ShowControls maps s for display only: each C0 control other than \n and \t becomes
// U+2400+c, 0x7F becomes U+2421, each C1 control and each invalid UTF-8 byte becomes U+FFFD.
// One rune in, one column out, so cursor maths holds. Used by highlight and repl.
func ShowControls(s string) string
```

- One `textinput` program per prompt. `secret == true` sets `EchoMode = EchoPassword`. The value is returned and never printed, logged or kept after `Connect` returns.
- Enter submits; Esc or Ctrl+C returns `ErrCanceled`. `dbcli` exits without a connection attempt.
- `confirm_destructive` in non-interactive mode on a terminal uses `Confirm`. Only `y` is yes. Trust-on-first-use goes through `connection`'s `Prompter` (`tui.Prompter`): the user types `yes` and Enter, as with OpenSSH (decided 2026-12-09). `Confirm` is never used inside the REPL program: the REPL confirms inline (`SPEC-repl.md`), since a second program cannot run inside it.
- `ShowControls` is a pure function in `internal/tui/controls.go`. It never changes the text the user typed, only what is drawn; `\n` and `\t` pass through unchanged.

## Results on a terminal

With `pager = "viewer"` (default):

- The result is rendered to a string with `output`.
Routing, using the terminal size and the widest line (`lipgloss.Width`) of the rendered result:

1. If `auto_expand` is on and the result is wider than the terminal, render it as vertical instead (a table is the only layout that can be too wide; vertical is recomputed the same way).
2. If the result has more lines than the terminal height, or is still wider than the terminal, open the viewer.
3. Otherwise print it with `Program.Println` into scrollback above the REPL prompt.

The viewer opens over the result (alt screen). On quit the terminal returns to the prompt, and nothing is re-printed. `// shortcut: viewer output is not kept in scrollback after quit, print it on quit if someone asks`.

Other `pager` values:

- `"off"`: print the whole result to scrollback. `row_limit` still applies.
- A command such as `"less -SRXF"`: `output.Open` runs the command, as approved in `SPEC-output.md`.

Output whose stdout is not a terminal, and `\o file`, never use any of these.

## Results viewer (`internal/tui/viewer.go`)

```go
func View(rendered string) error
// UseViewer: pager "viewer" and more lines than h or a line wider than w (lipgloss.Width).
func UseViewer(pager, rendered string, w, h int) bool
```

(T31: `View` takes no theme: the grid is already styled, and the viewer draws nothing of its own.)

- A `viewport` over the rendered grid with `SoftWrap = false`. Up and down, `j`/`k`, `pgup`/`pgdn`, `space`/`b`, `g`/`G` scroll. Left and right, `h`/`l`, scroll horizontally. The mouse wheel scrolls too: vertical wheel down and up, horizontal wheel (or Shift + wheel) left and right. The viewer turns on cell-motion mouse mode for this (added 2026-12-09), so the terminal's own drag-to-select needs Shift held.
- The viewer draws the visible lines itself, from a cache of lines already cut to the current columns; the cache is reset when the horizontal offset or the width changes (added 2026-12-09). The viewport's own `View` cuts every visible line again on each key, and a cut measures a line from its start, so with wide rows a held Down queued keys and `q` waited seconds behind them.
- A fancy grid's header (the top border, the column names and the separator under them) stays on top while the rows scroll; only the rows move (added 2026-12-09). Other formats scroll whole.
- `q` or Esc quits. Bubble Tea restores the terminal, including after a panic.

## REPL session (specified in `SPEC-repl.md`)

- One inline `tea.Program` for the whole session. The prompt is the REPL's own editor (`SPEC-repl.md`), not `textarea` or `textinput`: it must colour tokens and draw a completion popup. `textinput` stays for prompts here.
- Results are written with `Program.Println`. It prints nothing while an alt screen is active, so the REPL never uses the alt screen.
- Queries run in a `tea.Cmd` goroutine, never in `Update`. The command returns a `resultMsg`.

## Ctrl+C routing

- While a query runs, Ctrl+C calls `Conn.Interrupt(ctx, cancel)` once. It does not quit, and the session stays usable.
- While idle, Ctrl+C clears the current input. Ctrl+D on an empty line exits.
- In raw mode Ctrl+C arrives as a key message, not SIGINT. The REPL never relies on SIGINT. The v2 message type is confirmed in spike 5.

## Layering

`tui` imports `output` (grid string, `output.Styles`) and `config` (theme). `output` never imports `tui`. The plain path in `output` imports `lipgloss.Width` and writes no escape sequences.

## Commands

```
go test ./internal/tui/... ./internal/output/...
go test ./internal/output/... -run Golden -update   # refresh golden files, reviewed by hand
CGO_ENABLED=0 go build -o bin/dbcli ./cmd/dbcli
```

## Project Structure

```
internal/tui/theme.go        Theme, mode resolution, chroma style roles
internal/tui/prompt.go       Prompter, Confirm
internal/tui/controls.go     ShowControls
internal/tui/viewer.go       results viewer
internal/tui/*_test.go       model tests (Update and View, no real terminal)
internal/output/table.go     fancy_grid: the table writer with the grid border (T30)
internal/output/testdata/    golden files for fancy_grid and plain formats
```

## Code Style

```go
func (m promptModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok {
		switch k.String() {
		case "enter":
			m.done = true
			return m, tea.Quit
		case "esc", "ctrl+c":
			m.canceled = true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}
```

No package-level state. Each program owns its model. Styles come from `Theme`, never from globals.

## Testing Strategy

- **Golden files** for `fancy_grid`, `table`, `csv`, `json`, `vertical`, with no colour: right-aligned numbers, a NULL cell, a double-width CJK cell, an embedded newline, a narrow terminal.
- **Non-terminal output:** run the built binary with `-c` and with stdin, format `fancy_grid` and `table`, stdout redirected to a file. The output must contain no byte `0x1b` and must equal the plain golden file. Also run with stdout on a forced TTY, to check the styled path renders.
- **Themes:** every name from `styles.Names()` resolves. An unknown name errors with the value. `monokai` gives the keyword role its chroma keyword colour. `none` and `NO_COLOR` give no colour sequences on a forced TTY profile, while bold and underline stay.
- **ShowControls:** `\x01` gives U+2401, `\x1b` U+241B, `\x7f` U+2421, U+0085 U+FFFD, a lone `\xff` byte U+FFFD, `\n`, `\t` and ordinary text (including CJK) unchanged; rune count equals the input's for valid UTF-8 without invalid bytes.
- **Prompts:** drive `Update` with key messages. Check that `EchoPassword` is set, that `View()` never contains the typed secret, that Enter returns the value, and that Esc returns `ErrCanceled`.
- **Viewer:** `Update` with `right` increases `XOffset`; `pgdn` moves the offset; `q` quits.
- **Results routing:** cases, each with a fixed terminal size:
  - a short narrow result is printed and the viewer does not open;
  - a result with more lines than the height opens the viewer;
  - a 5-row fancy grid wider than the terminal opens the viewer when `auto_expand` is off;
  - the same grid with `auto_expand` on prints as vertical;
  - a grid wider than the terminal that contains double-width text is measured by `lipgloss.Width`, not by bytes;
  - `pager = "off"` prints everything.
- **Ctrl+C routing:** with a fake `Conn.Interrupt`, Ctrl+C during a running query calls it once and does not quit; when idle, it clears the input.
- Target: at least 85% statement coverage for this package, set by the user.
- No `teatest` dependency. Tests drive the models directly.
- Runs on Linux, macOS and Windows. Real terminal behaviour is covered by the spikes and by manual checks recorded in the release notes.

## Boundaries

- **Always:** keep output whose stdout is not a terminal, and `\o file`, free of escape sequences and byte-identical to the plain golden files; never render a secret in a view or a log; restore the terminal on exit and on panic.
- **Ask first:** new dependencies; new config keys; the alt screen outside the viewer.
- **Never:** start a program when stdin or stdout is not a terminal; print a prompt to stdout when stdout is piped; use SIGINT to handle Ctrl+C in the REPL.

## Success Criteria

1. On a terminal, the default `output_format` is `fancy_grid`: box-drawing, right-aligned numbers and aligned double-width characters, matching the golden file.
2. `output_format = "table"` gives the psql table, unchanged from `SPEC-output.md`.
3. A result that fits the terminal is printed to scrollback without the viewer. A longer result opens the viewer, which scrolls with up/down, pgup/pgdn and left/right, and `q` restores the terminal.
4. The password prompt masks the typed value in `View()` and returns it on Enter. Esc or Ctrl+C returns `ErrCanceled` and nothing connects.
5. The trust-on-first-use prompt accepts a typed `yes`; anything else, including an empty line, is no.
6. During a running query, Ctrl+C interrupts the query once, the REPL keeps running, and `SELECT 1` works afterwards (integration test on PostgreSQL, MySQL and SQLite).
7. Output whose stdout is not a terminal, and `\o file` output, contain no `0x1b` byte and match the plain golden files byte for byte, for both `fancy_grid` and `table`.
8. `theme = "auto"`, `dark`, `light`, any chroma name and `none` all start. An unknown name is a config error naming the value. `none` and `NO_COLOR` produce no colour on a TTY but keep bold and underline.
9. `pager = "less -SRXF"` still runs the command; `pager = "off"` prints everything to scrollback.
10. `CGO_ENABLED=0` builds and cross-compiles for linux, darwin and windows.

## Spikes (block implementation)

1. **Windows conhost and Windows Terminal:** raw input, Ctrl+C as a key message, and `Println` in the inline renderer. Windows is in the CI matrix, so this blocks any `tui` code.
2. **Background colour query** for `theme = "auto"`: the message name in v2, and behaviour over SSH and in tmux. The fallback is `dark`.
3. **`Program.Println` with long content** and its order relative to the prompt.
4. **Two programs in sequence** (connect-time prompt, then the REPL) leave the terminal clean.
5. **Key message type** in bubbletea v2 for Ctrl+C and Esc (`tea.KeyPressMsg` expected; to confirm).

**Results (T5, Linux, bubbletea v2.2.0, Rex terminal `TERM=xterm-256color`, 80x24; macOS and Windows not run yet):**

- Spike 1: Linux only. Raw input works, Ctrl+C is a key message (no SIGINT), `Println` in the inline renderer prints above the view. **Windows conhost and Windows Terminal are still open** and need the user or a Windows machine.
- Spike 2: the message is `tea.BackgroundColorMsg` (`IsDark()`, `Color`), asked for with `tea.RequestBackgroundColor`. The Rex terminal never answers OSC 11 (a raw `printf '\e]11;?\e\\'` gets no reply either), so no message arrives at all: `auto` must not wait for it, and resolves to `dark` until a reply comes. tmux is not installed here and SSH was not tried.
- Spike 3: a long `Println` is wrapped by the terminal and stays above the prompt. **Any two `tea.Println` commands can print out of order**, even when they come from two separate `Update` calls (two key lines, one command each, came out reversed); commands run concurrently. `tea.Sequence` inside one command does not order output across commands. The REPL needs one ordered output path (for example a single queue drained by one command at a time), so results of consecutive queries cannot swap. The view itself is erased when the program quits, so the REPL prints the submitted line itself.
- Spike 4: two programs in sequence leave the terminal clean (`icanon echo isig opost onlcr` restored; a plain `fmt.Println` afterwards starts at column 0).
- Spike 5: `tea.KeyPressMsg`. `String()` gives `"ctrl+c"` (`Code` `'c'`, `Mod` `tea.ModCtrl`) and `"esc"` (`Code` 27); arrows are `"up"` and so on.

## Decisions

- Interactive grid: yes, as the viewer. Static grid: yes, as `fancy_grid`. Default format on a terminal: `fancy_grid`.
- Long results: the viewer by default (`pager = "viewer"`); `less` and `off` remain available.
- Static output when stdout is a terminal (`-c`): `lipgloss` only, no program.
- `none` theme: no colour, bold and underline kept; `NO_COLOR` behaves as `none` (this settles the earlier "zero-value styles" wording).
- Themes: `auto`, `dark`, `light`, `none` and chroma's named styles, with `monokai` and `github` as the dark and light defaults.
- Grid rendering uses `lipgloss/table`, not `bubbles/table`.
- Width uses `lipgloss.Width` everywhere; `go-runewidth` is dropped.
- Approved: the three Charm v2 libraries (`bubbletea`, `bubbles`, `lipgloss`), and dropping `go-runewidth`.
- Approved: `github.com/alecthomas/chroma/v2` (with `regexp2`). It supplies pgcli's style names and the Catppuccin set.
- `ShowControls` lives here because `highlight` and `repl` both depend on `tui` already. Display mapping only; the buffer is never rewritten.
- Ctrl+C in the REPL interrupts a running query and never uses SIGINT.
- Default `output_format` is `fancy_grid` for non-terminal output too, as well as on a terminal. Its border characters are Unicode. `output_format = "table"` restores the old output.

## Open Questions

- The spikes must pass before `tui` code is written.
- Interpretations confirmed by the user: viewer by default with `less` and `off` available; `fancy_grid` as the default for non-terminal output too (its Unicode borders then appear in pipes; `output_format = "table"` restores the old output).
