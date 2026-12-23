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
      model: <model-id>             # coordinator when entry_role resolves to orchestrator
    coder:
      model: main                   # "main" binds session active_model at run start
      # provider: <provider-id>     # optional for legacy roles; optional on model: main
      allowed_tools: [bash, edit]   # optional tool allowlist
      thinking_level: high          # optional override of the model's thinking level
      # prompt: |                   # role instructions (inline wins over role .md file)
      #   Implement the assigned task and run targeted tests.
  defaults:
    topology: hub                   # embedded default: hub (hub | fanout | pipeline)
    # entry_role: orchestrator      # global hub coordinator role (defaults to "orchestrator")
    # idle_summarize_seconds: 300   # YAML-only idle summarize delay (default 300s; 0 disables)

  # Optional named templates (complete role bindings; model may be a models[].id or "main"):
  default_template: build-review    # optional; noninteractive default and preselected picker item
  templates:
    build-review:
      topology: hub                 # required: hub | fanout | pipeline (lowercase)
      # entry_role: orchestrator    # optional per-template coordinator override
      roles:
        orchestrator:
          provider: <provider-id>   # optional when model: main; required for non-main template models
          model: <orch-model-id>    # models[].id or "main"
          thinking_level: xhigh
          # prompt: |               # coordinator instructions (injected into coordinator prompt)
          #   Coordinate carefully and delegate all file edits to executors.
        worker:
          model: main               # session active_model at run start (provider optional)
          thinking_level: high
          allowed_tools: [read, write, edit, bash]
```

A **built-in `default` template** (hub topology, `entry_role: orchestrator`, roles
`orchestrator` + `executor` + `reviewer` all on `model: main` with adapted role
prompts, and read-only `allowed_tools` on `reviewer`) is included in effective
templates (`config.EffectiveOrchestratorTemplates`) unless you define
`orchestrator.templates.default` (which overrides it).

2. Run from the TUI or WebUI using **colon syntax**. The slash router splits on
   `:` only — space-separated subcommands like `/orchestrate new hub ...`,
   `/orchestrate list`, or `/orchestrate manage` are **not** routed by the slash
   router. Separate options with commas (`key=value`):

```
/orchestrate                                                 Direct new run: template picker → objective prompt → run
/orchestrator                                                Same bare direct flow (also /orch, /orchestration)
/orchestrate:manage                                          Management menu (new / templates / roles / entry_role / resume / list / delete / browser / steer)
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

Aliases: `/orch`, `/orchestration`, and `/orchestrator` behave identically to
`/orchestrate` (including bare `/orchestrator` direct flow and `/orchestrator:manage`).

Headless resume of a persisted run:

```
goa --orchestrate <run-id>
```

`goa --orchestrate <run-id>` **only resumes** an existing run from
`.goa/orchestrator/<run-id>/events.jsonl`; it never starts a new run from a
template or topology.

## Templates

A template is a named `topology` plus optional `entry_role` and a complete `roles`
map under `orchestrator.templates.<id>`. Templates give a repeatable team binding
(provider, model, thinking level, tool allowlist, token limits, role prompts, and
request-receiving coordinator role) that does not require session-default role
synthesis. A role model of `"main"` (`model: main`) intentionally binds to the
session's `active_model` at run start on the run's cloned config; non-`main` role
models use their own bindings. **Effective templates** (`EffectiveOrchestratorTemplates`)
are your `orchestrator.templates` deep-cloned plus the shipped built-in `default`
template when you have not defined `templates.default`.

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

