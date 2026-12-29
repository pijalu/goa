<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: Console / Terminal WebUI planes — band-only console grid, live caret, scrollable terminal

Closed 2026-12-27. Moved from `bugs.md` (items 4, 5, 7 of the 2026-12-27 review
pass). The three items shared one review but had two distinct root causes; all
three are now covered by unit tests (goja DOM stub) and headless-Chromium e2e
tests.

Note on reaching the surfaces: the WebUI surface is chosen only at server start
(`--server-ui blocks|cells|chat`, commit `d1b23a7a`), so the review's `?ui=`
probes cannot switch a running server any more. The tests therefore start the
console/terminal servers directly (`--server-ui blocks` / `--server-ui cells`).

## 4. Console and Terminal show the same thing

- Observed: the Console page rendered `#blocks` with the conversation **and**
  `#rows` holding the whole 53-row TUI screen (mascot banner); the Terminal page
  rendered the identical 53-row grid. Both surfaces looked like the same
  terminal mirror.
- Expected: Console = conversation as HTML flow (`#blocks`) with only a bottom
  chrome band in `#grid`; Terminal = the live cell grid with scrollback.
- Root cause: `internal/webui/assets/app.js` materialized **every** row of the
  grid model into `#rows` (`applyRow` / `resizeRows` appended a `div` per model
  row) and the blocks plane merely clipped the box with CSS. The server side was
  already correct — the blocks plane ships band patches only
  (`tui/blocks_band_window.go`, `Compositor.renderBlocksBandWindow`).
- Implemented fix (`internal/webui/assets/app.js`): an explicit band window.
  `renderedTop` / `renderedCount` record which model rows `#rows` currently
  materializes; `bandTop()` / `bandCount()` derive the window (`blocks`: the last
  `bandChrome` rows; `cells`: the whole screen from row 0); `syncRows()`
  reconciles the DOM with the window and repaints only when the window moved;
  `paintRow()` holds the row-painting primitive. `applyRow` now caches runs in
  the model and paints only rows inside the window (a patch above the band is
  model-only, never silently painted into the band's rows). `resizeRows` resizes
  the model then calls `syncRows()`. `onFrame` applies the band state (chrome /
  overlay / blocks) **before** the row geometry so a band resize lays rows out
  against the new height. `placeCaret` and `deleteSelectedRange` map the cursor
  through `renderedTop` / `renderedCount`.

## 5. Console / Terminal show no active cursor

- Observed: cells page `#caret.hidden === true`; the attach frame carried
  `cur={R:49 C:0 V:false}` on both planes.
- Expected: both surfaces show the active caret at the engine cursor cell, on the
  input line, following what is typed.
- Root cause: `tui/tui.go` `ensureTerminalStartedOnLoop` called
  `t.terminal.HideCursor()` on **every** `EnsureRenderLoop`, not just the first
  start. The lazily started legacy plane's `EnsureRenderLoop` therefore re-hid
  the cursor after the compositor had already emitted `\x1b[?25h`, leaving the
  compositor's belief (`cursorVisible = true`, so it never re-emits the show
  sequence) permanently desynced from the terminal's actual DECTCEM state.
- Implemented fix (`tui/tui.go`): `HideCursor()` is now inside the
  `if !alreadyStarted` branch — it runs once, when the terminal is first
  started, never again on subsequent `EnsureRenderLoop` calls.

## 7. Terminal cannot scroll

- Observed: on the review's probe, cells page `#screen.scrollHeight ==
  clientHeight` (876), `#scrollback` had 0 children, `scrollTop = 200` stayed 0.
- Root cause: no product bug. `#scrollback` receives rows only once output
  overflows the live screen; the probe sent two short prompts on a 53-row screen,
  so nothing had scrolled off yet. With `/help` (long output) the transcript
  fills, `scrollHeight` exceeds `clientHeight`, and a `scrollTop` write sticks.
- Coverage added so the behaviour cannot silently regress: the e2e test drives
  `/help` plus two prompts, then asserts `#scrollback` children > 0,
  `scrollHeight > clientHeight`, and that `scrollTop = 120` and `scrollTop = 0`
  both stick (a re-render must not snap the view back — `followTail` detaches on
  a user scroll).

