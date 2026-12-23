# Archived Orchestration Fixes: Role Case Normalization & Session/Header Identity

Closed: 2026-12-23 on branch `feat/orchestration-overhaul`.

## B2 — Capitalized role names bypass hub topology (fanout fallback) and duplicate case variants
- Observed: user template `normal` defines roles `Orchestrator` and `Executor`; `/orchestrate:template:normal` runs as fanout (`Orchestrator` executes 43 tool calls itself) instead of hub coordination.
- Expected: role names are case-insensitive, canonicalized to lowercase at boundaries; `Orchestrator`/`Executor` behave as `orchestrator`/`executor` hub roles; config defining both `Executor` and `executor` fails validation with a clear duplicate error; editor rejects leading/trailing whitespace in new role names.
- Root cause: role map keys and pool keys were matched with raw case-sensitive strings (`r.cfg.Roles["orchestrator"]` missed `"Orchestrator"`; `hasNonOrchestratorRole` treated `"Orchestrator"` as a non-orchestrator worker).
- Implemented fix:
  - `config/orchestrator_roles.go`: `CanonicalOrchestratorRoleName`, `NormalizeOrchestratorRoles` (lowercase keys, exact-lowercase precedence, deterministic tie-break, deep copy, nil-preserving), `DuplicateOrchestratorRoleName`.
  - `config/config_validate.go` (`validateRoles`), `config/orchestrator_template.go` (`hasManagedOrchestratorRole`), `core/orchestrator/run_provenance.go` (`CanonicalResolvedConfig`, `RestoreResumeConfig`), `core/orchestrator/pool.go` (`Acquire`), `core/orchestrator/runtime.go` (`managedRoles`, `runHub`), `core/orchestrator/runtime_loop.go` (`driveOne`, `renderRolePrompt`, `acquireRole`), `core/orchestrator/runtime_record.go` (`startDelegate`), `internal/app/orchestrator_adapter.go` (factory/role config/prompt/acquire/release/delegate roles), `core/commands/orchestrate_template.go` (resolution, structure validation, `hasNonOrchestratorRole`), `core/commands/config_orchestrator.go` (`addOrchestratorRole`), and `core/commands/orchestrator_template_role_editor.go` (case-insensitive duplicate check).
  - Wizard input regression caught and fixed: `promptAddRoleName` now validates RAW `value` via `checkNewRoleName(value)` (so `" leading"` and other invalid whitespace/control forms are rejected rather than silently trimmed) and then stores canonical `strings.ToLower(value)`.
  - Note: generalizing coordinator lookup beyond literal `"orchestrator"` for configurable `entry_role` is tracked and executed under item B7 (plan already in B7).
- Tests (passing):
  - `config/orchestrator_role_case_test.go` (`TestNormalizeOrchestratorRoles`, `TestValidateRoles_CaseInsensitiveDuplicatesRejected`)
  - `core/orchestrator/role_case_test.go` (`TestCanonicalResolvedConfig_NormalizesRoleCase`, `TestBoundedAgentPool_AcquireCaseInsensitiveRole`, `TestRuntime_HubWithCapitalizedRolesRunsHubLoop`)
  - `internal/app/orchestrator_adapter_case_test.go` (`TestRuntimeAgentFactory_CapitalizedRoleKeys`)
  - `core/commands/orchestrate_role_case_test.go` (`TestResolveOrchestrateConfig_NormalizesRoleCase`, `TestOrchestrateStructureValidation_RejectsCaseDuplicates`)
  - Regression preserved: `TestConfigMenu_AtomicModelAndThinkingSelectionRules` passes in full `./core/commands`.
- Validation run:
  - `go test -count=1 -race -timeout 120s ./config ./core/orchestrator ./core/commands` → ok (`config` 9.715s, `core/orchestrator` 3.872s, `core/commands` 9.527s).
  - `go test -count=1 -race -timeout 90s ./internal/app -run '^(TestRuntimeAgentFactory.*|TestSpecialistSystemPrompt.*)$'` → ok.

## B3 — OpenCode `MissingSessionID` crash and opaque `Executor crashed` status
- Observed: Executor on `opencode-go` crashes with `MissingSessionID` (`Request is missing x-opencode-session`), and UI shows `■ Executor crashed` with no reason; orchestrator never learns delegation failed.
- Expected: every ephemeral/primary agent stream and remote compaction carries a non-empty, per-agent context-stable, non-append-rotating `SessionID` (and `CacheSeqID`); OpenCode requests include `x-opencode-session`; agent finish lines include failure reason; failed delegations are surfaced to the coordinator loop as failed (not silently dropped).
- Root cause:
  - `internal/agentic/agent_turn_lifecycle.go` `a.stream` and `agent_remote_compact_run.go` set `PromptCacheKey`/`CacheSeqID` without setting `opts.SessionID` when empty; `AuthHook` / `applyOpenCodeHeaders` only emits `x-opencode-session` when `SessionID` is non-empty.
  - `core/commands/orchestrate.go` `emitAgentFinished` omitted `p["error"]`; `core/orchestrator/runtime_record.go` did not record failed turn message for coordinator results.
- Implemented fix:
  - `internal/agentic/agent_turn_lifecycle.go` (`a.stream`): sets `opts.CacheSeqID = seq` and `if opts.SessionID == "" { opts.SessionID = seq }` — fallback is derived from `cacheSeqID` (per-agent `cacheContextID` + generation + provider/model hash), distinct per agent context, stable across append-only turns, rotated on non-append rewrites, and never overwrites an explicit `SessionID`.
  - `internal/agentic/agent_remote_compact_run.go` (`remoteCompactOptions`): same fallback for compaction requests before setting `Purpose`.
  - `core/commands/orchestrate.go` (`emitAgentFinished` + `agentFailureReason`): appends `: <error|reason>` for non-`ok` outcomes when present. Cancellation-specific `cancelled` label handling is tracked in B6.
  - `core/orchestrator/runtime_record.go` (`runDelegateTurn`): records `DELEGATION FAILED (error): <err>` as last message for the role on error before emitting `crashed`, so the coordinator's next synthesis turn sees the failure (user-cancellation carve-out is handled in B6).
- Tests (passing):
  - `internal/agentic/agent_sessionid_test.go`: `TestAgentStreamStampsSessionIDFallback` verifies non-empty distinct IDs per agent, stability across append turn, rotation after `SetHistory` rewrite, explicit `SessionID` preservation, and runs `hooks.AuthHook.ApplyRequest` on an OpenCode Go request using the stamped `StreamOptions` to assert the `x-opencode-session` header equals the stamped session ID. `TestRemoteCompactOptions_SessionIDFallback` verifies compaction options.
  - `core/commands/orchestrate_role_case_test.go` (`TestEmitAgentFinished_IncludesFailureReason`)
  - `core/orchestrator/role_case_test.go` (`TestDelegateFailureRecordedForOrchestrator`)
- Validation run:
  - `go test -count=1 -race -timeout 120s ./internal/agentic ./internal/agentic/provider/hooks` → ok (`internal/agentic` 13.300s, `hooks` 1.133s).
  - `go test -count=1 -race -timeout 120s ./core/orchestrator ./core/commands` → ok.
  - Testing note: initial probe context lacked both `APIKey` and `Authorization`, which exits `AuthHook.ApplyRequest` before `applyProviderHeaders`; fixed test fixture to supply `Authorization: Bearer sk-test` (mirroring authenticated requests), verified header set.
