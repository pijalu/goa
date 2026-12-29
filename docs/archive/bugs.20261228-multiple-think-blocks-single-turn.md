# Multiple Think blocks render for a single turn

**Observed.** A turn that thinks between tool calls renders many separate
`Think` / `Think…` disclosure cards (e.g. `th1`, `th2`, `th3` stacked in the
activity area), instead of one coherent thinking block.

**Expected.** Each turn shows a single consolidated thinking block containing
its thinking segments in order (streaming while any segment is still
streaming), plus one thinking disclosure per assistant message that carries
its own reasoning field.

**Review.** Server `typedItem` in `internal/app/chat_serialize.go` maps each
`tui.ConsoleThinkingBlock` entry in the TUI transcript to its own
`ChatItem{Kind: "thinking", Thinking: ...}` with its own `id` and `turn_id`.
A turn with N tool rounds therefore emits N separate `thinking` items.
Client `reconcileStream` created one `<li data-item-id>` per item from
`presentationItems`, and `fillItemBody` (`kind === "thinking"`) calls
`renderThinkingRegion` which builds a separate `<details class="gchat-thinking">`
for each record. `presentationItems` also clustered all `thinking` items
adjacent in the activity stack, making N `Think` cards stack side by side.

During implementation a related state-machine gap in `disclosureOpenFor`
surfaced: it handled the streaming-to-settled transition (auto-collapse on
settle) but not the symmetric settled-to-streaming transition under the same
disclosure key. With a merged card keyed by the first thinking segment's id,
segment 1 settles (`disclosureState[key] = { open: false, streaming: false }`)
and then segment 2 starts streaming (`streaming: true`) — without a
settled-to-streaming branch the merged card stayed closed (`st.open === false`)
while actively streaming.

**Fix plan.**
- Coalesce thinking items in presentation only (`presentationItems` in
  `chat-ui.js`; never mutate or splice canonical `state.items`):
  - Within each contiguous turn group `[start, end)`, merge all
    `kind === "thinking"` items into ONE view record: `id` = first non-blank
    segment's thinking item `id` (keeps `data-item-id` and `<id>:activity`
    `data-disclosure-key` live in `pruneDisclosures`), `thinking` = non-blank
    trimmed segment texts joined by `"\n\n"`, `streaming` = true iff any
    member thinking item has `streaming === true` (including a streaming
    member whose text is still blank), `turn_id` = group turn id (shallow copy
    of first non-blank item also preserves `created_at_ms` for ordering).
  - Emit that single merged record once with `activity: true` at the front of
    the activity stack (right after featured primary response when present,
    before tools and non-primary assistant items), followed by remaining
    non-thinking group items in canonical relative order (`activity: true`).
  - Coalesce adjacent standalone (`turn_id === ""`) runs of `kind ===
    "thinking"` items the same way with `activity: false` (non-thinking items
    such as user messages or tools break adjacency).
  - Omit the merged thinking record when all segments are blank (matches
    `renderThinkingRegion` returning null for empty text; no empty `<li>`).
  - Keep assistant `item.thinking` rendering via
    `renderThinkingRegion(container, item, "reasoning")` unchanged (key
    `<id>:reasoning`, one per assistant message carrying reasoning).
- Fix `disclosureOpenFor` to handle settled-to-streaming transition (`st.streaming
  === false && streaming` returns `true`) symmetrically with existing
  streaming-to-settled collapse (`st.streaming === true && !streaming` returns
  `false`), gated by `disclosuresExpanded === null && scopeDefaultOpenFor(scope)
  === null` so explicit collapse-all/expand-all or display-menu tool/thinking
  scope defaults still win (and manual collapse during streaming keeps
  `st.streaming === true` and is not overridden). Once settled it collapses
  once unless an explicit scope/global override is active; per-card toggle and
  summary focus survive in-place rebuilds via `disclosureState` +
  `captureDisclosures`/`restoreFocusWithin`.
- Update unit tests and e2e helpers that pinned one `<li>` / one thinking card
  per canonical thinking segment or one-per-segment record count, keeping all
  Goal 3 collapse-scope select, `.gchat-preview` and streaming ticker
  assertions intact (and exercising them on a genuinely merged card).

