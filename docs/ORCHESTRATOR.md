<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Orchestrator

The orchestrator runs a **multi-agent workflow** for a single objective: it
composes a bounded agent pool, a per-run topology selector, an event-sourced
run log, and (optionally) a goal binding. It sits above the swarm/multiagent
layer and reuses the real agent pool for live model turns.

See [`ORCHESTRATION-DESIGN.md`](ORCHESTRATION-DESIGN.md) for the full design.

## Quick start

1. Configure roles + caps under `orchestrator:` in your config:

```yaml
orchestrator:
  roles:
    orchestrator:
      model: <model-id>           # the planner/delegator
    coder:
      model: <model-id>
      provider: <provider-id>     # optional per-role provider
      allowed_tools: [bash, edit] # optional tool allowlist
      thinking_level: high        # optional: overrides the model's level for THIS role
      prompt: |                   # optional: this role's own instructions
        Keep changes under 200 lines; run gofmt before reporting.
  pool:
    max_total_agents: 4
    max_agents_per_model:
      <model-id>: 2
  defaults:
    topology: hub                  # hub | fanout | pipeline
```

2. Run from the TUI or headless:

```
/orchestrate new hub Research X and summarize
/orchestrate new fanout goal <objective> <objective>   # goal-bound run
/orchestrate list
/orchestrate resume <run-id>
/orchestrate steer <agent-id|all|orchestrator> <text>
```

Headless resume of a persisted run:

```
goa --orchestrate <run-id>
```

### Snapshot resume and provenance

Every new run writes an immutable, deep-copied resolved orchestrator
configuration and template provenance into its `run_started` event **before**
any agent/provider turn starts (and fails startup if that write fails). The
record contains:

- configuration source (`config_source`: `template` or `legacy`), and the
  selected `template` ID when a template was used;
- `snapshot_version` (`1`) and `config_digest` (SHA-256 of the canonical JSON
  of the resolved execution config, independent of map iteration order);
- `resolved_config`: the effective role bindings (provider, model, thinking
  level, prompt, allowed tools, context window, token limits), topology, and
  role/pool/default settings — with the template catalog and
  `default_template` omitted and never containing provider credentials.

Interactive resume (`/orchestrate:resume:id=<run-id>`) and headless resume
(`goa --orchestrate <run-id>`) share the same restoration logic:

- Runs with snapshot data restore roles and topology from `resolved_config`.
  Later template edits or deletion do not change a resumed run; missing
  templates are reported only as informational provenance. Malformed snapshot
  data fails explicitly rather than falling back to current config.
- Old logs without snapshot data fall back safely to current global roles plus
  the old snapshot's topology.
- Operational controls — pool limits (`pool`), retention (`retention`), and run
  / activity timeouts (`defaults.run_timeout`, `defaults.activity_timeout`) —
  are **not** template-scoped snapshot settings and remain on current global
  configuration.

### Template picker and `/config` template CRUD

Interactive `/orchestrate` (or `/orchestration`) new runs without an explicit
template open a picker with lexicographically sorted template IDs (the
catalog's `default_template`, when valid, marked `default` and initially
highlighted), `Legacy roles / active model`, and `+ New template` (shown even
when no templates exist yet). Choosing a template or Legacy and supplying a
non-empty objective starts the run; cancelling never starts one.

`+ New template` and `/config → Orchestrator → Templates` share one draft
editor, validation, atomic provider+model picker, thinking-level picker, and
home-config section writer:

- Creating from the picker saves only on explicit `Save template`
  confirmation, then returns to the picker preselecting the new ID (it does
  **not** start a run automatically).
- `/config → Orchestrator → Templates` lists templates sorted by ID, shows
  topology and per-role details, and provides create, edit (topology, add/edit/
  remove roles, model+provider, thinking level, prompt, tools, token limits),
  set/clear default, and delete-with-confirmation (deleting the default also
  clears `default_template` in the same save).
