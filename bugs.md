# Bug and feature Tracking

## Guideline
1. Create a detailed fix plan for each bug - the plan must contain test approach and validation steps - execute the plan and validate the fix when all elements are in place.
2. Any issues found must be fixed and the fix plan must be updated accordingly.
3. Issues found during testing must be fixed and the fix plan must be updated accordingly.
4. Each bug should be moved to docs/archive when tested and closed as the associated plan.
5. Use interactive shell/filmstrip to validate the output of the tool - you must verify the actual terminal output.
6. Check code quality with each tool run separately (do not chain them with `;` or `&&`):
- `go vet ./...`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
Fix any issues.
7. Name files, tests, and helpers after the behavior or property they verify — never after milestone/wave/micro-goal codes (e.g. `M13`, `m13`, `M1.3`, `W2`). Examples: `crash_log_preservation_test.go` and `TestProcessTerminalStopConcurrentIdempotent`, not `*_m13_test.go` or `Test...M13`.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

Execution contract for every fix goal working below (read first):
`docs/plans/2026-12-28-webui-chrome-and-attach-fixes.md` section **Global execution
contract (mandatory for every fix goal)** — binds scope per goal, union of `bugs.md`
+ spec plans, the user mandate to log in `bugs.md` AND fix any issue discovered
regardless of source, one commit per fix with archival to
`docs/archive/bugs.20261228-<slug>.md` (`**Resolution.**`) and removal from this
file in the same commit, complexity/naming budgets, strict CSP rules, real PTY +
headless Chromium validation, cleanup of all spawned server/browser processes,
and goal completion protocol.

Shared invariants for all WebUI items below:
- Files: `internal/webui/assets/chat-ui.js`, `chat.js`, `chat-modal.js`, `chat.css`.
- Strict CSP / static tests forbid `.style.`, `setAttribute("style", ...)`,
  `innerHTML`, `outerHTML` and inline `on*` handlers in `chat-ui.js` and
  `chat-modal.js`. Style via classes and `data-*` attributes only.
- `#gchat-topbar` must never contain a `<select>` element (checked by
  `TestTitlebarIconControlsUseInlineSVGAndAccessibleNames`). Menus containing
  selects therefore mount outside `#gchat-topbar` (e.g. under `.gchat-main`,
  which is already `position: relative`).
- `#gchat-tools-btn` must stay a `type="button"` button with `aria-label="Configure
  tools"`, `title` starting with `Configure tools`, `.gchat-tool-count` numeric
  badge, inline `<svg>`, bare text matching `/^[0-9]*$/`, and `click` opening the
  Tools palette (`#gchat-tools-list`). `#gchat-tools-btn` and
  `#gchat-diagnostics-btn` SVGs must stay painted with non-zero bounding boxes
  (`e2e/chatplane/webui_fixes_test.go` `titlebarIconIds`).

## Model detail is a two-line card and lacks the inline usage bar

### Observed behavior
In the WebUI chat status bar (`#gchat-status-bar` above the composer), the model
summary button (`#gchat-model-summary`) renders as a boxed card with two stacked
lines: `(provider) model • level • [quota]` on line 1 and token/usage figures
(`↑in ↓out ...`) on line 2 underneath. The context usage meter (`<progress>` +
percentage) is not part of this element at all — it floats in a separate row
above the message scroll area. The thinking level also renders `• off` when
thinking is off, unlike the TUI.

### Expected behavior
The model detail is a single element on a single horizontal line that includes
the usage bar (context meter) and matches the TUI status bar's content and
formatting: usage figures and context meter together with
`(provider) model • level • [quota]` on one nowrap line, `off` thinking omitted.

### Root cause / code explanation
- `buildStatusBar` in `internal/webui/assets/chat-ui.js` (~lines 850-929) appends
  two sibling `<span>` blocks to `#gchat-model-summary`: `#gchat-model-line` and
  `#gchat-usage-line`.
- `.gchat-model-summary` in `chat.css` (~lines 279-294) is styled as a card:
  `flex-direction: column`, `align-items: stretch`, `gap: 2px`, `padding: 5px 9px`,
  `border: 1px solid`, `background: var(--gchat-panel-bg)`, `max-width: 420px`.
  That forces the two-line card look and clips content at 420px.
- The usage meter `#gchat-context-indicator` (`#gchat-context-progress` +
  `#gchat-context-text`) is created in `buildTopbar` (~lines 762-780) inside
  `mainCtxSlot` (`#gchat-context-chat-slot`), which is inserted directly before
  `#gchat-scroll` — a separate full-width row above the transcript.
- Broken meter CSS: `<progress>` itself has class `gchat-context-meter`, while
  `chat.css` line ~640 declares `.gchat-context-meter { display: flex; ... }` and
  line ~648 declares `.gchat-context-meter progress { ... }`. Setting
  `display: flex` on a native `<progress>` element breaks its native bar
  rendering, and the descendant selector matches nothing.
- `renderModelSummary` (~lines 1257-1315) renders `level` whenever non-empty, so
  `off` becomes ` • off` (TUI `orchThinkingSuffix` in `tui/footer_render.go`
  omits `""` and `"off"`). It also only sets `summaryLevel.hidden = true` in the
  `else` branch and never resets `hidden = false`, so once hidden by an empty
  initial level the suffix stays hidden forever.

### Fix plan
- Keep `#gchat-model-summary` as the picker trigger button with exactly ONE
  line child `#gchat-model-line` (`display: inline-flex`, `flex-direction: row`,
  `flex-wrap: nowrap`, `align-items: center`, `white-space: nowrap`).
- Put `#gchat-usage-line`, `#gchat-context-indicator` (inline `<progress>` +
  `#gchat-context-text`), and the model spans (`#gchat-model-line-provider`,
  `-name`, `-level`, `-quota`) inside that single line row. Keep all existing
  element IDs.
- Remove the floating `#gchat-context-chat-slot` wrapper row above `#gchat-scroll`;
  update its unit test to assert the indicator lives inside the model summary
  line (still outside `#gchat-topbar`).
- Restyle `.gchat-model-summary` flat (single row, transparent/subtle background,
  compact padding, no fixed 420px squeeze) and `.gchat-status-bar` with
  `flex-wrap: nowrap`. Fix progress CSS so `progress.gchat-context-meter` itself
  is sized (`~64px × 6px`), painted with `accent-color: var(--gchat-accent)` plus
  themed track/fill pseudo-elements, and colored `warn`/`critical` via a
  `data-tone` attribute when context exceeds 70% / 90% (matching TUI
  `formatContextUsage` thresholds).
- Omit `level` when `""` or `"off"`, and always assign `summaryLevel.hidden` on
  both branches.

### Test approach and validation steps
- Update `chat_client_status_bar_test.go`, `chat_client_model_summary_test.go`
  and `chat_client_titlebar_icons_test.go` context test; add behavior-named tests
  such as `TestModelSummarySingleLineContainsUsageBar` and
  `TestModelSummaryThinkingSuffixMatchesTUIParity` (goja DOM harness asserting
  `summary.children.length === 1`, single child `#gchat-model-line` containing
  usage line and context indicator, absence of `#gchat-context-chat-slot`, level
  `off` hidden and later `high` visible with `hidden === false`, progress
  `value`/`max` and `data-tone` at 25%, 75%, 95%).
- Run `go test -count=1 -timeout 180s ./internal/webui` and visually check the
  status line in headless Chromium (dark + light theme, narrow and wide widths).

---

## Busy spinner sits in the sidebar bottom instead of just above the input bar

### Observed behavior
The animated TUI spinner (`#gchat-status-spinner`) renders inside the sidebar
bottom status block next to the `Idle`/`Busy` pill, far away from the input
composer, and shows no `StatusMsg` activity text next to it.

### Expected behavior
Like in the TUI, the spinner and its current status text render on one dedicated
line directly above the input bar (`#gchat-composer` input box), animating the
server's exact spinner frames while busy and resting blank (without making the
input jump) when idle.

### Root cause / code explanation
- `buildTopbar` creates `spinnerFrame` (`#gchat-status-spinner`) and `statusPill`
  and appends them to `g2` (`.gchat-sidebar-controls-section`), which is then
  appended to `#gchat-sidebar` (`sb.appendChild(g2)`, ~line 832).
- `syncSpinnerAnim` animates only the glyph span; `topbarRefs.statusPill` shows
  `Idle`/`Busy` instead of the TUI `StatusMsg` text.
- In the TUI (`tui/status.go` `StatusMsg.Render` and `internal/app/tui.go`
  `assembleEngine`), `StatusMsg` is a single stable-height line rendered right
  above the input editor: active → `prefix + " " + txt` (dim), idle → one blank
  reserved line so the editor never jumps between turns.
- On the wire, `state.spinner` (`active`, `interval`, `frames`) is the mirror of
  `StatusMsg` (`Active` = `statusMsg.IsVisible()`), and `status.command_busy_label`
  is populated from `subs.statusMsg.Text()` in `buildStatusView`
  (`internal/app/chat_serialize.go` ~line 370). So both frame and text are
  already available client-side without protocol changes.

