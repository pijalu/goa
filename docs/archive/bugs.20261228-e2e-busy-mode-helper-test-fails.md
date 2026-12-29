# E2E steering/follow-up queue test references removed `#gchat-busy-mode` select

**Observed.** `TestSteeringFollowupQueueAfterTurnAndCancel` in
`e2e/chatplane/session_test.go` fails in real headless Chromium in ~0.13s of
subtest time with `TypeError: Cannot set properties of null (setting 'value')`
inside `setBusyMode` (`session_test.go:227`) because
`document.getElementById('gchat-busy-mode')` is `null`. The test aborts before
any steering, follow-up or cancel assertion runs.

**Expected.** The e2e steering/follow-up test drives the current composer and
queue-strip controls without referencing removed DOM elements, and verifies
steering strip remove/send-now, follow-up queue-after-turn, drain completion,
optimistic convergence, and Escape/Stop cancel flows in real headless
Chromium. `#gchat-busy-mode` remains absent from the composer (intentionally
removed by commit `f7f8b44d` and pinned absent by
`TestComposerOmitsObsoleteCommandButton`).

**Review.** Discovered while running handover-targeted Chromium e2e suites for
the stuck timestamped bubble fix (Global execution contract rule 3).
- Commit `f7f8b44d` (`fix(webui): remove steering when-busy dropdown, label
  persona control`) removed `#gchat-busy-mode` from `chat-ui.js` and made
  `currentModeOrAuto()` return `"auto"`, so submitting while busy steers by
  default (`prep.mode === "auto"` -> `steerBusyPromptOnLoop` when agent is
  busy). It also stated queuing after the current turn remains available
  through the `"Queue after turn"` retry action on `turn_busy`. That commit
  did not touch `e2e/`, leaving `session_test.go` `setBusyMode` broken.
- `e2e/chatplane/session_test.go` still called `setBusyMode(t, p, "steer")`
  (`queueSteeringItemAndRemove`, `sendPendingSteeringNow`) and
  `setBusyMode(t, p, "queue")` (`assertFollowupQueuedWhileBusy`), which set
  `.value` and dispatched `change` on `#gchat-busy-mode` (null).