**Tab completions are clean**: under `/orchestrate`, completion items emit only
`template:<id>` (or `new:template:<id>` under `new:`) and clean subcommand tokens
— **never** `::` double separators and **never**
`"select an orchestration template"` placeholder rows. Completion candidates come from effective templates
(configured `orchestrator.templates` plus built-in `default` unless user-overridden).
The parser still accepts every literal `:template:<id>` and `::template:<id>` form
in the table above.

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
| **Explicit template** (any interactive/noninteractive) | Resolves that template from **effective templates** (configured templates plus built-in `default` unless user-overridden) or fails listing sorted available IDs (`unknown template "<id>" (available: ...)` or `(no templates configured in orchestrator.templates)`). Never opens the picker. Prompts for `objective` if missing/blank when interactive; noninteractive fails with `missing required argument 'objective'`. |
| **Interactive, no explicit template** (bare `/orchestrate`, `/orchestrator`, or `:new` without explicit ID) | If `default_template` is non-empty but missing from effective templates, fails with `invalid orchestrator.default_template "<id>": template not found in orchestrator.templates` **before** opening the picker. Otherwise opens the `Orchestration template:` picker (`default_template` is pre-highlighted, never auto-started — confirmation still prompts for `objective`). |
| **Noninteractive, `default_template` set** | Uses `default_template` (must exist in effective templates — so `default_template: "default"` selects built-in `default`). Noninteractive runs do not open a picker. |
| **Noninteractive, no `default_template`, empty `orchestrator.templates`** | Uses legacy `orchestrator.roles` behavior. Tests the **user** `orchestrator.templates` map (`len(oCfg.Templates) == 0`), not effective templates — built-in `default` is **not** auto-chosen noninteractively without `default_template: "default"`. |
| **Noninteractive, user `orchestrator.templates` non-empty, no `default_template`** | Fails with `orchestrator templates are configured (<sorted user template ids>) but no default_template is set; select one explicitly with :template:<id> or template:<id>` — never picks an arbitrary or alphabetical template. |

Interactive picker details:

- Entries come from **effective templates** in **lexicographic** order
  (`PreserveOrder: true` on all items): `default_template` (when valid) is
  labelled `<id> (default)` and initially highlighted; built-in `default` (when
  not user-overridden) is labelled `default (built-in)` and has
  `NonDeletable: true`. When `default_template` is unset (or `"default"`),
  built-in `default` is the initially highlighted item (`current` defaults to
  `"default"`). Followed by `Legacy roles / active model` and `+ New template`
  (both `NonDeletable: true` and `PreserveOrder: true`; `+ New template` is
  shown even when the user catalog is empty).
- **`+` and `-` in the picker**: pressing `+` (emits `__add__`) or choosing
  `+ New template` (`:new`) opens the shared creation wizard. `-` or `Delete`
  on a user template row emits `__delete__<id>` and opens a confirmation prompt
  `Delete template <id>?` (default `no`); confirming deletes it via
  `deleteOrchestratorTemplateByID` (which atomically clears `default_template`
  in the same write when deleting the default template), flashes the result,
  and reopens the picker. `NonDeletable: true` rows (`Legacy roles / active
  model`, `+ New template`, and built-in non-overridden `default`) consume `-`/
  `Delete` without emitting or closing, and the Selector footer hides the
  `- delete` hint when no row is deletable.
- Choosing a template or `Legacy roles / active model` prompts for `objective`
  (unless already supplied). An empty/whitespace objective at that prompt flashes
  `Objective is required; no orchestration started.` and starts nothing.
- Saving from `+ New template` on explicit `Save template` persists the template
  to home config and returns to the picker **preselecting the new ID without
  starting a run**. Cancelling the wizard discards the draft and returns to the
  picker (preselecting the prior highlight where applicable); Escape/cancel on
  the picker writes nothing and starts no run.
- Choosing `Legacy roles / active model` runs legacy `orchestrator.roles`. If
  `orchestrator.roles` is empty and `active_model` is set, Goa synthesizes
  `orchestrator`, `coder`, and `reviewer` roles bound to `active_model` and
  flashes a notice (same synthesis as noninteractive legacy runs).

Template runs **never** change the session's `active_model` / `active_provider`,
**never** rewrite persisted `orchestrator.roles`, template roles, or
`orchestrator.default_template`, and **never** substitute `active_model` for a
non-`main` template role model. Only the explicit `model: main` sentinel binds a
role to `active_model` at run start, and only on the run's cloned config.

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
must be lowercase.

**Coordinator (`entry_role`) precedence** for `hub`:

```
template entry_role → orchestrator.defaults.entry_role → "orchestrator"
```

`resolveTemplateOrchestrateConfig` stores `template.entry_role` (or global
`defaults.entry_role` when template `entry_role` is empty) into the cloned run's
`defaults.entry_role`. `Runtime.coordinatorRole()` returns `ResolveEntryRole(cfg,
roles)` for `hub` (canonical lowercase when that role exists in `roles`, else
`"orchestrator"`); for `fanout` and `pipeline` `coordinatorRole()` is fixed to
`"orchestrator"`. If effective topology is `hub` and `runHub` finds no role named
`coordinatorRole()` in `roles`, it falls back to `runFanout` over managed roles.

