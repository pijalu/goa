# Archive — Orchestration footer layout and per-provider quota (B10)

- Date: 2026-12-23
- Branch: `feat/orchestration-overhaul` (single branch; base commit for B10: `78f4383c`)
- Status: tested, archived, closed (`bugs.md` section B10 removed).
- `bugs.md` rules followed: detailed plan, issues found during testing fixed and recorded here, filmstrip/screen validation on real terminal frames (`AgentFrame.Visible`), quality gates run individually in separate shell invocations (never chained with `;` or `&&`).

---

## 1. Original B10 specification (from `bugs.md`)

- **Observed**: during orchestration footer shows only
  `Orchestrator: ↑118.2K ↓3.9K CH:73.9%▸73.9% TC:34 11.4%/1.0M - (kimi-code) ⣷ k3-1-pro • xhigh`
  and `Executor: - (opencode-go) deepseek-v4-1-flash • xhigh` — top location/branch line disappears, rows do not use full available width, spinner sits next to model instead of profile (`Orchestrator`/`Executor`), and no per-provider quota info is shown.
- **Expected**:
  - Line 1 keeps top location/branch (`f.formatWorkdirAdaptive(width)`) and mode badge aligned right (same as idle line 1), at full `width`.
  - Each orchestration role row spans full `width`:
    - left = work spinner immediately left of role label when working/busy (e.g. `⣷ Orchestrator …`, aligned blank marker/space for non-busy roles) followed by compact stats (`↑… ↓… …`);
    - right = `(provider) model • level` right-aligned plus per-provider quota segment for that row's provider (e.g. `(kimi-code) k3-1-pro • xhigh [42%|18%]`).
  - No stray `" - "` separator; lines never exceed `width` and pad/fill to `width` columns via `renderTwoCol`.
  - Quota for non-active providers comes from provider-quota plugin per-provider status renderer (its `_cache` already holds quota for all configured fetchers); if provider has no quota or plugin is busy (non-blocking `tryEnterFrame` returns `ok=false`), use last-good cached text for that provider or omit quota gracefully (never block command loop on goja VM).
  - Orchestration rows survive unrelated `SetData` partial updates (no flicker/wipe) and clear explicitly when run ends.
- **Root cause**:
  1. `Footer.Render` returned `renderOrchStatsLines` early when `OrchestrationStats != ""`, dropping line 1.
  2. `formatOrchAgentLine` built a single left string via `FormatFooterLine` which embeds `" - "` and puts the spinner next to the model.
  3. `OrchestrationStats` was a plain string with no structured left/right parts.
  4. Quota plugin bridge only supported active-provider `statusRender()` and fixed segments.

### Plan (from `bugs.md`, updated as issues were found — see §3)

1. `tui/footer_data.go` + `tui/footer.go`: structured `OrchestrationRow{Label, Stats, Provider, Model, Thinking, Quota string; Busy, Active bool}` and `FooterData.OrchestrationRows`, written **only** via `SetOrchestrationRows(rows []OrchestrationRow)` (mirroring `SetAgentStats` sole-writer convention), preserved across `SetData` (`preserveFooterOrchestrationRows`), cleared via `SetOrchestrationRows(nil)` (or empty slice). `OrchestrationActive() bool` reports `len(OrchestrationRows) > 0 || OrchestrationStats != ""`. Legacy `OrchestrationStats` rendering retained **only** when `OrchestrationRows` is empty so its existing tests stay green.
2. `tui/footer_render.go` `Footer.Render`:
   - `len(OrchestrationRows) > 0` → `renderOrchestrationRows` renders `line1 = styler(renderTwoCol(formatWorkdirAdaptive(width), modeBadgeText(fg), width, styler))` plus one `renderTwoCol` row per role.
   - Left = `busySpinnerPrefix()` when `Busy` else `strings.Repeat(" ", orchRolePrefixWidth())`, plus `Label` and optional `" " + Stats` (no `" - "`).
   - Right = `(provider) model` (green `#3fb950` when `Active` via `modelColor`, faint when idle) + `orchThinkingSuffix(level)` (` • level`, omitted for `""`/`"off"`) + optional `" " + Quota`. No spinner near model.
   - Width ladder per row (`renderOrchRoleRowLine`): if left with stats + right + 1 > `width`, drop left stats first so right `(provider) model • level quota` stays un-ellipsized; extreme narrow widths still ellipsize via `renderTwoCol` and `ansi.Width(line) == width` always holds.
