<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Teams of Agents

Teams bundle a main model binding, optional reviewer and worker members, a
review policy, delegation policy, defaults, and an optional ordered workflow
into one named, reusable unit under `teams.definitions.<name>` in config. A
team can be activated for the interactive session (`/team`, `teams.active`,
`/config → Teams → Active team`), applied temporarily as a goal-scoped overlay
when a goal carries a `team` binding, or run as an ordered workflow with
`/team run <name> <task>`.

- Model-facing configuration how-to (outside any repository, no UI or source
  needed): read `goa://CONFIGURATION` section `Model self-service configuration`
  (`Recipe 5: Teams (teams)` and `Example providers and models (fixture for recipes)`).
- Tool-level availability and schema details: `goa://TOOLS` (`delegate_to`,
  `request_review`, `agent`, `agent_swarm`, `goa`).
- Slash command summary: `goa://COMMANDS` (`### /team`).

## 1. Terms

| Term | Meaning |
|------|---------|
| **Team** | A named `TeamDefinition` in `teams.definitions` (config map key). |
| **Member** | A model binding: `model` (required `models[].id`), optional `provider` (`providers[].id`), `mode`, `thinking_level`, and `role` (`main`, `reviewer`, or `worker`). |
| **Main member** | The single member with role `main`. Drives the interactive session model/mode/thinking while the team is active; not registered as a pool role by activation. |
| **Reviewer member** | A member with role `reviewer`. Reviewers participate in review rounds (`def.Reviewers()`). The first reviewer in `ResolvedMembers()` order (sorted by member name) is also registered in the agent pool under the `companion` alias. |
| **Worker member** | A member with role `worker` (empty `role` in `members:` normalizes to `worker`). Pool-registered under its member name for delegation and workflow stages; does not drive session turns or review rounds. |
| **Review policy** | `off`, `agent`, `framework`, or `gated`. |
| **Quorum** | `all` (default) or `any` — combines reviewer verdicts in a quorum round. |
| **Session active team** | The team applied at session level (`TeamManager.Active()`). |
| **Goal overlay team** | A team applied on top of the session team for the duration of a team-bound goal (`TeamManager.OverlayTeam()`). |
| **Effective team** | `OverlayTeam()` when non-empty, else `Active()` (`TeamManager.EffectiveTeam()`); this is what governs review, delegation, and footer badge. |

## 2. Definitions and invariants

1. **Teams are configuration applied to existing subsystems.** No new agent
   class is introduced: activation switches the session model/mode/thinking
   through session-only setters, registers non-main members in the existing
   `multiagent.AgentPool`, and applies the review policy on the foreground
   orchestrator (`WorkflowAgentDriven`, `WorkflowCompanionMinor`,
   `WorkflowCompanionGated`, `WorkflowInactive`).
2. **Session overrides are non-persisting.** Activation, goal overlays, and
   deactivation do not write `active_model`, `active_provider`,
   `multi_agent.*` or agent-driven flags to user YAML or session state.
   `TeamManager` calls `SuppressModelPersistence(true)` on the session
   controller while any team/overlay is active so model switches do not leak
   into saved `active_model`/`active_provider`. Persistence of `teams.active`
   itself is an explicit separate step (`persistActiveTeam` in
   `core/commands/team.go`), never done by `TeamManager.Activate` itself.
3. **Activation starts no turn and touches no history.** Activating or
   switching a team does not call `Run`, does not append a user message, and
   does not call `SetHistory`. Review instructions are appended to the system
   prompt (`InjectCompanionReview` → `SetSystemPrompt`), and all conversation
   history growth is strictly append-only (Hard Rule 7). Cache/session IDs are
   never rotated by team activation or review.
4. **Snapshot and restore.** Every application captures a `sessionSnapshot`
   before mutating state and restores it on switch, overlay removal, or
   deactivation (see §4.2). Model persistence suppression follows the
   remaining team state: re-enabled only once neither a session team nor an
   overlay snapshot remains.
5. **Goal bindings and queue items are durable.** A goal's `Team` field is
   stored on the goal record and queue items (`json:"team,omitempty"` in
   `core/goal/model.go`) so queueing, promotion, and restart preserve it.

## 3. Configuration schema

Top-level `teams` section follows the normal config cascade
(embedded → home `<home>/.goa/config.yaml` → project `<project>/.goa/config.yaml`
→ local `<project>/.goa/config.local.yaml` → env → flags).

```yaml
teams:
  active: qa-team                 # optional; must name a definition in teams.definitions

  definitions:
    # Two-model shorthand:
    pair-shorthand:
      description: Main coder plus companion reviewer
      main:                       # normalizes to member name "main", role "main"
        model: main-model         # required: an ID from models: (models[].id)
        provider: local           # optional: a providers[].id; empty inherits model provider
        mode: coder               # optional major mode; empty inherits current mode
        thinking_level: medium    # optional: off|minimal|low|medium|high|xhigh (lowercase)
      companion:                  # normalizes to member name "companion", role "reviewer"
        model: review-model
        provider: local
        mode: reviewer
        thinking_level: high
      review: agent               # off | agent | framework | gated ("" defaults per §3.1)
      delegation: agent           # agent | off ("" = agent)
      defaults:
        autonomy: ""              # "" | yolo | confirm | review | solo
        turn_budget: 0            # >= 0; 0 inherits goals.default_turn_budget

    # Canonical N-member form (cannot be mixed with main:/companion: in the same definition):
    qa-team:
      description: Example QA team
      members:
        lead:
          model: main-model
          provider: local
          thinking_level: medium
          role: main
        critic:
          model: review-model
          provider: local
          thinking_level: high
          role: reviewer
        helper:
          model: fast-model
          role: worker            # optional in YAML ("" -> worker in members map)
      review: gated
      review_gates:
        triggers: [turn_end, goal_complete]
        quorum: all               # "" or all | any ("" -> all)
      delegation: agent           # "" | agent | off
      workflow:
        - member: lead
          prompt: "Implement the task: {{.UserInput}}"
        - member: critic
          prompt: "Review the work for: {{.UserInput}}"
          loop_back_to: lead      # must be an earlier stage's MEMBER name
          max_iterations: 2       # back-edge may fire at most max(0, max_iterations) times
      defaults:
        autonomy: confirm
        turn_budget: 0
```

### Normalization and merge rules

- `ResolvedMembers()` normalizes a definition:
  - `main: {...}` → member name `main`, role forced to `main`.
  - `companion: {...}` → member name `companion`, role forced to `reviewer`.
  - `members:` entries keep their map key as member name; empty `role` defaults
    to `worker`. Output list is sorted by member name (deterministic order for
    `Reviewers()`, `Workers()`, and pool application).
  - Setting both non-empty `members:` and `main:`/`companion:` in one team
    fails: `cannot mix 'members' with 'main'/'companion' shorthand`.
- `TeamMember` fields are exactly: `model` (required), `provider`,
  `mode`, `thinking_level`, `role`. There is **no** `prompt` field on
  `TeamMember` — member-specific prompts belong on `workflow` stages
  (`prompt`) or custom `mode` definitions.
- **Layer merge (`mergeTeams`, `config/teams.go`)**:
  - `teams.definitions` merges **by team name with whole-definition
    replacement**: a higher-priority layer's definition for `foo` replaces the
    entire lower-layer `foo` definition (fields, members, gates, and workflow
    are **not** merged field-by-field across layers).
  - `teams.active` from a higher layer wins when non-empty.
  - On persistence, `adjustPlanLayer` treats `teams.definitions.<name>` as a
    whole map entry: `goa config set` / `/config:set` of a whole definition
    writes the complete candidate entry to the highest existing layer
    containing that path (else default layer `home`).
  - `teams.active` default persist layer is `local`
    (`<project>/.goa/config.local.yaml`, via `PersistLayerForKey` and
    `/team` commands). Setting `teams.active` to `""` (or removing it) removes
    the local override (`Remove: true` plan) rather than writing `active: ""`.
- **Default accessors**:
  - `EffectiveReview()`: `review` if non-empty; else `"agent"` when at least one
    reviewer member exists; else `""` (treated as off at runtime, while an
    explicit `review: off` is required for a valid no-reviewer policy value —
    see §3.5).
  - `EffectiveQuorum()`: `review_gates.quorum` if non-empty, else `"all"`.
  - `EffectiveDelegation()`: `delegation` if non-empty, else `"agent"`.

### 3.1 Review policies

