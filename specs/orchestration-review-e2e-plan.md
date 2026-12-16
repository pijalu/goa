<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Orchestration — Review, Multi-Provider Validation & 3-Model E2E Plan

Status: **In execution** (this file is the living checklist; update + commit at every milestone).

Branch: `feat/orchestration-multi-provider-e2e`

## 0. Objective

Review the orchestration stack (`core/orchestrator`, `internal/app/orchestrator_adapter.go`,
`multiagent/agent_pool.go`, `tui/orchestrator`, `/orchestrate`) and prove it works end to
end on a dummy project with **three different providers/models**:

| Role          | Model (config id)      | Wire model            | Provider    |
|---------------|------------------------|-----------------------|-------------|
| orchestrator  | `glm-5-4`              | `glm-5.4`             | `zai`       |
| coder         | `deepseek-v4-1-flash`  | `deepseek-v4.1-flash` | `opencode`  |
| reviewer      | `k3-1-pro`             | `k3.1-pro`            | `kimi-code` |

Validation axes (all mandatory):

1. **Model exchange** — the orchestrator plans with `delegate`, each specialist answers on
   its own provider, the orchestrator synthesizes from the specialist outputs. The on-disk
   event log is the source of truth (role ↔ model ↔ provider, message content, lifecycle).
2. **Output correctness** — the dummy artefact (`calc.py`) is produced and the review verdict
   is coherent with the file.
3. **UI correctness via Filmstrip** — the real `events.jsonl` is replayed through the
   production TUI handler (`handleOrchViewEvent`) and every frame is asserted: role-labelled
   blocks, delegate tool widget, finish banners, footer stats, spinner cleared at the end.
4. **Per-agent cache isolation** — every agent owns its own cache namespace
   (`cacheContextID` + provider + model + tool hash). No agent's request can evict or alias
   another's prefix (Hard Rule 7). Verified by cache forensics on the real run.
5. **Automatic summarize for a waiting agent** — sub-agents must inherit the idle-summarize
   and compression policy (global + per-model) so an agent that waits longer than the cache
   TTL summarises into a fresh window instead of paying a silent cache miss.

## 1. Review findings (verified against source before any change)

| # | Severity | Finding | Evidence |
|---|----------|---------|----------|
| F1 | **P1** | Pool sub-agents inherit the **active provider's** stream options verbatim (`APIKey`, timeouts, retries, cache retention, codex account). A role bound to another provider is sent with the wrong key → 401 / wrong transport. Same for the active **model's** reasoning options. | `multiagent/agent_pool.go:348-376` (`assembleConfig`: `opts := p.defaultOpts`, `APIKey: opts.APIKey`), `internal/app/subsystems_wiring.go:81` (`defaultOpts = providerMgr.BuildStreamOptions()` = active provider/model). |
| F2 | **P1** | Sub-agents never receive the compression policy the main agent gets: `inheritGoaConfig` hand-copies `MaxTokens/Thresholds/OnContextError/PreserveRecentTurns` only — no `IdleSummarize`, `MicroCompaction`, `Strategies`, `ToolResultPruning`, `FreshWindow`, no per-model overlay. A waiting specialist therefore never auto-summarises (Delay=0) and cannot respect `context_compression.per_model`. | `multiagent/agent_pool.go:470-480` vs the complete builder `core/agentmanager_lifecycle.go:353-416`. |
| F3 | P2 | Hub specialists run with only the generic fallback system prompt ("You are a reviewer agent. Be concise and thorough.") + the raw orchestrator task; the role prompts under `prompts/orchestrate/*_role.md` are rendered for fanout/pipeline but not for hub delegations. | `core/orchestrator/runtime_record.go:175-176` (`runDelegateTurn` → `h.RunTurn(ctx, task)`), `multiagent/agent_pool.go:282-299`. |
| F4 | P2 | Role agents ignore the per-model `thinking_level` the user configured; every role agent inherits the **active** model's reasoning effort (`p.Config.GetReasoningEffort()`). The stats table "think" column therefore lies for cross-model roles. | `internal/app/orchestrator_adapter.go:112-119` (no `ReasoningEffort` in `agentConfig`), `multiagent/agent_pool.go:459-461`. |
| F5 | P2 | The hub orchestrator agent is created **fresh every turn** (`acquire` always ephemeral for the `orchestrator` role), so its `cacheContextID` rotates each turn → every planning/synthesis turn is a cold start (no prefix reuse) even though the design calls for a persistent conversation-style hub. | `internal/app/orchestrator_adapter.go:127-139,148-150`; `internal/agentic/agent_struct_config.go:493`. |
| F6 | P3 | Streamed tool-call **deltas** (`is_delta=true`) are persisted to `events.jsonl` (one record per chunk) in addition to the final complete call — log bloat; deltas only need the live bus. To be confirmed by measurement on the real run. | `core/orchestrator/runtime_record.go:64-73`, `durable_sink.go` (no filter). |
| F7 | P3 | Stale comments: `runPipeline` claims "map iteration order is non-deterministic" but `managedRoles()` is sorted; `Runtime.Run` doc says "hub currently falls back to fanout". | `core/orchestrator/runtime.go:221-223,344-347`. |
| F8 | P3 | `loop_state` (`paused_for_user`) is not translated for the persistent view (only a transient flash through the command forwarder). | `internal/app/orch_view_source.go:20-46`. |

