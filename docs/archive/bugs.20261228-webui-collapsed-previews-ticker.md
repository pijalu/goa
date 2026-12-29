# Collapsed cards lack content previews and a streaming ticker in the title

**Observed.** Collapsed tool cards showed mostly static/partial detail (only
edit/write path or search query via `toolCallDetail`; bash command not included;
no diff change size), and collapsed thinking blocks showed only `Think` with no
preview of what was thought. Streaming content inside a collapsed card was
invisible in the title.

**Expected.** Collapsed titles summarize their content:
- bash (and shell/terminal commands): beginning of the command.
- edit/write: file name/path plus change size when it fits (e.g. `+12/-3` or byte
  size fallback from content).
- thinking: beginning of the thinking message.
While the item is streaming and collapsed, the title preview acts as a ticker
of the content (live sliding preview), stopping cleanly when expanded or
settled, without rebuilding stream items or multiplying timers.

**Review.** `fillToolItemContent` (`chat-ui.js`) rendered
`.gchat-tool-summary-text` from `toolCallDetail(tool)`, which only extracted
`parsed.path || parsed.file || parsed.filename` for `edit`/`write` and `query`
for `search`, ignored `parsed.command` and `parsed.file_path`, and never counted
`tool.diff` (`kind` `add`/`del`/`ctx`) or content size. It also showed the same
summary text when `details.open` was true and false. `renderThinkingRegion`
built `<summary class="gchat-thinking-toggle">` with only `"Think…"` / `"Think"`
text and no preview element. The only `G._clock` timer loop in `chat-ui.js` was
`syncSpinnerAnim`, so no disclosure ticker existed. Existing tests pinned
`summary.textContent === "Think"` / `"Think…"` and e2e `clickExpr` uses real CDP
mouse events.

**Fix plan.**
- Render a `<span class="gchat-preview">` inside `<summary>` of both tool and
  thinking disclosures. In thinking summaries wrap the `Think…`/`Think` label in
  `<span class="gchat-thinking-label">` so the title label stays distinct from
  preview text. Pure CSS in `chat.css` hides `.gchat-preview` when
  `details[open]` (`details[open] > summary .gchat-preview { display: none; }`)
  and hides `.gchat-tool-summary-text` only while `details.gchat-tool:not([open])`
  so collapsed titles show the rich preview without duplicating path/detail
  text, while `.gchat-tool-summary-text` stays unchanged in the DOM.
- Add pure helpers `toolPreviewText(tool)` and `thinkingPreviewText(item)`
  (exported on `G.ui`):
  - Safely `JSON.parse` `tool.args` (try/catch, object tolerated).
  - bash/shell/terminal (name substring match or non-empty `parsed.command`
    string): `cleanPlain` + whitespace-collapsed command start, truncated to
    72 chars with `…` (path kept compact, 72-char budget).
  - edit/write (`path || file_path || file || filename`): path label plus
    `+adds/-dels` counted from `tool.diff` `kind === "add"` / `"del"` when diff
    non-empty; fallback `formatBytes` size from `parsed.content` /
    `parsed.new_string` when known, else omit size. Trim long path to fit size
    suffix inside ~72 chars. Other tools: `toolCallDetail` or `tool.summary`.
  - `thinkingPreviewText(item)`: ~80-char `cleanPlain` whitespace-collapsed
    beginning of `item.thinking` (or `item.markdown`) with `…`.
  - Thinking visibility stays controlled by `hidden` on `<details>` via the
    Show reasoning pref, so `.gchat-preview` never makes hidden thinking
    visible and ticker skips `det.hidden` thinking.
