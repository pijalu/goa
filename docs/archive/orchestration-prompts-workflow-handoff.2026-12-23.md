# Orchestration prompts on the wire (B4) and hub workflow / handoff contract (B5) — 2026-12-23

Closed on branch `feat/orchestration-overhaul`.

## B4 — Orchestrator prompt not sent to model, role prompts incomplete, mutating coordinator tools

### Original item (as tracked in `bugs.md`)

- Observed (wire probe): orchestrator receives 54-char generic fallback `"You are a orchestrator agent. Be concise and thorough."`, ignores `Roles.orchestrator.prompt`, gets `bash`/`edit`/`write`, and executes work itself. Specialists get only `hub_specialist` + inline prompt (no AGENTS.md project context, no tool usage rules).
- Expected:
  - Coordinator (request-receiving role) receives a real coordinator system prompt (`hub_orchestrator` workflow) PLUS its configured role prompt (`prompt` inline or role prompt file) PLUS base project/tool context; static across turns.
  - Specialists receive role contract + built-in role focus + configured role prompt + base project/tool context (`<project_context>` AGENTS.md, `<tool_usage>`, working directory scope), static per agent instance.
  - Coordinator default tools = read-only inspection tools available in pool (`read`, `search`, etc.) + `delegate`, `rework`, `ask_user`; no `bash`/`edit`/`write` unless explicitly listed in role `allowed_tools`. Explicit `allowed_tools` honored. Specialist default tools unchanged (`allowed_tools` empty = pool tools).
  - Coordinator's own `prompt` reaches the model and does NOT leak into `hub_specialist` template.
- Root cause: `agentConfig` in `internal/app/orchestrator_adapter.go` used `specialistSystemPrompt` which returns `""` for `orchestrator`, and `AllowedTools: rcfg.AllowedTools` (`nil` → all pool tools in `multiagent/agent_pool.go`); `subsystems_assembly.go` did not supply base context to orchestrator adapter.

### Implemented design

