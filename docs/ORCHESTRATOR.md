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

> **Model self-service config (no source checkout, no UI needed):** read
> `goa://CONFIGURATION` section **Model self-service configuration**
> (`Recipe 1: Orchestration (orchestrator.roles)`). Three offline-capable paths:
> `goa config set orchestrator.roles.<name> '<json>'` / `goa config get ...` via
> `bash` (works from any directory, offline, even while `goa` tool is OFF);
> the `goa` tool `{"command_string": "/config:set orchestrator.roles.<name> ..."}`
> (when `tools.enabled.goa: true`); or `read` + `edit` on the YAML layer files
> (`<home>/.goa/config.yaml`, `<project>/.goa/config.yaml`,
> `<project>/.goa/config.local.yaml`). All three strict-validate before write.
> Note `goa` tool `/orchestrate` is **not** in its allowlist — start runs via
> the user's `/orchestrate` command; `goa` tool `/model` and `/config:set` can
> change active model and role bindings.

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
| `/orchestrate:template:My orchestrator` | `["template", "My orchestrator"]` → `new` with `template=My orchestrator` |
| `/orchestrate:template:My orchestrator,topology=fanout` | Spaced ID followed by `,topology=fanout` → `template=My orchestrator`, `topology=fanout` |
| `/orchestrate:template=My orchestrator` | `["template=My orchestrator"]` → `new` with `template=My orchestrator` |
| `/orchestrate:new:template:My orchestrator` | `["new", "template", "My orchestrator"]` → `new` with `template=My orchestrator` |
| `/orchestrate:new:template=My orchestrator,topology=pipeline` | `["new", "template=My orchestrator,topology=pipeline"]` → `template=My orchestrator`, `topology=pipeline` |

**Tab completions are clean**: under `/orchestrate`, completion items emit only
`template:<id>` (or `new:template:<id>` under `new:`) and clean subcommand tokens
— **never** `::` double separators and **never**
`"select an orchestration template"` placeholder rows. Completion candidates come from effective templates
(configured `orchestrator.templates` plus built-in `default` unless user-overridden)
and are filtered **case-insensitively** by prefix.
The parser still accepts every literal `:template:<id>` and `::template:<id>` form
in the table above.

**Completion works across spaces in template IDs**: typing
`/orchestrate:template:My ` opens (or keeps open) the completion popup listing
`template:My orchestrator` and other matching IDs, and continuing to type (e.g.
`orche`) narrows them. Because `Editor.completionPrefix()`
(`tui/editor_completion.go`) checks whether the completer returns a candidate
starting with the whole slash line up to the cursor, it replaces the **entire**
prefix from `/` through the cursor once on `Tab` — producing exactly
`/orchestrate:template:My orchestrator` with no duplicated `template:` text and
no leftover fragment after the cursor. Lines where the completer returns no
full-line candidate (such as `/orchestrate:new:objective=Fix race condition`, or
a slash command typed in the middle of prose) keep ordinary last-word completion
(`condition`).

Rules:

- **Option tokens**: after the router splits on `:`, a token is a template option
  when it is `:template`, starts with `:template:`, equals `template`
  (case-insensitive), or has key `template` (case-insensitive) before `=` or `:`.
  A bare `template` token takes its ID from the next token; a `key=value` or
  `key:value` token takes the value after the separator (trailing `,key=value`
  pairs in that same value are also parsed).
