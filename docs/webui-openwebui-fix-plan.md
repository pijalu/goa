# WebUI Open WebUI-style fix plan

**Status:** review complete; implementation plan ready
**Reviewed revision:** `79928ea238b48a51e8b964f85182aec949e65c5c` (`2026-12-27`)
**Scope:** the seven requested areas: tools, timestamps, response ordering, thinking/empty states, appearance, CSP safety, and terminal/shell navigation
**Review boundary:** no product behavior was changed for this audit. This document is the handoff for a separate implementation model.

## 1. Executive decision

Do **not** rebuild Native Chat around terminal cells, a framework, or an Open WebUI import. The existing Native Chat already has the correct foundation:

- `internal/webui/assets/chat.html:16-34` provides native sidebar, conversation, interaction dock, composer, modal, and live-region containers.
- `internal/webui/assets/chat.html:39-42` loads five local, deferred scripts in a fixed order; no CDN or bundler is involved.
- `internal/webui/chat/model.go:112-133` already defines semantic `ChatItem` data, including stable IDs, turn IDs, timestamps, streaming state, and metadata.
- `internal/webui/assets/chat.js:585-648` reduces ordered message operations; `internal/webui/assets/chat-ui.js:3418-3515` performs keyed DOM reconciliation by `data-item-id`.
- `internal/webui/chat_page.go:21-35,65-87` embeds and content-hashes exactly five static assets.

The fixes should extend this architecture. The main missing pieces are visible tool and appearance controls, timestamp rendering, turn-aware presentation, nuanced thinking/empty rendering, and discoverable terminal navigation. The current CSP is already strict and must not be weakened to obtain any of these behaviors.

### Current-state conclusions and implementation disposition

| # | Area | Evidence-based current state | Required disposition |
|---|---|---|---|
| 1 | Tools palette | Model, thinking, mode, autonomy, steering, context, and diagnostics controls exist; no tool chooser does. `ModelView.Tools` and `ModelOption.Tools` are currently hard-coded true. | Add an accessible searchable palette backed by Goa's real configurable-tool catalog and shared live-toggle primitive; expose authoritative state to every tab. |
| 2 | Message timestamps | `created_at_ms` is produced and retained but never displayed. Optimistic user messages have client creation time but also omit a visible time. | Add safe semantic `<time>` rendering without a second timestamp source or repeated-node flicker. |
| 3 | Assistant/tool order | Server and client preserve item arrays and `index_hint`, and keyed reconciliation preserves nodes. However, general entries are not assigned `TurnID`; only tools are. The browser therefore cannot reliably present an Open WebUI-style response-led turn. | Assign turn provenance to all entries and add a presentation-only turn grouper; keep canonical history and wire order intact. |
| 4 | Thinking and empty states | Thinking is a permanently open standalone card; assistant reasoning is folded into the assistant card. Empty markdown still produces an empty body and Copy action. Global TUI transparency can suppress reasoning before chat receives it. | Add a local visibility preference, settled/streaming empty states, and per-card disclosure memory without overriding server redaction. |
| 5 | Theme and appearance | Four preferences and CSS/application logic already exist, including system-media listeners, but there is no visible preference control. | Expose Server/System/Light/Dark in the header, synchronize it with current state, and test actual computed colors. |
| 6 | CSP and DOM safety | The policy has nonces and no unsafe inline/eval escape hatch. Chat uses DOM construction and sanitized Markdown; existing static and browser XSS tests are substantial. | Preserve the policy, keep all new controls on safe DOM paths, and extend—not replace—the existing security gates. |
| 7 | Shell/terminal tabs | Pager and PTY modals contain new-tab Console/Cells links, but the main chat header has no surface navigation and the legacy shell has no return path. | Add consistent same-session surface tabs and an explicit return path; continue using the proven Cells/Blocks surfaces rather than embedding an unauthenticated shell. |

## 2. Architecture and invariants to preserve

1. **One actor owns application state.** `internal/app/chat_actions_config.go:27-60` executes commands on `commandLoop`. Tool changes must use this path, not mutate registry/config from an HTTP handler goroutine.
2. **One ordered event stream.** `internal/app/chat_tap.go:771-805` emits item diffs in projected order, and `internal/webui/chat/projector.go:108-129,178-205` applies and sequences them atomically. New tool state must follow the same snapshot/op/resync model.
3. **Canonical transcript order is not browser presentation order.** Provider/session history remains append-only. Any response-first grouping is a read-only browser projection; never rewrite or reorder persisted agent messages.
4. **Stable item identity.** `internal/webui/assets/chat-ui.js:3424-3439,3463-3497` keys authoritative and optimistic items separately; `3500-3515` moves/reuses nodes. New renderers must not replace the whole conversation on every delta.
5. **Read-only remains fail-closed.** `internal/webui/assets/chat-ui.js:101-116,2034-2077` centralizes effective read-only behavior. Every new mutation control and server action needs the same enforcement.
6. **Existing surfaces remain compatible.** `internal/webui/plane.go:15-21` assigns Cells=0, Blocks=1, Chat=2. Do not change these values, default plane selection, frame protocols, or `goa attach` behavior.
7. **No Open WebUI code or assets.** Follow the clean-room and branding rules in `specs/webui-openwebui-ui.md:52-73`. Match interaction patterns, not source or branding.
8. **Cache/context isolation remains untouched.** None of these UI changes may bypass existing new/load/fork rotation paths or share provider cache IDs across divergent contexts.

