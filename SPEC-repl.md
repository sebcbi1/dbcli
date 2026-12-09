# Spec: repl (module id `repl`)

Part of `SPEC.md`. Depends on: `execute`, `tui` (theme, viewer), `sqllex` (`NewSplitter`, `Complete`, `Env`), and, for types only, `config` (`Settings`), `output` (`Options`, and `EscapeText` for the popup) and `safety` (`Confirmer`). Used by: `cmd/dbcli`. `completion`, `highlighting`, `meta-commands` and `saved-queries` plug into it through the three interfaces below, which this spec owns. Package: `internal/repl`.

## Objective

The interactive session: a prompt with multi-line editing, persistent history, key bindings, a completion popup, highlighted input, and results shown through the `tui` routing. It owns the session state (transaction marker, output options, `\o` target) and decides how a lost connection, a Ctrl+C and a reconnect behave.

Success looks like: `dbcli prod` opens a prompt `me@db:app> `; a pasted three-line query runs once; Up recalls it after a restart; Ctrl+C during `select pg_sleep(60)` returns the prompt in under 2 seconds with `SET` values intact; `DELETE FROM t` asks `y/N` on the prompt line and sends nothing on Enter.

## Scope

In: the editor, the prompt, history, key bindings, submitting input (splitting, safety through `execute`, meta lines), presenting results, the transaction marker, schema `Kick`, Ctrl+C, in-session confirmation, reconnect (`\c`), startup banner, exit.

Out: what a backslash command does (`meta-commands`, `saved-queries`), what a completion is (`completion`), colours inside the input (`highlighting`), the viewer and theme (`tui`), batch execution (`non-interactive`), vi key bindings, and a pty-driven test dependency (see Decisions).

## Tech Stack

- `charm.land/bubbletea/v2` and `charm.land/lipgloss/v2` (approved, `SPEC-tui.md`). One inline `tea.Program` for the session, never the alt screen.
- **No `textarea` or `textinput` for the prompt.** The editor is this package's own model (about 400 lines): the `bubbles` `textarea` cannot colour tokens, and a completion popup needs custom drawing. `textinput` stays in `tui` for password and confirm prompts. This amends `SPEC-tui.md`'s REPL section (see Decisions).
- No new dependency. Display width is `lipgloss.Width`.

## Design

### Hooks (consumer-defined)

```go
package repl

// Runner is what execute.Runner provides.
type Runner interface {
	Run(ctx context.Context, stmt sqllex.Stmt, w io.Writer, o output.Options) (execute.Result, error)
	Interrupt(ctx context.Context) error
}

// Completer is implemented by the completion module. It must answer from memory in under
// 10 ms; it never touches the network or waits for a schema load.
type Completer interface {
	Complete(src string, cursor int) Completion // cursor is a byte offset into src
}
type Completion struct {
	Start int    // byte offset where the replaced word begins; the word ends at the cursor
	Items []Item // best first, at most 50
}
// `Completion` has no `End` field in v1: the replaced span is always [Start, cursor). A later
// version may add one if completion needs to replace text after the cursor.
type Item struct{ Text, Detail string } // Detail is dim text such as "table" or "int4"

// Highlighter is implemented by the highlighting module. The visible text of the result is
// tui.ShowControls(src) with style escapes added. Newlines and tabs are kept.
type Highlighter interface{ Highlight(src string) string }

// MetaHandler runs backslash lines. handled is false when the command is not this handler's,
// so several handlers can be chained: cmd/dbcli builds Chain(saved, meta), saved first, the same
// order as the batch hook (SPEC-non-interactive.md). Run does I/O (a catalog read, a file write),
// so repl calls it inside a tea.Cmd, never in Update, with the session's cancellable ctx.
type MetaHandler interface {
	Run(ctx context.Context, line string, s *Session, out io.Writer) (res MetaResult, handled bool, err error)
}
type MetaResult struct {
	Quit      bool
	Notice    string                                // status or confirmation line: printed dim to the terminal, never to the \o file or the viewer
	RunSQL    string                                // SQL to run as if typed (saved queries); "" = none; see Submitting
	Reconnect func(config.Settings) config.Settings // non-nil: reconnect with the changed settings
}
func Chain(hs ...MetaHandler) MetaHandler
```

`Session` is what handlers read and change:

```go
type Session struct {
	Settings config.Settings // the live connection's settings; read only
	Output   output.Options  // \x, \pset, \limit and \format change it
	Timing   bool            // \timing
	OutFile  string          // \o file; "" = the terminal
	Pager    string
	Width, Height int        // terminal size, 0 = unknown
	InTxn         bool       // set by repl from txState (open or failed); meta does not refresh the schema when true
	theme         tui.Theme  // unexported: set by repl from Deps.Theme
}

// RenderOptions is Session.Output plus Terminal = true, Footer = true, Width and Styles =
// theme.Output() when OutFile == ""; when OutFile != "" it is plain (Terminal = false, zero
// styles, `Footer` as in `Session.Output`). Handlers call it to render a table into `out`.
func (s *Session) RenderOptions() output.Options
```