Fix policy: F1/F2 are correctness defects for the requested multi-provider scenario → fix
(refactor, not patch). F3–F5 are design/efficiency defects in the orchestration path → fix.
F6 → measure, fix if confirmed. F7 → fix (trivial). F8 → fix if cheap (view status label).

## 2. Work breakdown (micro-tasks, each independently testable + committable)

### Phase A — Baseline reproduction (before any fix)

- [x] A1. Build `goa` to `/tmp/goa-orch-e2e/bin/goa`; create dummy project `/tmp/goa-orch-e2e/dummy`
      with `.goa/config.yaml` roles (table above) and a README.
- [x] A2. Drive the real TUI in a pty (`/tmp/goa-orch-e2e/pty_orchestrate.py`, background via
      `bg_exec`): `/orchestrate:new:topology=hub,name=e2e,objective=<calc.py task>`.
      Driver note: the pty MUST be drained continuously (reader thread) — the TUI stalls
      when its output is not consumed; `\e[>7u` must not be used as a ready signal.
- [x] A3. **Baseline reproduced** (run `run-1797460598243112000-a981524b`, 5 events): the zai
      orchestrator crashes immediately with `401 token expired or incorrect` — it was sent
      the active provider's (opencode/big-pickle) API key. `agent_started.thinking=xhigh` is
      the active model's level, not glm-5-4's own. F1 + F4 confirmed on the real stack;
      specialists never ran (orchestrator died on turn 1).

### Phase B — Per-provider / per-model sub-agent wiring (F1, F2, F4)

- [ ] B1. `multiagent.AgentPool`: add `StreamOptionsForProvider func(providerID string) provider.StreamOptions`
      (nil → `defaultOpts`). `assembleConfig` uses the role's provider options when `cfg.ProviderID` is set.
- [ ] B2. `multiagent.AgentPool`: add `CompressionConfigFor func(modelID string) agentic.ContextCompressionConfig`
      (nil → legacy copy). `inheritGoaConfig` delegates to it; delete the stripped hand copy.
      Wire from `AgentManager.buildCompressionConfig` (already per-model) in `subsystems_wiring.go`.
- [ ] B3. `internal/app/orchestrator_adapter.go`: resolve `ReasoningEffort` per role from the
      role's model config (`cfg.GetThinkingLevelFor(modelID)` or equivalent) and set it in
      `agentConfig`; `h.Thinking` then reflects the real level.
- [ ] B4. Tests (`multiagent/agent_pool_test.go` additions, `-race`): two providers with distinct
      keys → each role agent gets its own key/options; compression hook is honoured incl.
      `IdleSummarize`; per-role reasoning effort.
- [ ] B5. Update `docs/MULTIAGENT`/`AGENTIC-SDK` notes if they describe option inheritance.

### Phase C — Hub orchestration quality (F3, F5)