- Provider and model are chosen together from configured models; unknown
  models are never silently added to the model catalog (add them under
  `/config → Models` first). Thinking levels use `off`, `minimal`, `low`,
  `medium`, `high`, `xhigh` (or inherit model default).
- Cancel at any step writes nothing and discards draft changes; failed
  validation or failed persistence leaves the live template unchanged.
  Writes go to home config; when a project or local layer still overrides the
  template or `default_template` after reload, the UI warns and keeps showing
  the effective value.

## Configuration

Orchestration lives under the `orchestrator:` key of the [configuration
cascade](CONFIGURATION.md). Write it to exactly one of:

- **Project**: `.goa/config.yaml` (shared) or `.goa/config.local.yaml`
  (machine-local) — affects only this project.
- **Global**: `~/.goa/config.yaml` — default for every project.

Edit the file and restart Goa to apply.

### Roles are free-form names bound to a provider+model

`orchestrator.roles` maps **role name → provider+model binding**. Role names
are chosen by you: the `hub` topology requires and drives the role named
`orchestrator` (planner/delegator); every other role (`coder`, `reviewer`,
`tester`, ...) is a specialist the orchestrator can delegate to.

`model` and `provider` must reference IDs Goa already knows: providers come
from the `providers:` config or built-ins (see [PROVIDERS.md](PROVIDERS.md)),
models from that provider's configured models (`models:` entries or the
provider's registry). `/models` in the TUI lists what is actually configured;
an unknown ID fails the run at start.

Full example — planner/reviewer on one provider, coder on another:

```yaml
orchestrator:
  roles:
    orchestrator:                  # reserved name: hub planner/delegator
      model: glm-5.2
      provider: zai
    reviewer:
      model: glm-5.2
      provider: zai
      allowed_tools: [read, search, bash]
    coder:
      model: deepseek-v4-flash
      provider: opencode-go
      allowed_tools: [read, write, edit, bash]
      context_window: 128000       # optional, tokens; 0 = model default
      max_tokens: 64000            # optional compression threshold
  pool:
    max_total_agents: 4
    max_agents_per_model:
      glm-5.2: 2
      deepseek-v4-flash: 2
  defaults:
    topology: hub                  # hub | fanout | pipeline
```

#### Every role runs with ITS provider's and ITS model's options

A role agent is built from its own binding, never from the active pair:

- **provider options** — API key (config or auth store), endpoint, timeouts,
  retries, transport, headers, cache retention — come from the role's
  `provider`. A `zai` orchestrator is sent the zai key even when the active
  session runs on `opencode-go`.
- **model options** — temperature, `max_tokens`, and the **thinking level**
  come from the role's `model`. Each role shows its own level in the stats
  footer (`glm-5.2 • high`, `deepseek-v4-flash • xhigh`).
- **thinking level per role** — `thinking_level` on the role itself overrides
  the model's level for that role only, so two roles bound to the same model
  can run at different levels (a `reviewer` at `xhigh`, a `coder` at `high`):

  ```yaml
  orchestrator:
    roles:
      reviewer:
        model: glm-5.2
        thinking_level: xhigh    # same model as coder, deeper reasoning
      coder:
        model: glm-5.2
        thinking_level: high
  ```

  Resolution order for a role: `roles.<role>.thinking_level` → the role
  model's `models[].thinking_level` → `thinking_levels.default`. The override
  applies on the wire (`reasoning` sent to the provider) and in the stats
  table, so the displayed level is always the level the model received.
