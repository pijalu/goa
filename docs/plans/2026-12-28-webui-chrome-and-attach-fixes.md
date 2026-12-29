# WebUI chrome/stream fixes + `goa attach` TUI repair — execution spec (2026-12-28)

Ordered micro-goals G1..G7. Each goal: implement + regression tests + commit
before `goal` `status=complete`. Conventions:

- WebUI client assets `internal/webui/assets/chat-ui.js`, `chat.js`,
  `chat-modal.js`, `chat.css` run under strict CSP: NEVER use `.style.`,
  `setAttribute("style", ...)`, `innerHTML`, `outerHTML`, or inline event
  attributes (`on*`) in `chat-ui.js` / `chat-modal.js` (static tests enforce).
  Use classes and `data-*` attributes for styling.
- `#gchat-topbar` must contain **no `<select>` elements** and no `style`/`href`/
  non-logo `src` attributes (`chat_client_titlebar_icons_test.go`).
- `#gchat-tools-btn`: `<button type="button">`, `aria-label="Configure tools"`,
  `title` starting `Configure tools`, `.gchat-tool-count` badge, inline `svg`,
  `textContent` matching `/^[0-9]*$/`; `click` opens Tools palette
  (`#gchat-tools-list`).
- `#gchat-diagnostics-btn`: icon button, `aria-label="Open diagnostics"`.
- `#gchat-show-reasoning`: `<input type="checkbox" aria-label="Show reasoning">`
  inside `<label for="gchat-show-reasoning" class="gchat-toggle">` containing
  visible text `Show reasoning`.
- `#gchat-theme-select`: `aria-label="Theme"`, options `system/light/dark`
  labelled `System/Light/Dark`, own `.hidden` stays `false`.

## G1 — Single-line model detail with usage bar (TUI status parity)

User: "the model detail should be a single element/line and include the usage
bar - it should match the TUI status bar".

Current defects:
- `buildStatusBar` `chat-ui.js` puts `#gchat-model-line` and `#gchat-usage-line`
  as two stacked children of `#gchat-model-summary`; `.gchat-model-summary` CSS
  is `flex-direction: column` with card border/padding/`max-width: 420px`.
- Usage bar `#gchat-context-indicator` (`<progress id="gchat-context-progress">`
  + `#gchat-context-text`) is floating above `#gchat-scroll` in a separate row
  `#gchat-context-chat-slot`.
- Broken progress CSS: `<progress>` itself carries `.gchat-context-meter`, so
  `display: flex` at `chat.css` (~640) applies to the `<progress>` element and
  breaks native meter painting (`.gchat-context-meter progress` matches nothing).
- Thinking level `off` renders ` • off` (TUI `orchThinkingSuffix` omits `off` and
  `""`), and `topbarRefs.summaryLevel.hidden` is never reset to `false`.

Contract:
- `#gchat-model-summary` has ONE line child `#gchat-model-line` on a single
  horizontal nowrap row. `#gchat-model-line` contains inline: usage stats
  `#gchat-usage-line`, usage bar `#gchat-context-indicator` (`<progress>` + `%`),
  model spans `#gchat-model-line-provider`, `-name`, `-level`, `-quota` (keep all
  these IDs; `usage.textContent` keeps existing `↑/↓/tok/s/CH/TC/c:` formatting
  plus `pct%/max` or equivalent TUI context figures — keep tests and code
  consistent). All are flex-row nowrap on one line.
- Remove `#gchat-context-chat-slot` row above `#gchat-scroll`; usage indicator
  lives inside the model summary line (not inside `#gchat-topbar`).
- Fix `<progress>` CSS so `<progress>` itself is a styled meter (`width` ~64px,
  `height` ~6px, `accent-color: var(--gchat-accent)`, themed track/fill) and
  reflects TUI warn/critical tones (>70% / >90%) via `data-tone` attribute.
