<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Orchestration — Review, Multi-Provider Validation & 3-Model E2E Plan

Status: **Complete** (all phases A–F done; see §1 for per-finding status and §2 for e2e evidence).
This file was the living checklist; it was updated + committed at every milestone.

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

Status legend: **fixed** = code + regression test + verified in e2e; **n/a** = judged not needed.

| # | Severity | Status | Finding | Evidence |
|---|----------|--------|---------|----------|
| F1 | **P1** | **fixed** (6490ab82) — e2e #1/#2: each role authenticated on its own provider | Pool sub-agents inherit the **active provider's** stream options verbatim (`APIKey`, timeouts, retries, cache retention, codex account). A role bound to another provider is sent with the wrong key → 401 / wrong transport. Same for the active **model's** reasoning options. | `multiagent/agent_pool.go:348-376` (`assembleConfig`: `opts := p.defaultOpts`, `APIKey: opts.APIKey`), `internal/app/subsystems_wiring.go:81` (`defaultOpts = providerMgr.BuildStreamOptions()` = active provider/model). |
| F2 | **P1** | **fixed** (6490ab82) — `CompressionConfigFor` ← `AgentManager.SubAgentCompressionConfig`; `TestAgentPool_SubAgentArmsIdleSummarizeAfterTurn` | Sub-agents never receive the compression policy the main agent gets: `inheritGoaConfig` hand-copies `MaxTokens/Thresholds/OnContextError/PreserveRecentTurns` only — no `IdleSummarize`, `MicroCompaction`, `Strategies`, `ToolResultPruning`, `FreshWindow`, no per-model overlay. A waiting specialist therefore never auto-summarises (Delay=0) and cannot respect `context_compression.per_model`. | `multiagent/agent_pool.go:470-480` vs the complete builder `core/agentmanager_lifecycle.go:353-416`. |
| F3 | P2 | **fixed** (903ee29f) — `hub_specialist.md` system prompt + `hub_task.md` objective-wrapped task; task shown as `↳ role ← task` | Hub specialists run with only the generic fallback system prompt ("You are a reviewer agent. Be concise and thorough.") + the raw orchestrator task; the role prompts under `prompts/orchestrate/*_role.md` are rendered for fanout/pipeline but not for hub delegations. | `core/orchestrator/runtime_record.go:175-176` (`runDelegateTurn` → `h.RunTurn(ctx, task)`), `multiagent/agent_pool.go:282-299`. |
| F4 | P2 | **fixed** (6490ab82) — `ReasoningEffortFor` ← `ThinkingLevelForModel`; wire level via `BuildStreamOptionsFor` | Role agents ignore the per-model `thinking_level` the user configured; every role agent inherits the **active** model's reasoning effort (`p.Config.GetReasoningEffort()`). The stats table "think" column therefore lies for cross-model roles. | `internal/app/orchestrator_adapter.go:112-119` (no `ReasoningEffort` in `agentConfig`), `multiagent/agent_pool.go:459-461`. |
| F5 | P2 | **fixed** (903ee29f) — persistent hub handle; cache_read 4608 → 14.7K → 20.3K across turns | The hub orchestrator agent is created **fresh every turn** (`acquire` always ephemeral for the `orchestrator` role), so its `cacheContextID` rotates each turn → every planning/synthesis turn is a cold start (no prefix reuse) even though the design calls for a persistent conversation-style hub. | `internal/app/orchestrator_adapter.go:127-139,148-150`; `internal/agentic/agent_struct_config.go:493`. |
| F6 | P3 | **fixed** (05b4e41c) — 171 delta records → 0 in e2e #2; tool_calls counter fixed | Streamed tool-call **deltas** (`is_delta=true`) are persisted to `events.jsonl` (one record per chunk) in addition to the final complete call — log bloat; deltas only need the live bus. To be confirmed by measurement on the real run. | `core/orchestrator/runtime_record.go:64-73`, `durable_sink.go` (no filter). |
| F7 | P3 | **fixed** (903ee29f) | Stale comments: `runPipeline` claims "map iteration order is non-deterministic" but `managedRoles()` is sorted; `Runtime.Run` doc says "hub currently falls back to fanout". | `core/orchestrator/runtime.go:221-223,344-347`. |
| F8 | P3 | **n/a** — ask_user/loop_state pause is flashed and the question is displayed; a view status label adds nothing | `loop_state` (`paused_for_user`) is not translated for the persistent view (only a transient flash through the command forwarder). | `internal/app/orch_view_source.go:20-46`. |