## 3. Detailed fixes

### Fix 1 — Searchable, capability-aware tools palette

#### Current-state evidence and gap

- `internal/webui/assets/chat-ui.js:644-750` constructs the complete chat top bar. It has no Tools button or palette trigger.
- `internal/webui/assets/chat-ui.js:777-782` already provides a useful pattern for rendering server-provided thinking options and selecting the current value.
- `internal/webui/assets/chat.js:772-775` reduces `model.changed`; there is no tool-catalog state or `tools.changed` operation in the dispatch catalog at `internal/webui/chat/projector_ops.go:8-36`.
- `internal/app/chat_serialize.go:143-159,212-245` sets `Tools: true` unconditionally. Do not use this field as evidence of effective availability until it is made truthful.
- The authoritative optional-tool definitions are not a browser list: `config/config_toolenabled.go:9-16,37-100` documents defaults, opt-ins, inverted flags, and agent-driven exceptions.
- `core/commands/docs.go:106-121,350-359` already enumerates configurable tools and resolves defaults/stored values. `core/commands/tool_lifecycle.go:101-110,195-271` is the shared persistence/live-registry/agent-update path.
- The command path already supports `/tools` and `/tools:<name>:on|off` (`core/commands/docs.go:124-142`), but `command.run` only returns `{accepted:true}` (`internal/app/chat_actions_config.go:37-60`). It does not provide a structured palette snapshot or reliable cross-tab tool-state update.

#### Exact UX contract

- Add a **Tools** button with a wrench/text label to the top bar, next to Diagnostics. Its accessible name is `Configure tools`; its optional summary is `N enabled`.
- Activate by click or Enter/Space. Open a native Goa modal titled **Tools**, containing:
  - a focused search input labelled `Filter tools`;
  - a result count and a `No tools match` empty row;
  - one row per configurable tool, sorted by the canonical catalog order/name, with name, short plain-text description, enabled switch, effective availability, and gate/restart reason where applicable;
  - a Close button and normal dialog Escape/focus-trap behavior already provided by `chat-modal.js`.
- Typing filters case-insensitively over tool name and description. Filtering never reorders enabled state or sends actions.
- Switching a tool sends a structured mutation and marks only that row `aria-busy=true` until acknowledgement. Do not pretend success optimistically. Success comes from the next authoritative `tools.changed`; failure leaves the prior checked state and shows a non-secret error in the modal/toast.
- Distinguish **configured enabled**, **currently registered/offered**, and **restart required**. An enabled-but-gated tool must show the real gate reason rather than a false success.
- Read-only users may inspect and filter the palette; switches are disabled with the standard read-only reason. No raw command input or arbitrary tool execution is part of this palette.
- All open tabs converge through snapshot/op updates, including a change initiated in the TUI or another browser tab.
- If model tool support is exposed, it is an advisory capability, not a replacement for the actual registry. Unknown capability must not be rendered as unsupported.

#### Implementation steps

1. Add `ToolOption`/`ToolState` DTOs and `Tools []ToolOption` to the chat snapshot in `internal/webui/chat/model.go`. Suggested wire fields: `name`, `label`, `description`, `enabled`, `available`, `gate_reason,omitempty`, `restart_required`. Bound every text field before it reaches the wire.
2. Export one small read-side helper from `core/commands` (for example `ConfigurableToolStates`) over the existing catalog, `getToolEnabled` semantics, registry, and `ToolGateReasonText`. Do not duplicate the inverted `ask_user_question` or image-generation rules in `internal/app`.
3. Add `tools.changed` and `tool.set` to the neutral protocol, action validation, projector handler table, snapshot clone/reducer, and op tests. `tool.set` accepts only `{name, enabled}`; validate name against the canonical catalog and reject arbitrary registry names.
4. Implement `chatActions.SetTool` through `runOnLoop`. Build the normal `core.Context` with the originating client ID, call `commands.ApplyToolToggle`, then project and emit the complete authoritative tool list. Return `enabled`, `available`, and `outcome` (`unchanged`, `applied`, `restart_required`) in the ack. Preserve existing save failures and gate wording.
5. Seed the list from `chatTap.seedNonItemMirrorsOnLoop` and diff it in `buildMirrorOps`, so changes from `/tools`, `/config`, and config reload also reach chat clients. Keep state changes on `commandLoop`.
6. Replace hard-coded model `Tools:true` with catalog-derived capability only if a trustworthy source is available for that provider/model. Otherwise remove its use from UI decisions and document unknown rather than guessing.
7. Add a local Tools dialog builder in `chat-modal.js`, following its existing local-modal records. Add the trigger/state reducer/render handling in `chat-ui.js` and `chat.js`; use the existing action outbox for acknowledgements and timeouts.
8. Add static classes in `chat.css`; use buttons/switches, `aria-checked`, `aria-busy`, and a polite result-count live region. Do not add inline styles or HTML strings.

#### Regression tests

- Pure catalog tests: defaults, explicit false, inverted `clarify_disabled`, image-generation path, agent-driven delegate/request-review state, and gate reason.
- Action tests: unknown name, malformed body, read-only refusal, persistence failure, unchanged, applied, restart-required, and enabled-but-gated outcomes; assert exactly one live application and one `tools.changed`.
- Reducer/projector tests: snapshot and operation replace the complete list, deep-copy slices, preserve other state, and resynchronize after gaps.
- Goja modal tests: keyboard opening, initial focus, filter/empty result, switch action body, per-row busy state, failure rollback, authoritative update, read-only lockdown, and no secret/path leakage.
- Multi-tab integration: toggle in TUI/tab A and assert tab B's row and enabled count update without reload.