### Fix plan
- Build a spinner status line (`#gchat-spinner-line`) in `buildComposer` (or a
  helper called from it) inside `#gchat-composer-region`, placed immediately
  before `#gchat-composer` (after `#gchat-status-bar`; `statusBar` remains
  `region.children[0]` so composer-prompt banner ordering tests stay valid).
- Inside it keep `#gchat-status-spinner` (textContent strictly the current frame
  when `spinner.active`, `""` when inactive — required by
  `chat_client_spinner_test.go`) and add sibling `#gchat-spinner-text` (text =
  `command_busy_label` while active, or `"Stopping…"` when stopping; empty when
  idle). Store both on `topbarRefs` (`spinnerFrame`, `spinnerText`).
- Remove spinner and `Idle`/`Busy` pill from sidebar `g2`; remove `statusPill`
  references (or guard them). Give `#gchat-spinner-line` a fixed/min height
  (`~20px`), mono muted styling and `nowrap` overflow in `chat.css`.

### Test approach and validation steps
- Add `TestSpinnerRendersJustAboveComposerInput`: assert `#gchat-spinner-line`
  parent is `#gchat-composer-region`, its `nextElementSibling` (or position just
  before `#gchat-composer`) places it immediately above the input wrapper, it is
  not inside `#gchat-topbar` or `#gchat-sidebar`, frame cycles with
  `spinner.changed` and clears when inactive, and status text follows
  `command_busy_label`.
- Keep `chat_client_spinner_test.go` green and run
  `go test -count=1 -timeout 180s ./internal/webui`; verify placement in a live
  headless browser screenshot during a running turn.

---

## Show reasoning and theme ("System") clutter the status area; no `/config` cog menu in the title bar

### Observed behavior
`Show reasoning` checkbox and the theme dropdown (showing `System`) sit loose in
the sidebar/status block. There is no top-bar cog menu offering `/config`,
Show reasoning and theme/system settings, and the config/tools/diagnostics icon
buttons live in the sidebar bottom block instead of the main title bar.

### Expected behavior
A cog (gear) icon sits in the main title bar (`#gchat-topbar`). Opening it shows
a dropdown menu containing `/config` (runs `/config` and opens its config menu),
`Show reasoning` toggle, and Theme (`System`/`Light`/`Dark`). Tools and
diagnostics icons belong on the title bar; sidebar bottom no longer holds loose
config controls.

### Root cause / code explanation
- `buildTopbar` builds `g2` (`.gchat-sidebar-controls-section`) containing
  spinner, status pill, plugin segments, read-only badge, `Show reasoning`
  checkbox, expand-all icon, theme `<select>`, tools button and diagnostics
  button, then appends `g2` to `#gchat-sidebar`. That is why `#gchat-tools-btn`
  and `#gchat-diagnostics-btn` are in the sidebar even though tests and comments
  refer to them as topbar controls.
- `/config` runs `ConfigCommand.Run` (`core/commands/config.go`): with no
  subcommand in interactive mode it calls `newConfigMenu(ctx).showRoot()`, which
  opens a broker `selector` interaction — the WebUI already renders broker
  selector interactions as `<dialog>` modals via `G.modal`. So the menu item
  only needs to invoke the existing `/config` command path on the server.
- `command.run` is a registered action kind in `internal/webui/chat/actions.go`
  (~line 245) routed to the server's command runner (`appCommandRunner` in
  `internal/app/webui_chat.go`); exact body field names (`command` / `args`)
  must be confirmed against the `CommandRunner` request struct when implementing.

### Fix plan
- Add a gear path to `ICON_PATHS` (`settings`). In `#gchat-topbar`, keep sidebar
  toggle and wordmark, append `#gchat-readonly-badge` (span), a
  `.gchat-topbar-spacer`, and a right-aligned `.gchat-topbar-group` containing
  `#gchat-tools-btn`, `#gchat-diagnostics-btn`, and cog button
  `#gchat-config-btn` (`iconBtn("settings", "gchat-icon-btn gchat-config-btn", ...)`)
  with `aria-haspopup="true"`, `aria-expanded="false"`,
  `aria-controls="gchat-config-menu"`.
- Create `#gchat-config-menu` as a sibling outside `#gchat-topbar` (appended to
  `.gchat-main`, positioned by CSS `position: absolute` under the topbar right
  edge) so its `<select>` is not inside `#gchat-topbar`. Toggle via `hidden` and
  `aria-expanded`; close on Escape (return focus to cog) and on outside
  `pointerdown` (guard `doc().addEventListener`).
- Populate `#gchat-config-menu` with:
  - `#gchat-config-open-cmd` button labelled `/config` (`/config` + hint
    "Configuration"): closes the cog menu and sends `/config` via the verified
    server command action (`command.run` or slash `prompt.submit` path).
  - Theme label + existing `#gchat-theme-select` (`System`/`Light`/`Dark`).
  - Existing `Show reasoning` `<label for="gchat-show-reasoning">` wrapping
    `#gchat-show-reasoning` checkbox and visible text.
- Move non-quota `#gchat-plugin-segments` into `#gchat-status-bar` and retire the
  sidebar `g2` block (sidebar keeps sessions). Keep all `topbarRefs` pointers
  (`theme`, `showReasoning`, `disclosures` — place `#gchat-disclosure-toggle` in
  the display dropdown described in the disclosure-menu item below — `roBadge`,
  `tools`, `toolsCount`, `pluginSegments`) non-null.

### Test approach and validation steps
- Add `TestConfigCogMenuLivesInTitleBarAndRunsConfig`, asserting cog is inside
  `#gchat-topbar`, menu and theme `<select>` are outside `#gchat-topbar`,
  `#gchat-theme-select` and `#gchat-show-reasoning` are inside the menu and work
  unchanged, tools/diagnostics icons are inside `#gchat-topbar`, and clicking
  `/config` menu item sends the config command once and closes the cog menu.
- Update `chat_client_sidebar_sessions_overflow_test.go` stale
  `.gchat-sidebar-controls-section` assertion to match the sessions-only sidebar.
- Update `e2e/chatplane/webui_fixes_test.go` reasoning click/focus helpers to
  open the cog menu before real-mouse clicks on `#gchat-show-reasoning`; verify
  with `go vet -tags e2e ./e2e/chatplane` and `go test -count=1 -timeout 180s
  ./internal/webui`.

---

## Modal content changes refresh the whole screen instead of only the modal

### Observed behavior
Changing content or state in a modal (navigating `/config` selector pages,
updating selector options, toggling tools, answering an interaction, or modal
updates arriving from the server) causes the whole chat screen to render: the
conversation stream reconciles and scrolls to bottom, sidebar sessions and
topbar segments rebuild, and the modal's option/tool lists are torn down and
recreated (losing focus and list scroll position).

### Expected behavior
A change of content in a modal updates only the modal (in place where
possible), leaving the underlying conversation DOM, scroll position, sidebar
and composer untouched, and preserving modal scroll position and keyboard focus.

### Root cause / code explanation
- `requestRender()` in `chat.js` (~line 1793) always calls full
  `G.ui.render(ctx)`. `render` in `chat-ui.js` (~line 4745) runs
  `renderTopbar` (which also calls `G.modal.refreshModelPicker()`),
  `renderSessionList`, `renderBranches`, `syncComposerMetrics`,
  `reconcileStream` (which calls `stickToBottom(scroller)` when `stickMode` is
  set, ~line 4491), and `G.modal.reconcile`.
- `handleAck` in `chat.js` calls `requestRender()` for `interaction.respond`
  acks (~line 2245) and `tool.set` acks (~line 2255), and the envelope handler
  (~line 2515) calls `requestRender()` for all `interaction.requested`,
  `interaction.updated`, `interaction.resolved` and `ui.modal` batches.
- `updateOpenRecord` → `updateSelectorInPlace` → `renderSelectorOptions`
  (`chat-modal.js` ~lines 797-860 and 1417-1426) calls `clearNode(list)` and
  rebuilds every option `<div>` and `<button>` from scratch on every update and
  highlight move. Focused buttons are destroyed and `scrollTop` resets. Also
  `updateSelectorInPlace` never updates the dialog title (`iv.title`) when a
  stacked menu like `/config` moves to another page with the same request.
- `renderToolRows` (~lines 2436-2464) also calls `clearNode(list)` on every
  toggle/ack/refresh; it tries to refocus the switch but list scroll jumps.

### Fix plan
- Add `ui.renderModals(ctx)` in `chat-ui.js` that only invokes
  `G.modal.reconcile(ctxRef)` (`M.reconcile` already reconciles broker dialogs
  and `reconcileComposerPrompt`). Add `requestModalRender()` in `chat.js` that
  calls `G.ui.renderModals` guarded like `requestRender`.
- In `chat.js` envelope handling, classify the batch's ops: when every op with
  state changes is in `{interaction.requested, interaction.updated,
  interaction.resolved, ui.modal}` (and intents do not require stream/composer
  rebuilds — check reducer intents for `interaction.resolved` draft restoration;
  if a draft restore writes `#gchat-input`, update only the composer value or
  include composer sync, never the stream), use `requestModalRender()`. Mixed
  batches keep full `requestRender()`. Use `requestModalRender()` for
  `interaction.respond` acks and for `tool.set` acks already handled inside the
  Tools palette.
