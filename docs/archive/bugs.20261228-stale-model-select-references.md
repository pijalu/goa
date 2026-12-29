# Stale `#gchat-model-select` references break e2e model-switch test and model details opener fallback

**Observed.** Running
`go test -tags e2e -count=1 ./e2e/chatplane -run TestWebUIModelSelectListsConfiguredModelsAndSwitches`
failed with `timeout after 10s waiting for model select lists both configured
models` even though the chat page connected live (`conn: "live"`). Separately,
`docs/WEBUI.md` section 8.4 still documented a top-bar `<select>`
`#gchat-model-select`, and `M.openModelDetails` in `chat-modal.js` used
`doc().getElementById("gchat-model-select")` as its focus-restore `opener`
fallback.

**Expected.** The model-switch e2e test drives the shipped model control — the
status-bar model summary button `#gchat-model-summary` opening the model picker
dialog — with real mouse clicks and passes. `docs/WEBUI.md` documents the model
summary button + picker contract, and no client script references the removed
`#gchat-model-select` element id.

**Review.** Commit `72e44c38` (`webui/chat: model summary button with picker,
TUI-parity persona/usage lines`) replaced `<select id="gchat-model-select">` with
`#gchat-model-summary` (`buildStatusBar` in `chat-ui.js`) opening the
`local_model_picker` dialog (`M.openModelPicker` in `chat-modal.js`). Picker
rows live in `#gchat-picker-list .gchat-picker-item` (`data-model`,
`data-provider`, `.gchat-picker-item-name`, `.is-active` while staged), search
is `#gchat-picker-search`, and confirm/cancel are `.gchat-picker-confirm` /
`.gchat-picker-cancel`; row clicks only stage until confirm sends
`model.select`. That commit updated `M.openModelPicker`'s `opener` fallback but
left `M.openModelDetails`'s `opener` fallback pointing at `gchat-model-select`,
left `e2e/chatplane/webui_model_select_test.go` polling `#gchat-model-select`
`<option>` children and `s.dispatchEvent(new Event('change'))`, and left
`docs/WEBUI.md` section 8.4's "Model select" bullet describing that select.

**Fix plan.** Rewrite `TestWebUIModelSelectListsConfiguredModelsAndSwitches`
and its helpers in `e2e/chatplane/webui_model_select_test.go` to drive
`#gchat-model-summary` and the picker with real CDP mouse clicks (`p.click`),
asserting config-order rows/labels/providers, single `.is-active` row, staging
without sending `model.select`, exactly one `model.select` on confirm, live
model + `#gchat-model-line` text update, and reopen/cancel behavior, with
screenshots persisted via `captureShot` and CSP/loopback assertions. Point
`M.openModelDetails`'s `opener` fallback at `gchat-model-summary`. Add a static
unit test forbidding `gchat-model-select` in `chat-ui.js` / `chat-modal.js`.
Update the `docs/WEBUI.md` section 8.4 bullet to describe `#gchat-model-summary`
+ picker staging/confirm.

**Tests.** New `TestChatScriptsDoNotReferenceRemovedModelSelect` in
`internal/webui/chat_client_model_picker_opener_test.go` verified RED before the
`chat-modal.js` edit (`assets/chat-modal.js still references removed
#gchat-model-select`) and GREEN after. Real-browser regression:
`TestWebUIModelSelectListsConfiguredModelsAndSwitches` rewritten in
`e2e/chatplane/webui_model_select_test.go` (verified failing RED before rewrite
against `#gchat-model-select`, passing GREEN after rewrite with real mouse
picker flow).

**Validation.**
- `go test -count=1 -timeout 60s ./internal/webui -run TestChatScriptsDoNotReferenceRemovedModelSelect -v`
  → RED before `chat-modal.js` fix (stale id found), `PASS` after fix.
- `go test -count=1 -timeout 180s ./internal/webui` → `ok` (8.327s).
- Baseline `W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1-baseline go test -tags e2e -count=1 -timeout 180s ./e2e/chatplane -run 'TestWebUIModelSelectListsConfiguredModelsAndSwitches' -v`
  → `FAIL` (`timeout after 10s waiting for model select lists both configured
  models`, `final_ps_leaked_processes=0`).
- `W5_CHATPLANE_ROOT=/tmp/goa-e2e-model-select go test -tags e2e -count=1 -timeout 240s ./e2e/chatplane -run 'TestWebUIModelSelectListsConfiguredModelsAndSwitches' -v`
  → `PASS` (`TestWebUIModelSelectListsConfiguredModelsAndSwitches` 6.11s),
  `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true`,
  `final_ps_leaked_processes=0`; screenshots written and verified non-empty:
  `/tmp/goa-e2e-model-select/chatplane/screenshots/model-picker-initial.png`
  (55927 bytes) and `model-summary-after-switch.png` (54103 bytes).
- `go vet -tags e2e ./e2e/chatplane` → exit 0.
- `go vet ./...`, `GOOS=linux GOARCH=amd64 go vet ./...`,
  `GOOS=windows GOARCH=amd64 go vet ./...` → each exit 0.
- `staticcheck ./...` → exit 0, 0 warnings.
- `gocognit -over 15 .` → 0 warnings. `gocyclo -over 12 .` → only the seven
  pre-existing baseline entries, none added or modified.

**Resolution.** Updated `e2e/chatplane/webui_model_select_test.go` to exercise
the shipped status-bar model summary button and picker dialog with real mouse
clicks (open → assert two configured rows → stage `mock-chat-2` with no
`model.select` sent → confirm → assert exactly one `model.select` and
`mock-chat-2` live model/summary text → reopen with `mock-chat-2` active and
cancel without sending another action). Changed `M.openModelDetails` `opener`
fallback in `internal/webui/assets/chat-modal.js` from `gchat-model-select` to
`gchat-model-summary`. Updated `docs/WEBUI.md` section 8.4 to document
`#gchat-model-summary` and picker staging/confirm instead of the removed
top-bar `<select>`. Added static regression test ensuring no client script
reintroduces `gchat-model-select`.

Tests:
- `internal/webui/chat_client_model_picker_opener_test.go`
  (`TestChatScriptsDoNotReferenceRemovedModelSelect` — new).
- `e2e/chatplane/webui_model_select_test.go`
  (`TestWebUIModelSelectListsConfiguredModelsAndSwitches` — updated, plus
  helpers `waitSummaryModel`, `openModelPickerViaSummary`,
  `assertPickerListsModels`, `stagePickerModel`, `confirmPickerSelection`,
  `sentModelSelectCount`).
