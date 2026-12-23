# Archived Orchestration Fix: ESC Stops Models & Cancellation Reporting (B6)

Closed: 2026-12-23 on branch `feat/orchestration-overhaul`.

## Observed
- When completion popup was open in TUI, ESC closed the completion popup only and did NOT stop running orchestrator models.
- `rt.Cancel()` during `pipeline` topology did NOT cancel running stages (`runPipeline` was called with outer `ctx`).
- Cancelled delegations/turns were marked `AgentCrashed` and reported `outcome: "crashed"`, and hub loop `DELEGATION FAILED` recording misreported user stop as failure.

## Expected
- ESC while an orchestration run is active cancels run context AND running child agent turns promptly across all topologies (hub, fanout, pipeline), even with completion popup open; UI flashes stop confirmation; cancelled agents/runs report `cancelled` (not `crashed`), and coordinator is not resumed after cancel.
- Foreground / sub-agent child model runs inherit caller cancellation context so ESC stops them too.

## Root causes (verified)
1. `tui/editor_input.go` `handleCompletionInput` consumed `Esc` with `clearCompletion()` and returned `true` before `handleControlKeys` could queue `OnEscape`.
2. `core/orchestrator/runtime.go` `Run` dispatched `r.runPipeline(ctx, objective)` (outer caller ctx) instead of `runCtx` created inside `Run` and stored in `r.cancel`.
3. `runtime_loop.go` `runTurnFinished` and `runtime_record.go` `runDelegateTurn` treated any non-nil `runErr` as a crash (`AgentCrashed`, `outcome: "crashed"`, `DELEGATION FAILED`).
4. Additional root causes found during tracing and fixed per `bugs.md` rule 2 (issues found during investigation must be fixed):
   - `multiagent/agent_tool.go` `AgentTool` only implemented `Execute(input)` (not `agentic.ContextTool`), and `runForeground` derived its 30-minute timeout from `context.Background()`. As a result, sub-agent model streams spawned by the `agent` tool ignored the tool execution context and survived `CancelTurn` / ESC.
   - `core/orchestrator` hub loop called bare `r.WaitForDelegations()`, which blocks on `<-done` with no ctx select — a slow or ctx-ignoring specialist kept the hub loop stuck after `Cancel()`.
   - `multiagent/foreground_orchestrator.go` `Cancel()` only cancelled `runCtx` and not an active `stageCancel` when one was armed.

## Implemented fix
- `tui/editor_input.go`: completion-popup `Esc` (outside history-search mode) now calls `clearCompletion()` AND queues `OnEscape` via `e.queueCallback` (same post-unlock callback mechanism as `handleControlKeys`). History-search mode `Esc` still exits search only.
- `multiagent/agent_tool.go`: `AgentTool` now implements `ExecuteContext(ctx, input)` (`Execute` delegates with `context.Background()`), satisfying `agentic.ContextTool` so `agentic` passes the turn's `execCtx`. `runForeground(parentCtx, ...)` derives `context.WithTimeout(parentCtx, 30*time.Minute)` from that context. Background tasks keep their intentional background lifetime.
- `multiagent/foreground_orchestrator.go`: `Cancel()` cancels both `runCtx` and active `stageCancel` when a run is active; added `Running() bool` reporting whether a run context is armed.
- `core/orchestrator/runtime.go`: `Run` passes `runCtx` to `runPipeline`; `EventRunFinished` payload includes `ok: err == nil && !cancelled` and `cancelled: bool` (where `cancelled` checks `context.Canceled` on `runCtx.Err()` or `err`, not deadline-exceeded timeouts); `runFinishReason` returns `"cancelled by user"` for `context.Canceled`.
- `core/orchestrator/handle.go` + `run_snapshot.go`: added `AgentCancelled AgentStatus = "cancelled"`; snapshot replay maps `outcome: "cancelled"` to `AgentCancelled` (so resume does not treat cancelled stages as finished).
- `core/orchestrator/runtime_loop.go` + `runtime_record.go`: added `isContextCancelled(ctx, err)` (`errors.Is(err, context.Canceled)` or `ctx.Err() == context.Canceled` with non-nil error); cancelled turns emit `EventAgentFinished` with `outcome: "cancelled"`, `reason: "stopped by user"` (no `error` key), set `AgentCancelled` status, do not record `DELEGATION FAILED`, and return wrapped `context.Canceled`. Added `WaitForDelegationsContext(ctx)` used by hub loop (legacy `WaitForDelegations()` delegates to it with background ctx). `DelegateAsync` pre-cancelled `runCtx` check also emits a `cancelled` finish event and marks handle cancelled instead of leaking a running-state handle.
- `core/commands/orchestrate.go`: `emitAgentFinished` renders `■ <role> cancelled` cleanly for `cancelled`; `emitRunFinished` uses status `cancelled` when `cancelled` payload flag set.
- `internal/app/orch_view_source.go`: `translateRunFinished` maps cancelled payload to `Status: "cancelled"` (`MultiAgentView` marks finished without `failed`).
- `internal/app/tui.go` `handleEscape`: when an orchestrator (`foregroundOrch.Running()` or `orchActive.Get() != nil`) is being cancelled, flashes `⏹ orchestration stop requested (Esc)` on chat (nil-safe `subs.chat`).