### Fix 2 — Visible, stable message timestamps

#### Current-state evidence and gap

- `internal/webui/chat/model.go:126-128` already transports `client_request_id` and `created_at_ms`.
- `internal/app/chat_tap.go:53-57,123-129` retains first-seen milliseconds by message ID. `internal/app/chat_serialize.go:652-657,671-675` assigns the value when an entry is projected.
- `internal/webui/assets/chat-ui.js:3355-3363` renders only kind, provider, and streaming pill in the authoritative header. `3276-3285` renders optimistic status but no time.
- Optimistic creation time is captured at `internal/webui/assets/chat-ui.js:2240-2247`; it should be reused rather than reset during retries/re-renders.
- Existing reducer fixtures carry timestamps (`internal/webui/chat_client_reducer_test.go:63-70`), but stream assertions at `internal/webui/chat_client_transport_test.go:337-349` only prove optimistic de-duplication, not time display.

#### Exact UX contract

- User and assistant headers show a short local **HH:MM** time. Use a semantic `<time class="gchat-msg-time">` element.
- Set `datetime` to the exact UTC ISO representation of the numeric epoch millisecond value and `title` to a full local date/time, including seconds where available. This gives an unambiguous accessible/tooltip representation without a ticking timer.
- Timestamp means **first observed/created**, not completion time. Legacy restored messages have no original persisted timestamp in `MessageData`; retain the current first-seen semantics and do not describe that approximation as original send time.
- Hide the time element for missing, non-finite, zero, negative, or unparseable values. Never display `Invalid Date`, `NaN`, or Unix epoch as a fallback.
- Streaming append operations update body text only in the model and must not change timestamp. A matching authoritative user item replaces its optimistic bubble by the existing CRID rule; no duplicate bubble/time appears.
- Do not add periodic re-render timers, relative-time churn, locale strings to server DTOs, or timestamps to tool/status rows unless separately requested.

#### Implementation steps

1. Add pure `formatMessageTime(createdAtMS)` in `chat-ui.js`, returning `{valid, datetime, display, title}`. Use the browser Date API; provide a deterministic HH:MM fallback for goja if full Intl formatting is unavailable.
2. Add `appendMessageTime(head, item)` and invoke it from authoritative and optimistic header builders. Use only `setAttribute` and `textContent`.
3. Preserve the original `created_at_ms` when retrying an optimistic action. The existing keyed reconciliation signature should change only if the timestamp actually changes.
4. Add `.gchat-msg-time` styling in `chat.css` using `--gchat-fg-muted`, normal weight, and no layout shift when absent.
5. Keep timestamp provenance in `chatTap`; do not use browser receipt time for authoritative messages or completion time for streaming updates.

#### Regression tests

- Table-test valid epoch values, zero/negative/NaN/string input, and a fixed local timezone; assert ISO `datetime`, HH:MM display, and stable output over repeated calls.
- Render one user, one assistant, and one optimistic item; assert exactly one `<time>` in each intended header and none in tool/thinking rows.
- Stream two append batches and assert identical `datetime` and text. Apply a non-matching then matching user upsert and assert one bubble, one time, and unchanged text.
- Restore/snapshot/history-prepend paths must retain server values and keyed nodes; no current-clock substitution in the browser.

### Fix 3 — Response-led turn presentation without transcript reordering

#### Current-state evidence and gap

- `internal/app/chat_serialize.go:586-615` projects conversation entries in their existing order. `784-800` maps assistant and thinking entries separately.
- **Turn provenance gap:** `itemForEntry` at `652-668` sets ID, creation time, CRID, and attachments but does not set `TurnID`; only `toolItem` sets it at `729-756`. The DTO supports turn IDs, but ordinary assistant/thinking entries cannot currently be grouped reliably by turn.
- `internal/app/chat_tap.go:693-731` already detects non-tail removal and reorder for history healing. New-item upserts carry `index_hint` (`771-785`).
- The projector preserves existing positions and honors insertion hints (`internal/webui/chat/projector_ops.go:50-80`).
- The client does the same at `internal/webui/assets/chat.js:400-417,585-600`; keyed insertion/movement is at `chat-ui.js:3500-3505`.
- Existing tests pin numeric insertion and in-place replacement (`chat_client_reducer_test.go:98-125`) and keyed history prepending (`chat_client_ui_test.go:631-755`), but not an assistant/tools/thinking turn layout.
- The underlying stream deliberately maintains one thinking and one assistant block per interleaved segment and starts new blocks after tools (`internal/app/stats_stream.go:145-196`; `internal/app/stream_interleave_test.go:84-107,126-150`). Do not undo that fix to obtain visual grouping.

#### Exact UX contract

- Within a turn that has a primary assistant response, present that response as the turn's lead card; collapsible thinking and tool activity appear beneath/after it in an **Activity** region. This is the requested Open WebUI-style response-first reading order.
- Select the primary response deterministically: the latest assistant item in that turn with non-whitespace markdown; while no content exists, use the streaming assistant item if present. Earlier assistant segments, if any, remain in chronological order inside the turn's detailed activity rather than disappearing.
- Do not group entries with empty `turn_id`; legacy data remains in canonical order. Never merge across user boundaries or different turn IDs.
- Canonical `state.items`, projector history, pagination, persisted provider history, and Copy Markdown content remain unchanged. The grouping exists only in `reconcileStream`'s desired presentation list.
- If a turn has no assistant item, retain thinking/tool order and show the normal busy state; do not fabricate a completed assistant response.
- Existing DOM nodes keep their `data-item-id`, disclosure state, selection where possible, and scroll/follow-tail behavior. A late primary response may move into the lead position once; streaming deltas must not move it on each append.

