<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: Agent-driven tool toggles (`delegate_to`, `request_review`) fail after first live config snapshot publish

Closed 2026-12-25. Moved from `bugs.md`.

## Bug — Agent-driven tool toggles (`delegate_to`, `request_review`) fail after first live config snapshot publish

**Observed (real PTY TUI and headless WebUI e2e on branch `57db25b5`):** After boot and an unrelated `/config:set tools.enabled.agent true` (or any published config transaction), running `/config:set tools.enabled.delegate_to true` fails and rolls back with:
`⚡ set tools.enabled.delegate_to = true (live sync failed, rolled back): Tool delegate_to could not be instantiated at runtime. Restart Goa to apply the change.`
The same root cause affected `request_review` and the reverse (disable) direction, as well as `ConfigWatcher` external edits of `tools.enabled.delegate_to` / `request_review` (rolled back live reload) and `/config` Tools / `/tools` toggles (`ApplyToolToggle` saved flag and reported `ToolToggleRestartRequired` while the tool was unregistered and disabled).

**Expected:** `tools.enabled.delegate_to` and `tools.enabled.request_review` toggles via `/config:set`, `goa` tool `/config:set`, `ApplyToolToggle` (`/tools`, `/config → Tools`), `/config:reload`, and `ConfigWatcher` external edits succeed live per the documented `cfgOn || (sessionOn && !explicitOff)` truth table (`docs/TOOLS.md`, `docs/CONFIGURATION.md`) with no bogus restart-required rollback.

**Root cause:** `restoreAgentDrivenSessionState` (`internal/app/agent_driven_reconcile.go`) builds `agentDrivenToolReconciler` with `r.cfg = func() *config.Config { return cfg }` capturing the static boot `cfg` pointer. `installAgentDrivenReconciler` rebound `rec.registry` and `rec.refresh` to `subs` but never rebound `rec.cfg` (or `rec.sessionOn`). At boot `cfgStore` is empty so `liveConfig()` returns the same `cfg` pointer and in-place mutations masked the staleness in unit tests. Once any transaction published to `cfgStore` (`cfgStore.Store(pub)` — immutable snapshots), `rec.reconcileLocked` kept reading boot `cfg.Tools.Enabled.{DelegateTo,RequestReview}` instead of the published snapshot. `reconcileLocked` therefore computed stale `want`, registered/unregistered and set `IsEnabled` for the stale value, and `applyLiveAgentDrivenToggle` then saw registry/gate mismatch and returned `ToolToggleRestartRequired`.

### Fix plan (executed and validated)

1. **Fix (implemented in `internal/app/agent_driven_reconcile.go`):** in `installAgentDrivenReconciler`, under `rec.mu.Lock()`, bind `rec.cfg` to read `subs.liveConfig()` (falling back to `subs.cfg` if nil) and `rec.sessionOn` to read `subs.agentMgr != nil && subs.agentMgr.AgentDrivenEnabled()`, alongside the existing `rec.registry`/`rec.refresh` bindings. This also keeps rollback safe (`PublishLiveConfigFunc(origSnap)` runs before the rollback sync).
2. **Regression tests (failing-first RED before code change):** `internal/app/agent_driven_toggle_live_snapshot_test.go` using `InitSubsystems` and production `coreContextForCommand`:
   - `TestAgentDrivenStrictSetReadsPublishedLiveConfigSnapshot`: populates `cfgStore` via an unrelated `ApplyConfigSetStrict`, then asserts `ApplyConfigSetStrict` on/off round-trips for `delegate_to` and `request_review` succeed with zero error and update `liveConfig`, registry singleton membership, `IsEnabled` gate, and YAML.
   - `TestAgentDrivenExternalSnapshotApplyAndMenuToggleUseLiveConfig`: asserts `subs.applyLiveConfigSnapshot` (watcher/reload path) toggling `Tools.Enabled.DelegateTo` and `RequestReview` succeeds and reconciles live, and `commands.ApplyToolToggle` after `cfgStore` publish returns `ToolToggleApplied` with flag, registry, and gate in sync.
   - `TestAgentDrivenExplicitOffDuringSessionUsesLiveConfigFlag`: explicit-off override during session agent-driven state matches truth table row `cfgOn=false, sessionOn=true, explicitOff=true → false`.

   RED recorded on unmodified code (non-parallel runs, `/tmp/bug_agentdriven_red_transcript.txt`): all 3 tests failed reproducing the stale-boot-snapshot `ToolToggleRestartRequired` failure. GREEN after fix (`-race`).
3. **Validation results (all passed):**
   - `go test -count=1 -race` on `internal/app` (`-run AgentDriven`) and `./core/commands/...` — PASS.
   - Full quality gates on final tree: `go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .` (only pre-existing baseline warnings, none in changed files), `gocyclo -over 12 .` (baseline unchanged), `go test -count=1 -race -cover -timeout 1200s ./...` — PASS.
   - Real PTY TUI and headless Chromium WebUI e2e (`batch2` clean run `b2p4`): **PASS=240 FAIL=0 on both TUI and WebUI**. Covered `/config:set tools.enabled.delegate_to` and `tools.enabled.request_review` toggles after prior `cfgStore` publishes, `goa` tool `/config:set`, `/tools`/Settings menu toggles, and `ConfigWatcher` external CLI edits.