3. `internal/app/orch_tabs.go`:
   - `updateOrchFooterStats` aggregates per-role rows via `aggregateByRole(v.Rows())` (last 5 roles max), maps each through `(*App).buildOrchFooterRow` (`Label = roleLabel(r) + ":"`, `Stats = formatFooterStats(orchSessionStats(r))`, `Provider`, `Model`, `Thinking`, `Quota = a.orchQuotaForProvider(r.Provider)`, `Busy`/`Active` = `Status == "running"`), calls `SetOrchestrationRows(out)` and clears legacy `OrchestrationStats` via `SetData`. Clears rows (`SetOrchestrationRows(nil)`) when view/footer inactive.
   - Replaced `formatOrchAgentLine` (dead code after switch to `OrchestrationRow`); `orchSessionStats` maps counters to `sessionStats` cleanly.
4. Plugins bridge (`plugins/ui_bridge.go`, `plugins/bridge_extended_surface.go`):
   - `UIBridge.RegisterProviderStatus(kind string, r func(string) (string, bool))` (ignores nil) and `UIBridge.RenderProviderStatus(kind, providerID string) (string, bool)` under `sync.RWMutex`, invoking renderer **outside** `b.mu` with `defer recover()` so panics return `("", false)`.
   - JS `goa.ui.registerProviderStatus(kind, fn)` in `setupUI` validates non-empty kind + function and wraps `fn` with non-blocking `b.tryEnterFrame()`, `defer leave()`, `defer recover()`, `fn(goja.Undefined(), b.vm.ToValue(providerID))`, and `b.segmentText(res)`:
     - busy frame / JS throw / panic → `("", false)` (skip; keep last-good);
     - successful call (including `return ""` or `{text:"", ...}`) → `(segmentText(res), true)` (authoritative, may be `""` for `no_api_key` or unsupported non-local provider).
5. `plugins/bundled/provider-quota/plugin.js`:
   - `fetcherIdForProvider(providerId)` + `fetcherIdForNormIdentity` map explicit config IDs deterministically (normalization, `fetcherAliases`, direct config key/`id` lookup resolved through `p.provider`), skipping `_fallbackId`.
   - `isLocalProviderFor(providerId)` checks `provider` type (`local`, `lm-studio`, `lmstudio`, `ollama`) or localhost/`127.0.0.1` endpoint for the target provider; `isLocalProvider()` delegates to `isLocalProviderFor("")`.
   - `statusRenderForProvider(providerId)`: for explicit non-empty `providerId` uses `fetcherIdForProvider` → `[∞]` (`{color:"ok"}`) if genuinely local and no fetcher, `""` if non-local and no fetcher, `[…]` pending on cold cache, else `statusEntryRender(entry, isLocalProviderFor(providerId))` (`colorizedSegment` sorts windows by `periodMs`, omits 0%, max 3 windows).
   - `statusRender()` delegates to `statusRenderForProvider("")` — active-provider compact segment behavior unchanged.
   - Init registers `goa.ui.registerProviderStatus("quota", function(providerId) { return statusRenderForProvider(providerId); })` guarded by `typeof goa.ui.registerProviderStatus === "function"`.