1. Pure prompt builders in `internal/app/orchestrator_prompt.go`:
   - `orchestratorSystemPrompt(coordinatorPromptSpec)` renders `hub_orchestrator` with `Coordinator`/`Role`, `Roles` roster (`- role: summary`), `Instructions` (`roleInstructions`: inline `Prompt` → `<promptDir>/orchestrate/roles/<role>.md` → empty), then appends base context (`buildOrchestratorBaseContext` or adapter's `SetBasePromptBuilder` function, default `<workspace_scope>` when unwired). If a user override of `hub_orchestrator.md` omits `{{.Instructions}}`, instructions are appended explicitly so a role prompt is never silently dropped.
   - `specialistSystemPrompt` extended with `RoleFocus` (`defaultRoleFocus(role)` canonical role focus; no literal `"go test"` in coder focus) rendered BEFORE `{{with .Instructions}}...{{end}}` which stays last in `hub_specialist.md` so `assertAppendedAfterBase` prefix invariant holds. `agentConfig` appends base context after specialist instructions (order: role contract + focus + handoff → role prompt → project/tool/workdir context).
   - `buildOrchestratorBaseContext(subs)` includes `<tool_usage>` (`buildToolUsageSection`), `<project_context>` (`renderContextFiles(subs.contextFiles)`), and `<workspace_scope>` (`subs.projectDir`); deliberately excludes `modeSystemPrompt` (interactive coder persona). Wired via `s.orchAdapter.SetBasePromptBuilder` in `internal/app/subsystems_assembly.go`; computed once per `agentConfig` (agent creation) so system prompt is byte-identical across turns.
2. Tool policy (`toolsForRole` + `ExactAllowedTools`):
   - `toolsForRole(allowed, poolTools, isCoordinator)` returns read-only pool intersection (`glob`, `grep`, `lsp`, `read`, `read_media_file`, `search`, `smartsearch`, `webfetch` present in pool) for coordinator default; explicit `allowed_tools` honored verbatim; specialists keep `AllowedTools` semantics (`nil` = all pool tools).
   - `multiagent.AgentConfig.ExactAllowedTools` (new, generic) + `baseToolsForConfig` ensure `AllowedTools: []string{}` with `ExactAllowedTools: true` yields ZERO pool tools rather than falling into `len(allowed)==0 → all pool tools`.
   - `coordinatorHandleTools` in `newHandle` attaches `delegate`/`rework`/`ask_user` ONLY to coordinator (with dedupe by tool name so reuse never duplicates) carrying `RoleSummaries`. Specialists never receive `delegate`/`rework`.
   - `delegateRoles` excludes coordinator role, sorted deterministically.
3. Plan/test adjustments discovered during testing:
   - Updated `TestRuntimeAgentFactory_CapitalizedRoleKeys` (`orchestrator_adapter_case_test.go`) which pinned the old buggy `orch.SystemPrompt == ""` behavior, in addition to the two assertions in `orchestrator_adapter_specialist_prompt_test.go` listed in the plan.
   - Coordinator roster summaries intentionally include the first line of specialist role prompts as role descriptions (so coordinator knows tester runs tests, etc.); tests assert specialist instructions are not adopted as coordinator's own instructions rather than forbidding summary words in roster lines.

### B4 tests & validation

- `internal/app/orchestrator_wire_prompt_test.go` converted from `t.Logf` probe to hard wire assertions on `ctx.SystemPrompt` and `ctx.Tools`:
  - Coordinator wire prompt contains custom `ORCH CUSTOM PROMPT` in coordinator instructions section, workflow stages, handoff `STATUS:` contract, roster, base context, and NOT pool's 54-char fallback; tools contain `delegate`/`rework`/`ask_user`/`read`/`search` exactly once and exclude `bash`/`edit`/`write`.
  - Executor wire prompt contains `"executor"`, role focus, `EXEC CUSTOM ROLE PROMPT` after handoff contract and before base context, handoff `STATUS:` contract, base context; tools include `bash`/`edit`/`write`/`read`/`search` and exclude `delegate`/`rework`.
- `internal/app/orchestrator_prompt_policy_test.go`: `toolsForRole` table, `coordinatorHandleTools` dedupe + sorted `Available roles:` descriptions, role-file fallback and `hub_orchestrator.md` override without `.Instructions` placeholder, coder focus/handoff, `buildOrchestratorBaseContext`, deterministic `Schema().Description` with nil summaries.
- `multiagent/agent_pool_exact_tools_test.go`: `ExactAllowedTools` semantics on `CreateEphemeralAgent`.

---

## B5 — Hub lacks real workflow stages and handoff information-passing contract

### Original item (as tracked in `bugs.md`)

- Observed: prompts gave generic "coordinate specialists" text, no roster descriptions, no planning/review/rework workflow, no required specialist output format, no briefing guidance. User: "Orchestrator should provide an actual workflow - eg: hub does not define how roles are working - eg: Who take request/plan/... Framework should help model - part of prompt *must* include information on how a model can pass information".

### Implemented design

1. `prompts/orchestrate/hub_orchestrator.md` rewritten as coordinator **SYSTEM** prompt:
   - Tools (`delegate`/`rework` async return-immediately/end-turn; `ask_user` for blocking ambiguity; read-only inspection only, no self-editing).
   - Roster (`{{.Roles}}`) and context-isolation explanation (specialists see only their specialist system prompt and delegated task/feedback).
   - Six explicit workflow stages with owners: intake/clarification (coordinator) → plan (coordinator or `planner` when present) → implementation (delegate to `executor`/`coder`/domain role, never self-implement) → review (delegate to `reviewer` when present, else read-only self-review labelled as self-review) → bounded `rework` loop (max 3 rounds per issue, then report honestly) → final synthesis (no tool calls, exact paths, only actually reported/verified commands, remaining issues).
   - Preserves `TestLoadOrchestratePrompt_HubAntiFinalizeNudge` literal `"do not finalize while required sub-tasks remain"`.
   - Handoff contract: `delegate`/`rework` brief fields (Goal, Context/findings with exact file paths, Scope/constraints, Deliverables, Verification); parallel `delegate` only on different roles per round; `STATUS: PASS`/`ISSUES`/`BLOCKED` reading with documented `APPROVE`≡`PASS` and `CHANGES_REQUESTED`≡`ISSUES` synonyms; handling of missing status/incomplete reports.
2. `prompts/orchestrate/hub_objective.md` (new): user kickoff turn with `Current objective: {{.Objective}}`, specialist roster, and immediate coordination directive. `Runtime.renderRolePrompt` hub coordinator branch renders `hub_objective` (falls back to raw objective if unavailable) instead of rendering `hub_orchestrator` again.
3. `prompts/orchestrate/hub_specialist.md`: `{{.RoleFocus}}` + `## Handoff report contract` (`STATUS: PASS|ISSUES|BLOCKED` with `APPROVE`/`CHANGES_REQUESTED` synonyms documented; five required labels Summary / Files / Verification / Issues / Next steps; write for coordinator seeing only final message; `INCOMPLETE:` and `BLOCKED` honesty; address every rework point) before `.Instructions` kept last.
4. `prompts/orchestrate/hub_continuation.md` updated for `STATUS:`-driven next actions, bounded rework (3 rounds), complete feedback lists, parallel-role constraint, honest final synthesis; `buildSpecialistResultsPrompt` passes `Coordinator` and `Roles` and keeps `"Specialist outputs:"` marker in both template section and inline fallback. `Runtime` also routes coordinator acquire/render/steering/events/resume/`managedRoles`/`runHub` presence through `coordinatorRole()` (currently `"orchestrator"`, generalized by B7).

### B5 tests & validation

- `core/orchestrator/hub_workflow_contract_test.go`:
  - `TestHubKickoffAndContinuationPrompts_WorkflowAndRoster`: kickoff renders objective + roster summaries without duplicating system workflow and without `"Specialist outputs:"`; continuation contains `"Specialist outputs:"`, objective, `STATUS: ISSUES` report, `STATUS: PASS` guidance, `rework`, `3 rounds`.
  - `TestHubWorkflow_DelegateReviewReworkSynthesize`: full 4-turn hub run with fake handles — coordinator delegates implementation (`PASS`) → delegates review (`ISSUES`) → `rework`s executor (`PASS`) → emits final summary with no tool calls. Asserts turn count, continuation markers, executor brief/rework inputs, context isolation (reviewer input never contains executor's internal report text), ordered `EventAgentFinished` sequence ending with final summary, and `MessageFor("orchestrator")`. Existing `runtime_synthesis_test.go`, `delegate_test.go`, `runtime_conversation_test.go` pass unchanged.

### Validation runs executed

- `go test -count=1 -race -timeout 120s ./internal/app -run 'WirePrompt|Orchestrator|Specialist|ToolsForRole|CoordinatorHandleTools|DelegationToolDescriptions'` → `ok` (3.75s).
- `go test -count=1 -race -timeout 120s ./prompts ./core/orchestrator ./multiagent` → `ok` all (`1.11s`, `3.90s`, `5.19s`).
- `go test -count=1 -race -timeout 300s ./internal/app ./core/commands` → `core/commands` `ok` (`9.47s`), initial `internal/app` run caught the two stale `SystemPrompt == ""` assertions above, fixed; re-run `go test -count=1 -race -timeout 300s ./internal/app` → `ok` (`59.62s`).
- `go vet ./internal/app ./core/orchestrator ./multiagent ./prompts` → clean (exit 0).
- `gocyclo -over 12` on modified Go files → clean (exit 0).
- `gocognit -over 15` on modified Go files → single warning `runOrchestratorLoop` cognitive 18 at `core/orchestrator/runtime_loop.go:17`; verified identical score **18** on `HEAD:core/orchestrator/runtime_loop.go` (pre-existing branch count, unchanged by B4/B5 — only literal string `"orchestrator"` replaced with local `coord := r.coordinatorRole()`).