- Implement `syncPreviewTicker()` modeled on `syncSpinnerAnim`:
  - Store per-render `{base, ticker, streaming}` info on each `<details>` DOM
    node (`__gchatPreview`) from the exact item/tool record passed to
    `renderThinkingRegion` / `fillToolItemContent` (thinking `item.streaming`,
    tool `status` `running` or `pending`), so it naturally tracks the rendered
    item/record (including any later presentation-level thinking merge) and
    updates from latest content on `reconcileStream`.
  - `collectCollapsedStreamingPreviews()` reads live `<details>` under
    `#gchat-stream`, selecting only connected collapsed (`!det.open`), non-hidden
    disclosures with `info.streaming` true and a `.gchat-preview` node.
  - Maintain ONE `G._clock.setTimeout` chain every 350 ms shared by all active
    entries; each tick re-collects live entries, advances a cyclic offset by 7
    chars, and writes a 56-char sliding window over normalized content to
    `.gchat-preview.textContent` only (never touches `details.open`).
  - Key timer lifecycle on the sorted active disclosure-key signature: if keys
    are unchanged and `timerId` is live, renders do not clear/restart timers;
    otherwise restart cleanly. When no collapsed streaming entries remain,
    `stopPreviewTicker()` calls `G._clock.clearTimeout` and nulls `timerId`
    immediately. Expansion restores non-ticking `base` text via
    `recordDisclosureToggle`; settle re-renders `base` text.
  - Sync calls wired into `reconcileStream` end, `setDisclosuresExpanded`,
    `setDisclosureScopeOpen`, manual `<details>` toggle/summary click, and
    `setShowThinking`, plus `stopPreviewTicker()` in `resetForTest`.
- Update tests that pinned `summary.textContent === "Think"`/`"Think…"` and e2e
  reasoning summary probes to assert `.gchat-thinking-label` (and presence of
  `.gchat-preview`), per contract rule 3.3 (old DOM shape replaced by preview
  feature, not a newly logged bug).
- Add real headless Chromium e2e coverage for the dropdown, scoped collapse,
  computed-style preview hiding, live real-clock ticker, and dismissal.

**Tests.**
- Added `internal/webui/chat_client_previews_ticker_test.go`:
  `TestCollapsedToolAndThinkingPreviews` (bash/shell/terminal command start,
  edit `+12/-3` from diff, write `file_path` + diff, content byte-size fallback
  `11 B`, search detail fallback, thinking ~80-char `…` preview, assistant
  reasoning preview, Show reasoning off containment in `[hidden]`, CSS rule).
  `TestCollapsedStreamingPreviewTicksAndStops` (expanded streaming items do
  not tick; collapsed thinking/tool/pending previews all change after one
  `window.__advance(350)`; `details.open` unchanged; single shared 350 ms timer
  verified via `window.__pendingTimers()` across repeated renders and stream
  updates; expanding via summary click stops only that preview while tool
  continues; bare `.open = true` also stops; expand-all clears timer and clock
  advance changes nothing; re-collapse restarts single timer; settling all
  items clears timer immediately and leaves static base previews).
- Added `e2e/chatplane/display_menu_previews_test.go`:
  `TestDisplayMenuScopesPreviewsAndTickerInBrowser`.
- Updated label assertions in `internal/webui/chat_client_reasoning_test.go`
  (`TestReasoningDisclosureActiveSettled`, `TestReasoningShowThinkingVisibility`,
  `TestReasoningAbsentEmptyWhitespaceAndError`),
  `internal/webui/chat_thinking_card_test.go` (`TestThinkingCardPrintsOneTitle`),
  and `e2e/chatplane/webui_fixes_test.go` (`probeReasoningActive`,
  `probeReasoningSettled`, `probeReasoningTitle`).

**Validation.**
- RED before fix: `go test -count=1 -timeout 60s ./internal/webui -run
  'TestCollapsedToolAndThinkingPreviews|TestCollapsedStreamingPreviewTicksAndStops'`
  failed with `chat.css must target details[open] .gchat-preview` and
  `Cannot read property 'textContent' of undefined` (missing `.gchat-preview`).
- GREEN unit/package: `go test -count=1 -timeout 180s ./internal/webui` → `ok`
  (9.779s after Commit 2 changes; also re-run after race pass).
