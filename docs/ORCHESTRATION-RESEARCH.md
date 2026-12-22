# Orchestration Research and Design Decisions

Status: research complete (before implementation on `feat/orchestration-overhaul`).
Date: 2026-12-23.

This document records the external baseline review, empirical probes against Goa's
current implementation, which ideas were validated or rejected for Goa, and the
concrete design adopted for the orchestration overhaul.

## 1. Baseline Review

### 1.1 OpenCode (`../opencode`)

Sources reviewed:
- `packages/core/src/v1/config/agent.ts` and `packages/schema/src/agent.ts`
- `packages/core/src/plugin/agent.ts`
- `packages/core/src/tool/plugin/subagent.ts`, `subagent-completion.ts`,
  `subagent-report.ts`, `subagent-job.ts`

Findings:
- An agent definition combines `model`, `variant` (thinking level), `prompt`,
  `instructions`, `tools` / permission rules, `description`, and `mode`
  (`"primary" | "subagent" | "all"`).
- `mode: "primary"` agents (`default` = `build`) receive user requests directly;
  `mode: "subagent"` agents (`general`, `explore`) are delegate-only. Selecting a
  `primary`-only agent as a subagent is refused.
- Built-in `explore` is read-only by policy: `deny *` then explicit allow for
  `grep`, `glob`, `read`, `shell`, `webfetch`; prompt says it must not create or
  modify files and must return absolute paths.
- Subagent tool input: `agent`, `description` (3–5 word label), `prompt` (task),
  optional `model` ("NEVER set unless user explicitly asks"), optional
  `sessionID` to continue an existing child session owned by this parent.
- Spawn model precedence: override → agent model → parent model. Persistent
  reasoning variant is stripped when inheriting parent model.
- Async spawn result tells parent explicitly: `"DO NOT sleep, poll, proactively
  check on its progress, or duplicate this subagent's work."`
- Tool descriptions are extended dynamically with `"Available subagents:"`
  (`id: description`, filtered by mode/hidden/permissions, sorted alphabetically).
- Completion reporting distinguishes `{type:"succeeded"}`, `{type:"failed",
  error:{message}}`, and `{type:"interrupted", reason:"user"|"shutdown"}`. Failed
  and interrupted results report immediately; only succeeded results are held.
- Cancellation propagates down the execution tree (`execution.interrupt(id)`,
  `stopTree`).

### 1.2 Kimi Code (`../kimi-code`)

Sources reviewed:
- `packages/agent-core-v2/src/features/subagent/tools/agent/agent.md`
- `packages/agent-core-v2/src/features/subagent/tools/agent/agent.ts`,
  `agentTool.ts`
- `packages/agent-core-v2/src/features/swarm/tools/agent-swarm/agent-swarm.md`
- `.agents/skills/swarm/SKILL.md`

Findings:
- Briefing discipline: brief a subagent like a colleague who just walked into the
  room — state the goal, what is already known, exact paths/commands; do not
  delegate understanding; once delegated, do not redo the subagent's work in
  parallel; prefer `resume` for continuing prior work.
- Fresh agents start cold and only see their prompt (not parent history); their
  final report is visible only to the parent, which must synthesize for the user.
- Tool params: `prompt`, `description` (3–5 words), `subagent_type`, `resume`,
  `run_in_background`, `model` (`resume` mutually exclusive with `subagent_type`
  and `model`). Dynamic description lists `"Available agent types"` with each
  profile's description and active tools.
- Cancellation and failure reporting: tool `signal` aborts child controller.
  Status values include `completed`, `killed`, `failed`, `timed_out`. Partial
  output is labelled explicitly (`[partial output] The subagent did not finish
  this run... incomplete and unverified`), and user interruption produces
  `The subagent was stopped before it finished by user.`
- Swarm (`AgentSwarm` + swarm skill):
  - Template `{{item}}` + distinct `items` (or `resume_agent_ids`); at least two
    items unless pure resume.
  - Staged workflow: clarify task → parallel work → synthesize → report, with
    completion criteria and deliverables written first.
  - Concurrent writers use separate worktrees/directories to avoid collisions.
  - Structured verdicts `PASS` / `ISSUES` / `BLOCKED` with evidence; `ISSUES`
    lists every provable issue, not just the first; dropped agents are recorded
    as gaps, never as passes.

