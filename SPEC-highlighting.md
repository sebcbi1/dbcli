# Spec: highlighting (module id `highlighting`)

Part of `SPEC.md`. Depends on: `sqllex` (`Tokenize`, `Splitter`, `Token`, `Dialect`), `tui` (`Theme`, `ShowControls`, and through them lipgloss styles). Used by: `cmd/dbcli`, which passes it to `repl` as `Deps.Highlighter`. `repl` does not import this package; it only sees the `repl.Highlighter` interface. Package: `internal/highlight`.

## Objective

Colour the text of the REPL input buffer as the user types: keywords, strings, numbers and comments in the theme's colours, backslash commands as commands, and nothing else changed. The result has the same visible text as the input, so the editor's cursor maths stays on the plain text.

Success looks like: `select name, 'a' from t -- x` shows `select` and `from` in the keyword colour, `'a'` in the string colour and `-- x` in the comment colour; an open quote while the user is still typing shows as a string, not as an error; a 10 KB pasted buffer redraws in under 5 ms; with `theme = "none"` or `NO_COLOR` no colour is written (bold and underline may remain); a source containing `ESC [ 31 m` cannot change the terminal's state.

## Scope

In: one `Highlight(src string) string` over a whole buffer (all lines at once), per dialect and theme, for the REPL input only.

Out: completion (`completion`), the theme and its validation (`tui`), splitting and classification (`sqllex`), the editor, cursor and scrolling (`repl`), colour on results (`output.Styles`, `tui`), and colour downsampling for 16 colours, 256 colours or no colour (the terminal writer owns it, see Spike 1).

No second consumer in v1. The SQL echoed in output, the viewer and `\sf`-style listings stay unstyled. Reason: the spec of each has no such requirement, and a second consumer would force a `Highlight` API with a different escape contract. Revisit when a v2 feature asks for it.

## Tech Stack

- Go standard library (`strings`, `unicode/utf8`) plus `internal/sqllex` and `internal/tui`.
- `charm.land/lipgloss/v2` (approved in `SPEC-tui.md`), used only at construction to learn each role's escape prefix and suffix.
- No regexp in the hot path. No new dependency. (A regexp in a test helper that strips escapes is allowed, tests only.)

## Design

```go
package highlight

// Highlighter implements repl.Highlighter. It is immutable after New and safe for
// concurrent use.
type Highlighter struct{ /* unexported: dialect, one {prefix, suffix} per role, plain bool */ }

// New builds the highlighter for one theme and one dialect. The dialect comes from
// sqllex.DialectFor(settings.Driver), and is fixed for the connection (a reconnect builds a
// new Backend, and cmd/dbcli builds a new Highlighter with it).
func New(t tui.Theme, d sqllex.Dialect) *Highlighter

// Highlight returns src with style escapes added. See the contract below.
func (h *Highlighter) Highlight(src string) string
```

### Styles as prefix and suffix

At construction, for each role used (Keyword, String, Number, Comment, Header, Error) the module renders the sentinel `"x"` through the role's `lipgloss.Style` and splits the result at the `x`, giving `prefix` and `suffix` (for example `\x1b[38;2;249;38;114m` and `\x1b[m`). Highlighting then writes `prefix + text + suffix` and never calls `Style.Render` again. This keeps every call free of lipgloss work, and Render's own side effects (tabs become spaces, padding, wrapping, newline handling) never touch the user's text. A role whose prefix and suffix are both empty is unstyled. `// shortcut: styles are probed once with a one-byte sentinel, so a theme style that depends on the text (a width, a margin, a transform) is not supported. Fine for foreground, bold, italic and underline; upgrade when a theme needs more.`

If every role is unstyled (a `Theme` whose styles are all empty, which tests build), `plain` is true. `none` and `NO_COLOR` give no colour but keep bold and underline (`SPEC-tui.md`), so some of their roles may still emit bold or underline and `plain` is false for them.

### Token kind to role