- In `chat-modal.js`:
  - Update `renderSelectorOptions` to reconcile rows by option value (reuse
    existing `.gchat-option-row` nodes when option values/labels match, updating
    text/disabled/checked in place). Separate highlight updates into a helper
    that only toggles `is-active` and `aria-selected` on existing rows and
    scrolls the active row into view without touching other rows — use it for
    keyboard/highlight moves.
  - Update `updateSelectorInPlace` to sync dialog `.gchat-modal-title` text and
    hint/description elements when `iv.title` / description changes, and
    preserve `list.scrollTop` and focus across updates.
  - Update `renderToolRows` to update existing `li.gchat-tool-row` nodes in
    place (keyed by `data-tool-name`), only inserting/removing rows whose
    membership changed, preserving `scrollTop` and focused switch.

### Test approach and validation steps
- Add `TestModalUpdateDoesNotRefreshChatScreen`: open a broker selector modal
  (`interaction.requested`), record DOM node identities of stream `<li>`s,
  session rows, topbar children and scroller `scrollTop`; dispatch
  `interaction.updated` and `interaction.respond` ack; assert all outside DOM
  nodes and `scrollTop` are identical and modal option rows updated.
- Add `TestSelectorHighlightMoveReusesOptionButtons`: ArrowDown/option update
  keeps option `<button>` node identity and preserves `document.activeElement`
  and list `scrollTop`, and title updates on page change.
- Run `go test -count=1 -timeout 180s ./internal/webui` and verify interactively
  in headless Chromium by navigating `/config` pages while scrolled up in chat.

---

## Timestamped bubble (e.g. `08:24`) gets stuck at the bottom while new content arrives above it

### Observed behavior
A bubble showing its creation time (for example `08:24`) stays stuck at the
bottom of the conversation while subsequent assistant/tool content arrives
before (above) it instead of after it.

### Expected behavior
Optimistic/local prompt bubbles reconcile with their canonical server `user`
message (replacing it in canonical position), and transient ordering never
pushes an earlier bubble below content created after it.

### Root cause / code explanation
1. Unpruned optimistic prompt bubbles (primary cause):
   - `reconcileStream` (`chat-ui.js` ~lines 4387-4403) builds `desired` from all
     canonical `st.items` (via `presentationItems`) and then appends EVERY
     `st.optimisticItems` at the very end — always after all canonical messages.
   - `fillOptimisticContent` (~line 4149) renders `appendMessageTime(head, opt)`
     so the optimistic user bubble displays its timestamp (`08:24`).
   - `pruneOptimisticAgainstItems` (`chat.js` ~lines 431-450) only removes an
     optimistic item when a canonical item carries the same `client_request_id`.
     On the server, `ChatItem.ClientRequestID` is filled only from message meta
     `goa_client_request_id` (`chat_serialize.go` ~line 848), which
     `dispatchNewTurnOnLoop` sets only for a brand-new-turn dispatch
     (`internal/app/chat_actions.go` ~lines 616-620). Steered prompts,
     follow-ups promoted from the queue, and prompts from paths that do not
     stamp that meta produce canonical `user` items with no `client_request_id`.
     Their optimistic bubbles are therefore never pruned and remain pinned at
     the bottom of `<ol>` with `08:24` while all response items render above them.
2. Non-primary assistant bubbles pushed below newer activity:
   - `presentationItems` (`chat-ui.js` ~lines 4309-4346) places the chosen
     primary response first in a turn group, then tools, then thinking items,
     then all other non-primary `assistant` items at the end of the group
     (~lines 4331-4333). When a later assistant message wins `primary`, the
     earlier timestamped assistant bubble is moved below every newer tool and
     thinking card.

### Fix plan
- Make optimistic pruning converge even without `client_request_id` on the
  canonical item:
  - Ensure optimistic items created for `prompt.submit` carry `created_at_ms`
    at send time (`G._clock.now()`).
  - In `pruneOptimisticAgainstItems`, keep 1-to-1 multiset matching: first match
    by `client_request_id`, then match remaining optimistic items against
    canonical `kind === "user"` items by text (`markdown` trimmed equals `o.text`
    trimmed) provided the canonical item is not older than the optimistic send
    (allow small clock skew, e.g. `created_at_ms >= o.created_at_ms - 15000`, or
    accept when timestamp missing), consuming each canonical item at most once
    per reconciliation pass so repeated identical prompts never cross-cancel.
  - Also prune an optimistic item once its outbox `prompt.submit` entry received
    an `ok` ack with `delivered_as` handled or once a newer canonical user item
    already consumed it (covered by the multiset pass on snapshot,
    `message.upsert`, and `history.reset`).
- Order any still-pending (unacknowledged) or failed optimistic items by
  `created_at_ms` among the desired view records rather than appending all of
  them after every canonical item, so newer arrivals never pile up above an old
  stuck bubble.
- In `presentationItems`, stop relocating non-primary assistant items to the
  bottom of the turn group: after the featured primary response, emit remaining
  activity items in canonical relative order (preserving tool/thinking/earlier
  assistant chronology). Update presentation unit tests that pinned the old
  non-primary-assistant-at-bottom order.

### Test approach and validation steps
- Add `TestOptimisticPromptWithoutServerCorrelationIsPruned` (goja): send a
  prompt optimistically at a fixed clock time (e.g. `08:24`), then upsert a
  canonical `user` item with identical text and NO `client_request_id`, followed
  by assistant items; assert the optimistic `<li class="gchat-opt">` is gone and
  the canonical user bubble sits before the assistant items. Include two
  identical texts to verify 1-to-1 multiset consumption.
- Add `TestOptimisticBubbleOrdersByCreatedTimeUntilCanonicalArrival` and a
  `presentationItems` case proving earlier assistant items are not moved below
  later tool/thinking items.
- Run `go test -count=1 -timeout 180s ./internal/webui`.

---

## Multiple Think blocks render for a single turn

### Observed behavior
A turn that thinks between tool calls renders many separate `Think` / `Think…`
disclosure cards (e.g. `th1`, `th2`, `th3` stacked in the activity area), instead
of one coherent thinking block.

### Expected behavior
Each turn shows a single consolidated thinking block containing its thinking
segments in order (streaming while any segment is still streaming), plus one
thinking disclosure per assistant message that carries its own reasoning field.

### Root cause / code explanation
- Server `typedItem` in `internal/app/chat_serialize.go` (~line 987) maps each
  `tui.ConsoleThinkingBlock` entry in the TUI transcript to its own
  `ChatItem{Kind: "thinking", Thinking: ...}` with its own `id` and `turn_id`.
  A turn with N tool rounds therefore emits N separate `thinking` items.
- Client `reconcileStream` creates one `<li data-item-id>` per item, and
  `fillItemBody` (`kind === "thinking"`) calls `renderThinkingRegion` which
  builds a separate `<details class="gchat-thinking">` for each one.
- `presentationItems` further clusters all `thinking` items together after
  tool cards (or in a group before primary appears), making N adjacent `Think`
  cards visible side by side.

### Fix plan
- Coalesce thinking items in presentation only (never mutate canonical
  `state.items`):
  - Within each contiguous turn group in `presentationItems`, merge all
    `kind === "thinking"` items into ONE view record:
    `id` = first non-empty thinking item's id (keeps `data-item-id` stable and
    keeps `pruneDisclosures` working since that id exists in `st.items`),
    `thinking` = non-empty trimmed segment texts joined by `"\n\n"`,
    `streaming` = true iff any member has `streaming === true`, `turn_id` = turn
    id. If all segments are whitespace/empty, omit the merged thinking record
    (matches `renderThinkingRegion` returning null for empty text).
  - Coalesce adjacent standalone (`turn_id === ""`) thinking items similarly.
  - Keep existing `assistant` item `item.thinking` rendering via
    `renderThinkingRegion(container, item, "reasoning")` unchanged.
  - Emit the single merged thinking record once in the group's activity stack
    (e.g. first among activity items, before tools, so it reads as reasoning
    above tool calls, with `activity: true`).
- Update `presentationItems` unit tests: the record count is no longer always
  `input.length` when a turn has multiple thinking items; assert exact expected
  merged records/ids/activity flags instead of `out.length !== input.length`.

### Test approach and validation steps
- Add `TestTurnThinkingSegmentsRenderSingleThinkBlock`: upsert 3 `thinking`
  items and 2 tools in one `turn_id` plus a final assistant message, assert
  exactly ONE `details.gchat-thinking` in `#gchat-stream`, its text contains all
  three segments in order, and canonical `state.items` still has 3 thinking
  items (append-only state untouched). Assert streaming is true while one
  segment streams and false once all settle.
- Update `chat_client_presentation_test.go`, `chat_client_time_empty_test.go` and
  `chat_client_reasoning_test.go` where they pinned separate per-segment DOM
  nodes. Run `go test -count=1 -timeout 180s ./internal/webui`.

---

## No WebUI menu shortcut to set collapse state of all cards, tool calls, or thinking blocks

### Observed behavior
WebUI only offers a single expand/collapse-all icon button
(`#gchat-disclosure-toggle`). There is no top-bar dropdown menu letting the user
select the collapsed/expanded state of all cards, tool calls only, or thinking
blocks only.