## Tests

- `tui/cursor_ensure_render_loop_test.go` — `TestEnsureRenderLoopKeepsCursorVisible`:
  a terminal stub parses `\x1b[?25h` / `\x1b[?25l` from `Write` and counts
  `HideCursor`; asserts the cursor is shown after `EnsureRenderLoop` and that a
  second `EnsureRenderLoop` does not re-hide it. RED before the fix
  (`HideCursor calls 1 -> 2`), GREEN after.
- `internal/webui/client_band_window_test.go` (goja DOM stub) —
  `TestClientJS_BlocksPlaneMaterializesOnlyTheChromeBand` (24-row screen, chrome
  6 → `#rows` has 6 children holding band rows 18..23, an above-band patch is not
  painted, caret top 32px / left 24px, caret hidden for a cursor above the band),
  `TestClientJS_BlocksPlaneBandFollowsOverlayWindow` (chrome 6 → 8 → 6),
  `TestClientJS_BlocksPlaneRowsNeverExceedTheBand`,
  `TestClientJS_CellsPlaneKeepsTheWholeScreen` (24 rows, mascot at row 0, caret
  top 328px). RED against the previous `app.js` (`#rows children = 24, want 6`).
- `e2e/chatplane/console_plane_test.go` (headless Chromium, real `goa server`) —
  `TestConsolePlaneBlocksShowsConversationInBlocksWithBandOnlyGrid` (bug 4:
  `#rows` == `--chrome`, no `▄▄` mascot, `#grid` height == chrome × cell-h + pad,
  one prompt lands in `#blocks` and never in `#grid`),
  `TestConsolePlaneCursorVisibleOnInputLine` (bugs 5, blocks + cells subtests:
  caret not hidden at boot or after typing, `left` == pad + 3 × cell-w,
  `top` == the input row's index × cell-h (+ pad on cells)),
  `TestTerminalPlaneShowsLiveGridWithScrollingScrollback` (bugs 4 + 7: `#rows` ==
  `floor((clientHeight - 2·pad) / cell-h)`, mascot present, `/help` + two
  prompts, `#scrollback` > 0 children, `scrollHeight > clientHeight`,
  `scrollTop` writes stick).

## Validation evidence

- RED before the product fixes, with a real browser:
  - `internal/webui/assets/app.js` reverted to HEAD:
    `console_plane_test.go:180: #rows holds 53 rows, want the chrome band height 6`.
  - `tui/tui.go` reverted to HEAD: `caret is hidden at boot on the blocks plane`
    and `caret is hidden at boot on the cells plane`.
- GREEN: `go test -count=1 -tags=e2e -timeout 420s ./e2e/chatplane -run
  'TestConsolePlane|TestTerminalPlane' -v` → all three tests (four subtests)
  PASS, `final_ps_leaked_processes=0`.
- Verify command: `go vet ./internal/webui/... ./internal/app/... && go test
  -count=1 -race -timeout 180s ./internal/webui/... ./internal/app && go test
  -count=1 -tags=e2e -timeout 300s ./e2e/chatplane` → exit 0 (`internal/webui`
  41.1s, `internal/webui/chat` 2.8s, `internal/webui/supervisor` 4.5s,
  `internal/app` 52.0s, `e2e/chatplane` 199.4s).
- `go test -count=1 -race -timeout 180s ./tui/...` → exit 0.
- Gates run separately: `go vet ./...` exit 0; `staticcheck ./...` reports only
  pre-existing findings in untouched files (`core/sessionstore_meta_test.go`,
  `internal/webui/chat/*`, `internal/webui/chat_phase3_test.go`);
  `gocognit -over 15` and `gocyclo -over 12` report nothing in any file added or
  modified here (my new tests were decomposed into behavior-named helpers —
  `assertBandOnlyGrid`, `assertCaretFollowsInputLine`,
  `assertCellsGridIsWholeScreen`, `assertScrollbackScrolls`, `consoleRun`,
  `waitReply` — after the first draft tripped the gates).
- Stale CSS comments describing `#rows` as holding the whole screen clipped by
  CSS were replaced with the band-window model
  (`internal/webui/assets/app.css`, blocks `.grid` rule).