- [ ] C1. Persistent orchestrator: keep one orchestrator agent per run (pooled like specialists)
      so its conversation (and cache prefix) continues across turns; `buildSpecialistResultsPrompt`
      stays self-contained. Verify no duplicate tool injection (`SetTools` idempotent on reuse).
- [ ] C2. Specialists get a role prompt: render `hub_specialist` (new `prompts/orchestrate/hub_specialist.md`)
      as the system-prompt role prompt for delegated roles, with the orchestrator task as the
      user message; keep `fanout_role`/`pipeline_role` unchanged.
- [ ] C3. Tests in `core/orchestrator` + `internal/app` (fake provider): orchestrator agent reused
      across ≥2 turns; specialist receives role prompt + task.
- [ ] C4. Re-run the e2e; confirm cache reads > 0 on the orchestrator's second turn.

### Phase D — Event-log hygiene + docs (F6, F7, F8)

- [ ] D1. Measure `agent_tool_call` delta records in the baseline/fixed run logs. If deltas
      dominate, persist only the final (`is_delta=false`) call and stream deltas live-only.
- [ ] D2. Fix stale comments (F7). Translate `loop_state` into a view status label (F8) if < 30 lines.
- [ ] D3. Update `docs/ORCHESTRATOR.md`: multi-provider roles, per-model thinking, cache
      behaviour, idle summarize inheritance.

### Phase E — Validation (mandatory, in order)

- [ ] E1. **Full e2e** on the dummy project (fixed binary): one hub run. Validate:
      - event log: `run_started` → orchestrator `agent_tool_call(delegate coder …)` → coder
        (`deepseek-v4.1-flash`/`opencode`) writes `calc.py` → reviewer (`k3.1-pro`/`kimi-code`)
        reads + verdict → orchestrator final message → `run_finished ok=true`;
      - `calc.py` exists and `add()` is correct; reviewer verdict matches the file;
      - no `agent_finished outcome=crashed`; `agent_started` payload carries the right
        `provider`/`model`/`thinking` for every role.
- [ ] E2. **Filmstrip UI validation**: new `internal/app/orchestrator_e2e_filmstrip_test.go` gated by
      `GOA_ORCH_EVENTS=<path>` (skips when unset): replays the real `events.jsonl` through
      `handleOrchViewEvent` on the command loop, captures a frame per event, asserts the
      expected messages/widgets and writes `film.Render()` next to the log for human review.
- [ ] E3. **Cache isolation**: from the run's token stats, per agent: turn 2+ of the
      orchestrator shows `cache_read > 0` (C1), specialists show cache_read ≥ 0 with no
      unexpected misses; confirm each agent's `cacheSeqID` differs (forensics journal or
      unit test on `cacheKey` for two agents). Unit test: two agents with identical history
      produce different keys.
- [ ] E4. **Waiting-agent summarize**: unit test that a pool-created sub-agent with
      `IdleSummarize.Delay` configured arms the idle timer after a turn and summarises
      (fake provider); plus config-level test that per-model overrides reach sub-agents.
- [ ] E5. Quality gates, run **separately**: `go vet ./...`, `staticcheck ./...`,
      `gocognit -over 15 .`, `gocyclo -over 12 .`, `go test -count=1 -race -cover ./...`.
- [ ] E6. Cleanup: kill every goa/pty process started for validation (`ps` + `kill -9`),
      report pids. Keep `/tmp/goa-orch-e2e` artefacts (logs) for the report.

### Phase F — Wrap-up

- [ ] F1. Commit each phase with a descriptive message (plan file updated in the same commit).
- [ ] F2. Final report: review findings table with status, e2e evidence excerpts, filmstrip
      transcript, cache numbers, residual risks.

## 3. Risks / rollback

- All changes are behaviour-additive for single-provider setups (`StreamOptionsForProvider` /
  `CompressionConfigFor` default to today's behaviour when the hooks are nil).
- Persistent orchestrator (C1) changes context growth per run; bounded by the run's compression
  policy (now inherited per B2). Rollback = keep `Fresh` acquisition for the orchestrator role.
- Validation runs spend real tokens on three providers; objectives are kept tiny.