- **Template IDs** are **free-form and case-sensitive** (`config.ValidateOrchestratorTemplateID`):
  - Length **1–64 runes** (Unicode code points).
  - **No leading or trailing whitespace** (`strings.TrimSpace(id) == id`).
  - **First rune is a Unicode letter or digit** (`unicode.IsLetter` or `unicode.IsDigit`).
  - **Subsequent runes** may only be Unicode letters, Unicode digits, ASCII
    space (`' '`), `.`, `_`, or `-`.
  - Valid examples: `review`, `My orchestrator`, `Équipe QA`, `build_review.v2`,
    `2nd pass`. Template map lookup is by exact ID (`My orchestrator` is distinct
    from `my orchestrator`; there is **no** case canonicalization for IDs).
  - Empty IDs, >64-rune IDs, leading/trailing spaces, leading `.` or `-`, tabs
    (or other internal whitespace beyond ASCII space), `:`, `/`, `\`, `=`, `,`,
    and `$` are rejected at parse and config-validation time. On the command
    line a comma after the ID starts trailing `key=value` options instead.
  - Prefer the colon or `template=` forms above for spaced IDs
    (`/orchestrate:template:My orchestrator` or
    `/orchestrate:template=My orchestrator`). A line with **no** colon after the
    command name — for example `/orchestrate new template My orchestrator` —
    is not routed by the colon slash router at all (use `new:` colon syntax).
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
  `- delete` hint when no row is deletable. General `Selector` hotkeys
  (`tui/selector.go`, default keymap — in `ReorderMode` such as `/goal:manage`
  `+`/`-` move items instead):
  - With an **empty** search filter: `+` emits `__add__` and is always consumed;
    `-` emits `__delete__`+value on deletable rows and is consumed (emitting
    nothing) on `NonDeletable` or sentinel rows (`__add__`, `__custom__`,
    `__add_first__`, `__add_last__`, `__done__`); `e` emits `__edit__`+value only
    on `Editable: true` rows and otherwise types `e` into the filter.
  - With a non-empty search filter: printable `+`/`-`/`e` type into the filter.
  - The **`Delete` key** (`KeyDelete`) emits `__delete__`+value on deletable
    rows regardless of filter text and is consumed without emitting on
    non-deletable rows. `Backspace` never deletes — it only edits the filter.
- Choosing a template or `Legacy roles / active model` prompts for `objective`
  (unless already supplied). An empty/whitespace objective at that prompt flashes
  `Objective is required; no orchestration started.` and starts nothing.
- Saving from `+ New template` on explicit `Save template` persists the template
  to home config and returns to the picker **preselecting the new ID without
  starting a run**. The wizard runs **roles-first**: `Template ID:` →
  `Template roles (<id>):` roles list (`Continue`) → `Template topology:` →
  draft hub `New template <id>:` → `Save template` (details below). Cancelling
  the wizard discards the draft and returns to the picker (preselecting the
  prior highlight where applicable); Escape/cancel on the picker writes
  nothing and starts no run.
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
- `Templates` opens `Orchestrator templates:` listing effective templates
  sorted lexicographically by ID (`PreserveOrder: true`): current
  `default_template` is labelled `<id> (default)`, built-in non-overridden
  `default` is labelled `default (built-in)` and marked `NonDeletable: true`
  (when `default_template` is also `"default"` and still non-overridden the
  label is `default (default) (built-in)`), and descriptions show
  `<topology> · <N> role(s)`. Action rows `+ New template` and
  `Default template` (description = current default ID or `(none)`) are
  `NonDeletable: true`.
- Selecting `Default template` on that list opens the `Default template:`
  selector (`m.open(m.openOrchestratorDefaultTemplate)`), which offers:
  1. Every effective template ID in lexicographic order (`Value` = ID,
     `Label` = ID, `NonDeletable: true`).
  2. **`customized`** (`Value` `:customized`, `NonDeletable: true`) — opens
     the **customized model wizard** (below) instead of setting a default
     immediately.
  3. **`(none)`** (`Value` `:clear`, `NonDeletable: true`) — clears
     `default_template`. (`default_template: "default"` remains valid via
     effective templates when selected by its ID `default`.)
  The current row is `default_template` when present in effective templates,
  else `(none)`. Selecting an existing ID or `(none)` writes once via
  `setDefaultOrchestratorTemplateByID` (failure flashes and reopens
  `Default template:`) and then calls `m.back()`. Selector rows in
  `Default template:` are all `NonDeletable`, so `-`/`Delete` never close it.
- **Customized model wizard (`Default template` → `customized`)** — lets you
  customize provider/model and thinking level for the default template's
  roles and save the result as a template without touching the active
  session model (`active_model` / `active_provider` are never modified):
  - **Base**: uses `orchestrator.default_template` when present in effective
    templates (and non-empty), else built-in `default` (`<baseID>`). All
    edits mutate a deep-copied `templateDraft`.
  - **Bindings page** `Customize models (<baseID>):` lists each role sorted
    by name with description `<binding> · <level>` (`level` =
    `thinking_level` or `default`), followed by `same as default for all
    roles` (sets every draft role to `model: main` and clears `provider` in
    draft), `Review & save…`, and `Cancel`. All rows are `NonDeletable`.
  - **Per-role flow**: choosing a role opens `Role model (<name>):` (the
    atomic provider+model picker below) then `Role thinking level (<name>):`.
    `model`, `provider`, and `thinking_level` are written to the draft role
    **together only after both steps succeed** and the thinking level is a
    valid level or `(inherit)`. Cancelling either step returns to
    `Customize models (<baseID>):` with the role unchanged.
  - **Review & save page** `Review & save models (<baseID>):` has a
    **multiline title** showing every draft role on its own line
    (`  <role>: <binding> · <level>`) and five options:
    - `Save as <baseID> user override & set default` — writes
      `orchestrator.templates.<baseID>` in home config (creating a user
      override when `<baseID>` is built-in `default`) and sets
      `default_template` to `<baseID>`.
    - `Save as new template & set default` — prompts `Template ID:` (new
      free-form ID, see validation below) and saves the draft under it
      **and** sets `default_template` to it.
    - `Save as new template only` — prompts `Template ID:` and saves the
      draft under it while **keeping** current `default_template` unchanged.
    - `Back to bindings` — returns to `Customize models (<baseID>):`.
    - `Cancel` (or Esc) — returns to `Default template:` without saving.
  - **New ID validation** for the two new-template targets trims input,
    requires `ValidateOrchestratorTemplateID(id)` and checks that `id` is
    **not already present in `EffectiveOrchestratorTemplates`** (so IDs
    defined in higher-precedence layers are also rejected). Invalid input
    flashes `Invalid template ID: <err>` and re-opens `Template ID:` with
    the typed text preserved; Esc on `Template ID:` returns to Review.
  - **Save & error semantics**: each save calls `saveOrchestratorTemplateDraft`
    once (strict candidate validation + single home-config write of
    `orchestrator`, updating live `ctx.Config` only after the write
    succeeds). On failure it flashes `Cannot save template: <err>` and stays
    on the review page for retry. If a higher-precedence project/local layer
    overrides the effective template or `default_template` after reload, it
    flashes a warning naming the higher-precedence override and reopens
    `Default template:`. On success it flashes (`Template "<id>" saved and
    set as default template.` when default was set, else `Template "<id>"
    saved.`) and returns to the caller page (`m.back()` when opened from
    the templates list, otherwise `Default template:`). `Cancel`/Esc on the
    wizard never push extra `m.history` entries, so Esc on `Default template:`
    backs out normally.
- **Template detail page** (`Template <id>:` on `Orchestrator templates:`):
  all rows are `NonDeletable: true`:
  - `Edit template` (or **`Create user override in editor`** on built-in
    non-overridden `default`) — opens the draft editor hub directly on a
    deep copy of that template. Saving from `Create user override in
    editor` creates `orchestrator.templates.default` in home config, after
    which `default` is a normal user-owned template (deletable); deleting
    that user `default` override restores the built-in `default`.
  - `Set as default template` / `Clear default template` — toggles
    `default_template` directly (`toggleTemplateDefaultFromDetail`) in one
    validated write and reopens detail.
  - `Delete template` — user-owned templates only; asks confirmation and on
    confirm deletes in one atomic write (also clearing `default_template`
    in the same save when deleting the default).
  - `Topology` — opens `Template topology (<id>):` (`hub`/`fanout`/`pipeline`)
    and persists a changed topology directly.
  - `Request role (entry_role)` — flashes configured and effective request
    role (informational; edit `entry_role` via `Edit template` hub or
    `YAML`). `Role: <name>` rows similarly flash full role details.
- `+` (or `+ New template`) and `-` / `Delete` work on template lists and the
  `/orchestrate` picker too (template detail pages mark all rows
  `NonDeletable` and use the explicit `Delete template` row): `-` on a
  deletable user template asks `Delete template <id>?` (default `no`) and
  reopens the list on confirm or cancel; in `/config` list deletes re-render
  the list directly so `Esc` still returns to `Orchestrator settings:`.
  Non-deletable rows (action rows, detail rows, `Default template:` selector
  rows, built-in non-overridden `default`) have `NonDeletable: true` and
  consume `-`/`Delete`.
- **Roles-first template creation vs edit flow** (shared
  `launchTemplateEditor` in `core/commands/orchestrator_template_editor.go`):
  - **Creating** (`+` / `+ New template`): asks `Template ID:` first
    (`checkNewTemplateID` trims input, requires
    `config.ValidateOrchestratorTemplateID`, and rejects IDs already in
    `oCfg.Templates` user map — invalid input flashes and re-prompts). It
    then opens the roles list `Template roles (<id>):` **before topology**
    with a `Continue` action row. `Continue` opens `Template topology:`
    (`hub`/`fanout`/`pipeline`) and then the draft hub `New template <id>:`.
    Esc on `Template ID:`, the create-step roles list (where `back` is
    `finish(false)`), `Template topology:`, or the draft hub (`Cancel`/Esc)
    discards the draft without writing. Esc inside role sub-flows (adding a
    role from the dropdown or editing an open role's fields) returns to
    `Template roles (<id>):` instead of discarding the whole draft.
  - **Editing** (`Edit template`): opens the draft hub `Edit template <id>:`
    directly (ID already fixed); hub `Roles` row opens the roles list with a
    `Done` action row that returns to the hub.
  - **Draft hub rows** (all `NonDeletable: true`):
    - `Topology` (`Template topology:` picker: `hub`, `fanout`, `pipeline`)
    - `Request role (entry_role)` (`Template request role (<id>):` picker:
      `auto (template default / orchestrator)` plus sorted draft role names
      and `orchestrator`; sets per-template `entry_role` overriding global
      `defaults.entry_role`, or clears it on `auto` so inheritance applies)
    - `Roles` (description `rolesHubSummary`: `N role(s): <sorted names>` or
      `0 roles — add from known roles on the Roles list`; opens
      `Template roles (<id>):`)
    - `Default template` (opens `Default template on save:` choice on save:
      `Keep current default` / `Set as default template` / `Clear default
      template`)
    - `Save template` (validates and persists once) and `Cancel` (discards
      all draft changes without writing).
- **Template roles list (`Template roles (<id>):`) with add/remove/edit**
  (`core/commands/orchestrator_template_role_list.go`):
  - Sorted draft roles appear first as `role:<name>` rows (`Label` = role
    name, `Description` = `formatRoleSummary(role)` + `" · "` +
    `promptSummary(role.Prompt)` — binding/thinking summary plus an
    80-char single-line prompt preview or `(none)`), with `Editable: true`
    and `NonDeletable` unset (deletable). `CompactDescription` is left empty
    so wide layouts never swap away the prompt summary. Two action rows
    follow: `+ Add role` (`__add__`) and `Continue`/`Done` (`:done`), both
    `NonDeletable: true`.
  - Hotkeys with an empty filter: **`+`** (or `+ Add role`) opens the
    known-role dropdown; **`-` or `Delete`** on a role row removes it from
    the draft **immediately** (no confirmation prompt, no config write),
    re-highlights the neighbor role, and clears `draft.EntryRole` when it
    pointed to the removed role (`removeDraftRole`, case-insensitive match);
    **`e`** (or Enter on the row) opens role detail.
  - **Role detail** (`Role <name>:` in
    `orchestrator_template_role_editor.go`) rows (all `NonDeletable`): `Model
    & provider`, `Thinking level` (`(inherit)` or `off`, `minimal`, `low`,
    `medium`, `high`, `xhigh`), `Instructions / prompt` (opens the role
    prompt preset picker below), `Allowed tools`, `Context window`, `Max
    tokens`, `Remove role` (confirmed — `Remove role <name> from draft?`
    default `no`, then updates draft and clears matching `entry_role`), and
    `Back to roles list` (or `Back to template draft` for direct callers).
    Editing a role detail field updates only `draft.Roles`.
  - **Known-role dropdown** (`Add role (<id>):`) proposes, in order:
    1. **Built-in known roles** `orchestrator`, `reviewer`, `executor` —
       each **omitted** if its canonical name is already in `draft.Roles`.
       `Label` is the role key (`orchestrator`, `reviewer`, `executor`) and
       `Description` previews the associated rendered role prompt
       (`promptSummary` of its preset text). Typing filters by role key,
       preset summary, and prompt body (`SearchLabel`).
    2. **Global roles** from `orchestrator.roles` (sorted) not already in
       `draft.Roles` (canonical match) — `Label` = role name, description
       `<binding> · <prompt summary>`.
    3. `Custom role name…` — prompts `Role name:`.
    All dropdown rows are `PreserveOrder: true` and `NonDeletable: true`.
  - **Role-add sub-flow from the dropdown** runs buffered steps `model`
    (`Role model (<name>):`) → `thinking` (`Role thinking level (<name>):`)
    → `prompt` (`Role prompt (<name>):` preset picker) and commits to
    `draft.Roles` only after the prompt step succeeds ("a role = a prompt"):
    - Built-in known role starts with `model: main` and its associated
      preset prompt prefilled.
    - Choosing a global role copies its model/provider/thinking/prompt/
      tools/token limits (filling `main` if model is blank and the matching
      preset prompt if its prompt is blank and its name maps to a default
      preset), then steps through the same pickers prefilled from those values.
    - `Custom role name…` validates raw input via `checkNewRoleName(value)`
      (`ValidateOrchestratorRoleName` before trimming — leading/trailing
      whitespace rejected; duplicate canonical names in `draft.Roles`
      rejected) and stores canonical lowercase, starting from `model: main`.
    - Cancel at **any** sub-step (model, thinking, or prompt, including
      custom prompt input) returns to `Template roles (<id>):` with **no
      partial role added** and writes nothing to config.
- **Role prompt presets** (`Instructions / prompt` on global and template
  role detail, and the prompt step of every role-add flow —
  `pickRolePromptPreset` in `core/commands/orchestrator_role_presets.go`):
  - Selector `Role prompt (<role>):` offers three presets **targeted at the
    actual role name** (`{{.Role}}` = role name in the template), in order:
    - **`orchestration`** (preset key `orchestrator`, template
      `prompts/orchestrate/preset_orchestrator.md`): coordinator ownership
      (intake/plan, delegate to `executor`/specialist, route to `reviewer`,
      bounded rework on `STATUS: ISSUES`, honest synthesis/`STATUS: BLOCKED`)
      reusing the built-in default orchestrator prompt (`BasePrompt` from
      `BuiltinOrchestratorTemplate().Roles["orchestrator"].Prompt`).
    - **`reviewer`** (preset key `reviewer`, template
      `prompts/orchestrate/preset_reviewer.md`): independent read-only
      review, reusing the built-in default reviewer prompt plus the
      `When reviewing:` checklist from the embedded `reviewer` mode
      (`prompts.LoadModeBody("reviewer")`) and mapping verdicts to
      `STATUS: PASS`/`APPROVE` vs `STATUS: ISSUES`/`CHANGES_REQUESTED`.
    - **`executor`** (preset key `executor`, template
      `prompts/orchestrate/preset_executor.md`): implementation specialist,
      reusing the built-in default executor prompt plus an adapted coding
      posture from the embedded `coding-posture` mode — pick a risk posture
      for non-trivial coding and report it in `Summary` rather than pausing
      interactively, plus the `Priority:` section of `coding-posture`
      (`prompts.LoadModeBody("coding-posture")`).
    - Note the label/key difference: in the prompt preset selector the
      first option's **label is `orchestration`** while its preset key is
      `orchestrator`; in the template known-role dropdown the role itself
      is named `orchestrator`.
  - After the presets come `Keep current prompt` (only when current prompt
    is non-empty), `Custom prompt…` (opens `Custom role prompt (<role>):`
    input starting from current prompt or the role's default preset), and
    `(no extra prompt)` (clears inline `role.prompt` to `""`).
  - Preset Markdown templates load from `<prompts.dir>/orchestrate/preset_<key>.md`
    when `prompts.dir` is configured and that file exists, otherwise from
    embedded defaults (`LoadOrchestratePrompt`). Reused mode sections come
    from **embedded** mode definitions (`LoadModeBody` uses an embedded-only
    registry) so presets stay deterministic.
  - Selecting a preset stores its rendered text as inline `role.prompt`
    (ordinary prompt text — precedence rules below still apply). On new
    roles with empty `allowed_tools`, choosing a preset (`presetKey != ""`)
    also applies `rolePresetSuggestedTools`: the built-in reviewer read-only
    `allowed_tools` for `reviewer`, and pool defaults (`nil`) for
    `orchestrator`/`executor`. Initial preset highlight: exact rendered
    match → that preset; otherwise non-empty current prompt → `Keep current
    prompt`; empty current prompt → `defaultPresetKeyForRole`
    (`orchestrator`/`coordinator`/`lead` → `orchestrator`, `reviewer`/`review`
    → `reviewer`, `executor`/`coder`/`developer` → `executor`), else
    `Custom prompt…`.
- **Atomic model & provider picker** (`Model & provider` row on both global
  and template role detail, `pickRoleModelCallback` +
  `resolveCatalogRoleModel` in `core/commands/orchestrator_model_picker.go`):
  - Rows: `main (same as default — active session model)` (`Value` `main`)
    first, then configured catalog models (`models[].id`), then
    `— other model —` (`__other__`, which opens provider/model browsing or
    a model string prompt). All rows are `NonDeletable`.
  - Choosing the top `main` row sets `Model: main` with an empty `provider`
    override (`Provider: ""`, resolved from the session model at run start);
    choosing a catalog model resolves its provider from `models[].provider`
    (`providerIDForModel`). Every result is checked by `resolveCatalogRoleModel`
    against `models:`: an
    unknown non-`main` model ID flashes `Model "..." is not configured. Add
    it under /config → Models first; role was not changed.` and leaves the
    role's previous binding untouched. Role editors never add models to
    `models:` and never write a free-text provider that drifts from the model.
- **Global roles list and detail** (`/config → Orchestrator → Roles`,
  `openOrchestratorRoles` in `core/commands/config_orchestrator.go`):
  - Page `Orchestrator roles:` lists `orchestrator.roles` sorted by name
    (descriptions `<binding> · <thinking>` plus `(<N> tools)` when
    `allowed_tools` non-empty), all `Editable: true` and deletable, followed
    by `— add role —` (`NonDeletable: true`, description `configure a new
    orchestrator role (prompt presets or custom)`).
  - With an empty search filter: `+` (or `— add role —`) starts the global
    role-add wizard: `Role name:` → `model` (`main` offered first) →
    `thinking` → `Role prompt (<name>):` preset picker. Raw role name input
    is checked by `config.ValidateOrchestratorRoleName(value)` before
    trimming/canonicalization (leading/trailing whitespace rejected,
    duplicate canonical names rejected) and stored lowercase. Only after
    the prompt step completes is the role added to `orchestrator.roles` and
    `saveOrchestratorSection` called (one home-config write). Cancel at any
    step (including prompt) writes nothing.
  - `-` or `Delete` on a role row asks `Remove role <name>?` (default `no`),
    saves on confirm, and reopens `Orchestrator roles:` without altering
    `m.history` (so a later `Esc` still returns to `Orchestrator settings:`).
  - `e` (on `Editable` rows) or Enter opens `Edit role <name>:` detail:
    `Model & provider`, `Thinking level`, `Instructions / prompt` (preset
    picker), `Allowed tools`, and `Remove role` (confirm default `no`) —
    there is **no** separate free-text `Provider` row and no token-limit
    rows on global roles. Edits save `orchestrator` to home config
    immediately and return to role detail.
- Validation on save (`ValidateOrchestratorTemplatesForUse` → per-template
  `ValidateOrchestratorTemplate` plus draft catalog-model checks in
  `buildTemplateDraftCandidate`) is strict and atomic:
  - Template ID must pass `ValidateOrchestratorTemplateID` (free-form rules
    above). Role names must pass `ValidateOrchestratorRoleName` (non-empty,
    trimmed, no whitespace/control characters, no `:`, `/`, `\`) and have
    no duplicate case variants (stored canonical lowercase).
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
  - Cancel at any step writes nothing. Failed validation or failed
    persistence leaves the live template and files unchanged.
- Writes go to **home config** (`$GOA_HOME/.goa/config.yaml` when `GOA_HOME` is set,
  else `~/.goa/config.yaml`) and update the running session's `ctx.Config` in
  place only after the write succeeds (then reload from cascade). When a project (`.goa/config.yaml`) or local (`.goa/config.local.yaml`)
  layer still overrides a template ID or `default_template` after reload, the UI
  warns and continues showing the effective merged value. All template draft
  pages mutate only the in-memory `templateDraft` — child pages are rendered
  directly inside selector/input callbacks (never via `m.open` mid-flow) so
  overlays never stack; Esc inside draft child pages navigates draft pages
  rather than closing stacked overlays.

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
the live session's config in memory. Hand-edited YAML files do **not** generally
require a restart for `orchestrator.*` settings:

- **ConfigWatcher** (interactive TUI only): watches writable cascade layer
  paths (`WritableConfigPaths()` — home + project + local YAML files, or home
  plus the explicit `--config` file), with `WatcherDebounce = 100ms` and a 2s
  directory rescan (`WatcherDirRescan`) that also catches a newly created
  `.goa` directory. Clean loads (including in-memory team heals without dropped
  layers) are applied on the command loop mid-turn via `applyReloadedConfig` →
  `applyLiveConfigSnapshot(..., keepSessionSelection: true)` — external file
  edits do **not** switch away your current session model selection.
  **Skipped loads**: if `LoadWithReport` errors, `rep == nil`, `FallbackErr != nil`,
  `UsedDefaults == true` (defaults fallback), or `len(rep.Dropped) > 0` (a broken
  layer file was dropped), the watcher publishes nothing and the running session
  keeps its last-good config.
- **`/config:reload`** forces an immediate strict reload (`loadStrictCascadeForReload`):
  refuses `err != nil`, `rep == nil`, `FallbackErr != nil`, `UsedDefaults == true`,
  or **any** `rep.Dropped` entry (stricter on `Dropped` than `goa config` CLI, which
  ignores dropped entries whose source file no longer exists on disk), keeps
  last-good config and session model selection on refusal. Success emits
  `Config reloaded from all cascade layers.`; failure flashes/reports
  `config reload failed: <cause>`. (`/reload` is different: it reloads skills and
  `AGENTS.md` context files, not the config cascade.)
- **`goa config set <key> <value>`** from any shell or `bash` tool writes the
  appropriate layer file offline (early-dispatched before crash logging or
  provider setup). A running TUI in that project picks the change up via
  `ConfigWatcher` (or `/config:reload`).

**New runs vs in-flight runs**: each new run resolves its `OrchestratorConfig`
(`oCfg`) from live config when the `Runtime` is created (`NewRuntime(oCfg, ...)`),
and `runtimeAgentFactory` snapshots that per-run `oCfg` (`oCfg.Roles` normalized
with `NormalizeOrchestratorRoles`) for the life of that run. Changing
`orchestrator.roles` or templates mid-run does **not** re-bind roles of an
in-flight `Runtime` — new runs use the new values. Values deliberately read from
live config at handle/agent creation still see updates inside an in-flight run:
handle display `Provider` (`resolveRoleProvider(rcfg, f.adapter.liveCfg())` at
`newHandle`) and pool per-model/provider hooks (`pool.GoaConfig()` kept current
via `SetGoaConfig` on reload for `ThinkingLevelForModel` / `ProviderForModel`),
though already-instantiated cached pooled role agents keep the model they were
built with. `orchestrator.retention` cleanup is an exception that always uses
boot settings — see the `retention` row below.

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
| `defaults.activity_timeout` | Higher layer wins when non-empty; run launcher falls back to `2m` when empty, unparseable, or `<= 0` (atomic `lastActivity` updated on runtime events, checked by one ticker; subscription removed via `Unsubscribe` on watcher exit). | unset (`2m` fallback) |
| `retention` | **Per-key merge by stated YAML keys** (`enabledSet` / `daysSet` recorded by `OrchestratorRetentionConfig.UnmarshalYAML` from `*bool`/`*int` — merged by `mergeOrchestratorRetention` when `mergeOrchestrator` runs): an explicit `enabled: false` in a higher layer overrides inherited `enabled: true` while keeping the inherited `days` when `days` is omitted; an explicit `days: 0` overrides inherited `days` (e.g. `7` or `30`) while keeping inherited `enabled` (and `days: 0` at cleanup time means **keep runs forever** because cleanup requires `Days > 0`). Programmatic struct literals with zero values and unset flags keep non-zero/default merge behavior. Validation (`Config.Validate`) requires `days >= 0` (`< 0` fails). Cleanup (`runOrchestratorRunCleanup` under `startOrchestratorCleanup`) runs once at startup and then on a `60m` ticker (`orchestratorCleanupInterval`) over `<project>/.goa/orchestrator` via `orchestrator.CleanupExpiredRuns`, deleting **finished** runs older than `days` only when `Enabled && Days > 0`; when `!Enabled || Days <= 0` it skips and keeps runs forever. **Important**: the cleanup goroutine reads static boot `s.cfg.Orchestrator.Retention` (`s.cfg` is never swapped on live config reload), so changing retention via YAML reload or `/config` applies to new loads in `ctx.Config` but the periodic run-cleanup loop keeps using **boot** retention settings until **restart Goa**. | `enabled: true, days: 7` |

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
(Unlike template IDs — which are case-sensitive, validated per template key,
and **may contain internal ASCII spaces** such as `"My orchestrator"` — role
names never contain spaces because they are tool `delegate` role keys and file
names under `orchestrate/roles/`.)

The `hub` topology drives the **coordinator role** (`entry_role` resolved via
`ResolveEntryRole` — `template.entry_role` → `defaults.entry_role` →
`"orchestrator"`, falling back to `"orchestrator"` if the configured name is not
in the resolved roles map). `fanout` and `pipeline` treat every role except
`coordinatorRole()` and `"orchestrator"` as a **managed** role (`managedRoles()`,
returned in sorted order).

Legacy `orchestrator.roles` allow omitting `provider`. Provider resolution chain
(`ResolveProviderPrecedence` / `resolveRoleProvider` and pool
`resolveStreamIdentifiers`):

```
role.provider (verbatim when non-empty)
  → ProviderForModel(role.model) (models[].id match first via GetModelByID,
    then models[].model wire-name match → that entry's provider ID; skipped
    for "" and "main")
  → live active provider (cfg.ActiveProvider / pool active provider ID)