## Tests added
- `tui/editor_escape_completion_test.go`: `TestEditorEscapeWithCompletionPopupTriggersOnEscape` (popup closes, `OnEscape` fires once, no submit, draft preserved), `TestEditorEscapeInSearchModeDoesNotTriggerOnEscape` (search mode Esc exits search without `OnEscape`).
- `multiagent/agent_tool_cancel_test.go`: `TestAgentToolForegroundHonoursExecuteContext` (real `agentic.Agent` in pool with blocking provider stream observing `ctx.GoContext().Done()`; cancels `ExecuteContext` ctx → child model run stops and tool returns promptly; compile-time `agentic.ContextTool` assertion); `TestForegroundOrchestratorCancelStopsRunAndStage` (`Running()` transitions, run ctx + stage cancel invoked).
- `core/orchestrator/cancellation_test.go`: `TestRuntimeCancel_OutcomesReportCancelledNotCrashed` across `pipeline`, `fanout`, `hub` (asserts `rt.Cancel()` stops all topologies, no `crashed` outcome events, `EventRunFinished` has `ok:false, cancelled:true`, no `DELEGATION FAILED` recorded, bus drains cleanly); `TestRuntimeCancel_WhileHubWaitsForDelegationsUnblocksHub` (specialist deliberately ignores ctx while hub loop waits — `rt.Cancel()` still closes `rt.Done()` within 1s).
- `internal/app/orchestrate_escape_test.go` (replaces `orchestrate_escape_probe_test.go`): `TestOrchestrateEscapeStopsModels` (hub Esc via TUI, hub Esc with completion popup open via TUI `SendKey`, pipeline `rt.Cancel()`), `TestTranslateRunFinished_CancelledIsNotFailure`.
- `core/commands/orchestrate_cancel_label_test.go`: `TestEmitOrchestrationCancelled_LabelsWithoutCrashReason`.

## Validation evidence
- `go test -count=1 -race -timeout 150s ./tui ./core/commands ./internal/app` → all `ok` (`tui` 15.062s, `core/commands` 9.692s, `internal/app` 64.142s).
- `go test -count=1 -race -timeout 120s ./core/orchestrator ./multiagent` → `ok` (`core/orchestrator` 3.921s, `multiagent` 5.159s).
- Testing issues found & fixed during validation (per guideline 3):
  - `cancellation_test.go` initial WaitGroup counter (`Add(1)` with 3 fanout starters) caused negative WaitGroup panic → replaced with `sync.Once` close on `startedCh`.
  - `cancellation_test.go` used typed `TopologyHub` constant for string field → fixed to string literal.
  - `TestForegroundOrchestratorCancelStopsRunAndStage` passed `nil` pool to `NewForegroundOrchestrator` → passes real `NewAgentPool`.
- Full filmstrip verification of Esc + terminal output will also be run in B11's consolidated filmstrip gate before final closure.