- Omit `• off` (TUI `orchThinkingSuffix` parity); unhide `summaryLevel` when
  non-empty and not `off`.

## G2 — TUI spinner above input; cog config menu in title bar

User: "spinner *must* be just above the input bar, like in the TUI", "status bar:
show reasoning/system should be part of the config icon - the config icon should
be part of the title bar", "/config should be part of the menu on top (via a cog)".

Contract:
- Spinner: remove `#gchat-status-spinner` from sidebar `g2`. Create
  `#gchat-spinner-line` inside `#gchat-composer-region` immediately before
  `#gchat-composer` (`.gchat-composer-wrap` input box): contains
  `#gchat-status-spinner` (exact server frame while `state.spinner.active`,
  `""` when inactive — `chat_client_spinner_test.go` pins textContent) and
  sibling `#gchat-spinner-text` (TUI `StatusMsg.Text()` = `status.command_busy_label`
  while active / busy, `""` when idle). Fixed/min-height single line, muted mono,
  reserved height so input never jumps (TUI `StatusMsg.Render` parity).
- Title bar `#gchat-topbar` right-aligned icon group holds `#gchat-tools-btn`,
  `#gchat-diagnostics-btn` (moved from sidebar into title bar — fixes all
  "topbar must contain ..." contracts and e2e `titlebarIconIds` paint checks),
  and cog icon button `#gchat-config-btn` (`iconBtn("settings", ..., ...)` with a
  gear path added to `ICON_PATHS`, `aria-haspopup="true"`, `aria-expanded`,
  `aria-controls="gchat-config-menu"`).
- Cog menu `#gchat-config-menu` appended to `.gchat-main` (NOT `#gchat-topbar`),
  `hidden` toggled by cog, Escape / outside pointerdown closes it, positioned via
  CSS class only. Contains:
  - `/config` entry button (`#gchat-config-open-cmd`) that closes the cog menu
    and runs `/config` on the server (use the same WebUI action path as slash
    commands — verify `command.run` vs `prompt.submit` in `chat_actions*.go`).
  - `Show reasoning` label+checkbox (`#gchat-show-reasoning`).
  - Theme label + `#gchat-theme-select` (`System`/`Light`/`Dark`).
- Remove obsolete sidebar `g2` config block (sidebar stays sessions). Non-quota
  `#gchat-plugin-segments` moves into `#gchat-status-bar`; `#gchat-readonly-badge`
  moves into `#gchat-topbar` (span, no select). Update stale layout tests
  (`chat_client_sidebar_sessions_overflow_test.go`, `titlebar_icons_test.go`)
  and update `e2e/chatplane` helpers to open the cog menu before clicking
  `#gchat-show-reasoning` with real mouse (`go vet -tags e2e ./e2e/chatplane`).
- Guard `topbarRefs.*` uses (`statusPill` removed; guard `ctxProg`, `ctxText`,
  `roBadge`, `showReasoning`, `disclosures`, `theme` — all remain non-null).

## G3 — Modal content changes update only the modal, in place

User: "change of content on a modal *should* not refresh the whole screen - only
the modal".

Current defects:
- Every modal interaction (`interaction.requested/updated/resolved`,
  `ui.modal`, `interaction.respond` ack, `tool.set` ack) calls `requestRender()`
  → full `ui.render(ctx)` → `reconcileStream` + `stickToBottom` + sidebar/
  session/branch/topbar rebuilds.
- `renderSelectorOptions` (`chat-modal.js`) calls `clearNode(list)` on every
  highlight/filter/content update — destroys focused buttons and list scroll
  position; `updateSelectorInPlace` doesn't update dialog title/hints.
- `renderToolRows` calls `clearNode(list)` on every toggle/refresh — drops focus.

Contract:
- Add `ui.renderModals(ctx)` in `chat-ui.js` that runs only modal reconciliation
  (`G.modal.reconcile(ctx)`; `M.reconcile` already reconciles composer prompt
  banner and broker dialogs). No `reconcileStream`, no `stickToBottom`, no
  sidebar/topbar/composer DOM work.