- **role instructions** — a role is any name under `orchestrator.roles` (only
  `orchestrator` is reserved), so a custom workflow role needs no Go code.
  Give it its own instructions with `prompt` (inline) or a file
  `orchestrate/roles/<role>.md` in the prompts dir (`prompts.dir`, else
  `<project>/.goa/prompts`); inline wins when both exist. The instructions
  are appended after the specialist base prompt (team membership + reporting
  contract), so the orchestrator still gets a self-contained result. Example:

  ```yaml
  orchestrator:
    roles:
      orchestrator: {model: glm-5.2}
      coder:        {model: deepseek-v4-flash, allowed_tools: [read, write, edit, bash]}
      tester:                         # a custom role: gates every change on the suite
        model: glm-5.2
        thinking_level: high
        allowed_tools: [bash, read]
        prompt: |
          Run `go test -race -count=1 ./...` (with a timeout) for the packages the
          task touches, then once for the whole module. Report pass/fail per package
          and paste the first failing test's output. Never edit files.
  ```

  ```text
  <project>/.goa/prompts/orchestrate/roles/tester.md   # same content as a file
  ```

  The delegate tool offers `tester` to the orchestrator next to the built-in
  roles; `hub`, `fanout` and `pipeline` topologies all honour the role prompt.
- **context compression** — the per-model policy the main agent gets
  (`context_compression` folded with `context_compression.per_model[<id>]`,
  including idle-summarize, micro compaction and tool-result pruning) is
  applied to every sub-agent of that model. A specialist that finishes its
  turn and waits longer than the provider cache TTL auto-summarises into a
  fresh window instead of paying a silent cache miss on its next delegation.
- **cache isolation** — every agent owns a fresh cache identity; two agents
  never share a provider prefix cache even with identical prompts. Within one
  agent the identity survives ordinary appends and rotates on any rewrite
  (clear, compaction).

#### The hub is one conversation

In `hub` topology the orchestrator agent is kept for the whole run: planning,
the specialist results it is handed, and the final synthesis are turns of
one conversation, so consecutive turns extend the same provider cache prefix
(`cache_read` grows turn over turn). Each specialist gets a role prompt
(`prompts/orchestrate/hub_specialist.md`) and a task message that restates
the team objective (`hub_task.md`); its final message is what the orchestrator
sees. The chat shows the delegated task as a `↳ role ← task` card before the
specialist's stream.

## Topologies

- **hub** — the `orchestrator` role is driven and given a `delegate` tool; it
  dispatches sub-tasks to specialist roles and synthesizes their answers. Use
  when you want a model to decide who does what.
- **fanout** — every configured role runs one turn in parallel against the
  objective. Fastest for independent specialists.
- **pipeline** — roles run sequentially; each agent's output is carried forward
  as context to the next stage.

## Observability

While a run is active the chat viewport streams every agent — the orchestrator
and each specialist — as labelled, in-place-updating blocks (thinking,
content, tool calls with their results). A delegated task is shown as a
`↳ role ← task` card; `▶ role (model) started` opens an agent, `↻ role · turn N`
marks the next turn of a persistent agent (the hub orchestrator), and a
`■ role ok` marker closes each turn. The footer below
the input line carries the live stats table (role / model / provider /
thinking level / turns / tokens / CH / cache) and aggregate counters.

Run events (`run_started`, `agent_started` (with the delegated `task`),
`agent_message`, `agent_thinking`, `agent_tool_call` (complete calls only —
streamed input deltas stay on the live bus), `agent_tool_result`,
`agent_stats`, `agent_finished`, `run_finished`) are appended to
`.goa/orchestrator/<run-id>/events.jsonl`, so every run is fully resumable and
replayable via `ReplaySnapshot`.

## Steering

Steering targets the most recently started agent (e.g. the currently
delegated specialist). Use `/orchestrate:steer <agent-id|all|orchestrator> <text>`
or the input prompt shown in the footer.

## Goal binding

Add `goal <objective>` to bind a run to a goal. The run accrues aggregate
token usage across all agents to the goal; on budget exhaustion the run
aborts and the goal is marked **blocked**; on success the goal is marked
**complete**.

## Caps & backpressure

`max_total_agents` bounds concurrent live agents across all models;
`max_agents_per_model` bounds per-model concurrency. Acquire blocks (FIFO,
context-cancellable) when a cap is saturated and proceeds as agents release.
Caps release on all exit paths (success, crash, context cancel).