| Policy (`review`) | `TeamManager` / `teamReviewController.applyDefinition` effect at HEAD |
|---|---|
| `agent` | Sets `TeamReviewFunc` override on `request_review` **iff** the team has reviewers (`len(def.Reviewers()) > 0`), else `nil`. Sets `WorkflowAgentDriven`, session-only `SetSessionAgentDrivenEnabled(true)`, `InjectCompanionReview(true)` (companion review prompt block appended to system prompt only when `request_review` is available per tool availability callback). Model `request_review` runs team quorum review over all `def.Reviewers()` member roles with `EffectiveQuorum()` and returns pure tool-result text (`Team review quorum approved (no changes requested).` on pass, or feedback on fail) with no `sendToMain`/bus duplicate. Note: session agent-driven `true` also makes `delegate_to`/`request_review` singleton availability reconcile on (unless `delegation: off` hides `delegate_to` availability). |
| `framework` | Clears `TeamReviewFunc` (`nil`), sets `WorkflowCompanionMinor`, session-only `SetSessionAgentDrivenEnabled(false)`, `InjectCompanionReview(false)`. Framework minor review runs via pool `companion` role after main turns (`AfterMainTurn` / `RunPostTurn` on `WorkflowCompanionMinor` only). Model `request_review` is not needed for framework reviews (if enabled/loaded it uses default non-quorum single-companion path). With multiple reviewers, the pool `companion` role is aliased to the first reviewer member; `framework` minor review runs on that pool `companion` role — use `agent` or `gated` for multi-reviewer quorum fan-out. |
| `gated` | Clears `TeamReviewFunc` (`nil` — model's `request_review` keeps default non-quorum behavior if enabled), builds `multiagent.ReviewGate` with `Triggers` (`["turn_end"]` default when empty), `Quorum` (`EffectiveQuorum()`), `Reviewers` (all `def.Reviewers()` member names), internal `RunRoleReview` runner, and `Deliver` callback; seeds `SeedGitHEAD` when `file_commit` configured; sets `orch.SetReviewGate(gate)` and `WorkflowCompanionGated` (`ModeLabel()` `"gated"`; `/companion` status shows `enabled (gated: <triggers>)`), session-only `SetSessionAgentDrivenEnabled(false)`, `InjectCompanionReview(false)`. `AfterMainTurn` and `RunPostTurn` minor review **never** run on `gated`. |
| `off` | Clears `TeamReviewFunc` (`nil`), `WorkflowInactive`, session-only `SetSessionAgentDrivenEnabled(false)`, `InjectCompanionReview(false)`. Members (including any worker members) remain pool-registered under their member names and usable in workflows and `delegate_to` (unless `delegation: off`). |

### 3.2 Gated review triggers

`review_gates.triggers` applies to `review: gated` and must be non-empty when
`review` is `gated` (validation). Known triggers and exact firing rules:

| Trigger | Fires when | Sync vs async & delivery |
|---|---|---|
| `turn_end` | Every completed, uncancelled main-agent turn boundary (`finalizeTurn` after `RunPostTurn`, skipping cancelled `EventEnd` or cancelled turn context). Includes **both** interactive main turns and goal continuation turns, **even when no files were edited** (not edit-gated). | Async via `HandleSignal` on session `am.ReviewContext()`. On `REQUEST_CHANGES` delivers feedback to main via `DeliverReviewFeedback` (see §6.4). |
| `goal_turn` | Turn boundary where `TurnReviewEvent.GoalTurn == true` (set by `core.WithGoalTurnContext(ctx, true)` only on `GoalDriver.runTurn` goal-driver turns) with fresh `TurnIndex`. Interactive non-goal turns never have `GoalTurn == true`. | Async `HandleSignal`; same dedupe and delivery as `turn_end`. |
| `file_commit` | Turn boundary (`KindTurnBoundary`) where `sig.FileEdited` **or** (`sig.GitHEAD != "" && sig.GitHEAD != lastGitHEAD`), with `TurnIndex` dedupe. `FileEdited` = at least one successful (non-error) `write` or `edit` tool result in the turn. `GitHEAD` comes from `git -C <projectDir> rev-parse HEAD` with a **2s timeout** at turn boundary only (`""` on error/non-git directory; no background polling). `SeedGitHEAD` at gate install prevents pre-existing HEAD from firing on turn 1; `lastGitHEAD` updates on claim. When `GitHEAD` is `""` (non-git dir), `FileEdited` alone still triggers. | Async `HandleSignal`; part of `KindTurnBoundary` dedupe. |
| `goal_complete` | Synchronous pre-done-gate review inside `GoalMode.RequestComplete` (`core/goal/gate.go`, `preCompleteTeamReview`) **before** `beginCompletion` / done-gate challenge, only for `GoalActorModel` with non-blank completion reason on an active goal. Requires `goal_complete` in `gate.Triggers`. | **Synchronous and gating** (see §5.3). Never delivered as an `agentBus` turn. |
| `run_complete` | Fires from the `/team:run` workflow run-tracker finish callback (`SetWorkflowRunFinishedCallback` on `FinishWorkflowRun`) filtered to `runErr == nil` (**clean, non-cancelled, non-failed `/team:run` finishes only**), non-nil agent manager, and `run_complete` in `gate.Triggers`. Uses unique `RunID` `<team>-<atomic seq>` per completed run. | Async (`emitTeamRunCompleteSignal` on `am.ReviewContext()`). **Advisory only**: does **not** block, gate, or rewrite the workflow output. On `REQUEST_CHANGES` delivers feedback via `DeliverReviewFeedback`. Does **not** fire on orchestrator `/orchestrate` runs — it tracks `/team:run` team workflows. |

**Turn-boundary dedupe and concurrency guards (`multiagent/review_gate.go`):**
- `KindTurnBoundary` (`"turn_boundary"`) covers `turn_end`, `goal_turn`, and
  `file_commit` together: matching fresh turn-boundary triggers are claimed as
  a **set** and run **at most one quorum review round per turn**, never one
  round per matching trigger.
- `KindGoalComplete` (`"goal_complete"`) and `KindRunComplete` (`"run_complete"`)
  are distinct signal kinds and never double-fire on turn boundaries.
- Per-trigger `TurnIndex` dedupe (`lastTurnByTrigger[trig]`): a turn-boundary
  trigger fires only when `sig.TurnIndex > last` for that trigger.
- `inFlight` guard: `claimTriggers` under `g.mu` marks claimed triggers and
  sets `inFlight` **before** running a round; overlapping concurrent signals
  while a round is in flight are rejected (`ran == false`) and coalesce rather
  than queueing review storms. For `goal_complete`, busy coalescing returns
  pass-through `(true, "", nil)` so completion proceeds to the normal done-gate.
- Single static hook subscriptions: `wireTeamReviewRuntime` installs one
  `am.SetTurnReviewHook`, one `GoalMode.SetCompletionReviewFunc`, and one
  `SetWorkflowRunFinishedCallback` at startup, each reading
  `activeGatedReviewGate(subs)` (non-nil `ReviewGate()` only when foreground
  orchestrator mode is `WorkflowCompanionGated` and `ctx.Err() == nil`).
  Switching teams/policies repeatedly never stacks hook subscriptions.

### 3.3 Multi-reviewer quorum and verdict contract

All team quorum rounds (both `review: agent` model `request_review` override
and `review: gated` `ReviewGate` rounds) use
`multiagent.RunQuorumReview` + `RunRoleReview` + `AggregateQuorum`.

**Verdict marker (`prompts/team_review_quorum.md`):**
- `RunRoleReview` appends the embedded `LoadTeamReviewQuorumPrompt()` text to
  every reviewer prompt itself, so custom member mode prompts never omit the
  verdict contract.
- `ParseReviewVerdict(text)` inspects **only the last non-empty line**:
  after `strings.TrimSpace` it must `EqualFold` one of:
  - `VERDICT: APPROVE`
  - `VERDICT: REQUEST_CHANGES`
  (`PASS`/`FAIL` are **not** the marker tokens — always document/use `APPROVE`
  and `REQUEST_CHANGES`.) Earlier prose or code blocks mentioning verdicts are
  ignored because only the last non-empty line counts.

**Aggregation rules (`AggregateQuorum`):**
- Quorum normalization (`normalizeQuorum`): case-insensitive trimmed `"any"`
  → `"any"`; `""` or any unknown string → `"all"` (fail-safe default).
  YAML `Config.Validate()` is stricter: `review_gates.quorum` must be `""`,
  `all`, or `any` (`must be 'all' or 'any'`).
- A reviewer result is a **valid approve** iff
  `rv.Err == nil && !rv.MissingMarker && rv.Verdict == VerdictApprove`.
- **`all` (default)**: passes iff `len(results) > 0 && approved == len(results)`.
- **`any`**: passes iff `approved > 0`. On first valid approve,
  `RunQuorumReview` cancels **sibling reviewer child contexts** immediately to
  save latency/tokens (`context.WithCancel` child of parent `ctx`); the parent
  `ctx` itself is **not** cancelled (`ctx.Err()` stays nil), and `wg.Wait()`
  still joins every started goroutine before returning (zero goroutine leaks).
- **Fail-safe (NOT fail-open) on reviewer errors and missing markers**:
  a reviewer run error (`rv.Err != nil`) or unparseable/missing verdict marker
  (`rv.MissingMarker`) counts as **non-approve under both `all` and `any`**.
  A reviewer error never blocks an `any` round once another reviewer validly
  approves, but an all-error round fails closed (`Pass: false`) rather than
  passing open. `ReviewRoundResult.Err` is non-nil **only** for round-level
  parent context cancellation (`ctx.Err()`), never for individual reviewer
  errors.
- **Empty reviewers or nil runner**: `RunQuorumReview` returns
  `Pass: false, Feedback: "Team review requested changes: no reviewers available for review."`.

**Feedback formatting and cancellation semantics:**
- **On pass** (`pass == true`): returns `(true, "")` — **empty feedback**.
  Async gated paths deliver nothing to main on approve (silent approve);
  `review: agent` model `request_review` override returns the explicit string
  `"Team review quorum approved (no changes requested)."` as tool result.
- **On fail** (`pass == false`, `Err == nil`): feedback begins with header
  `"Team review requested changes (quorum: %s, %d/%d reviewers approved):\n"`
  followed by **non-approving reviewers only**, in deterministic definition
  order (`Results[i]` corresponds to `reviewers[i]` regardless of goroutine
  completion order), each under `\n### <reviewer>` (empty reviewer name falls
  back to `reviewer`):
  - `Reviewer error: <err>` line when `rv.Err != nil` (plus trimmed text if any),
  - `<name> gave no parseable verdict` line when `MissingMarker` (plus trimmed
    text if non-empty),
  - otherwise the trimmed reviewer `Text` with `REQUEST_CHANGES`.
- **Parent cancellation** (`ctx.Err() != nil` — user Esc, `StopSession`,
  `CancelTurn`): returns `ReviewRoundResult{Pass: false, Err: ctx.Err(), Results: ...}`.
  Cancellation is **never** a review rejection: `HandleSignal` skips delivery
  and `deliverGatedResult` delivers nothing when `ctx.Err() != nil` or
  `res.Err != nil`.

**How reviewers execute (`RunRoleReview`):**
- Uses pool roles of the team's reviewers (`rm.Name` member names, not a
  hardcoded `"companion"` — though first reviewer is also aliased as
  `companion` in the pool).
- Holds `pool.LockRoleRun(role)` across `pool.GetOrCreate(role)` and
  `runFreshRoleTurn` (`a.ResetLoopStop()` then `a.Run(ctx, fullPrompt)`) and
  `collectAgentOutput`, with per-role delegation ID minting/cleanup.
- **Never** calls `RequestReviewTool.Execute` and **never** calls `sendToMain`.
  Therefore internal `gated` rounds and team quorum fan-outs run **even when
  `tools.enabled.request_review` is `false`** or `RequestReviewTool.IsEnabled()`
  is false, and never recurse into `TeamReviewFunc`.

### 3.4 Worker members and delegation

- At activation (`applyPoolMembersLocked`), every **non-main** member
  (reviewers and workers) is registered in the agent pool under its **member
  name** (`pool.Evict(name)` then `pool.ApplyMember(name, ac)`). The first
  reviewer is additionally registered under pool role `"companion"` for
  backward compatibility with companion call sites. The `main` member is
  **not** registered as a pool role — it drives the session.
- Member pool config (`MemberConfig` adapter): `ModelName` = member `model`,
  `ProviderID` = `member.provider` → `ProviderForModel(member.model)` → pool
  active/default provider; `ReasoningEffort` per §3.6; `AllowedTools`,
  `SystemPrompt`, `Temperature` from the member's resolved mode.
- **How the main model delegates to team members**: `delegate_to` with
  `agent: "<member-name>"` (or `role: "<member-name>"`). The `agent` tool does
  **not** take member names — its `subagent_type` enum is only
  `coder | explore | plan` (see `goa://TOOLS` `agent`). `delegate_to` target
  names come from `AllowedAgentNames()` (built-ins `coder`, `companion`,
  `planner`, `ToolBindingRoleNames("delegate_to")` from `tools.delegate_to.roles`
  and team members, active `TeamManager` member names) plus existing pool
  roles. For `delegate_to` binding precedence and availability truth table see
  `goa://TOOLS` (`delegate_to`) and `goa://CONFIGURATION` Recipe 2.

**`delegation` policy (`agent` vs `off`, default `agent`):**
- `delegation: agent` (or `""`): `delegate_to` targets are not policy-blocked
  by the team (still subject to target allow-list and tool availability).
- `delegation: off`: while a team with `EffectiveDelegation() == "off"` is
  effective (session active team, or goal overlay / `/team:run` effective team):
  - **All `delegate_to` calls to any target are denied** — built-ins and team
    worker/reviewer names alike — with exact error
    `delegation is disabled by active team '<name>' (delegation: off)`.
  - Hard `Execute` gate (`SetDelegationAllowedFunc`): runs **after**
    `isAllowedExecuteTarget(agentName)` and **before** `LockRoleRun`,
    `applyDelegateBinding`, and `pool.GetOrCreate` — a denied call never takes
    a role lock, never applies a binding, never creates or runs a sub-agent.
  - Prompt availability (`agentDrivenToolAvailabilityFn` →
    `teamDelegationToolAvailable`): returns `false` for `"delegate_to"`, so
    `delegate_to` instructions are omitted from the system prompt's
    agent-driven availability parts while `delegation: off` is active, and
    restored when `delegation` returns to `agent`/`""` or the team is
    deactivated.
  - **Does not block**: `request_review`, `agent`, `agent_swarm`, pool member
    registration, or workflow stages. Worker and reviewer members stay
    pool-registered so workflow stages and review fan-out still run them
    directly.
  - **Lock-free reads**: prompt and policy callbacks read
    `EffectiveDelegationState()` from an atomic snapshot without acquiring
    `TeamManager.mu`, avoiding re-entrant deadlock during activation/prompt
    refresh. Validator emits **no warning** for `delegation: off` on a team
    with workers (`""`, `agent`, `off` are simply the three valid values).

