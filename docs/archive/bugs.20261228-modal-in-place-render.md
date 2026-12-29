# Modal content changes refresh the whole screen instead of only the modal

**Observed.** Changing content or state in a modal (navigating `/config`
selector pages, updating selector options, toggling tools, answering an
interaction, or modal updates arriving from the server) causes the whole chat
screen to render: the conversation stream reconciles and scrolls to bottom,
sidebar sessions and topbar segments rebuild, and the modal's option/tool lists
are torn down and recreated (losing focus and list scroll position).

**Expected.** A change of content in a modal updates only the modal (in place
where possible), leaving the underlying conversation DOM, scroll position,
sidebar and composer untouched, and preserving modal scroll position and
keyboard focus.

**Review.** `requestRender()` in `chat.js` always called full `G.ui.render(ctx)`,
which ran `renderTopbar` (including `G.modal.refreshModelPicker()`),
`renderSessionList` (`clearNode` on session rows), `renderBranches`,
`syncComposerMetrics`, `reconcileStream` (`stickToBottom(scroller)` when
`stickMode` set) and `G.modal.reconcile`.

- `handleAck` called `requestRender()` for every `interaction.respond` ack and
  handled `tool.set` ack, and `receiveEnvelope` then unconditionally called
  `requestRender()` again at its tail for any envelope with state/intent changes,
  so even modal-only envelopes rendered twice.
- `updateOpenRecord` → `updateSelectorInPlace` → `renderSelectorOptions` called
  `clearNode(list)` and rebuilt every `.gchat-option-row` `<div>` and `<button>`
  on every update and ArrowUp/ArrowDown highlight move, destroying focused
  buttons and resetting `list.scrollTop`. `updateSelectorInPlace` never updated
  dialog title (`iv.title`), meta or hint/description on page changes, and click
  handlers closed over stale `opt` objects.
- `renderToolRows` also called `clearNode(list)` on toggle/ack/`tools.changed`,
  destroying switch nodes (and focus) and losing `scrollTop`.

Additional same-bug sources discovered during testing (logged and fixed here per
guidelines 2–3):
- `sendAction` called `requestRender()` unconditionally when queuing outbox
  entries, so clicking an option or tool switch rebuilt the whole screen before
  the ack even arrived.
- `handleDialogClosed` and `M.minimizeToDock` called `ctxRef.requestRender()`,
  so closing or minimizing a dialog (including from `interaction.resolved` or
  `interaction.respond` ack close fast-paths) triggered a full screen render.
- `tools.changed` (emitted by the server right after every `tool.set` ack) ran
  full `requestRender()`, rebuilding the screen behind the open Tools palette
  on every tool toggle even though `tools.changed` only affects `state.tools`,
  the open palette (`onToolsChanged` → `refreshTools`) and the `#gchat-tools-btn`
  badge/tooltip (`onToolsChanged` → `updateToolsButton`).

**Fix plan.**
- Add `ui.renderModals(ctx)` in `chat-ui.js` that only invokes
  `G.modal.reconcile(ctxRef)` (guarded by `G.modal` and non-null state; exported
  as `renderModals` on `ui`). Add `requestModalRender()` in `chat.js` guarded
  like `requestRender` (`destroyed || !doc || ctx.inRender` and `ctx.inRender`
  re-entrancy guard) and expose it on `ctx` and `controller`.
- In `chat.js` envelope handling (`receiveEnvelope`), classify batches:
  when `env.t === "chat.events"`, every op is in the modal-scoped set
  `{interaction.requested, interaction.updated, interaction.resolved, ui.modal,
  tools.changed}`, `gapBuf` is empty (so no buffered non-modal envelopes are
  drained), `opErrors`/`unknownOps`/`toastSeq` did not increase, and every
  resulting intent is modal-safe (`render`, `interaction_requested`,
  `interaction_updated`, `interaction_resolved`, `ui_modal`, `tools_changed`,
  `clear_draft`, `cancel_gap_timer`), call `requestModalRender()`; mixed or
  otherwise non-modal batches still call full `requestRender()`.
  `interaction.resolved` draft restoration already writes only `#gchat-input`
  plus `syncComposerMetrics` in `M.handleInteractionResolved`, which never
  touches stream DOM.
- In `handleAck`, route `interaction.respond` acks and `tool.set` acks handled
  in Tools palette (`data.ok === true || handledToolAck`) to
  `requestModalRender()`, syncing `#gchat-tools-btn` badge/tooltip narrowly via
  `G.ui.syncToolsButton()`. Record modal-only ack handling in `lastAckModalOnly`
  so `receiveEnvelope` tail uses `requestModalRender()` for `chat.ack` too
  instead of following up with full `requestRender()`. Route `sendAction` for
  `interaction.respond`/`tool.set` (outbox-only state change) to
  `requestModalRender()`. Route `handleDialogClosed` and `M.minimizeToDock` to
  `ctxRef.requestModalRender` (falling back to `requestRender` if absent).
