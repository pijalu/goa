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
7. Name files, tests, and helpers after the behavior or property they verify — never after milestone/wave/micro-goal codes (e.g. `M13`, `m13`, `M1.3`, `W2`). Examples: `crash_log_preservation_test.go` and `TestProcessTerminalStopConcurrentIdempotent`, not `*_m13_test.go` or `Test...M13`.
! For cognitive and cyclomatic complexity, Pre-existing warnings are acceptable only if they are unrelated to the change and explicitly noted !

At the end of the session - the bug list should be empty, change committed and this file should only contain the guidelines for bug reporting.
If new items are added, restart the process.

Use goals to execute the fix plan - focus on micro tasks goals with new contextto lower context usage - use todos for micro tasks that should share context

Commit at the end of each fix with a clear and descriptive commit message

## Report format
Describe the bug or feature request under `# To fix` below. Keep one section
per item with a short title, the observed behavior, and the expected behavior.

# To fix

## Main-agent thinking-level changes never reach wire reasoning_effort

- Observed: `/thinking <level>`, `/config` thinking selector, keyboard thinking shortcut, and team main-member `thinking_level` (e.g. `pair-simple` / `qa-pair` main member `medium` on `pro-model` configured `high`) update session/config state and `/team:status` (`thinking=medium`), but main-agent OpenAI chat-completions requests still send the model's configured `reasoning_effort` (`"high"`) — and `/thinking off` keeps sending `"high"` instead of omitting `reasoning_effort`. Verified on real PTY TUI and WebUI (`goa server` + headless Chromium) and by wire-body unit tests.
- Expected: changing session thinking level updates the reasoning effort sent on the wire for subsequent turns (`medium` -> `reasoning_effort: "medium"`, `off` -> omitted on OpenAI format), and model switches rebuild `StreamOptions.Reasoning` from the new model without partial `SetStreamOptions` calls wiping it.
- Root cause: `AgentManager.applyPendingThinkingLevel` (`core/agentmanager_modes.go:243`, called before each turn in `core/agentmanager_turns.go:158`) calls `am.activeAgent.SetReasoningEffort(...)`. `Agent.SetReasoningEffort` (`internal/agentic/agent_config.go:118`) only assigns `a.cfg.ReasoningEffort`, which no wire builder reads. `prepareTurn` (`internal/agentic/agent_turn_lifecycle.go:384`) copies `a.cfg.StreamOptions`, and `protocol.applyThinking` reads `opts.Reasoning` (`internal/agentic/provider/protocol/openai_completions_messages.go:161`). `Agent.SetStreamOptions` also overwrites `a.cfg.StreamOptions` wholesale even when `opts.Reasoning` is empty, clearing an applied level on partial option updates.
- Fix plan:
  1. In `Agent.SetReasoningEffort` set `a.cfg.StreamOptions.Reasoning = provider.ThinkingLevel(effort)` alongside `a.cfg.ReasoningEffort` under `a.mu`.
  2. In `Agent.SetStreamOptions` keep the two fields coherent: when `opts.Reasoning != ""` update `a.cfg.ReasoningEffort` from it; when `opts.Reasoning == ""` and `a.cfg.ReasoningEffort != ""` preserve `opts.Reasoning` from `a.cfg.ReasoningEffort`.
- Tests:
  - `internal/agentic/agent_set_reasoning_effort_wire_test.go`: wire request body via `prepareTurn` + `protocol.BuildRequest` after `SetReasoningEffort(medium)` (expects `"medium"`), `SetReasoningEffort(off)` (expects omitted `reasoning_effort`), and `SetStreamOptions` model-switch + partial-update consistency. Confirmed RED on unfixed code (`reasoning_effort: high` after medium/off).
  - `core/agentmanager_thinking_wire_test.go`: `SetSessionThinkingLevel` remains deferred until `applyPendingThinkingLevel`, then updates `activeAgent.StreamOptions().Reasoning` to `"medium"` and `"off"`. Confirmed RED on unfixed code.
- Validation steps: re-run new tests with `-race`, run `./internal/agentic/...` and `./core/...` package suites, rebuild binary and re-run live e2e asserting wire `reasoning_effort` on main requests after `/thinking` and team activation on TUI and WebUI, then run all five gates in `bugs.md` guideline 6 separately.

## /team:remove confirmation message lost after slash command

- Observed: running `/team:remove:<name>` for a non-active team opens `Remove team <name>?`. Cancelling keeps the team. Confirming (`Remove <name>`) deletes the team from home `config.yaml`, but `Team removed: <name>` never appears in chat on TUI or WebUI.
- Expected: after confirming removal, `Team removed: <name>` appears in live chat (and nothing is written to the already-discarded per-command `OutputBuffer`).
- Root cause: selector callbacks execute after `Command.Run` returned and its per-command `OutputBuffer` was echoed/discarded. `teamRemove` (`core/commands/team.go:347`) passes `fromSelector` (false for `/team:remove:<name>`) as `async` to `writeTeamText`, so the callback calls `writeStr` -> `ctx.Writef` into the dead `OutputBuffer` (or stdout) instead of the live event bus. Other async callbacks in `team.go` pass `async=true`.
- Fix plan: pass `true` unconditionally to `writeTeamText` inside `teamRemove`'s `SelectOption` callback so live sessions deliver via `ctx.InterAgent` on `EventBus.Chat` (and headless tests with nil `EventBus` still fall back to `OutputBuffer` via `writeTeamText`).
- Tests:
  - `core/commands/team_remove_async_feedback_test.go`: invokes `teamRemove` with `fromSelector=false`, `EventBus` wired and an `OutputBuffer` reset after `Run` returns, then fires the confirm callback. Asserts team deleted, `OutputBuffer` untouched, and `"Team removed: alpha"` delivered on `bus.Chat`; cancel path asserts team kept and no removal event. Confirm test confirmed RED on unfixed code.
- Validation steps: re-run new tests with `-race`, `go test ./core/commands/`, rebuild binary, and verify `/team:remove:<name>` confirm/cancel feedback live on PTY TUI and WebUI.
