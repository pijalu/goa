<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Archived: Cancelled workflow or companion streams contaminate subsequent stage outputs

Closed 2026-12-25. Moved from `bugs.md`.

## Bug — Cancelled workflow or companion streams contaminate subsequent stage outputs

- Observed (live `/team:run` probe with MockLLM): run `/team:run:qa-pair:B3SLOWTASK1` (lead streams `"SLOW_STA"` before Esc cancel), Esc cancels with `Team workflow qa-pair cancelled`, then run `/team run qa-pair B3AFTERCANCEL task with: colon and http://u/r` — the second run's `critic` stage request contained `Previous stage output: [lead] SLOW_STAPOST_CANCEL_LEAD` (the cancelled run's partial `"SLOW_STA"` prefix concatenated onto the new lead output `"POST_CANCEL_LEAD"`). Companion runs had the same defect: its error branch emitted a manual `stream_end` to unstick the footer, but never cleared `agentOutputState.agentBuf`/`thinkingBuf`/`streamActive` or `lastOutputs[role]`.
- Expected: a cancelled or failed sub-agent turn never leaks partial streamed bytes into the next workflow stage's `Previous stage output`, next companion review, or `CollectLastMessage`, and always closes open `stream_start`/`thinking_start` UI blocks so the UI returns to idle cleanly.

## Root cause

- `agentOutputState` (`multiagent/orchestrator_output.go`) accumulated `agentBuf` and `thinkingBuf` and reset them only in `handleAgentEndEvent` (`EventEnd`). `state.streamActive` also stayed `true`.
- On cancellation or stream error, `internal/agentic` `agent.Run` aborts before `finalizeStreamTurn` and emits no `EventEnd` (`consumeStream` returns `ctx.Err()` and `handleStreamFailure` surfaces non-retryable context error without emitting `EventEnd`).
- Consequently `state.agentBuf` kept partial text (`"SLOW_STA"`), `state.streamActive` stayed `true` (suppressing the next run's `stream_start` so UI delta chunks were never re-streamed), no `stream_end` was emitted on workflow stage abort (`runStage` only returned error, leaving `st.section` open and the role in `streamForwarder.active`), and on the next `agent.Run` for the same cached pool agent new content chunks appended onto stale bytes → `handleAgentEndEvent` recorded `"SLOW_STAFRESH_LEAD_OUTPUT"` into `o.lastOutputs[role]` via `RecordOutput` and `runStage` passed it as `[lead] ...` `Previous stage output` to the next stage.
- `agentOutputState` was a local closure variable inside `makeAgentCreatedHook`, so `runStage`/`AfterMainTurn`/`RunReview`/`RunPair`/`runTaskPhase` could not reach it to reset it at run boundaries.

## Fix

- `ForegroundOrchestrator.agentStates map[*agentic.Agent]*agentOutputState` (guarded by `o.mu`, lazily initialized, populated in `makeAgentCreatedHook`) maps each concrete pool agent instance to its observer state.
- `agentOutputState` fields guarded by `mu sync.Mutex`; all state transitions snapshot under `mu` and release `mu` before calling `o.emitKind` / `o.RecordOutput` (no channel send or cross-mutex lock while holding `state.mu`).
- New `o.resetAgentOutput(role, agent)` clears `lastOutputs[role]` and calls `state.resetBuffers(o, role)` which resets all four buffer/flag fields and emits `thinking_end` (if thinking was open) and `stream_end` so `handleRoleContentStream` closes `st.section` via `SetDone`, clears `messageBuf`, and marks the role inactive in `streamForwarder` (reverting footer busy label).
- Wired before `agent.Run` (clean slate per attempt) and on `agent.Run` error in:
  - `runStage` (`multiagent/foreground_orchestrator.go`),
  - `AfterMainTurn` (companion — replaces the previous bare `emitKind(stream_end)` call with full reset),
  - `RunReview` (companion),
  - `RunPair` (planner and coder runs),
  - `TaskOrchestrator.runTaskPhase` (`multiagent/task_orchestrator.go`).

## Tests and validation

- `multiagent/stage_output_reset_test.go` (fake provider registered via `provider.RegisterApiProvider` pushing real `EventTextDelta` deltas and blocking until `ctx.Done()` on abort):
  - `TestRunPipelineAbortedStageOutputDoesNotLeakIntoNextRun` — RED on unfixed code (`aborted stage emitted no stream_end cleanup`, `lead output after rerun = "SLOW_STAFRESH_LEAD_OUTPUT"`, critic input contained `[stage-alpha] SLOW_STAFRESH_LEAD_OUTPUT`); GREEN with `-race` post-fix.
  - `TestCompanionAbortedRunOutputDoesNotClearBuffers` — RED on unfixed code (`companion review after aborted run = "PARTIAL_REVCLEAN_COMPANION_REVIEW"`); GREEN with `-race` post-fix.
- Full `go test -count=1 -race ./multiagent/... ./tui/` passed post-fix.
- Live e2e `batch3` (scenario 11 extended with `post_cancel_stage_output_not_contaminated_by_cancelled_run` asserting critic receives `[lead] POST_CANCEL_LEAD` with no `SLOW_STA`/`SLOW_STAGE_REPLY` bytes): **247 PASS / 0 FAIL on TUI** and **247 PASS / 0 FAIL on WebUI**; post-cancel critic `last_user` observed live as `StageCritic reviewing: Previous stage output: [lead] POST_CANCEL_LEAD ...`.