- Follow-up queueing is still supported on the server for `prompt.submit`
  with `mode: "queue"` (`queueFollowupOnLoop` -> `delivered_as:
  "followup_queued"`). In the current UI it is reached from a failed
  `turn_busy` optimistic bubble's `"Queue after turn"` button
  (`fillOptimisticContent` -> `resendOptimistic(o, "queue")`). An image
  prompt submitted while the turn is busy triggers `turn_busy` in
  `steerBusyPromptOnLoop` ("Cannot steer images into a running turn. Queue
  after turn or wait for the turn to finish.").

**Fix plan.**
- Delete `setBusyMode` from `e2e/chatplane/session_test.go` and remove all
  three call sites; add `assertObsoleteBusyModeSelectAbsent` asserting
  `!document.getElementById('gchat-busy-mode')` while steering via the real
  busy composer submit (`#gchat-input` + `#gchat-send`).
- Extract `stageReadyImageChip(t, p, pngPath)` from `uploadPNGUntilReady`
  (file input `DOM.setFileInputFiles` + ready chip `pendingAttachments` wait
  without submitting or asserting `IMG-REPLY-OK`) and have `uploadPNGUntilReady`
  reuse it so `TestImageUploadD9OpaqueIDsAndSniffing` is unchanged.
- For follow-up queue-after-turn (`assertFollowupQueuedWhileBusy`): stage a
  real PNG chip via `writeTestPNG(t, t.TempDir())` + `stageReadyImageChip`,
  type `"FOLLOWUP-MARK queued after turn"`, click `#gchat-send` while the slow
  turn is busy -> server returns `turn_busy`, `li.gchat-opt-failed` renders
  `"Queue after turn"`. Locate that button by exact text content via
  `queueAfterTurnButtonExpr()`, scroll into view and click with real mouse
  (`clickExpr`), then wait for `followups.length === 1`,
  `#gchat-followups-strip` visible, `optimisticItems.length === 0` and zero
  `li.gchat-opt` nodes (also proves `delivered_as: "followup_queued"` ack
  removes the resent optimistic bubble cleanly). Keep the 300ms check that
  `FOLLOWUP-REPLY-OK` has not run yet.
- Keep `sendPendingSteeringNow` using busy composer submit (`STEER-MARK steer
  the live run`) + real `Send steering now` strip button, keep drain
  completion (`STEER-REPLY-OK` and `FOLLOWUP-REPLY-OK` both present, queues
  empty, idle, `#gchat-stop` hidden), and add convergence assertions that no
  optimistic bubbles remain and the follow-up prompt exists as exactly one
  canonical `kind: "user"` item. Keep Escape and Stop cancel subtests intact.

**Tests.**
- `e2e/chatplane/session_test.go`:
  `TestSteeringFollowupQueueAfterTurnAndCancel` (updated — subtests
  `steering_strip_remove_sendnow_and_followup_queue_after_turn` and
  `escape_from_focused_composer_cancels_and_stop_button`) now fails RED on
  the pre-fix tree (`TypeError: Cannot set properties of null` in
  `setBusyMode`, observed twice before fix in Chromium runs) and passes after
  fix; strengthened with `#gchat-busy-mode` absence check, zero leftover
  `optimisticItems` / `li.gchat-opt` after queue and after completion, and
  single canonical `user` item for `FOLLOWUP-MARK queued after turn`.
- `TestImageUploadD9OpaqueIDsAndSniffing` (regression coverage for the
  refactored shared `stageReadyImageChip` / `uploadPNGUntilReady` helper).

**Validation.**
- Pre-fix reproduction (real headless Chromium, `-tags e2e`, mock LLM +
  `agent-browser`):
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-stream go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestStreamingMarkdownXSSClipboardWrapAndShortcuts|TestSteeringFollowupQueueAfterTurnAndCancel'`
  -> `TestSteeringFollowupQueueAfterTurnAndCancel` failed at
  `steering_strip_remove_sendnow_and_followup_queue_after_turn` in 0.13s with
  `TypeError: Cannot set properties of null (setting 'value')` at
  `session_test.go:227` (`setBusyMode`); `TestMain` reported
  `browser_cleanup_ok=true`, `final_ps_leaked_processes=0`.
- Post-fix commands run:
  - `gofmt -l e2e/chatplane/session_test.go` -> no output (formatted).
  - `go vet -tags e2e ./e2e/chatplane` -> exit 0.
  - `gocyclo -over 12 e2e/chatplane/session_test.go` -> zero entries.
  - `gocognit -over 15 e2e/chatplane/session_test.go` -> zero entries.
  - `W5_CHATPLANE_ROOT=/tmp/goa-e2e-stream go test -tags e2e -v -count=1 -timeout 280s ./e2e/chatplane -run 'TestSteeringFollowupQueueAfterTurnAndCancel'`
    -> `--- PASS: TestSteeringFollowupQueueAfterTurnAndCancel (25.33s)`
    (`steering_strip_remove_sendnow_and_followup_queue_after_turn` 12.20s,
    `escape_from_focused_composer_cancels_and_stop_button` 7.35s),
    `ok github.com/pijalu/goa/e2e/chatplane 31.717s`; cleanup report
    `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true`,
    `final_ps_leaked_processes=0`.
  - `W5_CHATPLANE_ROOT=/tmp/goa-e2e-stream go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestImageUploadD9OpaqueIDsAndSniffing'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 9.938s` (`cleanup_report.txt`
    `browser_cleanup_ok=true`, `final_ps_leaked_processes=0`).
  - `ps` sweep after runs confirmed no leftover `goa server`, `agent-browser`
    or test Chromium processes.

**Resolution.** Updated `e2e/chatplane/session_test.go` to the post-`f7f8b44d`
composer contract: removed `setBusyMode` and its `gchat-busy-mode` DOM lookup,
added `assertObsoleteBusyModeSelectAbsent` pinning `#gchat-busy-mode` absent,
steered via real busy composer sends (`mode: "auto"`), queued a real
follow-up through the real `turn_busy` failure `"Queue after turn"` button
using a staged PNG attachment (`stageReadyImageChip` factored out of
`uploadPNGUntilReady`), and added stream-convergence assertions (no leftover
optimistic bubbles, follow-up prompt rendered once canonically). No product
code changes; `#gchat-busy-mode` remains removed.

Tests:
- `e2e/chatplane/session_test.go`:
  `TestSteeringFollowupQueueAfterTurnAndCancel` (updated and verified passing
  in real headless Chromium; covers `queueSteeringItemAndRemove`,
  `assertFollowupQueuedWhileBusy`, `sendPendingSteeringNow`,
  `waitSteeringAndFollowupComplete` and new helpers
  `assertObsoleteBusyModeSelectAbsent`, `queueAfterTurnButtonExpr`).
  `TestImageUploadD9OpaqueIDsAndSniffing` (verified unchanged via shared
  `stageReadyImageChip` helper extraction).