### 1.3 Mistral Vibe (`../mistral-vibe`)

Sources reviewed:
- `vibe/core/agents/models.py`, `vibe/agents.py`
- `vibe/core/config/layers/agent_profile.py`
- `vibe/core/tools/builtins/task.py`

Findings:
- `AgentProfile` separates `name`, `description`, `instructions`,
  `agent_type` (`AGENT` vs `SUBAGENT`), `safety` (`SAFE`, `NEUTRAL`,
  `DESTRUCTIVE`, `SMART`, `YOLO`), `overrides` (including per-profile `thinking`).
- Explicit separation of concerns in `AgentManager`: "The agent says what the
  session is (instructions, model, tools); the policy says which tool calls run
  without asking." Approval policy is configured independently of agent role.
- `SUBAGENT` profiles cannot be selected as the main session agent.
- Built-in `explore` subagent has `safety: SAFE` and `enabled_tools:
  ["grep", "read_file", "skill"]`.
- Profile overrides cannot escalate permissions above lower config layers and
  cannot override protected base URL fields (credential-exfiltration guard).
- `task` tool allowlist defaults to `["explore"]` (read-only default subagent);
  result carries `{response, turns_used, completed}` and parent summarizes it.

### 1.4 Pi (`../pi`)

Sources reviewed:
- `packages/coding-agent/examples/extensions/subagent/README.md`, `agents.ts`,
  `index.ts`, `agents/*.md` (`scout.md`, `planner.md`, `worker.md`, `reviewer.md`),
  `prompts/*.md` (`implement`, `scout-and-plan`, `implement-and-review`)
- `apps/roam/plugins/subagents/tool.ts`, `tool-gate.ts`

Findings:
- Agent = Markdown body (system prompt) + YAML frontmatter `{name, description,
  tools, model}`. Project agents come from `.pi/agents/*.md` and require trust by
  default because repo-controlled prompts execute with tools.
- Model omitted → inherits dispatching session's active model **and** thinking
  level. System prompt is appended to pi's base system prompt
  (`--append-system-prompt`), never replacing base context.
- Modes: single `{agent, task}`, parallel `{tasks}` (bounded concurrency, output
  cap), chain `{chain}` passing `{previous}` output into the next step and stopping
  at the first failing step with its name.
- Abort: Ctrl+C → SIGTERM → SIGKILL after 5s escalation; partial details, usage,
  and stderr are preserved; non-zero exit / signal / `stopReason:"error"` surface
  explicit diagnostics.
- Agent output contracts (why Pi workflows compose cleanly):
  - `scout`: files retrieved with line ranges, key code/types/functions,
    architecture, start-here pointers — written for a reader that has NOT seen
    the files.
  - `planner`: no edits; `Goal`, numbered file-specific `Plan`, `Files to Modify`,
    `New Files`, `Risks` — "The worker agent will execute it verbatim".
  - `worker`: `Completed`, `Files Changed`, `Notes` with exact paths/functions.
  - `reviewer`: read-only `git diff/log/show`; `Files Reviewed`,
    `Critical (must fix)` with `file.ts:42`, `Warnings (should fix)`,
    `Suggestions`, `Summary`.
- Workflow presets encode real pipelines: `scout → planner → worker` and
  `worker → reviewer → worker` (rework applying reviewer feedback via `{previous}`).
- Runtime tool gating (`gatedTool`) re-checks permission at execution time, not
  only when building schemas.

## 2. Empirical Probes Against Goa (before fix)

Two Go probes were written and run on the unmodified orchestration runtime
(`internal/app/orchestrator_wire_prompt_test.go`,
`internal/app/orchestrator_escape_probe_test.go`).

### 2.1 Wire prompt and tool probe (`TestWirePromptProbe_OrchestratorAndRolePrompts`)

Observed on wire `Stream` context:
- Orchestrator `SystemPrompt` (54 chars): `"You are a orchestrator agent. Be concise and thorough."`
  - `hub_orchestrator.md` was NOT sent at all.
  - Role `Prompt` on `orchestrator` was ignored (specialist prompt path returned `""`).