**Tests.**
- New `internal/webui/chat_client_thinking_coalesce_test.go` (goja DOM harness,
  all five subtests red-verified failing on pre-fix code before implementation):
  `TestTurnThinkingSegmentsRenderSingleThinkBlock` with subtests:
  - `SegmentsJoinedInOrderAndStreamingState` — 3 `thinking` items (including
    whitespace-padded `"  segment one  "`) + 2 tools in one `turn_id` plus user
    boundary and final assistant message render exactly ONE
    `details.gchat-thinking` in `#gchat-stream` under `<li data-item-id="th-a">`
    with `gchat-turn-activity`, `data-disclosure-key="th-a:activity"`, `<pre>`
    equal to `"segment one\n\nsegment two\n\nsegment three"`, `data-streaming="1"`,
    label `Think…`, `open === true`, `.gchat-preview` present; canonical
    `state.items` keeps length 7 and 3 untouched thinking items with original
    text/order; partial settle stays streaming, `message.append` on middle
    segment updates merged `<pre>` without new card, full settle flips to
    `Think` / `data-streaming="0"` and collapses once.
  - `DisclosureOpenStateStableAcrossRebuilds` — user summary click opens
    settled merged card and focuses summary; second-segment upsert, another
    turn's thinking upsert, and `U.render` reuse `<li>` node (`liOf("th-first")
    === liBefore`), keep `open === true`, preserve summary focus and
    `th-first:activity` key (proves `pruneDisclosures` did not drop it), keep
    second segment `<li>` absent and other turn's card separate.
  - `BlankSegmentsSkippedAndAllBlankOmitted` — blank first segment (`tb0`)
    skipped so merged card takes first non-blank id `tb1` and `<pre>`
    `"real thought"`; all-blank thinking items emit no `<li>` and no empty
    `details.gchat-thinking`.
  - `AdjacentStandaloneSegmentsCoalescedOnlyWhenAdjacent` — adjacent
    `turn_id === ""` thinking `sa` + `sb` merge at `sa` (joined text, streaming
    true); user boundary keeps `sc` separate; user and tool boundaries break
    runs so `sd` and `se` stay separate (4 cards total).
  - `CollapseScopePreviewAndTickerWorkOnMergedCard` — Goal 3 compatibility on
    a genuinely merged two-segment card: `#gchat-thinking-state-select` real
    `change` to `collapsed` collapses merged card and its `.gchat-preview`
    ticks after `__advance(350)` while any segment streams (and `details.open`
    stays false), `message.append` live marker appears in `<pre>` and ticker
    keeps advancing, `expanded` scope select opens merged card in place without
    replacing `<li>`, settling last segment stops ticker permanently and
    shows `Think` / `data-streaming="0"`, canonical `state.items` still has 2
    thinking items.
- Updated existing unit tests that pinned replaced per-segment / count
  contracts:
  - `internal/webui/chat_client_presentation_test.go`:
    `TestPresentationItemsTable` (record-count invariant now checks exact
    expected view record count instead of `out.length === input.length`;
    `multi-tool-rounds-final-answer`, `assistant-before-tools`,
    `streaming-fallback-picks-streaming-assistant` pin merged thinking first
    in activity stack with merged `thinking === "one\n\ntwo"` and `turn_id`),
    `TestPresentationKeepsNonPrimaryAssistantCanonicalOrder` (pins primary
    first, merged thinking next, non-thinking non-primary in canonical order).
  - `internal/webui/chat_client_reasoning_test.go`:
    `TestReasoningAbsentEmptyWhitespaceAndError` (standalone `s1..s4` adjacent
    run merges non-blank `s3`/`s4` into one streaming card at `s3` joining
    `"activity text\n\nlive activity"`, settles to `Think` once `s4` settles;
    assistant reasoning matrix and disclosure key tests unchanged).
  - `internal/webui/chat_thinking_card_test.go`:
    `TestThinkingCardPrintsOneTitle` (adjacent standalone `x2` coalesces into
    `x1` card with one `Think…` title, single `details.gchat-thinking`,
    streaming pill, `.gchat-preview` and joined `<pre>` text).
  - `chat_client_time_empty_test.go` was inspected: its only thinking item
    (`id: "40"`, `turn_id: "t1"`) is the sole thinking item in its turn group
    and retains `<li data-item-id="40">` with no `<time>` element, so no edit
    was needed there.
- E2E alignment in `e2e/chatplane`:
  - `webui_fixes_test.go` `probeOrder` `missingFromDOM` probe now checks every
    `presentationItems(st.items)` view record id appears in `<li data-item-id>`
    DOM (1 view record = 1 `<li>`), rather than requiring a separate `<li>`
    for thinking segments merged into one card; `TestWebUIFix3ResponseFirstPresentationOrder`
    assertions themselves are unchanged.
  - `display_menu_previews_test.go` `TestDisplayMenuScopesPreviewsAndTickerInBrowser`
    gives settled `dm-th` its own `turn_id` (stays an independent settled
    preview card) and puts `dm-live-th` and new second segment `dm-live-th-2`
    in the same turn `dm-turn-live`, asserting they merge into ONE card under
    `dm-live-th` containing both segment texts — so every Goal 3 scope-select,
    preview CSS, and ticker assertion now runs against a genuinely coalesced
    thinking card in Chromium.

**Validation.**
- `go test -count=1 -timeout 180s ./internal/webui` -> `ok
  github.com/pijalu/goa/internal/webui 9.631s` and `9.831s` (clean re-run).
- `go vet ./...` -> exit 0.
- `GOOS=linux GOARCH=amd64 go vet ./...` -> exit 0.
- `GOOS=windows GOARCH=amd64 go vet ./...` -> exit 0.
- `go vet -tags e2e ./e2e/chatplane` -> exit 0.
- `staticcheck ./...` -> exit 0, zero warnings.
- `gocognit -over 15 .` -> zero entries.
- `gocyclo -over 12 .` -> only the seven pre-existing baseline entries listed
  in Global execution contract rule 5; no new entries.