Pool limits (`orchestrator.pool`), retention (`orchestrator.retention`), and run
/ activity timeouts (`orchestrator.defaults.run_timeout`,
`orchestrator.defaults.activity_timeout`) are **global** settings and stay on the
global `orchestrator` section for both template and legacy runs.

### Template editor and `/config` CRUD

`+ New template` (or `+` from the `/orchestrate` picker), `/orchestrate:manage`
(`templates` / `roles` / `request role (entry_role)`), and
`/config → Orchestrator` share draft editors, validation, atomic provider+model
pickers, thinking-level pickers, and home-config section writers:

- `/orchestrate:manage` opens `Orchestrate manage:` (`new`, `templates`, `roles`,
  `request role (entry_role)`, `resume`, `list`, `delete`, `browser`, `steer` —
  all rows `NonDeletable` and `PreserveOrder`, so the footer hint shows no
  `- delete`). Pressing `Esc` from a config page opened here returns to
  `Orchestrate manage:`. (`/orchestrator:manage` works identically; space-only
  `/orchestrate manage` is not routed.)
- Creating from the picker saves only on explicit `Save template`
  confirmation, then returns to the picker preselecting the new ID (it does
  **not** start a run automatically).
- `/config → Orchestrator` top-level rows are `Roles`, `Templates`,
  `Request role (entry_role)` (global `defaults.entry_role` picker over
  `"auto (orchestrator)"` plus sorted canonical role names in `orchestrator.roles`,
  `NonDeletable`), `Pool`, `Defaults` (default topology picker only:
  `hub`/`fanout`/`pipeline`), and `Retention`.
- `Templates` lists effective templates sorted by ID (with `<id> (default)` on
  the current default and a description of topology and role count), including
  built-in `default` labelled `default (built-in)` and marked `NonDeletable`
  while it is not user-overridden, plus `+ New template` and `Default template`
  (a picker over sorted IDs plus `(none)` to clear `default_template`).
- Built-in non-overridden `default` detail offers **`Create user override in
  editor`** instead of editing the shipped built-in in place: saving creates
  `orchestrator.templates.default` in home config, after which `default` is a
  normal user-owned template (deletable). Deleting a user `default` override
  restores the built-in `default` in effective templates.
- User template detail shows topology and per-role bindings, and offers
  `Edit template`, `Request role (entry_role)`, `Set as default template` /
  `Clear default template`, and `Delete template` (confirmed; deleting the
  default template also clears `default_template` in the same atomic save).
- `+` (or `+ New template`) and `-` / `Delete` work on template lists too:
  `-` on a deletable user template asks `Delete template <id>?` (default `no`)
  and reopens the list on confirm or cancel; in `/config` list deletes re-render
  the list directly so `Esc` still returns to `Orchestrator settings:`.
  Non-deletable rows (action rows, detail rows, default-picker rows, built-in
  non-overridden `default`) have `NonDeletable: true` and consume `-`/`Delete`.
- The draft editor offers:
  - `Topology` (`hub`, `fanout`, `pipeline`)
  - `Request role (entry_role)` — per-template `entry_role` overriding global
    `defaults.entry_role` (must match a role key in the template's roles
    case-insensitively)
  - One `Role: <name>` row per role in the draft plus `+ Add role`
  - Per-role editor (`orchestrator_template_role_editor.go`): `Model & provider`
    (picker offers **`main (active session model)` first**, then an atomic
    provider+model picker over configured models so provider and model cannot
    drift apart), `Thinking level` (`(inherit)` or `off`, `minimal`, `low`,
    `medium`, `high`, `xhigh`), `Instructions / prompt`, `Allowed tools`,
    `Context window`, `Max tokens`, and `Remove role` (confirmed)
  - `Default template` choice on save: `Keep current default`,
    `Set as default template`, or `Clear default template`
  - `Save template` (validates and persists) and `Cancel` (discards changes).
- **Role-add wizard** (both template editor and `/config → Orchestrator → Roles`
  `— add role —`): collects `name → model → thinking → prompt` in one atomic
  sequence ("a role = a prompt"). `main` is offered first in the model step.
  Raw name input is validated via `checkNewRoleName(value)` **before** trimming:
  leading or trailing whitespace is rejected, and the stored role name is
  canonical lowercase. Cancel at any step (including the prompt step) writes
  nothing. Global role detail (`/config → Orchestrator → Roles` → role) exposes
  Model (with `main`), Provider, Thinking level, Prompt, Allowed tools, and
  Remove role (confirm default `no`).