6. App quota cache (`internal/app/orch_quota.go`, `internal/app/subsystems.go`, `internal/app/app.go`):
   - `orchQuotaStatusCache` (mutex-protected `map[string]string`): `forProvider(pid, ui)` returns `""` for trimmed empty pid or nil `ui`; calls `ui.RenderProviderStatus("quota", pid)`; on `ok=true` stores `text` (including `""`) and returns it; on `ok=false` returns last-good cached text.
   - `(*App).orchQuotaForProvider(pid)` resolves `subs.getPluginRT()` and `rt.ui` safely (nil `subs`/runtime/`ui` → `""`).
   - `pushPluginSegments` (runs on command loop on plugin segment pushes and refresh drains) calls `updateOrchFooterStats()` whenever `footer.OrchestrationActive()` or `subs.agentView.Active()` so per-provider quota rows refresh on plugin ticks even without model events.

---

## 2. Files changed

Production:
- `tui/footer_data.go`: `OrchestrationRow` type, `FooterData.OrchestrationRows`, `preserveFooterOrchestrationRows`.
- `tui/footer.go`: `SetOrchestrationRows`, `OrchestrationActive`.
- `tui/footer_render.go`: structured `Render` branch, `renderOrchestrationRows`, `renderOrchRoleRowLine`, `orchRowLeft`, `orchRolePrefixWidth`, `orchRowRight`, `orchRowModelText`, `orchProviderPrefix`, `orchModelName`, `orchThinkingSuffix` (shared with `appendThinkingLevel`), `busySpinnerPrefix` (shared with `FormatModelPart`).
- `plugins/ui_bridge.go`: `providerStatus` map, `RegisterProviderStatus`, `RenderProviderStatus`.
- `plugins/bridge_extended_surface.go`: `setupProviderStatus`, `buildProviderStatusRender`, wired into `setupUI`.
- `plugins/bundled/provider-quota/plugin.js`: `fetcherIdForProvider`, `fetcherIdForNormIdentity`, `isLocalProviderFor`, `statusRenderForProvider`, `statusEntryRender`, init registration of `"quota"` provider status.
- `internal/app/subsystems.go`: `orchQuota orchQuotaStatusCache` field.
- `internal/app/orch_quota.go` (new): `orchQuotaStatusCache.forProvider`, `(*App).orchQuotaForProvider`.
- `internal/app/orch_tabs.go`: `updateOrchFooterStats` structured rows, `buildOrchFooterRow`, `orchSessionStats` (replaces `formatOrchAgentLine`).
- `internal/app/app.go`: `pushPluginSegments` refreshes orchestration rows when active.

Tests:
- `tui/footer_orchestration_rows_test.go` (new)
- `plugins/ui_bridge_provider_status_test.go` (new)
- `plugins/quota_provider_status_test.go` (new)
- `internal/app/orch_quota_test.go` (new)
- `internal/app/orch_footer_filmstrip_test.go` (new)
- `internal/app/orch_tabs_test.go` (updated from `formatOrchAgentLine` string tests to `buildOrchFooterRow` + `Footer.Render` structured assertions)

---

## 3. Issues found during implementation and testing (fixed; plan updated)

1. **`fetcherIdForProvider` non-deterministic with multiple config aliases sharing one fetcher**
   - Found while designing deterministic alias tests before running them: initial JS matched config aliases by calling `providerConfigFor(fid)` in a loop and comparing `cfg.id`. `providerConfigFor` iterates `goa.config().providers` and returns the **first** matching entry — with Go map iteration order behind `pluginProvidersMap` (`internal/app/plugins.go:390` keys by `p.ID`), two config entries mapping to `kimi` (e.g. `kimi-code`, `my-kimi` with `provider: kimi`) made `fetcherIdForProvider("my-kimi")` randomly return `"kimi"` or `""`.
   - Fix: `fetcherIdForProvider` now matches the requested ID directly against fetcher ids/aliases first (`fetcherIdForNormIdentity`), then finds the config entry by exact normalized key or `p.id` and resolves `p.provider || p.id || key` via `fetcherIdForNormIdentity`. Never depends on first-match map iteration.
   - Regression test: `TestQuotaProviderStatus_FetcherIdForProviderDeterministic` configures **three** entries for `kimi` (`kimi-code`, `my-kimi`, `other-kimi`) and asserts all three resolve to `"kimi"` across 20 repeated calls each.