```

Note: `Config.Validate()` `validateRoles` on `orchestrator.roles` checks role name,
non-empty `model` (or `"main"` / `models[].id`), `thinking_level`, and numeric
fields — it does **not** cross-check `orchestrator.roles.<r>.provider` membership
or provider/model match (unlike **template** roles checked by
`ValidateOrchestratorTemplate`). Pair `provider` and `model` coherently yourself
or omit `provider` to derive it from `model`. `role.provider` is passed verbatim
to pool `AgentConfig.ProviderID` and used verbatim in `resolveRoleProvider`.

Template roles must set `model` (a `models[].id` or `"main"`); non-`main`
template roles must also set `provider` (matching the model's provider), while
`model: main` roles may omit `provider`.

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

  Resolution order for an orchestrator role (`AgentConfig.ReasoningEffort` →
  pool `resolveTargetEffort`):

  ```
  role.thinking_level (non-empty wins verbatim)
    → ThinkingLevelForModel(streamModelID) on live pool.GoaConfig():
        models[].thinking_level looked up by models[].id (ID match in
        modelThinkingLevel; streamModelID is resolved models[].id when the
        model is in models[], else role model string)
        → thinking_levels.default
    → "" (when all above are empty: leaves reasoning effort unset so model /
      provider default effort applies — NO forced "medium")
  ```

  Valid canonical values in YAML are lowercase `off`, `minimal`, `low`,
  `medium`, `high`, `xhigh` (or `""` to unset on `roles.<r>.thinking_level`).
  Unlike sub-agent tool bindings (`agent`/`agent_swarm`/`delegate_to`),
  orchestrator role thinking resolution does **not** read
  `thinking_levels.coder` / `thinking_levels.planner` / `thinking_levels.companion`
  for a role named `coder`/`planner`/`companion` — set `roles.<role>.thinking_level`
  or the model's `models[].thinking_level` instead. The resolved level is used
  for the role's stream `reasoning` effort (`BuildStreamOptionsFor`) and shown
  as the handle's `Thinking` stat (`agent.ReasoningEffort()`).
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
- **Quota source, TTL and last-good caching**: per-provider status comes from the
  plugin's registered `"quota"` status renderer reading its cache (never fetching
  from JS on render). Local providers show `[∞]`; non-local providers without a
  quota fetcher show nothing; a cold cache shows `[…]`. `orchQuotaStatusCache`
  caches each `ok=true` quota string per provider ID for a short TTL (5s in
  production, `defaultOrchQuotaTTL`), so footer rebuilds driven by orchestration
  events do not enter goja (`RenderProviderStatus`) on every rebuild. Skipped or
  busy plugin renders (`ok=false`) are not cached and never extend the TTL: they
  return the last-good string for that provider and retry on the next lookup.
  Authoritative empty results (`ok=true`, `""` such as `no_api_key`) clear it.
  Explicit plugin segment refreshes (`pushPluginSegments`) bypass the TTL via
  `forProviderFresh` so plugin-driven refresh ticks always show fresh quota, and
  `reset` or replacing the plugin `UIBridge` invalidates cached entries. Setting
  `ttl <= 0` (zero value) disables TTL caching and keeps pure last-good behavior.
- When the run ends, orchestration rows clear explicitly and the footer returns
  to its normal idle lines.

**Per-event chrome and status throttling**: while a run is attached, the forwarder
does not rebuild the footer or input prompt on every token chunk. Stats,
lifecycle, and discrete interaction events refresh immediately; token stream
chunks (`EvAgentThinking`, `EvAgentMessage`, partial `EvAgentToolCall` deltas)
refresh chrome at most once per `liveStatsInterval` (200ms), using an injectable
clock (`App.orchChromeNow` in tests). `Editor.SetTitle` no-ops when the title is
unchanged. Status spinner labels come from the active-agent set on
`agentStreamRegistry` rather than per-chunk labels: the earliest-joined active
agent is chosen deterministically (preferring tool-calling agents so tool names
stay visible during interleaved thinking), `Show` runs only when the chosen text
changes (or the spinner was cleared), finishing an agent switches to the next
active agent or clears the spinner when none remain, and M1.3 run-finish cleanup
still clears spinner and title (`runFinished` / finished agents never re-show a
label). `tui.StatusMsg` additionally rate-limits its `log.Printf` lines to at most
one per second per instance (including `sessionEnded` rejections), while keeping
its `Show` equality guard (`s.text == text && s.spinning` fires no frame callback).

### Session transcript persistence during orchestration

Sub-agent work is written to the session JSONL through `orchSessionPersister`
(`internal/app/orch_session_persist.go`), a forwarder-local background worker
that decouples `commandLoop` from per-token `SessionStore.WriteEvent` channel
pushes. `commandLoop` only appends to a mutex-protected FIFO queue and signals a
cap-1 wake channel non-blockingly; only the worker goroutine calls
`WriteEvent`. `sessionWriter` in `core/sessionstore.go` is unchanged.

- **JSONL line format (schema unchanged)**: every persisted line is an
  `OutputEvent{Type: EventContent, Role: System, Text: "[<tag>] <body>"}` with
  `<tag>` = role (fallback AgentID). Tool calls (non-delta), tool results,
  lifecycle lines (`— run started: <objective> —`, `— agent started —`,
  `— agent finished (<status>) —`, `— run finished (<status>) —`), `[steer]`, and
  `[orchestrator asks]` bodies come from the unchanged `orchLogText`. Keeping
  `Role: System` means `EventsToHistory` skips them on resume (no main-agent
  context pollution) while session replay renders every sub-agent line.
- **Coherent thinking blocks instead of per-token fragments**: thinking deltas
  are buffered per agent and persisted as one or more aggregated
  `[<tag>] (thinking) <text>` blocks (leading whitespace prefix of each
  aggregated block trimmed, inner and trailing whitespace untouched — thinking
  is never silently dropped). Thinking is *non-critical*: if the unwritten
  queue exceeds the soft bound (`defaultOrchPersistSoftMaxQueue` = 1024 items)
  because the disk/writer is backed up, only non-critical thinking blocks are
  dropped above that bound (counted by `DroppedCount()`); the UI never blocks.
- **Content and final text guaranteed**: assistant content and lifecycle/tool
  events are *critical* and never dropped. `agent_finished` reconciles any
  unflushed content against the authoritative turn text (`ne.Text`, i.e.
  `AgentHandle.Message()`) using `owedFinishContent` so complete final assistant
  text is persisted exactly once without repeating already-flushed segments.
- **Flush boundaries**: open thinking/content buffers flush before non-stream
  lines for that agent (preserving chronological text-before-tool/steer order),
  on `EvSourceFinished` / run boundary, when a segment reaches 32 KiB
  (`defaultOrchPersistMaxSegment`), periodically every 2s
  (`defaultOrchPersistFlushInterval`) so a crash loses at most ~2s of open
  segment text, and on clean shutdown. `Stop()` (idempotent) flushes all open
  segments and drains the queue before joining the worker. The forwarder stops
  its persister on shutdown, and `SessionStore.SetBeforeCloseHook` registers
  `Stop` so `store.Close()`, `StartSession()`, `StartSessionWithID()`, and
  `SaveCurrent()` flush and join the persister *before* closing the session
  writer — the hook runs outside the store mutex while `sessionWriter` is still
  draining its channel.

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

`Esc` is a hard stop for running work (`App.handleEscape` in `internal/app/tui.go`)
— **it never stops or exits `goa`** (it never calls `TUI.Stop()`, so the TUI engine
and input loop stay alive). To quit `goa` cleanly from the TUI use `/quit`.

- **Cancels everything active**: pending main-input request, active slash
  command (`commandCancel`), the main agent turn (`agentMgr.CancelTurn`), goal
  auto-drive (`goalDriver.Stop()`), foreground orchestrator
  (`foregroundOrch.Cancel()`, cancelling both run context and any armed pipeline
  `stageCancel`), and the active `/orchestrate` runtime (`rt.Cancel()` via
  `cancelActiveOrchestrations`). Background `bg_exec` / `ssh_bash` processes and
  PTYs are cleaned up too, and cancelling `runCtx` kills running `bash` tool
  subprocess process groups so child processes (for example `sleep 30`) are
  terminated rather than orphaned.
- **In-flight delegations drain before run teardown**: on cancellation,
  `Runtime.Run` waits up to `cancelDrainGraceTimeout` (200 ms) in
  `drainPendingAfterCancel` before emitting `run_finished` and finalizing the
  bound goal (and before closing the event bus/durable sink). Cooperative
  specialists therefore record their cancelled turn-end `agent_stats`
  (including non-zero tokens accrued so far) and `agent_finished`
  `outcome: "cancelled"` before `run_finished`, while a specialist that ignores
  `ctx` still cannot hold `rt.Done()` or the TUI past the grace bound.
- **Works even with the completion popup open**: outside history-search mode,
  `Esc` on an open completion popup closes the popup **and** queues `OnEscape`,
  so `handleEscape` still runs. (`Esc` in history-search mode exits search only.)
  Under the Kitty keyboard protocol, `Esc` press (`ESC[27u`) triggers `Esc` once
  and the key-release event (`ESC[27;1:3u`) is ignored by `ignoreKeyRelease`.
- **Stops models across topologies and child agents**: `hub`, `fanout`, and
  `pipeline` all run on cancellable contexts derived from `runCtx` (including
  `runPipeline` on `runCtx`), child `AgentTool` foreground model runs inherit the
  tool execution context (`ExecuteContext`), foreground runs cancel mid-stage via
  `stageCancel`, and the hub loop waits for delegations via
  `WaitForDelegationsContext(ctx)` so a slow/hung specialist cannot keep the run
  stuck after cancellation.
- **Liveness-gated, once-per-stop feedback**: chat flashes
  `⏹ orchestration stop requested (Esc)` only when a foreground run is running or
  the active `/orchestrate` runtime is not yet `Done()`. The flash is emitted at
  most once per stop episode (`App.orchStopping`); `orchStopping` is cleared when
  run teardown completes (`finishOrchViewCleanup`) and reset on an idle `Esc`.
  Pressing `Esc` again once the run has finished (or while idle) is a normal idle
  `Esc`: it produces no new orchestration stop flash and leaves `goa` running.
- **`Esc` vs `Alt+E` steering contract**: `Esc` hard-stops work, drops queued
  orchestrator runtime steering (`rt.ClearSteering()`), restores only main-agent
  `SteeringQueue()` text into the input editor (never auto-sent; appended to a
  non-blank draft with a blank line), and **unconditionally clears**
  `SteeringChrome` (`steeringChrome.Clear()`, even when the main queue is empty).
  `Alt+E` ("edit steering", `handleEditSteering`) instead restores all pending
  steering — main queue plus `SteeringChrome.Messages()` merged in order and
  deduplicated by multiset count — into the editor without sending, and also
  unconditionally clears `SteeringChrome`.
- **Terminal feedback, clean cancelled UI, and cancelled (not crashed) outcomes**:
  cancelled turns emit `EventAgentFinished` with `outcome: "cancelled"`
  (`■ <role> cancelled`), per-agent snapshot status is `AgentCancelled`
  (`"cancelled"`), `EventRunFinished` carries `ok: false, cancelled: true` (mapped
  to run view status `"cancelled"`, plus a chat flash
  `■ orchestration <name> cancelled`), and cancelled runs do not record
  `DELEGATION FAILED` or resume the coordinator. When `run_finished` /
  `applySourceFinished` is applied, the orchestrator view is marked finished (not
  failed), `statusMsg` is cleared, open tool widgets are marked interrupted
  (`✗` / `ToolError` via `Tracker.FailAll()`), the `steer all` / `steer <role>`
  input title is reset (when no main-input request is pending), and late stream
  chunks after `agent_finished` or run finish cannot resurrect the status
  spinner or title. `drainOrchView` drains queued view events from `sub` after
  `src.Done()` closes so a terminal `run_finished` already queued on `sub` is
  applied before cleanup. Cancelled runs/stages are not marked completed in
  snapshot replay and remain resumable.
- **Clean exit and terminal/crash-log durability**: `TUI.Stop` and
  `ProcessTerminal.Stop` are idempotent (`sync.Once`), so repeated or concurrent
  stop calls emit the Kitty pop sequence `ESC[<u` and termios restore at most once
  and close `done` once; `ProcessTerminal` stops forwarding input before draining
  and restoring termios, and fd flag draining preserves the original `O_NONBLOCK`
  setting (`F_GETFL`/`F_SETFL`) so a runtime-polled pipe stdin stays non-blocking.
  If the main goroutine panics, `handleShutdown` runs a bounded emergency
  terminal restore (`handleMainPanic`, default 500 ms timeout) plus raw ANSI
  fallback escapes before exiting with code 1. `.goa/crash.log` is opened with
  `O_APPEND` (never truncating a prior instance's stack when a second `goa`
  starts in the same project) and rotated to `crash.log.1` only when its size
  strictly exceeds 16 MiB (`defaultCrashLogMaxBytes`).

Run events (`run_started`, `agent_started` (with the delegated `task`),
`agent_message`, `agent_thinking`, `agent_tool_call` (complete calls only —
streamed input deltas stay on the live bus), `agent_tool_result`,
`agent_stats`, `agent_finished`, `run_finished`) are appended to
`.goa/orchestrator/<run-id>/events.jsonl`, so every run is persisted and
resumable/replayable via `ReplaySnapshot`.

### Event store, fanout coalescing, and subscription lifecycle

- **Buffered durable store (`FileEventStore`)**: each open log is wrapped in a
  32 KiB `bufio.Writer` guarded by a shared per-path mutex (`sharedStore`,
  shared by handles for the same `events.jsonl` path via strong registry entries
  so GC can never reclaim unflushed `bufio` buffers or reset `Seq`; `Close()`
  releases the fd and read-only handles never open one, so closed/read-only
  stores never pin file descriptors). `Append` assigns
  monotonic `Seq` in the same critical section as the buffered write, so file
  line order always matches `Seq` order. `Flush()` (void, no `fsync`) writes
  buffered lines to the file descriptor; the durable sink calls `Flush()`
  after each drained batch, on its 100 ms ticker, and on shutdown. `Close()`
  flushes then closes the fd (idempotent; a later `Append` lazily reopens and
  continues `Seq`). `Replay()` flushes before reading, so fresh handles and
  `ReplaySnapshot` observe all appended lines without seeing partial lines.
  JSONL line schema and `ReplaySnapshot` text/state are unchanged.
- **Flush-before-close ordering**: `persistRunStarted` appends and flushes
  `run_started` before live fanout and before any agent runs. `Runtime.Stop()`
  is idempotent: it stops/drains the chunk coalescer, closes the durable sink
  (which drains `sink.ch` completely and calls store `Flush()` before joining
  its writer goroutine), and then closes the store if it implements
  `io.Closer`. Store `Close` therefore runs strictly after all queued sink
  batches are flushed — zero lost tail lines. On normal completion `Run`
  stops the coalescer, emits `run_finished`, then runs `closeBus` → `Stop` →
  `closeDone`; on early return/panic deferred LIFO runs `stopCoalescer` →
  `closeBus` → `Stop` → `closeDone`, so `Done()` still closes once last.
- **Stream chunk coalescing**: `RecordAgentThinking` and `RecordAgentMessage`
  route through the per-handle `streamCoalescer` (20 ms ticker window, 2 KiB
  per-handle size threshold, one background goroutine per `Runtime`). Chunks
  for one handle merge only into the last adjacent segment of identical
  `EventType` and `Role`, concatenating `Payload["text"]`. Every non-chunk
  event — through either `r.emit` (persisted + live) or `emitLive` (live-only
  tool deltas, live stats, steering-drained) — synchronously flushes pending
  chunks for its handle (`AgentID`, or all handles when `AgentID == ""`)
  through durable + live emission **before** the non-chunk event is emitted,
  so coalesced text never appears after a tool call/result, stats, or
  `agent_finished`, and M2.2 live-only non-chunk events are never persisted.
  Per-handle state is cleaned on `agent_finished` and on coalescer `stop()`;
  late chunks after `agent_finished` or after `stop()` pass through directly
  (never buffered, never dropped, never restarting the stopped goroutine).
  `runDelegateTurn` paths are untouched.
- **Subscription lifecycle (`Subscribe` / `Unsubscribe` / `closeBus`)**:
  `Subscribe()` returns a buffered `<-chan Event` (cap 64) registered under
  `subsMu`; after `closeBus` it returns an already-closed channel that is
  never added to `r.subs`. `Unsubscribe(ch <-chan Event)` removes `ch` from
  `r.subs` and closes it while holding `subsMu`; it is idempotent, nil-safe,
  and safe to call before or after `closeBus`. `fanout` holds `subsMu` across
  its non-blocking channel sends so removal+close can never race into
  `send on closed channel` (no lock is ever held across blocking work).
  `SubscriberCount()` returns `len(r.subs)` under `subsMu`. `closeBus` (called
  after the final `run_finished` fanout, still before `Done()` closes) closes
  `r.bus` and every remaining `sub` channel and leaves `r.subs` empty.
  Receivers must handle `ev, ok := <-sub` and stop reading on `!ok` (Go still
  delivers all buffered events before `!ok`); `drainOrchView` sets `sub = nil`
  on `!ok` when `Done()` is still open and waits for `src.Done()` without
  spinning. `SubscribeReplay()` is the lifecycle-primed variant used by
  `drainOrchView` on live runtimes (via optional `SubscribeReplay` interface):
  under `subsMu` it enqueues the active run's latest `run_started` (while no
  `run_finished` has been emitted) followed by one `agent_started` per currently
  active `AgentID` (in start-slot order, updated on repeat starts, removed on
  `agent_finished`, cleared on `run_finished`) into a fresh `cap 64+len(base)`
  channel BEFORE registering that channel in `r.subs`, then delivers subsequent
  `fanout` events normally. Because priming and registration happen in one
  `subsMu` critical section shared with `fanout`, a forwarder subscribing after
  `rt.Run` already emitted `run_started`/`agent_started` never misses tabs, rows,
  stream state or the `steer all` prompt and never receives duplicate baseline
  events or reordered live events. Sources without `SubscribeReplay` (test
  fakes) fall back to `src.Subscribe()`. `watchActivity` and other plain
  `Subscribe()` callers are unchanged (no replay on `Subscribe()`).
- **Activity watcher and `launch` cleanup**: `runContextWithActivityTimeout`
  subscribes once via `rt.Subscribe()` and starts `watchActivity(ctx, cancel,
  rt, events, activityTimeout, deadline)` with an atomic `lastActivity` int64
  timestamp, one single `time.Ticker` at `activityTimeout/4` clamped to
  `[1ms, 5s]`, one absolute `maxTimer` to `deadline` (no `time.AfterFunc`
  timer leak), and `case _, ok := <-events:` returning immediately on `!ok`.
  Defers run `rt.Unsubscribe(events)` before `cancel()` (LIFO), so observing
  `<-ctx.Done()` guarantees the subscription is already removed from `r.subs`
  and `events` is closed. `launch` / `runLaunched` therefore leave zero
  watcher subscriptions on normal completion, activity-timeout cancel,
  run finish, or external `cancel`.
- **`ActiveRuntime.Clear` notification**: `Clear(rt)` clears `a.rt` only when
  it is non-nil and equals `rt`, then signals `Notify()` (non-blocking token)
  **outside** `a.mu`, so listeners waking on `Notify()` may re-enter `Get()`
  immediately without deadlock; stale or repeated `Clear` calls do not emit
  spurious notifications. `runOrchestratorViewForwarder` reacts to this
  notification with `src == nil` and refreshes the input prompt immediately
  when a run detaches.

## Steering

Steering guides a running orchestration without restarting it. Both the
interactive input line and `/orchestrate:steer` share one canonical target
resolver (`ResolveSteerTarget`) and one typed runtime API (`commands.SteerRuntime`),
so target semantics and delivery guarantees are identical.

### Target selection and prompt title

- **Default target is `all` (broadcast)** — independent of any selected or
  previously active tab. The prompt label `steer all` matches the target.
- Press **`Ctrl+x`** to open the **steering-target picker**: a numbered menu
  (`all`, the coordinator AgentID such as `orchestrator-1` when the coordinator
  role is `orchestrator`, and live specialist AgentIDs such as `executor-2`).
  Pick by number or arrow keys + `Enter`; `Esc` cancels the picker.
- The underlying steering target (`SteerTarget()` / `ActiveAgentID()`) is `"all"`
  for broadcast or the selected **AgentID** (for example `orchestrator-1` or
  `executor-2`). The input editor's bordered title shows a human-readable label
  inside the border (`┨ steer all ┠` for broadcast, `┨ steer <role> ┠` for a
  selected agent's role).
- **Live-only prompt title (`updateOrchInputPrompt`)**: the `steer ...` title is
  shown only when no main-input prompt is pending (`pendingInput == nil`), the
  agent view is attached (`agentView != nil`), `agentView.Active()` and
  `!agentView.Finished()`, **and** `orchActive.Get()` is a non-nil runtime whose
  `Done()` channel is still open. Otherwise the title is cleared to `""`, which
  restores the plain horizontal top border (no `┨ ... ┠` divider). The title is
  refreshed on view attach, orchestration events, picker changes, and prompt
  cancel, and reset on run finish (`applySourceFinished` / `EvSourceFinished`),
  `drainOrchView` cleanup after `src.Done()` closes, and `ActiveRuntime`
  notifications when the holder has no runtime (`nil`).
- **`Editor.SetTitle` equality guard**: setting a title whose normalized form
  equals the current title is a no-op (no redundant redraw requested); an
  actual title change requests a render.

### Interactive input routing (live-run gate and verbatim text)

Non-slash input reaches `maybeSteerOrchestrator` via `routeSteering` (after
active slash-command, delegation, and workflow steering handlers). It is treated
as orchestration steering **only while the run is genuinely live and unfinished**:

- Live gate: `rt := orchActive.Get()` with `rt != nil` and `<-rt.Done()` **not**
  closed, **and** `agentView != nil && agentView.Active() && !agentView.Finished()`.
- Target passed to `SteerRuntime`: `"all"` when `ActiveAgentID()` is empty
  (target `all`), otherwise the picker-selected target ID (for example
  `orchestrator-1` or `executor-2`).
- Typed delivery, no `key=value` re-parsing: `maybeSteerOrchestrator` calls
  `commands.SteerRuntime(rt, OrchestrateInput{ID: target, Message: text})`
  **directly** — never `OrchestrateCommand.Run` and never `parseOrchestrateInput`
  / `splitKeyValuePairs`. Commas, `message=`, `id=`, `=` and interior spaces in
  interactive text therefore arrive **verbatim** and cannot hijack `id` or split
  `message`. Outer whitespace is trimmed (`strings.TrimSpace`) before both queue
  and bubble insertion so the pending bubble string exactly matches the trimmed
  user message appended on mid-turn consumption.
- **On `SteerRuntime` success**: `SteeringChrome.Add(text)` adds one pending
  `✎ ...` bubble (`(alt+e to edit)`) **after** the text has actually been queued
  on the runtime, and the input is consumed (`true`).
- **On `SteerRuntime` failure**: **no bubble is added**. The original typed text
  is restored into the input editor (`SetText`, never auto-sent), and an error
  flash `⚡ <error>` is shown in chat (for example `no active orchestration to
  steer`, `no orchestrator agent is live right now`, or
  `no live agent with id "<id>"`). Returns `true` because it was an explicit
  failed steer, not a main-agent prompt.
- **On a non-live run** (no runtime in `orchActive`, `rt.Done()` closed,
  `agentView` nil/inactive, or `agentView.Finished()`): calls
  `updateOrchInputPrompt()` to clear the stale steer title and returns `false`.
  Input then falls through to normal main-agent steering (if the main agent is
  busy) or a normal main-agent turn (`dispatchUserSubmit`). Once a run finishes —
  even while its tabs/view are still attached on screen — follow-up prompts such
  as `normal follow-up prompt, message=keep` are never swallowed, never turned
  into steering bubbles, and reach the main model with their commas intact.

### Target rules and explicit `/orchestrate:steer`

`ResolveSteerTarget(rt, id)` maps selectors to one of three routing paths, used
by both interactive input and `/orchestrate:steer` via `commands.SteerRuntime`
(which rejects a nil or finished runtime — `rt == nil` or `Done()` closed — with
error `no active orchestration to steer`):

- **Broadcast `all`** (`""`, `"all"`, case-insensitive) → `rt.SteerAll(text)`:
  writes `text` into every currently live handle's `Steering` queue (including
  the coordinator handle when live), signals the `steerWake` channel (wakes a
  delegation wait without cancelling in-flight specialists) and resumes a
  paused `ask_user` loop (`pendingUser`). It does not write `r.orchSteer`.
- **Coordinator / orchestrator targets** (`"orchestrator"`, `"orch"`, the
  configured coordinator `entry_role` name, or the AgentID of any live handle
  whose role is the coordinator entry role such as `"orchestrator-1"` — resolved
  by live handle ID + role, not by string prefix) → `rt.SteerOrchestrator(text)`:
  - Stored in **exactly one** canonical destination: the live coordinator
    handle's `h.Steering` when a coordinator handle is live, otherwise the
    active loop inbox `r.orchSteer` when the loop is active (never both — no
    duplicate delivery).
  - Always signals `steerWake` and resumes a paused `ask_user` loop, so picking
    `orchestrator-1` in the picker (or steering `id=orchestrator`) wakes an
    `ask_user` pause just like `all`.
  - Returns `false` without mutating any queue when neither destination is
    available, surfaced as error `no orchestrator agent is live right now`.
- **Specialist targets** (any other `id`) → `rt.SteerAgent(in.ID, text)`:
  matches a **live handle's AgentID** (e.g. `executor-2` — handle ID, not role
  name, unless an agent's ID equals that string). Buffers on that one live
  handle's `Steering` queue **without** signalling `steerWake` and **without**
  resuming a paused `ask_user` loop (`TestRuntime_SteerAgent_BuffersWithoutResume`
  semantics): steering one specialist cannot prematurely wake a coordinator
  question or other agents. If no live handle has that ID, returns error
  `no live agent with id "<id>"`.

**Explicit slash command** (prompts for missing fields when interactive):
`/orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>`. Both forms
below parse to the same `steer` subcommand and flow through `SteerRuntime`:

- `/orchestrate:steer:id=all,message=Consider edge cases`
- `/orchestrate:steer:id=orchestrator,message=staying on scope`

`doSteer` flashes the returned confirmation text (`Broadcast steering to all
agents: <msg>`, `Steered orchestrator.`, `Steered <id>.`) only on success and
returns the error without a confirmation flash on failure.

**Slash `message=` comma caveat vs verbatim interactive input**: the slash form
above goes through `splitKeyValuePairs` / `parseOrchestrateInput`. That parser
splits on `,` and starts a new key/value pair whenever the text after a comma
begins (after optional whitespace/leading `/`) with a known orchestrate key plus
`=` — such as `id=`, `message=`, `objective=`, `template=`, `topology=`, `name=`,
`goal=`, or `confirm=` (case-insensitive). Later `message=` or `id=` pairs
overwrite earlier ones in `applyPairs`. Consequently, in a slash command:

- Ordinary commas **not** followed by a known `key=` stay part of `message`.
- A segment like `..., message=ignore docs` replaces `message` (only
  `ignore docs` is sent), and `..., id=executor-2` replaces the target `id`.

Avoid literal `id=` / `message=` tokens after commas in slash-form messages.
Interactive input-line steering has **no** such restriction: it calls
`SteerRuntime` with typed `OrchestrateInput` and bypasses the parser completely,
so any commas and `key=value` text are delivered verbatim.

### Mid-turn delivery and leftover requeue

Steering queued on a role handle (`h.Steering`) reaches the model exactly once,
delivered in two disjoint ways:

- **Mid-turn via `SteeringSource`** (coordinator and specialist roles alike):
  each handle's `Run` binds `SetSteeringSource` over its canonical `h.Steering`
  queue for the duration of that `agent.Run` call and resets it with
  `defer SetSteeringSource(nil)` — pooled agents reused across handles never
  drain a previous handle's queue or a post-run queue. Between provider stream
  rounds (after the round's assistant and tool messages are appended and
  before the next request), pending steering is appended as user messages at
  the history tail carrying `steering_drained` metadata. Delivery is strictly
  append-only: earlier request messages are never rewritten, and prompt-cache
  keys stay stable across the turn.
- **Turn-boundary prompt flush and specialist leftover requeue**: `RunTurn`
  drains `h.Steering` before `h.Run` starts and appends it as the `[Steering]`
  suffix of the prompt (disjoint in time from mid-turn polling). Steering that
  arrives too late for mid-turn polling — for example during a specialist's
  final stream window — stays on `h.Steering`; when `runDelegateTurn` completes
  without cancellation (including non-cancel errors/crashes), it requeues that
  leftover to the active coordinator loop inbox (`r.orchSteer`) and signals
  `steerWake`. The loop's next boundary moves it via
  `drainOrchestratorSteering` to the coordinator handle (emitting one
  `EventAgentSteered` per item) so the very next coordinator prompt delivers it
  once. On cancellation (`ctx` cancelled / Esc), leftover steering is NOT
  requeued into a cancelled run.

Note on pre-turn delivery: steering consumed from the prompt `[Steering]` suffix
at `RunTurn` start (or moved from `r.orchSteer` at a loop boundary) is delivered
in that turn's prompt and never produces a mid-turn `steering_drained` event. For
items queued interactively on a live handle, mid-turn `SteeringSource` is the
normal consumption path; cancelling the run (`Esc`) clears any unconsumed queue
via `rt.ClearSteering()`.

### Consumption events, pending bubble and persistence

Mid-turn consumption is signalled separately from enqueue: when steering is
appended to history, the agent emits a user `EventContent` with
`Metadata["steering_drained"] == "true"`. The adapter detects this before its
assistant-only content filter (never folding the text into assistant output)
and emits a **live-only** `agent_steering_drained` (`EvAgentSteeringDrained`)
event on the live bus/fanout only. It is never written to `events.jsonl`, never
returned by durable event replay, and ignored by `run_snapshot.go`
(`EventAgentSteered` remains the durable enqueue event). On the command loop,
`EvAgentSteeringDrained`:

- removes the **matching** entry from `SteeringChrome` via `RemoveMatching`
  (exact text match on the trimmed queued text; never removing an unrelated
  oldest bubble when several messages are queued), freeing the pending bubble
  band once its last entry is consumed;
- ends the agent's current streaming content segment and renders the steering
  text once as a user line (`[steer <role>] <text>`, falling back to AgentID or
  `[steer]` when role is empty) in the chat transcript — after pre-steering
  assistant output and before subsequent assistant chunks, which are never
  duplicated when `agent_finished` reconciles the full turn; and
- persists the line once to the session store (enqueued on the persister's
  guaranteed critical queue after flushing open segments for that agent — see
  `### Session transcript persistence during orchestration`) as a `System`
  content event (`[<role>] [steer] <text>`), which `EventsToHistory` skips on
  restore so steering lines never enter the main agent's model context while
  still replaying into the visible transcript.

### `Alt+E` and `Esc` steering contract

`Alt+E` and `Esc` have deliberately different steering semantics (see also
`## Stopping with Esc`). Both keep `goa` running:

- **`Alt+E` (edit steering — `handleEditSteering` → `restoreSteeringToInput(chat, true)`)**:
  - Collects pending texts from the **main** `SteeringQueue()` flush plus
    `SteeringChrome.Messages()` (all `✎` bubble texts, including orchestrator
    bubbles), merged in FIFO order and multiset-deduplicated so items present
    in both are restored once.
  - Appends them to the editor (`SetText`, joined with `\n\n`, appended after
    any non-blank existing editor draft with a blank line). **Never auto-sends**
    — the user can edit and resubmit. An empty restore leaves an existing draft
    untouched.
  - **Always calls `steeringChrome.Clear()`** (even when the main steering
    queue is empty), so all pending bubbles disappear from the chrome band.
  - Does **not** cancel the orchestration run and does **not** flush runtime
    handle `h.Steering` queues: text already queued on a running handle remains
    deliverable on its next boundary unless later cancelled. The `steer ...`
    prompt title stays because the run is still live.
- **`Esc` (hard stop — `handleEscape`)**:
  - Cancels the active orchestration (`rt.Cancel()` via
    `cancelActiveOrchestrations()`) and calls `rt.ClearSteering()`, which flushes
    every live pool handle's `Steering` queue, clears the `r.orchSteer` loop
    inbox and drains any `steerWake` token. Queued orchestrator steering is
    **dropped** — never delivered after cancel.
  - Calls `restoreSteeringToInput(chat, false)` (`altE == false`): restores only
    **main-agent** `SteeringQueue()` texts into the input editor (appended to a
    non-blank draft with `\n\n`, never auto-sent; orchestrator-only bubble texts
    are **not** restored into the post-run editor) and **unconditionally clears**
    `SteeringChrome` (`steeringChrome.Clear()`).
  - Never calls `TUI.Stop()` — `goa` stays alive, the editor remains focused and
    usable, and run teardown marks cancelled turns `outcome: "cancelled"`, emits
    `run_finished` (`cancelled: true`) and runs `finishOrchViewCleanup`, which
    clears the status spinner, the `steer ...` title/divider, and `orchStopping`.
    The chat flashes `⏹ orchestration stop requested (Esc)` at most once per stop
    episode while the run was still live; a second `Esc` after teardown is idle.
  - Under Kitty keyboard protocol, `Esc` press (`ESC[27u`) triggers this once
    and key-release (`ESC[27;1:3u`) is ignored.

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
  existing goal so its history is preserved and passing
  `BindGoalOptions{ResumeGoal: true}`; a run that had no goal resumes goal-less.
- **Headless resume** (`goa --orchestrate <run-id>`, when `goalManager != nil`)
  calls `BindGoalToRuntime` with `snap.GoalID` and `ResumeGoal: true`: it adopts
  the existing goal when `snap.GoalID` is set, and creates a fresh
  orchestrator-managed goal when the run had none (a bind failure degrades to
  goal-less with a warning).

On explicit run resume (`ResumeGoal: true`), adoption calls
`mode.ResumeGoalByID(goalID, ..., GoalActorRuntime)` — which resumes **only** a
currently `paused` goal whose ID matches `goalID` (an already-active goal is an
idempotent no-op; a `blocked` goal, missing goal, or different current goal is
left untouched). Non-resume adoption (`ResumeGoal: false` or omitted) never
auto-unpauses: an adopted paused goal stays paused.

Token accrual and lifecycle transitions are ID-scoped (`RecordTokenUsageByID`,
`CancelGoalByID`, `MarkCompleteByID`, `PauseGoalByID`, `ResumeGoalByID`) and safe
when goal state changes underneath the run, including changes written by another
`goa` process sharing the same `.goa/goals/goal-events.jsonl`:

- **Accrual** (`RecordTokens` → `RecordTokenUsageByID`): tokens accrue only when
  the currently stored goal matches the binder's `goalID` and has status
  `active` and `delta > 0`. If the goal was externally paused, cleared, or
  replaced by another goal, accrual returns `(false, nil)` — skipped without
  error, never reported as over-budget, never billed to another goal, and never
  auto-unpausing the goal. On cancelled turns, cancel-first outcome selection
  (`recordTurnOutcome`) still attempts best-effort token accrual but ignores
  `overBudget` and accounting errors for outcome selection, so a paused or
  mismatched goal never turns a cancellation into `blocked` or `crashed`.
- **Lifecycle**: on run finish with no error (`run_finished` `ok=true`) the run
  calls `Complete`; on failure, abort, or cancellation it calls `Block`.
  Managed goals (`ManagedBy == "orchestrator"`) are **cleared** in both cases via
  `Delete` (`CancelGoalByID` on the bound `goalID`; `ErrNoGoal` and
  `ErrGoalIDMismatch` are benign no-ops), so an orchestrator-managed goal cancelled
  while externally paused is cleared without being resurrected, and an unrelated
  replacement goal (different `goalID`) is never deleted or cancelled. Non-managed
  goals are **completed** (`MarkCompleteByID`) on `Complete` and **paused only if
  still active** (`PauseGoalByID`) on `Block` — a non-managed goal that was already
  externally paused stays paused with its original pause reason intact. Every
  branch acts only on the bound `goalID` (never on whatever goal happens to be
  current) and is a safe no-op on nil receivers/modes or empty goal IDs.
- **External pause mid-run (for example another session's agent resume)**:
  when a second process/session replays goal events, `GoalMode.Replay` →
  `NormalizeAfterReplay` demotes a replayed active goal to `paused` with reason
  `"Paused after agent resume"` (`actor: "runtime"`) persisted to
  `goal-events.jsonl`. A first process whose orchestration is still running keeps
  running and steering against that paused goal: token accrual skips safely, turns
  never crash or budget-block on the paused goal, and `Esc` cancels cleanly
  (`outcome: "cancelled"`, `cancelled: true`) without quitting `goa`. During
  cancellation teardown, `Block` → managed-goal `Delete` (`CancelGoalByID`)
  clears the paused managed goal without resurrecting it (or is a benign no-op
  if already cleared) and leaves an unrelated active goal untouched.

## Caps & backpressure

`max_total_agents` bounds concurrent live agents across all models (embedded
default `8`; pool logic treats `0` as unlimited for that axis); `max_agents_per_model`
bounds per-model concurrency (each configured cap must be `>= 1`). Acquire blocks
(FIFO, context-cancellable) when a cap is saturated and proceeds as agents release.
Caps release on all exit paths (success, crash, context cancel).
