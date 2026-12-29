# Busy spinner sits in the sidebar bottom instead of just above the input bar

**Observed.** The animated TUI spinner (`#gchat-status-spinner`) rendered inside
the sidebar bottom status block next to the `Idle`/`Busy` pill, far away from
the input composer, and showed no `StatusMsg` activity text next to it.

**Expected.** Like in the TUI, the spinner and its current status text render
on one dedicated line directly above the input bar (`#gchat-composer` input
box), animating the server's exact spinner frames while busy and resting blank
(without making the input jump) when idle.

**Review.** `buildTopbar` in `internal/webui/assets/chat-ui.js` created
`spinnerFrame` (`#gchat-status-spinner`) and `statusPill`
(`#gchat-status-pill`, showing `Idle`/`Busy` or `command_busy_label`) and
appended both to sidebar `g2` (`.gchat-sidebar-controls-section`). `buildComposer`
placed `#gchat-status-bar` first in `#gchat-composer-region` and then `#gchat-composer`
(`.gchat-composer-wrap`, which had no `id`), with nothing between them.
`syncSpinnerAnim` animated only the glyph span and `renderTopbar` wrote
`statusPill` text instead of rendering a TUI `StatusMsg` line. On the wire both
inputs already exist: `state.spinner` (`active`, `interval`, `frames`) mirrors
`StatusMsg` visibility/frames, and `status.command_busy_label` is populated from
`subs.statusMsg.Text()` in `buildStatusView` (`internal/app/chat_serialize.go`).

**Fix plan.** Build `#gchat-spinner-line` via `buildSpinnerLine(region)` inside
`#gchat-composer-region` right after `buildStatusBar(region)` (keeping
`statusBar` as `region.children[0]`) and immediately before the composer wrapper
(given `id="gchat-composer"`, class `.gchat-composer` unchanged). Inside it place
`#gchat-status-spinner` (textContent strictly the current frame while
`spinner.active`, `""` when inactive) and sibling `#gchat-spinner-text` (TUI
`StatusMsg.Text()` = `status.command_busy_label` while active/busy, `"Stopping…"`
while stopping, `""` when idle). Store both on `topbarRefs` (`spinnerFrame`,
`spinnerText`). Remove spinner and `Idle`/`Busy` pill from sidebar `g2` and drop
`statusPill` from `topbarRefs` and `renderTopbar`. Give `#gchat-spinner-line`
fixed 20px height/min-height, muted mono font and `nowrap` overflow in
`chat.css` so idle renders reserve a blank line and the input never jumps.

**Tests.** New `internal/webui/chat_client_composer_spinner_test.go` adds
`TestSpinnerRendersJustAboveComposerInput` (placement as direct child of
`#gchat-composer-region` with `statusBar` still `children[0]`, immediately before
`#gchat-composer`, absent from sidebar/topbar, `#gchat-status-pill` retired, exact
frame cycling on `__advance`, `command_busy_label` updates including while the
frame timer is already armed, `"Stopping…"` on `status.stopping`, blank on idle,
and stable adjacency when a `composer_prompt` banner appears) and
`TestSpinnerLineCSSReservesStableHeight` (20px height/min-height, nowrap, mono,
muted color CSS rule). Existing `chat_client_spinner_test.go`,
`chat_client_status_bar_test.go` (`TestStatusBarMountsInComposerRegion`), and
`TestComposerPromptBannerAndEscPriority` pass unchanged. Both new tests were
verified RED before the fix (`missing #gchat-spinner-line` and missing CSS rule)
and GREEN after.

**Validation.**
- `go test -count=1 -timeout 60s ./internal/webui -run 'TestSpinnerRendersJustAboveComposerInput|TestSpinnerLineCSSReservesStableHeight'`
  → failed before fix (`missing #gchat-spinner-line`, `missing .gchat-spinner-line rule`), passed after.
- `go test -count=1 -timeout 60s ./internal/webui -run 'Spinner|StatusBar|ComposerPromptBanner'`
  → exercised spinner cycle, text, and prompt banner interactions.
- `go test -count=1 -timeout 180s ./internal/webui` → `ok github.com/pijalu/goa/internal/webui 8.343s`.
- `go vet ./...` and `go vet -tags e2e ./e2e/chatplane` → exit 0.
- Real headless Chromium during a running `W5-SLOW` turn:
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-webui-chrome go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUISpinnerLineAboveComposerDuringTurn'`
  → `ok github.com/pijalu/goa/e2e/chatplane 15.093s`. Browser assertions
  confirmed the active frame belongs to `state.spinner.frames`, `#gchat-spinner-text`
  shows the server's `StatusMsg` text (`Answering...`), `#gchat-spinner-line`
  sits directly above `#gchat-composer` (below `#gchat-status-bar`) at ~20px
  height, and composer `top` is unchanged (≤1px tolerance) idle→busy→idle.
  Inspected `/tmp/goa-e2e-webui-chrome/chatplane/screenshots/spinner-line-busy.png`
  and `spinner-line-idle.png` visually (`○ Answering...` right above the input
  box; no spinner or `Idle`/`Busy` pill in sidebar). `ps` confirmed zero leftover
  `goa server` / Chromium processes after the run.

**Resolution.** Replaced the sidebar spinner + `Idle`/`Busy` pill with a
dedicated TUI `StatusMsg`-parity line above the input box. `buildTopbar` no
longer creates `spinnerFrame` or `statusPill` (and `topbarRefs` drops
`statusPill`, initializing `spinnerFrame`/`spinnerText` for `buildSpinnerLine`
to fill). `buildSpinnerLine` creates `#gchat-spinner-line` with
`#gchat-status-spinner` and `#gchat-spinner-text`, and `buildComposer` inserts
it immediately before `wrap` (now carrying `id="gchat-composer"` alongside its
existing classes). `spinnerActivityText` computes the status text (`Stopping…`
when `status.stopping` or local stop pending while busy/active,
`command_busy_label` while spinner/busy active, empty when idle);
`syncSpinnerText` refreshes `#gchat-spinner-text` on every `syncSpinnerAnim`
call (so label updates apply even when the frame timer is already running) and
on `syncSendButtonState`. `chat.css` styles `.gchat-spinner-line` as a 20px-high
nowrap muted mono flex row and keeps `.gchat-status-spinner` fixed-width for
non-jittering frames; `docs/WEBUI.md` documents the new line.

Tests:
- `internal/webui/chat_client_composer_spinner_test.go` (`TestSpinnerRendersJustAboveComposerInput` — new, `TestSpinnerLineCSSReservesStableHeight` — new).
- `e2e/chatplane/webui_spinner_line_test.go` (`TestWebUISpinnerLineAboveComposerDuringTurn` — new real-browser check).
- Verified unchanged green: `internal/webui/chat_client_spinner_test.go` (`TestSpinnerOpMirrorsAndAnimates`, `TestSpinnerSnapshotSeedsState`), `internal/webui/chat_client_status_bar_test.go` (`TestStatusBarMountsInComposerRegion`), `internal/webui/chat_client_modal_test.go` (`TestComposerPromptBannerAndEscPriority`).