- In `chat-modal.js`:
  - Reconcile `.gchat-option-row` nodes in place keyed by option value
    (`data-option-value` on row and `.gchat-option-main` button, occurrence
    disambiguated via per-value FIFO pools), reusing row/button/label/action
    button nodes and updating labels, optional `.gchat-option-desc` span
    (preserving single-label child count), `disabled`/`data-opt-disabled`,
    `data-checked` and action button membership (`can_reorder`, `can_edit`,
    `can_delete`) without `clearNode`. Event handlers read `slot.opt` so reused
    buttons never act on stale option objects.
  - Preserve `list.scrollTop`, `document.activeElement` and input caret across
    option updates; when a focused option row is removed, move focus to the
    active highlighted option button or `filterInput` rather than `body`.
  - Add `updateSelectorHighlightOnly(rec)` for ArrowUp/ArrowDown moves: toggles
    `is-active`, `aria-selected` and `aria-activedescendant` on existing rows and
    calls `scrollIntoView({block: "nearest"})` on the active row without
    rebuilding rows or changing `scrollTop` for already-visible rows.
  - Update `updateSelectorInPlace` via `syncSelectorChrome` to update
    `.gchat-modal-title`, option-count meta (`.gchat-modal-meta`), hint/description
    element (`<p class="gchat-modal-hint gchat-selector-hint">` for
    `iv.description`/`hint`/`body`, `hidden` when empty) and Add/Done toolbar
    buttons in place.
  - Update `renderToolRows` to reconcile `li.gchat-tool-row` in place via a pool
    keyed by tool name, updating `aria-checked`, `aria-label`, read-only
    `disabled`/`aria-disabled`/`title`, `aria-busy`, label, optional code/desc/
    gate/restart elements and count text in place. Insert/move/remove rows only
    on membership/order change (`placeAfter`), keep detached slots for
    filtered-out tools so clearing filter reuses them, drop pool entries only
    when tools leave `state.tools`, and preserve `list.scrollTop` and focused
    switch. Switch clicks pass only immutable `name`; `requestToolToggle` reads
    fresh `enabled` from `state.tools`. Keep switches enabled while `aria-busy`
    (repeat clicks ignored by `rec.toolBusy`) so focus is never dropped.
- Strict CSP: no `.style.`, inline `on*`, `innerHTML` or `outerHTML` added.

**Tests.**
- New `internal/webui/chat_client_modal_in_place_test.go` (goja DOM harness,
  red-verified on pre-fix code before implementation):
  `TestModalUpdateDoesNotRefreshChatScreen` (`interaction.requested`/`updated`,
  `interaction.respond` send + ack, close ack, `interaction.resolved` all keep
  stream `<li>`s, session `<li>`s, topbar children, composer children/caret,
  scroller `scrollTop` and `stickMode` identical with zero full `G.ui.render`
  calls, while option labels/nodes update in modal and dialogs close),
  `TestViewModalOpenCloseDoesNotRefreshChatScreen` (`ui.modal` open and close X),
  `TestModalDraftRestoreUpdatesOnlyComposerInput` (`composer_prompt` draft
  restore narrow to `#gchat-input`), `TestMixedModalAndStreamBatchRefreshesChatScreen`
  (mixed `interaction.updated` + `message.upsert` still full-renders stream and
  updates open modal), `TestSelectorHighlightMoveReusesOptionButtons` (Arrow
  highlight reuses rows/buttons, `is-active`/`aria-selected`/`aria-activedescendant`
  and `scrollIntoView` on highlight only; `interaction.updated` reuses buttons
  across reorder/value updates, updates title/hint/description/labels/disabled/
  `data-checked` in place preserving `scrollTop` and focus, and removal of
  focused option keeps focus in dialog), `TestToolsPaletteTogglePreservesRowsFocusScrollAndBadge`
  (toggle click, success/failed `tool.set` acks and `tools.changed` preserve
  `<li>`/switch node identities, switch focus, palette `scrollTop` and outside
  DOM/`scrollTop`, clear `aria-busy`, update `aria-checked` and `#gchat-tools-btn`
  badge/title, filter membership reuses row nodes, Close restores trigger
  focus), `TestRenderModalsReconcilesOnlyModalsDirectly` (direct `ui.renderModals`
  calls only `G.modal.reconcile`), `TestSelectorFilterInputKeepsCaretAcrossOptionUpdates`
  (filter input text, caret selection and focus survive option updates).
- New `e2e/chatplane/modal_in_place_e2e_test.go`:
  `TestModalContentChangesKeepChatScrollAndChromeDOM` — real headless Chromium:
  seeds scrollable chat via real prompts, scrolls reader up (`!isStickToBottom()`),
  types composer draft, opens `/config` via cog menu, navigates root → Mode
  subpage via real mouse click, closes via Escape, opens Tools palette, checks
  synchronous `tool.set` ack and real-mouse switch toggle converge switches in
  place with zero full renders on modal-only phases, unchanged stream `<li>`s,
  unchanged chat `scrollTop`/`!stickMode`/composer draft, and preserved switch
  node identity and focus.