- Real headless Chromium runs (`-tags e2e`, mock LLM + `agent-browser`
  headless, `W5_CHATPLANE_ROOT=/tmp/goa-e2e-stream`, each command run
  separately; every run's `cleanup_report.txt` recorded
  `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true` and
  `final_ps_leaked_processes=0`):
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIFix3ResponseFirstPresentationOrder|TestWebUIFix2MessageTimestamps'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 19.005s` (`cleanup_report.txt`
    `final_ps_leaked_processes=0`).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIFix4ReasoningVisibilityAndDisclosureMemory|TestWebUIFix6HostilePayloadsStayLiteralInBrowser'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 19.230s` (`cleanup_report.txt`
    `final_ps_leaked_processes=0`).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestDisplayMenuScopesPreviewsAndTickerInBrowser'`
    -> `ok github.com/pijalu/goa/e2e/chatplane 11.393s`
    (`browser_cleanup_ok=true`, `final_ps_leaked_processes=0`).
    Visually inspected screenshot
    `/tmp/goa-e2e-stream/chatplane/screenshots/display-menu-collapsed-previews.png`
    confirming display menu with Thinking blocks = Collapsed and Tool calls =
    Collapsed, one settled `Think` card with preview, and ONE merged
    `Think…` card (with `streaming` pill) for the two live segments in
    `dm-turn-live` collapsed with `.gchat-preview` shown (no second card).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestStreamingMarkdownXSSClipboardWrapAndShortcuts|TestSteeringFollowupQueueAfterTurnAndCancel'`
    -> `TestStreamingMarkdownXSSClipboardWrapAndShortcuts` passed;
    `TestSteeringFollowupQueueAfterTurnAndCancel` failed on the pre-existing
    `setBusyMode` `#gchat-busy-mode` null dereference (`session_test.go:227`,
    `browser_cleanup_ok=true`, `final_ps_leaked_processes=0`), already logged
    in `bugs.md` and fixed in its own separate commit immediately after this
    commit, after which the full steering/cancel e2e passes (verified there).

**Resolution.** `chat-ui.js` `presentationItems` now coalesces
`kind === "thinking"` items per contiguous turn group into one merged view
record (`mergedThinkingItem` builds a shallow copy of the first non-blank
thinking item with `thinking` = non-blank trimmed segments joined by `"\n\n"`,
`streaming` = any member `streaming === true`, `turn_id` = group turn id, or
`null` when all blank) emitted with `activity: true` first in the activity
stack after featured primary response, followed by non-thinking non-primary
group items in canonical relative order (`pushTurnGroupPresentation`), and
coalesces adjacent standalone `turn_id === ""` thinking runs with
`activity: false` (`pushStandaloneItem`). Canonical `state.items` is never
mutated; assistant `item.thinking` reasoning disclosures and `<li>` keyed
reconcile are untouched. `disclosureOpenFor` gained the symmetric
settled-to-streaming transition branch (respecting `disclosuresExpanded` and
`scopeDefaultOpenFor` overrides) so a merged card whose first segment had
settled re-opens when a later segment in the same turn starts streaming, and
auto-collapses once all segments settle. Because merged cards render through
the existing `renderThinkingRegion(..., "activity")` path, they automatically
keep `data-disclosure-key` `<id>:activity`, `.gchat-preview`,
`data-streaming`, scope-select wiring (`scope = "thinking"`) and
`syncPreviewTicker` streaming ticker support. `docs/WEBUI.md` updated with
the coalescing and disclosure-transition contract.

Tests:
- `internal/webui/chat_client_thinking_coalesce_test.go`:
  `TestTurnThinkingSegmentsRenderSingleThinkBlock` (added, with subtests
  `SegmentsJoinedInOrderAndStreamingState`,
  `DisclosureOpenStateStableAcrossRebuilds`,
  `BlankSegmentsSkippedAndAllBlankOmitted`,
  `AdjacentStandaloneSegmentsCoalescedOnlyWhenAdjacent`,
  `CollapseScopePreviewAndTickerWorkOnMergedCard`).
- `internal/webui/chat_client_presentation_test.go`:
  `TestPresentationItemsTable` (updated),
  `TestPresentationKeepsNonPrimaryAssistantCanonicalOrder` (updated).
- `internal/webui/chat_client_reasoning_test.go`:
  `TestReasoningAbsentEmptyWhitespaceAndError` (updated standalone section).
- `internal/webui/chat_thinking_card_test.go`:
  `TestThinkingCardPrintsOneTitle` (updated streaming standalone section).
- `e2e/chatplane/webui_fixes_test.go`:
  `probeOrder` (helper `missingFromDOM` updated to view-record ids; used by
  `TestWebUIFix3ResponseFirstPresentationOrder` and
  `TestWebUIFix6HostilePayloadsStayLiteralInBrowser`).
- `e2e/chatplane/display_menu_previews_test.go`:
  `injectDisplayPreviewFixture` (fixture updated for merged card; used by
  `TestDisplayMenuScopesPreviewsAndTickerInBrowser`).