### Expected behavior
A menu option on top of the WebUI opens a dropdown where the user can choose the
state (expanded/collapsed) for all cards, for tool calls, and for thinking
blocks — applying to both existing cards and future cards without a full stream
rebuild.

### Root cause / code explanation
- `disclosureState` (`chat-ui.js`) maps disclosure keys (`<id>:tool`,
  `<id>:reasoning`, `<id>:activity`) to `{open, streaming}`; `disclosuresExpanded`
  is a single global boolean-or-null default used by `disclosureOpenFor` and
  `fillToolItemContent`.
- `setDisclosuresExpanded` flips that one global flag and re-renders disclosures
  globally; there is no per-kind default or per-kind bulk setter, and no
  dropdown UI exposing per-kind state.

### Fix plan
- Add a top-bar dropdown trigger button (`#gchat-display-menu-btn`) in the
  right-hand icon group of `#gchat-topbar` with `aria-haspopup="true"`,
  `aria-expanded`, `aria-controls="gchat-display-menu"`.
- Mount `#gchat-display-menu` outside `#gchat-topbar` (appended to `.gchat-main`)
  because it contains `<select>` controls. Close on Escape and outside
  `pointerdown`. Keep `#gchat-disclosure-toggle` in DOM (inside this menu or
  adjacent) with its existing icon and `setDisclosuresExpanded` click behavior.
- Add scoped disclosure defaults/state:
  - Track optional per-scope overrides (`toolDefaultOpen`, `thinkingDefaultOpen`)
    or bulk-update `disclosureState` for every matching key and set the matching
    scope default for future items.
  - Add `setDisclosureScopeOpen(scope, open)` for `scope` in
    `"all" | "tool" | "thinking"`: updates all matching `disclosureState` entries
    and flips existing `<details>` nodes in `#gchat-stream` directly
    (`det.open = open`) without touching `<li>` identity or rebuilding the
    stream, then syncs each select's displayed value.
  - Populate `#gchat-display-menu` with:
    - `#gchat-disclosure-toggle` (existing all-cards toggle icon + label row) and
      Expand all / Collapse all controls.
    - Tool calls state select `#gchat-tool-state-select` (`Expanded`/`Collapsed`).
    - Thinking state select `#gchat-thinking-state-select`
      (`Expanded`/`Collapsed`).
  - Keep `disclosureState` accurate on manual `<details>` toggles via a delegated
    `toggle` listener on `#gchat-stream` (or reading `details.open` when
    applying bulk state).

### Test approach and validation steps
- Add `TestTopMenuSetsToolAndThinkingCollapseIndependently` (goja): render a
  tool card and a thinking card, record `<li>` identities; open
  `#gchat-display-menu-btn` and set `#gchat-tool-state-select` to `collapsed` →
  assert all `details.gchat-tool` have `open === false`, `details.gchat-thinking`
  open state unchanged, `<li>` node identities unchanged, and newly streamed tool
  cards also start collapsed. Repeat for thinking-only and all; close menu via
  Escape and outside click.
- Run `go test -count=1 -timeout 180s ./internal/webui`.

---

## Collapsed cards lack content previews and a streaming ticker in the title

### Observed behavior
Collapsed tool cards show mostly static/partial detail (only edit/write path or
search query via `toolCallDetail`; bash command not included; no diff change
size), and collapsed thinking blocks show only `Think` with no preview of what
was thought. Streaming content inside a collapsed card is invisible in the
title.

### Expected behavior
Collapsed titles summarize their content:
- bash (and shell/terminal commands): beginning of the command.
- edit/write: file name plus change size when it fits (e.g. `+12/-3` or byte
  delta from diff/content).
- thinking: beginning of the thinking message.
While the item is streaming and collapsed, the title preview acts as a ticker
of the content (live moving preview), stopping when expanded or settled.

### Root cause / code explanation
- `fillToolItemContent` (`chat-ui.js` ~lines 3979-3995) renders
  `.gchat-tool-summary-text` from `toolCallDetail(tool)` (`~3956`), which only
  extracts `parsed.path || parsed.file || parsed.filename` for `edit`/`write`
  and `query` for `search`, ignores bash `command`, and never computes change
  size from `tool.diff` (`[]DiffLine` with `kind` `add`/`del`/`ctx`) or content
  length. It shows the same summary whether `details.open` is true or false.
- `renderThinkingRegion` (~line 3841) creates `<summary>` with only
  `"Think…"` / `"Think"`, no preview span.
- No ticker timer exists for disclosure summaries (the only `G._clock` ticker
  loop in `chat-ui.js` is `syncSpinnerAnim`).

### Fix plan
- Add a `gchat-preview` span inside `<summary>` for both tool cards and thinking
  regions; CSS rule `details[open] > summary .gchat-preview { display: none; }`
  hides the preview whenever expanded so toggling never needs re-rendering.
- Add pure helper `toolPreviewText(tool)`:
  - Parse `tool.args` JSON safely.
  - bash/shell/terminal (name match or `parsed.command` string): first line /
    whitespace-collapsed beginning of command, `cleanPlain` + truncate to ~72
    chars with `…`.
  - edit/write: file name/path (`parsed.path || parsed.file_path || parsed.file
    || parsed.filename`) plus change size when available and short enough to
    fit: count `kind === "add"` and `kind === "del"` lines in `tool.diff` →
    `+A/-D` (fallback: change size in bytes/lines from parsed content or
    `output` size when diff is empty and content known, else omit size).
  - Other tools: existing `toolCallDetail` or `tool.summary`.
- Add `thinkingPreviewText(item)` returning the beginning (~80 chars,
  whitespace-collapsed, `cleanPlain`) of thinking text.
- Implement a streaming preview ticker (`syncPreviewTicker`) modeled on
  `syncSpinnerAnim`:
  - Track collapsed streaming disclosures (thinking items with
    `item.streaming === true`, tool items with `tool.status === "running"` or
    `"pending"`) and their preview nodes; while a node is collapsed and
    streaming, cycle a sliding window of its preview text on `G._clock` every
    ~350ms so the title visibly ticks through content during streaming.
  - Key timer lifecycle on a signature of active streaming keys so normal
    renders do not reset or multiply timers, and stop/clear timers completely
    once no collapsed streaming item remains (expanded or finished).
  - Preview text also refreshes from `reconcileStream` updates.

### Test approach and validation steps
- Add `TestCollapsedToolAndThinkingPreviews` (goja): assert bash summary
  preview contains command beginning; edit/write preview contains file name
  and `+N/-M` from `diff`; thinking summary preview contains beginning of
  thinking message; CSS contains `details[open]` preview-hide rule.
- Add `TestCollapsedStreamingPreviewTicksAndStops`: create a collapsed
  streaming thinking/tool item with long content, assert preview text changes
  after `window.__advance(350)` without changing `details.open`, then expand
  (or settle item) and advance clock — assert ticker stops and timer does not
  fire further updates.
- Run `go test -count=1 -timeout 180s ./internal/webui`.

---

## `goa attach` redraws too much (full-screen clears and stamp storms)

### Observed behavior
`goa attach` visibly repaints/redraws far too often: flickering screen clears,
repeated whole-screen repaints on attach and while output streams, and long
freezes/redraw storms when the transcript scrolls or history is re-emitted.

### Expected behavior
`goa attach` paints minimally and coalesces output like a well-behaved terminal
client: steady-state updates repaint only changed rows (usually 1-2 rows),
initial attach paints once from the authoritative snapshot, and each logical
frame reaches the terminal in one contiguous write instead of a storm of small
writes.

### Root cause / code explanation
1. Double full snapshot on every connect (`server.go` `handleWS` + `client.go`):
   - `handleWS` (~line 641) always sends `AttachFrame` (`Full: true`) before
     `ReadLoop`.
   - Client `attachAndServe` (`internal/attach/client.go` ~lines 312-315) calls
     `c.screen.Start()` and `sendResize()` and immediately queues
     `hello{since: c.lastSeq}` (`since: 0` on first attach).
   - `Server.resyncer` (`server.go` ~line 704) applies `helloThrottle` only when
     `plane == PlaneBlocks`, so cells `hello{since: 0}` reaches
     `VirtualTerminal.Resync` (~line 698) where `since != 0` guard fails for `0`
     and returns `AttachFrame(plane)` again. Result: two full snapshots on every
     fresh attach and every reconnect, plus a redundant resize round trip.
2. `Screen.repaintAll` (`internal/attach/render.go` ~line 369) emits
   `clearScreen` (`\x1b[2J\x1b[H`) and repaints all rows on every `f.Full`,
   geometry change, or `batch.Replace` / `len(batch.Rows) > s.rows` event. The
   TUI compositor's resize/replay path emits `CSI 3J` wipe + transcript batches
   frequently (`replacePending`), and each one triggers `clearScreen` + full
   repaint even when painting every row would overwrite every cell anyway.
3. `writeTranscript` (~lines 339-351) stamps each transcript row individually
   with `cup(1,1)` + runs + `cup(s.rows,1)` + `"\n"` — thousands of tiny
   `WriteString` calls and thousands of physical screen scrolls when a large
   `Replace` batch (or a snapshot batch split into separate scrollback
   messages) arrives. `Scrollback` then also repaints `lastPatches` again.
