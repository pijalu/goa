<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Goa User Guide

> **Terminal-native AI coding agent with multi-agent collaboration, workflow automation, and full LLM transparency.**

This guide covers core usage, multi-agent features (Workflows, Orchestrator,
and Companion), and configuration references.

If you're new to Goa, start with the [Quick Start](#0-quick-start) section
below, then explore the features that match your workflow.

## Table of Contents

0. [Quick Start](#0-quick-start)
1. [Workflows — Multi-Stage Pipelines](#1-workflows--multi-stage-pipelines)
2. [Orchestrator — Multi-Agent Topologies](#2-orchestrator--multi-agent-topologies)
3. [Companion — Sub-Agent Code Review](#3-companion--sub-agent-code-review)
4. [Feature Comparison](#4-feature-comparison)
5. [Configuration Reference](#5-configuration-reference)
6. [Provider Quota](#6-provider-quota--usage-tracking)
7. [Web UI — Goa in the Browser](#7-web-ui--goa-in-the-browser)
8. [Images](#8-images)
8a. [Generating images](#8a-generating-images)

---

## 0. Quick Start

### First Run

```bash
# Build from source
make build

# Start Goa — first run launches the setup wizard
./goa
```

The setup wizard walks you through:
1. Configuring an LLM provider (endpoint, model, API key)
2. Selecting an agent profile (coder, planner, reviewer)
3. Choosing an execution mode (yolo, confirm, review)

After setup, you'll see the main TUI screen with a chat viewport, status bar,
and input line at the bottom.

### Basic Usage

Type your request at the prompt and press `Enter`. Goa sends your message to
the configured LLM, which streams its response, thinking blocks, and tool calls
into the chat viewport.

**Example conversation:**
```
> read the file cmd/goa/main.go and explain it
```

The agent will:
1. Read the file using the `read` tool
2. Analyze the code
3. Return a formatted explanation

### Key Concepts

| Concept | Description |
|---------|-------------|
| **Slash commands** | Type `/` to browse commands such as help, mode, model, and skills |
| **Execution Mode** | Controls tool approval: `yolo` (auto), `confirm` (pause before tools), `review` (queue writes) |
| **Agent Mode** | Your role: `coder` (default), `planner`, `reviewer` |
| **Tools** | Agent capabilities: read, write, edit, search, bash, and more |
| **Skills** | Reusable prompt templates for specialized tasks |

### Common First Commands

```
/help                  → List all commands and setup tips
/mode:coder            → Switch to coder mode
/model gpt-4o          → Switch models
/session:new           → Start a fresh session
```

### Getting Help

- `/help` — list all commands
- `/help <command>` — detailed help for a specific command
- `/docs` — list all embedded documentation
- `/docs:TOPIC` — read a specific document (e.g., `/docs:TOOLS`)
- `/hotkeys` — show keyboard shortcuts
- `/cmd?` — short help for any command
- `/cmd??` — long help for any command

---

## 1. Workflows — Multi-Stage Pipelines

Workflows let you define **multi-stage, multi-agent pipelines** where different
agent roles (planner, coder, reviewer) execute sequentially, each building on
the previous stage's output.

```
Workflow "Implement Feature"
  │
  ├── Stage 1: Plan     → planner agent
  ├── Stage 2: Implement → coder agent
  └── Stage 3: Review   → reviewer agent
```

### When to Use Workflows

- **Structured multi-step tasks** — you need a plan before you code, a review
  after you code.
- **Role separation** — different LLM models for different roles (e.g., a
  powerful planner model, a fast coder model).
- **Reproducible pipelines** — you run the same workflow repeatedly with
  different inputs.

### Built-in Workflows

| Workflow | Stages | Description |
|----------|--------|-------------|
| `implement-feature` | Plan → Implement → Review | Full feature implementation pipeline |
| `review-changes` | Review | Quick review of uncommitted changes |

### Running a Workflow

Use the `/workflows` command:

```
/workflows:list                        → List all available workflows
/workflows:show implement-feature      → Show detailed info about a workflow
/workflows:run:implement-feature       → Run with interactive input prompt
/workflows:implement-feature           → Shorthand (same as above)
/workflows:run:implement-feature "Add OAuth login"  → Run with direct input
/workflows:cancel                      → Cancel a running workflow
```

The `:run:` colon syntax enables tab completion:

```
/workflows:⭾    → Tab completes to /workflows:run:
/workflows:run:⭾ → Tab completes workflow names
```

### How Workflows Work

#### Agent Team Model

When a workflow starts, Goa creates a pool of agents — one for each role
defined in the workflow stages. They are registered on a shared **AgentBus**
that allows inter-agent messaging.

1. **All agents are pre-created** in a pool
2. They register on a shared **AgentBus** — each agent can message any other
3. Only the **current stage agent** is actively running at any one time
4. When the active agent calls `workflows_next`, the orchestrator:
   - Marks the current stage as complete
   - Starts the next stage agent with accumulated context
5. Agents use `send_message` / `receive_message` tools to communicate

#### Tool Availability Per Role

| Tool | Planner | Coder | Reviewer |
|------|---------|-------|----------|
| `send_message` | ✅ | ✅ | ✅ |
| `receive_message` | ✅ | ✅ | ✅ |
| `workflows_next` | ✅ | ✅ | ✅ |
| `read` | ❌ | ✅ | ✅ |
| `edit` | ❌ | ✅ | ❌ |
| `bash` | ❌ | ✅ | ❌ |
| `write` | ❌ | ✅ | ❌ |

#### Stage Flow Example

```
User: /workflows:run:implement-feature "Build a chat UI"

      [system] Starting workflow: Implement Feature

Stage 1 (planner):
  - Reads the user request
  - May ask one clarification question at a time:
      Summary: <what's understood>
      Question: <one question>
      Options: <possible answers>
  - Creates a detailed implementation plan
  - Calls workflows_next

Stage 2 (coder):
  - Reads the plan from conversation history
  - Can message the planner for clarification via send_message
  - Implements using tools (write, edit, bash, etc.)
  - Calls workflows_next

Stage 3 (reviewer):
  - Reviews the implementation
  - Can request fixes from coder via send_message
  - Calls workflows_next → workflow complete
```

### Creating Custom Workflows

Workflows are defined in the `workflows/` directory at the project root (or
`~/.goa/workflows/` for user-level custom workflows).

#### Directory Structure

```
workflows/
  implement-feature/
    definition.yaml      # Workflow stages configuration
    plan.md              # Planner stage prompt
    implement.md         # Coder stage prompt
    review.md            # Reviewer stage prompt
  my-custom-workflow/
    definition.yaml
    stage1.md
    stage2.md
```

#### `definition.yaml` Format

```yaml
id: my-custom-workflow
name: My Custom Workflow
description: Automate a custom multi-step process
stages:
  - id: stage1
    name: Stage One
    agent: planner
    prompt: stage1.md         # Relative to workflow directory

  - id: stage2
    name: Stage Two
    agent: coder
    prompt: stage2.md

  - id: stage3
    name: Stage Three
    agent: reviewer
    prompt: prompts://my-shared-prompt  # From prompt registry
```

#### Prompt Resolution

Prompts are resolved in this order:
1. **Relative file path** — resolved against the workflow directory
2. **`prompts://` URI** — resolved from the shared prompt registry
3. **Inline text** — returned as-is

Relative paths take precedence over `prompts://` URIs, allowing workflows to
override shared prompts.

### PipelineRun Lifecycle

| Method | Description |
|--------|-------------|
| `NewPipelineRun(pipeline)` | Create a new run with all stages pending |
| `NextStage()` | Advance to next stage, mark previous as complete |
| `CompleteStage(id)` | Mark a specific stage as completed |
| `Cancel()` | Cancel the run |
| `StatusSnapshot()` | Thread-safe snapshot of current state |

### Tips

- **Use different models for different roles.** Configure a powerful model for
  the planner and a fast one for the coder in your config.
- **Keep stage prompts focused.** Each stage prompt should describe only what
  that agent needs to do, not re-explain the whole workflow.
- **Use `send_message` for clarification.** The coder can ask the planner
  questions mid-implementation without waiting for the next workflow run.

---

## 2. Orchestrator — Multi-Agent Topologies

The orchestrator runs **multi-agent orchestration with per-run topology
selection**: you choose how agents collaborate (hub, fanout, or pipeline)
for each run. It sits above the workflow system and provides:

- **Topology selection** per run — hub, fanout, or pipeline
- **Named orchestration templates** — reusable topology + optional `entry_role`
  (request-receiving role) + complete role bindings (`orchestrator.templates`)
  with an optional `default_template`, plus a shipped built-in `default` template
- **Bounded agent pool** with per-model and total concurrency caps
- **Live TUI observability** — labelled agent streams in the chat, full-width
  per-role footer rows with thinking level and per-provider quota, and
  per-delegation views
- **Steering** — inject guidance into running agents via `Ctrl+x` target picker,
  direct input, or `/orchestrate:steer`
- **Goal binding** — automatic objective tracking with budget enforcement in
  goal-enabled hosts
- **Event sourcing** — every run is persisted and resumable from its snapshot

### When to Use the Orchestrator

- **Complex research tasks** — use hub topology to delegate sub-questions to
  specialist agents.
- **Parallel analysis** — use fanout to run multiple agents simultaneously on
  independent aspects of a problem.
- **Sequenced delegation** — use pipeline for stages that depend on each
  other's output.
- **Long-running tasks** — runs are persisted and resumable even after a
  crash.
- **Goal-bound work** — attach a budget and completion criteria to the run.

### Topologies

#### Hub Topology

The coordinator agent (the `entry_role` role — template `entry_role` →
`orchestrator.defaults.entry_role` → `orchestrator`) acts as a **hub**: it plans
and delegates sub-tasks to specialist roles and synthesizes verified answers.
The built-in `hub_orchestrator.md` workflow defines six stages with clear owners:
(1) intake/clarification (`ask_user` only for blocking ambiguity), (2) plan
(coordinator or `planner` role when present), (3) implementation (delegated to
`executor`/`coder`/domain specialist — the coordinator does not edit files
itself by default), (4) review (delegated to `reviewer` when present, else
labelled read-only self-review), (5) bounded rework (`rework` at most 3 rounds
per issue), and (6) honest final synthesis (no tool calls, exact paths and
commands actually run).

Specialists are context-isolated (they see only their specialist prompt and the
brief you pass) and report with `STATUS: PASS` / `STATUS: ISSUES` /
`STATUS: BLOCKED` (plus `Summary`, `Files`, `Verification`, `Issues`,
`Next steps`) so the coordinator knows exactly what to rework or accept. Each
role has its own prompt (inline `prompt` > `<promptDir>/orchestrate/roles/<role>.md`,
on top of built-in role focus for specialists or the workflow template for the
coordinator), and the coordinator defaults to read-only inspection tools plus
`delegate`, `rework`, and `ask_user` unless you set `allowed_tools` explicitly.

```
                      ┌──────────────┐
         ┌─────────── │ Orchestrator │ ───────────┐
         │            └──────────────┘            │
         ▼                                        ▼
  ┌──────────────┐                        ┌──────────────┐
  │  Specialist   │                        │  Specialist   │
  │  (coder)      │                        │  (planner)    │
  └──────────────┘                        └──────────────┘
```

**Use when:** you want a model to decide how to decompose and delegate work.
Best for open-ended research or complex tasks with unknown structure.

#### Fanout Topology

Every **managed** role (every role other than `coordinatorRole()` and
`orchestrator`) runs **one turn in parallel** against the objective (subject to
pool caps). Fastest topology for independent specialists. Requires at least one
managed role.

```
         ┌──────────────────┐
         │    Objective      │
         └────────┬─────────┘
                  │
     ┌────────────┼────────────┐
     ▼            ▼            ▼
┌────────┐ ┌────────┐ ┌────────┐
│ Agent 1 │ │ Agent 2 │ │ Agent 3 │
│ (coder) │ │(planner)│ │(reviewer)│
└────────┘ └────────┘ └────────┘
```

**Use when:** you have independent aspects of a problem that can be explored
simultaneously. Fastest completion time.

#### Pipeline Topology

Managed roles run **sequentially in lexicographic (sorted role-name) order** (not
YAML order); each agent's last message plus the original objective is carried
forward as context to the next stage.

```
   Agent 1    →    Agent 2    →    Agent 3
  (planner)       (coder)        (reviewer)
```

**Use when:** stages have strict dependencies — a review must happen after
implementation, which must happen after planning.

### Configuration

Configure orchestrator roles, named templates, pool limits, and defaults in your
config (see [ORCHESTRATOR.md](ORCHESTRATOR.md) and
[CONFIGURATION.md](CONFIGURATION.md#orchestrator-and-named-templates)):

```yaml
orchestrator:
  # Legacy roles — used by "Legacy roles / active model" in the picker or
  # noninteractive runs with no default_template and empty orchestrator.templates.
  roles:
    orchestrator:
      model: main                      # "main" = active session model at run start
    coder:
      model: claude-sonnet-4-20250514
      provider: anthropic              # Optional for legacy roles; optional on model: main
      allowed_tools: [bash, edit]      # Optional tool allowlist
      prompt: |                        # Role instructions ("a role = a prompt")
        Implement the delegated task and run targeted tests.
    reviewer:
      model: claude-sonnet-4-20250514
  # Named templates — topology + optional entry_role + role map. Template IDs
  # allow 1-64 runes (letter/digit start; letters/digits/ASCII space/._- after,
  # e.g. "My orchestrator"). Non-main template roles must set provider + model;
  # model: main may omit provider. Role names canonicalized lowercase.
  # Fanout/pipeline need >=1 managed role.
  default_template: review             # optional: noninteractive default and picker preselect
  templates:
    review:
      topology: hub                    # hub | fanout | pipeline (lowercase, required)
      entry_role: orchestrator         # optional: which role receives the request in hub
      roles:
        orchestrator:
          model: main                  # Binds active session model at run start only
          thinking_level: xhigh        # off|minimal|low|medium|high|xhigh (omit = inherit)
          prompt: |
            Coordinate: plan, delegate implementation to worker, then review.
        worker:
          provider: anthropic
          model: claude-sonnet-4-20250514
          allowed_tools: [read, write, edit, bash]
  pool:
    max_total_agents: 4                # Total concurrent agents (embedded default 8)
    max_agents_per_model:
      claude-sonnet-4-20250514: 2      # Per-model concurrency cap (each >= 1)
  defaults:
    topology: hub                      # Default topology (embedded default hub)
    # entry_role: orchestrator         # Global hub request-receiving role
    # idle_summarize_seconds: 300      # YAML-only; default 300s; 0 disables idle summarize
```

A built-in `default` template (hub with `orchestrator`, `executor`, `reviewer`, all
`model: main`, adapted role prompts, `entry_role: orchestrator`, and read-only
reviewer tools) is included in effective templates unless you define
`orchestrator.templates.default`.

Role names are **case-insensitive** and canonicalized to lowercase (two keys that
differ only in case are rejected; role names contain no whitespace, unlike
template IDs). Manage roles, templates, the default template, and the global
request-receiving role under `/config → Orchestrator` (`Roles`, `Templates`,
`Request role (entry_role)`), via `/orchestrate:manage`,
or `+` / `+ New template` in the `/orchestrate` picker:

- **Global roles** (`/config → Orchestrator → Roles`, `Orchestrator roles:`
  list): `+` (with an empty filter, or the `— add role —` row) opens a buffered
  `name → Model & provider → thinking → Role prompt (<role>):` flow; `-` confirms
  removal and `e` opens `Edit role <name>:` (`Model & provider`, `Thinking
  level`, `Instructions / prompt`, `Allowed tools`, `Remove role`). `Model &
  provider` picks model and provider atomically (`main (same as default —
  active session model)` first, then catalog models, then `— other model —`,
  which must resolve to `main` or a configured `models[].id` or is rejected
  with a flash). `Role prompt (<role>):` offers presets `orchestration` (preset
  key `orchestrator`), `reviewer`, and `executor` — rendered for the actual role
  name and reusing built-in role prompts plus reviewer checklist / coding-posture
  sections — alongside `Keep current prompt` (when non-empty), `Custom prompt…`,
  and `(no extra prompt)`.
- **New templates (roles first)**: `Template ID:` (free-form, e.g. `My
  orchestrator`) → `Template roles (<id>):` list (`+` opens the known-role
  dropdown `Add role (<id>):` with `orchestrator`/`reviewer`/`executor` preset
  entries showing prompt previews and omitting names already in the draft,
  other global roles, and `Custom role name…`; `-` removes immediately from the
  draft with neighbor highlight and `entry_role` cleanup; `e` edits on
  `Editable` rows via `Role <name>:`; `Continue` proceeds) → `Template
  topology:` → `New template <id>:` hub → `Save template`. The role add sub-flow
  buffers `model → thinking → prompt` and commits only at the end (cancelling
  any sub-step adds nothing); `Role <name>:` rows are `Model & provider`,
  `Thinking level`, `Instructions / prompt`, `Allowed tools`, `Context window`,
  `Max tokens`, `Remove role` (confirmed), and `Back to roles list`. Nothing
  touches disk until `Save template`.
- **Default template & customization**: `Default template:` (via the `Default
  template` row on `Orchestrator templates:` or `Default template on save:` on
  the draft hub) offers sorted effective IDs plus `customized` and `(none)`.
  `customized` opens a model-customization wizard on the valid current
  `default_template` (else built-in `default`): per-role `Role model` + `Role
  thinking level` (or `same as default for all roles`), a multiline `Review &
  save models (<baseID>):` summary, and three single-write save targets (`Save
  as <baseID> user override & set default`, `Save as new template & set
  default`, `Save as new template only` with non-existing validated new ID). It
  never changes `active_model`/`active_provider` and warns when a
  higher-precedence project/local layer overrides the saved home value.

Saves write home config only on explicit confirmation and update the running
session; higher-precedence project/local layers still override home values.
Hand-edited YAML changes (such as `idle_summarize_seconds`) require restarting
Goa (or `/config:reload` for the config cascade). Idle summarize keeps waiting
orchestration models' provider caches warm by summarizing after
`idle_summarize_seconds` (default 300s = 5 minutes; `0` disables; otherwise an
explicit `context_compression.idle_summarize.delay_seconds` or `300`). The
timer also fires during in-flight tool calls and user-question waits (such as
`ask_user_question` or `ask_user`), compressing the conversation before the
open tool call and appending the tool call request/reply after the checkpoint.

### Command Reference

The slash router is **colon-only** (`:` separates arguments, `,` separates
`key=value` options on `new`). Space-separated subcommand forms like
`/orchestrate new hub ...`, `/orchestrate list`, or `/orchestrate manage` are
**not** resolved by the slash router (use `:manage`, `:list`, `:new`, etc.; the
space-before-colon template marker `/orchestrate new :template:review` is a
router-supported form). Tab completions emit clean `template:<id>` (or
`new:template:<id>`) values — never `::` double colons or placeholder rows.

Template IDs are free-form (`ValidateOrchestratorTemplateID`: 1–64 runes, no
leading/trailing whitespace, first rune Unicode letter or digit, remaining runes
letters, digits, ASCII space, `.`, `_`, or `-`; case-sensitive keys), so names
like `My orchestrator` and `Équipe QA` work inline. Because options split at the
first comma and the router head splits at the first `:`, these parse:
`/orchestrate:template:My orchestrator`,
`/orchestrate:template:My orchestrator,topology=fanout`,
`/orchestrate:template=My orchestrator`,
`/orchestrate:new:template=My orchestrator,topology=pipeline`, and
`/orchestrate:new:template:My orchestrator`. Prefer a `:` before the template
token (a space-only colon-less line is not routed). Tab completion crosses
spaces when a real completion candidate still matches the entire command prefix
up to the cursor: `/orchestrate:template:My ` → type `orche` → `Tab` yields
`/orchestrate:template:My orchestrator` in one step with no duplicated
`template:`, while free-text objective tokens such as
`/orchestrate:new:objective=Fix race condition` keep last-word completion.

```
/orchestrate                                                → Direct new run: template picker → objective → run
/orchestrator                                               → Same direct flow (alias)
/orchestrate:manage                                         → Orchestrate manage menu (templates, roles, entry_role, ...)
/orchestrate:new                                            → New run (template picker, then objective prompt)
/orchestrate:new:topology=hub,objective=Research X          → New run with explicit topology + objective
/orchestrate:new:topology=fanout,objective=Analyze X        → Fanout run (managed roles in parallel)
/orchestrate:new:topology=pipeline,objective=Build X        → Pipeline run (managed roles in sorted order)
/orchestrate:template:review                                → Template run using template "review"
/orchestrate :template:review                               → Same template selection after a space
/orchestrate new :template:review                           → Same with explicit "new"
/orchestrate:new:template=review,objective=Review auth      → Template run with inline objective
/orchestrate:template:My orchestrator                       → Template run with free-form spaced ID "My orchestrator"
/orchestrate:template:My orchestrator,topology=fanout       → Spaced template ID with comma-separated options
/orchestrate:list                                           → Interactive run selector (pick one to resume)
/orchestrate:resume:id=<run-id>                             → Resume a persisted unfinished run
/orchestrate:delete:id=<run-id>                             → Delete a run (confirm=true skips prompt)
/orchestrate:steer:id=all,message=consider edge cases       → Broadcast to all agents
/orchestrate:steer:id=orchestrator,message=stay focused     → Steer orchestrator (alias id=orch)
/orchestrate:steer:id=coder-1,message=use func options      → Steer a specific live agent ID
/orchestrate:tab:stats                                      → Select internal view tab (stats/conversation/1/2)
/orchestrate:browser                                        → Two-pane run browser overlay
```

Shorthand aliases (`/orch`, `/orchestration`, and `/orchestrator` all work, e.g.
`/orchestrator:manage` and `/orch:manage` too):

```
/orch:template:review
/orch:list
/orch:resume:id=happy.hare
```

For a new run without an explicit template:

- **Interactive** (native TUI and WebUI both have picker/input callbacks): bare
  `/orchestrate` goes straight to `Orchestration template:` — effective template
  IDs sorted in lexicographic order (`PreserveOrder`), including built-in
  `default` (`default (built-in)` and `NonDeletable` until a user override exists;
  initially highlighted when `default_template` is unset), `<id> (default)` when
  `id` matches a valid `default_template` (and initially highlighted instead),
  then `Legacy roles / active model` and `+ New template` (both `NonDeletable`).
  - Press `+` (or pick `+ New template`) to open the roles-first creation wizard
    (`Template ID:` → `Template roles (<id>):` known-role dropdown list →
    `Template topology:` → `New template <id>:` hub): saves only on explicit
    `Save template` and returns to the picker preselecting the new ID **without**
    starting a run.
  - Press `-` (or `Delete`) on a user template row to confirm `Delete template
    <id>?` (default `no`); confirming deletes it (atomically clearing
    `default_template` when deleting the default) and reopens the picker.
    Non-deletable rows ignore `-`/`Delete` and hide the `- delete` footer hint
    when nothing is deletable.
  - Picking a template or `Legacy roles / active model` prompts for the
    objective. Cancelling writes nothing and starts nothing.
  - `Orchestrate manage:` (from `/orchestrate:manage`) lists `new`, `templates`,
    `roles`, `request role (entry_role)`, `resume`, `list`, `delete`, `browser`,
    and `steer`. `Esc` from a config page opened there returns to that menu.
- **Noninteractive** (no picker/input callbacks): uses `default_template` when
  set (checked against effective templates, so `default_template: "default"`
  works); without `default_template`, uses legacy `orchestrator.roles`
  (synthesizing `orchestrator`, `coder`, `reviewer` on `active_model` when `roles`
  is empty and `active_model` is set) only when user `orchestrator.templates` is
  empty — built-in `default` is not auto-chosen noninteractively unless
  `default_template: "default"` is set; when user templates exist without
  `default_template`, fails explicitly listing sorted user template IDs and
  asking for `:template:<id>` or a `default_template`.

Template selection never changes `active_model` or `active_provider` and
non-`main` template roles never fall back to the active model; only roles with
`model: main` intentionally bind to `active_model` at run start on the cloned run
config (resolving `provider` from `role.provider`, else the model's catalog
provider, else `active_provider`). Topology precedence is: explicit run
`topology` → template `topology` → `orchestrator.defaults.topology` → `hub`.

### Live Run View

While an orchestration run is active, the main chat stays visible and streams the
coordinator and every specialist as labelled blocks (thinking, content, tool
calls with results), with cards such as `▶ role (model) started` and
`↳ role ← task` and finish markers (`■ <role> ok`, `■ <role> cancelled`, or
`■ <role> crashed: <reason>` for real failures).

Below the input line, the **footer** keeps **line 1** with workdir/git branch
(`⎇ branch` when width > 50) on the left and the mode/profile badge on the right,
then shows **up to 5 full-width per-role rows** (most recent distinct roles,
aggregated by role):

- Left: the work spinner immediately before a busy role label (e.g.
  `⟳ Orchestrator: ↑… ↓…`), or a matching blank indent for idle roles so labels
  align — never next to the model and without a `" - "` separator.
- Right (flush right): `(provider) model • level` plus per-provider quota from the
  provider-quota plugin (e.g. `(kimi-code) k3-1-pro • xhigh [42%|18%]`). Local
  providers show `[∞]`; if the plugin VM is busy, the footer keeps the last-good
  quota value rather than flickering. When the run ends, the role rows clear.

Delegations also appear on the multi-agent tab strip above the editor:

- `Tab` / `Shift+Tab` (or `Alt+]` / `Alt+[`) — switch multi-agent tab (`Tab`
  yields to a visible completion popup); `Alt+1`…`Alt+9` jump to a tab.
- `/agent:tab:<id|label>` — select a delegation tab by ID or label; `/agent:replay`
  re-emits the active tab's history.

`/orchestrate:browser` opens a centered two-pane box with aligned borders
(`┌─┬─┐` / `├─┼─┤` / `└─┴─┘`), padded panes, and its `loaded …` footer inside
the box. Use `↑`/`↓` to select a run; press `q`, `Esc`, or `Ctrl+C` to close it
(`Enter` is not bound).

#### Stopping an Orchestration with `Esc`

Press **`Esc`** to stop running models — even when the completion popup is open
(outside history-search mode, `Esc` closes the popup and still stops models).
`Esc` cancels the main agent turn, goal auto-drive, foreground orchestration (run
and stage contexts), and the active `/orchestrate` runtime across `hub`,
`fanout`, and `pipeline`, and child model runs started via the `agent` tool
inherit that cancellation. Chat flashes `⏹ orchestration stop requested (Esc)`.
Cancelled agents and runs report `cancelled` (`■ <role> cancelled`, run finish
`ok=false, cancelled=true`) — **not** `crashed` — and cancelled runs remain
resumable via `/orchestrate:resume:id=<run-id>` or `goa --orchestrate <run-id>`.

Idle orchestration roles also auto-summarize their context after
`orchestrator.defaults.idle_summarize_seconds` (default 300 seconds = 5 minutes;
`0` disables; else explicit `context_compression.idle_summarize.delay_seconds`)
so long waits between delegations do not silently miss the provider's prompt
cache. The timer also fires during in-flight tool calls and user-question waits
(including `ask_user`): it summarizes only the conversation before the open
tool call while that prefix is still warm in the provider cache, then appends
the tool call request/reply verbatim after the checkpoint once the tool
finishes (see [Idle Summarize](#idle-summarize-provider-cache-ttl-guard)).

### Steering

Steering lets you inject guidance into running agents without waiting for a
turn to finish. The steering target is independent of the tab view:

- The target defaults to `all`. Press **`Ctrl+x`** to open the **steering-target
  picker** (`all` and live agent targets — jump by number or arrow+`Enter`,
  `Esc` cancels).
- The input editor's border title shows the target (`┨ steer all ┠` or
  `┨ steer <role> ┠`). Typing non-slash text and pressing `Enter` steers that
  target; `/`-prefixed input runs slash commands as usual.
- Explicit command syntax:

```
/orchestrate:steer:id=all,message=double-check error handling
/orchestrate:steer:id=orchestrator,message=staying on scope
/orchestrate:steer:id=coder-1,message=use functional options pattern
```

### Goal Binding

In hosts with a goal manager (native TUI and WebUI `goa server`), every new
`/orchestrate` run automatically binds a fresh goal for its objective — you do
not pass `goal` on the command line (`goal=<text>` is accepted as a
forward-compatibility key but does not control binding). On resume:

- Interactive `/orchestrate:resume` adopts the run's existing goal if it had one
  (`snap.GoalID != ""`), otherwise resumes goal-less.
- Headless `goa --orchestrate <run-id>` adopts an existing goal or creates a fresh
  one when the goal manager is present.

The run accrues aggregate token usage across its agents to the goal:

- On budget exhaustion, timeout, failure, or abort → goal marked **blocked**
- On clean completion (`run_finished` `ok=true`) → goal marked **complete**

### Caps & Backpressure

The bounded agent pool enforces two limits:

| Limit | Description |
|-------|-------------|
| `max_total_agents` | Maximum concurrent live agents across all models (embedded default `8`; pool treats `0` as unlimited, but layer merge ignores `0` so inherited caps are kept) |
| `max_agents_per_model` | Maximum concurrent agents per specific model (each configured cap `>= 1`) |

When a cap is saturated, **Acquire blocks** (FIFO, context-cancellable) until
an agent releases. Caps release on all exit paths (success, crash, context
cancel).

### Event Sourcing & Resumability

Every orchestrator run is persisted as an append-only NDJSON log:

```
.goa/orchestrator/<run-id>/
  events.jsonl       → Full event log (NDJSON)
```

Event `type` values: `run_started`, `agent_started`, `agent_message`,
`agent_thinking`, `agent_tool_call`, `agent_tool_result`, `agent_stats`,
`agent_finished`, `run_finished`.

Each new run's first `run_started` event carries provenance (`config_source`,
`template` ID for template runs, `snapshot_version: 1`, `config_digest` SHA-256)
and `resolved_config` — a deep copy of resolved roles and topology, with the
`templates` catalog and `default_template` omitted and no provider credentials.

To resume a run:

```
/orchestrate:resume:id=<run-id>
goa --orchestrate <run-id>           # Headless resume
```

Resume continues the **same run ID and event log** and restores role bindings and
topology from `resolved_config` (falling back to current global `roles` + saved
topology only for old logs without snapshot data). Later template edits or
deletion do not change a resumed run's bindings. Fanout and pipeline skip
non-`orchestrator` roles that already finished in the prior run; the hub
orchestrator is re-driven. Pool limits, retention, and run/activity timeouts stay
on current global config.

### Headless Mode

Resume orchestrations without the TUI:

```bash
goa --orchestrate happy.hare --yes
goa --orchestrate run-abc123 --yes --timeout 30m
```

`goa --orchestrate <run-id>` **only resumes** a persisted run (by run ID or
friendly name) against its recorded objective — it does not start new runs from
templates and does not replace the run's objective with `--prompt`. `--yes`
auto-approves tool confirmations for unattended execution. Exit code `6`
indicates an orchestrator run failure.

---

## 3. Companion — Sub-Agent Code Review

The companion is a **dedicated sub-agent** that provides code review and
critique. It can operate in two modes:

| Mode | Trigger | Description |
|------|---------|-------------|
| **Agent-driven** (default) | LLM calls `request_review` / `delegate_to` tools | The main agent decides when to ask for a review |
| **Framework-driven** | Automatic after every turn | The companion reviews every main-agent output |

### When to Use Companion Mode

- **Code review automation** — catch issues before they reach production.
- **Teaching and mentoring** — the companion acts as a senior reviewer.
- **Quality gate** — enforce coding standards and best practices.
- **Agent-driven delegation** — let the LLM decide when it needs a second
  opinion.

### Agent-Driven Mode

In the default **agent-driven** mode, the main agent (coder, planner) can
request reviews on its own initiative using two tools:

#### `request_review`

The agent requests a code review of its current output from the companion:

```
The agent will send its work to the companion and receive feedback.
The companion reviews the code, suggests improvements, and reports issues.
```

The agent decides when a review is needed — e.g., after completing a complex
function, before making a commit, or when uncertain about design decisions.

#### `delegate_to`

The agent delegates a sub-task to a specific role:

```
/delegate_to coder "Write unit tests for the auth module"
/delegate_to companion "Review the error handling approach"
/delegate_to planner "Design the database schema"
```

Arguments:
- `agent`: `"coder"`, `"companion"`, or `"planner"`
- `task`: description of the task to delegate

The delegated agent runs independently and returns its result. The main agent
incorporates the result into its ongoing work.

### Framework-Driven Mode

In **framework-driven** mode, the companion automatically reviews every main
agent turn. No LLM initiative needed.

```
User prompt → Main agent → [output] → Companion reviews → Feedback
```

The companion reviews:
1. Code quality
2. Error handling
3. Security concerns
4. Performance implications
5. Adherence to the original requirements

The companion's feedback is shown in the chat viewport, labeled as a
**companion cycle**:

```
  ┌─ Companion · Cycle 1 ─────────────────────────────────────────┐
  │                                                                │
  │ Review findings:                                               │
  │ • Missing error handling in database connection                │
  │ • Consider using context.WithTimeout for HTTP calls            │
  │ • LGTM: test coverage meets 80% threshold                     │
  │                                                                │
  │ Suggestions:                                                   │
  │ 1. Wrap os.ReadFile errors with additional context             │
  │ 2. Extract magic string "localhost:8080" to a constant         │
  │                                                                │
  └────────────────────────────────────────────────────────────────┘
```

### Command Reference

```
/companion              → Show current companion status
/companion:on           → Enable companion (agent-driven mode)
/companion:agent        → Enable agent-driven mode (default)
/companion:framework    → Enable framework-driven mode
/companion:off          → Disable companion entirely
```

Bare `/companion` shows the current mode:

```
Companion mode: enabled (agent-driven)
Companion mode: enabled (framework-driven)
Companion mode: disabled
```

### Configuration

Configure the companion model in your config:

```yaml
agent:
  companion:
    model: gpt-4o-mini              # Use a smaller model for reviews
    provider: openai                # Optional per-agent provider
```

If not configured separately, the companion reuses the main agent's model.

### Autocomplete

The companion subcommand supports tab completion:

```
/companion:⭾            → Shows available options
/companion:agent⭾       → Completes to /companion:agent
```

Completions adapt to current state:
- When off: `on`, `agent`, `framework`
- When agent-driven: `off`, `framework`
- When framework-driven: `off`, `agent`

### Companion States

| Status | Meaning |
|--------|---------|
| **disabled** | No companion agent. Main agent works independently |
| **agent-driven** | Companion available via tools. LLM decides when to invoke |
| **framework-driven** | Companion runs after every main-agent turn automatically |

### Use Cases

| Scenario | Recommended Mode | Why |
|----------|-----------------|-----|
| Solo coding | Agent-driven | Let the LLM decide when to ask for review |
| PR preparation | Agent-driven | Request review before submitting changes |
| Teaching/mentoring | Framework-driven | Get automatic feedback on every change |
| Codebase onboarding | Framework-driven | Companion catches project-specific patterns |
| Critical security code | Framework-driven | Every change is reviewed for vulnerabilities |
| Exploratory coding | Disabled | Uninterrupted flow during prototyping |

### Example Workflows with Companion

#### Agent-Driven Review Flow

```
1. User: "Implement a REST API for user management"
2. Agent implements the API
3. Agent: "Let me request a review of this implementation"
4. Agent calls request_review → companion reviews
5. Companion returns: "Add input validation, use DTOs"
6. Agent applies suggestions
7. Agent outputs final code
```

#### Framework-Driven Review Flow

```
1. User: "Add error handling to the logger"
2. Main agent writes error handling code
3. → Automatic companion review triggers
4. Companion: "Consider structured error types instead of strings"
5. Main agent can apply suggestions in the next turn
```

#### Delegation Flow

```
1. User: "Build a user authentication system"
2. Planner agent delegates:
   - "/delegate_to planner Design the auth database schema"
   - "/delegate_to coder Implement the registration endpoint"
   - "/delegate_to companion Review security of the token handling"
3. Each sub-agent runs, produces output
4. Planner synthesizes results into a final plan
```

---

## 4. Feature Comparison

| Aspect | Workflows | Orchestrator | Companion |
|--------|-----------|-------------|-----------|
| **Purpose** | Structured multi-stage pipelines | Flexible multi-agent topologies | Code review sub-agent |
| **Agents** | Fixed by workflow definition | Per-run role selection | Single companion agent |
| **Execution** | Sequential stages | Hub/fanout/pipeline | Post-turn or on-demand |
| **Control** | Pre-defined pipeline | Per-run topology choice | Toggle on/off, two modes |
| **Persistence** | Live only | Event-sourced, resumable | Live only |
| **Goal binding** | — | ✅ | — |
| **Steering** | — | ✅ (live, per-agent) | — |
| **Custom prompts** | Per-stage prompt files | Config-defined roles | Companion system prompt |
| **When to use** | Reproducible pipelines | Complex/exploratory tasks | Quality assurance |

---

## 5. Configuration Reference

### Idle Summarize (Provider Cache TTL Guard)

`context_compression.idle_summarize` (default `delay_seconds: 240`,
`trigger_percent: 10`; `delay_seconds: 0` disables, `trigger_percent: 0`
permits any non-empty history) summarizes context when the agent goes idle so
the next turn does not miss the provider's prompt cache after TTL expiry:

- **After a completed turn:** once the turn has been idle for `delay_seconds`,
  Goa runs the `/compact:summarize` path (subject to `trigger_percent`) and
  rotates the provider cache identity for the compressed checkpoint.
- **During in-flight tool calls and user-question waits:** the same
  `delay_seconds` timer also runs while a tool batch is still executing — for
  example `ask_user_question` or `ask_user` waiting on you, a permission
  prompt, or a slow command. When it fires, Goa summarizes only the
  conversation **before** the open tool call on a snapshot (replaying the warm
  pre-tool prefix while it is still cached) and lands the checkpoint first.
  The open tool call request is preserved verbatim right after the checkpoint,
  and its tool results/replies are appended after it when the batch finishes —
  the tool call request/reply are never summarized or dropped, and tool call
  pairing and exact tool output are preserved. If the tool finishes first,
  any in-flight tool-wait summarize is cancelled and drained before tool
  results are appended or the next model request opens.

Per-model overrides live under
`context_compression.per_model.<model-id>.idle_summarize`. See
[CONFIGURATION.md](CONFIGURATION.md#idle-summarize-after-a-stop-or-during-a-long-tool-wait)
for full settings and replay semantics.

### Workflows Configuration

Workflows are configured through their `definition.yaml` files. See
[WORKFLOWS.md](WORKFLOWS.md) for full details.

### Orchestrator Configuration

```yaml
orchestrator:
  roles:                           # legacy roles (picker Legacy option)
    orchestrator:
      model: <model-id>
      provider: <provider-id>      # optional for legacy roles
      allowed_tools: [<names>]     # optional tool allowlist
      thinking_level: <level>      # optional: off|minimal|low|medium|high|xhigh
  default_template: <template-id>  # optional; noninteractive default + picker highlight
  templates:
    <template-id>:                 # 1-64 runes; letter/digit first, then letters/digits/ASCII space/._-; no lead/trail space; merge per ID
      topology: hub                # required: hub | fanout | pipeline
      roles:                       # non-main roles need model AND provider; fanout/pipeline need >=1 role other than orchestrator
        orchestrator:
          provider: <provider-id>  # required unless model is main (must match model's provider when set)
          model: <model-id>        # required: main or models[].id (non-main never falls back to active session model)
          thinking_level: <level>  # optional (omit = inherit model level)
          prompt: <preset or text> # optional instructions; UI offers orchestration/reviewer/executor presets
          allowed_tools: [<names>] # optional
  pool:
    max_total_agents: <int>        # embedded default 8
    max_agents_per_model:
      <model-id>: <int>            # each cap >= 1
  defaults:
    topology: hub                  # embedded default hub
    run_timeout: 10m               # embedded default 10m (fallback 1h if invalid)
```

### Companion Configuration

```yaml
agent:
  companion:
    model: <model-id>
    provider: <provider-id>
```

### Environment Variables

| Variable | Feature | Description |
|----------|---------|-------------|
| `GOA_ORCHESTRATOR_DEFAULT_TEMPLATE` | Orchestrator | Override `orchestrator.default_template` |
| `GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY` | Orchestrator | Override default topology (`hub`/`fanout`/`pipeline`) |
| `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE` | Orchestrator | Override global `orchestrator.defaults.entry_role` (hub coordinator role) |
| `GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT` | Orchestrator | Override run timeout duration |
| `GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT` | Orchestrator | Override inactivity timeout duration |
| `GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS` | Orchestrator | Override total agent cap (maps like `orchestrator.roles`/`templates` cannot be set via `GOA_*` env vars) |
| `GOA_AGENT_COMPANION_MODEL` | Companion | Override companion model |

---

## 6. Provider Quota — Usage Tracking

The bundled **provider-quota** plugin tracks usage/quota for configured
providers and shows a compact quota readout in the status bar.

### Status Bar

The footer shows the **active provider's** quota after the model name,
bracketed and color-coded by projected window-end usage:

```
(kimi-code) k3 • high • [5h:7% / wk:21%]
```

Color: green = comfortably in budget · orange = close to the limit · red =
projected to run out · white = still pending. Auth problems show as
`[∇ auth]`; a provider with no quota API falls back to local session tokens.

### Commands

| Command | Description |
|---------|-------------|
| `/quota` | Full session + per-provider quota breakdown (markdown tables) |
| `/quota:refresh` | Force-refresh all provider quotas |
| `/quota:json` | Machine-readable JSON output |
| `/quota:auth-status` | Show per-provider auth state |
| `/quota:login:<provider>` | OAuth device login (OAuth providers only) |
| `/quota:logout:<provider>` | Clear stored OAuth tokens |
| `/quota:<provider>` | Force-refresh one provider |

`Ctrl+Shift+Q` force-refreshes quota data without typing a command.
In the WebUI, the compact quota segment appears in the status area when data is
available. Enter `/quota` in the composer to open the full quota breakdown; use
`/quota:refresh` to refresh it. The keyboard-shortcuts dialog also lists plugin
hotkeys as buttons when available, including quota refresh.

### Authentication

Quota auth is **separate** from model auth. API-key providers (Anthropic,
OpenAI, Z.ai, Kimi, MiniMax, OpenRouter) reuse the same key as inference — no
extra step. OAuth providers (none bundled by default) would need a one-time
device-code login via `/quota:login:<provider>`; the token is stored
(`~/.goa/plugins/provider-quota/storage.json`) and refreshed automatically.
Run `/quota:auth-status` to see provider auth state.

### Supported providers

Anthropic · OpenAI · Z.ai · Kimi · MiniMax · OpenRouter, plus a local
(inferred) fallback that counts session tokens.

OpenCode was removed: its real quota percentages (rolling/weekly/monthly)
are served only by the web app's cookie-session RPCs, which the OAuth
device flow cannot access programmatically — the console spend analytics
under-reported actual usage, making the bars misleading.

### Disabling

```yaml
plugins:
  bundled:
    provider-quota: false
```

---

## 7. Web UI — Goa in the Browser

`goa server` runs your normal Goa session and serves its screen to a browser.
It is the *same* session, not a remote-control toy: the TUI engine renders into
a virtual screen, the page draws those cells, and every key you type is encoded
by the server into the bytes a terminal would have sent.

```bash
# Loopback only — nothing to configure, no credentials
./goa server
# → goa web UI ready: http://127.0.0.1:8080

# Someone else on the network? Credentials are then mandatory.
export GOA_SERVER_AUTH_TOKEN=$(openssl rand -hex 32)
./goa server --server-addr 0.0.0.0:7331 --server-auth=token

# Sharing your screen without handing over the wheel
./goa server --server-read-only
```

Opening `http://127.0.0.1:8080/` redirects to the live session at `/s/<id>`.

### What works

Everything. The parity matrix in [specs/webui.md](../specs/webui.md) is the
acceptance list, and it holds: streaming text, thinking blocks, tool widgets,
diffs, markdown, syntax colours, multiline editing, `Ctrl+U`/`Ctrl+W`, the kill
ring, `Ctrl+Z`, history (`↑`), `Tab` completion, `/` command popups, selectors
(`/model`, `/mode`), confirm cards, clarify cards, review pagers, the goal list
and orchestrator tabs all render and respond in the page. Keys behave as they
do in a terminal — see [HOTKEYS.md](HOTKEYS.md) for the browser key map.

### What to know

| Situation | What happens |
|-----------|--------------|
| Behind a proxy that blocks WebSockets | The page falls back to SSE + POST automatically |
| Scripting disabled | A server-rendered page polls the same session |
| Want to watch without touching anything | `--server-read-only` |
| Driving it from a script | Send `Authorization: Bearer $GOA_SERVER_AUTH_TOKEN`, or poll `/s/<id>/text` |
| Remote box | Leave it on loopback and forward the port: `ssh -L 8080:127.0.0.1:8080 host` |
| Tempted to bind `0.0.0.0` without a token | Refused at startup. `--insecure-no-auth` exists, is spelled out, and means "anyone who reaches this port drives your agent" |

### Attach a terminal (`goa attach`)

Your terminal can be one of the viewers: `goa attach --server 127.0.0.1:8080`
renders the served session in a real terminal (truecolor, native scrollback)
and forwards your keys and pastes as standard VT input. `Ctrl+C` or `Ctrl+]`
detaches (exits `goa attach` locally) while the session and server keep
running — close the laptop, re-attach later, the conversation is still there.
Type `/quit` inside the session (or run `goa server stop`) to stop it
explicitly. Add `--path` on a multi-project server (below) to pick the project.

### One server, many projects (`--server-projects-root`)

```bash
./goa server --server-projects-root ~/repos --server-addr 0.0.0.0:7331 --server-auth=token
```

The server becomes a session index: each project directory you open (browser
form or `goa attach --path ~/repos/goa`) gets its own full session with that
project's config, plugins and skills. Sessions no client has touched for
`--server-session-idle` (default 30m) are stopped with their transcripts kept,
and re-open on the next connect.

Full reference: [WEBUI.md](WEBUI.md).

---

## 8. Images

Press `Ctrl+V` (or `Cmd+V`) to paste from the system clipboard. Goa resolves it
in this order — the same precedence the reference agents use:

1. **Files** copied in a file manager (Finder, Explorer, Nautilus) — their paths
   are inserted.
2. **An image** (a screenshot, or an image copied from anywhere) — saved into the
   image store and attached to your next message.
3. **Text** — inserted at the cursor.

Pasting text normally (`Cmd+V` in most terminals) inserts text and nothing else:
a clipboard image never hijacks a text paste.

`Cmd+V` is bound to the same clipboard resolution as `Ctrl+V`, because a terminal
can only paste for you when the clipboard holds text: with a screenshot on the
clipboard macOS leaves the terminal's Paste menu item disabled, the chord falls
through to Goa, and a terminal speaking the Kitty keyboard protocol (Ghostty,
kitty, WezTerm) reports it as a key event — which Goa then resolves itself.

```
Ctrl+V                        # screenshot → attach
What's wrong with this layout?  Enter
```

### Attaching by path

Mentioning a path is enough, as long as the file exists and is really an image:

```
compare ./before.png and ./after.png   # both attached
```

A path that does not exist, a URL, or a non-image file is left in your message as
ordinary text, and Goa says so (`[image not attached — could not read: …]`) rather
than silently dropping it.

### What to know

| Situation | What happens |
|-----------|--------------|
| Active model is not a vision model | Goa warns you; the images are omitted from the request instead of being sent and rejected |
| Image is huge | Downscaled (max 8000 px edge, ~4 MiB) before it goes on the wire |
| Image is WebP | Passed through without downscaling (no built-in WebP decoder) |
| macOS, Linux (Wayland/X11), Windows, WSL | All supported for both image and text clips |
| Clipboard has both an image and text | The image wins, but only on `Ctrl+V`/`Cmd+V` — a normal text paste is never affected |
| Resumed session | Attachments live in the durable image store (`<user cache>/goa/images`), pruned after 30 days |
| Pasted a large text blob | Collapsed into a `[paste #N …]` marker; the full text is sent |
| Web UI | Dropping or pasting an image into the page uploads it and follows the same path |

Behind the scenes an attachment is Base64-encoded once per request by a single
resolver shared by every provider adapter (OpenAI, Anthropic, Google, Bedrock),
so all of them receive the same well-formed image payload.

---

## 8a. Generating images

Ask for one in plain language and the agent calls `generate_image`:

```
draw a red fox in snow, flat vector style
Make a 16:9 banner for the release notes and save it as assets/banner.png
Take assets/fox.png and make it dusk
```

Files land in `generated-images/` inside your project, or exactly where you
asked. The agent gets the path back, so a follow-up `read`, `write` or commit
picks it up without guessing a name.

**Nothing to configure if you already have a provider that serves images.**
OpenAI, OpenRouter, Google and a Codex/ChatGPT login are all detected from your
existing provider entries, and the tool is on by default. It works even when
your chat model is a local text-only LLM — the chat model writes the prompt, the
provider draws the picture. On a Codex/ChatGPT login, every model configured
under that provider can generate, at no extra cost.

| Want | Do this |
|---|---|
| Change any of it live | `/config` → **Image generation** — switch plus every knob, applies immediately |
| Put images somewhere else | `tools.image_generation.output_dir: assets/generated` |
| Keep the working tree clean | `save_root: session` → `~/.goa/images/<session>/` |
| Use one model only | `tools.image_generation.models: [openai/gpt-image-1]` (entry 0 = default) |
| Stop it being offered | `tools.image_generation.enabled: false` |
| Turn it off for one shell | `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false` |

In ask mode each generation is confirmed like a write, because it writes a file
you often did not name and it spends money; "authorize always" remembers the
output path, so the same image does not ask twice. Every image in a multi-image
call is billed, and the tool never retries a paid call on its own — but a call a
provider refuses before billing (spent key, bad credential, throttle) moves to
the next model in your allowed set, and the result says which model refused.

Settings changed from the menu land in your **project** config
(`.goa/config.yaml`), so they travel with the project rather than the machine.
If no configured provider can serve an image, the tool is not offered at all and
the `/config` row tells you why — set up a provider (or `/login` a ChatGPT
account) and the switch starts working without a restart.

Full reference: [TOOLS.md](TOOLS.md) for the parameters and failure taxonomy,
[CONFIGURATION.md](CONFIGURATION.md#image-generation) for the block,
[PROVIDERS.md](PROVIDERS.md) for the six wire protocols.

---

## See Also

- [WEBUI.md](WEBUI.md) — Web UI & terminal interop reference: `goa server`, `goa attach`, multi-project

- [WORKFLOWS.md](WORKFLOWS.md) — Workflow system reference
- [ORCHESTRATOR.md](ORCHESTRATOR.md) — Orchestrator technical reference
- [COMMANDS.md](COMMANDS.md) — All command reference
- [CONFIGURATION.md](CONFIGURATION.md) — Full configuration reference
- [TOOLS.md](TOOLS.md) — Tool system reference
- [TUI.md](TUI.md) — TUI layout and keybindings
- [PLUGINS.md](PLUGINS.md) — JS plugin system and bridge API
- [AGENTIC-SDK.md](AGENTIC-SDK.md) — Agent SDK internals