`out` carries result data only (rows, a `\d` description). Every confirmation or status line (`Saved x`, `Timing on`, `Output to f`, `Reconnected`, a stale-schema note) goes in `MetaResult.Notice`.

### Backend and Deps

```go
// Backend is everything that belongs to one connection. \c replaces it as a whole.
type Backend struct {
	Runner    Runner
	Completer Completer         // may be nil
	Kick      func(context.Context) error // schema.Cache.Kick; may be nil
	Meta      MetaHandler       // already chained; may be nil
	Settings  config.Settings
	Close     func() error
}

type Deps struct {
	// Open connects and builds a Backend. cmd/dbcli implements it with connection.Connect,
	// schema.NewCache, execute.New(conn, safety.New(s, ask), cache.Invalidate) and the
	// completer and meta handlers. ask is the in-session confirmer below.
	Open        func(ctx context.Context, s config.Settings, ask safety.Confirmer) (Backend, error)
	Highlighter Highlighter     // may be nil
	Theme       tui.Theme
	HistoryPath string          // "" = no history
	Version     string
	In          io.Reader
	Out         io.Writer
}

// Run runs the session until quit. exit is 0, or 130 after a forced exit. err is set only when
// the first Open fails.
func Run(ctx context.Context, s config.Settings, d Deps) (exit int, err error)
```

`Run` calls `Open` once before the program starts. A failure there is returned to `cmd/dbcli` as exit code 3 with the error on stderr, and no terminal state has changed. `Open` is called again on `\c`.

### Prompt