- Validation on save (`ValidateOrchestratorTemplatesForUse` → per-template
  `ValidateOrchestratorTemplate`) is strict and atomic:
  - Every role requires non-empty `model`: either a `models[].id` in the
    configured catalog OR the sentinel `"main"` (`config.ModelMain`). For
    non-`main` models, `provider` must be set, exist in configured providers,
    and match `models[].provider` for the chosen model. For `model: main`,
    `provider` is optional — when set it must exist in `providers:`; when
    omitted, run start resolves provider from the catalog entry of
    `active_model` (`models[active_model].provider`), else `active_provider`.
    `model: main` fails at run start if `active_model` is empty, and never
    rewrites `active_model`, `active_provider`, or persisted role configs.
  - Non-empty `entry_role` must match a role key in the template's `roles`
    (case-insensitive).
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
| `templates` | Merged **per template ID with whole-template replacement**: defining `templates.foo` in a higher layer replaces `topology`, `entry_role`, and all `roles` of `foo` (other IDs stay). Effective templates add built-in `default` at read time (never mutating this merged map). | `{}` (plus built-in `default` in effective templates) |
| `default_template` | Higher layer wins only when **non-empty** — `default_template: ""` in a higher layer cannot clear an inherited default. | `""` (unset) |
| `pool.max_total_agents` | Higher layer wins when **non-zero** (`0` keeps inherited value even though pool logic treats `0` as unlimited). | `8` |
| `pool.max_agents_per_model` | Merged per model key (higher layer overwrites per-model numbers; values must be `>= 1`). | `{}` |
| `defaults.topology` | Higher layer wins when non-empty (`hub` \| `fanout` \| `pipeline`). | `hub` |
| `defaults.entry_role` | Higher layer wins when non-empty; canonicalized to lowercase at run resolution (`ResolveEntryRole`). | `""` (resolves to `orchestrator`) |
| `defaults.idle_summarize_seconds` | `*int` pointer merged by deep copy: non-nil value in a higher layer overrides inherited value **including explicit `0`** (`0` disables orchestration idle summarize). Unset (`nil`) leaves inherited value, then explicit `context_compression.idle_summarize.delay_seconds` or `300` applies at run time. Must be `>= 0`. | `nil` (300s fallback) |
| `defaults.run_timeout` | Higher layer wins when non-empty; run launcher falls back to `1h` when empty, unparseable, or `<= 0`. | `"10m"` |
| `defaults.activity_timeout` | Higher layer wins when non-empty; run launcher falls back to `2m` when empty, unparseable, or `<= 0` (timer resets on runtime events). | unset (`2m` fallback) |
| `retention` | **Not merged from YAML layers**: `mergeOrchestrator` omits `Retention`, so `orchestrator.retention.*` in YAML files is ignored on load and `/config:reload`. `/config → Orchestrator → Retention` updates the live session (and writes YAML) until restart/reload. Cleanup deletes **finished** runs whose `UpdatedAt` is older than `days` at startup and every hour when `enabled` and `days > 0`. | `enabled: true, days: 7` |

Scalar environment overrides (`GOA_` reflection walk over struct fields with
string/bool/int/float leaves):
`GOA_ORCHESTRATOR_DEFAULT_TEMPLATE`, `GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY`,
`GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE`, `GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT`,
`GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT`,
`GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS`. Map fields (`orchestrator.roles`,
`orchestrator.templates`, `pool.max_agents_per_model`) and pointer fields such as
`defaults.idle_summarize_seconds` (`*int`) are **not** settable via `GOA_*` env
vars (`idle_summarize_seconds` is YAML-only).

### Startup load vs run-time validation

- Unparseable YAML files are dropped as layers with a warning; other layers and
  defaults still merge.
- Before `Config.Validate()`, `sanitizeDanglingModelRefs` heals non-empty role
  `model` IDs (other than `"main"`) that are absent from a non-empty `models:`
  catalog by rebinding them to `active_model` (if `active_model` is a configured
  model, else `models[0].id`) with a startup warning, and drops
  `pool.max_agents_per_model` caps for deleted models. This applies to both legacy
  `roles` and template `roles`, skips `"main"` (and `ClearModelReferences` skips
  `"main"` too), and leaves `role.provider` unchanged (a cross-provider heal can
  therefore surface a provider/model mismatch at strict template validation).