### 3.5 Validation rules

`Config.Validate()` delegates team validation to `config.ValidateTeamsSection`
(in `config/teams.go`, attached via `appendTeamValidation` at
`config/config_validate.go:27`). `ValidateTeamsSection` is also run before
every UI save and inside strict `PreviewStrictConfigSet` (`/config:set` and
`goa config set`), so invalid team edits are rejected before persistence.

| Rule | Exact behavior / error text (`prefix` = `teams.definitions.<name>`) |
|---|---|
| Team name | `IsValidTeamName`: 1–64 bytes matching `^[A-Za-z0-9](?:[A-Za-z0-9 ._-]{0,62}[A-Za-z0-9])?$` — letters, digits, spaces, `.`, `_`, `-`, starting and ending alphanumeric. Error: `<prefix>: team name must be 1–64 chars of letters, digits, spaces, '.', '_' or '-', starting and ending alphanumeric`. `NormalizeTeamNameSlug` suggests a lowercase dash slug on invalid wizard input. |
| Member names | `IsValidMemberName`: `^[a-z0-9][a-z0-9-]{0,63}$` (lowercase letters, digits, internal hyphens — no underscores, no uppercase; doubles as pool role name). Error: `<prefix>.members.<m>: member name must match [a-z0-9][a-z0-9-]{0,63}`. |
| Shorthand exclusivity | Non-empty `members:` with `main:` or `companion:` → `cannot mix 'members' with 'main'/'companion' shorthand` (reported as `<prefix>: ...`). |
| Main count | Exactly **one** member with `role: main` after normalization → else `<prefix>: exactly one member with role 'main' is required (got <n>)`. |
| Member role | `main`, `reviewer`, or `worker` (empty `role` in `members` map normalizes to `worker`) → else `<mp>.role: must be 'main', 'reviewer', or 'worker' (got %q)`. |
| Member model | Non-empty (`<mp>.model: must be set`) and an existing `models[].id` (`<mp>.model: model %q not found in models list`, skipped only when `models` is completely empty during early bootstrap). Literal `"main"` is **not** special for team member `model` — use an actual model ID. |
| Member provider | When non-empty must be an existing `providers[].id` (`<mp>.provider: provider %q not found in providers list`). |
| Member mode | Optional string, **not** checked by `Config.Validate()` (custom modes in prompt directories are resolved at runtime). |
| Member `thinking_level` | `""` or lowercase `off`, `minimal`, `low`, `medium`, `high`, `xhigh` (case-sensitive in YAML/validation) → else `<mp>.thinking_level: must be one of off, minimal, low, medium, high, xhigh (got %q)`. |
| Review policy & reviewers | `review` ∈ `""`, `off`, `agent`, `framework`, `gated` (else `<prefix>.review: must be one of 'off', 'agent', 'framework', 'gated' (got %q)`). When `EffectiveReview()` is `""` or `off` and reviewers exist → `<prefix>.review: 'off' with reviewer members present is a pointless configuration` (`review: off` with reviewers is invalid). When `EffectiveReview()` is `agent`/`framework`/`gated` and zero reviewers → `<prefix>.review: %q requires at least one reviewer member`. To pause review without deleting reviewers, switch reviewer `role` to `worker` (keeps model/provider bindings) and set `review: off` (or leave `review` empty, which yields `""` when no reviewers remain). |
| Review triggers | `review_gates.triggers` entries must be among `turn_end`, `goal_complete`, `goal_turn`, `file_commit`, `run_complete` (sorted/deduped by canonical helpers). With `review: gated`, at least one trigger required → `<prefix>.review_gates.triggers: 'gated' review requires at least one trigger`. |
| Quorum | `review_gates.quorum` ∈ `""`, `all`, `any` (`""` inherits `all`) → else `<prefix>.review_gates.quorum: must be 'all' or 'any' (got %q)`. Lowercase in YAML. |
| Delegation | `delegation` ∈ `""`, `agent`, `off` (`""` inherits `agent`) → else `<prefix>.delegation: must be 'agent' or 'off' (got %q)`. No warning diagnostic on `off` with workers. |
| `defaults.turn_budget` | Must be `>= 0` → else `<prefix>.defaults.turn_budget: must be >= 0 (got %d)`. `0` = inherit `goals.default_turn_budget`. |
| `defaults.autonomy` | `""` (inherit) or a valid autonomy mode (`yolo`, `confirm`, `review`, `solo` are offered in UI; applied via session-only mode update). |
| Workflow | `ValidateWorkflow()`: every stage `member` non-empty and in team members, **each member at most once** (`member %q appears more than once in the workflow`), non-empty `loop_back_to` must name an **earlier stage's `Member`** (backward reference only — `loop_back_to` stores a member name, and stored no-loop value is `""`). Stage `max_iterations` integer `>= 0` (UI enforces `>= 0`; pipeline clamps negative to `0` = run once). |
| `teams.active` | When non-empty must name a key in `teams.definitions` (`teams.active: team %q not defined in teams.definitions`); strict `/config:set teams.active` pre-check also reports `teams.active: unknown team %q (defined: %s)`. Empty `""` is valid and clears active. |

### 3.6 Per-member thinking levels

There are **two** distinct resolution helpers on `*config.Config` — keep them
separate:

1. **`TeamMemberThinking(def, rm)`** — pool `ReasoningEffort` basis for non-main
   pool members:
   1. `member.thinking_level` (highest priority).
   2. For the **first reviewer** only (`def.Reviewers()[0]`): `thinking_levels.companion`.
   3. `models[member.model].thinking_level` (`ThinkingLevelForModel`).
   4. If still `""`, pool `ThinkingLevelForModel` resolves `models[].thinking_level`
      then `thinking_levels.default`.
   5. If still `""`, `ReasoningEffort` is left `""` (provider/model default
      effort — no forced `"medium"` on pool roles beyond `thinking_levels.default`).