#### Implementation steps

1. In `itemForEntry`, assign `it.TurnID = pctx.turnIDForEntry(es)` before kind-specific projection. Remove any conflicting duplicate assignment in `toolItem` only after tracing its callers; the resulting DTO must be identical for tools.
2. Preserve `Streaming` for thinking entries as well as assistants so the grouper and empty-state logic can distinguish active from settled cards.
3. Add a pure `presentationItems(items)` helper in `chat-ui.js` (or a small separately loaded pure helper only if the existing five-asset contract is deliberately revised). It returns a new array of `{item, activity}` view records; it must not mutate `state.items`.
4. Group only contiguous entries with the same non-empty turn ID and no intervening user boundary. Identify the primary response once per reconciliation, emit it first, and mark remaining thinking/tool/assistant segments as activity. Keep non-turn items in place.
5. Adapt `reconcileStream` to consume the view records while retaining the existing ID keys and signatures. A clean implementation can use one `<li>` per original item with a class such as `gchat-turn-activity`; avoid nesting the same item in two DOM locations.
6. Render an Activity `<details>` container only if product layout requires grouping; if introduced, key its open state by turn ID and preserve it across streaming renders. Do not place raw tool output or Markdown into HTML.
7. Keep current `index_hint`, gap recovery, optimistic de-dup, history prepending, and follow-tail behavior unchanged. Add comments explaining canonical order versus presentation order.

#### Regression tests

- Pure table tests for: user→thinking→tool→assistant; multiple tool rounds followed by a final answer; assistant before tools; two turns; empty turn IDs; no assistant; whitespace-only response; and adjacent same-kind messages from different turns.
- Assert every source ID occurs exactly once and `state.items` is deeply unchanged after presentation selection.
- App projection test proving assistant, thinking, user, and tool entries receive stable turn IDs, including after tool boundaries and replay/restore.
- Goja DOM test asserting visible order is primary assistant before tool/thinking activity while `data-item-id` nodes are reused across five streaming deltas.
- Scroll tests: user reading older content is not pulled to bottom when the primary response moves; follow-tail users remain at the latest content; history prepend compensation stays correct.
- Existing `TestStream_InterleavedReasoningAndAnswerStayInOneBlockEach` and `TestStream_SegmentsStartFreshBlocksAfterAToolCall` must remain green.

### Fix 4 — Thinking disclosure, local visibility, and explicit empty states

#### Current-state evidence and gap

- Standalone thinking cards are always open: `internal/webui/assets/chat-ui.js:3229-3237`. Their summary is `Thinking…` only when `item.streaming` is true, but `internal/app/chat_serialize.go:797-800` currently does not set that flag for thinking entries.
- Assistant reasoning is conditionally rendered at `chat-ui.js:3216-3227`, opens while streaming, then body markdown is added unconditionally at `3227`.
- `collectDetailsOpen`/`restoreDetailsOpen` at `3365-3377` preserve disclosures by ordinal only. This is fragile once activity is grouped or optional cards appear/disappear.
- Empty assistant output receives no settled explanation; user/assistant Copy is always appended at `3265-3273`. A streaming blank and a completed blank therefore look the same.
- The top bar's Thinking select at `677-683,777-782` changes model reasoning level through `thinking.set`; it is **not** a visibility switch. `internal/app/chat_actions_config_test.go:146-164` confirms that action changes actual agent thinking state.
- Server/TUI transparency may already suppress reasoning (`internal/app/stats_stream.go:145-154`; tested at `internal/app/app_test.go:458-471`). Browser code cannot and must not reconstruct content the host withheld.

#### Exact UX contract

- Add a separate **Show reasoning** display toggle in Appearance (or a clearly labelled header checkbox). It controls only local visibility of already-provided `thinking` content. Default is shown, collapsed after completion.
- Keep **Thinking level** as the model mutation control. Label the display toggle so users cannot confuse hiding reasoning with turning model reasoning off.
- While reasoning is active, its disclosure is open and summary is `Thinking…`. Once settled, summary is `Thinking`; elapsed time is displayed only if real duration data exists. Users can expand/collapse each card.
- When Show reasoning is off, hide the reasoning region with the `hidden` attribute and expose no focusable descendants. Do not delete source text from state, Copy content, or canonical history. Turning it back on restores each card's prior disclosure.
- Do not create an empty `<details>` when no reasoning was supplied. If host transparency withheld it, the browser shows nothing rather than offering an impossible reveal.
- Empty assistant states:
  - streaming + blank body: subtle `Waiting for response…`, no Copy button yet;
  - settled + blank/whitespace-only body: `No text response` with muted styling; tool/thinking details remain available;
  - settled + `error_text`: show the supplied safe error banner, not a fake successful answer;
  - cancelled blank turn: `Response stopped` when the turn cancellation state is known, otherwise the neutral no-text state.
- Whitespace-only markdown is empty for placeholder purposes, but Copy of a non-empty original remains exact. Do not invent fallback model prose or duplicate a previous answer.
- Disclosure memory is keyed by item ID (and turn ID for Activity), not child ordinal. New cards must not inherit another card's open state.