- `Config.Validate()` checks `default_template` exists in **effective templates**
  (`EffectiveOrchestratorTemplates`, so `default_template: "default"` is valid),
  template ID grammar, template `topology` non-empty and `hub`/`fanout`/`pipeline`,
  non-empty role maps, duplicate case-insensitive role names (e.g. `Executor` and
  `executor` together), `defaults.idle_summarize_seconds >= 0`, `role.model`
  non-empty and present in non-empty `models:` **or equal to `"main"`**,
  `context_window` and `max_tokens >= 0`, and `thinking_level` in vocabulary
  (`Config.Validate` does not require template role `provider` or check
  provider/model match — `ValidateOrchestratorTemplate` does). If merged
  validation still fails, `CascadeLoader.LoadWithReport` falls back to
  **embedded defaults** (without file layers, keeping env/CLI overrides) and
  records `UsedDefaults` and `FallbackErr` in the load report for the UI repair
  flow, leaving files on disk untouched.
- Draft saves and template runs apply the stricter
  `ValidateOrchestratorTemplate` rules: non-`main` provider set/known/matching
  model (`model: main` provider optional but known when set), non-empty `model`,
  non-empty topology, non-empty `entry_role` must match a template role
  case-insensitively, managed role required for fanout/pipeline. Non-`main`
  template role models never fall back to `active_model`; only `model: main`
  resolves to `active_model` (after validation, on the cloned run config).

### Roles are free-form names bound to a provider+model

