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
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## B10 — Orchestrator footer layout ignores width, lacks branch/quota, spinner placement wrong
- Observed: during orchestration footer shows only `Orchestrator: ↑118.2K ↓3.9K CH:73.9%▸73.9% TC:34 11.4%/1.0M - (kimi-code) ⣷ k3-1-pro • xhigh` and `Executor: - (opencode-go) deepseek-v4-1-flash • xhigh` — top location/branch line disappears, rows don't use full available width, spinner sits next to model instead of profile (`Orchestrator`/`Executor`), no per-provider quota info.
- Expected:
  - Line 1 keeps top location/branch (`f.formatWorkdirAdaptive(width)`) and mode badge aligned right (same as idle line 1), at full `width`.
  - Each orchestration role row spans full `width`: left = work spinner immediately left of role label when working/busy (e.g. `⣷ Orchestrator …`, idle marker/space aligned for non-busy roles) followed by compact stats (`↑… ↓… …`); right = `(provider) model • level` right-aligned plus per-provider quota segment for that row's provider (e.g. `(kimi-code) k3-1-pro • xhigh [42%|18%]`). No stray `" - "` separator; lines never exceed `width` and pad/fill to `width` columns via `renderTwoCol`.
  - Quota for non-active providers comes from provider-quota plugin per-provider status renderer (its `_cache` already holds quota for all configured fetchers); if provider has no quota or plugin busy (non-blocking `tryEnterFrame` returns `ok=false`), use last-good cached text for that provider or omit quota gracefully (never block command loop on goja VM).
  - Orchestration rows survive unrelated `SetData` partial updates (no flicker/wipe) and clear explicitly when run ends.
- Root cause: `Footer.Render` returns `renderOrchStatsLines` early when `OrchestrationStats != ""` (dropping line 1); `formatOrchAgentLine` builds single left string via `FormatFooterLine` which embeds `" - "` and puts spinner next to model; `OrchestrationStats` is plain string with no structured left/right parts; quota bridge only supports active-provider `statusRender()`.
- Plan:
  1. `tui/footer_data.go` + `tui/footer.go`: add `OrchestrationRow` struct `{Label, Stats, Provider, Model, Thinking, Quota string; Busy, Active bool}` and `OrchestrationRows []OrchestrationRow` on `Footer` (or `FooterData` + dedicated `SetOrchestrationRows(rows []OrchestrationRow)` + `OrchestrationActive() bool` mirroring `SetAgentStats` pattern in `footer.go` — inspect `footer.go` first to follow exact convention). `SetData` never clears rows; `SetOrchestrationRows(nil)` clears. Keep legacy `OrchestrationStats` field working for existing tests (rendered only when `OrchestrationRows` empty and `OrchestrationStats != ""`).
  2. `tui/footer_render.go` `Footer.Render`: when orchestration rows active (non-empty rows or legacy `OrchestrationStats != ""`): render `line1 = renderTwoCol(workdir, modeBadge, width, styler)` first, then for each `OrchestrationRow` render `renderTwoCol(left, right, width, styler)` where `left = spinnerOrIndent(busy, active, styler) + Label + optional " " + Stats` and `right = "(provider) model • level"` + optional `" " + Quota` (join model parts omitting empty fields cleanly so `- (opencode-go)` artifact gone). Ensure `renderTwoCol` truncates left/right if combined exceeds `width` so `ansi.Width(line) == width` (check current `renderTwoCol` behavior and wrap with truncate/pad guarantee).
  3. `internal/app/orch_tabs.go` `updateOrchFooterStats`: build `[]tui.OrchestrationRow` from `aggregateByRole(rows)` (`Label = roleLabel(r)`, `Stats = formatFooterStats(stats)` — strip any leading/trailing separators or refactor stats formatting helper so no `" - "`, `Busy`, `Active`, `Provider`, `Model`, `Thinking`, `Quota = a.orchQuotaForProvider(r.Provider)`), call `SetOrchestrationRows` on footer (access footer instance via existing `a.tui` / footer accessor — inspect how `SetAgentStats` is called in `internal/app`), and set `FooterData{OrchestrationStats: ""}` via `SetData` so legacy path doesn't duplicate. When no active rows, call `SetOrchestrationRows(nil)`.
  4. Plugins bridge (`plugins/bridge.go` or `plugins/bridge_extended_surface.go`): add `UIBridge.RegisterProviderStatus(kind string, r func(providerID string) (string, bool))` and `RenderProviderStatus(kind, providerID string) (string, bool)` guarded by `sync.RWMutex` (lookup under RLock, invoke renderer OUTSIDE lock). In `setupUI`, register `goa.ui.registerProviderStatus(kind, fn)` building wrapper with `b.tryEnterFrame()`, `defer recover`, `fn(b.vm.ToValue(providerID))`, `b.segmentText(res)` — identical safety model to `buildSegmentRender`.
  5. `plugins/bundled/provider-quota/plugin.js`: refactor `fetcherIdForProvider(providerId)`, `isLocalProviderFor(providerId)`, `statusRenderForProvider(providerId)` (defaults to active provider when `providerId` empty) and make `statusRender()` call `statusRenderForProvider()` (existing segment behavior unchanged). At registration/init register `goa.ui.registerProviderStatus("quota", function(providerId) { return statusRenderForProvider(providerId); })` guarded by `typeof goa.ui.registerProviderStatus === "function"`.
  6. App quota cache (`internal/app`): small mutex-protected `map[string]string` (`orchQuotaCache`); `orchQuotaForProvider(pid)` returns `""` for empty pid, otherwise calls `ui.RenderProviderStatus("quota", pid)` on plugin RT `ui` bridge if plugin RT running: if `ok` store returned string (including `""` — authoritative empty e.g. `no_api_key`) and return it; if `!ok` return last cached string. Refresh rows on `pushPluginSegments` (which runs on command loop after plugin refresh ticks) by calling `updateOrchFooterStats()` if orchestration rows currently active so quota changes appear even without model events.