| Source | Role | Notes |
|---|---|---|
| `Keyword` | `Keyword` | one shared keyword set (`SPEC-sqllex.md`), so `NULL`, `TRUE` and type names colour as keywords |
| `Comment` | `Comment` | |
| `String` | `String` | in MySQL this includes `"..."` |
| `Number` | `Number` | |
| `ExecComment` (MySQL) | opener and closer: `Comment`; body: highlighted as SQL | `/*!40014 SET x=1 */`: the `/*!40014` and `*/` are comment-coloured, `SET` is a keyword. The body is tokenized once more with the same dialect; a nested `/*!` inside the body is not recursed again. `// shortcut: one level of executable-comment recursion, upgrade if a dump shows nesting.` |
| `Error` | see "Open strings and comments" | |
| `Word`, `QuotedIdent`, `Op`, `Punct`, `Param`, `Space` | none, written as is | identifiers and operators stay in the terminal's default colour, like pgcli's own themes |
| meta line | see below | |

No new Theme role is needed.

### Meta lines

The highlighter does not re-implement sqllex rule 4 and does not rely on `\` token shapes. It splits `src` with `sqllex.Splitter` (`Env{Dialect: h.dialect}`, default terminator) and takes every statement with `Stmt.Meta` true: `[Start, End)` is the meta line (a backslash line, or on MySQL a `DELIMITER` line). The text between meta lines is tokenized separately, one `Tokenize` call per gap, so a quote left open inside a meta line cannot swallow the next lines and the cost stays linear.

- The command name (`\` plus the following non-space bytes, as written, so `\dt+` and `\x` are whole) takes the `Header` role (bold keyword colour in the stock themes). On MySQL, for a `DELIMITER` line, the word `DELIMITER` takes `Header`.
- The rest of the line is not SQL and is written unstyled. In particular `\d 'it` never opens a string.
- `\g`, `\G` and `\gx` at the end of a statement line (`select 1\G`) are not meta statements, so they stay unstyled. `// shortcut: statement-ending \G and \gx are not coloured.`
- `// shortcut: a MySQL DELIMITER set earlier in the session is unknown to Highlight(src), so text ended by a custom terminator such as // does not start a meta line after it. Upgrade by giving the highlighter an Env when repl exposes one.`

### Open strings and comments

While the user is typing, an unterminated string or comment is the normal state of the buffer (`select 'a`), and `repl` already continues on a new line for it. It is therefore **not an error to show**. For an `Error` token the role is chosen from its first bytes:

| Text starts with | Role |
|---|---|
| `'`, `E'`/`e'` (Postgres), `$` (dollar quote), `"` in MySQL | `String` |
| `/*` (also `/*!`, `/*M!`) | `Comment` |
| `"`, `` ` ``, `[` in other dialects | none (a `QuotedIdent` is unstyled when closed) |
| anything else | `Error` |

The last row is a defensive default and does not occur with the current lexer. The visible effect: the user types a quote and the rest of the buffer turns string-coloured at once, which is also the signal that the quote is open. The `Error` role is therefore effectively unused in v1 (see Open Question 1).

### Multi-line buffers

`Highlight` is called once per redraw on the whole buffer. It tokenizes the whole source in one call, so an open string or a block comment carries across lines. Every token that contains `"\n"` is written as separate runs, one per line, each wrapped in its own prefix and suffix; the `"\n"` bytes are written outside any style. Result: no style is open at a line break, so `repl` can split the result on `"\n"` and draw each line (and the prompt before it) with no leaked colour. The last run of the buffer is closed too, so nothing leaks past the end into the popup or the cursor.

The number of `"\n"` bytes in the result equals the number in `src`, and `"\r"` is treated as a control character (next section), so splitting on `"\n"` is exact.

### Control characters and invalid UTF-8

The source may contain bytes that a terminal would obey: ESC, CSI (`\x9b`), OSC with BEL, backspace, a lone `\x1b` at the end. The highlighter never writes them. Every token text and every unstyled run goes through `tui.ShowControls` (`SPEC-tui.md`), the one display mapping shared with `repl`:

| In the source | Written as |
|---|---|
| C0 control `0x00`-`0x1f` except `\n` and `\t` | the Control Picture `U+2400 + c` (ESC becomes `U+241B`, CR `U+240D`) |
| `0x7f` | `U+2421` |
| C1 control `U+0080`-`U+009F` (as UTF-8) | `U+FFFD` |
| invalid UTF-8 byte | `U+FFFD`, one per bad byte |
| `\n`, `\t` | unchanged |

All replacements are one column wide. The mapping is display only: the editor buffer keeps what was typed or pasted (CRLF and lone CR become LF on paste, tabs stay), and `ShowControls` is applied only to what is drawn. Tabs are kept by the highlighter, unstyled; `repl` renders a tab as spaces to the next multiple of 4 columns, with matching cursor maths. For any source, the output stripped of this module's escapes equals `tui.ShowControls(src)`.

### Contract with `repl.Highlighter`

1. The visible text (output with this module's prefixes and suffixes removed) equals `tui.ShowControls(src)`; it equals `src` when `src` has no control character, bad UTF-8 or C1 character.
2. The count and positions of `"\n"` are unchanged.
3. No escape sequence is open at a `"\n"` or at the end of the result.
4. The only `0x1b` bytes in the output come from the role prefixes and suffixes probed at construction.
5. A `Theme` with all styles empty (`plain` true): when `src` is clean the result is `src` itself, with no allocation beyond the scan (one pass looking for a byte to replace); when it is not clean, only `tui.ShowControls` is applied, with no styles. The same result for `src == ""`.
6. Never panics, for any bytes.

### Size cap and performance

- **Budget:** `Highlight` of a 10 KB buffer (about 2,000 tokens, mixed) takes under 5 ms on the CI runner, with a target under 1 ms on a developer machine, and runs in a bounded number of allocations: tokens are streamed with `sqllex.Tokens`, never collected (the `strings.Builder` is pre-sized to `len(src) + len(src)/2`, then grown once at most).
- **How:** one pass over `sqllex.Tokenize`; per-token work is a lookup in a six-entry table of prefix and suffix strings and a `Builder.WriteString`; no regexp, no lipgloss call, no `fmt`, no `[]rune` conversion. Control bytes are handled by `tui.ShowControls`, one byte-wise scan per token text.
- **Cap:** a source longer than 256 KiB (`maxHighlight`) is returned through `tui.ShowControls` and unstyled, so a pasted 10 MB dump does not freeze every redraw. `// shortcut: no incremental or cached highlighting, the whole buffer is re-tokenized on every redraw and anything over 256 KiB is not coloured. Upgrade (cache by buffer hash, or highlight only the visible lines) if a user reports lag on large pastes.`

## Commands

```
go test ./internal/highlight/...
go test ./internal/highlight/... -cover
go test ./internal/highlight/... -run xxx -fuzz FuzzHighlight -fuzztime 60s
go test ./internal/highlight/... -run xxx -bench Highlight -benchmem
```

## Project Structure

```
internal/highlight/highlight.go      Highlighter, New, Highlight, role table, size cap
internal/highlight/meta.go           meta lines from sqllex.Splitter, per-gap tokenizing
internal/highlight/highlight_test.go golden table, properties, injection
internal/highlight/fuzz_test.go      FuzzHighlight
internal/highlight/bench_test.go     BenchmarkHighlight10KB
```

## Code Style

```go
// emit writes text in one role, one run per line so no style spans a "\n".
func (h *Highlighter) emit(b *strings.Builder, r role, text string) {
	st := h.styles[r]
	for text != "" {
		line, rest, hadNL := strings.Cut(text, "\n")
		if line != "" {
			b.WriteString(st.prefix)
			b.WriteString(tui.ShowControls(line)) // control characters and bad UTF-8 replaced here
			b.WriteString(st.suffix)
		}
		if hadNL {
			b.WriteByte('\n')
		}
		text = rest
	}
}
```

No package-level mutable state. `Highlight` takes no lock because the value is immutable.

## Testing Strategy

Target: at least 85% statement coverage for `internal/highlight`. Linux, macOS and Windows; no build tags.

Tests use a fake theme with distinct readable escapes (for example `<k>`..`</k>` for keyword) built from lipgloss styles with a forced colour profile, plus the sentinel-probe code path itself. One extra test uses the real `tui.NewTheme("monokai", true)` and checks only that the keyword prefix is non-empty.

- **Golden table** (table-driven, expected string per row), for each token kind in each of the four dialects (Generic, Postgres, MySQL, SQLite): keyword, comment (`--`, `/* */`, and `#` in MySQL), string (`'a''b'`, MySQL `"a"` and backslash escape, Postgres `E'a\'b'` and `$tag$ x $tag$`), number, quoted identifier (unstyled), `Param` (`@a`, `:a`), operator and punctuation (unstyled), MySQL `/*!40014 SET x=1 */` (opener and closer comment-coloured, body keyword-coloured), and `/*M! ... */`.
- **Open constructs:** `select 'a`, `select "a` (string in MySQL, unstyled elsewhere), `/* x`, `select $$ x`, `/*! x`, a SQLite `[abc`: the rows of the table above; none uses the `Error` role.
- **Meta lines:** `\dt`, `  \d+ t`, `\d 'it` followed by `select 1` on the next line (the second line still highlights), `select 1;\n\dt`, `select 1\n\dt` (not a meta line), `\g` and `select 1\G` (unstyled), MySQL `DELIMITER //`, `delimiter ;`, and a buffer of 200 meta lines (all coloured, linear time). The meta ranges equal the `Stmt.Meta` ranges of `sqllex.Splitter`.
- **Multi-line:** a block comment over three lines, a string over two, and a dollar-quote over four: each line has its own prefix and suffix; `strings.Split(out, "\n")` gives `len(lines)` pieces, and each piece has balanced prefix and suffix counts.
- **Properties** (table plus `testing/quick` or a seeded random generator over SQL-like fragments, 10,000 cases per dialect):
  1. `stripANSI(Highlight(src)) == tui.ShowControls(src)` (equals `src` for clean input; `stripANSI` is a test helper);
  2. `strings.Count(out, "\n") == strings.Count(src, "\n")`;
  3. in every line of the output the styles are balanced: after each prefix the next escape is its suffix;
  4. an all-empty `Theme` returns `src` unchanged for clean input (`unsafe.StringData` pointer equal, which proves no copy) and a `ShowControls` unstyled string otherwise;
  5. the output has no byte `0x1b` other than the probed prefixes and suffixes, no `0x07`, no `0x9b` and no C0 byte other than `\n` and `\t`.
- **Injection:** sources `"\x1b[2J"`, `"\x1b]52;c;ZXZpbA==\x07"`, `"select '\x1b[31m"`, `"\x9b31m"`, `"-- \x1b[H"`, `"\x1b"` at the very end, `"a\rb"`, and a NUL: each yields only Control Pictures or `U+FFFD`, and property 5 holds with the real `monokai` theme.
- **Invalid UTF-8:** `"\xff"`, `"select '\xc3'"`, a truncated multi-byte sequence at the end, and a lone continuation byte: no panic, one `U+FFFD` per bad byte, the rest intact.
- **Zero theme and probing:** an all-empty `Theme` gives `plain`; `none` and `NO_COLOR` write no colour but may keep bold or underline (not `plain`); a theme with only `Keyword` styled colours only keywords; a style with bold only gives a prefix and a suffix.
- **Tabs:** a tab is kept unstyled in the output (not widened here).
- **Size cap:** a 300 KiB source returns unstyled; a 255 KiB one is styled.
- **`FuzzHighlight`:** seeds from the golden table, the injection list and the `sqllex` corpus; for any bytes and each of the four dialects: no panic, and properties 1, 2, 3, 5 hold; 60 s in CI, and the corpus is kept under `testdata/fuzz`.
- **Benchmark** `BenchmarkHighlight10KB` (mixed statements, strings, comments, a meta line) with `-benchmem`; it fails the test run if one iteration takes over 5 ms on the CI runner (`testing.Benchmark` inside a normal test, with a factor of 3 of slack on CI). The numbers go in the release notes.

## Boundaries

- **Always:** keep the visible text equal to `tui.ShowControls(src)` and every `"\n"` in place; close every style before a `"\n"` and at the end; write no control byte from the source; return the input unchanged for an all-empty theme and clean input; split once with `sqllex.Splitter` and tokenize each gap between meta lines once.
- **Ask first:** a new Theme role (`tui` owns them); a second consumer (output echo, viewer, `\sf`); a dependency (chroma lexer, regexp); per-dialect keyword colouring; changing the sentinel-probe approach.
- **Never:** call `Style.Render` on user text; style across a `"\n"`; write `0x1b`, `0x07` or `0x9b` taken from the source; touch the cursor, the prompt or the width (that is `repl`'s); import `repl`, `execute` or a driver; panic.

## Success Criteria

1. `select 1 -- x` with a styled theme gives the keyword, number and comment colours on those tokens and nothing on `-- x`'s surrounding spaces, and the stripped text equals the input.
2. Each token kind in the table maps to its role in all four dialects, including MySQL `#` comments, `/*!...*/` bodies, Postgres `$$` bodies and `E'...'`, and SQLite `[...]`.
3. `select 'a` shows `'a` in the string colour and no `Error` role; the same for `/* x`, `$$ x` and (MySQL) `"a`.
4. A backslash command and a MySQL `DELIMITER` line show the command word in the `Header` role and the rest plain; an open quote on a meta line does not colour the next line.
5. A three-line buffer with a multi-line comment returns three lines, each balanced, and `repl` can draw each line after a prompt with no colour leak.
6. An all-empty theme returns the same string (same data pointer) for a clean source.
7. Sources with ESC, CSI, OSC+BEL, CR, NUL and invalid UTF-8 produce no control byte except the module's own escapes and `\n`, `\t`.
8. A 10 KB buffer highlights in under 5 ms in CI; a source over 256 KiB returns unstyled.
9. `FuzzHighlight` runs 60 s with no panic and no property failure; coverage of `internal/highlight` is at least 85%.

## Spikes (block implementation)

1. **Sentinel probe under lipgloss v2:** `style.Render("x")` yields a stable `prefix + "x" + suffix` for foreground, bold, italic and underline styles built by `tui.NewTheme` from chroma styles; the escapes use full colour; and the colour profile downsampling (16 and 256 colours, `NO_COLOR`) is applied by Bubble Tea's output writer to a string that already carries escapes. If it is not, the probe must run under the program's profile and `New` needs it as an input (an Open Question for `tui`).
2. **Escapes through the inline renderer:** a string with prefixes and suffixes inside a Bubble Tea v2 `View` keeps its columns right (the renderer treats escapes as zero-width), on Linux, macOS and Windows Terminal. Shares `SPEC-repl.md` spike 1.
3. **Splitter contract for meta lines:** confirm that `Stmt.Meta`, `Start` and `End` give the exact line range (sqllex rule 4, already amended).

## Spike results (T49, 2026-12-09)

1. **Sentinel probe: holds.**
   - Under lipgloss v2, `Render("x")` gives a stable `prefix + "x" + suffix` in full 24-bit colour, for example `\x1b[38;2;102;217;239m` and `\x1b[m`. Bold shows as `\x1b[1;38;2;...m`.
   - With `none`, every role is empty except `Header`, which is bold.
   - Bubble Tea v2.2's cursed renderer parses the View into cells and applies the terminal's colour profile (`setColorProfile`), so downsampling happens downstream. `New` needs no profile.
   - A style that pads (`Width`) is detected as not being a plain wrap and is left unstyled.
2. **Escapes through the inline renderer:** covered by T41's spike 1.
3. **Splitter meta ranges: holds.** `Stmt.Start` and `End` are exactly the command text: no leading spaces, no trailing newline. That is true for `\dt`, `  \d+ t`, `\d 'it`, and MySQL `DELIMITER //`.
   - A lone `\g` line is a meta statement for the splitter, so it takes `Header`.
   - `select 1\G` is not a meta statement and stays plain.

## Benchmark results (T50, 2026-12-09)

`BenchmarkHighlight10KB` (monokai, PostgreSQL, mixed statements, strings, comments and `\dt` lines) runs at **0.48 ms/op** on an AMD Ryzen 7 8745H, so the 5 ms gate passes with a wide margin. It costs 613 KB and about 5,300 allocations per call.

- Most of that comes from `sqllex.Tokenize`. It runs once per gap between meta lines, as specified, and the sample has a meta line every 4 lines.
- The rest is the splitter pass and the builder growing.
- The "bounded allocations" target was therefore met only per gap, not per call (fixed in the Q13 update below).
- `TestHighlightSpeed` enforces the gate, with 3x slack when `CI` is set. It is skipped under `-race` and `-short`.
- `FuzzHighlight` ran for 60 s clean.

**Q13 update (2026-12-09).** Tokens are streamed (`sqllex.Tokens`), the meta pass uses `NewStringSplitter`, and `IsKeyword` no longer upper-cases each word: **0.25 ms/op, 116 KB and 431 allocations per call** (from 0.48 ms, 613 KB, 5,272). What remains is mostly the output builder. `TestHighlightAllocs` bounds a 10 KB call at 1,000 allocations. The shortcut above is closed.

## Decisions

- **REPL input only in v1.** No second consumer.
- **Prefix and suffix probed once from lipgloss styles**, never `Render` on user text. Reasons: speed, and `Render` rewrites tabs and can pad or wrap.
- **Open string or comment is shown as a string or comment, not as an error.** The user is mid-typing, and `repl` already continues the line.
- **Identifiers, operators, punctuation, parameters and quoted identifiers are unstyled.** Keeps the screen quiet and needs no new Theme role.
- **Meta lines take the `Header` role** (bold keyword colour) for the command word, and the rest of the line is plain.
- **Control characters are replaced, not passed through,** for display only, by one function, `tui.ShowControls`, used by the highlighter and by `repl`. The buffer keeps what was typed; a highlighter that passed raw bytes would let pasted text drive the terminal.
- **An all-empty theme returns the input.** It costs one byte scan. `none` and `NO_COLOR` give no colour but keep bold and underline, so they are not that case.
- **Dialect is fixed per `Highlighter`;** `cmd/dbcli` builds a new one with each `Backend`.
- **Meta lines come from `sqllex.Splitter`**, not from `\` token shapes, so the rule lives in one place.
- **No `DELIMITER` state, no cache, 256 KiB cap** in v1 (shortcuts above).

## Required amendments to other specs

Applied by the spec merge:

1. **`SPEC-repl.md`**: the editor-sanitizing amendment is replaced by the display-only wording above. The buffer keeps typed text (CRLF and lone CR become LF on paste, tabs stay); `repl` draws through `tui.ShowControls`, renders a tab at width 4 with matching cursor maths, and its highlighter test is `stripANSI(Highlight(src)) == tui.ShowControls(src)`.
2. **`SPEC-sqllex.md`**: `\` is its own `Op` token (applied); meta detection here uses `Splitter` and `Stmt.Meta` instead.
3. **`SPEC-tui.md`**: adds `ShowControls`; `none` gives no colour but keeps bold and underline, and `NO_COLOR` behaves as `none`.
4. **`SPEC.md`**: capability map unchanged (`sqllex, tui`).

## Open Questions

None. All were answered with the recommended option on 2026-12-09: open string or comment in its own colour, never red; meta command word in `Header`, rest plain; identifiers and operators unstyled; 256 KiB cap with unstyled fallback; tab display width 4.