`Settings.Prompt` (new `[main]` and profile key `prompt`, default `\u@\h:\d\t> `) expands `\u` user, `\h` host, `\H` host up to its first dot (an IP address whole; psql's `%m`, and pgcli's `\h`, which is named differently here so `\h` keeps its meaning), `\p` port (empty when 0), `\d` database (SQLite: the file's base name; empty: `(none)`), `\i` the server's session id (the PostgreSQL backend pid, the MySQL connection id; empty for SQLite, which drops its separator like an empty `\u`), `\#` `#` when the role is a superuser and `>` otherwise (asked once at connect: PostgreSQL `current_setting('is_superuser')`; MySQL and MariaDB a `GRANT ALL PRIVILEGES` or `SUPER` on `*.*` in `SHOW GRANTS`, so privileges that come only through a role are not seen; SQLite always `>`), `\t` the transaction marker (below), `\n` a newline and `\\`. With `\n` the prompt has several lines: the lines before the last are drawn above the input, and the continuation prompt and the cursor use the last line's width. An unknown escape is kept as typed. An empty `\u`, `\h` or `\p` drops the separator (`@`, `:` or `/`) right after it, or else the one right before it (added 2026-12-09): SQLite's default prompt is `app.db> `, PostgreSQL with no user `db:app> `, with no host `me@app> `. The continuation prompt is spaces padded to the primary prompt's width minus 3, then `-> `. The key `continuation_prompt` (`[main]` and profiles, no flag or env var; added 2026-12-09) changes it: `"default"` (also unset or empty) is the form above, `"none"` draws later lines with no prefix at all, in the editor and in the echo into scrollback, so a selection copied from the terminal is clean SQL, and any other text is used as typed (shown through `ShowControls`; a long one narrows the visible line, and the cursor column on a later line uses its width). The password is never part of any escape.

### Editor

A buffer of lines of runes with a cursor `(row, col)`. A line wider than the terminal scrolls horizontally with the cursor; there is no soft wrapping. The buffer keeps exactly what was typed or pasted (except the paste newline rule), tabs included. Display is a separate step: control characters are mapped by `tui.ShowControls` (below), and a tab is drawn as spaces to the next multiple of 4 columns, with the cursor column computed the same way. `// shortcut: the cursor moves by rune, not by grapheme cluster, and a line wider than the terminal scrolls instead of wrapping. Fix when a user with combining marks or very long single-line queries complains.`

| Key | Action |
|---|---|
| Enter | accept the selected completion if one is selected; else submit or add a newline (rule below) |
| Alt+Enter, Ctrl+J | newline, always |
| Left, Right, Ctrl+B, Ctrl+F | move one rune |
| Alt+B, Alt+F, Ctrl+Left, Ctrl+Right | move one word |
| Home, End, Ctrl+A, Ctrl+E | start or end of the line |
| Up, Down | in a multi-line buffer move between lines; on the first or last line, step through history |
| Backspace, Delete, Ctrl+H | delete |
| Ctrl+K, Ctrl+U, Ctrl+W | delete to end of line, to start of line, the word before |
| Ctrl+L | clear the screen, redraw the prompt and buffer |
| Ctrl+R | incremental history search (a one-line overlay `(search)`: typing narrows, Ctrl+R finds an older match, Enter accepts into the buffer without submitting, Esc or Ctrl+C cancels) |
| Tab, Shift+Tab | completion (below) |
| Esc | close the popup |
| Ctrl+C | see "Ctrl+C" |
| Ctrl+D | empty buffer: exit. Otherwise delete the rune under the cursor |
| bracketed paste | insert the text, newlines included, without submitting; CRLF and a lone CR become LF; everything else, tabs and control characters included, is kept |

**Submit or newline.** On Enter with no selected completion, and a non-blank buffer:

1. Run `sqllex.NewSplitter` over the buffer. If the last statement has `Open` set (an open string, comment or block), insert a newline.
2. Else if `multi_line` is true and `sqllex.Complete(buffer, env)` is false, insert a newline.
3. Else submit the buffer.

So with `multi_line = false` (default) Enter submits a line with no terminator, and a pasted block is submitted when Enter is pressed once. A blank buffer on Enter just redraws the prompt. The bare words `exit` and `quit`, with an optional `;` and in any case, end the session.

### Vi mode

`vi = true` (`[main]` or a profile; pgcli's key name; default false; no flag or environment variable; added 2026-12-09) edits the input line with vi keys. With `vi = false` nothing below applies and every key behaves as in the table above.

- The prompt starts in **insert mode**, where every key of the table above still works, so a user who never presses Esc sees no change. **Esc** closes the popup and enters **normal mode** with the cursor on the character before it (not moved at the start of a line). Esc then a key typed fast can arrive as Alt+key: in insert mode `alt+<printable>` is replayed as Esc then that key, so it does not run an emacs word command.
- The **cursor shape** shows the mode: a bar in insert mode, a block in normal mode (the only mode indicator; the prompt text does not change).
- Enter, Ctrl+C, Ctrl+D, Ctrl+L and Ctrl+R mean the same in both modes (Ctrl+C and Ctrl+D keep their rules from "Ctrl+C"; two Ctrl+C exit from normal mode too). Enter in normal mode submits or adds a newline by the rule above and goes back to **insert mode**, as does Ctrl+C. Up and Down are the same as `k` and `j`. Every other key that is not a command is dropped in normal mode: nothing is inserted and no popup opens, and the popup stays closed.
- The cursor in normal mode always sits on a character, never after the last one of a line (except on an empty line).

Commands, with an optional count before them (`3x`, `2dw`, `d2w`):

| Group | Keys |
|---|---|
| Motions | `h` `l` `0` `^` `$` `w` `b` `e` (a word is a run of letters, digits and `_`, or a run of other characters), `f`/`F`/`t`/`T` + a character on the line, `j` `k` (between lines; on the first or last line they step through history like Up and Down) |
| Into insert mode | `i` `a` `I` (first non-blank) `A` (end of line) `o` `O` (a new line below or above) |
| Delete and change | `x` `X` `D` `C` `s` `S`, `dd` `cc` (a count is a number of lines), `d` `c` `y` + a motion above except `j` and `k` (`dw`, `d$`, `cw` — acts as `ce` on a word —, `df,`); `dj` and `dk` do nothing |
| Copy and paste | `yy`, `y` + motion, `p` `P`; one unnamed register; a line yank pastes as lines |
| Other | `r` + a character, `~`, `u` undo, Esc cancels a pending operator or count |

A count is at most 9999 (a larger one is that). Ctrl+D on a non-empty buffer in normal mode is `x`. The register survives a submit, so a yank can be pasted into the next statement. Undo is a stack of snapshots of the buffer and cursor, cleared when a statement is submitted: each normal-mode change is one step, and one insert session (from `i`, `A`, `cw`... until Esc, or from the start of the prompt) is one step. `u` with nothing to undo does nothing; there is no redo.

Not supported, and a key for one of them does nothing: `.` repeat, `/` and `?` search (Ctrl+R works in both modes), `n` `N`, `;` `,`, visual mode, text objects (`diw`), named registers, marks, macros, `J`, `G` and `gg`, `Ctrl+R` as redo, replace mode `R`, a count before `i`, `a`, `o`. `// shortcut: a small vi, not readline's whole vi keymap; add commands when a user needs them.`

### Completion popup

`Completer.Complete(buffer, byteCursor)` is called after an edit that changes the word before the cursor when `smart_completion` is true, and on Tab. At most 8 rows are drawn below the input, with `Detail` dim and the selection reversed. The item text starts at the column of the word being replaced (`Start`; it follows the input's horizontal scroll), and the popup moves left when it would pass the terminal's right edge (added 2026-12-09). `Item.Text` and `Item.Detail` are drawn through `output.EscapeText` (a name with a newline or control byte must not break the popup); the text inserted on accept is the unescaped `Text`. Nothing is selected until Tab or Down; Tab, Down and Ctrl+N select the next, Shift+Tab, Up and Ctrl+P the previous; Enter accepts the selection (replaces `[Start, cursor)` with `Text`); so does a typed character that cannot be part of a word (a space, comma, parenthesis, semicolon, dot or quote; added 2026-12-09): the selected item is accepted, then the character is inserted, and nothing is submitted. A letter, digit or `_` keeps narrowing the list instead. If the selected item itself continues with that character (`my table` after `my` and a space) the character is only typed. With nothing selected the character is only typed; Esc or any edit that empties the list closes it. Tab with the popup closed and exactly one item inserts it; with more it opens the popup. With `smart_completion = false` the popup opens only on Tab. `Completer == nil` means Tab does nothing.

### Highlighting

On every redraw the buffer is passed through `Highlighter.Highlight` (nil: no colour) and split into lines. With no highlighter, the editor view draws `tui.ShowControls(buffer)`. The cursor position is computed from the plain text (one rune, one column, tabs to the next multiple of 4), so a highlighter bug cannot misplace the cursor. The mapping is display-only: the buffer, history and what is sent keep the original bytes. A test asserts `stripANSI(Highlight(src)) == tui.ShowControls(src)` (the highlighter keeps tabs; the repl view then renders a tab as spaces).

### History

- File: `Deps.HistoryPath`, mode 0600, directory 0700. One entry per line, written with `strconv.Quote`, so a multi-line entry is one line and no entry can break the format. Each submitted buffer is appended as one entry, with `O_APPEND`, so two sessions do not lose each other's entries.
- Loaded at start: the last 5,000 entries. A line that does not unquote is skipped. At exit, if the file holds more than 10,000 lines, it is rewritten with the last 5,000 (write to a temp file in the same directory, then rename).
- **Not recorded:** an entry equal to the previous one, an empty buffer, and any entry that contains a `PASSWORD`, `PASSWD` or `IDENTIFIED` word outside strings (by `sqllex.Tokenize`), or a `\password` line. This follows the project rule that history never holds a password. `// shortcut: SELECT password FROM users is skipped too (a false positive). Narrow it when a user complains.`
- Up and Down walk the entries; Ctrl+R searches them. The unsent buffer is kept while browsing and restored by Down past the newest entry.

### Submitting

1. Split the buffer with `sqllex.NewSplitter(strings.NewReader(src), env)`. `env` is kept for the session, so a `DELIMITER //` line applies to later input. A `Meta` line goes to `Backend.Meta` (in a `tea.Cmd`); an unhandled one prints `ERROR: unknown command \xyz` (`handled == false` from every handler).
2. For each statement, `Runner.Run(ctx, stmt, &buf, opts)`, with `opts = Session.RenderOptions()`. The Runner is called in a `tea.Cmd` goroutine, never in `Update`.
3. The first error stops the rest of the input. The error is printed in the theme's error style: `ERROR: <message>`, where `<message>` loses a leading `ERROR: ` (PostgreSQL's error text carries its own severity; `output.ErrorText`, added 2026-12-09).
4. `MetaResult.RunSQL` is split with a fresh `sqllex.Env{Dialect: <backend dialect>}` (terminator `;`, no inherited `DELIMITER`; the session's `env` is untouched) and each statement goes through `Runner.Run` like step 2, stopping at the first error. It is never routed to `Backend.Meta`: a meta line in it is refused by `execute` (`safety.ErrNotSQL`) and printed as an error. It is not added to history. `MetaResult.Notice`, when non-empty, is printed in the dim style to the terminal before the SQL runs. `Quit` ends the session. `Reconnect` runs the reconnect below.
5. The buffer is added to history (subject to the rules above) when it was submitted, whether or not it succeeded.

### Presenting results

For a `Rows` result with `OutFile == ""` and `pager = "viewer"` (the `tui` routing, implemented here): if the rendered text has more lines than the terminal height, or a line wider than the width, the viewer opens (`tui.View`) through the terminal hand-off below; otherwise it is printed to scrollback with `Program.Println`. `pager = "off"` always prints. A `pager` command goes through `output.Open` and `tea.ExecProcess`-style hand-off. With `OutFile != ""` the plain text is appended to the file (created 0600 and truncated on the first write after `\o`), and the terminal shows one line `N rows written to <file>`. After the viewer closes, one line prints `(N rows)` plus ` (limited)` when `Truncated`, because nothing of the grid stays in scrollback.

Text a `MetaHandler` writes to `out` is presented like a `Rows` result: the viewer or scrollback by size, the `pager` command, or the `\o` file, with no `(N rows)` line. `Notice` is not part of it: it goes to the terminal only, never to the file or the viewer.

For a `Command` result, `Result.Status()` is printed in the dim style. When `Session.Timing` is true, `Result.Timing()` is printed after every statement.

**Terminal hand-off.** The viewer, a pager command and a password prompt during `\c` each run their own program or process. The REPL's program releases the terminal first (`Program.ReleaseTerminal`), then restores it (`RestoreTerminal`) and redraws. Spike 2 proves this works on all platforms.

**Printing above the prompt.** Results and messages are printed above the prompt (`tea.Println`). A submitted statement is echoed with the same highlighting it had while edited (added 2026-12-09; it was echoed plain). The view drops its cursor while a print is in flight and shows it again once it is done (added 2026-12-09): bubbletea v2.2.0 leaves the terminal cursor at column 0 after printing above and skips the next frame when the view is unchanged, so the startup banner left the cursor at the start of the prompt line.

### Transaction marker

`txState` is `idle`, `in` or `failed`. It changes after each statement run, from `sqllex.Classify` and the words of the statement:

| After | Success | Error |
|---|---|---|
| `BEGIN`, `START` | `in` | unchanged |
| `COMMIT`, `END`, `ROLLBACK` (no `TO`) | `idle` | unchanged |
| `ROLLBACK TO`, `SAVEPOINT`, `RELEASE` | `in` (leaves `failed`) | unchanged |
| DDL on MySQL (implicit commit) | `idle` | unchanged |
| any other statement | unchanged | `failed` when `in` and the driver is PostgreSQL |

`ErrConnLost` and `\c` set `idle`. `\t` expands to `*` for `in`, `!` for `failed`, and nothing for `idle`. `// shortcut: MySQL SET autocommit = 0 and SQLite's implicit transactions are not tracked.` The marker is only a hint: the server is the authority.

### Schema

`Session.InTxn` is set from `txState` (true for `in` and `failed`) before every `MetaHandler.Run`, so `meta` skips its refresh inside a transaction (`SPEC-meta-commands.md`).

At each prompt, when `txState == idle` and the connection is not lost, `Backend.Kick(ctx)` is called (it starts a load at most, `SPEC-schema.md`). Its error and the cache's `onErr` text print once each, in the dim style.

### Ctrl+C

| State | Ctrl+C |
|---|---|
| idle, popup open | close the popup |
| idle | clear the buffer; a second Ctrl+C right after it (no other key or paste between) exits, as Ctrl+D does (added 2026-12-09) |
| a statement is running | `Runner.Interrupt(ctx)` once, with a 5 s bound; the prompt returns when `Run` returns |
| a meta command is running | the first Ctrl+C cancels the ctx given to `MetaHandler.Run` (a schema refresh returns on it); a second press while still running exits 130, as below |
| running, and a second Ctrl+C arrives | restore the terminal and exit with code 130 (a dead network can hold the first interrupt for a long time) |
| waiting on a confirmation | answers no |
| Ctrl+R search | cancels it |

The rule is one for statements and meta commands: the first press cancels, the second exits 130. Ctrl+C arrives as a key message in raw mode; SIGINT is never used (`SPEC-tui.md`). SIGTERM ends the session after restoring the terminal.

### Confirmation in the session

`Run` gives `Open` an `ask` (this is the `safety.Confirmer` for the REPL) that is called from the statement goroutine. It sends a message to the model, which draws `Run DELETE? It can change many rows or remove objects. [y/N] ` on the prompt line, takes the next key (`y` or `Y` yes; anything else, including Enter and Ctrl+C, no), and answers the waiting goroutine. The `tui.Confirm` program is not used here, because a second program cannot run inside this one.

### Lost connection and `\c`

- `execute.ErrConnLost` prints `connection lost: <cause>. SET, USE and open transactions are gone. Type \c to reconnect.`, sets `lost`, and the prompt shows `(disconnected) ` in front. Statements still go to `Run` and fail the same way. Nothing reconnects by itself.
- `\c` returns `MetaResult.Reconnect`. The REPL calls `Deps.Open` with the changed settings (the password prompt, if needed, uses the terminal hand-off). On success it closes the old backend, swaps in the new one, resets `txState` and `lost`, keeps `Session.Output`, and prints `Connected to <summary>`. On failure the old backend stays and the error is printed.

### Start and exit

At start: call `Open`; print one banner line `dbcli <Version> · <driver> <user>@<host>:<port>/<database>` plus ` · read-only` when set (no password, no version query), and `\? for help, \q, Ctrl+D or Ctrl+C twice to exit`. At exit: close the backend, write the history compaction, restore the terminal. A panic restores the terminal (Bubble Tea does this) and exits 1.

## Commands

```
go test ./internal/repl/...
go test -race ./internal/repl/...
go test -tags integration ./internal/repl/...    # real drivers: SQLite alone without compose
```

## Project Structure

```
internal/repl/repl.go        Run, Deps, Backend, Session, hook interfaces, Chain
internal/repl/model.go       tea model: Update, View, message types
internal/repl/editor.go      buffer, cursor, key handling, popup state
internal/repl/history.go     file format, load, append, compaction, sensitive filter
internal/repl/prompt.go      prompt template and continuation
internal/repl/submit.go      split, run, stop at the first error, \o target
internal/repl/present.go     viewer or scrollback routing, status lines
internal/repl/txn.go         txState transitions
internal/repl/*_test.go      model tests with fakes (no terminal)
```

## Code Style

```go
func (m model) onEnter() (tea.Model, tea.Cmd) {
	if m.popup.selected() {
		return m.acceptCompletion(), nil
	}
	switch m.enterAction() { // submit, newline or ignore
	case actionSubmit:
		return m.startRun(m.ed.String())
	case actionNewline:
		m.ed.insert('\n')
	}
	return m, nil
}
```

The model never blocks: every database call and every file write happens in a `tea.Cmd`. No package-level state.

## Testing Strategy

All of these drive `Update` and `View` directly, with fake `Runner`, `Completer`, `Highlighter` and `MetaHandler`. No real terminal, no `teatest`.

- **Editor:** every key in the table, with multi-byte and double-width text; word movement; Ctrl+K/U/W; paste with newlines does not submit; a line wider than the terminal scrolls and the cursor column is right (by `lipgloss.Width`).
- **Submit or newline:** table of `(multi_line, buffer, expected)`: `select 1` submits when `multi_line = false` and adds a newline when true; `select 1;` submits in both; `select 'a` adds a newline in both (open string); a meta line `\dt` submits in both; `/* x` newline; blank buffer redraws only. `exit`, `QUIT;` end the session.
- **Vi mode** (`vi_test.go`): a table of `(buffer, keys, buffer, cursor, mode)` over every command above, including counts, operators with motions, `dd` on the middle, last and only line, `cw`, registers (`xp`, `yyp`, `3p`), `f`/`t`/`F` and a missing target, `u` for a change, an insert session and two changes; no letter that is not a command inserts text; Enter submits from normal mode and returns to insert mode with the undo stack cleared; two Ctrl+C and Ctrl+D on an empty buffer exit from normal mode; Esc closes the popup; `alt+b` in insert mode replays as Esc then `b`; `k` and `j` step through history at the edges; the cursor shape is a bar in insert mode and a block in normal mode; with `vi = false` Esc and Alt+B behave as before.
- **Completion:** popup after typing when `smart_completion` is true and not when false; Tab with one item inserts, with several opens; Down and Tab move the selection; Enter accepts it and does not submit; Esc closes; the replaced span is `[Start, cursor)` for ASCII and for multi-byte text before it.
- **Highlighting:** with a fake highlighter that wraps words in escapes, the cursor column is unchanged, and `stripANSI(Highlight(src)) == tui.ShowControls(src)`.
- **Control characters and tabs:** a buffer holding `\x01`, `\x1b`, a C1 byte and an invalid byte is drawn as `ShowControls` shows it and submitted and stored in history unchanged; a paste of `a\r\nb\rc` inserts `a\nb\nc`; a tab is drawn to the next multiple of 4 columns and the cursor column after it is right; the buffer still holds the tab.
- **Popup escaping:** an item with a newline or `\x1b` in `Text` and `Detail` is drawn escaped by `output.EscapeText`, and accepting it inserts the raw `Text`.
- **History:** appended with `strconv.Quote`; a multi-line entry round-trips; a corrupt line is skipped; duplicates collapse; `ALTER USER u IDENTIFIED BY 'x'`, `CREATE ROLE r PASSWORD 'x'` and `\password` are not written, `SELECT 'password'` is written (it is inside a string); file mode 0600 on Unix; two models appending do not lose entries; compaction keeps the last 5,000 and uses a rename; Up, Down and Ctrl+R behave, and the unsent buffer is restored.
- **Submitting:** `a; b; c` runs in order and stops at the failing one; `\dt` goes to the handler; an unhandled meta prints `unknown command`; `RunSQL` runs split with `Env{Dialect}` (a `DELIMITER //` earlier in the session does not apply to it), stops at the first error, goes through the fake `Runner` only (a meta line in it gets the `ErrNotSQL` error and never reaches `Meta`), and is not recorded; `Notice` prints dim and never reaches the `\o` file; `DELIMITER //` applies to later input; `\G` is passed as `Vertical`.
- **Presenting:** with fixed sizes: a short result prints; more lines than the height opens the viewer (fake `tui.View`); `pager = off` prints; `OutFile` writes plain text with no escape byte and prints the one-line note; a command result prints its status; `Timing` prints the timing line; text a fake meta handler writes to `out` is presented like rows (short: printed; tall: viewer; `\o` file: written plain) with no `(N rows)` line; `Session.RenderOptions()` is plain when `OutFile != ""`.
- **Transaction marker:** the table above, on PostgreSQL, MySQL and SQLite fakes; `ROLLBACK TO` leaves `failed`; MySQL DDL returns to `idle`.
- **Prompt:** every escape; `\d` for SQLite paths; an unknown escape kept; continuation width, and with `continuation_prompt` `none` and a custom text the view, the cursor column and the echo; the marker; separators dropped around empty `\u`, `\h`, `\p`.
- **Meta in a `tea.Cmd`:** `Update` returns at once while a fake blocking handler runs; `Session.InTxn` is true for `in` and `failed` and false for `idle`; Ctrl+C cancels the handler's ctx, a second press exits 130.
- **Ctrl+C:** idle clears the buffer, closes the popup, and with a running fake `Interrupt` is called once and the second press exits 130; during a confirmation it answers no.
- **Confirmation:** the question is drawn on the prompt line, `y` answers yes, Enter and anything else no.
- **Schema:** `Kick` is called at a prompt when idle, not in a transaction, not after `ErrConnLost`; its error prints once.
- **Chain:** `Chain(saved, meta)` asks saved first; a command neither owns prints `unknown command`.
- **Reconnect:** `\c` swaps the backend and keeps `Session.Output`; a failed `\c` keeps the old one; the old backend is closed once.
- **Integration** (`-tags integration`; SQLite always, PostgreSQL and MySQL from compose): drive the model with the real `execute.Runner`: Ctrl+C during `pg_sleep(60)`, `SLEEP(60)` and a long recursive CTE returns the prompt within 2 s, a `SET` made before survives, and `select 1` then works; a `CREATE TABLE`, then the next prompt's `Kick` loads it; `ErrConnLost` after the backend is killed shows the message and `\c` recovers.
- Target: at least 85% statement coverage for `internal/repl`.
- Real terminal behaviour (paste, resize, hand-off, Windows consoles) is covered by the spikes and by the manual checklist in the release notes.
- Linux, macOS and Windows.

## Boundaries

- **Always:** run database calls off the `Update` goroutine; keep the highlighted text equal to `tui.ShowControls(buffer)`; never rewrite the buffer for display; leave the terminal clean on every exit path; keep passwords out of history, the prompt and every message.
- **Ask first:** a new dependency (a pty library for end-to-end tests, a grapheme-width library); vi mode; the alt screen outside the viewer; automatic reconnect; a new key binding that clashes with the table.
- **Never:** call `tui.Confirm` or any other program from inside the session; use SIGINT for Ctrl+C; send a statement without `Runner.Run`; add a `Meta` line to history when it is a `\password` line.

## Success Criteria

1. `multi_line = false`: a statement with no terminator runs on Enter; a pasted block runs once; an open string continues on the next line. `multi_line = true`: Enter runs only a finished statement.
2. History survives a restart, holds multi-line entries intact, and never holds a `PASSWORD` or `IDENTIFIED` statement.
3. Tab and the automatic popup offer the completer's items and insert the chosen one at the right span.
4. Highlighted input shows the cursor in the right column, with the stripped highlighted text equal to `tui.ShowControls(buffer)`; a tab is drawn to a multiple of 4 columns.
5. Ctrl+C during a running statement returns the prompt within 2 s with the session intact, on PostgreSQL, MySQL and SQLite; a second Ctrl+C exits 130 after restoring the terminal.
6. A destructive statement asks `y/N` on the prompt line; only `y` sends it; `read_only` refuses first and asks nothing.
7. A result taller or wider than the terminal opens the viewer; a short one is printed; `pager = off` prints; `\o file` writes plain text.
8. The transaction marker follows the table, and `Kick` runs only at idle prompts.
9. `ErrConnLost` shows the message and the `(disconnected)` prefix; `\c` recovers on all three drivers.
10. Exit by Ctrl+D, `\q`, `exit` or `quit` closes the backend and restores the terminal.
11. Coverage of `internal/repl` is at least 85%.

## Spikes (block implementation)

1. **Own editor in an inline program:** a multi-line buffer with highlighted lines, a popup of 8 rows below, correct cursor placement for double-width text, and no flicker on a 60-line paste, in Bubble Tea v2's inline renderer on Linux, macOS and Windows Terminal. The fallback is `textarea` without colour, and the user decides first.
2. **Terminal hand-off:** `ReleaseTerminal` and `RestoreTerminal` (or `tea.ExecProcess`) around `tui.View`, `less -SRXF` and a password prompt, leaving scrollback and the prompt intact.
3. **Bracketed paste** (`tea.PasteMsg`) with newlines on all three platforms, and Alt+Enter and Ctrl+J being distinguishable from Enter in Windows Terminal and conhost.
4. **`Program.Println` ordering** with a statement running and the prompt hidden (shares `SPEC-tui.md` spike 3).
5. **Ctrl+C as a key message while a command runs** (shares `SPEC-tui.md` spike 5).

### Spike results (Linux, Bubble Tea v2.2.0; macOS, Windows Terminal and conhost still open)

- **Spike 1 passes on Linux.**
  - Rendering: the own editor (`[][]rune` lines, `tea.View.Cursor` from `tea.NewCursor`) draws highlighted lines with the continuation prompt in the inline renderer.
  - Cursor: it sits right after double-width text when the column is computed with `lipgloss.Width` of the text before it.
  - Popup: the 8-row popup draws below the editor.
  - **Findings for the implementation:**
    - The popup must pad labels by display width (`lipgloss.Width`), not rune count, or CJK rows push the second column 2 cells right.
    - A view taller than the terminal is clipped to its bottom rows, and one row can land above a `Println` line. The editor must window its own view to the terminal height and keep the cursor row visible.
    - On quit the renderer writes over the last view line when the cursor is not on it. The REPL prints the submitted line itself (as `SPEC-tui.md` spike 3 found), and the final view has no cursor.
    - Bubble Tea leaves the cursor-blink mode (DECSET 12) on after exit. This is harmless.
  - Flicker: a 60-line paste arrives as one `tea.PasteMsg` and renders in one frame. Visual flicker was not measured.
- **Spike 2 passes on Linux.**
  - `tea.ExecProcess` with `less -SRXF` returns to the redrawn editor. With `-X` the pager text stays in scrollback, which is intended.
  - `tea.Exec` with a custom `ExecCommand` that runs a second Bubble Tea program on the alt screen (a stand-in for `tui.View`) leaves no trace in scrollback, and the screen goes back to primary.
  - A password prompt run the same way reads without echo.
  - Scrollback above the editor stays intact. After exit the tty modes are `opost onlcr isig icanon echo`, with no mouse or bracketed-paste mode left on.
- **Spike 3 passes on Linux.**
  - Bracketed paste arrives as one `tea.PasteMsg`. CRLF and lone CR are normalised to LF, and a `;` inside a paste does not submit.
  - Alt+Enter (`"alt+enter"`) and Ctrl+J (`"ctrl+j"`) are distinct from Enter (`"enter"`).
- **Spikes 4 and 5** reuse `SPEC-tui.md` spikes 3 and 5:
  - All `Println` output goes through one ordered queue.
  - Ctrl+C is a `tea.KeyPressMsg` with `String()` `"ctrl+c"`.

## Decisions

- **Own editor, not `textarea`.** `SPEC-tui.md` expected `textarea` and `textinput` for the REPL prompt. Highlighting (a v1 criterion) and the popup cannot be done with them. `textinput` stays for prompts. Spike 1 decides whether the fallback is needed.
- **Hooks are interfaces defined here.** `completion`, `highlighting`, `meta-commands` and `saved-queries` implement them, in the direction the capability map already gives (they depend on `repl`). `repl` does not import them; `cmd/dbcli` wires them through `Backend` and `Deps`.
- **`Open` builds a whole `Backend`.** `\c` is then one call, and the schema cache, the guard (with the in-session confirmer) and the completer always match the live connection.
- **In-session confirmation is inline,** not `tui.Confirm`. This is a refinement of `SPEC-safety.md` and `SPEC-non-interactive.md`: `tui.Confirm` serves only batch mode on a terminal and connection prompts.
- **Stop at the first error** of a multi-statement line.
- **No automatic reconnect.** Silent reconnection would drop `SET`, `USE` and transaction state without being asked. `\c` with no argument reconnects with the same settings.
- **No pty test dependency, no grapheme clusters** in v1. Vi mode was left out of v1 and added 2026-12-09 as the `vi` key (see "Vi mode").
- **`multi_line` and `smart_completion`** keep pgcli's names. `multi_line = false` submits on Enter; `smart_completion = false` turns the automatic popup off (Tab still completes).
- **`prompt`** is a new key in `[main]` and in profiles, default `\u@\h:\d\t> `. Amended for `SPEC-config.md`: applied there.
- **History never records password statements**, by token, so `IDENTIFIED BY 'x'` is not stored.
- **Dependencies.** The capability map said `repl` depends on `execute` and `tui`. It also imports `config`, `output` and `safety` for types. This is recorded in `SPEC.md`.
- **Amended for `SPEC-meta-commands.md`, `SPEC-saved-queries.md`, `SPEC-completion.md`, `SPEC-highlighting.md` and `SPEC-non-interactive.md`:**
  - `MetaResult.Notice` (dim, terminal only, never `\o` or the viewer); `out` carries result data only.
  - `Session.InTxn` and `Session.RenderOptions()` (with an unexported `theme`); `MetaHandler.Run` runs in a `tea.Cmd`; Ctrl+C rule unchanged.
  - `RunSQL` is split with `Env{Dialect}` and goes through `Runner`, never to `Meta`. `Chain(saved, meta)`.
  - Text written to `out` is presented like rows without the `(N rows)` line.
  - Display-only control mapping with `tui.ShowControls`; paste CRLF and CR become LF; tab display width 4; popup text through `output.EscapeText`.
  - `Completion` keeps no `End` field in v1 (completion's optional ask is not applied; a later version).
- **Meta lines in history:** recorded like any input, except `\password`.

## Open Questions

None. All were answered with the recommended option on 2026-12-09: own editor; Ctrl+R in v1; no automatic reconnect; a second Ctrl+C exits 130 while a statement or meta command runs; default prompt `\u@\h:\d\t> `.