- In `chat.js`: when an envelope's ops are exclusively modal-scoped
  (`interaction.requested`, `interaction.updated`, `interaction.resolved`,
  `ui.modal`, `notice` if modal-only — keep conservative list) and intents carry
  nothing outside modal state, schedule modal-only render. `interaction.respond`
  acks and handled `tool.set` acks in `handleAck` use modal-only render.
  (If a batch mixes modal ops with other ops, do full `requestRender()`.)
- In `chat-modal.js`:
  - Reconcile selector rows keyed by `data-option-value` (or option value index)
    reusing DOM nodes when option shape is unchanged; add a highlight-only
    update for arrow/highlight moves that just flips `is-active`/`aria-selected`
    and keeps focus & `scrollTop`. Update dialog title (`iv.title`) and hint/
    description in `updateSelectorInPlace`.
  - `renderToolRows` updates existing `li` rows in place (switch `aria-checked`
    /busy/disabled, text) and keeps list `scrollTop` and focused switch.
- Tests: open a modal, capture references to stream `<li>` nodes, sidebar nodes,
  scroller `scrollTop`; drive modal content/highlight updates and assert those
  outside nodes & scrollTop are untouched while modal content updates in place
  (option button node identity preserved, focus preserved).

## G4 — Stuck bottom bubble (`08:24`) & multiple Think blocks

User: "Some bubble can get stuck on bottom and content arrive before: cf
screenshot - the 08:24 is stuck on bottom", "Multiple think blocks (also in
screenshot) => not normal".

Root causes:
- `reconcileStream` appends all `optimisticItems` AFTER all canonical items.
- `pruneOptimisticAgainstItems` (`chat.js` ~431) only matches
  `client_request_id`. Server `ChatItem.ClientRequestID` is only set when
  `dispatchNewTurnOnLoop` put `goa_client_request_id` in meta — steered/queued
  prompts or messages from other paths lack it, so the optimistic bubble
  (`appendMessageTime` shows its `08:24` timestamp) is NEVER pruned and stays
  stuck at the bottom while response content arrives above it.
- `presentationItems` pushes non-primary assistant bubbles after ALL tools and
  thinking items (bottom of turn group), so an earlier `08:24` assistant bubble
  gets yanked below newer content arriving above it.
- Each `tui.ConsoleThinkingBlock` is a separate `kind: "thinking"` item; a
  multi-tool turn renders N separate `Think` disclosure blocks (`th1`, `th2`...).

Contract:
- `pruneOptimisticAgainstItems` (and snapshot path): 1-to-1 multiset matching —
  prune by `client_request_id` first, then match remaining un-correlated
  optimistic items against canonical `kind === "user"` items by text
  (`markdown` === `o.text`, trimmed) with `created_at_ms >= o.created_at_ms -
  15000` (or when `created_at_ms` unknown), consuming each canonical item at most
  once per pass. Ensure `opts.optimistic` sets `created_at_ms` at send time.
- Position remaining (still-pending/failed) optimistic items chronologically by
  `created_at_ms` among desired view items (stable tiebreak after canonical
  items at same timestamp), never pinned after newer assistant output.
- `presentationItems`: stop relocating non-primary assistant bubbles below
  tools/thinking — keep non-primary items in their canonical relative order
  within the activity stack (only primary response is featured first). Update
  `chat_client_presentation_test.go` expectations accordingly.
- Coalesce `kind === "thinking"` items in a turn group into ONE merged thinking
  view record: `id` = first member's id (keeps `data-item-id` stable and
  `pruneDisclosures` live), `thinking` = non-empty trimmed segment texts joined
  by `"\n\n"`, `streaming` = true iff any member streaming, `turn_id` = turn id.
  Also coalesce adjacent standalone (`turn_id === ""`) thinking items. Skip
  empty/whitespace-only thinking items in merged record (all empty → omit
  thinking record, matching `renderThinkingRegion` returning null for empty).
  `presentationItems` record count now reflects merged records — update its
  unit test invariants. Assert N thinking segments in a turn render exactly ONE
  `details.gchat-thinking` containing all segments in order.