4. `Screen.paintRow` writes every row in `f.Patches` without checking whether
   the row's runs actually changed from what is already on screen, and writes
   each row/patch as separate small `WriteString` syscalls to the pty, so the
   terminal renders partial/torn intermediate states.
5. `VirtualTerminal.Resize` (`internal/webui/terminal.go` ~line 347) calls
   `v.grid.Resize` + `v.publish(true)` (publishing a full snapshot immediately)
   before invoking `onResize` (`engine.RequestRender`), which then renders the
   engine layout at the new width and publishes a second full frame.

### Fix plan
- Server (`internal/webui`):
  - Apply `helloThrottle` (at least `helloAttachGrace` and `helloReplyInterval`)
    to `PlaneCells` in `resyncer` too so an `AttachFrame` already in flight is
    not duplicated by a connect-time `hello`.
  - In `VirtualTerminal.Resize`, avoid publishing a throwaway pre-layout full
    frame before `cb()` — fire engine resize callback and let the engine's
    render publish once (or coalesce the synchronous pre-publish so only one
    authoritative post-resize frame is sent). Cover existing resize tests.
- Client `Screen` (`internal/attach/render.go`):
  - Buffer all escape sequences and row bytes for one logical update into a
    single `strings.Builder` and flush with one `s.out.WriteString(buf.String())`
    per `Frame`/`Attach`/`Stop` call.
  - Remove `clearScreen` from `repaintAll`: painting every model row at
    `cup(r+1,1)` with runs + SGR reset + `eraseBelow` (`EL`) already overwrites
    every row on screen; `Start()` does the initial clear once only.
  - Skip painting rows whose rendered runs equal what is already physically on
    that terminal row (`runsEqual` comparison on normalized runs).

### Test approach and validation steps
- Add `TestAttachConnectSendsSingleFullSnapshot` (webui): dial WS with
  `plane=cells`, send `hello{since:0}` immediately, assert only one initial full
  frame is delivered in the attach grace window.
- Add `TestAttachScreenFullRepaintDoesNotClearScreenOrDuplicateUnchangedRows`:
  feed two identical `Full` frames and partial delta frames to `Screen` backed
  by a `tui.TermEmulator` + write counter; assert zero `\x1b[2J` after `Start()`,
  unchanged rows emit zero paint bytes, and each `Frame` performs one
  `WriteString` call.
- Run `go test -count=1 -timeout 180s ./internal/webui` and
  `go test -count=1 -timeout 300s ./internal/attach`.

---

## `goa attach` produces duplicate lines and missing lines on screen and in scrollback

### Observed behavior
Lines appear twice (both in native scrollback and on screen), and other lines
never appear or vanish after scrolls, resizes, reconnects, or when a second
client attaches to the same server session. After a scroll batch arrives the
upper part of the terminal screen shows shifted/blank/wrong content.

### Expected behavior
Every transcript row enters native scrollback exactly once and every live screen
row matches the server's screen at its revision — identical to what the TUI
renders, stable across bursts, resizes, reconnects and multiple simultaneous
attachments.

### Root cause / code explanation
1. `wsClient` drops delta frames silently (`internal/webui/transport_ws.go`
   ~lines 141-173):
   - `enqueueFrame` loops `case <-c.frames:` popping queued frames until the
     channel is EMPTY before pushing the new frame — so `c.frames` holds at most
     one frame regardless of `wsQueue = 8`. Any frame still queued when the next
     publish happens is discarded.
   - `CellGrid.Patches()` (`cells.go` ~line 457) computes deltas against `g.prev`
     and advances `g.prev` once per publish on the server. Dropping frame F_k
     therefore permanently drops its row changes from clients — frames F_{k+1}
     contain only the delta from F_k, not from what the client last painted.
2. `wsClient` splits frames from their transcript batches and reorders them:
   - `Send` strips `p.Scrollback` off the queued frame and puts it in a separate
     `batches` channel; `writeLoop` prefers `frames` (`writeReadyFrame`) over
     `batches` and `outboundIsOver` selects randomly between ready channels.
   - Later frames can be written before an earlier frame's scrollback batch.
3. Late `Screen.Scrollback` corrupts the physical screen (`render.go`
   ~lines 312-330 and 339-351):
   - By the time `MsgScrollback` arrives after `MsgFrame` (possibly after a
     later frame too), the frame patches have already painted onto the physical
     screen without scrolling it.
   - `Scrollback` calls `writeTranscript(batch)`, which overwrites screen row 1
     with each batch row and emits `"\n"` at `cup(rows,1)`. Each newline scrolls
     the physical screen UP, shifting the already-painted live screen content
     and blanking bottom rows. Then `Scrollback` repaints ONLY `s.lastPatches`
     (often just one changed row like the spinner/editor row), leaving all other
     rows shifted/missing on the physical terminal. Those shifted lines also
     pollute native scrollback on subsequent scrolls → duplicate lines both in
     scrollback and on screen.
4. `FullFrame()` mutates shared diff/scrollback state (`terminal.go` ~lines
   625-633 and `cells.go` `FullPatches`/`TakeScrollback`):
   - `FullFrame()` calls `v.grid.FullPatches()`, which overwrites `g.prev` (the
     shared diff baseline used for the NEXT broadcast delta!) and clears
     `stateDirty`. Any rows changed between last publish and this snapshot are
     now baselined into `g.prev` without being sent to already-connected clients
     → those clients never receive those changes ("missing line").
   - It also calls `v.grid.TakeScrollback()`, which advances global
     `sentScrollback` and clears `replacePending` → steals unscrolled transcript
     rows and the `Replace` flag from existing clients (their transcript then
     appends instead of replacing → duplicated seam/lines).
5. Attach snapshot race with hub fan-out (`server.go` `handleWS` ~lines 607-642):
   - `s.hub.Attach(client, plane)` runs BEFORE `AttachFrame` is built and
     `sendFrame(client, attach)` is called. Concurrent hub publishes can enqueue
     delta frames into the client's queue before its snapshot, or between
     snapshot build and send.
6. `goa attach` client ignores frame sequence (`internal/attach/client.go`
   ~lines 366-382):
   - `onFrame` paints every frame immediately (`c.lastSeq = f.Seq`), never
     ignoring stale/duplicate `seq`, never detecting a skipped `seq` gap, and
     never sending `hello{since: lastSeq}` to heal a missed delta. (Compare
     browser `app.js` `acceptFrame` which drops stale seqs and requests resync
     on delta gaps.)

### Fix plan
Server transport (`internal/webui`):
- Replace `wsClient` split `frames` + `batches` channels with ONE bounded FIFO
  queue of `*Payload` (keeping `Data` and `Scrollback` together on each item).
  Never silently drop delta frames: when full, `Send` returns `false` so the
  hub's existing slow-client policy closes the client (`slow_client` bye) and
  the client reconnects for a clean full snapshot. Update slow-client tests to
  pin lossless FIFO + explicit slow-drop instead of silent delta loss.
- In `writeFrame`, write `p.Scrollback` (when non-empty) IMMEDIATELY before
  `p.Data` in the same ordered queue item. `EncodeScrollback` already stamps
  `seq = f.Seq`. Browser `app.js` handles `scrollback` and `frame` messages in
  separate containers (`#scrollback` transcript DOM vs grid rows) so
  batch-before-frame is safe there; `goa attach` can hold the batch and apply
  it atomically with its matching frame.

Server grid/snapshots (`internal/webui` `cells.go`, `terminal.go`, `server.go`):
- Add non-mutating snapshot builders:
  - `CellGrid.SnapshotPatches()` — full row patches for all rows without
    touching `g.prev` or `stateDirty`.
  - Non-consuming scrollback snapshot for `FullFrame` that reads retained
    scrollback rows (with their absolute `Row` indices) without advancing
    `sentScrollback` or clearing `replacePending`.
- Change `FullFrame()` to use these non-mutating builders so attaching or
  resyncing one client can never alter diff baselines or transcript shipment
  for any other client.
- Track scrollback delivery per client by absolute `Row` index so snapshot rows
  aren't duplicated by subsequent incremental batches that overlap the snapshot
  (`goa attach` keeps `nextScrollbackRow` high-water mark and skips batch rows
  with `rp.Row < nextScrollbackRow` unless `Replace`; `app.js` `onScrollback`
  skips already-appended `row` indices and resets its mark on `sbr`).
- In `handleWS`: run `ensureLegacyRender` and handshake geometry `Resize`
  before snapshotting; build and `sendFrame(client, attach)` BEFORE
  `s.hub.Attach(client, plane)` registers the client for broadcasts, so the
  snapshot is always the first frame on the socket and subsequent hub deltas
  follow contiguously.

Client protocol handling (`internal/attach/client.go`):
- Pair a pending `MsgScrollback` (keyed by its `seq`) with its `MsgFrame` of the
  same `seq` so `Screen.Frame(f, &batch)` applies both in one step. Flush or
  discard an orphan batch if a different `seq` frame follows (after seq-gap
  handling resyncs anyway).
