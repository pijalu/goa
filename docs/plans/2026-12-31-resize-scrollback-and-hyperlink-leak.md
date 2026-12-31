# Fix plan — resize scroll anchoring and the margin hyperlink leak

Branch: `fix/bugs-20261231`. Two items: the reported "resizing when scrolling
still scrolls back to the top", and the diagnostics line still painted over the
input bar in a live session.

## B1 — a width resize throws a scrolled-up viewport back to the top

**Observed.** With the transcript scrolled up in the terminal's scrollback,
resizing the window makes the view land on the oldest rows of the conversation.

**Root cause.** `Compositor.classifyFrame` routes any WIDTH change to
`frameGeometryReset`, which called `drawWindowResetScrollback`: it emitted
`\x1b[2J\x1b[H\x1b[3J` (erase screen + erase scrollback), reset the watermark and
re-emitted the whole transcript at the new width. A terminal has no way to keep
a scroll offset in a history that was just erased: it clamps the viewport to the
top of the freshly written scrollback, which is the top of the conversation.
The code already documents this hazard for the mid-transcript resync path
(`tui/compositor_frame.go`, "repeated \x1b[3J wipes that yanked the terminal
viewport"); the width-change path was still doing it on every resize step.

**Change.** `Compositor.drawWindowResized` (new, `tui/compositor_frame.go`):
re-anchor the watermark at the natural top of the new geometry
(`newWindowMapping(len(canvas), height, c.chromeH, 0).top`) and let `drawWindow`
repaint every screen row in place — no `\x1b[2J`, no `\x1b[3J`, no re-emit.
Rows already in the terminal's scrollback keep their text; a reflowing terminal
re-wraps them at the new width by itself. `drawWindowResetScrollback` keeps its
role for a genuine scrollback *divergence* (mid-transcript identity change),
where wiping is the only exact sync.

**Tests.**
- `tui/compositor_resize_scroll_preserve_test.go`
  (`TestCompositor_WidthResizePreservesTerminalScrollback`) — the resize frame
  carries no `\x1b[3J` / `\x1b[2J`, adds no line-feed rows, and an emulator that
  keeps the session's scrollback still holds the oldest row plus the tail on
  screen. RED before the fix (the old frame emitted `2J`/`3J` plus 25 re-emitted
  rows).
- `TestCompositor_ResizeThenGrowthEmitsOnlyNewHistoryRows` — pins the seam: the
  next two scrolled-off rows land in history exactly once and the boundary row
  is not repeated.
- `TestCompositor_WidthResizeResetsScrollback` (`tui/compositor_test.go`) and
  `TestCompositor_ResizeKeepsHistoryInTerminalScrollback`
  (`tui/compositor_resize_emulator_test.go`) rewritten from the old
  "must wipe and re-emit" contract to "repaint in place, keep history".

**Validation.** `go test ./tui` (only the two pre-existing
`TestWarmTranscriptRange*` failures, identical on `main`).

## B2 — a hyperlink truncated at the right margin leaks into the next rows

**Observed.** After fixing B1 the `styled-stream-resize` parity golden failed:
every cell of the row painted right after the resize carried
`link=https://goa.dev`.

**Root cause.** `writeRowText` (`tui/compositor_rowdiff.go`) reaps an open *SGR*
pen by appending `ansi.Reset`, but an OSC-8 link target is terminal state, not
an SGR attribute: `\x1b[0m` does not close it. A canvas row whose link text is
cut by the terminal width therefore left the link open, and the next row's cells
were painted as links until some later row emitted its own closing sequence.
The old width-resize path masked it because it re-emitted the untruncated rows.

**Change.** `internal/ansi/hyperlink.go`: `HyperlinkClose` and
`LeavesHyperlinkOpen(s)` (last terminated OSC-8 target in `s` non-empty).
`writeRowText` appends the close when the truncated row leaves a link open.

**Tests.**
- `internal/ansi/hyperlink_test.go` — `TestLeavesHyperlinkOpen`, table-driven
  (BEL and ST terminators, reopen, unterminated OSC, empty target).
- `tui/compositor_row_hyperlink_test.go` —
  `TestWriteRowTextClosesDanglingHyperlink` and
  `TestCompositor_TruncatedLinkDoesNotTintNextRow` (frame level, emulator cell
  attributes). Both RED without the `writeRowText` change.

**Validation.** `go test ./internal/ansi ./tui`, plus the restored
`TestParity_ScriptedSessionMatchesGolden/styled-stream-resize`.

## B3 — "errors still show up in the input bar" (no defect on this branch)

The reported line was
`goa/protocol: 2026/12/31 20:17:50 max_tokens=384000 (…)` — a
`log.LstdFlags` timestamp inside the message. `protocolLogf` has had no
timestamp since `591e1d0d` (B4 of the export fix batch routed every diagnostic
through `internal/diag`, which writes to the session log file or discards).
The timestamp proves the running binary predates that commit: all four live
`goa.exe` processes were started from `C:\Users\asicalug\projects\goa\goa.exe`,
built from `99610552` (an ancestor of this branch, before B1/B2/B4). No code
change; the fixed binary is the one installed from this branch
(`go install ./cmd/goa` → `%GOPATH%\bin\goa.exe`).

## Result

Executed on `fix/bugs-20261231`; bug records archived in
`docs/archive/bugs-20261231-resize-scrollback.md`. Commits:

1. `fix(tui): a width resize repaints the window instead of erasing scrollback`
2. `fix(tui,ansi): close a hyperlink truncated at the right margin`
3. `docs(tui): record the resize scrollback and margin hyperlink fixes`

Validation (Windows host, CGO_ENABLED=0 — `-race` unavailable):

- `go vet ./...` — clean.
- `go test ./tui` — only the two pre-existing `TestWarmTranscriptRange*`
  failures (identical on `main`).
- `go test ./internal/ansi` — green.
- `staticcheck`, `gocognit`, `gocyclo` are not installed on this host; the change
  adds one 2-line helper and one `if` to an existing row writer.