#### Implementation steps

1. Propagate `Streaming` for thinking in `chat_serialize.go`; clear it through the existing `turn.finished` reducer once turn IDs are correctly assigned. Preserve host-side ShowThinking redaction.
2. Add local UI preference `goa.chat.showThinking` (`"1"`/`"0"`, default `"1"`) through existing storage helpers. It is client-local and must not send `thinking.set`.
3. Create `renderThinkingRegion(container,item,kind)` used by both standalone and assistant-attached reasoning. It returns no node for absent content, handles active/settled summary, and applies hidden state without clearing stored text.
4. Replace ordinal-only disclosure restoration with stable keys. Build a key from item ID plus region role (`reasoning`, `activity`, `tool`); preserve the current API only as a compatibility wrapper if tests require it.
5. Add `assistantContentState(item)` returning `streaming`, `empty`, `error`, or `content`. `fillItemBody` uses it for placeholder and Copy visibility. Do not call the Markdown renderer for a blank body merely to manufacture a card.
6. Add the appearance/toggle control using the same visible settings area introduced in Fix 5, and static CSS classes for waiting/empty/reasoning states.
7. Ensure re-renders do not reset focus or open state; do not start duration/placeholder timers.

#### Regression tests

- Stream reasoning then settle; assert open→collapsed behavior, stable summary, and no second reasoning card. Interleaved answer/reasoning still joins the correct item.
- Toggle Show reasoning off/on during streaming and after completion; assert hidden/focusability and restored per-item disclosure, with zero model `thinking.set` actions.
- Render absent, empty, whitespace, normal, and error reasoning; no empty disclosure and no hidden reasoning leaking into accessible/focusable UI.
- Assistant matrix: streaming blank, completed blank, cancelled blank, whitespace, non-empty, and error; assert exact placeholder and Copy presence.
- Two cards with different disclosures remain independent after prepend, reorder, and append batches.
- Existing `TestHandleStreamContent_HidesThinkingWhenDisabled` remains authoritative: browser Show reasoning cannot reveal host-suppressed text.

### Fix 5 — Visible theme/appearance controls

#### Current-state evidence and gap

- `internal/webui/assets/chat.html:2,9-10` establishes initial theme, preference, nonce-protected server palette, and an anti-flash bootstrap.
- `internal/webui/assets/chat-ui.js:233-360` already validates `server|dark|light|system`, applies CSS variables, persists preference, and attaches/removes a system media listener.
- `chat-ui.js:304-320` correctly guards the media callback by current `data-theme-pref`; `322-354` re-resolves the selected mode and clears server overrides for explicit/system preferences.
- `internal/webui/assets/chat.css:1-8` supplies static dark/light palettes; `internal/webui/chat_theme.go:20-96` defines complete dark/light token sets and contrast handling.
- No control in `buildTopbar` (`chat-ui.js:644-750`) calls the already-exported `setThemePreference` (`4148-4152`). There is no theme select in the HTML shell either.

#### Exact UX contract

- Add **Theme** select with exactly **Server**, **System**, **Light**, **Dark** and persisted values `server`, `system`, `light`, `dark`.
- Server follows the latest Goa palette; System follows current OS light/dark; Light/Dark are fixed local overrides. Changing selection takes effect immediately without navigation/reload.
- Persist via existing `goa.chat.theme`; invalid stored input falls back to `server`. The select reflects the effective preference after bootstrap and after external state/theme changes.
- In Server mode, `theme.changed` updates both mode and validated palette variables. In other modes, server theme events must not override the local choice; returning to Server applies the latest received palette, not stale startup CSS.
- System mode has at most one active media listener and reacts to changes only while selected. No listener accumulation across repeated selections.
- Controls work at narrow/mobile widths, retain keyboard labels/focus, and meet the existing contrast floor in both static palettes.

#### Implementation steps

1. Add the labelled select in `buildTopbar`, store it in `topbarRefs`, and call `setThemePreference` on change. Theme preference is local and therefore need not be disabled in read-only mode.
2. Initialize it from `data-theme-pref` during `renderTopbar`; avoid resetting the select while the user is interacting unless the stored preference actually changed.
3. Route every `theme_changed` intent through `applyThemePreference(currentPreference,state)` and confirm the controller invokes it after snapshot/op updates.
4. Keep `applyThemeVars` restricted to validated `--gchat-*` hex values (`chat-ui.js:246-278`). Continue replacing text of the existing nonce-bearing style element; do not create style nodes or inline style attributes.
5. Add small responsive/header and settings-toggle styles, reusing existing tokens. Do not fetch fonts or add external theme packages.
6. Update `docs/WEBUI.md` with the four meanings and local-storage scope after implementation.

#### Regression tests

- Goja tests for each preference, invalid stored value, reload/bootstrap, server palette changes while overridden, returning to Server, and select/state synchronization.
- Instrument `matchMedia`: repeated System selections add one listener, leaving System removes it, and stale callbacks do nothing.
- Real headless Chromium: assert computed background/foreground values for Light, Dark, System light/dark, and Server custom palette; verify persistence across reload.
- Keyboard/read-only/mobile tests: Theme remains operable in read-only, has an accessible name, and does not overflow the narrow header.
- Existing theme static/nonce tests (`chat_phase3_test.go:780-864`) and contrast tests stay green.

### Fix 6 — Preserve CSP and make all new rendering safe by construction