Fix policy: F1/F2 are correctness defects for the requested multi-provider scenario → fix
(refactor, not patch). F3–F5 are design/efficiency defects in the orchestration path → fix.
F6 → measure, fix if confirmed. F7 → fix (trivial). F8 → fix if cheap (view status label).

### 1.1 Second review round (inline comments on eed5616a)

| # | Location | Severity | Status | Finding → resolution |
|---|---|---|---|---|
| R1 | `config/config_agentic_test.go:270` | low | **fixed** — fixture ids neutralised (`active-fixture`, `model-with-level`, …) | Test does not depend on the model catalog (resolver reads `cfg.Models` only); real-model ids invited future coupling. |
| R2 | `config/config_methods.go:79` | **high (design)** | **fixed** — `orchestrator.roles.<role>.thinking_level` (validated) overrides the model's level on BOTH paths: wire `BuildStreamOptionsFor(provider, model, roleLevel)` → `StreamOptions.Reasoning`, display `AgentConfig.ReasoningEffort` → `h.Thinking`. Legacy `configureRoleModels` no longer forces `"medium"` (`RoleThinkingLevel`). Tests: `TestBuildStreamOptionsFor_RoleLevelOverridesModel`, `TestAgentPool_RoleReasoningEffortReachesStreamOptions`, `TestRuntimeAgentFactory_AgentConfigCarriesRoleThinkingLevel`, `TestConfigureRoleModels_NoImplicitMedium`, validation cases. | Thinking level was model-only; two roles on one model could not differ (xhigh review / high work). |
| R3 | `core/agentmanager_subagent_compression_test.go:25` | low | **fixed** — fixture ids `fixture-a/-b` (+ wire names), comment states no catalog lookup | Same as R1. |
| R4 | `core/commands/orchestrate.go:733` | none | **not a bug** — comment added | `InterAgent("system", …)` is the chat display source (`event.InterAgent.From`); sole consumer `handleInterAgentEvent` → TUI status line. Never reaches history/provider. |
| R5 | `core/orchestrator/hub_continuation_test.go:122` | none | **not a bug** — comment added | `nopFactory` + embedded prompt FS, `promptDir==""`; no network/disk. Real LLM only behind `GOA_ORCH_EVENTS` / `GOA_ENABLE_LIVE_LM_TESTS` (skip by default). |
| R6 | `core/orchestrator/hub_persistent_handle_test.go:85` | medium | **fixed** — `orchestrator.roles.<role>.prompt` (inline) or `<prompts>/orchestrate/roles/<role>.md` (traversal-guarded) appended after `hub_specialist` (`{{.Instructions}}`); any role name already works in all topologies. Tests: `TestSpecialistSystemPrompt_RoleInstructions`, `TestRuntimeAgentFactory_AgentConfigCarriesRoleInstructions`, `TestLoadOrchestrateRolePrompt`. | Custom role names were supported; per-role instructions were not (a tester could not be told to run the suite). |
| A1 | `core/orchestrator/runtime_loop.go:328` | low | **commented** | Negative-delta guard documented (stats reset → bill whole total). |
| A4 | `core/commands` (-race) | observation | **fixed** — root cause in `internal/auth/store.go` | Not a data race: 1 failure in N runs was `TestLoginDirectOAuth_RunsOffCommandLoop` → `t.TempDir()` cleanup `unlinkat … directory not empty` (reproduced 1/24 under 4-way load, full `-v`). `Store.Set`/`Delete` published `s.creds` under the lock and wrote the file (CreateTemp+Rename in the same dir) *after* releasing it, so the test's `HasAuth` completion signal returned while the atomic write was in flight. Fix: mutations hold the write lock across `saveLocked()`; `HasAuth==true` ⇒ write finished. 40/40 green under the same load. Archived in `docs/archive/bugs.archive.md`. |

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

