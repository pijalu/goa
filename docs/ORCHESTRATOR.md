<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Orchestrator

The orchestrator runs a **multi-agent workflow** for a single objective: it
composes a bounded agent pool, a per-run topology selector, an event-sourced
run log, and (optionally) a goal binding. It sits above the swarm/multiagent
layer and reuses the real agent pool for live model turns.

See [`ORCHESTRATION-DESIGN.md`](ORCHESTRATION-DESIGN.md) for the original design
plan and [`CONFIGURATION.md`](CONFIGURATION.md#orchestrator-and-named-templates)
for configuration cascade and merge details.

## Quick start

1. Configure roles + caps (legacy roles) or named templates under `orchestrator:`
   in your config:

```yaml
orchestrator:
  roles:                            # legacy roles (picker "Legacy roles / active model")
    orchestrator:
      model: <model-id>             # planner/delegator for hub topology
    coder:
      model: <model-id>
      provider: <provider-id>       # optional for legacy roles
      allowed_tools: [bash, edit]   # optional tool allowlist
      thinking_level: high          # optional override of the model's thinking level
  defaults:
    topology: hub                   # embedded default: hub (hub | fanout | pipeline)

  # Optional named templates (complete role bindings, no active-model fallback):
  default_template: build-review    # optional; default for noninteractive runs
  templates:
    build-review:
      topology: hub                 # required: hub | fanout | pipeline
      roles:
        orchestrator:
          provider: <provider-id>   # required for templates
          model: <orch-model-id>    # required: must be a models[].id
          thinking_level: xhigh
        worker:
          provider: <provider-id>
          model: <worker-model-id>
          thinking_level: high
          allowed_tools: [read, write, edit, bash]
```

2. Run from the TUI or WebUI using **colon syntax**. The slash router splits on
   `:` only — space-separated subcommands like `/orchestrate new hub ...` are
   **not** supported. Separate options with commas (`key=value`):

```
/orchestrate                                                 Open action menu (new / resume / delete / list)
/orchestrate:new                                             New run (template picker, then objective prompt)
/orchestrate:new:objective=Research X and summarize          New run with inline objective (legacy/default rules)
/orchestrate:new:topology=fanout,objective=Analyze X         New run with explicit topology
/orchestrate:template:build-review                           New run with template build-review (prompts for objective)
/orchestrate :template:build-review                          Literal :template: marker after a space (same run)
/orchestrate:new:template=build-review,objective=Build X     New run with template + inline objective
/orchestrate:list                                            Filterable run selector (choosing one resumes it)
/orchestrate:resume:id=<run-id>                              Resume an unfinished persisted run
/orchestrate:steer:id=all,message=Consider edge cases        Broadcast steering to all agents
/orchestrate:delete:id=<run-id>,confirm=true                 Delete a run (confirm=true skips confirmation)
/orchestrate:browser                                         Open two-pane run browser overlay
```

Aliases: `/orch` and `/orchestration` behave identically to `/orchestrate`.

Headless resume of a persisted run:

```
goa --orchestrate <run-id>
```

`goa --orchestrate <run-id>` **only resumes** an existing run from
`.goa/orchestrator/<run-id>/events.jsonl`; it never starts a new run from a
template or topology.

## Templates

A template is a named `topology` plus a complete `roles` map under
`orchestrator.templates.<id>`. Templates give a repeatable team binding
(provider, model, thinking level, tool allowlist, token limits, specialist
prompts) that is independent of the session's active model.

### Template selection syntax

Accepted forms for selecting template `<id>` for a **new** run:

| Command line | Router `args` → parsed result |
|---|---|
| `/orchestrate:template:<id>` | `["template", "<id>"]` → `new` with `template=<id>` |
| `/orchestrate::template:<id>` | `["", "template", "<id>"]` → `new` with `template=<id>` (leading empty tokens trimmed) |
| `/orchestrate:template=<id>` | `["template=<id>"]` → `new` with `template=<id>` |
| `/orchestrate :template:<id>` | Space before first `:` split by router → `["template", "<id>"]` |
| `/orchestrate new :template:<id>` | Space before first `:` split → `["new", "template", "<id>"]` |
| `/orchestrate new template:<id>` | Space before first `:` split → `["new", "template", "<id>"]` |
| `/orchestrate:new:template:<id>` | `["new", "template", "<id>"]` |
| `/orchestrate:new:template=<id>,objective=<text>` | `["new", "template=<id>,objective=<text>"]` |
| `/orchestrate:template:<id>,topology=fanout,objective=<text>` | Comma tail after ID parsed as `key=value` options |

Rules:

- **Option tokens**: after the router splits on `:`, a token is a template option
  when it is `:template`, starts with `:template:`, equals `template`
  (case-insensitive), or has key `template` (case-insensitive) before `=` or `:`.
  A bare `template` token takes its ID from the next token; a `key=value` or
  `key:value` token takes the value after the separator (trailing `,key=value`
  pairs in that same value are also parsed).
- **Template IDs**: case-sensitive, must match `^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`
  (1–64 chars, starting with an ASCII letter or digit). Empty IDs, whitespace,
  leading `.` or `-`, `:`, `/`, and `\` are rejected at parse time.
- **Duplicate or misplaced arguments fail**:
  - Two template selections in one command (even the same ID twice) fail with a
    duplicate/conflict error.
  - Extra colon components after an ID (e.g. `/orchestrate:template:xyz:extra`)
    fail.
  - Any template argument on a subcommand other than `new` (`resume`, `delete`,
    `steer`, `list`, `tab`, `status`, `browser`, or an unknown subcommand) fails
    with "template selection is only valid for new runs".
- **Objective text vs tokens**: parser recognition is per token — a single
  `objective=...` token containing `:template:xyz` or `template:foo` is kept as
  objective text. However, the **global slash router splits on every `:`** before
  `/orchestrate` sees `args`: typing `:template:foo` inside an inline command-line
  objective produces standalone `template` / `foo` tokens and WILL be parsed as
  template selection. If an objective must literally contain `:template:...` or
  `template:...`, omit `objective=` from the command line and enter it at the
  interactive `Objective` prompt instead.
- `key=value` pairs joined by commas are parsed with comma-tolerance: a comma
  inside `objective=` is kept as text unless immediately followed by a known
  `key=` fragment (`topology`, `name`, `goal`, `objective`, `template`).

### Selection matrix

Selection depends on whether the host is **interactive** (provides both
`SelectOption` and `ShowInput` callbacks — both native TUI and WebUI `goa server`
sessions are interactive) and whether an explicit template was given:

| Situation | Behavior |
|---|---|
| **Explicit template** (any interactive/noninteractive) | Resolves that template or fails listing sorted available IDs (`unknown template "<id>" (available: ...)` or `(no templates configured in orchestrator.templates)`). Never opens the picker. Prompts for `objective` if missing/blank when interactive; noninteractive fails with `missing required argument 'objective'`. |
| **Interactive, no explicit template** | If `default_template` is non-empty but missing from `templates`, fails with `invalid orchestrator.default_template "<id>": template not found in orchestrator.templates` **before** opening the picker. Otherwise opens the `Orchestration template:` picker (even when `templates` is empty or `default_template` is unset — `default_template` never auto-starts a run from the interactive picker). |
| **Noninteractive, `default_template` set** | Uses `default_template` (must exist in `templates`). Noninteractive runs do not open a picker. |
| **Noninteractive, no `default_template`, no `templates`** | Uses legacy `orchestrator.roles` behavior. |
| **Noninteractive, templates exist, no `default_template`** | Fails with `orchestrator templates are configured (<sorted ids>) but no default_template is set; select one explicitly with :template:<id> or template:<id>` — never picks an arbitrary or alphabetical template. |

Interactive picker details:

- Entries: template IDs in **lexicographic** order (`PreserveOrder` on), labelled
  `<id> (default)` when `id == default_template`, followed by
  `Legacy roles / active model` and `+ New template` (`+ New template` is shown
  even when the catalog is empty). Initially highlighted item: the valid
  `default_template`, otherwise the first selector entry.
- Choosing a template or `Legacy roles / active model` prompts for `objective`
  (unless already supplied). An empty/whitespace objective at that prompt flashes
  `Objective is required; no orchestration started.` and starts nothing.
- `+ New template` opens the shared creation wizard. Saving on explicit
  `Save template` persists the template to home config and returns to the picker
  **preselecting the new ID without starting a run**. Cancelling the wizard
  discards the draft and returns to the picker; Escape/cancel on the picker
  writes nothing and starts no run.
- Choosing `Legacy roles / active model` runs legacy `orchestrator.roles`. If
  `orchestrator.roles` is empty and `active_model` is set, Goa synthesizes
  `orchestrator`, `coder`, and `reviewer` roles bound to `active_model` and
  flashes a notice (same synthesis as noninteractive legacy runs).

Template runs **never** change the session's `active_model` / `active_provider`,
**never** rewrite `orchestrator.roles` or `orchestrator.default_template`, and
**never** substitute `active_model` for an unset template role model.

### Topology precedence

For any new run:

```
explicit run topology (topology=fanout / topology:fanout)
  → selected template's topology (template runs only)
  → orchestrator.defaults.topology
  → hub
```

Valid topology names are `hub`, `fanout`, `pipeline` (invalid names return
`unknown topology ...` errors). Template `topology` in config is required and
must be lowercase. If effective topology is `hub` but no role named `orchestrator`
is configured, the run warns and falls back to fanout-style execution over
managed roles.

Pool limits (`orchestrator.pool`), retention (`orchestrator.retention`), and run
/ activity timeouts (`orchestrator.defaults.run_timeout`,
`orchestrator.defaults.activity_timeout`) are **global** settings and stay on the
global `orchestrator` section for both template and legacy runs.

### Template editor and `/config` CRUD

`+ New template` (from the `/orchestrate` picker) and
`/config → Orchestrator → Templates` share one draft editor, validation, atomic
provider+model picker, thinking-level picker, and home-config section writer:

- Creating from the picker saves only on explicit `Save template`
  confirmation, then returns to the picker preselecting the new ID (it does
  **not** start a run automatically).
- `/config → Orchestrator → Templates` lists template IDs sorted by ID (with
  `<id> (default)` on the current default and a description of topology and role
  count), plus `+ New template` and `Default template` (a picker over sorted IDs
  plus `(none)` to clear `default_template`).
- Template detail shows topology and per-role bindings, and offers
  `Edit template`, `Set as default template` / `Clear default template`,
  and `Delete template` (requires `Yes` confirmation; deleting the default
  template also clears `default_template` in the same atomic save).
- The draft editor offers:
  - `Topology` (`hub`, `fanout`, `pipeline`)
  - One `Role: <name>` row per role in the draft plus `+ Add role` (role names
    validated against `ValidateOrchestratorRoleName`: non-empty, trimmed, no
    whitespace/control characters or `:` `/` `\`)
  - Per-role editor (`orchestrator_template_role_editor.go`): `Model & provider`
    (one atomic picker over configured models so provider and model cannot drift
    apart, plus an explicit other/custom flow), `Thinking level` (`(inherit)` or
    `off`, `minimal`, `low`, `medium`, `high`, `xhigh`), `Instructions / prompt`,
    `Allowed tools`, `Context window`, `Max tokens`, and `Remove role` (confirmed)
  - `Default template` choice on save: `Keep current default`,
    `Set as default template`, or `Clear default template`
  - `Save template` (validates and persists) and `Cancel` (discards changes).
- Validation on save (`ValidateOrchestratorTemplatesForUse` → per-template
  `ValidateOrchestratorTemplate`) is strict and atomic:
  - Every role requires `model` **and** `provider`. `provider` must exist in
    configured providers and match `models[].provider` for the chosen model.
    `model` must be a `models[].id` — unknown models are never silently added to
    the catalog (add them under `/config → Models` first).
  - `fanout` and `pipeline` templates require at least one role other than
    `orchestrator` (`orchestrator` alone is valid for `hub`).
  - `context_window` and `max_tokens` must be `>= 0` (`0` = model/default);
    `thinking_level` must be empty or one of the six canonical levels.
  - Cancel at any step writes nothing. Failed validation or failed persistence
    leaves the live template and files unchanged.
- Writes go to **home config** (`$GOA_HOME/.goa/config.yaml` when `GOA_HOME` is set,
  else `~/.goa/config.yaml`) and update the running session's `ctx.Config` in
  place. When a project (`.goa/config.yaml`) or local (`.goa/config.local.yaml`)
  layer still overrides a template ID or `default_template` after reload, the UI
  warns and continues showing the effective merged value.

### Snapshot resume and provenance

Every new run writes an immutable, deep-copied resolved orchestrator
configuration and template provenance into its `run_started` payload **before**
any agent/provider turn starts (and fails startup if that write fails). The
record contains:

- configuration source (`config_source`: `template` or `legacy`), and the
  selected `template` ID when a template was used;
- `snapshot_version` (`1`) and `config_digest` (SHA-256 of canonical JSON of the
  resolved execution config, independent of map iteration order);
- `resolved_config`: the effective role bindings (`provider`, `model`,
  `thinking_level`, `prompt`, `allowed_tools`, `context_window`, `max_tokens`),
  `defaults.topology`, and pool/default settings — with `templates` and
  `default_template` omitted and never containing provider credentials.

Interactive resume (`/orchestrate:resume:id=<run-id>`) and headless resume
(`goa --orchestrate <run-id>`) both continue the same run ID and event log (via
`Runtime.Resume`, never forking a new run ID) and share the same configuration
restoration logic (`orchestrator.RestoreResumeConfig`). Fanout and pipeline
resume skip non-`orchestrator` roles that already finished in the prior run,
while the hub orchestrator is re-driven:

- Runs with snapshot data restore `roles` and topology from `resolved_config`.
  Later template edits or deletion do not change a resumed run; missing
  templates are reported only as informational provenance. Malformed snapshot
  data fails explicitly rather than falling back to current config.
- Old logs without snapshot data fall back safely to current global roles plus
  the old snapshot's topology.
- Operational controls — pool limits (`pool`), retention (`retention`), and run
  / activity timeouts (`defaults.run_timeout`, `defaults.activity_timeout`) —
  are **not** template-scoped snapshot settings and remain on current global
  configuration.

## Configuration

Orchestration lives under the `orchestrator:` key of the standard [configuration
cascade](CONFIGURATION.md) (lowest → highest precedence):

1. Embedded defaults (`config/configs/default.yaml`)
2. Global home config: `~/.goa/config.yaml` (relocated by `GOA_HOME` / `--home`)
3. Project shared config: `.goa/config.yaml`
4. Project local config: `.goa/config.local.yaml`
5. `GOA_*` environment overrides (scalar fields only — see below)
6. CLI flags

UI edits (`/config → Orchestrator`) write home config on explicit save and update
the live session's config in memory. For hand-edited YAML files, **restart Goa**
to apply changes (`/reload` reloads skills and `AGENTS.md` context files only;
`/config:reload` re-runs the config cascade load).

### Orchestrator merge rules and defaults

Orchestrator merging does not follow plain recursive map merging for every key
(`mergeOrchestrator` in `config/config_merge.go`):

| Key | Merge rule | Embedded default |
|---|---|---|
| `roles` | Merged per role name; a higher layer's role entry replaces that role's entire `OrchestratorRole` struct (fields inside a role are not deep-merged). | `{}` (synthesized on `active_model` for legacy runs when empty) |
| `templates` | Merged **per template ID with whole-template replacement**: defining `templates.foo` in a higher layer replaces `topology` and all `roles` of `foo` (other IDs stay). | `{}` |
| `default_template` | Higher layer wins only when **non-empty** — `default_template: ""` in a higher layer cannot clear an inherited default. | `""` (unset) |
| `pool.max_total_agents` | Higher layer wins when **non-zero** (`0` keeps inherited value even though pool logic treats `0` as unlimited). | `8` |
| `pool.max_agents_per_model` | Merged per model key (higher layer overwrites per-model numbers; values must be `>= 1`). | `{}` |
| `defaults.topology` | Higher layer wins when non-empty (`hub` \| `fanout` \| `pipeline`). | `hub` |
| `defaults.run_timeout` | Higher layer wins when non-empty; run launcher falls back to `1h` when empty, unparseable, or `<= 0`. | `"10m"` |
| `defaults.activity_timeout` | Higher layer wins when non-empty; run launcher falls back to `2m` when empty, unparseable, or `<= 0` (timer resets on runtime events). | unset (`2m` fallback) |
| `retention` | **Not merged from YAML layers**: `mergeOrchestrator` omits `Retention`, so `orchestrator.retention.*` in YAML files is ignored on load and `/config:reload`. `/config → Orchestrator → Retention` updates the live session (and writes YAML) until restart/reload. Cleanup deletes **finished** runs whose `UpdatedAt` is older than `days` at startup and every hour when `enabled` and `days > 0`. | `enabled: true, days: 7` |

Scalar environment overrides (`GOA_` reflection walk over struct fields):
`GOA_ORCHESTRATOR_DEFAULT_TEMPLATE`, `GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY`,
`GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT`, `GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT`,
`GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS`. Map fields (`orchestrator.roles`,
`orchestrator.templates`, `pool.max_agents_per_model`) are **not** settable via
`GOA_*` env vars.

### Startup load vs run-time validation

- Unparseable YAML files are dropped as layers with a warning; other layers and
  defaults still merge.
- Before `Config.Validate()`, `sanitizeDanglingModelRefs` heals non-empty role
  `model` IDs that are absent from a non-empty `models:` catalog by rebinding them
  to `active_model` (if `active_model` is a configured model, else `models[0].id`)
  with a startup warning, and drops `pool.max_agents_per_model` caps for deleted
  models. This applies to both legacy `roles` and template `roles`, and leaves
  `role.provider` unchanged (a cross-provider heal can therefore surface a
  provider/model mismatch at strict template validation).
- `Config.Validate()` checks `default_template` exists in `templates`, template ID
  grammar, template `topology` non-empty and `hub`/`fanout`/`pipeline`, non-empty role maps,
  `role.model` non-empty and present in non-empty `models:`, `context_window` and
  `max_tokens >= 0`, and `thinking_level` in vocabulary. If merged validation
  still fails, `CascadeLoader.LoadWithReport` falls back to **embedded defaults**
  (without file layers, keeping env/CLI overrides) and records `UsedDefaults` and
  `FallbackErr` in the load report for the UI repair flow, leaving files on disk
  untouched.
- Draft saves and template runs apply the stricter
  `ValidateOrchestratorTemplate` rules (provider set/known/matching model,
  non-empty topology, managed role required for fanout/pipeline). Template role
  validation never falls back to `active_model`.

### Roles are free-form names bound to a provider+model

`orchestrator.roles` maps **role name → model binding** (plus optional `provider`).
Role names are chosen by you: the `hub` topology drives the role named
`orchestrator` (planner/delegator), and fanout/pipeline treat every role other
than `orchestrator` as a managed specialist role. Role names in templates are
validated to exclude whitespace, control characters, and `:` `/` `\`.

Legacy `orchestrator.roles` allow omitting `provider` (provider resolved from the
model / pool defaults). Template roles must set both `provider` and `model` on
every role.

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
  come from the role's `model` unless overridden per role (see below). Each role
  shows its effective level in orchestration footer stats.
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
  model's `models[].thinking_level` → `thinking_levels.default`. Valid
  canonical values are `off`, `minimal`, `low`, `medium`, `high`, `xhigh`.
  The level is sent on the wire (`reasoning` via `StreamOptionsForRole`) and
  displayed in stats.
- **role instructions (specialist roles only)** — non-`orchestrator` roles can
  carry their own instructions with `prompt` (inline) or a file
  `orchestrate/roles/<role>.md` in the prompts dir (`prompts.dir`, else
  `<project>/.goa/prompts`); inline wins when both exist. `specialistSystemPrompt`
  renders `orchestrate/hub_specialist.md` and appends those instructions so the
  specialist still reports self-contained results. For the reserved
  `orchestrator` role, `specialistSystemPrompt` returns `""` so the hub
  orchestrator keeps its own hub prompt (role `prompt` and role `.md` overrides
  do **not** apply to `orchestrator`). Example:

  ```yaml
  orchestrator:
    roles:
      orchestrator: {model: glm-5.2, provider: zai}
      coder:        {model: deepseek-v4-flash, provider: opencode-go, allowed_tools: [read, write, edit, bash]}
      tester:                         # a custom role: gates every change on the suite
        model: glm-5.2
        provider: zai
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

  In `hub` topology the delegate tool offers `tester` to the orchestrator
  alongside the other configured specialist roles; in `fanout` and `pipeline`
  every managed role receives the topology's role/carry prompt plus its system
  prompt with instructions.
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

- **hub** — drives the `orchestrator` role in a persistent conversation loop; the
  orchestrator is given a `delegate` tool to dispatch tasks to specialist roles
  and synthesize their answers. If no `orchestrator` role is configured, hub
  falls back to fanout over managed roles.
- **fanout** — runs every **managed** role (every role except `orchestrator`)
  once **in parallel** against the objective, subject to pool concurrency caps
  (acquisition queues FIFO when caps are full). Requires at least one managed
  role or fails with `no managed roles configured`.
- **pipeline** — runs **managed** roles sequentially in **sorted (lexicographic)
  role-name order**, feeding each role's last message plus the original
  objective (`pipeline_carry` prompt) as context to the next stage. Requires at
  least one managed role.

## Observability

While a run is active, the **chat viewport stays visible** and streams every
agent — the orchestrator and each specialist — as labelled, in-place-updating
blocks (thinking, content, tool calls with their results). A delegated task is
shown as a `↳ role ← task` card; `▶ role (model) started` opens an agent,
`↻ role · turn N` marks the next turn of a persistent agent (the hub
orchestrator), and a `■ role ok` marker closes each turn.

The footer below the input line carries **per-role aggregate orchestration stat
lines** (up to the 5 most recent distinct roles, aggregated by role and formatted
with the standard model/provider/thinking, token/cache/tool/context footer
formatter). A per-delegation tab strip also sits above the input editor when
delegation views are registered:

- `Tab` / `Shift+Tab` or `Alt+]` / `Alt+[` — next / previous multi-agent
  delegation tab (`Tab` yields to a visible completion popup).
- `Alt+1`…`Alt+9` — jump to multi-agent tab N.
- `/agent:tab:<id|label>` — switch to a delegation tab by ID (e.g.
  `dlg-coder-03`) or label; `/agent:replay` re-emits the active tab's history
  into terminal scrollback.

`/orchestrate:tab:<stats|conversation|1|2>` selects `stats` (`1`) or
`conversation` (`2`) on the run's internal `MultiAgentView` and flashes
`tab: Stats` / `tab: Conversation` (unknown keys flash `Unknown tab ...`). This
is a legacy internal view selector: the chat transcript and footer stats remain
the mounted UI surface. `/orchestrate:browser` opens a two-pane overlay listing
all runs on the left and details of the selected run on the right (`Esc` or `q`
closes it).

Run events (`run_started`, `agent_started` (with the delegated `task`),
`agent_message`, `agent_thinking`, `agent_tool_call` (complete calls only —
streamed input deltas stay on the live bus), `agent_tool_result`,
`agent_stats`, `agent_finished`, `run_finished`) are appended to
`.goa/orchestrator/<run-id>/events.jsonl`, so every run is persisted and
resumable/replayable via `ReplaySnapshot`.

## Steering

Steering has an explicit target independent of tab selection:

- **Target selection**: the steering target starts as `all` (broadcast).
  Press **`Ctrl+x`** to open the **steering-target picker** (numbered menu of
  `all` and live agent targets; select by number or arrow keys + `Enter`,
  `Esc` cancels). The input editor's bordered title shows the current target
  (`┨ steer all ┠` or `┨ steer <role> ┠`).
- **Typing in the input line**: non-slash text submitted while an orchestration
  view is active is routed as steering to that target (`all` → `SteerAll`,
  a specific target ID → `SteerAgent`); slash-prefixed input runs slash
  commands as usual.
- **Explicit command** (prompts for missing fields when interactive):
  `/orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>`
  - `id=all` broadcasts via `SteerAll`.
  - `id=orchestrator` (or alias `orch`) steers the orchestrator if one is live
    (otherwise flashes `No orchestrator agent is live right now.`).
  - Any other `id` calls `SteerAgent` and must be a live agent ID, otherwise
    returns `no live agent with id "<id>"`.
  - Requires an active orchestration runtime (`no active orchestration to steer`
    otherwise).

## Goal binding

In hosts with a goal manager (`GoalMode != nil`, such as the TUI and WebUI
server subsystems), new runs started from `/orchestrate` automatically bind a
fresh goal for the run's objective (`BindGoalToRuntime` → `CreateWithName`) — no
extra flag is needed. The optional `goal=<value>` key is accepted by the parser
into `OrchestrateInput.Goal` for forward compatibility but is not used to decide
whether to bind a goal.

On resume, goal binding differs slightly by path:

- **Interactive resume** (`/orchestrate:resume`) re-binds the goal only when the
  snapshot had one (`snap.GoalID != ""` and `GoalMode != nil`), adopting the
  existing goal so its history is preserved; a run that had no goal resumes
  goal-less.
- **Headless resume** (`goa --orchestrate <run-id>`, when `goalManager != nil`)
  calls `BindGoalToRuntime` with `snap.GoalID`: it adopts the existing goal when
  `snap.GoalID` is set, and creates a fresh orchestrator-managed goal when the
  run had none (a bind failure degrades to goal-less with a warning).

When a goal binder is attached, the run accrues aggregate token usage to the
goal; when the run finishes with no error (`run_finished` `ok=true`) the goal is
marked **complete** (`Complete`), and when the run fails or is aborted (budget
exhaustion, timeout, cancellation) the goal is marked **blocked** (`Block`).

## Caps & backpressure

`max_total_agents` bounds concurrent live agents across all models (embedded
default `8`; pool logic treats `0` as unlimited for that axis); `max_agents_per_model`
bounds per-model concurrency (each configured cap must be `>= 1`). Acquire blocks
(FIFO, context-cancellable) when a cap is saturated and proceeds as agents release.
Caps release on all exit paths (success, crash, context cancel).