- Orchestrator wire tools: `[ask_user bash delegate edit read rework search write]`
  - Orchestrator has full mutating tools (`bash`, `edit`, `write`).
  - Combined with missing coordinator prompt and fanout fallback for role-case
    mismatches, this directly explains "Orchestrator seems to execute the complete work".
- Executor `SystemPrompt` (601 chars): only `hub_specialist` boilerplate plus inline
  `EXEC CUSTOM ROLE PROMPT`.
  - No `<project_context>` (AGENTS.md), no `<tool_usage>` rules, no base role focus.
- Executor wire tools: `[bash edit read search write]`.

### 2.2 Escape / cancellation probe (`TestEscapeProbe`)

- Plain hub run + `SendKey("escape")`: stops run (passes).
- Hub run with completion popup open + `SendKey("escape")`: FAILS — completion
  popup swallows `Esc` (`clearCompletion`) and never reaches run cancellation.
- Pipeline run + `rt.Cancel()`: FAILS — `Runtime.Run` dispatches `runPipeline(ctx, ...)`
  with the outer context instead of derived `runCtx`, so `r.cancel()` never cancels
  pipeline stages.

### 2.3 Run-log evidence (`eager.cat` crash)

From `.goa/orchestrator/run-1797980343767844000-88d5eb77/events.jsonl` and user
config (`~/.goa/config.yaml` template `normal` with roles `Orchestrator` and
`Executor` capitalized):
- `run_started` topology `hub`, then `Executor` failed with
  `MissingSessionID` (`Request is missing x-opencode-session`) from OpenCode.
- `Orchestrator` ran with 43 tool calls as a fanout worker instead of coordinating.
  Root cause chain:
  1. Role names are case-sensitive in config and lookups; `Roles["orchestrator"]`
     missed key `"Orchestrator"`.
  2. `runHub` saw no `"orchestrator"` key and silently fell back to `runFanout`,
     running `Orchestrator` as a worker that did the whole task itself.
  3. Ephemeral child agents left `opts.SessionID` empty; OpenCode provider only
     sets `x-opencode-session` when session ID is non-empty.
  4. `emitAgentFinished` printed `■ Executor crashed` without `p["error"]`, hiding
     `MissingSessionID`; failed delegation text was not recorded for the hub loop.

## 3. Ideas Validated vs Rejected for Goa

Validated (adopted):
1. Primary/request-receiving role distinct from delegate-only subagent roles
   (OpenCode `primary` vs `subagent`, Vibe `AGENT` vs `SUBAGENT`), configurable as
   `entry_role` per template (default `orchestrator`).
2. Role = prompt + model/provider + thinking + tools. Role prompts must reach the
   model's **system** prompt, appended to base context, never silently dropped
   (Pi `--append-system-prompt` lesson; Mistral `instructions`; OpenCode `prompt`).
   Static system prompt per agent instance keeps Hard Rule 7 cache prefixes
   append-only; objective and specialist reports go in user turns.
3. Coordinator default tool policy is read-only inspection + `delegate` /
   `rework` / `ask_user` (OpenCode `explore` and Vibe `SAFE` `explore` precedent).
   Explicit `allowed_tools` overrides the default so users retain full control.
4. Explicit handoff contract in prompts and task briefs: coordinator briefs like a
   colleague (goal, context already gathered, exact paths, deliverable, verification
   expectations); specialists return structured reports with verdict status,
   files/symbols touched, evidence, and open issues; coordinator synthesizes for
   user and drives rework loops (`worker → reviewer → worker` as in Pi).
5. Role roster / descriptions visible to coordinator in prompt and delegation
   tool descriptions (OpenCode `"Available subagents:"`, Kimi `"Available agent
   types"`).
6. Cancellation propagation on derived `runCtx` to all topologies including
   pipeline, with distinct `cancelled` vs `crashed` outcomes (OpenCode
   `interrupted` vs `failed`, Kimi `killed` vs `failed`). Partial work is never
   silently treated as success.
7. Session-scoped `SessionID` fallback on every agent stream and compaction
   request so OpenCode and session-affinity providers always receive a stable
   per-agent session header without sharing IDs across distinct contexts.

