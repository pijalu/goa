<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: transcript blanks below the content until a resize

Closed 2026-12-07. Reported as: "sometimes a screen will blank" — the transcript
renders its surviving lines at the top of the screen, a block of blank rows
follows them, the pinned chrome stays at the bottom, and a terminal resize brings
the missing rows back.

## Observed and expected behavior

After the canvas shrinks mid-session (a tool widget finalizing into its summary
view, a thinking block re-rendering shorter, a stream-retry retraction, a message
edited down) the transcript region showed only the surviving rows from the
canvas tail at the top of the screen, followed by blank filler rows down to the
pinned chrome band. Nothing repainted those rows until a width resize re-anchored
the window. Expected: the transcript window stays full, bottom-anchored, showing
the surviving tail; old rows stay in terminal scrollback.

## Root cause

The compositor clamps the viewport top to the scrollback watermark
(`windowTop`) so a canvas row already emitted into terminal scrollback is never
repainted. A shrink that is smaller than the transcript window height puts the
natural bottom anchor *below* the watermark: the clamped mapping exposes canvas
rows `[scrollTop, contentEnd)` only, and the remaining window rows have no
canvas row (`windowMapping.canvasRow` → `!ok`), so they are painted as blank
filler. The watermark never moves backward, so no later frame recovers it.

Only the extreme form — a shrink beyond the window height, where the window
holds no transcript row at all — was recovered (`windowBlackedOut` →
`recoverBlackout`). The partial form had no detection at all.

The partial form is exactly the reported shape: content at the top, blank block
below it, chrome pinned; recovers only on a width resize (which resets the
scrollback and re-anchors at the natural bottom).

## Fix

`tui/compositor_blackout.go`: `windowCollapsed` generalizes `windowBlackedOut`
(the latter folded in): the frame is collapsed when the watermark clamp hides
transcript rows the natural bottom anchor would show (clamped
`transcriptRows()` < natural `transcriptRows()`).

Recovery keeps the existing transient-vs-settled discriminator — a single
collapsed frame is still painted as-is (a transient shrink must clear the rows it
deleted), and only a repeat triggers `recoverBlackout` (one scrollback wipe +
re-emit, so nothing is duplicated). Two supporting changes:

- `blackoutSettled` now compares the TRANSCRIPT rows only (`transcriptRowsOf`),
  so an animating chrome band (status spinner, elapsed time) cannot keep a
  settled collapse from settling forever.
- `RecoveryPending()` reports that a collapsed frame was deferred; the TUI render
  loop (which renders on mutation only) requests one follow-up frame after
  `Render`. Without it an app that goes idle right after the shrink never
  produces the second identical frame the settle check needs — the reported
  "blank until resize".

`drawWindowResetScrollback` now anchors `vt` at the mapping's natural top
(`newWindowMapping(..., 0).top`) instead of `canvasLen-height`, matching the top
the reset repaint uses, so the collapse cannot be re-detected every frame in the
overfull-chrome geometry.

## Regression coverage and terminal validation

- `tui/compositor_partial_collapse_test.go`:
  `TestCompositor_PartialShrinkKeepsWindowFull` (fails before the fix: 3 blank
  filler rows below `row-112..116`), `TestCompositor_PartialShrinkTransientNoResetStorm`
  (no scrollback wipe on the transient frame, at most one deferred resync),
  `TestCompositor_PartialShrinkRequestsFollowUpFrame`,
  `TestCompositor_PartialShrinkRecoversWithTickingChrome`, and the end-to-end
  `TestTUI_CollapsedWindowRecoversWithoutResize` (real `TUI`, 40 rows streamed,
  3 retracted, no resize — fails without the follow-up wiring).
- Gates: `go vet ./...`, `staticcheck ./tui/`, `gocognit -over 15`,
  `gocyclo -over 12` clean; `go test -count=1 -race ./tui/` green (14.5s);
  `./tui/... ./internal/attach/ ./internal/webui/ ./core/` green.