- Track `lastSeq`: accept the initial `AttachFrame` full snapshot on each new
  connection as base; ignore non-full frames with `f.Seq <= c.lastSeq`; on a
  delta gap (`!f.Full && lastSeq != 0 && f.Seq > lastSeq + 1`) send a throttled
  `hello{since: c.lastSeq}` and skip the gapped delta (do not paint on a missing
  base) until a full snapshot arrives.

### Test approach and validation steps
- WebUI unit tests:
  - `TestWSDeliversEveryDeltaFrameWithoutSilentDrops`: queue several delta
    frames faster than writer drain and assert every frame's patches arrive in
    order with its scrollback batch directly before its frame (or slow-drop
    only after configured bound — assert no silent single-frame loss).
  - `TestAttachFrameSnapshotDoesNotStealStateFromExistingClients`: connect
    client A, scroll output with a pending `replacePending`/unshipped rows,
    build `FullFrame` for client B, then publish — assert client A still
    receives all transcript rows exactly once (with correct `Replace`) and all
    row deltas.
  - `TestWSSnapshotPrecedesHubDeltasForJoiningClient`: concurrent publish
    during WS connect → client receives `Full` snapshot first, then contiguous
    `seq` deltas.
- Terminal emulator parity tests: apply client `Screen` output into a fresh
  `tui.TermEmulator` and compare both visible rows and scrollback rows against
  the server's `CellGrid` rows after every phase.

---

## `goa attach` misses typed input (keys and pastes do not reach the editor/session)

### Observed behavior
Typing in `goa attach` loses keys, modified keys (Backspace/Ctrl/Shift/Enter
variants) or bursts of characters, and short/multi-line pastes do not insert as
expected — making input unreliable or seemingly missing.

### Expected behavior
Keystrokes and pastes in `goa attach` reach the remote session identically to
typing directly on a local TUI terminal, with no keys dropped during bursts or
while frames are streaming.

### Root cause / code explanation
1. Client `ProcessTerminal` turns on keyboard protocols that the remote server
   cannot decode (`tui/terminal.go` `Start` / `queryKitty` / `enableModifyOtherKeys`):
   - `ProcessTerminal.Start` pushes Kitty flags 7 (`\x1b[>7u` = disambiguate +
     report event types + report alternate keys) on the LOCAL terminal, and if
     no Kitty response arrives within 150ms it writes `\x1b[>4;2m` (xterm
     modifyOtherKeys mode 2).
   - With modifyOtherKeys=2, keys such as Ctrl+C/Ctrl+D arrive as
     `\x1b[27;5;99~` / `\x1b[27;5;100~` and Shift+Enter as `\x1b[27;2;13~`.
     Server `handleKey` → `decodeKeyForRouting` → `decodeCSI` →
     `parseCSIModifier` + `decodeStandardCSI` (`tui/keys.go`) strips `"27"`
     before `"~"`, looks up `"~"`, finds nothing and returns `""` — the key is
     dropped.
   - With Kitty flags=7, event-type subparameters (`\x1b[97;1:3u`) and alternate
     key params (`code:shifted`) are produced on a terminal whose modes the
     server `VirtualTerminal` never negotiated (`tui.TUI` thinks `VirtualTerminal`
     is a plain terminal).
   - Note `TUI` on server expects `handleKey(data)` to receive canonical raw
     sequences/bytes (or `decodeKeyForRouting` key names). The browser avoids
     this problem by sending normalized `KeyEvent`s encoded via `EncodeKey`;
     `goa attach` forwards raw local-protocol sequences blindly over `MsgInput`.
2. Outbound send queue overflow strands keystrokes forever while connected
   (`internal/attach/client.go` `sendInput` ~lines 426-440 and `queue` ~lines
   514-530):
   - `sends` is a 64-slot channel with non-blocking `select ... default:`.
   - When `queue` returns `"send queue full"`, `sendInput` appends bytes to
     `c.pendingInput` — but `replayPending()` is ONLY called in `attachAndServe`
     right after dialing. Nothing flushes `pendingInput` while the socket
     stays up, so overflowed keystrokes sit in memory until a disconnect!
3. Client `ProcessTerminal` + raw rendering writes share `os.Stdout` with
   protocol queries (`queryKitty` writes directly to `os.Stdout` instead of the
   injected `writer`), and `StdinBuffer` emits bare Escape immediately if a
   single `\x1b` is read apart from its CSI tail (mitigated by
   `escapeDebounce` in `readLoop` only when `n == 1`).
4. (Rendering side of missing echo) Even when input reaches the server editor,
   `wsClient` dropping delta frames or a second stale `Full` snapshot arriving
   after echo (see previous item) wipes echoed characters from the client's
   screen so it looks like typing did nothing.

### Fix plan
- Add a clean input mode on `tui.ProcessTerminal` for attach (e.g.
  `NewProcessTerminalAttach()` or `ProcessTerminal` option struct) that:
  - Enters raw mode and enables bracketed paste (`\x1b[?2004h`) as today, but
    does NOT push Kitty keyboard flags and does NOT enable modifyOtherKeys, so
    local keys arrive as standard VT bytes (`\r`, `\x7f`, `\t`, `\x1b[A`, control
    bytes `0x01`..`0x1a`, UTF-8 runes) which server `decodeKeys` decodes
    identically to a local TUI session.
  - Tracks `kittyPushed` explicitly; `Stop()` emits `\x1b[<u` Kitty pop ONLY if
    `kittyPushed` is true, and resets modifyOtherKeys only if it enabled it —
    never popping a parent terminal's own Kitty stack.
  - Keeps `StdinBuffer` bracketed-paste assembly (strips `\x1b[200~`/`\x1b[201~`
    and delivers paste content as one non-escape string, which server
    `decodeKeyForRouting` passes through unchanged for editor paste handling).
- Fix `sendInput` flush so keystrokes are never stranded in `pendingInput` while
  connected:
  - Drain `pendingInput` from the writer goroutine itself (e.g. dedicated input
    queue protected by `pmu` with an `inputWake` channel of capacity 1, drained
    by `writeLoop` whenever a live `conn` exists; `sendInput` appends under `pmu`
    and signals `inputWake` non-blockingly, never failing into a black hole).
  - Clear `pendingInput` on detach/finish.
- `client.go` already forwards one decoded event per `MsgInput`; with standard
  VT bytes from attach terminal mode, Enter/Backspace/arrows/UTF-8/paste all
  reach `s.term.Input` cleanly (and fix items above prevent echo frame loss).

### Test approach and validation steps
- `TestProcessTerminalAttachModeAvoidsKittyAndModifyOtherKeys` (pty unit test on
  `tui.ProcessTerminal`): Start in attach mode under a pty, write marker input,
  assert emitted terminal mode sequences contain `\x1b[?2004h` and do NOT
  contain `\x1b[>7u` or `\x1b[>4;2m`; assert `Stop()` does not emit `\x1b[<u`
  pop; typing `a`, `\r`, `\x7f`, `\x1b[A` yields standard events.
- `TestAttachSendInputFlushesWithoutReconnect`: construct `Client` with live
  test WS server and tiny/saturated `sends` queue or concurrent burst of 500
  keystrokes; assert all 500 arrive at server handler without reconnecting.
- End-to-end pty attach test: type >120 characters in fast bursts, Backspace
  corrections, Enter submit and a short paste (`"hi"`, multi-line paste) into
  `goa attach`; assert remote editor text matches exactly and submitted prompt
  appears on server.

---

## Ctrl+C in `goa attach` stops the session/server instead of exiting attach

### Observed behavior
Pressing Ctrl+C inside `goa attach` forwards Ctrl+C to the remote session (where
`TUI.handleCtrlC` cancels generation, clears the editor or triggers session/app
quit) instead of exiting `goa attach` locally. Stopping the server/session from
the attached terminal is wrong for a detachable client.

### Expected behavior
Ctrl+C in `goa attach` exits the local `goa attach` TUI client cleanly (exit
code 0, terminal restored to normal mode with cursor visible and auto-wrap on)
without sending Ctrl+C to the server and without stopping the server or its
session. `Ctrl+]` also keeps working as detach. Server shutdown remains an
explicit separate action (`goa server stop`, server console Ctrl+C, or `/quit`
inside the session).

### Root cause / code explanation
- `internal/attach/client.go` `Run` (~lines 150-155) only checks
  `if in == DetachKey` (`"\x1d"`) in `term.Start` input callback; every other
  sequence goes straight to `c.sendInput(in)` → `MsgInput` → server `s.term.Input`
  → `tui.TUI.handleKey` → `handleCtrlC`.
- On server, `tui/tui_keys.go` `handleCtrlC` cancels active turns and triggers
  quit behavior on repeated Ctrl+C, which stops the session (`engine.Stop` /
  session end) that `goa server` owns. Because `goa server` runs the session in
  the server process (`RunContext`/`RunChatContext`), quitting that session can
  terminate the whole server loop (`watchStopContext`/`done` handling in
  `internal/app/app.go` / `app_chat.go`).
- When Ctrl+C arrives via Kitty (`\x1b[99;5u`) or modifyOtherKeys
  (`\x1b[27;5;99~`) or bundled with adjacent bytes in one read chunk,
  exact-string matching would miss it even if added naively for `"\x03"` only.