- [x] B1. `ProviderManager.BuildStreamOptionsFor(providerID, modelID)` + pool hook `StreamOptionsForRole`
      (`assembleConfig` uses the role's own options). Commit 6490ab82.
- [x] B2. Pool hook `CompressionConfigFor` wired from `AgentManager.SubAgentCompressionConfig` (the main
      agent's per-model builder); the stripped hand copy is legacy-only. Same commit.
- [x] B3. Per-role reasoning: pool hook `ReasoningEffortFor` ← `Config.ThinkingLevelForModel` (display) and
      the wire level via `StreamOptionsForRole`.
- [x] B4. Tests: `provider/manager_streamopts_for_test.go`, `multiagent/agent_pool_role_options_test.go`,
      `core/agentmanager_subagent_compression_test.go`, `config` `ThinkingLevelForModel` — all green (-race).
- [x] B5. Docs update (folded into D3).

### Phase C — Hub orchestration quality (F3, F5)

- [x] C1. Persistent orchestrator handle per run (`runOrchestratorLoop` acquires once, `runTurn` per turn,
      per-turn delta goal billing, `ResetMessage` per turn). TUI: a re-started agent keeps its label
      (no "orchestrator·2"). Test `TestHubLoop_OrchestratorHandlePersistsAcrossTurns`.
- [x] C2. Specialists get `orchestrate/hub_specialist.md` as system prompt (adapter) and the task is wrapped
      with the objective (`orchestrate/hub_task.md`, `delegatedTaskPrompt`). Tests in core + app.
- [x] C3. Tests above; stale comments fixed (F7).
- [x] C4. E2e #1: orchestrator cache_read 4608 → 14656 → 20096 across turns 1→2→3 (persistent prefix ✓).

### Phase D — Event-log hygiene + docs (F6, F7, F8)

- [x] D1. `RecordAgentToolCall` deltas → live subscribers only; the durable log keeps the single complete
      call (`runtime_tool_call_delta_test.go`). Stats fix: `applyToolCall` counts only non-delta calls (one
      delegate call reported 54 tool calls). E2e #1 (pre-fix binary) wrote 171 delta records for 5 calls.
- [x] D2. UI defects found by the Filmstrip replay of the real log (all fixed + unit tests):
      - answers rendered TWICE: `reconcileAgentContent` replaced the post-tool segment with the WHOLE turn
        text (pre-tool text duplicated) → per-segment `rendered` tracking; only unstreamed tails are added
        (`orchestrator_content_dedup_test.go`, RED on old code);
      - second renderer: `core/commands/orchestrate.go` forwarded every `agent_message` as `[role] text`
        InterAgent lines → removed; lifecycle markers are system-sourced (`TestHandleOrchEvent_ForwardsLifecycleOnly`);
      - delegated task never shown → `AgentViewEvent.Task`, rendered as `↳ role ← task` system card +
        persisted (`TestOrchestratorStarted_ShowsDelegatedTask`);
      - `loop_state` → view status: not needed (ask_user/loop_state pause is flashed; the view shows the question).
- [x] D3. `docs/ORCHESTRATOR.md`: per-role provider/model options, thinking per model, compression + idle-summarize inheritance,
      cache isolation, "the hub is one conversation", lifecycle markers (▶ started / ↻ turn N / ■ outcome), no tab bar (stale text removed).

### Phase E — Validation (mandatory, in order)

- [x] E1. **E2e #1** (binary at 903ee29f), run `run-1797461378336143000-c5745cfa`, `run_finished ok=true`:
      orchestrator (glm-5.4/zai) plan → `delegate(coder)` → coder (deepseek-v4.1-flash/opencode) writes +
      verifies `calc.py` (`add(2,3)==5`) → orchestrator turn 2 `delegate(reviewer)` ("No duplicate delegate
      — result pending") → reviewer (k3.1-pro/kimi-code) "**Verdict: correct.**" → orchestrator turn 3
      "Both steps complete." `calc.py` verified independently. `agent_started` carries each role's own
      `provider`/`model`/`thinking`. No crashed agents.
- [x] E1b. **E2e #2** (binary with every fix; objective: coder creates `greet.py`, reviewer verifies), run
      `run-1797463061014736000-ae3df4bd`, `run_finished ok=true`: 429 events, **0 delta records** (was 171),
      `tool_calls` accurate (orchestrator 1→2→2, coder 2, reviewer 1), cache_read 4608 → 14784 → 20288,
      reviewer "Verdict: correct — greet(name) returns exactly hello + name", orchestrator "Step 1 done …
      Step 2 done …"; `greet.py` verified (`greet('world') == 'hello world'`). TUI transcript: each answer
      once, `↳ coder ← …` / `↳ reviewer ← …` task cards, system lifecycle boxes. Filmstrip replay green on
      BOTH real logs (939-event pre-F6 log and 429-event post-F6 log).
- [x] E2. **Filmstrip replay** of the real log through the production handler:
      `TestOrchestratorE2E_FilmstripReplay` (`GOA_ORCH_EVENTS=<run>/events.jsonl`), 940 frames; asserts every
      role labelled, each answer line exactly once per role, delegate widget + delegated task visible, footer
      lists every role with provider/model, spinner live mid-run and cleared at finish, view Finished (not
      Failed), orchestrator turns = on-disk turns, no tab bar. Writes `filmstrip.txt` + `final-frame.txt`.
- [x] E3. **Cache isolation**: turn 2+ cache_read > 0 ✓ (both runs); `TestAgentCacheKeyIsolatedPerAgent`
      (identical prompts/history → different keys; append-only turn keeps the key) + `Agent.CacheKey()` accessor.
- [x] E4. **Waiting-agent summarize**: `TestAgentPool_SubAgentArmsIdleSummarizeAfterTurn` — a pool-created
      specialist with `CompressionConfigFor` wiring arms exactly one idle timer (1h) after its turn; legacy
      pool (no hook) never arms. `Agent.IdleSummarizeState()` diagnostic. Config-level: per-model overrides
      reach sub-agents (`TestAgentManager_SubAgentCompressionConfig_*`).
- [x] E5. Quality gates, run **separately** (commit 693a3cbe): `go vet ./...` ✓ · `staticcheck ./...` ✓ ·
      `gocognit -over 15 .` → only pre-existing (`config_repair_test`, `runDoctorConsole`) · `gocyclo -over 12 .` →
      only pre-existing (same + `handleChatEvent`) · `go test -count=1 -race -cover ./...` exit 0. Coverage
      (changed pkgs): core/orchestrator 81.8, provider 85.2, config 84.8, tui/orchestrator 86.4, agentic 87.1,
      multiagent 70.7 (baseline 70.5), internal/app 67.9 (baseline 68.3; the Filmstrip replay is env-gated).
- [x] E6. Cleanup: both pty drivers exited on their own (proc-4 pid 68339, proc-5 pid 82510; each SIGKILLed +
      reaped its goa child); `pgrep -fl "goa-orch-e2e/bin/goa"` and `pgrep -fl pty_orchestrate` → none left.
      Artefacts kept under `/tmp/goa-orch-e2e` (run-e2e-1, run-e2e-2, event logs with filmstrip.txt/final-frame.txt).

### Phase F — Wrap-up

- [x] F1. Commits: 51a45bd4 (A) · 6490ab82 (B) · 903ee29f (C) · 05b4e41c (D1/D2 + E2) · 0ddadc1e (E1b/E3/E4 + docs)
      · 693a3cbe (gate refactor) — plan updated in each.
- [x] F2. Final report delivered in the conversation (findings table, e2e evidence, filmstrip, cache numbers,
      residual risks).

## 3. Risks / rollback

- All changes are behaviour-additive for single-provider setups (`StreamOptionsForProvider` /
  `CompressionConfigFor` default to today's behaviour when the hooks are nil).
- Persistent orchestrator (C1) changes context growth per run; bounded by the run's compression
  policy (now inherited per B2). Rollback = keep `Fresh` acquisition for the orchestrator role.
- Validation runs spend real tokens on three providers; objectives are kept tiny.