## G5 — Attach: Ctrl+C exits attach (server untouched) + reliable key bytes

User: "ctrl-c in attach TUI should not stop but exit the TUI - no need to stop
the server !" and "missing input".

Root causes:
- `attach.Client` only intercepts exact `in == DetachKey` (`\x1d`); Ctrl+C
  (`\x03` or Kitty `\x1b[99;5u` / modifyOtherKeys `\x1b[27;5;99~`) is forwarded to
  server TUI `handleCtrlC` (cancels generation / clears input / quits session).
- `tui.ProcessTerminal.Start` pushes Kitty flags 7 (`\x1b[>7u`) on local terminal
  and enables modifyOtherKeys 2 (`\x1b[>4;2m`) after 150ms fallback. Resulting
  CSI-u / `27;mod;key~` sequences forwarded raw to server fail `decodeCSI` /
  `decodeStandardCSI` and are dropped ("missing input"). Bracketed paste mode
  wrappers are stripped by `StdinBuffer`.
- `Client.sendInput`: when `sends` (cap 64) fills, `queue` fails and bytes go to
  `pendingInput`, which is ONLY flushed by `replayPending()` on reconnect —
  keystrokes typed during a burst vanish until disconnect.

Contract:
- `Client` input handler intercepts detach locally: `DetachKey` (`\x1d`) and
  Ctrl+C (`\x03`, `\x1b[99;5u`, `\x1b[27;5;99~`) both as exact event and when
  `\x03` appears in a non-paste chunk → `c.finish(nil)` (detached = clean exit 0,
  never forwarded to server, server/session untouched). Ctrl+] stays working.
  `runAttachCLI` maps clean detach return to exit 0. Update `attachUsage` and
  `cli_help.go` so Ctrl+C and Ctrl+] are documented as detach/exit attach.