- `internal/app/attach.go` `attachUsage` currently explicitly documents that
  Ctrl+C "belongs to the session, not to attach" and must be updated to the new
  contract. Signal detach (`SIGINT` via `signal.NotifyContext`) already exits
  cleanly with `"goa attach: detached"` and exit 0 — local Ctrl+C interception
  can use the same clean-detach path (`c.finish(nil)`).

### Fix plan
- In `attach` (`client.go`), add a pure input-intercept helper
  `isLocalDetachInput(s string) (detach bool, forward string)` (or equivalent)
  that detects local detach chords:
  - Exact detach events: `DetachKey` (`\x1d`), `"\x03"`, Kitty CSI-u `"\x1b[99;5u"`,
    modifyOtherKeys `"\x1b[27;5;99~"`.
  - Also detect `"\x03"` inside a multi-byte non-bracketed-paste input chunk
    (splitting so bytes before/after Ctrl+C are not forwarded on detach) so a
    bundled Ctrl+C never leaks to the server. Ignore `\x03` occurring inside
    literal paste payload if `ProcessTerminal` delivers paste distinctly —
    simpler and safe: treat `\x03` outside pasted text as detach (terminal
    rarely emits literal `0x03` in normal typing; bracketed paste strips
    wrappers into one event — guard paste events by not treating multi-line
    paste body bytes as detach unless user pressed raw Ctrl+C, or track
    `StdinBuffer` paste flag — choose explicit handling and test both).
  - On detach: call `c.finish(nil)` (marks `detached`, closes socket to unblock
    read loop, closes `done`) so `serve` returns `nil` and `Run`'s
    `defer c.term.Stop()` restores the terminal.
- Ensure screen teardown (`c.screen.Stop()`) runs on all exits so DECSTBM region
  reset, SGR reset, cursor show and auto-wrap on are emitted (order before/after
  `term.Stop()` verified under real pty).
- Update `attachUsage` (`internal/app/attach.go`) and any attach help text in
  `cli_help.go` to document `Ctrl+C` and `Ctrl+]` both as local detach/exit
  (session and server keep running) and `/quit` or `goa server stop` as explicit
  server/session stop.

### Test approach and validation steps
- Unit tests (`internal/attach`):
  - `TestAttachInputCtrlCDetachesLocallyWithoutSendingToServer`: feed `"\x03"`
    (and CSI-u/CSI-mod forms) to client input handler with a recording WS
    server; assert client exits cleanly (`serve` returns nil) and zero `input`
    messages containing Ctrl+C were sent to server.
  - `TestAttachInputDetachKeyStillDetaches`: `"\x1d"` keeps detaching cleanly.
- Real pty process test (`internal/app/attach_pty_e2e_unix_test.go` — update any
  existing test that assumed `\x03` is forwarded to the remote session!):
  - Start real server + compiled `goa attach` under pty, start a busy turn or
    type partial text, send `\x03` to the attach pty; assert attach exits 0
    within 4s, `\x1b[?25h` (caret restored) and auto-wrap restored, server
    `/healthz` still 200, session still attached-capable and busy turn still
    running (not cancelled).
  - Re-attach afterwards to prove session and server are fully usable.

---

## TUI startup mascot was replaced (terminator gopher head) instead of staying unchanged

### Observed behavior
The TUI splash mascot no longer matches the established Goa TUI mascot. Commit
`11f9bb34` (`feat(mascot): terminator gopher head — TUI splash art + webui icon`)
replaced `goaMascot` in `tui/header.go` with a 10-row x 38-column terminator
Gopher head (sunglasses bar, red lens `38;5;196`, two teeth, `\u2584` half-blocks
with explicit black `48;5;0` backgrounds on many cells).

### Expected behavior
The mascot in the TUI must NOT be changed: the TUI splash renders the original,
pre-`11f9bb34` `goaMascot` ANSI art verbatim (9 rows, original colors and spacing).
Scope is TUI-only: `internal/webui/assets/goa-icon.png` (WebUI favicon/sidebar
icon) is not part of this revert and stays as-is unless separately requested.

### Root cause / code explanation
- `goaMascot` in `tui/header.go` (~lines 203-212) is the single embedded ANSI art
  string rendered by `Header.Render` (`mascotLines := strings.Split(goaMascot, "\n")`
  in `renderMascotLogoBand` / `renderSideBySide`).
- Commit `11f9bb34` overwrote that string in place (9 rows -> 10 rows, different
  palette and hardcoded black cell backgrounds that paint dark boxes on non-black
  terminal backgrounds). The exact prior art is available via
  `git show 11f9bb34~1:tui/header.go` (the `goaMascot` var block).
- Existing tests derive expectations from `goaMascot` dynamically
  (`TestHeader_MascotSurvivesLogoBand` in `tui/header_test.go`,
  `MascotFirstRow()` used by `internal/app/webui_b3_geometry_test.go`), so they
  pass with ANY mascot art and did not catch the unwanted replacement.

### Fix plan
- Restore `goaMascot` in `tui/header.go` byte-for-byte to the value from
  `11f9bb34~1` (9 rows, original `\u2584`/`\u2580` half-block art and SGR colors).
  Do not touch `internal/webui/assets/goa-icon.png` or `tui/logo.ansi`.
- Do not change `Header.Render` band layout logic (wide = mascot + logo side by
  side with 2-col gap, medium = logo only, narrow = info only) — restoring the
  narrower/shorter 9-row art automatically flows through `maxLineWidth` and
  `renderSideBySide`.

### Test approach and validation steps
- Add `TestHeader_TUIMascotMatchesCanonicalArt` in `tui/header_test.go`: compare
  `goaMascot` byte-for-byte against a canonical golden fixture (e.g.
  `tui/testdata/header_mascot.ansi` holding the exact pre-`11f9bb34` art) so any
  future edit to the TUI mascot fails CI unless explicitly intended. Verify this
  test FAILS before restoring `goaMascot` and passes after.
- Keep `TestHeader_MascotSurvivesLogoBand`, `TestHeader_Wide_*`,
  `TestHeader_Medium_*`, `TestSessionReplay_MascotNeverRedrawn` and the
  `MascotFirstRow()` geometry tests green; run each separately:
  - `go test -count=1 -timeout 120s ./tui`
  - `go test -count=1 -timeout 180s ./internal/app -run 'Mascot|Geometry|B3'`
- Render `NewHeader("goa", version).Render(200)` in a real pty / filmstrip (or
  `goa` startup screenshot) on both dark and light terminal backgrounds and
  visually confirm the original mascot appears unchanged beside the logo with no
  black background box artifacts.

---

## Cross-platform Windows `go vet` fails on unix-only syscalls in untagged test files

### Observed behavior
Running the CI cross-platform vet check `GOOS=windows GOARCH=amd64 go vet ./...`
(`darwin` and `linux` pass) fails on two `_test.go` files that have no build
constraints:
- `internal/webui/chat/read_attach_routes_test.go:629:20: undefined: syscall.Mkfifo`
  (`mkfifoOrFatal`, called from `newFilePreviewFixture` to create
  `filepath.Join(root, "pipe")`).
- `internal/app/orchestrator_stream_bench_test.go:147:20: undefined: syscall.Getrusage`
  (`getProcessCPUSeconds`, called by stream benchmark helpers at lines 202/225).
CI (`.github/workflows/build.yml`, "Vet (cross-platform)") vets linux, darwin, and
windows, so Windows CI vet fails on HEAD.

### Expected behavior
`GOOS=windows GOARCH=amd64 go vet ./...` (as well as linux, darwin, and native)
passes with exit 0 while keeping FIFO file-preview coverage on Unix and working
test compilation and semantics on Windows.

### Root cause / code explanation
- `mkfifoOrFatal` calls Unix-only `syscall.Mkfifo` directly in an untagged test
  file. The fixture's `?path=pipe` case asserts `403 path_outside_workspace`
  (same fixture directory `env.root` is outside the workspace — `?path=adir`,
  created with plain `os.Mkdir`, also expects `403 path_outside_workspace`), so
  path-outside-workspace rejection fires before file-type inspection.
- `getProcessCPUSeconds` calls Unix-only `syscall.Getrusage` directly in an
  untagged benchmark helper file.

### Fix plan
- Move `mkfifoOrFatal` out of `read_attach_routes_test.go` into:
  - `internal/webui/chat/read_attach_mkfifo_unix_test.go` (`//go:build unix`)
    using `syscall.Mkfifo(path, 0o600)` unchanged.
  - `internal/webui/chat/read_attach_mkfifo_windows_test.go` (`//go:build windows`)
    writing a placeholder regular file with `os.WriteFile(path, ..., 0o600)`
    (outside-workspace gate still returns 403 `path_outside_workspace` just like
    the plain `adir` case).
  (Use `!unix` or `windows` tags matching the two build targets — only darwin/
  linux/windows are shipped; cover `unix` and `windows` explicitly, or `unix`
  and `!unix` so any non-unix GOOS compiles.)