2. **`TeamMemberEffectiveThinking(def, rm)`** — UI preview (`/team:status`
   `thinking=` field) and session thinking applied to the **main** member:
   1. `TeamMemberThinking(def, rm)` above (note for non-first reviewers
      `thinking_levels.companion` is skipped; for pool runtime they also pass
      through pool's `ThinkingLevelForModel`).
   2. `ThinkingLevelForModel(member.model)`.
   3. `GetThinkingLevel("main_agent")` (`mainAgentThinkingLevel`: active model's
      `thinking_level` → `thinking_levels.main_agent`).
   4. `thinking_levels.default` → `"medium"`.

Notes:
- For the session **main member**, activation (`applyMainMemberLocked`) always
  computes `TeamMemberEffectiveThinking(def, main)` and applies it (when
  non-empty) via `SetSessionThinkingLevel` — even when `member.thinking_level`
  is empty — so a previous team's thinking override never gets stuck. The
  snapshot restores the prior session thinking on switch/deactivate.
- For **pool members** (non-main), `applyPoolMembersLocked` passes
  `AgentConfig` from `MemberConfig` (`ReasoningEffort` per `TeamMemberThinking`)
  after `Evict` so cached pool agents are rebuilt with the new binding.
- Member `thinking_level` overlays never mutate `models[].thinking_level` in
  YAML or `thinking_levels.*`. Two members referencing the same `models[].id`
  with different `thinking_level` values run with independent pool role
  configurations under their distinct member names.
- Pool member `provider` resolution: `member.provider` → `ProviderForModel(member.model)`
  → pool active/default provider.

## 4. Runtime model

### 4.1 `TeamManager` (`core/team/manager.go`)

`core/team.Manager` coordinates state and delegates side effects to interfaces:
`SessionController` (session model/mode/thinking), `PoolConfigurer` (pool
roles), `ReviewController` / `DefinitionReviewController` (review policy),
`MemberApplier` (member `AgentConfig` resolution). Optional interfaces add
non-persisting behavior when supported by host adapters:
`ModelPersistenceGuard` (`SuppressModelPersistence`), `SessionModeController`
(`SetSessionMode`), `SessionThinkingController` (`SetSessionThinkingLevel`),
`SessionAgentDrivenController` (`SetSessionAgentDrivenEnabled`), and
`SessionTurnBudgetController` (`SessionTurnBudget`/`SetSessionTurnBudget`).

Key methods:
- `Active() string`, `OverlayTeam() string`, `EffectiveTeam() string`
  (`OverlayTeam` wins over `Active`), `Active` team `ConfiguredActive()` (from
  `m.cfg.Teams.Active` config snapshot).
- `Resolve(name) (config.TeamDefinition, bool)`, `EffectiveDefinition()`,
  `EffectiveTurnBudget() int` (effective team `Defaults.TurnBudget` if `> 0`,
  else `cfg.Goals.DefaultTurnBudget` if `> 0`, else `0`).
- `Activate(name) error`, `Deactivate() error`, `ApplyOverlay(name) error`,
  `RemoveOverlay() error`, `Sync() error`.
- `Drifted() bool`, `MarkDrift()`, `UpdateConfig(cfg)`, `SetConfigProvider(fn)`.
- `SetChangeCallback(func(effective, reason string))` — called after visible
  transitions with the new effective team name and reason (`activated`,
  `overlay`, `overlay removed`, `deactivated`, `synced`), **without**
  `m.mu` held. Host wiring announces to chat, refreshes footer and
  agent-driven tool/prompt surfaces, and refreshes `DelegateTool` availability.
- `EffectiveDelegationState() (teamName string, delegationOff bool)` —
  lock-free atomic snapshot for re-entrant prompt/tool hooks.

### 4.2 Activation semantics

`applyLocked(name, overlay bool)` runs under `m.mu`:
1. Looks up `name` in `m.cfg.Teams.Definitions` — if missing returns
   `team %q not defined (defined: %v)` (`TeamNames()` slice formatted in Go
   brackets like `[a b]`) before touching session state.
2. Captures `sessionSnapshot` (`snapshotLocked`): current `(providerID, modelID)`,
   `ModeState`, `thinkingLevel`, `agentDriven` (and `hasAgentDriven`), session
   `turnBudget` (and `hasTurnBudget`), review definition (`reviewDef`,
   `hasReviewDef`) or legacy `reviewPolicy`/`reviewTrigger`, and pool
   `roleConfigs` / `roleExisted` for every pool role the team touches (member
   names plus `"companion"` for first reviewer).
3. Calls `SuppressModelPersistence(true)` on session controller.
4. Publishes incoming `EffectiveDelegationState` lock-free (so re-entrant
   prompt refreshes during apply see the new `delegation` policy).
5. Applies the definition (`applyDefinitionLocked`) in exact order:
   - **Main member** (`applyMainMemberLocked`):
     a. `session.SwitchModel(main.Member.Provider, main.Member.Model)` (in host
        adapter this switches session model/provider via non-persisting session
        path — never persisted to `active_model`).
     b. `applyMainModeLocked`: starts from current `ModeState`; sets `Major`
        to `main.Member.Mode` if non-empty (else keeps current major mode);
        sets `Autonomy` to `defaults.autonomy` if non-empty (else keeps current
        autonomy); applies via `SetSessionMode` (non-persisting) only when
        changed. Note: member `mode` string is applied as `MajorMode` — use
        built-in major mode names (`coder`, `planner`, `reviewer`) for main
        `mode` unless the mode state supports your value.
     c. Thinking level: `TeamMemberEffectiveThinking(def, main)` applied via
        `SetSessionThinkingLevel` when non-empty.
   - **Pool members** (`applyPoolMembersLocked`): for each non-main member,
     `Evict(rm.Name)` then `ApplyMember(rm.Name, ac)`; first reviewer also
     `Evict("companion")` then `ApplyMember("companion", ac)`. `main` skipped.
   - **Session turn budget** (`applySessionTurnBudgetLocked`):
     `SetSessionTurnBudget(max(def.Defaults.TurnBudget, 0))` (session-only).
   - **Review policy** (`applyReviewPolicyLocked`): `ApplyReviewDefinition(def)`
     (see §3.1 table).
6. If any apply step fails: restores the captured snapshot
   (`restoreSnapshotLocked`), restores model-persistence suppression to
   match remaining snapshots, restores `EffectiveDelegationState`, and
   returns `apply team %q: <cause>`. **All-or-nothing** — failed activation
   rolls back partial changes.
7. On success: records `active`/`activeSnapshot` (session slot) or
   `overlayTeam`/`overlaySnapshot` (overlay slot), clears `drifted`, emits
   `team.activated` to optional `emitLog` hook (nil in production — see §9).

**Public entry points:**
- `Activate(name)`:
  - Refuses when a goal overlay is active: `cannot switch team while goal overlay %q is active`.
  - If a session team is already active, calls `restoreLocked` first
    (`restore previous team: %w` on error) — so switching teams restores the
    pre-team baseline before applying the new team and snapshotting from that
    baseline. Nested team activation never leaks prior team state.
  - Applies `applyLocked(name, false)`; notifies change callback with
    `reason = "activated"`.
  - Does **not** persist `teams.active` itself (`persistActiveTeam` is done by
    callers such as `/team` explicit activate or `/config` Active team row).
- `ApplyOverlay(name)`:
  - Refuses if an overlay is already active (`goal overlay %q already active`).
  - Applies `applyLocked(name, true)` on top of the current session state
    (snapshotting the session team's state so overlay removal restores it).
  - Notifies with `reason = "overlay"`.
- `Deactivate()` → `restoreLocked`:
  - If a goal overlay snapshot exists, restores it first (removing the overlay
    and returning to the session-level team state, `reason = "overlay removed"`).
  - Else if a session active snapshot exists, restores it (`reason = "deactivated"`).
  - Clears `drifted`; calls `SuppressModelPersistence(false)` only when neither
    overlay nor session snapshot remains. Notifies change callback if a
    restore happened. `TeamManager` never writes config files.
- `RemoveOverlay()` → `restoreLocked` (used by goal driver): removes an active
  overlay snapshot (restoring session team state underneath) or deactivates
  session team if called when only session snapshot exists (goal driver only
  calls it after applying overlays it tracked).

**Restore order (`restoreSnapshotLocked`):**
1. **Pool roles** (`restorePoolRolesLocked`): for each snapshotted role key,
   `pool.Evict(role)` and, if `roleExisted[role]`, `pool.ApplyMember(role, rc)`.
2. **Review** (`restoreReviewLocked`): restores exact prior review definition
   via `ApplyReviewDefinition(snap.reviewDef)` when `hasReviewDef` (restoring
   quorum, triggers, reviewers, and prior `TeamReviewFunc` override exactly —
   falling back to `ApplyReview(policy, triggers)` only for legacy snapshots
   without `reviewDef`).
3. **Session** (`restoreSessionLocked`): `SwitchModel(snap.providerID, snap.modelID)`
   → `SetSessionMode(snap.mode)` → `SetSessionThinkingLevel(snap.thinkingLevel)`
   (if non-empty) → `SetSessionAgentDrivenEnabled(snap.agentDriven)` (if
   `hasAgentDriven`) → `SetSessionTurnBudget(snap.turnBudget)` (if `hasTurnBudget`).

`Sync()` (`/team:sync`): restores current effective slot (`overlayTeam` if set,
else `active`; errors `no team active` if neither), then re-applies the same
definition in the same slot and notifies with `reason = "synced"`.

### 4.3 Persistence and startup

- `teams.active` is persisted in **local layer**
  `<projectDir>/.goa/config.local.yaml` (`ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, name)`)
  by:
  - `/team activate <name>` (`use`, `/team:<name>` quick form, picker
    `Activate team`), via `persistActiveTeam(ctx, name)` (sets
    `ctx.Config.Teams.Active = name`, saves local, flashes
    `"Failed to persist teams.active: ..."` on save error).
  - `/team off` (`deactivate`, `none`, `/team:off`) via `persistActiveTeam(ctx, "")`
    (removes local `teams.active` override — `BuildPersistPlan` `Remove: true`),
    after `m.Deactivate()` succeeds.
  - `/config → Teams → Active team` (`persistTeamsActiveCandidate` →
    `SaveLocalFieldValue`), after runtime `tm.Activate`/`tm.Deactivate`.
  - Removing an active team via `/team remove` (selector confirmed path)
    clears local `teams.active`.
  - **`/team:run` never writes `teams.active`** (see §6.5).
  - `TeamManager.Activate`/`Deactivate` never write `teams.active` — goal
    overlays and `TeamManager` transitions alone leave local `teams.active`
    untouched.
- At startup (`subsystems.applyStartupTeam`): if merged `cfg.Teams.Active` is
  non-empty and `teamManager` exists, calls `teamManager.Activate(name)` so the
  saved team governs from turn 1. On failure, logs warning
  `startup team activation %q failed: %v` and flashes
  `Team "<name>" failed to activate: <err>`; the session continues without
  that team (does not abort startup).

### 4.4 Manual overrides, drift, and live config changes

- After activation, manual `/model`, `/mode`, `/companion:*`, or `/thinking`
  changes are allowed. Editing the active team's definition via
  `/config → Teams` (or live config diff of `teams.definitions` while
  `teams.active` unchanged) calls `MarkDrift()` — it does **not** silently
  re-apply and restart session overrides behind the user's back.
- `m.Drifted()` is shown in `/team:status` (`*drifted — /team:sync to re-apply`
  on the `Team:` line) and footer badge (`⛃ <name>*` with `*` appended when
  drifted).
- `/team:sync` re-applies the effective definition and clears drift
  (`Team re-applied: <name> (drift cleared)`; if no team active prints
  `Team sync: no team active`).
- `/team off` restores the pre-team snapshot (not the drifted state).
- Live config reload (`teams.active` diff in `syncRuntimeConfigDiff`):
  - Non-empty new `teams.active` → `teamManager.Activate(new)`.
  - Cleared `teams.active` (`""`) → `Deactivate()` only when
    `shouldDeactivateOnEmptyTeamActive` holds (`oldActive == ""` or `tm == nil`
    or `tm.Active() == oldActive`) — a team manually activated that differs
    from old config `teams.active` is not torn down by clearing config.

## 5. Goal integration

### 5.1 Team binding on goals

- Goals carry an optional `Team` string (`core/goal/model.go` `Team string`
  `json:"team,omitempty"`), stored on the goal record and carried into queue
  items so binding survives queueing, promotion, and restart.
- **Model tool**: `goal` tool `create` accepts `"team": "<team-name>"` (trimmed
  by `tools/goal/goal.go`; also enqueued with `team` when `goal` queue
  creation runs). Pass a defined team name.
- **Slash commands**: `/goal:new` and `/goal:next` do **not** parse a `--team`
  flag at HEAD (do not rely on `--team` there). To bind a goal to a team from a
  prompt, ask the model to call `goal` `create` with `team`, or activate the
  team for the session with `/team activate <name>` before creating the goal.
- Unknown or missing bound team handling: `TeamManager.ApplyOverlay(want)`
  fails inside `GoalDriver.syncTeamOverlay` and the goal driver logs
  `warning: team overlay "<name>" apply failed: <err>` and continues driving
  the goal with session-default state — **a missing/undefined goal `team`
  does not pause or block the goal** (contrast: `Config.Validate` checks
  `teams.active` existence, not goal record `team` strings).

### 5.2 Execution semantics and goal overlays

`GoalDriver` applies/removes goal-scoped overlays in `core/goal_driver.go`
(serialized by `overlayMu`, which also guards `overlayGoalID`) from two
complementary hooks so the overlay never outlives the goal record:

1. **Goal record state observer (`GoalDriver.SyncTeamOverlay()`)** — wired via
   `GoalMode.SetStateObserver` in `assembleSubsystems` and idempotently by the
   driver. `GoalMode` invokes state observers synchronously **after** releasing
   `GoalMode.mu` at the end of public lifecycle methods that can create, replace,
   or clear the goal record (`CreateGoal`, `CancelGoal`, `CancelGoalByID`,
   `MarkComplete`, `MarkCompleteByID`, `CleanupExpired`, `RequestComplete`).
   `SyncTeamOverlay` reconciles against the live goal record
   (`Mode.GetGoal().Goal`, non-nil for active/paused/blocked goals and `nil`
   once cancelled/completed/cleared).
2. **Drive loop (`GoalDriver.syncTeamOverlay(active)` and `Drive` exit defer)** —
   `driveOneTurn` applies the overlay before running a turn, and `Drive`'s
   cleanup defer plus post-turn `current == nil` / budget-block exits call
   `SyncTeamOverlay()` so mid-turn cancellation or completion inside
   `Agent.Run` never leaves a lingering overlay.

| Bound goal record state | Overlay action |
|---|---|
| Record exists with `strings.TrimSpace(Team) != ""` and (`overlayGoalID` empty or different from this `GoalID`) | Removes prior overlay if tracked (`RemoveOverlay()`), then calls `TeamOverlay.ApplyOverlay(want)`. Errors from `RemoveOverlay`/`ApplyOverlay` are logged via `log.Printf("warning: ...")`; driving continues. Sets `d.overlayGoalID = record.GoalID`. |
| Record still exists (including `paused` or `blocked`) with same `Team` (`overlayGoalID == wantID`) | No-op — overlay stays applied across pause/resume and continuation turns (re-applied on fresh resume/restore when `overlayGoalID` resets). |
| Record is `nil` (cancelled, completed, cleared, expired) or its `Team` is empty, while `overlayGoalID != ""` | Calls `TeamOverlay.RemoveOverlay()` (restores pre-overlay session state including session-only `turn_budget` override) and clears `d.overlayGoalID = ""` synchronously before the cancelling/completing lifecycle call returns. |

While a goal overlay is active:
- `EffectiveTeam()`, `EffectiveDefinition()`, review gate/quorum/reviewers,
  delegation policy (`EffectiveDelegationState`), pool bindings, and session
  model/mode/thinking are governed by the overlay team (footer badge shows
  `EffectiveTeam()`).
- `TeamManager.Activate` (manual session switch, e.g. `/team activate`) is
  refused with `cannot switch team while goal overlay %q is active` and
  `/team activate` reports `Cannot switch to team <name>: <err>` without
  writing local `teams.active`.
- `teams.active` in config/local YAML is **not** changed by goal overlays
  (`/team:status` shows `Session active team:` vs `Configured teams.active:`
  plus `Goal overlay: <name> (governs until the bound goal ends)`).
- Precedence: **goal overlay > session active team > plain session model/companion
  settings**.

### 5.3 Review interplay with the done-gate (`goal_complete` trigger)

When the effective `gated` team has `goal_complete` in `review_gates.triggers`:

1. Model calls `goal` `action: "complete"` with non-blank `reason` on an active
   goal (`tools/goal/update.go` passes the real tool `ctx` into
   `GoalMode.RequestComplete(ctx, ...)`).
2. `preCompleteTeamReview` (`core/goal/gate.go`) calls
   `runTeamCompletionReview` (`internal/app/team_review_runtime.go`) **before**
   `beginCompletion` (so before the done-gate challenge is consumed). It
   evaluates `gate.EvaluateSignal` with `KindGoalComplete`, unique
   `EventID` `goal-complete-<atomic seq>` (so every genuine model retry is
   reviewed once — never deduped away across distinct retries), goal ID, and
   `MainOutput` containing objective/criterion/evidence, using `RunRoleReview`
   with embedded `LoadTeamReviewQuorumPrompt()` and the team's quorum.
3. Outcomes:
   - **Pass (`res.Pass == true`)**: completion proceeds to the normal `DoneGate`
     (challenge → verify command → judge when configured). `goal_complete`
     team review is an **additional** pre-gate, never a replacement for
     `DoneGate` (when `DoneGate` is off, completion succeeds once team review
     passes).
   - **Reject (`!res.Pass`, `res.Err == nil`, `ctx.Err() == nil`)**: returned via
     `failCompletion` with `VerifyFailure{Kind: "team_review", Detail: res.Feedback}`
     → `CompleteVerifyFailed` with judge-like failure streak semantics. The
     **goal stays active**, the rejection **does not consume the done-gate
     challenge**, and `BuildVerifyFailureMessage` header
     `"Team review REJECTED the completion (review: gated, trigger goal_complete). Reviewer findings:\n"`
     is returned **as the goal tool output text** (never posted as an
     `agentBus` user turn). Complements `goals.judge` independently.
   - **Cancel or review error (`ctx.Err() != nil` or `res.Err != nil`)**:
     `RequestComplete` returns an error to the tool caller. Goal stays active
     and the error is **never** counted as a `VerifyFailure` rejection streak
     or reviewer rationale.
   - **Busy (`!ran`, another review round `inFlight`)**: coalesces pass-through
     (`true, "", nil`) so the normal done-gate handles completion.

### 5.4 Turn budget and autonomy defaults

**`defaults.turn_budget`** (`>= 0`, `0` = inherit):
- `TeamManager` applies `SetSessionTurnBudget(max(def.Defaults.TurnBudget, 0))`
  on activation (session-only override on `GoalMode`, never written to
  `goals.default_turn_budget` in YAML or `stateStore`); snapshot captures and
  restores prior session turn budget on switch/deactivate.
- New-goal budget resolution (`GoalMode.CreateGoal` →
  `resolveNewGoalTurnBudgetLocked`, called under `GoalMode.mu` after reading
  `teamBudget` outside `m.mu`):
  1. **Team-bound goal** (`goal.Team` non-blank, resolved via `SetTeamBudgetFunc`
     which calls `TeamManager.Resolve(strings.TrimSpace(teamName))` and returns
     positive `Defaults.TurnBudget`): uses that bound team's `Defaults.TurnBudget`
     if `> 0`, else `GoalMode.defaultTurnBudget` (from `goals.default_turn_budget`
     via `SetDefaultTurnBudget`). The bound team is resolved **by goal's team
     name** even if it differs from the session active team.
  2. **Unbound goal**: uses `sessionTurnBudget` if `> 0`, else
     `GoalMode.defaultTurnBudget`.
  3. Resulting value `> 0` sets `budgetLimits.TurnBudget` pointer; `0` leaves it
     `nil` (no turn-budget cap on the new goal).
- Explicit `set_budget` / `SetBudgetLimits` applied after creation always wins
  over defaults. Existing goals' budgets are **never** rewritten when a team
  switches or deactivates — budgets apply only to newly created goals.
- UI input (`Defaults` → `turn_budget`): prompt
  `"Default turn budget for team goals (integer >= 0; 0 or empty inherits goals.default_turn_budget):"`;
  `0` or empty input clears override to `0`; non-integer or `< 0` flashes
  `"Turn budget must be a non-negative integer (>= 0); 0 or empty inherits default"`
  with 0 disk writes.

**`defaults.autonomy`** (`""` or autonomy mode):
- When non-empty on activation, `applyMainModeLocked` sets `ModeState.Autonomy`
  to `defaults.autonomy` via session-only `SetSessionMode` (`ModeState` on
  session controller). When empty, current session autonomy is kept.
- Valid values offered in `/config → Teams` Defaults UI (`Team autonomy:`):
  `__inherit__` (`""`), `yolo`, `confirm`, `review`, `solo`.
- Prior `ModeState` (including autonomy) is snapshotted and restored on switch
  or deactivation — `defaults.autonomy` is never persisted to YAML.

## 6. Review and workflow architecture

### 6.1 Workflow modes

`multiagent.WorkflowMode` values (`0..4`, in-memory enum only):
`WorkflowInactive`, `WorkflowAgentDriven`, `WorkflowCompanionMinor`,
`WorkflowRunning` (`3`), `WorkflowCompanionGated` (`4`, `ModeLabel()` `"gated"`).
`/companion` status renders gated as `Companion mode: enabled (gated: <triggers>)`
or `Companion mode: enabled (gated)` when trigger list is empty. `SuspendCompanion`/
`ResumeCompanion` save/restore `WorkflowCompanionGated` alongside
`WorkflowCompanionMinor`.

### 6.2 Trigger hooks and evaluation summary

- Turn-end hook: `AgentManager.SetTurnReviewHook` invoked from
  `emitTurnReviewSignal` in `finalizeTurn` (`core/agentmanager_events.go`),
  emitting `TurnReviewEvent{TurnIndex, GoalTurn, FileEdited, DiffSummary, ...}`.
- `GoalTurn` flag comes from `IsGoalTurnContext(ctx)` (`WithGoalTurnContext`)
  on `GoalDriver.runTurn` — never from interactive human turns.
- `FileEdited` and `DiffSummary` come from `turnEditSummary` in
  `core/agentmanager_review_hook.go` (counts successful `write`/`edit` tool
  results in the turn).
- Review context: all async gated review turns run on session-scoped
  cancellable `am.ReviewContext()`, cancelled by `StopSession` and `CancelTurn`
  (Esc) via `cancelReviewLocked` — pressing Esc cancels in-flight review model
  calls and prevents follow-up feedback delivery.

### 6.3 Internal review execution vs `request_review` tool

Two non-recursive paths (never confuse them):

| Path | When used | Pool execution | Return / delivery |
|---|---|---|---|
| `RunRoleReview` (internal primitive) | `gated` `ReviewGate` rounds (`turn_end`, `goal_turn`, `file_commit`, `goal_complete`, `run_complete`) and `review: agent` quorum fan-out | `LockRoleRun(role)` + `GetOrCreate(role)` + `ResetLoopStop` + `Run(ctx, prompt + quorumPrompt)` + `collectAgentOutput` | Returns text/error to caller; **never** `sendToMain`, **never** `RequestReviewTool.Execute`, independent of `tools.enabled.request_review` and `RequestReviewTool.IsEnabled()` |
| `RequestReviewTool` override (`TeamReviewFunc`) | Active team `review: agent` with reviewers, model calls `request_review` (and tool is enabled/available) | `r.runTeamRequestReview` fans `RunRoleReview` across `def.Reviewers()` member names (`rm.Name`) with live `EffectiveDefinition()` and `EffectiveQuorum()` via `RunQuorumReview` | Pure tool-result string to calling model: `"Team review quorum approved (no changes requested)."` on pass, `res.Feedback` on fail — **no** bus/`sendToMain` duplicate |
| Default `RequestReviewTool` (no override) | Non-team `/companion:agent`, or `request_review` when `TeamReviewFunc` is nil | Pool `"companion"` under `LockRoleRun("companion")`, delegation ID `dlg-companion-NN` | `{"status":"review_complete","id":...}` JSON + review relayed to main via `sendToMain` |

### 6.4 Async feedback delivery and loop bound

For `REQUEST_CHANGES` on async gated triggers (`turn_end`, `goal_turn`,
`file_commit`, `run_complete`) — and never on `Pass` or cancellation/error:
1. `deliverGatedResult` calls `(o *ForegroundOrchestrator) DeliverReviewFeedback(ctx, feedback)`.
2. `DeliverReviewFeedback` checks `ctx.Err()`, checks
   `o.companionCountExceeded()` (**bounded by `multi_agent.max_companion_cycles`**;
   when exceeded emits `"Companion: max cycles reached"` and returns without
   sending), increments `companionMsgCount`, emits `companion_cycle` event, and
   sends on `o.agentBus`:
   `agentic.CommMessage{From: gorole.Companion, To: gorole.Main, Content: "Message from companion:\n```\n" + feedback + "\n```"}`.
3. `CommConnector` receives the bus message and runs an **append-only main
   `Run` user turn** (same mechanism as `WorkflowCompanionMinor` — never
   `SetHistory`, never mid-history insertion, never rotating session/cache IDs).
   A follow-up main turn emits `EventEnd`, so `turn_end` reviews can chain into
   bounded companion cycles up to `max_companion_cycles`.

### 6.5 Team workflows (`workflow` stages and `/team:run`)

**Stage schema (`config.TeamWorkflowStage`)**:
- `member` (required, defined team member name; each member used at most once
  in a workflow).
- `prompt` (optional Go `text/template` string; template data has **only**
  `{{.UserInput}}` — using other variables renders `<no value>`, so stick to
  `{{.UserInput}}`).
- `loop_back_to` (optional; names an **earlier stage's `Member`** — stored as
  member name, `""` = no loop; `PipelineStage.ID`/`Name`/`Agent` are all
  `s.Member`).
- `max_iterations` (`int >= 0`; `0` = run once with no loop repeat; loop
  back-edge fires at most `max(0, max_iterations)` times via
  `nextStageIndex`).

**Prompt templating and `RunPipeline` input (`ForegroundOrchestrator`):**
- Empty/whitespace stage `prompt` is replaced at pipeline build time by
  `defaultWorkflowStagePrompt(role, i == 0)` (role-aware default for
  `reviewer` vs `main`/worker and first vs later stage — all use only
  `{{.UserInput}}`). Explicit non-blank `s.Prompt` used verbatim.
- `RunPipeline` renders `{{.UserInput}}` per stage:
  - First stage (when `accumulatedContext == ""`): raw `userInput` task string.
  - Later stages: `"Previous stage output:\n" + accumulatedContext + "\n\n" + userInput`.
  - `accumulatedContext` accumulates prior stage outputs as
    `"[<member>] <output>"` blocks joined by `"\n\n"` (plus loop history per
    pipeline runtime).
- `Pipeline.ID` is `"team:" + teamName`, `Name` is `"Team " + teamName + " workflow"`.
- Stage `member` `"main"` runs via pool `GetOrCreate("main")` — inherits live
  default/session model path (pool role inheritance).

**`/team:run` session-only activation and execution (`core/commands/team.go`):**
- Command forms: `/team run <name> <task>` and colon equivalents
  (`/team run:<name>:<task>`, `/team:run:<name>:<task>`), plus `/team:run:<name>`
  and bare `/team:run` (task prompted or read after team name). `<task>` tail
  comes from the raw command body (`ctx.CommandLine` via `teamCommandBody`)
  so colons and URLs inside `<task>` are preserved verbatim (never split on
  `:` inside `<task>`). `splitTeamRunTarget`/`matchKnownTeamRunTarget` match
  known team names longest-first (so multi-word names like `My Team` work),
  followed by `:` , space, or tab separator. When no name is given in `rest`,
  falls back to `m.EffectiveTeam()`. Before task prompting,
  `resolveTeamRunTask` checks: name resolves (`Team %q not defined (defined: %s). %s`
  with workflow-capable team hints on failure), definition has workflow
  (`Team %q has no workflow. Add a \`workflow:\` list to its definition (or /config → Teams → %s → Workflow) to define stages. %s`),
  and pipeline runner exists (`Orchestrator not available.`). When no name is
  given and no effective team is active: `No team active. Usage: /team run <name> <task> (or /team:run:<name>). <hints>`.
- **Order of operations** in `/team:run` start:
  1. `StartWorkflowRun(teamName, parentCtx)` concurrency check runs **first**:
     if a workflow run is already active/cancelling on `TeamManager`, refuses
     with `workflow for team <running-name> is already running (Esc to stop)`
     (written to chat/output) and **no** `m.Activate` happens and **no** second
     pipeline starts.
  2. When `m.EffectiveTeam() != name`, calls `m.Activate(name)` **in memory
     only** — session activation for the run. Never calls `persistActiveTeam`;
     `teams.active` on disk, `ctx.Config.Teams.Active`, and `m.ConfiguredActive()`
     are unchanged. (When a different session team was already active, the
     run's session activation applies that team for the session; it stays
     active after the run unless changed — Esc cancel does **not** revert
     session activation.)
- **Missing `<task>`** (empty/whitespace):
  - Non-interactive (`ctx.ShowInputFunc == nil || ctx.NonInteractive`, e.g.
    `goa` tool — note `goa` tool refuses `/team:run` at admission anyway):
    writes and returns error
    `"Usage: /team run <name> <task> — task required in non-interactive mode."`.
  - Interactive: `ShowInput("Task for team <name> workflow (Esc to cancel):", "", cb)`:
    - Esc/cancel: async chat text `"Workflow cancelled: task input cancelled (Esc)."`
      and nothing runs.
    - Empty/whitespace submit: both flash and chat text
      `"Task is required — workflow not started."`; workflow does not start.
- **Start banner** (chat):
  `Running workflow for team <name> (<chain>) — session active team: <name>; teams.active on disk unchanged. Esc cancels.`
  where `<chain>` joins stages with `" → "` and marks loop-backs with
  `⇄<loop_back_to>` (e.g. `main → critic⇄lead`).
- **Cancellation (Esc)**:
  - Host `cancelActiveOrchestrations` (`internal/app/tui.go`) calls
    `ActiveWorkflowRun()` / `CancelWorkflowRun()` on `TeamManager` alongside
    orchestrator stop, flashing `⏹ orchestration stop requested (Esc)` when a
    run is newly stopping. If a selector/input overlay is open, Esc closes the
    overlay first instead of cancelling the run.
  - `RunPipeline` respects `ctx.Err()` at entry and before each stage; stage
    errors propagate `ctx.Err()` when parent cancelled (so cancelled pipeline
    never emits `"Workflow ... complete."`).
- **Finish chat message** (posted as chat bubble via `writeTeamText(..., true)`
  → `InterAgent` event, **not** a model user message):
  - `"Team workflow <name> cancelled (Esc or session stop)."` when
    `ctxErr != nil || errors.Is(runErr, context.Canceled)` (note `ctxErr`
    sampled from `runCtx.Err()` **before** `cancel()`).
  - `"Team workflow <name> failed: <err>"` when `runErr != nil` otherwise.
  - `"Team workflow <name> complete."` on clean success (plus pipeline system
    event `Workflow "team:<name>" complete.`).
  - `FinishWorkflowRun` invokes the run-finished callback (used by
    `run_complete` review trigger when `runErr == nil` — clean non-cancelled
    finishes only) before the outcome chat message. Finish messages do not
    trigger a model turn by themselves unless `run_complete` review returns
    `REQUEST_CHANGES` (which delivers async feedback via `DeliverReviewFeedback`).

## 7. Orchestrator runs vs teams

Keep three concepts distinct at HEAD:
- **`/team run <name> <task>`** runs the **team's own `workflow` stages** on
  `ForegroundOrchestrator.RunPipeline` using the team's pool-registered member
  roles. `run_complete` gated trigger reviews **clean `/team:run` finishes**
  (advisory).
- **`/orchestrate` runs** (`goa://ORCHESTRATOR`) have their own topology and
  `orchestrator.roles.*` / `orchestrator.templates.*` role bindings. At HEAD
  `/orchestrate` has **no `--team` flag** and does **not** map team members
  into orchestrator run roles automatically. Configure run role models under
  `orchestrator.roles` or named templates instead (see `goa://CONFIGURATION`
  `Model self-service configuration` Recipe 1 and `goa://ORCHESTRATOR`).
- Pool member registrations from team activation are pool roles under member
  names (and `"companion"` alias for first reviewer); explicit `orchestrator.roles`
  config still governs orchestrator run role resolution independently.

## 8. Command & TUI surface

### 8.1 `/team` commands (`core/commands/team.go`)

`TeamCommand` implements `AcceptsSpaceArgs() bool` (`true`) — so space-separated
`/team run My Team fix the bug` reaches `TeamCommand` with full raw tail via
`ctx.CommandLine`. Both colon (`/team:sub:arg`) and space (`/team sub arg`)
forms work.

| Form | Behavior |
|---|---|
| `/team` (bare) | Interactive (`SelectOptionFunc != nil && !ctx.NonInteractive`): opens level-1 selector titled `"Select team:"` (preselected `m.Active()`) listing defined teams with one-liner descriptions plus `— add team —` and `— deactivate —` (when 0 teams defined, shows empty picker guidance). When `ctx.OutputBuffer != nil` also writes `Select a team to choose an action (Activate team, Activate & run workflow…, Show team details). Activating a team does not start a turn.`. **Non-interactive**: writes usage + team summary text (`teamBareSummary`), opens no selector. Picking a team opens **level-2 action menu** `"Team <name>:"` with `"Activate team"` (default highlight), `"Activate & run workflow…"` (only when `def.HasWorkflow()`, U+2026 ellipsis), and `"Show team details"`. Cancel closes without reopening another selector. |
| `/team activate <name>` (`/team use <name>`, `/team activate:<name>`, `/team:activate:<name>`, `/team:use:<name>`, `/team <name>`, `/team:<name>` for non-subcommand names) | `m.Activate(name)` + `persistActiveTeam(ctx, name)` (local `.goa/config.local.yaml`) + `FooterRefresh()` + chat activation report. No model turn started. Empty name: `"Usage: /team activate <name> — provide a team name (defined: <names>)."`. Activation failure (e.g. goal overlay active): `"Cannot switch to team <name>: <err>"` and does **not** persist `teams.active`. |
| `/team off` (`deactivate`, `none`, `/team:off`) | If both `m.Active()` and `m.OverlayTeam()` are empty: writes `"No team active.\n"` with **no disk write**. Else calls `m.Deactivate()`, `persistActiveTeam(ctx, "")` (clears local `teams.active`), `FooterRefresh()`, writes `"Team deactivated (prior model/mode/thinking/companion restored; local teams.active cleared).\n"`. If `m.Deactivate()` errors: prints `"Cannot deactivate team: <err>"` and does not clear local config. |
| `/team status [name]` (`/team:status`) | Rich status report — see field list below. With no active/overlay team and no name arg, after session/run lines writes `"No team active. Defined teams: <names>\n"`. Unknown target: `Team "<name>" not defined (defined: <names>)`. |
| `/team list` (`/team:list`) | Manager-free; lists defined teams sorted (`Defined teams:` rows `<name> — <one-liner>`), or `"No teams defined."` when none. |
| `/team show <name>` (`/team:show:<name>`) | Manager-free; renders one team definition (`Team "<name>" not defined (defined: ...)` when missing). |
| `/team run <name> <task>` (`/team:run:<name>:<task>` etc.) | Runs workflow (session-only activation, `teams.active` disk unchanged) — see §6.5. |
| `/team sync` (`/team:sync`) | Re-applies active/effective team and clears drift. |
| `/team add` (`/team:add`) | Opens the add-team wizard (`configMenu.addTeamWizard`). |
| `/team remove <name>` (`/team:remove:<name>`) | Confirm selector `"Remove team <name>?"` with `"Remove <name>"` / `"Cancel"` (default `"no"`). Direct non-selector call refuses removing `cfg.Teams.Active` (`Cannot remove the active team "<name>" — deactivate it first (/team:off).`). Selector-confirmed removal of active team deactivates manager if `m.Active() == name`, clears local `teams.active`, saves definitions to home (`SaveHomeFieldValue(["teams", "definitions"], ...)`), outputs `Team removed: <name>`. |
| `/team help` (`/team:help`) | Writes `LongHelp()` verbatim (non-interactive safe). |
| `goa` tool `/team` access | `goa` tool allowlist admits **only** `/team:status`, `/team:off`, `/team:deactivate`, `/team:activate <name>` (non-empty name). Bare `/team` and `/team:run` are refused by `goa` tool. |

**Exact `/team:status` lines (`teamStatusTo` and helpers):**
```
Session active team: <active|none>
Configured teams.active: <configured|none>
Goal overlay: <name> (governs until the bound goal ends)      # only when goal overlay active
Active run: idle (no team workflow active)
# or while running: Active run: running workflow for team <name> (started <duration> ago; Esc to cancel)

Team: <name> (<one-liner>) [*drifted — /team:sync to re-apply when drifted]
Description: <description>                                    # only when non-empty
Members:
  - <name> (<role>): provider=<prov> model=<model> thinking=<think> mode=<mode|inherit> pool=<poolLabel>
Review: <policy|off> (quorum: <q>, triggers: <csv|none>) — <reviewMechanismNote>
Delegation: <agent|off> — <delegationNote>
Defaults: autonomy=<autonomy|inherit> turn_budget=<n>
Workflow: no workflow defined — add stages in /config → Teams → <name> → Workflow
# or when defined:
Workflow: <N> stages (run with /team run <name> <task> or /team:run:<name>):
  1. <member> — <prompt summary> [(loop_back_to=<member> max_iterations=<n>)]
```
(`reviewMechanismNote` strings: for `agent` `"agent-driven review tools in system prompt (session-only gate, history untouched)"`, `framework` `"framework companion minor review runs after main turns via pool companion role"`, `gated` `"trigger-gated review policy"`, other `"review disabled"`. `delegationNote`: `off` → `"delegation disabled for team members"` (note: runtime actually gates all `delegate_to` targets — see §3.4 for exact runtime scope), else `"worker delegation allowed via delegate_to"`. `effectiveMemberThinking` in `/team:status` uses `TeamMemberEffectiveThinking`; `effectiveMemberProvider` uses `member.provider` else `models[].provider` else active provider.)

### 8.2 Footer and chat announcements

- Footer team badge (`tui/footer_render.go`, `buildMainModelDisplay`):
  when `Team` non-empty, renders colored badge `⛃ <teamName>` immediately
  before the model part, with `*` appended when `TeamDrifted` is true
  (`⛃ qa-team*` when drifted), followed by model display and optional
  `⟡ workflow` indicator when workflow active. Badge uses `EffectiveTeam()`
  (goal overlay name when an overlay is active).
- Change-callback chat flash announcements (`teamChangeAnnouncement`):
  - Activation / sync (`default` case): `Team active: <name>`
  - Overlay applied: `Team overlay active: <name> (goal-scoped — governs until the bound goal ends)`
  - Overlay removed, returning to session team: `Team overlay removed — team <name> governs again`
  - Overlay removed, no session team remaining: `Team overlay removed — session model restored`
  - Session team deactivated (`effective == ""`): `Team deactivated — prior model/companion restored`
- No chat `ClarifyCard` or modal selector is opened by team activation itself
  (except the `/team` picker/action menus or `/config` screens you explicitly
  opened). Activation never submits a prompt to the model.

### 8.3 `/config → Teams` menu (CRUD with validate-before-save)

All menu pages use `configMenu` transition primitives (`m.open` pushes page,
`m.replace` swaps current page without pushing, `m.back` pops one level or
closes, `pageGen` guards stale callbacks). Selector pages use `PreserveOrder: true`
so row order below is exact.

**Root `/config → Teams` (`openTeams`, title `"Teams:"`)** rows in order:
1. `— add team —` (`Value: "__add__"`, opens `addTeamWizard`).
2. One row per defined team (`Label` = team name, `Description` = one-liner
   plus ` · active` when equal to `cfg.Teams.Active`; `__delete__` hotkey path
   opens `confirmRemoveTeam`).
3. `Active team` (`Value: "active"`, description `cfg.Teams.Active` or `(none)`)
   → `"Active team:"` selector with `(none)` (`__inherit__` value) and all
   defined teams. Selecting runs `applyActiveTeamSelection`:
   `previewTeamsMutation` validate → runtime `activateTeamInRuntime`
   (`tm.Activate` or `tm.Deactivate`) → `persistTeamsActiveCandidate`
   (`SaveLocalFieldValue` local layer) → `FooterRefresh()` → back to `Teams:`
   (or re-render with flash on failure).

**Team detail (`openTeamDetail`, title `"Edit team <name>:"`)** rows in order
(`Label` values):
1. `Description`
2. `Review policy`
3. `Gated triggers` — **only when `def.EffectiveReview() == "gated"`** (inserted at index 2; description `<triggers csv> (quorum: <q>)`)
4. `Delegation`
5. `Members`
6. `Workflow (N stages)` (`teamWorkflowRowLabel` = `"Workflow (N stages)"`)
7. `Defaults`
8. `Remove team`

**Validate-before-save rules (`config_teams.go`, `config_team_policies.go`):**
- Every mutation previews on `candidate := cfg.DeepCopy()` via
  `previewTeamsMutation` / `previewTeamDefinitionMutation` (runs
  `ValidateTeamsSection(candidate)` plus baseline-tolerant
  `noNewValidationErrors` multiset diff so pre-existing unrelated validation
  errors on `cfg` do not block an unrelated team edit, while any **new**
  validation error fails).
- Only after preview succeeds does `persistTeamsCandidate` call
  `SaveHomeFieldValue([]string{"teams"}, candidate.Teams)` (home layer
  `~/.goa/config.yaml`), and **only on save success** assigns
  `m.ctx.Config.Teams = candidate.Teams`.
- On validation failure: flashes `"Invalid team config: <err>"` and
  re-renders current page (or stays) with **0 file writes and 0 mutation of
  `m.ctx.Config`**. The old save-then-validate `"Saved with validation warning"`
  path is **removed**.
- Workflow saves use `saveTeamWorkflowCandidate` (`ValidateWorkflow()` then
  `candidate.Validate()`; failure flashes `"Invalid workflow: <err>"` with
  0 writes; success marks drift and saves).
- Editing an active team's definition calls `markActiveTeamDrift` (`MarkDrift`)
  in memory — it does **not** re-apply runtime session overrides automatically.

**Review policy picker (`openTeamReviewPolicy`):**
- Teams **with reviewers**: options are **only** `agent`, `framework`, `gated`;
  title `"Review policy (switch reviewer roles to worker for off):"`.
  Selecting `gated` when `ReviewGates.Triggers` is empty defaults triggers to
  `["turn_end"]`. (Never offers `off` with reviewers — prevents the
  self-defeating `off`+reviewers validation error and config wipe trap.)
- **Worker-only teams (no reviewers)**: options are `__inherit__` (label
  `(inherit)`, maps to `""` in memory/YAML — never writes literal
  `"__inherit__"`) and `off` (`Description: "no review — main and workers only"`).
  Never offers `agent`/`framework`/`gated` on worker-only teams.

**`Gated review:` page (`openTeamGates`) and triggers multi-select:**
- Rows (`Value` / label): `triggers` and `quorum` (`Quorum:` selector options
  `__inherit__` `(inherit)`, `all`, `any`; `__inherit__` → `""`).
- `openGatedTriggersMultiSelect` opens `ConfirmMulti` with title
  `"Gated review triggers"`, `defaultToggle`/editable mode, and options:
  - 5 toggle options (`Toggle: true`) in exact order: `turn_end`,
    `goal_complete`, `goal_turn`, `file_commit`, `run_complete` (`DefaultOn`
    set from current configured triggers).
  - Final action row index 5: `{ID: "apply", Label: "Apply selected triggers", Toggle: false}`.
- Production `ConfirmMultiFunc` (`internal/app/commandcontext.go`): on the TUI
  command loop (`ApplySync`) runs `HideAllOverlaysSync()` then
  `ShowConfirmMulti(...)`, so the underlying selector is closed and overlay
  stack depth is **1** (never `> 1`); input capture is on the card
  (`CaptureInput` true, `pendingInput` false). Results are delivered back via
  `app.apply` (re-entering command loop safely).
- Keys on `ConfirmMulti` card: Space toggles row under cursor; Up/Down move
  cursor; **Enter on a toggle row toggles it (does not apply)**; **Enter on
  `"Apply selected triggers"` applies**; **Esc cancels** (`res.Cancelled == true`).
- Callback `finishGatedTriggersMultiSelect`:
  - Ignores stale callbacks (`gen != m.pageGen`).
  - On Esc/cancel (`res.Cancelled`): writes nothing.
  - On apply: canonicalizes triggers (`canonicalSortedTriggers` — sorted
    alphabetically, deduplicated); if resulting set is **empty** while
    `EffectiveReview() == "gated"`, flashes
    `"Invalid team config: gated review requires at least one trigger"` and
    writes **0 bytes**, leaves in-memory triggers unchanged.
  - Otherwise previews + saves via `persistTeamsCandidate`, marks drift.
  - Always finishes with `m.replace(openTeamGates)` — returns to `"Gated review:"`
    exactly once with history depth unchanged (one Esc → team detail, next Esc
    → `Teams:` root).

**Other team subpages:**
- `Delegation:` selector: `__inherit__` (`""`), `agent`, `off`.
- `Defaults:` page rows (`Value`): `autonomy` (`Team autonomy:` picker with
  `__inherit__`, `yolo`, `confirm`, `review`, `solo`) and `turn_budget`
  (input prompt and flash strings in §5.4).

**Member detail (`openMemberDetail`, title `"Edit <team>.<member>:"`)** rows
in exact order:
1. `Model` — picker over configured models (`Member model:`) sets **only**
   `mem.Model`; an explicit `member.Provider` override is **preserved**
   (never clobbered by picking a model).
2. `Provider` (immediately after `Model`) — picker `Member provider:` with
   `(inherit)` (`__inherit__` → `""`) plus configured `providers[].id`s;
   description shows `<provider> (override; Model keeps provider)` or
   inherited provider hint.
3. `Mode`
4. `Thinking level`
5. `Role` — role picker (`main` / `reviewer` / `worker`); promoting to `main`
   demotes the previous main so `mains == 1` stays valid (`selectMemberRole`).
6. `Remove member` — candidate-validated (`mains != 1` refused on preview
   with 0 writes).

Member saves go through `saveMemberValidated` / candidate preview (`Config.Validate`
preview plus `noNewValidationErrors` and `normalizeTeamReviewForMembers` on
candidate) — on failure flashes and stays on page without persisting or
mutating `m.ctx.Config`.

**Workflow editor UI (`config_team_workflow.go`):**
- `Workflow (N stages)` page lists rows `"<i+1>. <member> — <prompt summary>"`,
  plus `"Add stage"` (lists members not yet used in workflow; hidden when all
  members already used) and `"Back"`.
- Stage editor rows: `Member`, `Prompt` (`ShowInput` prompt
  `"Stage prompt (Esc to cancel; submit empty to use default role prompt):"` —
  submitting empty saves `""` which uses default role prompt; Esc cancels
  without saving), `Loop back to` (`"none"` → stored `""` plus
  `"<member> (stage <j+1>)"` choices for earlier stages, storing the earlier
  **member name** — selector internal value `__none__` never persisted),
  `Max iterations` (integer `>= 0`; invalid input flashes
  `"Max iterations must be a non-negative integer (>= 0)"` and does not save;
  `0` = run once), `Move up`, `Move down`, `Remove stage` (refuses removal
  that breaks another stage's `loop_back_to`), `Back`.
- All stage list edits persist through `saveTeamWorkflowCandidate` (validated
  before write; failure flashes `"Invalid workflow: ..."` and writes nothing).

**Add-team wizard (`addTeamWizard`):**
1. `ShowInput` `"New team name (letters, digits, spaces, -, _, .):"` — invalid
   name flashes rule (with `NormalizeTeamNameSlug` suggestion re-prompted via
   `m.replace` when a non-empty slug differs); duplicate name flashes
   `Team <name> already exists`.
2. `Main member model:` picker → `Review policy:` picker with `agent`,
   `framework`, `gated`, `off` (`off` → solo team with no reviewer).
3. For non-`off` policies prompts reviewer model(s), then optional workflow
   stage configuration after save: asks `"Configure workflow stages?"` with
   options `"Yes, configure workflow stages"` and `"No, just open team details"`
   (default highlight `"no"`). Opens team detail afterwards (or workflow
   editor when yes).

### 8.4 Loader heals and startup repair (config errors never silently wipe models)

When a config file on disk has invalid **team review/policy/gate/delegation/
budget** fields, `CascadeLoader` heals them **in memory** during
`normalizeWithReport` before `cfg.Validate()` (`config/team_heal.go`):

**Field heal rules (applied in exact order, only when `def.ResolvedMembers()` succeeds):**
1. `review` (`Key` = `teams.definitions.<name>.review`):
   - Unknown policy string → `"agent"` if reviewers exist else `"off"`.
   - `agent`/`framework`/`gated` with 0 reviewers → `"off"`.
   - `off` with reviewers present → `"agent"` (**keeps reviewer members and
     their model/provider bindings** — never deletes or demotes them in memory).
2. `review_gates.triggers`: unknown trigger entries dropped. If dropping
   leaves 0 valid triggers and `Review == "gated"` → `["turn_end"]`; `gated`
   with already-empty triggers → `["turn_end"]`.
3. `review_gates.quorum`: not in `{"", "all", "any"}` → memory `""` (meaning
   inherit default `"all"`; heal display `Fixed` is `"all"`).
4. `delegation`: not in `{"", "agent", "off"}` → memory `""` (meaning inherit
   default `"agent"`; heal display `Fixed` is `"agent"`).
5. `defaults.turn_budget`: `< 0` → `0`.

**Last-resort structural safety net (`recoverInvalidTeamsOnly`):**
- Runs inside `loadCascade(useLayers=true)` only when `cfg.Validate()` still
  fails **after** field heals, and commits to memory **only** if a candidate
  copy with those invalid teams removed (and dangling `Teams.Active` cleared)
  passes full `cfg.Validate()` — non-team errors never drop teams, and
  `tools.delegate_to.roles` bindings are validated against the candidate's
  surviving team member names (so bindings to surviving members are kept and
  bindings left dangling by a drop fall back to defaults).
- For each team definition still failing `validateSingleTeamDefinition`,
  deletes **only** that invalid team definition from memory (`Fixed: "removed"`,
  `Key: "teams.definitions.<name>"`), never touching `models`, `providers`,
  or valid teams. Clears `Teams.Active` if it pointed to a dropped team.
- Re-runs full `cfg.Validate()` and returns normally (with `rep.UsedDefaults == false`,
  `rep.FallbackErr == nil`) only if the whole config now validates. Only if
  full validation still fails does `LoadWithReport` fall back to embedded
  defaults (`rep.FallbackErr != nil`, `rep.UsedDefaults = true`). **User YAML
  on disk is never rewritten by `recoverInvalidTeamsOnly`.**

**Reporting and startup UI (`Heal`, `announceConfigIssues`, `offerConfigRepair`):**
- Each heal appends `Heal{Source, Key, Bad, Fixed, Reason}` to `LoadReport.Healed`
  (`Describe()` in `config/loader_yaml.go` formats
  `"<Key> in <Source>: <quote(Bad)> is invalid — <Reason>; <fix>"` where
  `quote(v)` is `strconv.Quote(v)` or `(empty)` for `""`, and `<fix>` is
  `"loaded as " + quote(Fixed)` when `Fixed != ""` else
  `"override dropped, goa derives the value automatically"`) and
  emits a `DiagnosticWarning`.
- Healed-only loads have `rep.UsedDefaults == false`, `rep.FallbackErr == nil`,
  and `rep.Dropped` empty — so:
  - Interactive `ConfigWatcher` **accepts and applies** them live (watcher
    skips only `err != nil || rep == nil || rep.FallbackErr != nil ||
    rep.UsedDefaults || len(rep.Dropped) > 0`).
  - `goa config` CLI accepts them (in-memory healed values used).
  - `/config:reload` also accepts them (refuses only `FallbackErr`/`UsedDefaults`/
    any `rep.Dropped` — note `/config:reload` is stricter than CLI on `Dropped`,
    and host `loadStrictCascadeForReload` does not block on `Healed`).
  - They are **not** defaults fallback — startup never flashes
    `"starting with the default configuration"` for team heals.
- At interactive startup (after `engine.RunLoops()`):
  - `announceConfigIssues` flashes for each heal:
    `"Config corrected in memory, file unchanged: " + h.Describe()`.
  - `offerConfigRepair` shows a closed `ClarifyCard` in transcript plus closed
    `ShowSelector` overlay titled **`"Repair configuration files?"`** (no
    free-text input row — will not lock into a `search>` prompt) with rows:
    - row 0 (default highlighted): `"Yes — write corrected values (backup kept)"`
    - row 1: `"No — leave the files; I'll fix them"`
  - **Yes (Enter on row 0)**: `RepairLayerFile` applies field heals and
    structural team pruning to the YAML AST, writes a byte-exact backup file
    `<file>.bak-<timestamp>` first, and replaces the layer file (also deletes
    `teams.active` in file if its team definition was pruned). Flashes
    `"Repaired N file(s) — the corrections are on disk now and load as-is."`
    (with per-file backup details, or `"Nothing needed rewriting — the files already match the loaded configuration."`
    when nothing changed).
  - **No or Esc**: leaves user YAML **byte-identical**, creates **0 `.bak`
    files**, closes the selector overlay (transcript `ClarifyCard` bubble
    remains in chat by design), and flashes
    `"Config files left unchanged — goa keeps applying the corrections in memory and will ask again on every start."`
    Corrections stay active in memory and repair is offered again on next start.

## 9. Persistence and observability summary

| Data / signal | Where it lives at HEAD |
|---|---|
| `teams.active` | Local layer `<project>/.goa/config.local.yaml` when set via `/team` activate/off, `/config` Active team, or `goa config set teams.active` (local persist rule; explicit clear/remove deletes local override). Written to home only if a full `teams` section save (`SaveHomeFieldValue(["teams"], candidate.Teams)`) happens while `candidate.Teams.Active` is non-empty — local layer still wins when non-empty. |
| `teams.definitions` and `defaults` | Home layer `<home>/.goa/config.yaml` via `/config → Teams` (`SaveHomeFieldValue(["teams"], ...)`), `/team remove` (`SaveHomeFieldValue(["teams", "definitions"], ...)`), or explicit `goa config set teams.definitions.<name>` (home default, or highest existing layer for whole-entry placement). |
| Session model/mode/thinking/agent-driven/autonomy/turn budget overrides from teams | **In memory only** — restored from `sessionSnapshot` on switch/deactivate; `SuppressModelPersistence(true)` prevents team main model leaking into saved `active_model`/`active_provider`. |
| Goal `team` binding | `team` field on goal records and queued goals (`upcoming-goals.json` via goal queue store, `json:"team,omitempty"`). |
| Goal `team` bindings on runs / `/orchestrate` | Not applicable at HEAD (`/orchestrate` has no `--team` binding). |
| Team transition events (`team.activated` / `team.deactivated` with `overlay`, `review` fields) | Emitted to `Manager`'s optional `emitLog` callback when non-nil (used in tests); production wiring passes `nil` (`subsystems_assembly.go`), so **no `team-events.jsonl` file is written** and no separate team telemetry DB events are emitted. User-visible announcements come from `SetChangeCallback` chat flashes (§8.2), footer badge (§8.2), `⚑`/`companion` review messages and `CommMessage` feedback delivery. |

## 10. Worked examples

All examples below assume model IDs `main-model`, `fast-model`, `review-model`
and provider IDs `local` exist in `models:`/`providers:` (exact IDs used by the
`Example providers and models` fixture in `goa://CONFIGURATION`).

### 10.1 Session pair activated via `/team`

```yaml
# home or project config.yaml
teams:
  definitions:
    deep-work:
      main:      { model: main-model, thinking_level: high }
      companion: { model: review-model, thinking_level: low }
      review: agent
```

```
/team:activate:deep-work
```

Activates `deep-work` for the session and writes `teams.active: deep-work` to
`<project>/.goa/config.local.yaml`. Main session model becomes `main-model`
(thinking `high`), first reviewer `review-model` is pool-registered under both
`companion` and `review-model` member name, `review: agent` installs quorum
override on `request_review` (returning `"Team review quorum approved (no changes requested)."`
on pass as tool result), and **no turn or model message is started**. The user
then prompts normally. `/team off` restores the previous model/thinking/mode/review
state and removes local `teams.active`.

### 10.2 Goal-bound overlay via `goal` tool

Have the model call the `goal` tool with:

```json
{
  "action": "create",
  "objective": "Fix flaky auth tests without weakening assertions",
  "completionCriterion": "go test -count=5 ./auth/... passes",
  "team": "local-pair"
}
```

While that goal is active, `GoalDriver` applies `local-pair` as goal overlay
(`Goal overlay: local-pair (governs until the bound goal ends)` in
`/team:status`). Manual `/team activate` is refused while the overlay governs.
When the goal leaves active state, the driver removes the overlay and restores
the prior session team (if any) and model/thinking/mode state. `teams.active`
on disk is never modified by the overlay.

### 10.3 Gated review as a pre-done-gate auditor

```yaml
teams:
  definitions:
    audited:
      main:      { model: main-model, mode: coder, thinking_level: high }
      companion: { model: review-model, mode: reviewer, thinking_level: medium }
      review: gated
      review_gates:
        triggers: [file_commit, goal_complete]
        quorum: all
      defaults:
        autonomy: confirm
        turn_budget: 40
```

Activate with `/team activate audited`. Effect:
- `file_commit` runs at most one quorum review per turn with a successful
  `write`/`edit` or new git `HEAD`, asynchronously. Approve → silent.
  `REQUEST_CHANGES` → feedback delivered via `DeliverReviewFeedback` on the
  agent bus (`max_companion_cycles` bound applies).
- `goal_complete` runs synchronously before done-gate challenge on model
  `goal` `complete`. `VERDICT: APPROVE` (case-insensitive last non-empty line
  `VERDICT: APPROVE`) → normal done-gate runs next. Missing marker or
  `VERDICT: REQUEST_CHANGES` → fail-safe reject with header
  `"Team review REJECTED the completion (review: gated, trigger goal_complete). Reviewer findings:"`,
  goal stays active, done-gate challenge not consumed.
- Internal review rounds do **not** require `tools.enabled.request_review: true`.

### 10.4 Multi-member workflow with loop-back and quorum

```yaml
teams:
  definitions:
    release-crew:
      members:
        lead: { model: main-model, mode: coder, role: main, thinking_level: high }
        qa:   { model: review-model, mode: reviewer, role: reviewer, thinking_level: medium }
      review: agent
      review_gates:
        quorum: any
      delegation: agent
      workflow:
        - member: lead
          prompt: "Solve the task completely:\n{{.UserInput}}"
        - member: qa
          prompt: "Review the solution against the task and list concrete defects:\n{{.UserInput}}"
          loop_back_to: lead
          max_iterations: 2
```

Run with `/team run release-crew Fix the off-by-one bug in pagination`.
The chain summary is `lead → qa⇄lead`. After `qa` finishes, control loops back
to `lead` at most `max(0, 2)` times before finishing. `/team run` activates
`release-crew` for the session in memory (`teams.active` on disk unchanged),
refuses concurrent runs, and cancels cleanly on Esc.

### 10.5 Same model, different thinking levels per member

```yaml
teams:
  definitions:
    two-speed:
      members:
        lead:   { model: main-model, role: main,     thinking_level: high }
        critic: { model: main-model, role: reviewer, thinking_level: low  }
      review: agent
```

Both members reference `main-model` (`models[].id`), but `lead` drives session
thinking at `high` (`TeamMemberEffectiveThinking`) while `critic` runs pool
role `critic` with `ReasoningEffort` `low` (`TeamMemberThinking`). Neither
mutates `models[].thinking_level` in YAML.

### 10.6 Configuring teams from outside a repository (no source, no UI)

From any working directory without `go.mod` or `docs/`:

```sh
goa config set teams.definitions.qa-team '{"description":"Pair review team","members":{"lead":{"model":"main-model","provider":"local","thinking_level":"medium","role":"main"},"critic":{"model":"review-model","provider":"local","thinking_level":"high","role":"reviewer"}},"review":"agent","delegation":"agent"}'
goa config set teams.active qa-team
goa config get teams.active
goa config get teams.definitions.qa-team
```

- First command persists the complete team definition to home
  `<home>/.goa/config.yaml` (default home layer for `teams.definitions.<name>`)
  after strict validation.
- Second persists `teams.active: qa-team` to local
  `<workDir>/.goa/config.local.yaml`.
- If the interactive `goa` TUI is running in `<workDir>`, `ConfigWatcher`
  picks up the clean file changes (including late-created `config.local.yaml`
  in an existing `.goa` directory on debounce) and applies `teams.active`
  activation live; `/config:reload` forces strict reload immediately.

## 11. Current scope boundaries

- No automatic session-level multi-stage handoff loop from `members` alone:
  non-main members are pool-registered and available for `delegate_to` and
  `review` rounds; ordered multi-stage execution runs through explicit
  `workflow` stages (`/team:run`) or orchestrator runs (`/orchestrate`).
- `delegation: off` scopes to `delegate_to` only (all targets denied + prompt
  availability omitted); it does not disable `agent`/`agent_swarm` or `request_review`.
- `review: framework` minor review uses pool `"companion"` (first reviewer
  alias). Multi-reviewer quorum fan-out is provided by `review: agent`
  (`request_review` override) and `review: gated` (`ReviewGate`).
- `review: off` is intentionally invalid alongside reviewer members; switch
  reviewers to `role: worker` for non-destructive `off` (or let loader heal
  `off`+reviewers to `agent` in memory with reviewer bindings preserved).
- Historical pre-implementation design proposals and open questions are not
  runtime behavior — for behavior always rely on this reference,
  `goa://CONFIGURATION`, `goa://TOOLS`, and `goa://COMMANDS`.
