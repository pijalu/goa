# Model detail is a two-line card and lacks the inline usage bar

**Observed.** In the WebUI chat status bar (`#gchat-status-bar` above the
composer), `#gchat-model-summary` rendered as a boxed card with two stacked
lines: `(provider) model • level • [quota]` on `#gchat-model-line` (line 1) and
token/usage figures (`↑in ↓out ...`) on `#gchat-usage-line` underneath (line 2).
The context usage meter (`#gchat-context-indicator` with `<progress>` +
percentage) was not part of this element — it floated in a separate full-width
row `#gchat-context-chat-slot` above `#gchat-scroll`. Thinking level `off`
rendered as ` • off` (unlike TUI), and once `summaryLevel.hidden` became `true`
it was never reset to `false`. `<progress>` carried `.gchat-context-meter` while
`chat.css` declared `.gchat-context-meter { display: flex }` and a matching
nothing descendant rule `.gchat-context-meter progress`, breaking native meter
sizing/painting.

**Expected.** Model detail is a single flat element on one horizontal nowrap
line matching the TUI status bar: model provider/name/level/quota spans, usage
figures, and the inline context meter (`<progress>` bar + `%`) together on one
line, with `off`/empty thinking omitted and warn/critical meter tones matching
TUI `formatContextUsage` (>70% warn, >90% critical).

**Review.** `buildStatusBar` (`internal/webui/assets/chat-ui.js`) appended two
sibling spans (`#gchat-model-line` and `#gchat-usage-line`) to
`#gchat-model-summary`, while `.gchat-model-summary` in `chat.css` was a column
card (`flex-direction: column`, `max-width: 420px`, `border: 1px solid`,
`background: var(--gchat-panel-bg)`, `padding: 5px 9px`). The meter nodes were
created in `buildTopbar` inside `mainCtxSlot` (`#gchat-context-chat-slot`)
inserted before `#gchat-scroll` by id. `<progress class="gchat-context-meter">`
matched `.gchat-context-meter { display: flex }` (line ~640) and
`.gchat-context-meter { width: 54px; height: 5px }` (line ~380) and never matched
`.gchat-context-meter progress`. `renderModelSummary` tested `if (level)`
instead of omitting `"off"` and never assigned `summaryLevel.hidden = false` in
the non-empty branch. During browser screenshot validation we also observed two
visual defects that DOM-only tests cannot catch:
1. CSS line boxes of flex items strip boundary ASCII spaces, so `mProv`'s
   trailing space (`"(mock) "`) and `mLevel`/`mQuota`'s leading spaces were
   visually trimmed, gluing `(mock)mock-chat-2•` together.
2. When `context_max_tokens` is `0` (model with unknown window size), the
   pre-existing `renderTopbar` block clamped `pVal` against fallback `pMax=100`
   while computing `percent` as `0` (`maxTok > 0` false), painting a 100%-full
   bar next to `0%`. Fixed in its own separate commit and archived in
   `docs/archive/bugs.20261228-context-meter-unknown-max-full-bar.md` per
   Global Contract rules 3–4.

**Fix plan.**
- Keep `#gchat-model-summary` as the picker trigger `<button type="button">`
  with exactly one child `#gchat-model-line` (`display: inline-flex`, row,
  `flex-wrap: nowrap`, `align-items: center`, `white-space: nowrap`).
- Move `#gchat-usage-line` and build `#gchat-context-indicator`
  (`<progress id="gchat-context-progress" class="gchat-context-meter">` +
  `<span id="gchat-context-text" class="gchat-context-text">`) directly inside
  `#gchat-model-line` alongside `#gchat-model-line-provider`, `-name`, `-level`,
  `-quota`; store them on `topbarRefs`. Remove `#gchat-context-chat-slot`
  creation/insertion and its CSS rule, plus the obsolete `.gchat-context-meter
  progress` and `display: flex` meter rules.
- Restyle `.gchat-model-summary` flat (`flex-direction: row`, `nowrap`,
  `background: transparent`, `border: 1px solid transparent`, compact padding,
  `flex: 1 1 auto; min-width: 0; max-width: 100%`, no `420px` cap) and
  `.gchat-status-bar` `flex-wrap: nowrap`. Add CSS margins on the model flex
  items so TUI `textContent` strings stay exact while visual spacing is
  preserved after flex-item line-box space trimming.
