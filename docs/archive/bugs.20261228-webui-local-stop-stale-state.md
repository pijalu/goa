# Local stop (`turn.cancel`) writes `stoppingLocal` onto stale pre-send state so Stop feedback and Escape dedup never engage

**Observed.** Clicking the composer Stop button (`requestStopTurn`) or pressing
Escape in a busy composer sent `turn.cancel`, but `GoaChat.getState().stoppingLocal`
stayed `false` and the Stop button did not switch to its disabled
`Stopping generation` state until server status arrived. Pressing Escape or
Stop again before `status.stopping` arrived dispatched additional `turn.cancel`
actions. Discovered while verifying `stoppingLocal` text on the new composer
spinner line, and confirmed by two failing goja regression tests.

**Expected.** Immediately after a local `turn.cancel` is dispatched, live
`getState().stoppingLocal` is `true`, the Stop button shows disabled
`Stopping generation` feedback, `#gchat-spinner-text` shows `Stopping…`, and
repeated Stop requests or Escape presses while stopping is pending do not send
duplicate `turn.cancel` actions.

**Review.** `sendAction` (`internal/webui/assets/chat.js` `sendAction`, around
`var next = cloneState(state)` → `setState(next)` → `requestRender()` → `return id`)
clones controller state and replaces the closed-over `state` reference via
`setState(next)` BEFORE returning the action id. Both `requestStopTurn`
(`chat-ui.js`) and the Escape `turn.cancel` branch of `handleGlobalKeydown`
captured `st = getState()` BEFORE calling `sendAction`, then executed
`if (aid) { st.stoppingLocal = true; syncSendButtonState(); }` — mutating the
orphaned pre-clone object while `getState()` returned the fresh `next` clone
whose `stoppingLocal` was still `false`. In addition, the Escape guard checked
only `status.busy && !status.stopping` without `!st.stoppingLocal` (despite its
comment and unit-test comment citing `stoppingLocal` dedup), so Escape never
deduplicated even once `stoppingLocal` was set correctly.

**Fix plan.** Add `markStoppingLocal()` in `chat-ui.js` that reads live
`getState()` AFTER `sendAction` returns and sets `stoppingLocal = true` on that
current object (same direct-state update pattern as `setConnStatus`), and call
it from both `requestStopTurn` and the Escape stop branch before
`syncSendButtonState()`. Add `!st.stoppingLocal` to both `requestStopTurn` and
the Escape `turn.cancel` guard so repeated triggers while stopping are pending
are deduplicated locally. Do not touch `sendAction` or server protocol.

**Tests.** New `internal/webui/chat_client_local_stop_test.go` with:
- `TestLocalStopMarksLiveStateAndShowsStoppingFeedback` (busy turn →
  `requestStopTurn()` returns action id, one `turn.cancel`, live `stoppingLocal`
  `true`, Stop button `aria-label="Stopping generation"` and `disabled`/
  `aria-disabled="true"`, `#gchat-spinner-text` `Stopping…`, second
  `requestStopTurn()` deduplicated, and `stoppingLocal` + spinner text clear on
  turn finish / idle status).
- `TestBusyComposerEscapeDedupsLocalStopCancel` (busy focused composer, first
  Escape `preventDefault` and sends one `turn.cancel` with live
  `stoppingLocal=true`, second Escape before server `status.stopping` sends no
  additional `turn.cancel`).

**Validation.**
- Before fix:
  `go test -count=1 -timeout 60s ./internal/webui -run 'TestLocalStopMarksLiveStateAndShowsStoppingFeedback|TestBusyComposerEscapeDedupsLocalStopCancel'`
  → both FAIL: `live state stoppingLocal must be true after requestStopTurn`
  and `first Escape must set live stoppingLocal=true`.
- After fix:
  `go test -count=1 -timeout 180s ./internal/webui` →
  `ok github.com/pijalu/goa/internal/webui 8.646s` (both new tests green plus all
  existing suites including `chat_client_ui_test.go` Escape `turn.cancel`
  routing and `chat_client_composer_spinner_test.go`).

**Resolution.** Added `markStoppingLocal()` next to `requestStopTurn` in
`chat-ui.js` so `stoppingLocal` is written onto the live post-`sendAction` state
object; replaced both stale `st.stoppingLocal = true` writes (in
`requestStopTurn` and in `handleGlobalKeydown`'s Escape branch) with calls to
`markStoppingLocal()` after `aid` succeeds, and added `!st.stoppingLocal` to both
guards (`requestStopTurn` early-return and Escape `status.busy && !status.stopping`
condition). Local stop now immediately locks the Stop button, shows
`Stopping generation` / `Stopping…` and suppresses duplicate cancel requests
until the turn settles (existing `stoppingShouldClear`, `turn.started` and
`turn.finished` reset paths unchanged).

Tests:
- `internal/webui/chat_client_local_stop_test.go` (`TestLocalStopMarksLiveStateAndShowsStoppingFeedback` — new, `TestBusyComposerEscapeDedupsLocalStopCancel` — new).
- Verified unchanged green: `internal/webui/chat_client_ui_test.go` Escape router assertions, `internal/webui/chat_client_composer_spinner_test.go` (`TestSpinnerRendersJustAboveComposerInput`).
