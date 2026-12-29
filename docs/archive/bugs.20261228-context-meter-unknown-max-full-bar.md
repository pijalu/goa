# Context meter shows a full progress bar with `0%` text when `context_max_tokens` is unknown

**Observed.** When a model's context window limit is unknown
(`status.context_max_tokens` is `0`, e.g. mock models without configured
`context_window`), the context meter `#gchat-context-indicator` rendered a
100%-full `<progress>` bar next to `0%` text and `data-tone="normal"`, with
`aria-label` claiming `Context usage 0 percent`. Reproduced in real headless
Chromium (`value=100 max=100 tone=normal pct="0%"`) during single-line status
bar screenshot inspection. TUI `formatContextUsage`
(`internal/app/stats_footer.go`) returns `"?"` when `max <= 0`.

**Expected.** When `context_max_tokens` is unknown (`<= 0`), `<progress>` shows
an empty bar (`value=0`) and text shows `"?"` (TUI parity), `data-tone` stays
`normal`, tooltip shows `<curTok> / auto tokens`, and `aria-label` describes an
unknown automatic window with the token count. When `context_max_tokens > 0`,
existing percentage text, clamped `value`/`max`, and `normal`/`warn`/`critical`
tones are unchanged.

**Review.** In `renderTopbar` (`internal/webui/assets/chat-ui.js`),
`pMax = maxTok > 0 ? maxTok : 100` supplied a synthetic denominator of `100`
for the `<progress>` element, so `pVal = Math.max(0, Math.min(pMax, curTok))`
clamped any real token count (`curTok` ≥ 100) to `100` (`value=100 max=100`, a
full bar). Meanwhile `percent` computed `maxTok > 0 ? ... : 0` (`0`), so text
and `aria-label` reported `0%`. Bar fill and text label used two contradictory
denominators.

**Fix plan.** Extract `updateContextMeter(status)` called from `renderTopbar`.
When `maxTok <= 0` (unknown window): `pMax = 100`, `pVal = 0` (empty track),
`data-tone="normal"`, `ctxText.textContent = "?"`, tooltip
`<curTok> / auto tokens`, `aria-label` `Context usage unknown (auto window);
<curTok> tokens used`. When `maxTok > 0`: unchanged `value`/`max` (`curTok`
clamped to `0..maxTok`), `percent + "%"` text, `data-tone` thresholds (`> 90`
critical, `> 70` warn, else `normal`), and token `title`/`aria-label`. Guard
null `ctxProg`/`ctxText`. Update `docs/WEBUI.md` and cross-reference from the
single-line model summary archive. Add a real-browser render probe in
`assertUnknownWindowMeterInBrowser` checking `value === 0` and `"?"` under
`context_max_tokens = 0`, capturing a screenshot, and restoring live state.

**Tests.** New `TestContextMeterDoesNotFakeFullBarWhenWindowMaxUnknown` in
`internal/webui/chat_client_context_meter_test.go`: batches known
(`5000/10000` → `50%`, `value=5000`, `max=10000`) → unknown
(`8000/0` → `value=0`, `"?"`, `data-tone="normal"`, tooltip
`8000 / auto tokens`, `aria-label` containing `unknown` and `8000` and not
`0 percent`) → known (`8000/10000` → `80%`, `value=8000`, `warn`). Verified
RED before the fix (`unknown max must show empty bar (value=0), got 100`) and
GREEN after. Real-browser check added in `e2e/chatplane/webui_model_summary_line_test.go`
(`assertUnknownWindowMeterInBrowser`, called from
`assertModelSummarySingleLineLayout` inside
`TestWebUIModelSelectListsConfiguredModelsAndSwitches`).

**Validation.**
- `go test -count=1 -timeout 60s ./internal/webui -run TestContextMeterDoesNotFakeFullBarWhenWindowMaxUnknown -v`
  → RED before fix (`modal assertion failed: unknown max must show empty bar
  (value=0), got 100`, exit 1); `PASS` after fix (0.06s).
- `go test -count=1 -timeout 180s ./internal/webui` → `ok
  github.com/pijalu/goa/internal/webui 8.370s` (before e2e helper addition) and
  `ok ... 8.328s` (final code).
- `go vet ./...`, `GOOS=linux GOARCH=amd64 go vet ./...`,
  `GOOS=windows GOARCH=amd64 go vet ./...` → each exit 0 (run separately).
- `go vet -tags e2e ./e2e/chatplane` → exit 0.
- `staticcheck ./...` → exit 0, 0 warnings.
- `gocognit -over 15 .` → 0 warnings. `gocyclo -over 12 .` → only the seven
  pre-existing baseline entries (none added or modified).
- `gofmt -l` on new/changed Go files → empty.
- Real headless Chromium (`W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1`, fresh root):
  `W5_CHATPLANE_ROOT=/tmp/goa-e2e-g1 go test -tags e2e -count=1 -timeout 280s ./e2e/chatplane -run 'TestWebUIModelSelectListsConfiguredModelsAndSwitches|TestWebUIFix6CSPAndConsoleCleanAcrossNewControls' -v`
  (bash timeout 295s) → PASS: `TestWebUIFix6CSPAndConsoleCleanAcrossNewControls`
  (14.44s), `TestWebUIModelSelectListsConfiguredModelsAndSwitches` (5.84s, which
  also passed `assertUnknownWindowMeterInBrowser` and restoration checks),
  `ok github.com/pijalu/goa/e2e/chatplane 26.793s`; cleanup report
  `browser_cleanup_ok=true`, `mock_stopped_ok=true port_free=true`,
  `final_ps_leaked_processes=0`. Independent `ps` check confirmed zero
  leftover `goa server` or `agent-browser` processes.
- Screenshot PNGs persisted and inspected with `read include_image: true`:
  - `/tmp/goa-e2e-g1/chatplane/screenshots/context-meter-unknown-window.png`
    (70024 bytes): unknown window shows an empty grey 64×6 track and `?` inline
    on the single-line status row (no full blue bar, no `0%` label).
  - `/tmp/goa-e2e-g1/chatplane/screenshots/model-summary-single-line-dark.png`
    (69074 bytes) and `model-summary-single-line-light.png` (70210 bytes):
    restored live known-window meter shows 14% blue fill and `14%` text plus
    `14%/20K` in usage figures on one single-line status row.

**Resolution.** Extracted `updateContextMeter(status)` from `renderTopbar` in
`internal/webui/assets/chat-ui.js` and separated unknown-window handling
(`maxTok <= 0` → empty `value=0` bar, `"?"` text, `normal` tone, explicit
unknown-window tooltip and `aria-label`) from known-window handling (real
percentage and TUI warn/critical tones). Updated `docs/WEBUI.md` to document
the unknown-window `"?"` behavior and pointed the model-summary archive's
cross-reference at this archive file.

Tests:
- `internal/webui/chat_client_context_meter_test.go`
  (`TestContextMeterDoesNotFakeFullBarWhenWindowMaxUnknown` — new).
- `e2e/chatplane/webui_model_summary_line_test.go`
  (`assertUnknownWindowMeterInBrowser` — new, called from
  `assertModelSummarySingleLineLayout`).