- Style `progress.gchat-context-meter` itself: `appearance: none`,
  `display: inline-block` (not `flex`), `width: 64px`, `height: 6px`,
  `accent-color: var(--gchat-accent)`, themed track
  `::-webkit-progress-bar { background-color: var(--gchat-border) }` and fills
  `::-webkit-progress-value` / `::-moz-progress-bar` with `var(--gchat-accent)`,
  plus `data-tone="warn"` (`--gchat-warning`) and `data-tone="critical"`
  (`--gchat-error`) overrides on `accent-color` and both fill pseudo-elements
  and adjacent `.gchat-context-text` color.
- In `renderModelSummary`, compute `showLevel = level !== "" && level !== "off"`,
  always set `summaryLevel.hidden = !showLevel`, set `" • " + level` and
  `data-level` only when shown, otherwise `removeAttribute("data-level")`.
  In `renderTopbar`, set `ctxProg` `data-tone` from unrounded `curTok / maxTok *
  100` (`> 90` critical, `> 70` warn, else `normal`).
- Update `docs/WEBUI.md` parity matrix and section 8.4 to document the
  single-line model summary + inline meter contract.

**Tests.** New file `internal/webui/chat_client_model_summary_line_test.go`:
- `TestModelSummaryRendersSingleLineWithInlineContextMeter` (verified RED
  before fix, GREEN after): `summary` has exactly one child `#gchat-model-line`;
  all six part IDs are direct children of `#gchat-model-line` with no inline
  `style` attribute; `#gchat-context-indicator` contains `<progress>` and
  percentage text; `#gchat-context-chat-slot` absent from DOM and `.gchat-main`;
  summary and indicator outside `#gchat-topbar`, inside `#gchat-status-bar`;
  `usage` keeps `↑1.5K` / `50%/10K` and `pct` shows `50%`.
- `TestModelSummaryOmitsOffThinkingAndUnhidesWhenSet` (RED → GREEN): table of 7
  sequential `thinking_level` transitions (`""` → `off` → `high` → `off` →
  `low` → `""` → `xhigh`) asserting `hidden`, `textContent` (`" • high"` when
  shown, `""` when hidden), `data-level`, and no dangling ` • ` separator.
- `TestContextProgressMeterToneFollowsTUIThresholds` (RED → GREEN): 9 cases
  pinning exact TUI strict boundaries (`70%` normal, `70.5%` warn, `90%` warn,
  `90.5%` critical, recovery back to `normal`, unknown max `0` normal).
- `TestModelSummaryAndInlineProgressCSSRules` (RED → GREEN): static CSS rule
  checks for `.gchat-model-summary`, `.gchat-model-line`, `.gchat-status-bar`,
  `progress.gchat-context-meter` (no `display: flex`, `64px`/`6px`/
  `accent-color`), track/fill pseudo-elements, `data-tone` warn/critical rules,
  and absence of `.gchat-context-chat-slot` and `.gchat-context-meter progress`.
Updated `TestContextUsageShowsPercentInChatWithTokenTooltip`
(`chat_client_titlebar_icons_test.go` — now asserts slot removed and indicator
inside model summary line) and `TestStatusBarMountsInComposerRegion`
(`chat_client_status_bar_test.go` — single child summary + inline IDs).
Real-browser assertions extended in `e2e/chatplane/webui_model_select_test.go`
via new helpers in `e2e/chatplane/webui_model_summary_line_test.go`
(`assertModelSummarySingleLineLayout` with computed `flexDirection`/`flexWrap`/
`whiteSpace`/transparent background/`64×6` progress box, vertical-center
alignment on one line, `>=2px` provider-to-name gap, `data-tone` accent-color
distinctness across normal/warn/critical, and dark/light screenshots).

**Validation.**
- RED before fix: all six targeted tests failed together on `go test -count=1
  -timeout 60s ./internal/webui -run
  'TestModelSummaryRendersSingleLineWithInlineContextMeter|TestModelSummaryOmitsOffThinkingAndUnhidesWhenSet|TestContextProgressMeterToneFollowsTUIThresholds|TestModelSummaryAndInlineProgressCSSRules|TestContextUsageShowsPercentInChatWithTokenTooltip|TestStatusBarMountsInComposerRegion'`
  (`--- FAIL` on all six, 0.346s).
- `go test -count=1 -timeout 180s ./internal/webui` → `ok
  github.com/pijalu/goa/internal/webui 8.646s` (includes static CSP grep test
  `TestChatScriptsStaticCSPGrep` — zero `.style.`, `style=`, `innerHTML`,
  `setAttribute("style", ...)` tokens in `chat-ui.js` / `chat-modal.js`).