#### Current-state evidence and gap

- `internal/webui/security.go:156-171` emits `default-src 'none'`, self+nonce scripts/styles, same-origin images/connections, and framing/base/form/object restrictions.
- `internal/webui/security_test.go:20-43,49-74` rejects unsafe inline/eval and verifies nonce agreement.
- Chat's inline theme/bootstrap tags carry nonces (`chat.html:9-10`); static JS/CSS are same-origin (`39-42`).
- `internal/webui/chat_client_static_test.go:17-49` forbids HTML parser sinks, eval, inline-style APIs, and other risky constructs in all chat scripts.
- `chat_theme.go:147-150` guarantees complete palettes and contrast; browser code additionally allowlists hex variables at `chat-ui.js:246-278`.
- Existing browser XSS tests are strong: `e2e/chatplane/render_test.go:60-100` rejects executable Markdown, dangerous links, CSP reports, and external requests.
- Existing pager/PTY external navigation uses `target="_blank"` plus `rel="noopener noreferrer"` (`chat-modal.js:1359-1388`). New tabs must retain this.

This is a **non-regression requirement, not permission to loosen CSP**. No current evidence justifies `unsafe-inline`, `unsafe-eval`, remote modules, or a third-party terminal.

#### Exact UX and security contract

- No new CSP source, HTML string parser, dynamic script, remote font/CDN, eval-like construct, or untrusted inline style.
- All tool names/descriptions/errors, timestamps, reasoning, placeholders, and terminal labels are text/DOM values. Markdown continues through the existing sanitizer.
- Dynamic server palette changes update only the existing validated nonce-bearing style element. New visual state uses static classes/data attributes.
- Optional hardening may add `script-src-attr 'none'` and `style-src-attr 'none'` only after confirming both chat and legacy pages have no required inline event/style attributes. Do not weaken existing directives to make a test pass.
- Any new same-session link is generated by one URL helper; external/new-tab links always use `noopener noreferrer`. No arbitrary URL from a tool/model is accepted as surface navigation.
- A terminal link crosses into the existing authenticated web surface; it does not expose a WebSocket, raw shell POST endpoint, or driver bypass in chat.

#### Implementation steps

1. Keep all Fix 1–5/7 DOM construction within existing `el`, `btn`, and Markdown helpers. Extend the static forbidden-token gate only when a new dangerous API is genuinely needed; never delete a forbidden-token rule for convenience.
2. Add static tests asserting the new controls and links contain no inline event/style attributes and all target-blank links include both rel values.
3. Extend CSP response tests to the chat URL and every newly touched legacy URL. If adding attr directives, test exact header shape and absence of unsafe escapes.
4. Extend browser XSS fixtures with hostile tool name/description/gate text, invalid timestamp values, hostile reasoning/Markdown, and crafted item IDs/turn IDs. Assert literal text and zero script/network side effects.
5. Capture browser CSP/console reports while changing theme, filtering tools, expanding reasoning, reordering a turn, and opening terminal tabs. Zero violations is the acceptance condition.

#### Regression tests

The five implementation steps above each have a matching security assertion: static sink scans and header tests, DOM/XSS fixtures, palette validation, URL/rel tests, and zero browser CSP reports. These are mandatory regression gates for every new control, not optional manual spot-checks.

### Fix 7 — Discoverable Chat/Console/Terminal surface tabs

#### Current-state evidence and gap

- Chat shell has no surface tab strip (`internal/webui/assets/chat.html:16-34`; `chat-ui.js:644-750`).
- Pager and PTY modals already provide correct same-session links: Blocks at `chat-modal.js:1359-1366` and Cells at `1383-1388`, both in a new tab with safe rel.
- `internal/webui/assets/chat-ui.js:2073-2076` has a composer Console-link updater, indicating partial navigation support, but it is not a consistent visible tab model.
- The legacy shell (`internal/webui/assets/index.html:25-35`) has only screen/status/script content and no return-to-chat link.
- URL selection and compatibility are already tested at `internal/webui/chat_phase3_test.go:799-853`; `?ui=chat`, `?ui=blocks`, and Cells remain distinct server planes.

#### Exact UX contract

- Chat header exposes a compact navigation strip: **Chat**, **Console**, **Terminal**. Chat has `aria-current="page"`; other entries are ordinary links, not buttons that imitate downloads.
- Every link targets the same `SessionID`, URL-encoded, using `/s/{id}?ui=chat|blocks|cells`; supervisor routing and existing query/session semantics remain intact.
- **Terminal** opens the interactive Cells view in a dedicated new tab and says so in its accessible label/title. **Console** follows the existing pager behavior (new tab) unless the implementation deliberately standardizes all non-current surfaces to same-tab navigation; choose one rule and test it. Recommended: new tab for both so active streaming/chat scroll is retained.
- A `from=chat` parameter (or equivalent internal navigation state) is carried to Console/Terminal. In that case only, legacy pages show **Back to Chat**. Do not add permanent new chrome to unrelated default Cells/Blocks sessions unless requested.
- PTY/pager modals reuse the same surface URL/tab helper and labels as the header; remove duplicate hand-built URL logic rather than allowing paths to drift.
- Tabs are navigation between existing surfaces, not iframe embedding and not multiple terminal instances hidden in one document. Existing driver-capacity behavior remains truthful: an extra tab may be a viewer/read-only; the UI must not promise a second driver slot.
- Composer drafts remain governed by their existing per-session storage. Navigation must not reset the live agent session, rotate cache IDs, or cancel a running turn.