**Validation.**
- `go test -count=1 -timeout 180s ./internal/webui` → `ok
  github.com/pijalu/goa/internal/webui` (~9.5s).
- `go vet ./...` → exit 0.
- `GOOS=linux GOARCH=amd64 go vet ./...` → exit 0.
- `GOOS=windows GOARCH=amd64 go vet ./...` → exit 0.
- `go vet -tags e2e ./e2e/chatplane` → exit 0.
- `staticcheck ./...` → exit 0, zero warnings.
- `gocognit -over 15 .` → zero entries.
- `gocyclo -over 12 .` → only the seven pre-existing baseline entries listed in
  Global execution contract rule 5 (owned by final quality goal); no new entries.
- `go test -count=1 -race -cover -timeout 900s ./...` (detached run per contract
  rule 8, exit code captured to `/tmp/modal-fix-race.exit`) → exit code 0, all
  packages `ok` (including `internal/webui`).
- Real headless Chromium runs (`-tags e2e`, mock LLM + `agent-browser` headless,
  each command run separately; every run's `TestMain` report had
  `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true` and
  `final_ps_leaked_processes=0`):
  - `go test -tags e2e -v -count=1 -timeout 280s ./e2e/chatplane -run 'TestSelectorAndConfirmBridging|TestAskUserQuestionCrossTabResolution'`
    → `ok github.com/pijalu/goa/e2e/chatplane 23.321s`.
  - `go test -tags e2e -v -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIFix1ToolsPaletteSearchToggleAndReadOnly|TestWebUIFix1ToolsConvergeAcrossTabs'`
    → `ok github.com/pijalu/goa/e2e/chatplane 25.041s`.
  - `go test -tags e2e -v -count=1 -timeout 280s ./e2e/chatplane -run 'TestComposerSlashModelRealKeysOpensSelector|TestWebUIModelSelectListsConfiguredModelsAndSwitches|TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft'`
    → `ok github.com/pijalu/goa/e2e/chatplane 26.351s`.
  - `W5_CHATPLANE_ROOT=/tmp/goa-e2e-modals go test -tags e2e -v -count=1 -timeout 280s ./e2e/chatplane -run 'TestModalContentChangesKeepChatScrollAndChromeDOM'`
    → `ok github.com/pijalu/goa/e2e/chatplane 15.179s`.
  - Visually inspected screenshot
    `/tmp/goa-e2e-modals/chatplane/screenshots/modal-config-subpage-scrolled-up.png`
    showing the updated `Select mode:` selector dialog (4 options, current:
    coder, filter input focused) open over chat scrolled up behind it.
  - `ps` sweep after runs confirmed no leftover `goa server`, `agent-browser` or
    Chromium test processes running.

**Resolution.** Added `G.ui.renderModals` (`chat-ui.js`) and `requestModalRender`
(`chat.js`, exposed on `ctx` and `controller`). `chat.js` now routes modal-only
batches (`interaction.requested`, `interaction.updated`, `interaction.resolved`,
`ui.modal`, `tools.changed` with modal-safe intents and no non-modal side
effects), `interaction.respond` acks, handled `tool.set` acks, `interaction.respond`
and `tool.set` action queuing, and `tools.changed` convergence to modal-only
rendering (with narrow `syncToolsButton` badge/tooltip sync and narrow composer
draft restore via `handleInteractionResolved`), while mixed/non-modal batches
still run full `requestRender()`. `chat-modal.js` dialog close/minimize now call
`requestModalRender` instead of full `requestRender`, selector option rows and
highlight moves reconcile in place with keyed node reuse (preserving node
identity, focus, caret and `list.scrollTop`) and page title/meta/hint/toolbar
updates, and Tools palette rows update in place keyed by tool name preserving
switch focus and list `scrollTop` (with fresh-state `tool.set` lookup). Strict
CSP and titlebar/toolbar DOM invariants are unchanged; `docs/WEBUI.md` documents
the modal-only rendering and in-place reconciliation contract.

Tests:
- `internal/webui/chat_client_modal_in_place_test.go`: `TestModalUpdateDoesNotRefreshChatScreen`,
  `TestViewModalOpenCloseDoesNotRefreshChatScreen`,
  `TestModalDraftRestoreUpdatesOnlyComposerInput`,
  `TestMixedModalAndStreamBatchRefreshesChatScreen`,
  `TestSelectorHighlightMoveReusesOptionButtons`,
  `TestToolsPaletteTogglePreservesRowsFocusScrollAndBadge`,
  `TestRenderModalsReconcilesOnlyModalsDirectly`,
  `TestSelectorFilterInputKeepsCaretAcrossOptionUpdates` (all added).
- `e2e/chatplane/modal_in_place_e2e_test.go`:
  `TestModalContentChangesKeepChatScrollAndChromeDOM` (added).
