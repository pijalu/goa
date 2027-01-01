# Archived bugs — resize scrollback anchoring and the margin hyperlink leak

Closed 2026-12-31 on branch `fix/bugs-20261231`. Plan:
`docs/plans/2026-12-31-resize-scrollback-and-hyperlink-leak.md`.

## B1 — a width resize throws a scrolled-up viewport back to the top

**Reported.** "resizing when scrolling still scrolls back to the top" — with the
transcript scrolled up in the terminal scrollback, resizing the window lands the
view on the oldest rows.

**Root cause.** `Compositor.classifyFrame` sent every WIDTH change to
`frameGeometryReset` → `drawWindowResetScrollback`, which emitted
`\x1b[2J\x1b[H\x1b[3J` (screen + scrollback erase), reset the watermark and
re-emitted the whole transcript. A terminal cannot hold a scroll offset in a
history that was just erased — it clamps the viewport to the top of the freshly
written scrollback, i.e. the top of the conversation. The same hazard was
already documented for the mid-transcript resync path in
`tui/compositor_frame.go`; the width-change path still did it on every resize
step (a live drag fires many).

**Fix.** New `Compositor.drawWindowResized` (`tui/compositor_frame.go`):
re-anchor the watermark at the natural top of the new geometry
(`newWindowMapping(len(canvas), height, c.chromeH, 0).top`) and `drawWindow`
repainting every screen row in place — no `2J`, no `3J`, no re-emit. History
rows stay in the terminal; a reflowing terminal re-wraps them at the new width.
`drawWindowResetScrollback` remains for a genuine scrollback divergence
(mid-transcript identity change) where wiping is the only exact sync.
`tui/compositor_scene.go` keeps materializing the full canvas on a width change
(needed for the next frame's canvas diff) with an updated comment.

**Tests.**
- `tui/compositor_resize_scroll_preserve_test.go`:
  `TestCompositor_WidthResizePreservesTerminalScrollback` (no `3J`/`2J`, no
  line-feed rows, one emulator carries the history through the resize),
  `TestCompositor_ResizeThenGrowthEmitsOnlyNewHistoryRows` (seam: the next two
  scrolled-off rows land in history once, boundary row not repeated).
- `tui/compositor_test.go`: `TestCompositor_WidthResizeResetsScrollback`
  rewritten to the new contract (10 visible rows repainted in place).
- `tui/compositor_resize_emulator_test.go`:
  `TestCompositor_ResizeKeepsHistoryInTerminalScrollback` (renamed from the old
  re-emit contract; one emulator, history reachable, tail on screen).

**Residual risk.** A terminal that does not reflow saved lines keeps its history
at the old width; rows the app never emitted before the resize are covered by
that reflow, not re-emitted. `-race` cannot run on this host (CGO_ENABLED=0).

## B2 — a hyperlink truncated at the right margin leaks into the next rows

**Observed.** After B1, `TestParity_ScriptedSessionMatchesGolden/styled-stream-resize`
showed `link=https://goa.dev` on every cell of the row painted right after the
resize.

**Root cause.** `writeRowText` (`tui/compositor_rowdiff.go`) closes an open SGR
pen with `ansi.Reset`, but an OSC-8 link target is terminal state, not an SGR
attribute — `\x1b[0m` does not close it. A row cut at the terminal width inside
its link text left the link open, so the following rows rendered as links until
a later row emitted a closing sequence. The old width-resize path masked it by
re-emitting untruncated rows.

**Fix.** `internal/ansi/hyperlink.go`: `HyperlinkClose`, `LeavesHyperlinkOpen`;
`writeRowText` appends the close when a truncated row leaves a link open.

**Tests.** `internal/ansi/hyperlink_test.go` (`TestLeavesHyperlinkOpen`) and
`tui/compositor_row_hyperlink_test.go`
(`TestWriteRowTextClosesDanglingHyperlink`,
`TestCompositor_TruncatedLinkDoesNotTintNextRow`) — both RED without the
`writeRowText` change.

## B3 — "errors still show up in the input bar" (not a defect)

Reported line: `goa/protocol: 2026/12/31 20:17:50 max_tokens=384000 (…)`, with a
`log.LstdFlags` timestamp inside the message. `protocolLogf` has been
timestamp-free since `591e1d0d`, which routed all diagnostics through
`internal/diag` (session log file, or discarded while the TUI owns the
terminal). The timestamp proves the running process predates that commit: the
four live `goa.exe` processes were started from
`C:\Users\asicalug\projects\goa\goa.exe`, built from `99610552`, an ancestor of
this branch. No code change; the fixed binary is `%GOPATH%\bin\goa.exe`
(`go install ./cmd/goa` from this branch), now first on the user PATH.