#### Implementation steps

1. Add one pure `surfaceURL(sessionID,plane,fromChat)` helper in `chat-ui.js` and one `surfaceLink` DOM builder with fixed plane allowlist, encoded session ID, target/rel, and accessible new-tab wording.
2. Build the nav in `buildTopbar`, reusing it for composer Console and modal pager/PTY links. Export only small pure helpers needed by `chat-modal.js` through the existing namespace.
3. Add `from=chat` to outbound links. Extend `PageData` and server page-data assembly with a narrowly validated `ShowChatReturn`/session field; add a nonce-free ordinary `<a>` to `index.html` rendered only for that state. Do not accept arbitrary return URLs.
4. Add static CSS for chat tabs and the conditional legacy return link; account for existing terminal viewport sizing so the link does not overlap/crop the cell grid.
5. Keep existing `target="_blank"`, `rel`, plane names, and default UI selection. Update `docs/WEBUI.md` with tab meanings and driver/viewer behavior.
6. If tabs must be same-tab instead, that is a UX change to settle before coding: then drop target blank consistently, add explicit preservation tests, and keep Back to Chat. Do not mix behavior accidentally across entry points.

#### Regression tests

- Pure URL table: normal/unicode/reserved session IDs, all three planes, invalid plane, and from-chat flag. Assert exact path/query and no arbitrary URL injection.
- Goja/static DOM: three labels, current-page state, encoded hrefs, target/rel, accessible new-tab wording, and pager/PTY/header URL equality.
- HTTP tests: same session reaches each plane; `from=chat` alone adds Back to Chat; absent/invalid from value does not; default legacy pages remain unchanged.
- Headless browser: ctrl/keyboard/click activation opens the expected surface, Back to Chat returns to the same session, no new agent turn/session rotation occurs, and chat scroll/draft remain intact.
- Two attached surfaces obey existing Hub driver cap and read-only presentation; terminal keystrokes stay in the terminal page's own vocabulary.

## 4. Ordered implementation micro-goals

Each micro-goal is independently reviewable and must end green before the next starts. Add a regression test first and observe it fail against the unmodified behavior where a behavior change is involved.

### MG1 — Lock behavior contracts and failing characterization tests

- Add focused failing tests for turn metadata propagation, timestamp headers, empty assistant states, and absence of visible Tools/Theme/surface controls.
- Capture current DOM order and keyed-node behavior as baseline; do not write assertions that bless a known wrong order.
- Add the tool DTO/action skeleton only when needed to make compile-time RED tests intelligible.
- **Done:** targeted tests fail for the intended missing behavior, and existing stream tests still pass.

### MG2 — Correct semantic provenance before changing presentation

- Populate stable turn IDs for all conversation entries and thinking streaming state in `internal/app/chat_serialize.go`.
- Add app/chatTap/projector tests for turn boundaries, replay, stable created time, and finish transitions.
- **Done:** semantic DTO tests pass; no browser layout change has landed yet.
- **Verify:** `go test -count=1 -race -timeout 120s ./internal/app ./internal/webui/chat`.

### MG3 — Timestamp and empty-state primitives

- Implement pure timestamp formatting/semantic `<time>` rendering and assistant empty-state selection.
- Add streaming/settled/cancelled/error matrices and optimistic reconciliation tests.
- **Done:** stable times and explicit blank states pass goja tests with no timers or duplicate bubbles.
- **Verify:** `go test -count=1 -race -timeout 120s ./internal/webui -run 'Test(Chat|Reducer|.*Timestamp|.*Empty|.*Optimistic)'`.

### MG4 — Thinking disclosure and local visibility

- Implement shared reasoning renderer, ID-keyed disclosure memory, and Show reasoning preference.
- Keep Thinking level semantics and host redaction unchanged.
- **Done:** active/settled disclosure, visibility, accessibility, and no-content tests pass.
- **Verify:** `go test -count=1 -race -timeout 120s ./internal/app ./internal/webui -run 'Thinking|Reasoning|Stream|Reducer'`.

### MG5 — Response-first presentation

- Implement pure turn presentation records and adapt keyed reconciliation.
- Prove all source IDs survive once, canonical history is untouched, and scroll/focus/disclosure survive streaming.
- **Done:** response-led DOM ordering tests and existing history/interleave tests pass.
- **Verify:** `go test -count=1 -race -timeout 150s ./internal/app ./internal/webui/...`.

### MG6 — Real tools catalog and mutation path

- Add the read-side shared catalog helper, DTOs, `tool.set`, `tools.changed`, server/reducer/projector support, and `chatActions.SetTool` on `commandLoop`.
- Test failure/gate/restart paths before adding the modal.
- **Done:** backend/multi-client tool state contract passes with no raw command execution in the new action.
- **Verify:** `go test -count=1 -race -timeout 150s ./core/commands ./internal/app ./internal/webui/...`.

### MG7 — Tools and Appearance UI

- Add Tools modal/filter/switches and Theme/Show reasoning controls using existing modal/storage helpers.
- Add responsive styles and read-only/focus/keyboard tests.
- **Done:** UI drives the real state paths and survives acknowledgements, resync, theme events, and narrow layouts.
- **Verify:** `go test -count=1 -race -timeout 150s ./internal/webui/...`.

### MG8 — Surface tabs and safe navigation