- Move `getProcessCPUSeconds` out of `orchestrator_stream_bench_test.go` into:
  - `internal/app/orchestrator_stream_cpu_unix_test.go` (`//go:build unix`)
    using `syscall.Getrusage(syscall.RUSAGE_SELF, &ru)` unchanged (drop
    `"syscall"` import from `orchestrator_stream_bench_test.go` if unused).
  - `internal/app/orchestrator_stream_cpu_windows_test.go` (`//go:build windows`)
    using `golang.org/x/sys/windows` `GetCurrentProcess()` + `GetProcessTimes`
    summing `kernel` + `user` `Filetime` intervals (100 ns units) into seconds
    (signatures verified in `golang.org/x/sys@v0.47.0/windows`).
  (Use `unix` / `!unix` pair so non-unix non-windows platforms also build if any
  exist; verify which tags compile cleanly.)

### Test approach and validation steps
- Run each separately:
  - `GOOS=windows GOARCH=amd64 go vet ./...` → exit 0 (was exit 1).
  - `GOOS=linux GOARCH=amd64 go vet ./...` → exit 0.
  - `go vet ./...` → exit 0.
  - `go test -count=1 -timeout 120s ./internal/webui/chat -run 'ReadRoutes|FilePreview|Preview'`
  - `go test -count=1 -timeout 120s ./internal/app -run 'OrchestratorStream|StreamBench'`
- Commit as its own `fix(test): ...` commit moving this item to
  `docs/archive` with `**Resolution.**` and removing it from `bugs.md`.

---

## Pre-existing cyclomatic complexity above 12 budget in seven functions

### Observed behavior
`gocyclo -over 12 .` reports 7 functions above the project's max 12 cyclomatic
complexity budget (baseline captured 2026-12-29 on HEAD `fc7507bd`; `gocognit -over 15 .`
is 0 and `staticcheck ./...` is 0). CI complexity job uses `|| true`, so these
accumulated without failing CI:
1. `TestProjectorSpinnerChangedOp` — 17 — `internal/webui/chat/projector_ops_spinner_test.go:13`
2. `TestUixLoopStrikeWithBufferedCallsExecutesThem` — 14 — `internal/agentic/agent_tool_fix_uix_test.go:251`
3. `(*Agent).classifyPrematureStop` — 13 — `internal/agentic/agent_stream_heal.go:375`
4. `TestAttachPTYDetachExitsPromptlyAndKeepsServer` — 13 — `internal/app/attach_pty_e2e_unix_test.go:186`
5. `(*App).pushPluginSegments` — 13 — `internal/app/app.go:481`
6. `TestRunServerStopSelectsByAddrAmongSeveral` — 13 — `internal/app/server_stop_cli_test.go:152`
7. `TestServerStateAddRemoveRoundtrip` — 13 — `internal/app/server_stop_cli_test.go:74`

### Expected behavior
`gocyclo -over 12 .` reports 0 functions and `gocognit -over 15 .` remains 0, with
zero behavior change to production logic and identical test coverage.

### Root cause / code explanation
Long branching functions accumulate `if`/`for`/`case` paths in one function body
(test bodies repeat per-case assertions/loops instead of table-driven helpers;
production methods chain conditionals instead of early-return helpers). CI's
complexity step appends `|| true` (`.github/workflows/build.yml:61-62`), so it is
advisory only.

### Fix plan
- Refactor each remaining function above 12 (skip any already brought to ≤12 by
  an earlier attach/WebUI fix goal — check `gocyclo` on the files first):
  - Test functions: extract table-driven cases and small assertion helpers
    named after behavior (`assert...`, `run...Case`), keeping every existing
    scenario and assertion.
  - `(*App).pushPluginSegments` (`internal/app/app.go`): extract pure helpers for
    segment filtering/mapping/dedupe and change comparison (single
    responsibility per helper).
  - `(*Agent).classifyPrematureStop` (`internal/agentic/agent_stream_heal.go`):
    extract small single-condition classifiers or a rule table so the main
    classifier is a short dispatch loop / guard chain.
- Pure refactor only (`refactor` mode): do not change behavior; run package
  tests with `-race` before and after.

### Test approach and validation steps
- Run `go test -count=1 -race -timeout 180s` on each touched package
  (`./internal/webui/chat`, `./internal/agentic`, `./internal/app` — note
  `internal/app` with `-race` may take longer; use detached background run with
  exit-code file if >250s).
- Run `gocyclo -over 12 .` and `gocognit -over 15 .` separately (with
  `PATH="$PATH:/Users/muaddib/go/bin"`): both produce zero code warnings.
- Commit as `refactor: reduce pre-existing cyclomatic complexity below 12` moving
  this item to `docs/archive` with `**Resolution.**` and removing it from
  `bugs.md`.

---

## Execution order and closure checklist

Remaining work is executed as ordered fresh-context micro-goals via the `goal`
queue (one active goal at a time, fresh context per goal, one commit per bug
with per-bug `docs/archive/bugs.20261228-<slug>.md` + removal from this file in
that commit). Titles in quotes below are the exact `##` section titles above
owned by that step; remove a line from this list in the same commit that closes
the item (and renumber). Newly discovered issues are inserted at the front of
the active/next micro-goal's scope per the Global execution contract rule 3.

1. "Model detail is a two-line card and lacks the inline usage bar" (spec G1, goal 1).
2. "Busy spinner sits in the sidebar bottom instead of just above the input bar" (spec G2, goal 2 commit 1).
3. "Show reasoning and theme (\"System\") clutter the status area; no `/config` cog menu in the title bar" (spec G2, goal 2 commit 2).
4. "No WebUI menu shortcut to set collapse state of all cards, tool calls, or thinking blocks" (spec G8, goal 3 commit 1 — before previews so scope state exists).
5. "Collapsed cards lack content previews and a streaming ticker in the title" (spec G8, goal 3 commit 2).
6. "Modal content changes refresh the whole screen instead of only the modal" (spec G3, goal 4).
7. "Timestamped bubble (e.g. `08:24`) gets stuck at the bottom while new content arrives above it" (spec G4, goal 5 commit 1).
8. "Multiple Think blocks render for a single turn" (spec G4, goal 5 commit 2 — same goal context as item 7 because both touch `presentationItems`).
9. "`goa attach` misses typed input (keys and pastes do not reach the editor/session)" (spec G5, goal 6 commit 1 — input mode + queue flush; keep `TestAttachPTYDetachExitsPromptlyAndKeepsServer` gocyclo ≤12 if touched).
10. "Ctrl+C in `goa attach` stops the session/server instead of exiting attach" (spec G5, goal 6 commit 2).
11. "`goa attach` produces duplicate lines and missing lines on screen and in scrollback" (spec G6 + G7 client seq/batch pairing, goal 7 — server lossless FIFO, non-mutating `FullFrame`, snapshot-before-hub, `app.js` + attach scrollback `Row` dedupe, client `lastSeq`/gap recovery, `Screen.Frame(f, batch)` atomic parity).
12. "`goa attach` redraws too much (full-screen clears and stamp storms)" (spec G7 Screen painting + server `helloThrottle` on `PlaneCells` + `VirtualTerminal.Resize` coalescing, goal 8 — builds on item 11's `Screen`).
13. "Pre-existing cyclomatic complexity above 12 budget in seven functions" (goal 9 — one behavior-preserving refactor commit closing this one item after items 2–12 have landed any overlapping refactors).

(Match your item by exact `##` heading text in this file; remove its `##`
section and its numbered line here, then renumber the remaining lines.)

Final session closure (after items 1–13 are all committed and archived):
- `go vet ./...`
- `GOOS=linux GOARCH=amd64 go vet ./...` and `GOOS=windows GOARCH=amd64 go vet ./...`
- `go vet -tags e2e ./e2e/chatplane`
- `staticcheck ./...`
- `gocognit -over 15 .` and `gocyclo -over 12 .` (both zero code warnings)
- `go test -count=1 -race -cover ./...` (detached run with exit-code file if
  >250s; must exit 0 — log and fix any failure found per rule 3, archive, commit)
- PTY / filmstrip validation of actual terminal output for TUI and `goa attach`
  (guideline 5) and headless Chromium validation of WebUI layout/menus/modals/
  previews/presentation (targeted `e2e/chatplane` tests; shut down any manual
  `goa server` with `kill -9` after `ps` check and close browsers with
  `agent-browser close --all`, verifying `ps` clean).
- Verify `bugs.md` contains only guidelines, report format, and empty `# To fix`,
  tree clean, everything committed (never amend), and all closed items moved to
  `docs/archive` with `**Resolution.**`.

Before finishing the fix session (per guideline 6 — run each command separately,
never chained with `;` or `&&`):
- `go vet ./...`
- `go vet -tags e2e ./e2e/chatplane`
- `staticcheck ./...`
- `gocognit -over 15 .`
- `gocyclo -over 12 .`
- `go test -count=1 -race -cover ./...`
- PTY / filmstrip validation of actual terminal output for `goa attach` (guideline
  5) and headless browser validation of WebUI layout/modals/previews (always shut
  down any test `goa server` and browser processes afterwards; `kill -9` and verify
  with `ps` since `goa server` ignores SIGINT/SIGTERM).
- Move each verified and closed item to `docs/archive` per guideline 4, leaving
  this file with guidelines only, and commit each fix with a clear descriptive
  message (never leaving `internal/agentic/provider/models/api.json` dirty).