`orchestrator.roles` maps **role name → model binding** (plus optional `provider`).
Role names are chosen by you and are **case-insensitive**, canonicalized to
lowercase at config validation/runtime boundaries (`CanonicalOrchestratorRoleName`,
`NormalizeOrchestratorRoles`); defining two keys that differ only in case (e.g.
`Executor` and `executor`) fails validation with a duplicate-role error.
`CanonicalOrchestratorRoleName` lowercases and trims; role keys must be non-empty,
trimmed, and exclude whitespace, control characters, and `:` `/` `\`.

The `hub` topology drives the **coordinator role** (`entry_role` resolved via
`ResolveEntryRole` — `template.entry_role` → `defaults.entry_role` →
`"orchestrator"`, falling back to `"orchestrator"` if the configured name is not
in the resolved roles map). `fanout` and `pipeline` treat every role except
`coordinatorRole()` and `"orchestrator"` as a **managed** role (`managedRoles()`,
returned in sorted order).

Legacy `orchestrator.roles` allow omitting `provider` (provider resolved from the
model / pool defaults). Template roles must set `model` (a `models[].id` or
`"main"`); non-`main` template roles must also set `provider` (matching the
model's provider), while `model: main` roles may omit `provider`.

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
- **role instructions (both coordinator and specialist roles)** — every role,
  including the hub coordinator, resolves its own `roleInstructions` with
  precedence:

  ```
  inline role.prompt (non-empty)
    → <promptDir>/orchestrate/roles/<role>.md (role canonical lowercase)
    → empty extra instructions (built-in focus/contract still apply)
  ```

  Here `promptDir` is `prompts.dir` when non-empty, else
  `<projectDir>/.goa/prompts` (`prompts.LoadOrchestrateRolePrompt` rejects `..`
  and path separators in the role name). Prompt composition:
  - **Coordinator** (`orchestratorSystemPrompt`, used when role equals
    `f.coordinatorRole()`): renders `orchestrate/hub_orchestrator.md` with
    `Coordinator`/`Role`, `Roles` (`specialistRoleRoster` — sorted non-coordinator
    role summaries from first line of role prompt or default focus), and the
    resolved `roleInstructions` in `{{.Instructions}}` (and appends them
    explicitly if a user override of `hub_orchestrator.md` omits
    `{{.Instructions}}`), followed by base context (`<tool_usage>`,
    `<project_context>` from `AGENTS.md` / context files, `<workspace_scope>`).
  - **Specialists** (`specialistSystemPrompt`): renders `orchestrate/hub_specialist.md`
    with `Role` (canonical lowercase), built-in `defaultRoleFocus(role)` in
    `{{.RoleFocus}}` and the handoff contract BEFORE `{{.Instructions}}` (the
    resolved inline/file instructions, last in the template), followed by base
    context. (If `specialistSystemPrompt` returns `""` — e.g. literal role name
    `orchestrator` when a different `entry_role` is coordinator — `agentConfig`
    falls back to `defaultRoleFocus(role)` plus a self-contained report
    instruction, never the generic pool role prompt.)
  - The coordinator's prompt is injected **only** into the coordinator's system
    prompt and never leaks into `hub_specialist.md` or other specialists.
  - Both prompts are computed once per agent at creation and are static
    (byte-identical across turns of that agent, preserving prefix caching).

  Example:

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

  In `hub` topology the `delegate`/`rework` tools offer `tester` in their role
  enum alongside every other configured role except `coordinatorRole()`
  (`delegateRoles`, sorted); in `fanout` and `pipeline` every managed role
  receives its role/carry prompt plus its system prompt with instructions.
- **allowed tools policy** — when `len(role.allowed_tools) == 0` (omitted or
  empty), the hub coordinator (`isCoordinator` true) gets only the read-only
  intersection of the pool's tools (`glob`, `grep`, `lsp`, `read`,
  `read_media_file`, `search`, `smartsearch`, `webfetch` — those actually present
  in the pool) with `ExactAllowedTools: true` (so it is never widened to all pool
  tools), plus `delegate`, `rework`, and `ask_user` attached **only** to the
  coordinator handle. `bash`/`edit`/`write`/`python` are excluded unless you
  explicitly list them in the role's `allowed_tools`. An explicit non-empty
  `allowed_tools` list is always honored verbatim (also with
  `ExactAllowedTools: true` on the coordinator). Specialists keep their configured `allowed_tools`
  (empty/nil means pool tools, `ExactAllowedTools: false`) and never receive
  `delegate`/`rework`/`ask_user` from the coordinator handle attachment.
- **context compression and idle summarize** — the per-model policy the main
  agent gets (`context_compression` folded with `context_compression.per_model[<id>]`,
  including micro compaction and tool-result pruning) is applied to every
  sub-agent of that model, with an orchestration-specific **idle summarize**
  override so a waiting model compacts before the provider prompt cache expires:
  `orchestrator.defaults.idle_summarize_seconds` (YAML-only `*int`, `>= 0`; not
  exposed in `/config` or `GOA_*` env) wins when non-nil — including explicit `0`
  which disables orchestration idle summarize — otherwise an explicit global
  `context_compression.idle_summarize.delay_seconds` applies, else **300 seconds**
  (5 minutes). Idle summarize uses `TriggerPercent: 0` (any non-empty history
  summarizes regardless of context occupancy, so models with unknown context
  windows still compact) and runs after a turn has been idle longer than the
  delay, serialised with activity and cancelled when a new turn starts.
- **cache isolation** — every agent owns a fresh cache identity; two agents
  never share a provider prefix cache even with identical prompts. Within one
  agent the identity survives ordinary appends and rotates on any non-append
  rewrite (clear, compaction — `cacheGeneration` bump rotates both `SessionID`
  and `CacheSeqID`). Every stream and remote compaction stamps a non-empty
  `SessionID` (defaulting to `CacheSeqID` when unset, derived from per-agent
  cache context ID + generation + provider/model hash; explicit `SessionID` is
  never overwritten), so OpenCode requests always carry a non-empty
  `x-opencode-session` header.

#### The hub is one conversation

In `hub` topology the coordinator agent (`entry_role`) is kept for the whole run:
planning, the specialist results it is handed, and the final synthesis are turns
of one conversation, so consecutive turns extend the same provider cache prefix
(`cache_read` grows turn over turn). Each specialist is context-isolated: it gets
its own specialist system prompt (`hub_specialist.md` + role focus + its own
instructions + base context) and a task/brief message wrapping the team objective
(`hub_task.md`), never the coordinator's conversation, system prompt, user
messages, or other specialists' outputs. Its final message is what the
coordinator sees (plus specialist reports summarized in continuation prompts).
The chat shows the delegated task as a `↳ role ← task` card before the
specialist's stream.

## Topologies

- **hub** — drives the `coordinatorRole()` (`entry_role`, default `"orchestrator"`)
  in a persistent conversation loop through six workflow stages defined in
  `hub_orchestrator.md`:
  1. **Intake and clarification** (coordinator): restate objective, inspect key
     files read-only, identify constraints; `ask_user` only for blocking
     ambiguity.
  2. **Plan** (coordinator — or the `planner` role when present in the roster):
     concise ordered subtasks with scope and verification criteria.
  3. **Implementation** (`delegate` to `executor` or `coder` or matching domain
     specialist): coordinator does NOT write/edit files itself.
  4. **Review** (`delegate` to `reviewer` when present; otherwise labelled
     read-only self-review stated honestly in the final answer).
  5. **Bounded rework loop** (`rework` with specific feedback naming every issue,
     exact paths, expected outcome): at most **3 rounds** on the same issue, then
     stop and report what remains unresolved.
  6. **Final synthesis** (coordinator, **no tool calls**): exact changed paths,
     only commands/results actually reported run (or verified read-only), and
     remaining issues — never claim unrun tests passed.

  Handoff contract (both directions):
  - Coordinator → specialist (`delegate` `task`, `rework` `feedback`) brief must
    contain **Goal**, **Context and findings** (exact file paths and key symbols),
    **Scope and constraints**, **Deliverables**, and **Verification**.
  - `delegate` and `rework` run specialists asynchronously and return immediately
    — the coordinator ends its turn after delegating instead of polling or
    duplicating work. Parallel `delegate` calls in one turn are allowed **only
    for different roles** (the runtime tracks latest result per role). Continuation
    prompts resume the coordinator with specialist final reports and route by
    `STATUS:`.
  - Specialist → coordinator final message starts with `STATUS: PASS`,
    `STATUS: ISSUES`, or `STATUS: BLOCKED` (`STATUS: APPROVE` is treated as `PASS`,
    `STATUS: CHANGES_REQUESTED` as `ISSUES`), followed in order by five labels:
    `Summary`, `Files`, `Verification`, `Issues`, `Next steps` (use `none` when
    empty — never drop a label). Partial work is labelled `INCOMPLETE:` in
    `Summary` and missing/unclear `STATUS:` is treated as unverified.
  - The specialist roster (`specialistRoleRoster`, `delegateRoles`) lists sorted
    roles excluding `coordinatorRole()` (when `entry_role` is a custom role such as
    `lead`, `orchestrator` can appear as a specialist role in that roster).
  - If no `coordinatorRole()` role is configured in `roles`, hub falls back to
    `runFanout` over managed roles.
- **fanout** — runs every **managed** role (`managedRoles()`: all roles except
  `coordinatorRole()` and `"orchestrator"`, canonical lowercase) once **in
  parallel** against the objective, subject to pool concurrency caps (acquisition
  queues FIFO when caps are full). Requires at least one managed role or fails
  with `no managed roles configured`.
- **pipeline** — runs **managed** roles sequentially in **sorted (lexicographic)
  role-name order**, feeding each role's last message plus the `pipeline_carry`
  prompt containing the original objective as context to the next stage. Requires
  at least one managed role. `pipeline` runs on `runCtx` so `Cancel()` reaches
  in-flight stages.

## Observability

While a run is active, the **chat viewport stays visible** and streams every
agent — the coordinator and each specialist — as labelled, in-place-updating
blocks (thinking, content, tool calls with their results). A delegated task is
shown as a `↳ role ← task` card; `▶ role (model) started` opens an agent,
`↻ role · turn N` marks the next turn of a persistent agent (the hub
coordinator), and turn outcomes close with **`■ <role> ok`**, **`■ <role> cancelled`**
(user stop / cancellation — never reported as crashed), or **`■ <role> crashed: <reason>`**
(genuine non-cancelled failures; failed delegations also record
`DELEGATION FAILED (<err>): <err>` in the coordinator's continuation input so
errors are never silently dropped).

### Footer during orchestration

The footer below the input line uses structured orchestration role rows
(`SetOrchestrationRows`) while a run is active:

- **Line 1 (full width)** keeps workdir + git branch on the left (`⎇ branch` shown
  when width > 50) and the mode/profile badge (e.g. `PLAN`) aligned right.
  Unrelated `SetData` partial updates preserve these rows.
- **Up to 5 per-role rows** (most recent distinct roles aggregated by role), each
  spanning full width:
  - Left: the **work spinner immediately before the busy role label** (e.g.
    `⟳ Orchestrator: ↑118.2K ↓3.9K`) or a matching display-width blank indent for
    idle roles so labels align in one column. No `" - "` separator is inserted.
  - Right (flush right): `(provider) model • level` (`level` omitted when empty
    or `off`) plus per-provider **quota** from the provider-quota plugin (e.g.
    `(kimi-code) k3-1-pro • xhigh [42%|18%]`). At narrow widths left token stats
    are dropped before truncating the right model/quota suffix. The provider and
    model name are colored by `modelColor(r.Active, peakStatusForProvider(...))`
    (red in a peak window, orange in peak grace margin, otherwise green when
    active and faint when idle); quota text keeps its plugin-provided ANSI colors.
- **Quota source and last-good caching**: per-provider status comes from the
  plugin's registered `"quota"` status renderer reading its cache (never fetching
  from JS on render). Local providers show `[∞]`; non-local providers without a
  quota fetcher show nothing; a cold cache shows `[…]`. If the plugin VM is busy
  or render is skipped (`ok=false`), the footer keeps the last-good quota string
  cached for that provider (`orchQuotaStatusCache`); authoritative empty results
  (`ok=true`, `""` such as `no_api_key`) clear it. Plugin segment refreshes also
  refresh role-row quotas.
- When the run ends, orchestration rows clear explicitly and the footer returns
  to its normal idle lines.

A per-delegation tab strip also sits above the input editor when delegation views
are registered:

- `Tab` / `Shift+Tab` or `Alt+]` / `Alt+[` — next / previous multi-agent
  delegation tab (`Tab` yields to a visible completion popup).
- `Alt+1`…`Alt+9` — jump to multi-agent tab N.
- `/agent:tab:<id|label>` — switch to a delegation tab by ID (e.g.
  `dlg-coder-03`) or label; `/agent:replay` re-emits the active tab's history
  into terminal scrollback.

`/orchestrate:tab:<stats|conversation|1|2>` selects `stats` (`1`) or
`conversation` (`2`) on the run's internal `MultiAgentView` and flashes
`tab: Stats` / `tab: Conversation` (unknown keys flash `Unknown tab ...`). This
is a legacy internal view selector: the chat transcript and footer role rows
remain the mounted UI surface.

`/orchestrate:browser` opens a centered, exact-width **two-pane run browser
overlay**: top border `┌...┬...┐`, divider `├...┼...┤`, bottom border `└...┴...┘`
with matching junction columns, padded left and right panes, and its `loaded ...`
footer **inside** the box above the bottom border. Keys: `↑` / `↓` select a run;
`q`, `Esc`, or `Ctrl+C` closes it (`Enter` is not bound to close or resume).

## Stopping with Esc

`Esc` is a hard stop for running models (`App.handleEscape` in `internal/app/tui.go`):

- **Cancels everything active**: pending main-input request, active slash
  command (`commandCancel`), the main agent turn (`agentMgr.CancelTurn`), goal
  auto-drive (`goalDriver.Stop()`), foreground orchestrator
  (`foregroundOrch.Cancel()`, cancelling both run context and any armed pipeline
  `stageCancel`), and the active `/orchestrate` runtime (`orchActive.Get().Cancel()`).
  Background `bg_exec` / `ssh_bash` processes and PTYs are cleaned up too.
- **Works even with the completion popup open**: outside history-search mode,
  `Esc` on an open completion popup closes the popup **and** queues `OnEscape`,
  so `handleEscape` still runs. (`Esc` in history-search mode exits search only.)
- **Stops models across topologies and child agents**: `hub`, `fanout`, and
  `pipeline` all run on cancellable contexts derived from `runCtx` (including
  `runPipeline` on `runCtx`), child `AgentTool` foreground model runs inherit the
  tool execution context (`ExecuteContext`), foreground runs cancel mid-stage via
  `stageCancel`, and the hub loop waits for delegations via
  `WaitForDelegationsContext(ctx)` so a slow/hung specialist cannot keep the run
  stuck after cancellation.
- **Terminal feedback and cancelled (not crashed) outcomes**: when an
  orchestration or foreground run is being stopped, chat flashes
  `⏹ orchestration stop requested (Esc)`. Cancelled turns emit
  `EventAgentFinished` with `outcome: "cancelled"` (`■ <role> cancelled`), per-agent
  snapshot status is `AgentCancelled` (`"cancelled"`), `EventRunFinished` carries
  `ok: false, cancelled: true` (mapped to run view status `"cancelled"`), and
  cancelled runs do not record `DELEGATION FAILED` or resume the coordinator.
  Cancelled runs/stages are not marked completed in snapshot replay and remain
  resumable.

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