Rejected / adapted (not copied verbatim):
- Spawning unlimited fresh child sessions per task with `sessionID` resume params
  (OpenCode/Kimi model): Goa's bounded `AgentPool` already reuses role-bound agent
  instances and `rework` continues a role's existing conversation. Rebuilding pool
  identity around OpenCode session IDs is unnecessary churn; instead we keep
  pooled handles, make `rework` semantics clear in prompts, and only delegate to
  distinct roles in parallel within one round (since `MessageFor(role)` retains the
  latest message per role).
- Subprocess-per-subagent model with SIGTERM/SIGKILL escalation (Pi): Goa runs
  in-process agents over cancellable `context.Context`. Context cancellation plus
  proper `cancelled` outcome reporting fits Go's architecture.
- Injecting coder mode prompt (`Implement features per plan`) into every subagent:
  rejected because it biases reviewer/coordinator/planner roles toward coding.
  Base subagent context includes `<project_context>` (AGENTS.md), `<tool_usage>`,
  and working-directory scope only.
- Embedding built-in `default` template directly into `config.Orchestrator.Templates`
  map: rejected because map merge semantics would resurrect a deleted user key on
  the next config load. Instead exposed via pure `config.EffectiveOrchestratorTemplates`
  (user definition of `templates.default` overrides built-in cleanly; otherwise
  built-in is non-deletable in pickers).

## 4. Adopted Design Summary

- **Direct usage vs management**:
  - `/orchestrate` and `/orchestrator` (new alias): bare interactive invocation
    goes straight to template picker → objective input → run, passing the main
    session model for roles bound to `model: main` (built-in default template).
  - `/orchestrate:manage` (and `/orchestrate manage`): management menu for new run,
    templates & roles editor, resume, list, delete runs, browser, steer.
  - Existing typed subcommands and path forms (`:template:<id>`, `:new:...`,
    `:resume:...`, `:steer:...`) remain parsed and tested.
- **Built-in `default` template**: hub topology with `orchestrator` (coordinator),
  `executor` (implementer), `reviewer` (read-only review with verdict), all with
  explicit role prompts and `model: main` so they inherit the user's active model
  unless overridden. Works out of the box and is overridable via
  `orchestrator.templates.default`.
- **Coordinator resolution**: `coordinatorRole` = canonical `entry_role` when set
  and present in template roles (hub topology), otherwise `"orchestrator"`.
  Case-insensitive role names are normalized to lowercase everywhere (`Roles`
  map keys, pool handles, delegate targets, last-message index); case-colliding
  role keys are rejected at config/template validation.
- **Prompt composition**:
  - Coordinator system prompt = `hub_orchestrator` (workflow stages, delegation
    rules, handoff contract, final synthesis rules) + role instructions (`prompt`
    inline or `<promptDir>/orchestrate/roles/<role>.md`) + base project/tool context.
  - Specialist system prompt = `hub_specialist` (role contract + built-in role focus
    for known roles like `executor`/`coder`, `reviewer`, `planner`, `tester`,
    handoff output format) + custom instructions (`prompt` / role file) + base
    project/tool context. Base prefix and custom instruction placement preserve
    append-only cache stability and existing test invariants.
- **Handoff & workflow stages**: intake & plan (coordinator, optionally delegating
  investigation/planning to a `planner` role when present) → delegate implementation
  to executor/implementer role with self-contained brief → delegate review to
  reviewer role with explicit `APPROVE` / `CHANGES_REQUESTED` verdict contract →
  `rework` with concrete reviewer feedback on `CHANGES_REQUESTED` (bounded rounds)
  → final synthesis that reports what changed, evidence, and unresolved issues.
- **User-visible surfaces fixed alongside workflow**:
  - ESC always cancels active run even when completion popup is open; confirmation
    flash shown; pipeline honors `rt.Cancel()`.
  - Browser overlay draws self-contained aligned box (`┌┬┐` / `├┼┤` / `└┴┘`) with
    padded panes, in-box footer, ANSI/rune-safe width math.
  - Template pickers honor `+` add and `-` delete (`__add__` / `__delete__<id>`)
    with confirmation, and mark sentinel/built-in rows non-deletable.
  - Autocomplete proposes only real templates (`template:<id>`), never bare
    `template:` placeholders or `::` double separators.
  - Orchestrator footer keeps top location/branch line, places work spinner next
    to role label, right-aligns `(provider) model • level` and per-provider quota
    using full terminal width, refreshed via non-blocking plugin bridge renders.