- `go vet ./...`, `GOOS=linux GOARCH=amd64 go vet ./...`,
  `GOOS=windows GOARCH=amd64 go vet ./...`, `go vet -tags e2e ./e2e/chatplane`
  → each exit 0 (run separately, never chained).
- `staticcheck ./...` → exit 0, 0 warnings.
- `gocognit -over 15 .` → 0 warnings. `gocyclo -over 12 .` → only the seven
  pre-existing baseline entries (none added or modified).
- `gofmt -l` on modified Go files → empty.
- `go vet -tags e2e ./e2e/chatplane` run separately before browser run → exit 0.
- Real headless Chromium (`W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1`, fresh root):
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1 go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIModelSelectListsConfiguredModelsAndSwitches|TestWebUIFix6CSPAndConsoleCleanAcrossNewControls' -v`
  (bash timeout 295s) → PASS: `TestWebUIFix6CSPAndConsoleCleanAcrossNewControls`
  (14.63s), `TestWebUIModelSelectListsConfiguredModelsAndSwitches` (5.82s),
  `ok github.com/pijalu/goa/e2e/chatplane 26.865s`; cleanup report
  `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true`,
  `final_ps_leaked_processes=0`. No leftover servers or browsers.
  Observed browser logs for both dark and light themes:
  `summaryH=27.0 lineH=21.0 prog=64.0x6.0 value=2808 max=20000 tone=normal
  pct="14%" usage="↑2.7K ↓64 2373.9 tok/s CH:5%▸5% 14%/20K"`.
- Screenshot PNGs persisted and inspected with `read include_image: true`:
  - `/tmp/goa-e2e-g1/chatplane/screenshots/model-summary-single-line-dark.png`
    (69328 bytes)
  - `/tmp/goa-e2e-g1/chatplane/screenshots/model-summary-single-line-light.png`
    (70495 bytes)
  Both show `(mock) mock-chat-2 • [quota] ↑2.7K ↓64 ... 14%/20K` followed by the
  inline blue `<progress>` bar (partial fill on grey track) and `14%` on one
  single horizontal line, on a flat transparent summary button with no card
  border or `off` suffix, with no floating context meter row above
  `#gchat-scroll` and `Coder │ yolo` controls still aligned on the right of
  `#gchat-status-bar`.

**Resolution.** `buildTopbar` no longer builds or mounts a context slot row
above `#gchat-scroll`; `buildStatusBar` creates the context indicator inside
`#gchat-model-line` (the only child of `#gchat-model-summary`) together with
`#gchat-usage-line` and the four model spans. `renderModelSummary` omits `""`
and `off` thinking levels and always toggles `summaryLevel.hidden`, and
`renderTopbar` sets `data-tone` on `progress.gchat-context-meter`. `chat.css`
flattens `.gchat-model-summary`, makes `.gchat-model-line` and
`.gchat-status-bar` nowrap rows, adds flex-item margins for clean visual
spacing without touching TUI `textContent`, and styles the `<progress>` itself
with themed track/fill and `data-tone` warn/critical rules. `docs/WEBUI.md`
documents the new layout.

Tests:
- `internal/webui/chat_client_model_summary_line_test.go`
  (`TestModelSummaryRendersSingleLineWithInlineContextMeter`,
  `TestModelSummaryOmitsOffThinkingAndUnhidesWhenSet`,
  `TestContextProgressMeterToneFollowsTUIThresholds`,
  `TestModelSummaryAndInlineProgressCSSRules` — all new).
- `internal/webui/chat_client_titlebar_icons_test.go`
  (`TestContextUsageShowsPercentInChatWithTokenTooltip` — updated).
- `internal/webui/chat_client_status_bar_test.go`
  (`TestStatusBarMountsInComposerRegion` — updated).
- `e2e/chatplane/webui_model_select_test.go`
  (`TestWebUIModelSelectListsConfiguredModelsAndSwitches` — calls the single-
  line layout check; `mock-chat-2` fixture sets `context_window: 20000` so a
  real turn populates a non-zero meter percentage).
- `e2e/chatplane/webui_model_summary_line_test.go`
  (`assertModelSummarySingleLineLayout`, `measureSummaryLine`,
  `checkSummaryLineGeometry`, `summaryLineFlexOK`, `summaryStyleChecks`,
  `summaryLayoutChecks`, `centerOnLine`, `assertProgressToneAccentColors` —
  new).
