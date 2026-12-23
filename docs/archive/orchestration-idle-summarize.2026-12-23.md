# Archived Orchestration Feature: Idle Summarize After X Seconds (Default 5 Minutes) (B12)

Closed: 2026-12-23 on branch `feat/orchestration-overhaul`.

## User request
> make sure to include in orchestration: when a model is waiting more than Xsec (default to 5min) - summarize compression should occurs to avoid context cache failure

## Observed before fix (code-traced)
Goa already ships `IdleSummarize` in `internal/agentic` (post-stop one-shot explicit summarize through `compressHistoryWith(..., CompressionSummarize, force:true)` — described in `agent_config.go` `IdleSummarizeState` doc as "a waiting agent will summarise into a fresh window instead of paying a silent cache miss"). However for orchestration roles:
- Pool agents inherited main-agent compression settings via `CompressionConfigFor` (`SubAgentCompressionConfig`), whose defaults are **240s delay + 10% occupancy trigger** — so contexts below 10% occupancy never summarize even after sitting idle past cache TTL.
- When global/per-model `context_compression.enabled` resolved false, `buildCompressionConfig` forced `idleSummarize.Delay = 0`, disabling idle summarize completely for sub-agents.
- `runIdleSummarize` returned early whenever `effectiveMaxTokens() <= 0` (models with unknown/auto context window and `MaxTokens: 0`) even when `TriggerPercent == 0` meant "any non-empty history".
- Orchestration had no own `X` seconds setting and no 5-minute (300s) default.

## Expected (adopted design)
- Any orchestration model (coordinator waiting on delegations or `ask_user`, or specialist pooled idle between delegations) that stays idle after a completed turn longer than X seconds runs summarize compression on its context before provider context cache expiry.
- X configurable via `orchestrator.defaults.idle_summarize_seconds` (`*int` YAML `idle_summarize_seconds`):
  - non-nil value wins (`0` explicitly disables orchestration idle summarize);
  - else explicit global `context_compression.idle_summarize.delay_seconds` (non-nil pointer) honored;
  - else default **300 seconds (5 minutes)**.
- Orchestration idle summarize uses `TriggerPercent: 0` (any non-empty history) because provider cache expiry depends on wall-clock idle time, not context occupancy.
- Non-orchestration `AgentPool` callers are unaffected (`AgentConfig.IdleSummarize` nil preserves existing inherited behavior).
- Hard Rule 7 preserved: compaction bumps `cacheGeneration` on history rewrite (`agent_compression.go` `landCheckpoint`), rotating `cacheSeqID`/`SessionID` on the next turn; idle summarize timer is cancelled on new turn start and serialized with `activityMu`.

## Implemented changes
- `config/config_orchestrator.go`: added `IdleSummarizeSeconds *int` (`yaml:"idle_summarize_seconds,omitempty" json:"idle_summarize_seconds,omitempty"`) to `OrchestratorDefaultsConfig`; `OrchestratorConfig.Clone()` deep-copies the pointer.
- `config/config_merge.go`: `mergeOrchestrator` merges `IdleSummarizeSeconds` by deep-copying non-nil pointer (preserves explicit `0` override over inherited values).
- `config/config_validate.go`: `validateOrchestrator` rejects negative `orchestrator.defaults.idle_summarize_seconds` (`must be >= 0 ...; 0 disables`).
- `internal/agentic/agent_idle_summarize.go` (`runIdleSummarize`): when `cfg.TriggerPercent > 0`, keeps existing `maxTokens <= 0` guard and `UsagePercent < TriggerPercent` check; when `TriggerPercent <= 0`, skips percentage/maxTokens gate entirely so any non-empty history summarizes even on unknown-window models.
- `multiagent/agent_pool.go`: added `IdleSummarize *agentic.IdleSummarizeConfig` to `AgentConfig`; `assembleConfig` applies `*cfg.IdleSummarize` onto `ac.ContextCompression.IdleSummarize` after `inheritGoaConfig` when non-nil (nil leaves inherited settings untouched).
- `internal/app/orchestrator_adapter.go`: added `defaultOrchestratorIdleSummarizeSeconds = 300` and pure helper `orchestratorIdleSummarizeConfig(oCfg, cfg)` implementing the resolution order above with `TriggerPercent: 0`; `runtimeAgentFactory.agentConfig` sets `IdleSummarize: &idle` for every role built by orchestration factory (coordinator and specialists alike, since `agentConfig` is used by both).

## Tests added (all passing with -race)
- `config/orchestrator_idle_summarize_test.go`: `TestOrchestratorIdleSummarizeSeconds_MergeCloneAndYAML` (YAML `0` pointer decoding, merge deep-copy & explicit 0 precedence, nil inheritance, `Clone` non-aliasing); `TestOrchestratorIdleSummarizeSeconds_Validation` (nil/0/300 valid, -1 rejected).
- `internal/agentic/agent_idle_summarize_unknown_window_test.go`: `TestRunIdleSummarize_ZeroTriggerWorksWithUnknownContextWindow` (trigger 0 summarizes with `effectiveMaxTokens()==0` — `p.callCount()==1`; positive trigger with unknown window skips cleanly with `0` calls, no panic).
- `multiagent/agent_pool_idle_summarize_test.go`: `TestAgentPool_EphemeralIdleSummarizeOverrideRunsAfterIdle` (nil override keeps pool's `IdleSummarize` untouched; override `{TriggerPercent: 0, Delay: 50ms}` arms timer after real `agent.Run` turn (`IdleSummarizeState()` reports `(50ms, true)`), then real timer fires and summarize provider call runs while idle before a subsequent turn succeeds).
- `internal/app/orchestrator_idle_summarize_test.go`: `TestOrchestratorIdleSummarizeConfig` (all 5 resolution cases + nil global cfg); `TestRuntimeAgentFactory_IdleSummarizeArmedOnOrchestrationAgents` (real factory-built `orchestrator` and `executor` agents arm `(5m, true)` after a turn; `IdleSummarizeSeconds: 0` leaves timer disarmed after a turn).

## Validation run
- Targeted idle-summarize suites across all four packages: all pass.
- Full suites `go test -count=1 -race -timeout 240s ./config ./internal/agentic ./multiagent ./internal/app` →
  - `ok github.com/pijalu/goa/config 9.642s`
  - `ok github.com/pijalu/goa/internal/agentic 13.492s`
  - `ok github.com/pijalu/goa/multiagent 5.214s`
  - `ok github.com/pijalu/goa/internal/app 62.720s`
- Documentation of `orchestrator.defaults.idle_summarize_seconds` tracked in B11 docs pass.