- Quality gates (each run separately): `go vet ./...` (0), `GOOS=linux
  GOARCH=amd64 go vet ./...` (0), `GOOS=windows GOARCH=amd64 go vet ./...` (0),
  `go vet -tags e2e ./e2e/chatplane` (0), `staticcheck ./...` (0),
  `gocognit -over 15 .` (0 findings), `gocyclo -over 12 .` (only the seven
  documented pre-existing baseline entries; new/modified test files have 0),
  `gofmt -l` on touched Go files (empty). Note: non-required `staticcheck -tags
  e2e ./e2e/chatplane` reports pre-existing compile/unused warnings in
  `cdp.go`/`harness.go`/`cdp_ext.go` unrelated to this change.
- Real headless Chromium (`W5_CHATPLANE_ROOT=/tmp/goa-e2e-disclosure`, each run
  separately; all `TestMain` cleanup gates passed with `final_ps_leaked_processes=0`):
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run
    'TestDisplayMenuScopesPreviewsAndTickerInBrowser'` → `ok` (14.420s).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run
    'TestWebUIFix4ReasoningVisibilityAndDisclosureMemory'` → `ok` (12.580s after
    Commit 2 changes; also 16.442s after Commit 1).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run
    'TestWebUIFix3ResponseFirstPresentationOrder|TestWebUIFix6CSPAndConsoleCleanAcrossNewControls'`
    → `ok` (24.384s).
  - `go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run
    'TestWebUIFix1ToolsPaletteSearchToggleAndReadOnly|TestWebUIFixLongMarkdownAndMobileLayout'`
    → `ok` (22.528s).
- Visually inspected actual Chromium screenshots
  `/tmp/goa-e2e-disclosure/chatplane/screenshots/display-menu-collapsed-previews.png`
  (open Display options menu with All-cards icon toggle, Expand all/Collapse all
  buttons, Tool calls/Thinking blocks Collapsed selects; collapsed `bash ok`
  shows `ls -la /tmp && echo hello-from-preview`; collapsed `edit ok` shows
  `internal/webui/assets/chat-ui.js +1/-2`; collapsed `Think` and `Think…` show
  opening text with no overflow) and `reasoning-settled.png` (collapsed settled
  reasoning shows `Think W5-REASON-THINK-MARKER …` preview without duplication).
- Process cleanup: `ps` sweep after runs found no `agent-browser` or run-root
  `goa server` processes left by the suite (unrelated pre-existing desktop Chrome
  on `/tmp/uix-cdp-profile` was left untouched).

**Resolution.** Added collapsed-title previews and a signature-keyed 350 ms
`G._clock` streaming ticker for tool and thinking disclosures in
`internal/webui/assets/chat-ui.js` and `internal/webui/assets/chat.css`, kept
`.gchat-tool-summary-text` intact in DOM while hiding it in CSS for collapsed
tools, separated thinking title labels into `.gchat-thinking-label`, updated
label-shape assertions in unit and e2e tests, added real-browser e2e coverage,
and documented the behavior in `docs/WEBUI.md`. Strict CSP stays clean (no
inline style or `innerHTML`).

Tests: added `internal/webui/chat_client_previews_ticker_test.go`
(`TestCollapsedToolAndThinkingPreviews`,
`TestCollapsedStreamingPreviewTicksAndStops`) and
`e2e/chatplane/display_menu_previews_test.go`
(`TestDisplayMenuScopesPreviewsAndTickerInBrowser`); updated
`internal/webui/chat_client_reasoning_test.go`
(`TestReasoningDisclosureActiveSettled`, `TestReasoningShowThinkingVisibility`,
`TestReasoningAbsentEmptyWhitespaceAndError`),
`internal/webui/chat_thinking_card_test.go` (`TestThinkingCardPrintsOneTitle`),
and `e2e/chatplane/webui_fixes_test.go`
(`TestWebUIFix4ReasoningVisibilityAndDisclosureMemory` probes).