- Add the shared URL/link helper, Chat/Console/Terminal strip, conditional Back to Chat, and reuse in pager/PTY/composer paths.
- Test target/rel, same-session routing, driver/viewer behavior, and unchanged default legacy pages.
- **Done:** all navigation entry points agree and no session lifecycle side effects occur.
- **Verify:** `go test -count=1 -race -timeout 150s ./internal/webui/...`.

### MG9 — Documentation and real-browser acceptance

- Update `docs/WEBUI.md` for Tools, timestamps, presentation order, reasoning visibility, themes, and surface tabs.
- Add/extend `e2e/chatplane` tests for all seven areas using its mock LLM and **headless-only** Chromium.
- Assert zero CSP/XSS/network violations and collect before/after screenshots for light/dark, long Markdown, active/settled reasoning, tools palette, and mobile layout.
- **Done:** real DOM computed styles, event order, keyboard paths, new-tab navigation, and streaming behavior pass.
- **Verify:** `go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane`.

### MG10 — Full gates, review, and cleanup

- Re-read the diff for hidden changes to default planes, provider history, cache IDs, or auth boundaries.
- Run the complete repository gate and complexity checks; do not suppress failures introduced by these changes.
- Confirm the tracked generated model catalog is handled according to repository policy if any command regenerates it.
- Stop all validation servers/browsers and verify process/port cleanup.
- **Done:** checks are recorded, only intended files are committed, and no test process remains.

## 5. Verification commands and review-time results

### Commands actually run for this audit

At reviewed revision `79928ea238b4`:

```sh
go test -count=1 -race -timeout 150s ./internal/webui/...
```

Result: **PASS**.

```text
ok  github.com/pijalu/goa/internal/webui             35.533s
ok  github.com/pijalu/goa/internal/webui/chat         2.824s
ok  github.com/pijalu/goa/internal/webui/supervisor   4.551s
```

Additional checks, also run at the same revision:

```sh
go test -count=1 -race -timeout 180s ./internal/app ./core/commands
go vet ./internal/webui/... ./internal/app ./core/commands
```

Results: **PASS** for both commands.

```text
ok  github.com/pijalu/goa/internal/app         59.193s
ok  github.com/pijalu/goa/core/commands        13.015s
```

`go vet` completed with no diagnostics. A structural audit also found seven `Fix` sections, ten ordered micro-goals, and seven evidence/UX/implementation/regression subsections. Whitespace validation was run on the staged new-document diff before commit.

This proves the existing WebUI baseline, not the proposed fixes. No implementation tests were added or run because this task is review-only.

### Implementation-time focused gates

Run from repository root, with explicit timeouts:

```sh
go test -count=1 -race -timeout 150s ./internal/webui/...
go test -count=1 -race -timeout 150s ./internal/app ./core/commands
go test -count=1 -race -timeout 150s ./internal/webui/... ./internal/app ./core/commands
go vet ./internal/webui/... ./internal/app ./core/commands
```

Run the real browser suite after browser-facing changes:

```sh
go test -count=1 -tags=e2e -timeout 300s ./e2e/chatplane
```

Final repository gates:

```sh
go vet ./...
go test -count=1 -race -cover -timeout 5m ./...
gocognit -over 15 ./internal/app ./internal/webui ./core/commands
gocyclo -over 12 ./internal/app ./internal/webui ./core/commands
git diff --check
git status --short
```

For every red test, record the command, actual failure, owning fix, and rerun result. Do not mark a visual/browser requirement verified from goja alone: goja verifies logic and stub DOM behavior; Chromium verifies CSP, computed CSS, focus, and real navigation.

## 6. Cleanup and validation-server policy

The existing `e2e/chatplane` harness builds a throwaway binary, starts a mock LLM and headless Chromium, and has explicit teardown/process verification (`e2e/chatplane/main_test.go:40-55,69-132`). Use it rather than leaving ad hoc servers running.

After any manual server/browser validation:

1. Close browser sessions (`agent-browser close --all` when that tool was used) and stop the throwaway server/mock.
2. Check actual processes with `ps`; `goa server` may ignore graceful signals, so use `kill -9` only for the specific still-live throwaway PID after identifying it.
3. Verify mock/server ports are free and no Chrome/agent-browser profile from the run remains active.
4. Record stopped PIDs/ports and any harness cleanup failure in the final implementation summary.
5. Do not delete or overwrite unrelated worktree files. Review the final diff before committing.

## 7. Acceptance checklist for the implementing model

- [ ] Tools are discoverable, searchable, keyboard accessible, backed by real effective config/registry state, and synchronized across surfaces.
- [ ] User/assistant/optimistic timestamps are semantic, local-readable, stable, and absent for invalid values.
- [ ] Primary assistant response leads its turn where requested; activity remains available; canonical history/order is unchanged and every item renders once.
- [ ] Thinking level versus reasoning visibility is unambiguous; active/settled disclosures and all blank/error/cancelled states are explicit.
- [ ] Server/System/Light/Dark are visible, immediate, persistent, responsive, and verified with computed browser colors.
- [ ] CSP remains strict; no unsafe escape hatch, untrusted HTML, remote dependency, or new-tab opener vulnerability appears.
- [ ] Chat/Console/Terminal navigation is consistent, same-session, accessible, and preserves lifecycle/draft/scroll semantics.
- [ ] Focused, race, real-browser, vet, complexity, full-suite, diff, and cleanup checks have actual recorded results.
- [ ] Only intended implementation/documentation/test files are committed; this review document remains the audit trail.