2. **Left token stats squeezed per-provider quota into `…` at width 60**
   - Found by `go test -race ./tui -run TestFooter_Orchestration` at width 60: `renderTwoCol` ellipsizes the RIGHT column when `leftW+rightW+1 > width`. With left `⟳ Orchestrator: ↑118.2K ↓3.9K` (29 cells) + right `(kimi-code) k3-1-pro • xhigh [42%|18%]` (39 cells), right was cut to `"(kimi-code) k3-1-pro • xhigh …"` — dropping quota, the data the user explicitly asked for.
   - Fix: `renderOrchRoleRowLine` drops left `Stats` before calling `renderTwoCol` whenever left+right+1 exceeds width (mirrors the footer's priority-ladder principle: secondary per-role token totals drop before model/level/quota). At width 60 the full right-side model, level, and quota now render intact without ellipsis.
   - Regression test: `TestFooter_OrchestrationRowsLayoutAtFullWidth` asserts stats shown at widths 80/120/153/200, stats dropped (and right side complete without `…`) at width 60, exact `ansi.Width == width` on every line at all widths.

3. **Non-busy label indent and byte-index alignment check**
   - Found by the same run: `orchRowLeft` used hardcoded `"  "` for non-busy rows while busy prefix is `glyph + " "`, and test used `strings.Index` (UTF-8 byte index: `⟳` is 3 bytes, 1 screen column), reporting misalignment.
   - Fix: production `orchRolePrefixWidth()` computes `max(1, ansi.Width(glyph)) + 1` so non-busy blank indent always equals busy spinner prefix width for any spinner glyph definition. Tests assert screen **display columns** via `ansi.Width(s[:idx])` (`visualColOf` / `assertLabelsColumnAligned`).

4. **`pushPluginSegments` initial refresh skipped when rows not yet written**
   - Found by `TestPushPluginSegments_RefreshesOrchestrationRowQuota` (`initial push quota rows = []`): `pushPluginSegments` only called `updateOrchFooterStats()` when `footer.OrchestrationActive()` was already true — on an initial segment push with an active `agentView` whose rows had not been pushed to the footer yet, no rows were created.
   - Fix: condition broadened to `a.subs.footer.OrchestrationActive() || (a.subs.agentView != nil && a.subs.agentView.Active())`. Non-orchestration tests (`agentView == nil`, footer inactive) still never touch orchestration state.

5. **`go vet` printf `%]` unknown verb in test failure messages; `gocyclo` 19 on one new test helper**
   - Several new `Fatalf`/`Errorf` strings embedded literal `"[15%]"` / `"[10%]"` in the format string → `vet` flagged `format %] has unknown verb ]`. Fixed by passing expected strings via `%q` arguments.
   - `assertActiveOrchFooterRows` in `internal/app/orch_quota_test.go` measured cyclo 19 (>12). Split into `assertActiveOrchFooterRows` (4), `assertOrchFooterRowStructs` (6), `assertOrchFooterRenderedLines` (4), `assertOrchRenderedRoleSuffixes` (4) — all ≤6 cyclo now.
   - Re-ran `gocyclo -over 12 .` and `gocognit -over 15 .`: **zero** new B10 functions appear in either report.

6. **Label suffix colon vs typed-string suffix**
   - `Label` carries a trailing colon (`"Orchestrator:"`, `"Executor:"`) so role labels read naturally next to stats, while suffix checks match `"(provider) model • level [quota]"` at end of line (`strings.TrimRight(s, " ")`). `orchestrator_e2e_filmstrip_test.go` label expectations (`row.Label+":"`) remain compatible.

---

## 4. Test matrix

| Package | Test(s) | Coverage / assertions |
|---|---|---|
| `tui` | `TestFooter_OrchestrationRowsLayoutAtFullWidth` (widths 60, 80, 120, 153, 200) | `ansi.Width(line) == width` on all 3 lines; line 1 `/srv/work`, `feat/orchestration`, `YOLO`, no main `Stats` leak; spinner immediately before `Orchestrator:` and never next to model; idle row no spinner, aligned screen column (`ansi.Width`); right flush-right `(provider) model • level [quota]`; width 60 drops stats before touching right; zero `" - "`. |
| `tui` | `TestFooter_OrchestrationRowsPreservationAndClear` | Survives partial `SetData` (`Stats`, `Mode`, `OrchestrationStats: ""`) and mode badge updates to `PLAN` on line 1; defensive slice copy against caller mutation; `SetOrchestrationRows(nil)` and `SetOrchestrationRows([]OrchestrationRow{})` clear rows and restore 2 chrome lines; `OrchestrationActive()` transitions. |
| `tui` | `TestFooter_OrchestrationRowsNarrowWidths` (1, 20, 40, 60), `TestFooter_OrchestrationRowsPartCleanup` | Never panics or overflows width on extreme narrow lines; omits `Thinking: "off"`, no dangling `•` or `" - "` on model-less rows, no duplicate `(provider)` when model already contains `(provider)` or `provider/`. |
| `tui` (existing) | `footer_orchestration_test.go`, `TestFooterModeLineOrchestrationStillReplacesChrome`, `footer_bottom_line_test.go` legacy tests | Legacy `OrchestrationStats` path intentionally unchanged and green. |
| `plugins` | `TestUIBridge_ProviderStatusRegistryContract`, `...RunsOutsideLockAndRecoversPanic`, `...ConcurrentAccess` | Unregistered kind `("", false)`; nil ignored; register/replace isolation per kind; re-entrant renderer calling `b.Segments()` and `b.RegisterProviderStatus(...)` completes within 2s timeout (proves callback runs outside `b.mu`); panic recovered to `("", false)`; concurrent register/render under `-race`. |
| `plugins` | `TestJSBridge_RegisterProviderStatusResultsAndErrors`, `TestJSBridge_ProviderStatusSkipsNonBlockingWhileVMFrameBusy` | `goa.ui.registerProviderStatus` return string; invalid args return `"error: ..."` and do not register; string pass-through; `{text, color}` mapped through `SegmentColor` to hex ANSI; `""` return → `("", true)` authoritative empty; JS throw → `("", false)`; held VM frame (`tryEnterFrame`) → non-blocking `("", false)` within 2s and renders again after release. |
| `plugins` | `TestQuotaProviderStatus_ExplicitProviderRendering`, `TestQuotaProviderStatus_FetcherIdForProviderDeterministic` | Real `provider-quota` plugin via `quotaTestEnv` offline; seeded `_cache` unsorted windows sort to `[42%|18%]` for `kimi-code` and aliases; `opencode-go` → `[15%]`; `local-llama` → `[∞]`; non-local fetcher-less `custom-nq` → `""`; switching `activeProvider` leaves explicit `kimi-code` unchanged while active segment tracks new active provider; deterministic `fetcherIdForProvider` across 3 config aliases × 20 iterations. |
| `internal/app` | `TestOrchQuotaStatusCache_LastGoodSemantics`, `...ConcurrentAccess`, `TestAppOrchQuotaForProvider_PluginRuntimeLookup` | Cold cache `""`; `ok=true` stores; `ok=false` keeps last-good ignoring payload; `("", true)` authoritative clear overwrites; empty pid / nil ui / nil `subs` / nil runtime return `""`; concurrent cache access under `-race`. |
| `internal/app` | `TestUpdateOrchFooterStats_StructuredRowsAndClear`, `TestPushPluginSegments_RefreshesOrchestrationRowQuota`, `TestBuildOrchFooterRow_*` | Real `MultiAgentView` + `AgentViewEvent` builds structured rows (`Label` `Orchestrator:`/`Executor:`, quotas, `Busy`/`Active`, legacy `OrchestrationStats == ""`); green active color / faint idle / `off` omitted; inactive view restores 2 chrome lines; `pushPluginSegments` updates quota `[10%]` → `[20%]` and preserves `PluginSegments`. |
| `internal/app` | `TestOrchQuotaForProvider_RealBundledPlugin` | End-to-end `App` → `getPluginRT().ui` → non-blocking goja frame → real bundled `provider-quota` plugin loaded by production `loadEnabledPlugins`: `local-llama` renders `[∞]`, keyless `anthropic` (`no_api_key`) renders `""`, empty pid `""`. |
| `internal/app` | `TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner` (widths 80, 153) | Real terminal engine filmstrip over 3 stages (active rows → quota refresh + `SetData` mode change → run end clear) asserting `AgentFrame.Visible` top-to-bottom screen lines and full `width` line lengths. |

---

## 5. Filmstrip validation (real terminal frames)

Test: `TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner` in `internal/app/orch_footer_filmstrip_test.go`, run via:

```
go test -count=1 -race -timeout 90s -v ./internal/app -run 'TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner'
```

Result: **PASS** at both `width=80` and `width=153` (`ok github.com/pijalu/goa/tui 16.521s`, `ok github.com/pijalu/goa/internal/app 59.823s` in full package runs).

Note on `Filmstrip.Render()`: `tui/filmstrip.go` `diffFrames` sorts `Diff.AddedLines` alphabetically (`sortStableLines`), so lines inside a `=== step ===` block appear in lexical order (`Executor:` before `⟳ Orchestrator:`). Assertions and logged screen excerpts below use `AgentFrame.Visible` (actual top-to-bottom terminal screen rows), where order and alignment are exact.

### Width 80 (`AgentFrame.Visible` bottom footer rows, top-to-bottom)

Stage 1 (`orch-rows-active`):
```
/srv/goa (⎇ feat/orchestration)                                    coding │ YOLO
⟳ Orchestrator: ↑118.2K ↓3.9K             (kimi-code) k3-1-pro • xhigh [42%|18%]
  Executor: ↑5.0K ↓1.2K          (opencode-go) deepseek-v4-1-flash • xhigh [15%]
```
Stage 2 (`orch-rows-quota-refresh`, after `SetData({Mode:"plan"})` + `pushPluginSegments`):
```
/srv/goa (⎇ feat/orchestration)                                    coding │ PLAN
⟳ Orchestrator: ↑118.2K ↓3.9K             (kimi-code) k3-1-pro • xhigh [55%|20%]
  Executor: ↑5.0K ↓1.2K          (opencode-go) deepseek-v4-1-flash • xhigh [25%]
```
Stage 3 (`orch-rows-cleared`, fresh inactive view + `updateOrchFooterStats`; bottom chrome above footer separator):
```
────────────────────────────────────────────────────────────────────────────────
/srv/goa (⎇ feat/orchestration)                                    coding │ PLAN
                                                                        no-model
```
(Stage 3 `Render(80)` returns 2 footer lines; the separator line above them is the input editor's bottom border on screen.)

### Width 153 (`AgentFrame.Visible` bottom footer rows, top-to-bottom)

Stage 1:
```
/srv/goa (⎇ feat/orchestration)                                                                                                             coding │ YOLO
⟳ Orchestrator: ↑118.2K ↓3.9K                                                                                      (kimi-code) k3-1-pro • xhigh [42%|18%]
  Executor: ↑5.0K ↓1.2K                                                                                   (opencode-go) deepseek-v4-1-flash • xhigh [15%]
```
Stage 2:
```
/srv/goa (⎇ feat/orchestration)                                                                                                             coding │ PLAN
⟳ Orchestrator: ↑118.2K ↓3.9K                                                                                      (kimi-code) k3-1-pro • xhigh [55%|20%]
  Executor: ↑5.0K ↓1.2K                                                                                   (opencode-go) deepseek-v4-1-flash • xhigh [25%]
```
Stage 3 (`Render(153)` returns 2 footer lines):
```
/srv/goa (⎇ feat/orchestration)                                                                                                             coding │ PLAN
                                                                                                                                                         no-model
```
(`no-model` right-aligns at column 153; `footer.Render` line width verified `ansi.Width == 153` on every line and `80` at width 80.)

---

## 6. Quality gates (each run in its own separate `bash` call, never chained)

| Gate | Exact command | Result |
|---|---|---|
| Vet | `go vet ./...` | PASS — exit 0, no output |
| Staticcheck | `staticcheck ./...` (`/opt/homebrew/bin/staticcheck`) | PASS — exit 0, no output |
| Cognitive complexity | `gocognit -over 15 .` | Non-zero exit solely for pre-existing functions listed in §6.2; **ZERO** B10 new or modified functions listed |
| Cyclomatic complexity | `gocyclo -over 12 .` | Non-zero exit solely for pre-existing functions listed in §6.2; **ZERO** B10 new or modified functions listed |
| Plan validation tests | `go test -count=1 -race -timeout 120s ./tui ./plugins ./internal/app` | PASS — `tui` ok (17.049s), `plugins` ok (22.094s), `internal/app` ok (62.146s) |
| Race + coverage suites | `go test -count=1 -race -cover -timeout 120s ./tui ./plugins ./internal/app` | PASS — `tui` ok (16.521s, 79.8%), `plugins` ok (19.592s, 79.8%), `internal/app` ok (59.823s, 69.1%) |
| Adjacent TUI package | `go test -count=1 -race -cover -timeout 240s ./tui/orchestrator` | PASS — `ok` (2.196s, 88.7%) |

### 6.1 Complexity scores of new B10 functions (measured with `gocognit` / `gocyclo` without `-over`)

Budgets: `tui` ≤18 cognitive / ≤12 cyclo; `plugins`, `internal/app` ≤15 cognitive / ≤12 cyclo.

- All **new B10 production functions** are between **1–5 cognitive** and **2–6 cyclo**:
  - `renderOrchRoleRowLine` (1/2), `orchRowLeft` (3/4), `orchRolePrefixWidth` (2/3), `orchRowRight` (4/5), `orchRowModelText` (1/3), `orchProviderPrefix` (4/5), `orchModelName` (1/2), `orchThinkingSuffix` (2/3), `renderOrchestrationRows` (1/2), `busySpinnerPrefix` (1/2);
  - `preserveFooterOrchestrationRows` (1/2), `SetOrchestrationRows` (1/2), `OrchestrationActive` (1/2);
  - `RegisterProviderStatus` (2/3), `RenderProviderStatus` (1/2), `setupProviderStatus` (3/3), `buildProviderStatusRender` (4/3);
  - `orchQuotaStatusCache.forProvider` (5/5), `App.orchQuotaForProvider` (3/4), `updateOrchFooterStats` (5/6), `buildOrchFooterRow` (1/1), `orchSessionStats` (1/1).
- Highest **new B10 test helper/test** cognitive score: `8` (`TestQuotaProviderStatus_FetcherIdForProviderDeterministic`).
- Highest **new B10 test helper/test** cyclo score: `9` (`TestFooter_OrchestrationRowsPartCleanup`, `assertOrchBusyRoleLine` — both `tui` package).
- `pushPluginSegments` and `Footer.Render` modified only by simple guarded `if` additions (`Render` cognitive 5 / cyclo 6; `pushPluginSegments` below threshold).

### 6.2 Pre-existing `gocognit -over 15 .` and `gocyclo -over 12 .` findings (untouched by B10)

Unrelated **production** functions exceeding budgets (identical scores before and after B10; also recorded in B7 archive `orchestration-direct-flow-entry-role.2026-12-23.md` §6.1):
- `internal/app/doctor_cli.go:39` `runDoctorConsole` — cognitive **22**, cyclo **15** (budget 15/12; not touched by B10).
- `core/orchestrator/runtime_loop.go:17` `(*Runtime).runOrchestratorLoop` — cognitive **18**, cyclo ≤12 (budget 15/12; not touched by B10).
- `internal/app/events_control.go:173` `(*App).handleChatEvent` — cognitive ≤15, cyclo **13** (budget 12; not touched by B10).
- `config/config_validate.go:670` `validateRoles` — cognitive **17**, cyclo ≤12 — within **config** budget 20/12 (listed only by `-over 15` global flag).

Pre-existing **test** functions over 15 cognitive / 12 cyclo (scores match B7 baseline archive; none introduced or worsened by B10):
- Cognitive: `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` (62), `TestTemplateCRUDPersistsYAMLAndHonorsHigherLayerOverrides` (53), `TestOrchestrateTemplateCompletions` (53), `TestSaveOrchestratorTemplateDraftSingleWriteAndValidation` (48), `TestOrchestrateCommandInteractiveTemplatePicker` (48 cog / 29 cyclo), `TestHubWorkflow_DelegateReviewReworkSynthesize` (41 cog / 32 cyclo), `TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves` (39), `TestResolveOrchestrateDefaultAndSelectionRules` (39), `TestOrchestrateCommandNewRunsWithTemplatesViaRun` (38), `assertOverlayFrameBox` (37 cog / 34 cyclo), `TestResolveOrchestrateLegacyAndActiveModelCompatibility` (33), `TestWirePrompt_OrchestratorAndRolePrompts` (32 cog / 25 cyclo), `TestReplaySnapshot_MalformedSnapshotDataFailsExplicitly` (30 cog / 15 cyclo), `TestB1_OrchestrateTemplateCompletionFilmstrip` (28 cog / 14 cyclo — pre-existing B1 TUI test), `TestBrowser_ExactBoxGeometryWidthsAndStates` (28), `TestOrchestratorBrowserOverlayFilmstrip` (28), `TestLoadConfigDiagnosticConsoleRouting` (28 cog / 13 cyclo), `assertBrowserBoxGeometry` (27 cog / 20 cyclo), `TestConfigMenu_EditTemplateIsolationCancelSaveAndImmutableID` (27 cog / 30 cyclo), `TestOrchestratePickerPlusNewTemplateFullFlowPreselectsAndWaitsForRun` (27 cog / 30 cyclo), `TestRouterParseSpaceBeforeColonHead` (26), `TestRuntime_PersistsResolvedSnapshotBeforeAgentsExecute` (26 cog / 17 cyclo), `TestOrchestratePickerNewTemplateCancelPathsCreateNeitherTemplateNorRun` (25 cog / 13 cyclo), `TestOrchestratePickerWithEmptyCatalogEndToEnd` (24 cog / 16 cyclo), `TestOrchestratorAdapter_RestoredSnapshotBindingsReachPoolAndHandles` (24 cog / 26 cyclo), `TestOrchestratePickerDeleteSentinelsScripted` (22 cog / 23 cyclo), `TestOrchestrate_NewRunPersistsTemplateProvenanceAndResolvedConfig` (20 cog / 23 cyclo), `TestOrchestrate_ResumeMalformedSnapshotFailsBothPathsWithoutBuilding` (20), `TestSharedTemplateWizardUsedByConfigAndOrchestrate` (18 cog / 20 cyclo), `TestConfigMenu_CreateTemplateViaSharedEditorDraftThenSave` (18 cog / 24 cyclo), plus 16–17 cognitive tests listed in B7 archive §6.2.
- Cyclo-only pre-existing tests (cognitive ≤15): `TestAgentStreamStampsSessionIDFallback` (15), `TestReplaySnapshot_OldLogsFallBackSafely` (15), `assertResumedMatchesOriginal` (14), `TestRuntime_ResumeRestoresSnapshotOntoPrebuiltRuntime` (14), `TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle` (13).

B10 deliberately did not refactor these unrelated pre-existing tests (`fix` scope discipline).

---

## 7. Repository hygiene

- Single branch `feat/orchestration-overhaul`.
- `internal/agentic/provider/models/api.json` untouched and clean.
- `~/.goa/config.yaml` and `.goa/backups/` untouched.
- No background servers, browser instances, or orphan processes started (only in-process TUI test engines stopped via `t.Cleanup`).