- Terminal setup for attach: add a constructor/option on `tui.ProcessTerminal`
  (e.g. `NewProcessTerminalAttach()` or option struct) that enters raw mode and
  enables bracketed paste but does NOT push Kitty flags and does NOT enable
  modifyOtherKeys. Track `kittyPushed` so `Stop()` only emits `\x1b[<u` pop when
  it actually pushed (never pop a parent shell's Kitty stack!). Local keys then
  arrive as standard VT bytes (`\r`, `\x7f`, `\x1b[A`, UTF-8 text) that server
  `decodeKeys` handles identically to a local TTY. Keep `tui.ProcessTerminal`
  default behavior unchanged for local `goa`.
- Fix `sendInput` queue-full stranding: signal writer (`inputWake` channel or
  dedicated input queue drained before/after `sends`) so `pendingInput` is
  flushed to the live socket as soon as writer has capacity without needing a
  reconnect; drop pending buffer on `finish`.

## G6 — Server cells transport: lossless ordered frames+batches, non-destructive snapshots

Root causes ("too many redraw", "duplicate lines / missing line"):
- `wsClient.enqueueFrame` pops EVERY queued frame on each `Send` (keeps only the
  newest!), dropping delta `Patches` that were computed once globally in
  `CellGrid.Patches()`. Client never receives dropped rows' deltas.
- `enqueueBatch` puts `Scrollback` into a separate channel; `writeLoop` prefers
  `frames` over `batches` → later frames paint before earlier scrollback batches
  arrive → client `Scrollback` runs on the wrong picture.
- `VirtualTerminal.FullFrame()` (`AttachFrame`/`Resync`/`sendFrame`) calls
  `grid.FullPatches()` (overwrites `g.prev` diff baseline and clears `stateDirty`
  for ALL clients) and `grid.TakeScrollback()` (advances global `sentScrollback`
  and clears `replacePending`, STEALING pending transcript rows and `Replace`
  flags from already-connected clients).
- `handleWS` registers client in hub BEFORE sending `AttachFrame` → hub deltas
  can precede the snapshot on client queue.
- `handleWS` always sends `AttachFrame`, then client sends `hello{since:0}` on
  connect and `resyncer` (`PlaneCells` not throttled by `helloThrottle`!) sends
  a SECOND `AttachFrame` → two full snapshots on every connect.

Contract:
- `wsClient`: single bounded FIFO of `*Payload` (frame bytes + scrollback bytes
  kept on the same item). No silent frame drops: queue full → `Send` returns
  `false` (hub's existing slow-client path closes with `slow_client` and client
  reconnects for full snapshot). `writeFrame` writes `p.Scrollback` (if any)
  IMMEDIATELY followed by `p.Data` (scrollback batch right BEFORE its frame, so
  `goa attach` holds batch and applies batch+frame atomically in `Frame`).
  Update `internal/webui` ws tests pinning old split/newest-wins behavior.
- `CellGrid` / `VirtualTerminal`:
  - Add non-mutating snapshot helpers (`SnapshotPatches` not touching `g.prev` or
    `stateDirty`; non-consuming scrollback snapshot for `FullFrame`).
  - `FullFrame()` builds full-row snapshot without touching `g.prev`,
    `stateDirty`, `sentScrollback`, or `replacePending`; marks
    `f.ScrollbackReplace = true` on its own snapshot rows so a fresh client
    treats its snapshot transcript as its baseline. Scrollback rows keep their
    absolute `Row` index; dedupe already-received scrollback rows on client by
    absolute `Row` index (`goa attach` tracks high-water mark; `app.js`
    `onScrollback` skips `row` values already appended for that transcript
    generation, handling `sbr` reset).
- `server.go` `handleWS`: run `ensureLegacyRender` + handshake `sizeFromQuery`
  resize BEFORE snapshot; build `AttachFrame` and `sendFrame(client, attach)`
  BEFORE `s.hub.Attach(client, plane)` (or before any hub publish can enqueue to
  `client`) so client's first frame is the snapshot and all hub frames follow in
  FIFO order. Apply `helloThrottle` to cells `hello` too (`helloAttachGrace`,
  `helloReplyInterval`) so initial `AttachFrame` isn't duplicated by a connect
  `hello`.
- Browser `app.js` (`onFrame` / `handleWire` / `onScrollback`) must keep passing
  existing tests: full frames replace grid, `msg.seq <= lastSeq` ignored, gap on
  delta → `hello{since:lastSeq}` and skip gapped delta; scrollback-before-frame
  works with `onScrollback` (verify no order assumption; adjust only if a test
  pins frame-first write order — update test to new contract).

## G7 — Attach `Screen` minimal-diff atomic painting, seq/gap recovery & PTY gates

Root causes:
- `Screen` paints every patch row even when unchanged, emits `\x1b[2J` on every
  `Full`/geometry/transcript paint (`repaintAll`), and `Scrollback` arrives as a
  separate late message that stamps rows via `cup(1,1)`+LF (shifting/destroying
  the visible screen) and only repaints `lastPatches` — leaving every non-patch
  row shifted/missing and duplicating scrollback lines.
- Writes happen row-by-row via many `WriteString` calls → terminal renders torn
  partial frames (flicker / many redraws).
- `Client` ignores `f.Seq` ordering (no stale drop, no gap resync), sends
  redundant `hello`/`sendResize` on connect, and sends resize on every SIGWINCH
  without coalescing. `drawCursor` visibility check has unreachable `!s.cursorSet`.

Contract:
- `Screen` buffers each paint into ONE `strings.Builder` and flushes with a
  single `out.WriteString(...)` per logical update:
  - `Frame(f, batch)`: apply `batch` + `f.Patches` + cursor + title atomically.
    Non-replace scroll of `k` rows: physically scroll screen up by `k` ONCE
    (`cup(rows,1)` + `k`×`\n` with full DECSTBM region) so the old top `k` lines
    go into native scrollback, compute post-scroll physical model (shifted old
    rows + blank tail), apply patches to logical model, and emit paint ONLY for
    rows where new model differs from post-scroll physical model. Never emit
    `\x1b[2J` (`repaintAll` paints every model row at `cup(r+1,1)` with runs +
    `EL`, overwriting all rows without clearing). Deduplicate patches per row
    and skip rows identical to current physical model (`runsEqual`).
  - `Replace` transcript batch: write batch rows once (batched builder) and
    repaint model rows; avoid redundant work when identical to last batch.
  - Cursor: separate `visSet` flag so DECTCEM visibility is emitted on first
    draw and whenever `cur.Visible` changes; `CUP` to cursor after painting.
  - Keep `Screen.Start()` / `Stop()` clean (autoWrapOff, cursor restore on Stop;
    initial clear only once at Start).
- `Client` (`internal/attach/client.go`):
  - `onScrollback` stores pending `(seq, batch)` (and handles immediate flush if
    unmatched when next frame has different seq); `onFrame` pairs matching
    pending batch `seq == f.Seq` into `screen.Frame(f, &batch)`.
  - Seq tracking: on fresh connect (`handleWS` sends `AttachFrame` first) accept
    first `Full` frame as authoritative base (`c.lastSeq = f.Seq`). Afterwards
    ignore frames with `f.Seq <= c.lastSeq` (stale/duplicate), and for delta
    `!f.Full && f.Seq > c.lastSeq + 1` send throttled `hello{since: c.lastSeq}`
    (e.g. 100ms throttle) and skip gapped delta until full snapshot arrives.
  - No `hello` and no duplicate `sendResize` immediately after dial (URL already
    carries cols/rows and `handleWS` already sends `AttachFrame`). On
    `onResize`, coalesce / skip unchanged `(cols, rows)` from last sent geometry.
- End-to-end gates (PTY + real WS server or compiled binary):
  - Screen + native scrollback row parity with server `CellGrid` after styled
    output, thinking/tool bursts, multi-scroll, resizes, and second client
    attaching (also assert client 1 unaffected by client 2 attaching).
  - Typing burst (>100 keys quickly), Enter, Backspace, short paste all reach
    server editor/session (input parity).
  - Ctrl+C in attach exits client process 0 within 4s, restores caret, leaves
    server healthy and session alive (does not cancel active turn / quit).
  - Redraw budget: no `\x1b[2J` after `Start()`; steady idle ticks / spinner
    frame change repaint bounded rows (no whole-screen repaint per delta).

## G8 — Top dropdown for tool/thinking collapse state + collapsed previews & streaming ticker

User: "user should have a short cut in the WebUI to: collapse/uncollapse all /
tool call / thinking block - this can be done via a menu option on top (drop down
and selected the state of tool/thinking", "collapse should show in the title a
preview of the content: bash the begining of the call - edit/write: file name /
change size (if fit) / thinking: begining of the message - during streaming: a
ticker of the content".

Current state (`chat-ui.js`):
- `fillToolItemContent` (`~3979`) builds `<details class="gchat-tool">` with
  `<summary class="gchat-tool-summary">` (name, status pill,
  `.gchat-tool-summary-text` from `toolCallDetail`). `toolCallDetail` (`~3956`)
  only handles edit/write `path|file|filename` and search — no bash command,
  no change size, and summary text renders even when expanded.
- `renderThinkingRegion` (`~3826`) `<summary class="gchat-thinking-toggle">`
  has only `Think` / `Think…`, no preview text.
- `disclosureState` keys are `<itemId>:tool` and `<itemId>:reasoning` /
  `<itemId>:activity`; `disclosuresExpanded` global default drives `open` in
  `fillToolItemContent` and `disclosureOpenFor`. Existing `#gchat-disclosure-toggle`
  button and `setDisclosuresExpanded` must keep working (`chat_client_disclosure_all_test.go`,
  `chat_client_ghost_icons_test.go`).

Contract:
- Top-bar menu dropdown (`#gchat-display-menu-btn` button in `#gchat-topbar` with
  `aria-haspopup`, `aria-expanded`, toggling `#gchat-display-menu` appended
  OUTSIDE `#gchat-topbar` — note display menu may contain `<select>` elements so
  must NOT live inside `#gchat-topbar` which forbids `<select>`). Place
  `#gchat-disclosure-toggle` inside it or keep alongside — it must remain in DOM
  with its icon and existing aria-label behavior.
  `#gchat-display-menu` contents:
  - All cards: Expand all / Collapse all actions (or `select` with
    expanded/collapsed) wired to `setDisclosuresExpanded`.
  - Tool calls state select (`#gchat-tool-state-select`, options Expanded/
    Collapsed) → sets open state of ALL `details.gchat-tool` disclosures and
    their `disclosureState` entries, updating open `<details>` nodes in place
    (no full stream rebuild) and tracking per-scope default for future/new
    items.
  - Thinking state select (`#gchat-thinking-state-select`, options
    Expanded/Collapsed) → same for `details.gchat-thinking` (`:reasoning` and
    `:activity` disclosure keys).
  - Individual `<details>` toggle keeps `disclosureState` in sync (listen to
    `toggle` or read `details.open` when syncing scope).
- Collapsed title preview (`chat-ui.js` + `chat.css`):
  - Pure CSS hides preview when `details[open]` (`details[open] .gchat-preview
    { display: none; }`) so expanding never needs re-render.
  - Tool summary preview element (`.gchat-preview`, inside `<summary>`):
    - bash / shell / terminal (`name` match or `parsed.command` string):
      beginning of command (`cleanPlain`, whitespace-collapsed, truncated with
      `…` to ~72 chars) — extend `toolCallDetail` (or dedicated preview helper)
      to extract `parsed.command`.
    - edit / write: file name/path (`parsed.path || parsed.file_path ||
      parsed.file || parsed.filename`) + change size when available & fits:
      `+adds/-dels` counted from `tool.diff` (`kind === "add"`/`"del"`), or
      fallback size from content bytes; label + size separated cleanly.
    - Other tools: existing `toolCallDetail` / `tool.summary` preview.
  - Thinking `<summary>` preview span (`.gchat-preview`): beginning of thinking
    text (`cleanPlain` / whitespace-collapsed first line prefix, ~80 chars).
  - Streaming ticker: while an item is streaming (`item.streaming === true` or
    `tool.status === "running" || tool.status === "pending"`) AND its
    `<details>` is collapsed, a preview ticker cycles a window of the content
    (e.g. sliding offset over the preview text / tail window every ~350ms on
    `G._clock.setTimeout`, driven like `syncSpinnerAnim` with signature-based
    start/stop so idle renders don't churn timers and timer stops when nothing
    collapsed-streaming remains). Preview also updates live from latest content
    on stream updates. Keep ticker deterministic and testable via harness
    `window.__advance(ms)`. Never use `.style.` or inline `style` attributes.
- Tests (goja): open top dropdown, select collapse for tool calls only →
  `details.gchat-tool.open === false` while `details.gchat-thinking.open` stays
  unchanged and stream `<li>` nodes are NOT replaced; select expand/collapse
  for thinking only and all; bash preview shows command start; edit/write
  preview shows file name and `+/-` change size from diff; thinking preview shows
  start of message; collapsed streaming thinking/tool preview text advances as
  ticker timer advances (`__advance`), and stops when expanded or finished;
  all CSS in `chat.css` (no inline styles).
