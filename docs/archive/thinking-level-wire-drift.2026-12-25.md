<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: Main-agent thinking-level changes never reach wire reasoning_effort

Closed 2026-12-25. Moved from `bugs.md`.

## Bug — Main-agent thinking-level changes never reach wire reasoning_effort

- Observed: `/thinking:<level>`, `/config` thinking selector, keyboard thinking shortcut, and team main-member `thinking_level` (e.g. `qa-pair` main member `medium` on `pro-model` configured `high`) updated session/config state and `/team:status`, but main-agent OpenAI chat-completions requests still sent `"high"` (and `/thinking:off` kept sending `"high"` instead of omitting `reasoning_effort`) after team activation, `/team:off`, or live config reloads. Verified on real PTY TUI and WebUI (`goa server` + headless Chromium) and by wire-body unit tests.
- Expected: changing session thinking level updates wire `reasoning_effort` for subsequent turns (`medium` -> `"medium"`, `low` -> `"low"`, `off` -> omitted on OpenAI format); team activation applies member thinking; `/team:off` restores pre-team baseline; live config reloads never clobber session-only thinking or session model selection.

## Root cause (two parts)

1. Original wire-option bug (fixed in commit `6dd23686`): `Agent.SetReasoningEffort` (`internal/agentic/agent_config.go`) only set `a.cfg.ReasoningEffort` and never `a.cfg.StreamOptions.Reasoning` (which `protocol.applyThinking` reads when building OpenAI chat-completions bodies), and `Agent.SetStreamOptions` overwrote `StreamOptions.Reasoning` wholesale on partial option updates. `6dd23686` made `SetReasoningEffort` sync `StreamOptions.Reasoning` and kept `SetStreamOptions` consistent.
2. Residual live-reload drift (fixed in this closure):
   - `AgentManager.cfg` was never refreshed after `NewAgentManager` (stayed pointing at boot `cfg`, while team `SwitchModel` called `pm.SetActive` mutating `pm.cfg` in place and `pm.SetConfig` swapped `pm.cfg` pointers). Team `SwitchModel`/`persistActiveTeam`/`SetThinkingLevel` write `config.local.yaml` / `config.yaml` → `ConfigWatcher` fires `applyLiveConfigSnapshot`:
     - `alignSnapshotToSessionSelection` aligned `pub` to `sessionSel` but left `baseOld` (`oldLive`) unaligned → phantom `pairChanged` on every reload → `applyPairViaSetConfig` called `am.SetModel` → `syncThinkingLevelForActiveModel` read stale `am.cfg` (`pro-model` `high`) and overwrote `pendingThinkingLevel` (`medium` member level or `low`/`off` user level).
     - `syncStreamOptions` (`execution.activity_timeout` edits) and `applyHostConfigOnly`/`applyPairViaSetConfig` (`Providers` profile edits with `pairChanged=false`) called `SetStreamOptions(BuildStreamOptions())` which overwrote `activeAgent.StreamOptions.Reasoning` back to the model's configured level.
     - `persistActiveTeam` mutated immutable `ctx.Config.Teams.Active` in place.
     - `saveModelThinkingLevel` persisted `ThinkingLevel` to disk without updating `am.cfg`, which `syncThinkingLevelForActiveModel` reads.

## Fix

- `AgentManager.SetConfig` refreshes `am.cfg` (DeepCopy under `am.mu`) from live snapshots (`applyPairViaSetConfig`, `applyHostConfigOnly`).
- `saveModelThinkingLevel` updates `am.cfg` model `ThinkingLevel` under `am.mu` and saves `am.cfg.DeepCopy()` to disk outside the lock (preserving the pinned in-memory contract of `TestAgentManager_SetThinkingLevel_SavesAtModelLevel` and `TestSyncRuntimeConfigReconfiguresPoolRolesOnMultiAgentAndThinkingChange`).
- `SetStreamOptionsPreservingThinking` preserves `modeMgr.GetThinkingLevel()` on stream-option rebuilds (shared helper `applyStreamOptions(opts, preserveThinking)`); used by `syncStreamOptions`, `applyHostConfigOnly` (which also calls `am.SetConfig(pm.Config())`), and `applyPairViaSetConfig` when `pairChanged == false` (which also uses `SetSessionModel` instead of `SetModel`).
- `alignBaselineToSessionSelection` aligns `baseOld` to `pm.SessionSelection()` (new `ProviderManager.SessionSelection()` accessor) so reloads with a session pick are not misclassified as `pairChanged`; genuine external `active_model` changes with empty `sessionSel` still apply via `SetModel`.
- `syncLiveModelThinkingLevel` in `core/commands/thinking.go` publishes the updated model `ThinkingLevel` into the live config snapshot after `/thinking` (skipped when `ModelPersistenceSuppressed()` so team member thinking overlays never stamp onto user model config).
- `persistActiveTeam` deep-copies `ctx.Config`, saves local `teams.active` first (returning with flash on save error), and publishes the copy via `PublishLiveConfigFunc` (never mutating shared snapshot in place, never calling `publishConfigSnapshot` under `team.Manager.mu`).

## Tests and validation

- `internal/agentic/agent_set_reasoning_effort_wire_test.go` and `core/agentmanager_thinking_wire_test.go` (commit `6dd23686`); `SetSessionThinkingLevel` deferred semantics preserved.
- `internal/app/team_thinking_live_reload_test.go` (wire-body SSE recorder): `TestTeamThinkingSurvivesLocalPersistReloadOnWire` (`B3QAMAIN` expected `medium`, `B3AFTEROFF` expected omitted — failed RED pre-fix with `"high"`) and `TestUserThinkingSurvivesTimeoutAndProviderReloadOnWire` (`PRO_OFF_AFTER_TIMEOUT`, `PRO_OFF_AFTER_PROVIDER`, `PRO_LOW_AFTER_RELOAD` — failed RED pre-fix with `"high"`) now pass GREEN with `-race`, along with `TestUserThinkingSurvivesUnrelatedLiveReloadOnWire`.
- Live e2e `batch3` after fixes and harness `/thinking:low`/`/thinking:off` colon-syntax correction: **247 PASS / 0 FAIL on real PTY TUI** (`b3fix1`) and **247 PASS / 0 FAIL on WebUI** (`b3fix1w`), including `qa_main_thinking_medium`, `thinking_low_on_wire`, `thinking_off_omits_wire_effort`, `off_restores_baseline_effort`, and drift/sync/reload scenarios on both.