- Tests:
  - `tui/footer_orchestration_test.go` (+ new file): with `SetOrchestrationRows` rows and width `60`, `120`, `200`, assert line 1 contains workdir/branch string, every line has `ansi.Width(line) == width` (or `<= width` per existing footer convention — check existing tests and `Render` return: `Footer.Render` pads lines to width via styler/pad, verify), spinner `⣷` appears immediately before `Orchestrator` (or label) and NOT immediately before model when busy, right side contains `(kimi-code) k3-1-pro • xhigh` and quota text near right margin, rows preserved across `SetData(FooterData{...})` partial updates and cleared by `SetOrchestrationRows(nil)`.
  - `plugins` tests: `RegisterProviderStatus`/`RenderProviderStatus` returns renderer text and handles busy `tryEnterFrame` by returning `ok=false` without deadlock; provider-quota JS test (find existing harness e.g. `plugins/bundled_load_test.go` or quota test) asserts `statusRenderForProvider("opencode-go")` uses `opencode-go` cache/fetcher mapping and registered `quota` provider status renders per-provider strings.
  - `internal/app` tests: `orchQuotaForProvider` caches last-good on `ok=false` and updates on `ok=true`; `updateOrchFooterStats` builds rows with spinner/model/quota parts and clears on empty.
- Validation: `go test -count=1 -race -timeout 120s ./tui ./plugins ./internal/app`; filmstrip render at narrow and wide terminal widths to verify real ANSI output alignment.

## B11 — Documentation, quality gates, filmstrip validation, archival of closed items
- Observed: docs/help still describe old menu flow, `:template:` placeholder syntax in prose/completions, capital-sensitive roles, no `main` model/`entry_role`/built-in default/Esc/quota behavior; closed bug plans not yet archived.
- Expected:
  - `docs/ORCHESTRATOR.md`, `docs/CONFIGURATION.md`, `docs/COMMANDS.md`, `docs/USER-GUIDE.md`, `docs/WEBUI.md` (keep required heading/syntax strings), `docs/HOTKEYS.md` (Esc stops orchestration), and command long-help files (`orchestrate.long.md`, `config.long.md` — locate directory first) document new direct `/orchestrate` + `/orchestrator` flow, `/orchestrate:manage`, built-in `default` template, `entry_role`, `main` model sentinel, case-insensitive roles normalized to lowercase, role prompt precedence (inline `prompt` > prompt file > built-in role focus), coordinator read-only default tools + explicit `allowed_tools` override, workflow stages and `STATUS:` handoff contract, `+`/`-` picker management, browser keys, footer role rows with per-provider quota, ESC stop behavior.
  - All required and forbidden strings in `core/commands/orchestrate_docs_syntax_test.go` respected (read full file before editing docs; never remove required examples like `/orchestrate:template:build-review` from docs even though completions now emit clean `template:<id>` — parser still accepts them).
  - Quality gates run separately (no `;` or `&&` chaining): `go vet ./...`, `staticcheck ./...` (if installed; note if unavailable), `gocognit -over 15 .`, `gocyclo -over 12 .`, `go test -count=1 -race -cover -timeout ...` on all touched packages and `./...` (with timeout). Complexity budgets: TUI ≤18 cognitive / 12 cyclo, config ≤20 cognitive / 12 cyclo, other logic ≤15 cognitive / 12 cyclo; new/modified functions within budget, unrelated pre-existing warnings explicitly noted.
  - `internal/agentic/provider/models/api.json` either clean or committed per project convention (never left dirty).
  - Every closed B-item moved from `bugs.md` to `docs/archive/orchestration-<slug>.2026-12-23.md` (or combined dated archive files per milestone with full plan + validation results recorded). At end `bugs.md` contains only original guidelines (and empty `# To fix`), working tree clean, all commits on `feat/orchestration-overhaul` (single branch).
- Plan:
  1. Read `core/commands/orchestrate_docs_syntax_test.go` in full and list help markdown paths (`find . -name 'orchestrate.long.md' -o -name 'config.long.md'`).
  2. Update docs and long-help text keeping required strings and quoted examples parseable by doc syntax test.
  3. Run filmstrip/interactive terminal validations for: browser overlay borders, template completion `/orchestrate::template:`, bare `/orchestrate` direct picker flow, ESC stopping run with popup open, footer orchestration layout at 80/153 columns.
  4. Run each quality command in its own `bash` call without `;` or `&&`; fix regressions introduced by our changes; record unrelated pre-existing warnings by file/function in archive notes.
  5. Archive each closed B1–B10 section from `bugs.md` into `docs/archive/*.2026-12-23.md` with validation evidence, commit per fix, and make final commit with docs/archive/`bugs.md` cleanup so working tree is clean on `feat/orchestration-overhaul`.
- Tests: `go test -count=1 -race -timeout 60s ./core/commands -run 'TestOrchestrateDocs|TestDocs'` plus full package suites and `go build ./...`.
- Validation: all quality gates executed individually, full race test pass with timeouts, `git status` clean, `bugs.md` reduced to guidelines, all work on `feat/orchestration-overhaul` only.
