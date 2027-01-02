<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Configuration

## Config Cascade

Goa uses a **6-level cascade** for configuration. Each level may override values from the previous level:

```
# Priority (lowest → highest)
1. Embedded defaults (compiled into binary)
2. ~/.goa/config.yaml         (home/global)
3. .goa/config.yaml           (project-level)
4. .goa/config.local.yaml     (local overrides, gitignored)
5. GOA_* env vars             (environment overrides)
6. CLI flags                  (highest priority)
```

### Merge Rules

Layer files merge bottom-up via `Config.DeepMerge` (`config/config_merge.go` and
`config/config_merge_sections.go`) — section-specific rules apply on top of these
defaults:

- **Scalars**: Last-write-wins for plain struct scalars that are set, but many
  sections merge **non-empty / non-zero** strings, ints, and bools only (an empty
  `""` or `0` in a higher layer often inherits the lower layer instead of
  clearing it — e.g. `thinking_levels.*`, `multi_agent` models/providers,
  `tools.*` binding strings). Explicit `false`/`0` always overrides when the
  field is a pointer (`*bool`/`*int`/`*string`, merged when non-nil) or tracked
  per-set YAML key (`tools.enabled.*` via `ToolEnabledConfig.set`, and
  `orchestrator.retention.*` via `enabledSet`/`daysSet`).
- **Maps**: Deep-merged by key unless listed below. Whole-entry maps replace the
  **complete map value** per key in a higher YAML layer: `orchestrator.roles`
  (per role name), `orchestrator.templates` (per template ID), and
  `teams.definitions` (per team name — whole `TeamDefinition`, sibling fields
  inside that definition are not merged across layers). By contrast,
  `tools.<agent|agent_swarm|delegate_to>.roles` merges per role key **and**
  non-empty inner field (`mergeToolModelBinding`).
- **Slices**: Replaced by higher layers for most lists, **except** `providers`
  and `models` which merge **by `id`**: a higher-layer entry with an existing
  `id` replaces that whole element (not field-by-field), and new `id`s are
  appended (`mergeProviders`, `mergeModels`).
- **Section caveats**: `multi_agent.enabled` and `multi_agent.max_companion_cycles`
  are plain `bool`/`int` merged on `true`/non-zero only in YAML layers (`enabled: false`
  in a higher YAML file does not clear `enabled: true` from a lower YAML layer).
  `teams.active` adopts non-empty values on file merge (`teams.active: ""` in an
  upper file does not clear a lower `teams.active` — remove the local override
  with `/config:remove teams.active` or `/config:set teams.active ""` to remove
  the local YAML key).
- **Environment and CLI flags**: `GOA_*` scalar leaves and CLI flags apply after
  YAML layers (`walkStructForEnv` recurses into structs, never maps — map fields
  like `orchestrator.roles` and `orchestrator.templates` are not settable via
  `GOA_*` variables). A file edit that does not change the effective value may
  be shadowed by a higher YAML layer, a `GOA_*` variable, or a CLI flag; check
  effective values with `/config:get <key>` or `goa config get <key>`.

## Model self-service configuration

**Model self-service configuration (set config without source or UI)** — this
section is an executable runbook for models (and users) working in **any working
directory outside the Goa source repository**. All instructions here use only
capabilities built into the Goa binary or local files on disk: no Go source tree,
no `docs/` directory, no network, and no provider API keys are needed to inspect
or change configuration.

The five toolings covered by the recipes below are **orchestrator**
(`orchestrator.roles`), **delegate** (`delegate_to` / `tools.delegate_to`),
**agent** (`agent` / `tools.agent`), **agent swarm** (`agent_swarm` /
`tools.agent_swarm`), and **teams** (`teams`). For each one you can set `provider`,
`model`, and `thinking_level` together or one field at a time.

Direct vs deferred tools and default switches:

- `goa`, `agent`, `agent_swarm`, and `delegate_to` are **direct (non-deferred)**
  tools when enabled and registered — they appear in the model's tool list
  directly, never behind the `tool` proxy.
- All four are **OFF by default** in embedded `default.yaml`
  (`tools.enabled.goa: false`, `tools.enabled.agent: false`,
  `tools.enabled.agent_swarm: false`, `tools.enabled.delegate_to: false`).
  `request_review` is also OFF by default (`tools.enabled.request_review: false`)
  and is a **deferred** tool (behind the `tool` proxy when at least two deferred
  tools are declared — see [Tool enable defaults](#tool-enable-defaults-toolsenabled)).

### Three ways to set config (pick the first available in your tools)

1. **`goa` tool (`/config:set`, `/config:get`) — direct tool, when enabled.**
   The `goa` tool is enabled only when `tools.enabled.goa` is on (default `false`;
   see bootstrap below). It is a direct tool (not inside the `tool` proxy). Pass
   one JSON argument `command_string`:
   - Read a key: `{"command_string": "/config:get tools.agent.model"}`
   - Set a key: `{"command_string": "/config:set tools.agent.model fast-model"}`
   - List settable key patterns: `{"command_string": "/config:schema"}`
   - Reload from cascade files: `{"command_string": "/config:reload"}`

   The `goa` tool runs **non-interactively**. Bare `/config` is refused with
   `bare /config opens an interactive menu; use /config:get <key>, /config:set <key> <value>, or /config:schema`.
   Interactive selectors/prompts, `/config` menus, and session lifecycle commands
   are refused with tool errors. `/config:set`, `/config:get`, `/config:schema`,
   and `/config:reload` run through the strict host callbacks; other admitted
   non-interactive forms are restricted to the `goa` tool allowlist (see
   `goa://TOOLS` section `### goa`).

   Value syntax for `command_string` `/config:set`: write
   `/config:set <key> <value>` with **exactly one space** between `<key>` and
   `<value>` (colon after `set` also works, e.g. `/config:set:key:value`). The
   separator after the key is a space, tab, or colon — **`=` is not a separator**
   (`/config:set tools.agent.model=fast-model` is refused with
   `unknown config key: tools.agent.model=fast-model` — never use `=`).
   Everything after the single separator character is passed **verbatim** as
   the value (spaces inside strings and JSON objects are preserved; do **not**
   add shell quotes around values in `command_string` — write raw JSON such as
   `{"command_string": "/config:set tools.agent.model fast-model"}`). A
   `/config:set` failure (unknown key, invalid enum, failed `Config.Validate`,
   disk error, or rolled-back transaction) returns a **non-nil tool error**, never
   fake success. On success the `goa` tool returns `set <key> = <shown>` where
   `<shown>` is the live formatted value; `/config:get <key>` via `goa` returns
   just `<shown>` (bare formatted value, no `key =` prefix and no layer suffix).

2. **`goa config` CLI via `bash` — works EVEN WHEN `goa` tool is OFF (best default for models).**
   When you have `bash`, prefer `goa config` because it needs no bootstrap flag:
   - `goa config get <key>` — prints bare formatted value (`FormatConfigValue`)
   - `goa config get <key> --json` — prints JSON-encoded value (`-json` also works)
   - `goa config set <key> '<value>'` — single quotes protect JSON double quotes
   - `goa config schema` (or `goa config schema --json`) — lists settable patterns

   Use the `goa` binary on `PATH`. If the user launched Goa from a custom binary
   path and that binary is not on `PATH`, substitute that exact binary path for
   `goa` in the commands below (e.g. `/path/to/goa config get active_model`).
   `goa config` dispatches **offline and early** — it needs no provider API keys,
   makes no model/network calls, and does not create `<cwd>/.goa` or `crash.log`.
   It supports **only** `get`, `set`, and `schema` (no `add`, `remove`, `reload`,
   or `temp` subcommands). `set` uses the exact same validation, layer placement,
   and atomic rollback transaction as slash `/config:set`. Full reference:
   `goa://CLI` section `Configuration CLI (goa config)`.

   **Does a running session pick up CLI/YAML changes?**
   - **Interactive TUI session**: `ConfigWatcher` watches home
     `<H>/.goa/config.yaml`, project `<P>/.goa/config.yaml`, and local
     `<P>/.goa/config.local.yaml` (or home plus the explicit `--config` file when
     started with `--config`), with a 100 ms write debounce and a 2 s directory
     rescan for newly created `.goa` directories. A clean cascade reload is
     applied live on the command loop (even mid-turn) while keeping the user's
     session `/model` selection (`keepSessionSelection`). `tools.enabled.*`
     toggles apply live via `ApplyToolToggleLive`; `tools.agent` /
     `tools.agent_swarm` / `tools.delegate_to` bindings apply to new sub-agent
     calls immediately. Watcher reloads are skipped if a layer is dropped or
     defaults fallback is used (last-good config stays active).
   - **Headless / non-watching sessions**: file changes from `goa config` or
     `edit` are **not** watched. Run `/config:reload` (typed by the user, or via
     `{"command_string": "/config:reload"}` if the `goa` tool is already
     enabled) — strict reload refuses broken/dropped-layer loads and keeps
     last-good config — or restart the session. A session started after
     `goa config set` always reads the new files.

3. **Direct YAML edit with `read` + `edit` — when neither `goa` nor `bash` is available.**
   `read` and `edit` are always available. **NEVER overwrite a whole existing
   config file with `write`** — that destroys the user's `providers`, `models`,
   and API keys. Always `read` the target file first and `edit` only the relevant
   section (preserving surrounding YAML indentation). Use `write` to create a
   config file **only** when `read` shows the file does not exist.

   `read` expands a leading `~` to the user's home directory, so `~/.goa/config.yaml`
   works directly in `read`. Note `$HOME` is shell notation — pass the expanded
   absolute path (or `~/.goa/config.yaml`) to `read`, not a literal `$HOME` string.

   Exact file paths and roles (`<H>` = Goa home root, resolved from `--home` flag,
   else `GOA_HOME` env, else `os.UserHomeDir()`; `<project>` = project root, normally
   current working directory):

   | Layer (low → high) | File on disk | Default role |
   | --- | --- | --- |
   | embedded | compiled into binary (`config/configs/default.yaml`) | Base defaults; read via `goa config get` |
   | home | `<H>/.goa/config.yaml` — normally `~/.goa/config.yaml` (`$HOME/.goa/config.yaml`); under `GOA_HOME=/x` it is `/x/.goa/config.yaml` | User-wide `providers`, `models`, `orchestrator.roles`, `tools.agent*`, `multi_agent`, `thinking_levels`, `tui` |
   | project | `<project>/.goa/config.yaml` | Project-shared settings; default persist target for `tools.enabled.*`, `tools.image_generation.*`, and `execution.auto_heal_tool_calls` |
   | local | `<project>/.goa/config.local.yaml` (in the **project** dir, **not** home) | Machine-local overrides; default persist target for `teams.active` |
   | env | `GOA_*` environment variables | Override scalar YAML leaves (walks structs, not maps — `orchestrator.roles` cannot be set via `GOA_*`) |
   | flags | CLI flags (`--model`, `--provider`, etc.) | Highest priority |

   When Goa was started with `--config <path>`, load order is embedded → home →
   `<path>` → `GOA_*` → CLI flags (project and local files are **skipped**), and
   **all** `/config:set` / `goa config set` persistence is redirected to `<path>`.

   **Layer merge & shadowing caveats when editing YAML by hand:**
   - Cascade precedence: embedded → home → project → local → `GOA_*` → flags.
     Higher YAML layers override home. Many sections merge **non-empty** values
     only (`thinking_levels.*`, `multi_agent` strings, `tools.*` binding strings),
     so writing `model: ""` in a higher YAML file does **not** clear a lower
     layer's `model`. Whole-entry maps (`orchestrator.roles`,
     `teams.definitions`) replace the **complete entry** per key across YAML
     layers — include required fields like `model` in every YAML entry.
   - `teams.active` merges non-empty only across YAML files, so clearing a local
     `teams.active` override with `/config:remove teams.active` can still leave a
     lower-layer `teams.active` value visible (`; lower layer teams.active = ... remains`).
   - If editing `~/.goa/config.yaml` does not change what `/config:get` or
     `goa config get` reports, a **project** `<project>/.goa/config.yaml`, **local**
     `<project>/.goa/config.local.yaml`, or **`GOA_*` env var** is shadowing it.
     Read those higher-layer files or edit them too. Slash `/config:get <key>`
     typed in the TUI prints `<key> = <value> (layer: <layer>, file: <path>)`
     showing the exact winning layer and file; `goa config get <key>` (and
     `/config:get` inside the `goa` tool) shows the effective merged value.

### Bootstrap: enabling the `goa` tool

`tools.enabled.goa` defaults to `false`. From only `bash`, run the CLI command
below — it writes the **project** file `<project>/.goa/config.yaml` (the
`tools.enabled.*` default persist layer, unless `--config` redirects it):

```sh
goa config set tools.enabled.goa true
goa config get tools.enabled.goa
```

Or merge this YAML into `<project>/.goa/config.yaml` (or `~/.goa/config.yaml`)
with `edit`:

```yaml
tools:
  enabled:
    goa: true
```

In a running interactive TUI the watcher reload enables `goa` live via
`ApplyToolToggleLive` on subsequent model requests (the current in-flight LLM
request already has its tool schema list; the next model step sees `goa`). In a
non-watching session run `/config:reload` or restart Goa. `goa` is a direct tool
once enabled — never reached through the `tool` proxy.

### Example providers and models (fixture for recipes)

Every command and YAML block below uses these concrete example IDs so they can
be run and verified end-to-end. **Before using them for real model calls, replace
the provider/model IDs, `endpoint` URLs, and credentials with your own** — find
your configured IDs with `goa config get providers`, `goa config get models`
(both print compact JSON), `/config:get models`, or `read` on
`~/.goa/config.yaml`. Leave existing `api_key` values untouched when editing.

How the fields relate (verified against struct yaml tags):

- `providers[].id` is your local provider ID (here `local` and `alt`).
  `providers[].provider` is the **agentic provider profile** (`openai`,
  `lm-studio`, `anthropic`, … — must be a known agentic provider name or `""`),
  and `providers[].api` is the wire API (`openai-completions`,
  `anthropic-messages`, …, or `""`).
- `models[].id` is the local model ID referenced by `orchestrator.roles.*.model`,
  `teams` member `model`, `active_model`, and tool bindings. `models[].model` is
  the model name sent over the wire to the provider. `models[].provider` (Go
  field `ProviderID`, yaml tag **`provider`**) links to `providers[].id` — not to
  `providers[].provider`.
- `orchestrator.roles.*.model` must be a `models[].id` (or `"main"`); team member
  `model` must be a `models[].id`. Tool bindings `tools.*.model` may be a
  `models[].id` or a raw model name (use `models[].id` so `ProviderForModel` and
  model `thinking_level` lookup resolve cleanly).

Save this prerequisite block into your **home** config `~/.goa/config.yaml`
(merge with `edit` — do not overwrite existing `providers`/`models` entries; for
a brand-new empty home file you can create it) before running the examples
verbatim:

```yaml
active_provider: local
active_model: main-model
providers:
  - id: local
    endpoint: http://127.0.0.1:8080/v1/chat/completions
    provider: openai
    api: openai-completions
    api_key: ""
    timeout: 60s
  - id: alt
    endpoint: http://127.0.0.1:8081/v1/chat/completions
    provider: openai
    api: openai-completions
    api_key: ""
    timeout: 60s
models:
  - id: main-model
    provider: local
    model: main-model-api
    context_window: 32768
    max_tokens: 4096
  - id: fast-model
    provider: local
    model: fast-model-api
    thinking_level: low
    context_window: 32768
    max_tokens: 4096
  - id: review-model
    provider: local
    model: review-model-api
    thinking_level: high
    context_window: 32768
    max_tokens: 4096
  - id: alt-model
    provider: alt
    model: alt-model-api
    thinking_level: medium
    context_window: 32768
    max_tokens: 4096
orchestrator:
  roles:
    coder:
      model: main-model
      provider: local
      thinking_level: medium
    reviewer:
      model: review-model
      provider: local
      thinking_level: high
teams:
  definitions:
    qa-team:
      description: Example QA team
      members:
        lead:
          role: main
          model: main-model
          provider: local
          thinking_level: medium
        critic:
          role: reviewer
          model: review-model
          provider: local
          thinking_level: high
      review: agent
      delegation: agent
```

Thinking-level vocabulary for all `thinking_level` fields below:
`off`, `minimal`, `low`, `medium`, `high`, `xhigh` (lowercase in YAML/JSON
validation; `/config:set` setters trim and lowercase input). Empty `""` means
"unset / inherit".

### Recipe 1: Orchestration (`orchestrator.roles`)

Keys: `orchestrator.roles.<role>.{provider,model,thinking_level}` or the whole
role `orchestrator.roles.<role>` (JSON/YAML object; fields also include
`prompt`, `allowed_tools`, `context_window`, `max_tokens`).

- Role names: built-ins (`orchestrator`, `coder`, `reviewer`, `companion`) or any
  custom role name passing `ValidateOrchestratorRoleName` (non-empty, no leading
  or trailing whitespace, no internal whitespace/control characters, no `:`,
  `/`, or `\`; role names are case-insensitive at runtime and case-insensitive
  duplicates fail `Validate()`). **A brand-new role name must be created with a
  whole-object JSON set containing `model`** (or in YAML) — a leaf set like
  `orchestrator.roles.newrole.provider local` fails validation because `model`
  is required.
- `model` validation: required and must be `"main"` or an existing `models[].id`
  (when `models` is non-empty). `"main"` resolves to the session `active_model` at
  run start on a run-scoped config copy — it never rewrites `active_model`.
- Exact `provider` chain (`resolveRoleProvider` → `ResolveProviderPrecedence` on
  live config): `role.provider` (used verbatim when non-empty) →
  `ProviderForModel(role.model)` (`models[].provider` matched by `models[].id`,
  then `models[].model`) → live `active_provider`. Set `role.provider` to the
  `providers[].id` serving that model (or `""` to derive it from `model`).
- Exact `thinking_level` chain: `role.thinking_level` (non-empty) → model's
  `models[].thinking_level` (matched by `models[].id`) → `thinking_levels.default`.
  Orchestrator roles do **not** read `thinking_levels.<role>` (e.g.
  `thinking_levels.coder`); if all three are `""` the resolved level is `""`
  (model's own default effort is used — no forced `"medium"` on this path).
- Persistence & merge: `orchestrator.roles` YAML merges **whole role struct per
  role name** (`mergeOrchestratorRoles`), so a higher YAML file specifying only
  `thinking_level` for `coder` would replace the whole `coder` entry and lose
  `model` (invalid!). `/config:set orchestrator.roles.<role> ...` and
  `goa config set orchestrator.roles.<role> ...` write the **complete** role entry
  to the highest layer (`local`/`project`/`home`) already defining that path, else
  **home** `<H>/.goa/config.yaml`.
- Live effect: **new** orchestration runs read updated `orchestrator.roles` from
  the live config snapshot (via watcher or `/config:reload`). An **in-flight** run
  keeps its per-run `oCfg` snapshot for model/prompt/thinking (provider is resolved
  against live config when a role handle is created). `model: main` uses
  `active_model` at new-run start; explicit `/config:set active_model ...` switches
  session model immediately.

`goa` tool examples (`command_string` — copy the whole JSON object as tool args):

```json
{"command_string": "/config:set orchestrator.roles.coder {\"provider\":\"alt\",\"model\":\"alt-model\",\"thinking_level\":\"xhigh\"}"}
```

```json
{"command_string": "/config:set orchestrator.roles.coder.provider local"}
```

```json
{"command_string": "/config:set orchestrator.roles.coder.model fast-model"}
```

```json
{"command_string": "/config:set orchestrator.roles.coder.thinking_level high"}
```

```json
{"command_string": "/config:set orchestrator.roles.tester {\"provider\":\"local\",\"model\":\"main-model\",\"thinking_level\":\"medium\"}"}
```

`goa config` CLI via `bash` (each `set` followed by a verifying `get`):

```sh
goa config set orchestrator.roles.coder '{"provider":"alt","model":"alt-model","thinking_level":"xhigh"}'
goa config get orchestrator.roles.coder
goa config set orchestrator.roles.coder.provider local
goa config get orchestrator.roles.coder.provider
goa config set orchestrator.roles.coder.model fast-model
goa config get orchestrator.roles.coder.model
goa config set orchestrator.roles.coder.thinking_level high
goa config get orchestrator.roles.coder.thinking_level
goa config get orchestrator.roles.coder.thinking_level --json
goa config set orchestrator.roles.tester '{"provider":"local","model":"main-model","thinking_level":"medium"}'
goa config get orchestrator.roles.tester
```

YAML (merge into home `~/.goa/config.yaml` — complete role entries, whole-entry
replacement across layers):

```yaml
orchestrator:
  roles:
    coder:
      provider: local
      model: fast-model
      thinking_level: high
    reviewer:
      provider: local
      model: review-model
      thinking_level: xhigh
```

### Recipe 2: Delegate (`delegate_to`)

Config keys: `tools.delegate_to.{provider,model,thinking_level}` (tool defaults)
and `tools.delegate_to.roles.<target>.{provider,model,thinking_level}` (per-role
overrides), plus enable switch `tools.enabled.delegate_to` (**default `false`**).
`delegate_to` is a **direct** tool when registered (no `Deferred()`).

**Exact availability rule** (`agentDrivenToolWantEnabled`,
`internal/app/agent_driven_reconcile.go`): a singleton `delegate_to` is in the
registry and enabled iff

`want = cfgOn || (sessionOn && !explicitOff)`

- `cfgOn` = `tools.enabled.delegate_to` from live config.
- `sessionOn` = session agent-driven mode enabled (e.g. a `review: agent` team
  turns session agent-driven on **in memory only** — never persisted over your
  saved config).
- `explicitOff` = explicit session override for `delegate_to`. An explicit user
  toggle of `delegate_to` (`explicitToggle`) records `explicitOff = !enabled`
  after updating the flag (so explicit ON clears `explicitOff` to `false` and
  explicit OFF sets it `true`). A fresh session agent-driven activation
  (`onAgentDrivenChanged(true)`) resets all `explicitOff` flags to empty.

| `cfgOn` | `sessionOn` | `explicitOff` | `want` (tool enabled) |
| --- | --- | --- | --- |
| false | false | false | false |
| false | false | true | false |
| false | true | false | true |
| false | true | true | false |
| true | false | false | true |
| true | false | true | true |
| true | true | false | true |
| true | true | true | true |

Team interaction (`delegation: off`): when the active team's `delegation` is
`off`, `delegate_to` calls to **every** target are denied at `Execute` (after the
target-name allow-list check, before pool lock or binding) with
`delegation is disabled by active team '<name>' (delegation: off)`, and
`delegate_to` instructions are omitted from the prompt availability helper even
if `want` is `true`. `delegation: off` does **not** block `request_review`,
`agent`, `agent_swarm`, or pool member registration, and switching back to
`delegation: agent` (or `/team off`) restores it.

Tool parameters (`goa://TOOLS` `### delegate_to`):

- `task` (string, **required**) — task text delegated to the target.
- `agent` (string, **canonical target parameter**) — target name. `role` is an
  optional alias (`agent` is preferred); if both are given and differ the call
  fails with `agent and role must match when both are provided`. Always pass
  `agent`.
- Valid `agent` values: built-ins `coder`, `companion`, `planner`, plus defined
  team member names (and accepted pool roles) — live schema `enum` is built from
  `AllowedAgentNames()` (`delegateRoleNamesFromConfig` includes
  `ToolBindingRoleNames("delegate_to")` and active team member names). There is
  **no** `model` tool parameter on `delegate_to` — bind models via config keys.

Binding precedence (`applyDelegateBinding` → `ResolveToolRoleBindingWithDefault`
→ `Config.ResolveToolBinding` with `subRole = <target>` and `Explicit` empty):

- `RoleDefault` supplied by caller: if `<target>` is a member name in the active
  team (`ActiveTeamFunc` or `teams.active`) — else in defined teams searched in
  sorted name order — `RoleDefault` is that member's
  `{provider, model, thinking_level}`. Otherwise `RoleDefault` is
  `MultiAgentRoleDefault(target)`: `coder` → `multi_agent.coder_provider` /
  `coder_model`, `companion` → `companion_provider` / `companion_model`,
  `planner` (or `plan`) → `planner_provider` / `planner_model` (`ThinkingLevel`
  always `""`).
- **Model**: `tools.delegate_to.roles.<target>.model` → `tools.delegate_to.model`
  → `RoleDefault.Model` (team member `model` or `multi_agent.*_model`) → live main
  model (`active_model` / active model `id`). At the winning value `"main"`
  resolves to the live main model.
- **Provider**: `tools.delegate_to.roles.<target>.provider` →
  `tools.delegate_to.provider` → `ProviderForModel(resolvedModel)` →
  `RoleDefault.Provider` (team member `provider` or `multi_agent.*_provider`) →
  live `active_provider`. Note `ProviderForModel(model)` sits **above**
  `RoleDefault.Provider` (so a model ID belonging to a configured `models[]`
  entry derives its provider before `multi_agent.*_provider`).
- **Thinking**: `tools.delegate_to.roles.<target>.thinking_level` →
  `tools.delegate_to.thinking_level` → `thinking_levels.<target>` for built-in
  role names only (`coder` → `thinking_levels.coder`, `companion` →
  `thinking_levels.companion`, `planner` → `thinking_levels.planner`; team member
  names like `critic` have no `thinking_levels` key) → `RoleDefault.ThinkingLevel`
  (team member `thinking_level` for member targets) → resolved model's
  `models[].thinking_level` (matched by `models[].id`) → `thinking_levels.default`
  → `"medium"`.

Allowed `roles` keys for `tools.delegate_to.roles` (validated):
`coder`, `companion`, `planner`, plus defined team member names from
`teams.definitions` (fixture `qa-team` defines member `critic`, so
`roles.critic` is valid). `tools.delegate_to.roles` YAML merges non-empty inner
fields per role key. Default persist layer is **home** `<H>/.goa/config.yaml`
(or highest layer already defining that path). Tool bindings apply live to new
`delegate_to` calls after watcher reload or `/config:set` (pool roles
reconfigured by live diff).

`goa` tool examples:

```json
{"command_string": "/config:set tools.enabled.delegate_to true"}
```

```json
{"command_string": "/config:set tools.delegate_to {\"provider\":\"local\",\"model\":\"fast-model\",\"thinking_level\":\"low\"}"}
```

```json
{"command_string": "/config:set tools.delegate_to.provider local"}
```

```json
{"command_string": "/config:set tools.delegate_to.model fast-model"}
```

```json
{"command_string": "/config:set tools.delegate_to.thinking_level low"}
```

```json
{"command_string": "/config:set tools.delegate_to.roles.critic {\"provider\":\"local\",\"model\":\"review-model\",\"thinking_level\":\"high\"}"}
```

```json
{"command_string": "/config:set tools.delegate_to.roles.coder.model fast-model"}
```

`goa config` CLI via `bash`:

```sh
goa config set tools.enabled.delegate_to true
goa config get tools.enabled.delegate_to
goa config set tools.delegate_to '{"provider":"local","model":"fast-model","thinking_level":"low"}'
goa config get tools.delegate_to
goa config set tools.delegate_to.provider local
goa config get tools.delegate_to.provider
goa config set tools.delegate_to.model fast-model
goa config get tools.delegate_to.model
goa config set tools.delegate_to.thinking_level low
goa config get tools.delegate_to.thinking_level
goa config get tools.delegate_to.thinking_level --json
goa config set tools.delegate_to.roles.critic '{"provider":"local","model":"review-model","thinking_level":"high"}'
goa config get tools.delegate_to.roles.critic
goa config set tools.delegate_to.roles.coder.model fast-model
goa config get tools.delegate_to.roles.coder.model
```

YAML (merge into home `~/.goa/config.yaml`):

```yaml
tools:
  enabled:
    delegate_to: true
  delegate_to:
    provider: local
    model: fast-model
    thinking_level: low
    roles:
      companion:
        provider: local
        model: review-model
        thinking_level: medium
      coder:
        provider: local
        model: fast-model
        thinking_level: low
      critic:
        provider: local
        model: review-model
        thinking_level: high
```

### Recipe 3: Agent (`agent`)

Config keys: `tools.agent.{provider,model,thinking_level}` +
`tools.agent.roles.<subagent_type>.{provider,model,thinking_level}` (allowed
`roles` keys: **`coder`, `explore`, `plan`** — `plan`, **not** `planner`), plus
`tools.enabled.agent` (**default `false`**). `agent` is a **direct** tool when
enabled. Full tool reference: `goa://TOOLS` `### agent`.

Tool parameters (`agent` schema — **no** `model` or `provider` tool parameter):

- `prompt` (string, **required**, non-blank) — task prompt for the sub-agent.
- `description` (string, **required**, non-blank) — short 3–5 word summary.
- `subagent_type` (string, enum **`coder` | `explore` | `plan`**, optional — empty
  defaults to `coder`). **`reviewer` is NOT a valid `subagent_type`** (schema enum
  rejects it; use `explore` for read-only exploration/review-style inspection).
- `resume` (string, optional) — existing sub-agent ID to resume; non-empty
  `resume` resumes that agent early (before pool spawn/binding). Schema still
  requires `prompt` and `description`, so include them on resume calls too.
- `run_in_background` (boolean, optional).

Mode restriction: in planner major mode, `agent` only allows
`subagent_type: "plan"`; any other type fails with `ToolError` type
`forbidden_subagent` (`planner mode may only spawn plan sub-agents, not ...`).

Binding precedence (`agentConfig` → `applyToolBinding` →
`ResolveToolRoleBinding(lcfg, lcfg.Tools.Agent, agentType)` →
`ResolveToolBinding` with `RoleDefault = MultiAgentRoleDefault(agentType)`):

- **Model**: `tools.agent.roles.<type>.model` → `tools.agent.model` →
  `multi_agent.<role>_model` (`coder_model`, `explore_model`, or `planner_model`
  for `plan`) → live main model (`active_model`). `"main"` at the winning value
  resolves to live main model.
- **Provider**: `tools.agent.roles.<type>.provider` → `tools.agent.provider` →
  `ProviderForModel(resolvedModel)` → `multi_agent.<role>_provider`
  (`coder_provider`, `explore_provider`, or `planner_provider` for `plan`) → live
  `active_provider`.
- **Thinking**: `tools.agent.roles.<type>.thinking_level` →
  `tools.agent.thinking_level` → `thinking_levels.<type>` (`coder` → `coder`,
  `explore` → `explore`, `plan` → `planner`; `explore` never inherits
  `companion`) → `RoleDefault.ThinkingLevel` (`""` from `MultiAgentRoleDefault`)
  → `models[resolvedModel].thinking_level` (by `models[].id`) →
  `thinking_levels.default` → `"medium"`.

YAML merge for `tools.agent`: top-level strings merge non-empty; `roles` merge
per key with non-empty inner fields (an empty `""` in higher YAML inherits lower).
`/config:set tools.agent.roles.<type> '<json>'` persists the **complete**
`{provider, model, thinking_level}` binding entry from candidate (preserving
sibling fields already set on that role). Default persist layer is **home**
`<H>/.goa/config.yaml` (except `tools.enabled.agent`, which persists to
**project** `<project>/.goa/config.yaml`). Applies live to new `agent` calls.

`goa` tool examples:

```json
{"command_string": "/config:set tools.enabled.agent true"}
```

```json
{"command_string": "/config:set tools.agent {\"provider\":\"local\",\"model\":\"fast-model\",\"thinking_level\":\"low\"}"}
```

```json
{"command_string": "/config:set tools.agent.provider local"}
```

```json
{"command_string": "/config:set tools.agent.model fast-model"}
```

```json
{"command_string": "/config:set tools.agent.thinking_level low"}
```

```json
{"command_string": "/config:set tools.agent.roles.explore {\"provider\":\"local\",\"model\":\"review-model\",\"thinking_level\":\"minimal\"}"}
```

```json
{"command_string": "/config:set tools.agent.roles.plan.thinking_level high"}
```

`goa config` CLI via `bash`:

```sh
goa config set tools.enabled.agent true
goa config get tools.enabled.agent
goa config set tools.agent '{"provider":"local","model":"fast-model","thinking_level":"low"}'
goa config get tools.agent
goa config set tools.agent.provider local
goa config get tools.agent.provider
goa config set tools.agent.model fast-model
goa config get tools.agent.model
goa config set tools.agent.thinking_level low
goa config get tools.agent.thinking_level
goa config get tools.agent.thinking_level --json
goa config set tools.agent.roles.explore '{"provider":"local","model":"review-model","thinking_level":"minimal"}'
goa config get tools.agent.roles.explore
goa config set tools.agent.roles.plan.thinking_level high
goa config get tools.agent.roles.plan.thinking_level
```

YAML (merge into home `~/.goa/config.yaml`; partial `roles.plan` leaf shows
single-field override):

```yaml
tools:
  enabled:
    agent: true
  agent:
    provider: local
    model: fast-model
    thinking_level: low
    roles:
      coder:
        provider: local
        model: fast-model
        thinking_level: low
      explore:
        provider: local
        model: review-model
        thinking_level: minimal
      plan:
        thinking_level: high
```

### Recipe 4: Agent swarm (`agent_swarm`)

Config keys: `tools.agent_swarm.{provider,model,thinking_level}` +
`tools.agent_swarm.roles.<subagent_type>.{provider,model,thinking_level}`
(allowed `roles` keys: **`coder`, `explore`, `plan`** — `plan`, **not** `planner`),
plus `tools.enabled.agent_swarm` (**default `false`**). `agent_swarm` is a
**direct** tool when enabled. Full tool reference: `goa://TOOLS` `### agent_swarm`.

Tool parameters (`agent_swarm` — **no** `model` or `provider` tool parameter):

- `task` (string, **required**, non-blank after trim) — overall swarm goal.
- `items` (string array, **required**; blank/whitespace entries are dropped, must
  have 1–128 non-empty items after normalization — max `maxSwarmSubagents = 128`).
- `prompt_template` (string, **required at runtime** — although the JSON schema's
  `required` array lists only `["task", "items"]`, `parse()` rejects empty
  `prompt_template` with `missing_template`!). The template **must contain the
  literal placeholder `{{item}}`** (`missing_template` / `bad_template` error
  otherwise), and expanding `{{item}}` for each normalized item must produce
  **distinct prompts** (duplicate expanded prompts fail `duplicate_prompts`).
  Each item is substituted with `strings.ReplaceAll(template, "{{item}}", item)`.
- `subagent_type` (string, enum **`coder` | `explore` | `plan`**, optional — empty
  defaults to `coder`). Anything else returns `invalid_subagent_type` `ToolError`
  before pool creation; `"reviewer"` is **not** accepted.

Binding precedence (`withSwarmBinding` → `ResolveToolRoleBinding` with
`lcfg.Tools.AgentSwarm` and `subagentType` → `Config.ResolveToolBinding` —
identical chain to `agent` with `tools.agent_swarm` in place of `tools.agent`):

- **Model**: `tools.agent_swarm.roles.<type>.model` → `tools.agent_swarm.model` →
  `multi_agent.<role>_model` (`plan` → `planner_model`) → live main model (`"main"`
  keyword resolves to live main model).
- **Provider**: `tools.agent_swarm.roles.<type>.provider` →
  `tools.agent_swarm.provider` → `ProviderForModel(resolvedModel)` →
  `multi_agent.<role>_provider` (`plan` → `planner_provider`) → live `active_provider`.
- **Thinking**: `tools.agent_swarm.roles.<type>.thinking_level` →
  `tools.agent_swarm.thinking_level` → `thinking_levels.<type>` (`plan` →
  `thinking_levels.planner`; `explore` → `thinking_levels.explore`) →
  `models[resolvedModel].thinking_level` → `thinking_levels.default` → `"medium"`.

Persistence & live effect match `agent` (default home `<H>/.goa/config.yaml` for
`tools.agent_swarm.*`, project `<project>/.goa/config.yaml` for
`tools.enabled.agent_swarm`; non-empty YAML field merge; live for new swarm
calls after `/config:set`, watcher reload, or `/config:reload`).

`goa` tool examples:

```json
{"command_string": "/config:set tools.enabled.agent_swarm true"}
```

```json
{"command_string": "/config:set tools.agent_swarm {\"provider\":\"local\",\"model\":\"main-model\",\"thinking_level\":\"medium\"}"}
```

```json
{"command_string": "/config:set tools.agent_swarm.provider alt"}
```

```json
{"command_string": "/config:set tools.agent_swarm.model alt-model"}
```

```json
{"command_string": "/config:set tools.agent_swarm.thinking_level medium"}
```

```json
{"command_string": "/config:set tools.agent_swarm.roles.coder {\"provider\":\"local\",\"model\":\"fast-model\",\"thinking_level\":\"low\"}"}
```

```json
{"command_string": "/config:set tools.agent_swarm.roles.plan.thinking_level high"}
```

`goa config` CLI via `bash`:

```sh
goa config set tools.enabled.agent_swarm true
goa config get tools.enabled.agent_swarm
goa config set tools.agent_swarm '{"provider":"local","model":"main-model","thinking_level":"medium"}'
goa config get tools.agent_swarm
goa config set tools.agent_swarm.provider alt
goa config get tools.agent_swarm.provider
goa config set tools.agent_swarm.model alt-model
goa config get tools.agent_swarm.model
goa config set tools.agent_swarm.thinking_level medium
goa config get tools.agent_swarm.thinking_level
goa config get tools.agent_swarm.thinking_level --json
goa config set tools.agent_swarm.roles.coder '{"provider":"local","model":"fast-model","thinking_level":"low"}'
goa config get tools.agent_swarm.roles.coder
goa config set tools.agent_swarm.roles.plan.thinking_level high
goa config get tools.agent_swarm.roles.plan.thinking_level
```

YAML (merge into home `~/.goa/config.yaml`):

```yaml
tools:
  enabled:
    agent_swarm: true
  agent_swarm:
    provider: local
    model: main-model
    thinking_level: medium
    roles:
      coder:
        provider: local
        model: fast-model
        thinking_level: low
      explore:
        provider: local
        model: review-model
        thinking_level: low
      plan:
        thinking_level: high
```

### Recipe 5: Teams (`teams`)

Config keys: `teams.definitions.<team>` (a complete `TeamDefinition`), leaf
fields under `teams.definitions.<team>.*` (see patterns via `/config:schema`),
and `teams.active`. Deep-dive reference: `goa://TEAMS` and
[Team member bindings and thinking inheritance](#team-member-bindings-and-thinking-inheritance)
below.

Member shapes in `TeamDefinition` — **never mix them on the same team**
(`cannot mix 'members' with 'main'/'companion' shorthand` fails validation):

- Canonical `members` map: `members` maps each `<member-name>` to an object
  `{model, provider, mode, thinking_level, role}`. `<member-name>` must match
  `[a-z0-9][a-z0-9-]{0,63}`.
  `role` is `main`, `reviewer`, or `worker` (empty defaults to `worker`);
  **exactly one member must have `role: main`**. Member fields are **only**
  `model`, `provider`, `mode`, `thinking_level`, `role` — `TeamMember` has **no**
  `prompt` field (per-stage prompts belong to `workflow` stages; role prompts
  come from modes).
- Shorthand: `main` and/or `companion` sub-maps (fields `model`, `provider`,
  `thinking_level`) normalize via `ResolvedMembers` to member `main` (role
  `main`, `Role` forced to `main`) and member `companion` (role `reviewer`,
  `Role` forced to `reviewer`).
- Member validation: `model` must be a `models[].id` (when `models` is non-empty);
  non-empty `provider` must be a `providers[].id` (otherwise leave `provider`
  empty to derive it from the model); `thinking_level` must be empty or one of
  `off|minimal|low|medium|high|xhigh`.

Team policy fields and rules (all validated by `Config.Validate()`):

- `review`: `off` | `agent` | `framework` | `gated` (empty `""` means inherit —
  `EffectiveReview()` is `"agent"` when reviewers exist, else `""`).
  `review: off` **with reviewer members present fails `Validate()`**
  (`'off' with reviewer members present is a pointless configuration`) — loader
  heals `off`+reviewers to `agent` in memory (below). Conversely `agent` /
  `framework` / `gated` require at least one reviewer member. Worker-only teams
  (all members `role: worker` except one `main`) may use `off` or omit `review`.
  - `agent`: enables team quorum review through `request_review` (`TeamReviewFunc`
    override), session agent-driven on (in memory), companion review prompt
    instructions appended to system prompt.
  - `framework`: runs framework minor review after main turns via companion pool
    role (no model `request_review` needed); no `TeamReviewFunc` override.
  - `gated`: internal review gates on `review_gates.triggers` (required non-empty:
    any of `turn_end`, `goal_complete`, `goal_turn`, `file_commit`, `run_complete`)
    with `review_gates.quorum` `all` (default) or `any` (lowercase in YAML). Model
    `request_review` keeps default non-quorum behavior and internal gates run
    even when `tools.enabled.request_review` is `false`.
  - `off` (worker-only): disables review; members stay pool-registered.
- `delegation`: `agent` (default) or `off` (`delegation: off` denies all
  `delegate_to` targets as shown in Recipe 2).
- `defaults`: `turn_budget` (integer `>= 0`; `0` inherits
  `goals.default_turn_budget`; applied session-only for new goals) and
  `autonomy` (`yolo`, `confirm`, `review`, `solo`, or `""` = inherit — applied to
  session `ModeState` in memory, restored on switch/deactivate).
- **Persistence layers & merge:**
  - `teams.definitions.*` default persist layer is **home**
    `<H>/.goa/config.yaml`. Across YAML layers `teams.definitions` merges **whole
    definition per team name** (`mergeTeams` does
    `c.Teams.Definitions[name] = def`) — a higher-layer YAML block for team `T`
    **replaces** `T` completely, so always write a complete valid definition in
    YAML (including `description`, `main`/`companion` or `members`, and `review`
    settings you want). `/config:set teams.definitions.<name> '<json>'` likewise
    writes the complete candidate team definition.
  - `teams.active` default persist layer is **local**
    `<project>/.goa/config.local.yaml` (never home). Setting
    `/config:set teams.active <name>` or `goa config set teams.active <name>`
    validates that `<name>` exists in `teams.definitions` and saves to local YAML.
    `teams.active` merges non-empty across YAML files (`teams.active: ""` in an
    upper file inherits lower). Setting `teams.active` applies live in a watching
    session via `SyncRuntimeConfigDiff` (`Activate(new)` / `Deactivate()` when
    cleared if active team matched previous `teams.active`).
- **`teams.active` (persisted config) vs `/team` session activation:**
  `/config:set teams.active` / `goa config set teams.active` / local YAML
  `teams.active` change persisted configuration (applied to a running TUI via
  watcher; applied at startup). `/team:activate <name>` (`/team activate <name>`)
  activates in the session **and** persists `teams.active` to local config;
  `/team:run <name> <task>` activates the team **in memory only for that run**
  and leaves `teams.active` on disk unchanged (see `goa://TEAMS`). `/team off`
  deactivates and clears local `teams.active`.

**Loader heals and startup repair (what happens to slightly invalid team YAML):**
Before `Validate()` on load, team field heals fix common invalid fields **in
memory only** (never silently rewriting files) and record each heal in
`LoadReport.Healed` with a diagnostic warning: unknown `review` → `agent` if
reviewers else `off`; `agent`/`framework`/`gated` with 0 reviewers → `off`;
`off` with reviewers → `agent` (reviewers kept); unknown triggers dropped (a
`gated` team left with no triggers gets `["turn_end"]`); invalid `quorum` → `""`;
invalid `delegation` → `""`; negative `defaults.turn_budget` → `0`. Healed-only
loads do not set `UsedDefaults`/`FallbackErr`, so `goa config`, `ConfigWatcher`,
and `/config:reload` accept them while keeping the on-disk file unchanged.
Interactive TUI startup flashes `Config corrected in memory, file unchanged: ...`
and offers `Repair configuration files?` with option `"Yes — write corrected values (backup kept)"` (writes byte-exact `.bak-<timestamp>` backups before rewriting)
or `"No — leave the files; I'll fix them"` (leaves files untouched; asks again
next start). Last-resort `recoverInvalidTeamsOnly` drops **only** structurally
invalid team definitions (never models/providers/sibling teams) if
`ValidateTeamsSection` fails while non-team validation passes. Non-team
validation errors trigger defaults fallback, which strict `goa config set`,
`/config:set` persistence, `/config:reload`, and `ConfigWatcher` refuse. See
`goa://TEAMS` for full details.

`goa` tool examples:

```json
{"command_string": "/config:set teams.active qa-team"}
```

```json
{"command_string": "/config:set teams.definitions.qa-team {\"description\":\"QA review pair\",\"members\":{\"lead\":{\"role\":\"main\",\"model\":\"fast-model\",\"provider\":\"local\",\"thinking_level\":\"low\"},\"critic\":{\"role\":\"reviewer\",\"model\":\"review-model\",\"provider\":\"local\",\"thinking_level\":\"high\"}},\"review\":\"agent\",\"delegation\":\"agent\"}"}
```

```json
{"command_string": "/config:set teams.definitions.qa-team.description Pair review team"}
```

```json
{"command_string": "/config:set teams.definitions.qa-team.review framework"}
```

```json
{"command_string": "/config:set teams.definitions.qa-team.delegation off"}
```

```json
{"command_string": "/config:set teams.definitions.qa-team.members.critic.model review-model"}
```

`goa config` CLI via `bash` (notice `teams.active` read-back and local file):

```sh
goa config set teams.definitions.qa-team '{"description":"QA review pair","members":{"lead":{"role":"main","model":"fast-model","provider":"local","thinking_level":"low"},"critic":{"role":"reviewer","model":"review-model","provider":"local","thinking_level":"high"}},"review":"agent","delegation":"agent"}'
goa config get teams.definitions.qa-team.description
goa config set teams.active qa-team
goa config get teams.active
goa config get teams.active --json
goa config set teams.definitions.qa-team.members.critic.provider local
goa config get teams.definitions.qa-team.members.critic.provider
goa config set teams.definitions.qa-team.members.critic.model review-model
goa config get teams.definitions.qa-team.members.critic.model
goa config set teams.definitions.qa-team.members.critic.thinking_level high
goa config get teams.definitions.qa-team.members.critic.thinking_level
goa config set teams.definitions.qa-team.review framework
goa config get teams.definitions.qa-team.review
goa config set teams.definitions.qa-team.delegation off
goa config get teams.definitions.qa-team.delegation
```

YAML — canonical `members` shape (merge into home `~/.goa/config.yaml` or local
file; complete definition for `qa-team`, and note `review: gated` uses lowercase
`quorum: all`):

```yaml
teams:
  active: qa-team
  definitions:
    qa-team:
      description: Gated QA crew
      review: gated
      review_gates:
        triggers:
          - turn_end
          - goal_complete
        quorum: all
      delegation: agent
      members:
        lead:
          role: main
          model: main-model
          provider: local
          thinking_level: medium
        critic:
          role: reviewer
          model: review-model
          provider: alt
          thinking_level: high
        helper:
          role: worker
          model: fast-model
          provider: local
          thinking_level: low
      defaults:
        autonomy: confirm
        turn_budget: 30
```

YAML — `main`/`companion` shorthand on a separate team `pair-team`, plus
worker-only `review: off` example on `solo-worker-team` (proving `off` without
reviewers validates):

```yaml
teams:
  definitions:
    pair-team:
      description: Shorthand pair team
      main:
        model: fast-model
        provider: local
        thinking_level: low
      companion:
        model: review-model
        provider: local
        thinking_level: high
      review: agent
      delegation: agent
      defaults:
        turn_budget: 20
    solo-worker-team:
      description: Main plus workers only, no review
      members:
        lead:
          role: main
          model: main-model
          provider: local
          thinking_level: medium
        builder:
          role: worker
          model: fast-model
          provider: local
          thinking_level: low
      review: off
      delegation: agent
```

### Complete combined YAML example (all 5 toolings)

One home YAML block setting `provider` + `model` + `thinking_level` cleanly for
all five toolings at once (merge onto home `~/.goa/config.yaml` after the
prerequisite `providers`/`models` block above, or replace the IDs with your own
`providers[].id` and `models[].id`):

```yaml
tools:
  enabled:
    goa: true
    delegate_to: true
    agent: true
    agent_swarm: true
  delegate_to:
    provider: local
    model: fast-model
    thinking_level: low
    roles:
      coder:
        provider: local
        model: fast-model
        thinking_level: low
  agent:
    provider: local
    model: fast-model
    thinking_level: low
    roles:
      explore:
        provider: local
        model: review-model
        thinking_level: medium
  agent_swarm:
    provider: local
    model: main-model
    thinking_level: medium
    roles:
      coder:
        provider: local
        model: fast-model
        thinking_level: low
orchestrator:
  roles:
    coder:
      provider: local
      model: fast-model
      thinking_level: high
teams:
  active: qa-team
  definitions:
    qa-team:
      description: Combined recipe QA team
      review: agent
      delegation: agent
      members:
        lead:
          role: main
          model: main-model
          provider: local
          thinking_level: medium
        critic:
          role: reviewer
          model: review-model
          provider: local
          thinking_level: high
```

### Verification runbook (expected get outputs)

Run a matching `get` right after each `set` (in `bash` CLI examples above, each
`goa config set` is already paired with its `goa config get` on the next line).

Exact output formats (all verified in automated tests):

- `goa config get <key>` (`bash` CLI): stdout is exactly `FormatConfigValue(val)`
  plus a trailing newline `\n` — strings print **bare without quotes**
  (`fast-model\n`), booleans `true\n`/`false\n`, structs/maps/slices compact JSON
  (keys sorted by `encoding/json`). Stderr empty, exit code `0`.
- `goa config get <key> --json` (`bash` CLI): stdout is `json.Marshal(ToJSONCompatible(val))`
  plus `\n` — **strings are double-quoted** (`"high"\n`). Exit code `0`.
- `goa` tool `{"command_string": "/config:get <key>"}`: returns bare
  `FormatConfigValue(val)` via `GetConfigKeyFunc` — e.g. `fast-model` (no quotes,
  no `<key> = ` prefix, no `(layer: ...)` suffix). `goa` tool `/config:set` returns
  `set <key> = <expected>` on success.
- Slash `/config:get <key>` typed directly in the TUI (or slash router): outputs
  `<canonical-key> = <FormatConfigValue> (layer: <layer>, file: <file>)` (omits
  `, file: ...` when source file is empty). Bare `/config:get` (with no key)
  prints a summary (`N settable config key patterns...`), not all values — use
  `/config:schema` or `goa config schema` to list key patterns.
- Discovering models/providers: `goa config get models` and
  `goa config get providers` print JSON arrays of configured entries
  (`models[].id`, `models[].provider`, `models[].model` are present). Tested
  explicitly in `TestDocumentedConfigCLIExamplesRoundTripOutsideRepo`.

Pairing table below is machine-checked in document order against fixture-seeded
cascade: every fenced `command_string` in this section and every `goa config`
line in fenced `sh` blocks appears exactly once as a `command` cell. For a `set`
row, `expected` is `get <key>` output immediately after that `set` (and the
`<shown>` part of the `goa` tool's `set <key> = <shown>` response). For a `get`
row, `expected` is the exact trimmed stdout of that `get`.

| command | key | expected |
| --- | --- | --- |
| `/config:set orchestrator.roles.coder {"provider":"alt","model":"alt-model","thinking_level":"xhigh"}` | `orchestrator.roles.coder` | `{"model":"alt-model","provider":"alt","thinking_level":"xhigh"}` |
| `/config:set orchestrator.roles.coder.provider local` | `orchestrator.roles.coder.provider` | `local` |
| `/config:set orchestrator.roles.coder.model fast-model` | `orchestrator.roles.coder.model` | `fast-model` |
| `/config:set orchestrator.roles.coder.thinking_level high` | `orchestrator.roles.coder.thinking_level` | `high` |
| `/config:set orchestrator.roles.tester {"provider":"local","model":"main-model","thinking_level":"medium"}` | `orchestrator.roles.tester` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `/config:set tools.enabled.delegate_to true` | `tools.enabled.delegate_to` | `true` |
| `/config:set tools.delegate_to {"provider":"local","model":"fast-model","thinking_level":"low"}` | `tools.delegate_to` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `/config:set tools.delegate_to.provider local` | `tools.delegate_to.provider` | `local` |
| `/config:set tools.delegate_to.model fast-model` | `tools.delegate_to.model` | `fast-model` |
| `/config:set tools.delegate_to.thinking_level low` | `tools.delegate_to.thinking_level` | `low` |
| `/config:set tools.delegate_to.roles.critic {"provider":"local","model":"review-model","thinking_level":"high"}` | `tools.delegate_to.roles.critic` | `{"model":"review-model","provider":"local","thinking_level":"high"}` |
| `/config:set tools.delegate_to.roles.coder.model fast-model` | `tools.delegate_to.roles.coder.model` | `fast-model` |
| `/config:set tools.enabled.agent true` | `tools.enabled.agent` | `true` |
| `/config:set tools.agent {"provider":"local","model":"fast-model","thinking_level":"low"}` | `tools.agent` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `/config:set tools.agent.provider local` | `tools.agent.provider` | `local` |
| `/config:set tools.agent.model fast-model` | `tools.agent.model` | `fast-model` |
| `/config:set tools.agent.thinking_level low` | `tools.agent.thinking_level` | `low` |
| `/config:set tools.agent.roles.explore {"provider":"local","model":"review-model","thinking_level":"minimal"}` | `tools.agent.roles.explore` | `{"model":"review-model","provider":"local","thinking_level":"minimal"}` |
| `/config:set tools.agent.roles.plan.thinking_level high` | `tools.agent.roles.plan.thinking_level` | `high` |
| `/config:set tools.enabled.agent_swarm true` | `tools.enabled.agent_swarm` | `true` |
| `/config:set tools.agent_swarm {"provider":"local","model":"main-model","thinking_level":"medium"}` | `tools.agent_swarm` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `/config:set tools.agent_swarm.provider alt` | `tools.agent_swarm.provider` | `alt` |
| `/config:set tools.agent_swarm.model alt-model` | `tools.agent_swarm.model` | `alt-model` |
| `/config:set tools.agent_swarm.thinking_level medium` | `tools.agent_swarm.thinking_level` | `medium` |
| `/config:set tools.agent_swarm.roles.coder {"provider":"local","model":"fast-model","thinking_level":"low"}` | `tools.agent_swarm.roles.coder` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `/config:set tools.agent_swarm.roles.plan.thinking_level high` | `tools.agent_swarm.roles.plan.thinking_level` | `high` |
| `/config:set teams.active qa-team` | `teams.active` | `qa-team` |
| `/config:set teams.definitions.qa-team {"description":"QA review pair","members":{"lead":{"role":"main","model":"fast-model","provider":"local","thinking_level":"low"},"critic":{"role":"reviewer","model":"review-model","provider":"local","thinking_level":"high"}},"review":"agent","delegation":"agent"}` | `teams.definitions.qa-team` | `{"delegation":"agent","description":"QA review pair","members":{"critic":{"model":"review-model","provider":"local","role":"reviewer","thinking_level":"high"},"lead":{"model":"fast-model","provider":"local","role":"main","thinking_level":"low"}},"review":"agent"}` |
| `/config:set teams.definitions.qa-team.description Pair review team` | `teams.definitions.qa-team.description` | `Pair review team` |
| `/config:set teams.definitions.qa-team.review framework` | `teams.definitions.qa-team.review` | `framework` |
| `/config:set teams.definitions.qa-team.delegation off` | `teams.definitions.qa-team.delegation` | `off` |
| `/config:set teams.definitions.qa-team.members.critic.model review-model` | `teams.definitions.qa-team.members.critic.model` | `review-model` |
| `goa config set tools.enabled.goa true` | `tools.enabled.goa` | `true` |
| `goa config get tools.enabled.goa` | `tools.enabled.goa` | `true` |
| `goa config set orchestrator.roles.coder '{"provider":"alt","model":"alt-model","thinking_level":"xhigh"}'` | `orchestrator.roles.coder` | `{"model":"alt-model","provider":"alt","thinking_level":"xhigh"}` |
| `goa config get orchestrator.roles.coder` | `orchestrator.roles.coder` | `{"model":"alt-model","provider":"alt","thinking_level":"xhigh"}` |
| `goa config set orchestrator.roles.coder.provider local` | `orchestrator.roles.coder.provider` | `local` |
| `goa config get orchestrator.roles.coder.provider` | `orchestrator.roles.coder.provider` | `local` |
| `goa config set orchestrator.roles.coder.model fast-model` | `orchestrator.roles.coder.model` | `fast-model` |
| `goa config get orchestrator.roles.coder.model` | `orchestrator.roles.coder.model` | `fast-model` |
| `goa config set orchestrator.roles.coder.thinking_level high` | `orchestrator.roles.coder.thinking_level` | `high` |
| `goa config get orchestrator.roles.coder.thinking_level` | `orchestrator.roles.coder.thinking_level` | `high` |
| `goa config get orchestrator.roles.coder.thinking_level --json` | `orchestrator.roles.coder.thinking_level` | `"high"` |
| `goa config set orchestrator.roles.tester '{"provider":"local","model":"main-model","thinking_level":"medium"}'` | `orchestrator.roles.tester` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `goa config get orchestrator.roles.tester` | `orchestrator.roles.tester` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `goa config set tools.enabled.delegate_to true` | `tools.enabled.delegate_to` | `true` |
| `goa config get tools.enabled.delegate_to` | `tools.enabled.delegate_to` | `true` |
| `goa config set tools.delegate_to '{"provider":"local","model":"fast-model","thinking_level":"low"}'` | `tools.delegate_to` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config get tools.delegate_to` | `tools.delegate_to` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config set tools.delegate_to.provider local` | `tools.delegate_to.provider` | `local` |
| `goa config get tools.delegate_to.provider` | `tools.delegate_to.provider` | `local` |
| `goa config set tools.delegate_to.model fast-model` | `tools.delegate_to.model` | `fast-model` |
| `goa config get tools.delegate_to.model` | `tools.delegate_to.model` | `fast-model` |
| `goa config set tools.delegate_to.thinking_level low` | `tools.delegate_to.thinking_level` | `low` |
| `goa config get tools.delegate_to.thinking_level` | `tools.delegate_to.thinking_level` | `low` |
| `goa config get tools.delegate_to.thinking_level --json` | `tools.delegate_to.thinking_level` | `"low"` |
| `goa config set tools.delegate_to.roles.critic '{"provider":"local","model":"review-model","thinking_level":"high"}'` | `tools.delegate_to.roles.critic` | `{"model":"review-model","provider":"local","thinking_level":"high"}` |
| `goa config get tools.delegate_to.roles.critic` | `tools.delegate_to.roles.critic` | `{"model":"review-model","provider":"local","thinking_level":"high"}` |
| `goa config set tools.delegate_to.roles.coder.model fast-model` | `tools.delegate_to.roles.coder.model` | `fast-model` |
| `goa config get tools.delegate_to.roles.coder.model` | `tools.delegate_to.roles.coder.model` | `fast-model` |
| `goa config set tools.enabled.agent true` | `tools.enabled.agent` | `true` |
| `goa config get tools.enabled.agent` | `tools.enabled.agent` | `true` |
| `goa config set tools.agent '{"provider":"local","model":"fast-model","thinking_level":"low"}'` | `tools.agent` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config get tools.agent` | `tools.agent` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config set tools.agent.provider local` | `tools.agent.provider` | `local` |
| `goa config get tools.agent.provider` | `tools.agent.provider` | `local` |
| `goa config set tools.agent.model fast-model` | `tools.agent.model` | `fast-model` |
| `goa config get tools.agent.model` | `tools.agent.model` | `fast-model` |
| `goa config set tools.agent.thinking_level low` | `tools.agent.thinking_level` | `low` |
| `goa config get tools.agent.thinking_level` | `tools.agent.thinking_level` | `low` |
| `goa config get tools.agent.thinking_level --json` | `tools.agent.thinking_level` | `"low"` |
| `goa config set tools.agent.roles.explore '{"provider":"local","model":"review-model","thinking_level":"minimal"}'` | `tools.agent.roles.explore` | `{"model":"review-model","provider":"local","thinking_level":"minimal"}` |
| `goa config get tools.agent.roles.explore` | `tools.agent.roles.explore` | `{"model":"review-model","provider":"local","thinking_level":"minimal"}` |
| `goa config set tools.agent.roles.plan.thinking_level high` | `tools.agent.roles.plan.thinking_level` | `high` |
| `goa config get tools.agent.roles.plan.thinking_level` | `tools.agent.roles.plan.thinking_level` | `high` |
| `goa config set tools.enabled.agent_swarm true` | `tools.enabled.agent_swarm` | `true` |
| `goa config get tools.enabled.agent_swarm` | `tools.enabled.agent_swarm` | `true` |
| `goa config set tools.agent_swarm '{"provider":"local","model":"main-model","thinking_level":"medium"}'` | `tools.agent_swarm` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `goa config get tools.agent_swarm` | `tools.agent_swarm` | `{"model":"main-model","provider":"local","thinking_level":"medium"}` |
| `goa config set tools.agent_swarm.provider alt` | `tools.agent_swarm.provider` | `alt` |
| `goa config get tools.agent_swarm.provider` | `tools.agent_swarm.provider` | `alt` |
| `goa config set tools.agent_swarm.model alt-model` | `tools.agent_swarm.model` | `alt-model` |
| `goa config get tools.agent_swarm.model` | `tools.agent_swarm.model` | `alt-model` |
| `goa config set tools.agent_swarm.thinking_level medium` | `tools.agent_swarm.thinking_level` | `medium` |
| `goa config get tools.agent_swarm.thinking_level` | `tools.agent_swarm.thinking_level` | `medium` |
| `goa config get tools.agent_swarm.thinking_level --json` | `tools.agent_swarm.thinking_level` | `"medium"` |
| `goa config set tools.agent_swarm.roles.coder '{"provider":"local","model":"fast-model","thinking_level":"low"}'` | `tools.agent_swarm.roles.coder` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config get tools.agent_swarm.roles.coder` | `tools.agent_swarm.roles.coder` | `{"model":"fast-model","provider":"local","thinking_level":"low"}` |
| `goa config set tools.agent_swarm.roles.plan.thinking_level high` | `tools.agent_swarm.roles.plan.thinking_level` | `high` |
| `goa config get tools.agent_swarm.roles.plan.thinking_level` | `tools.agent_swarm.roles.plan.thinking_level` | `high` |
| `goa config set teams.definitions.qa-team '{"description":"QA review pair","members":{"lead":{"role":"main","model":"fast-model","provider":"local","thinking_level":"low"},"critic":{"role":"reviewer","model":"review-model","provider":"local","thinking_level":"high"}},"review":"agent","delegation":"agent"}'` | `teams.definitions.qa-team` | `{"delegation":"agent","description":"QA review pair","members":{"critic":{"model":"review-model","provider":"local","role":"reviewer","thinking_level":"high"},"lead":{"model":"fast-model","provider":"local","role":"main","thinking_level":"low"}},"review":"agent"}` |
| `goa config get teams.definitions.qa-team.description` | `teams.definitions.qa-team.description` | `QA review pair` |
| `goa config set teams.active qa-team` | `teams.active` | `qa-team` |
| `goa config get teams.active` | `teams.active` | `qa-team` |
| `goa config get teams.active --json` | `teams.active` | `"qa-team"` |
| `goa config set teams.definitions.qa-team.members.critic.provider local` | `teams.definitions.qa-team.members.critic.provider` | `local` |
| `goa config get teams.definitions.qa-team.members.critic.provider` | `teams.definitions.qa-team.members.critic.provider` | `local` |
| `goa config set teams.definitions.qa-team.members.critic.model review-model` | `teams.definitions.qa-team.members.critic.model` | `review-model` |
| `goa config get teams.definitions.qa-team.members.critic.model` | `teams.definitions.qa-team.members.critic.model` | `review-model` |
| `goa config set teams.definitions.qa-team.members.critic.thinking_level high` | `teams.definitions.qa-team.members.critic.thinking_level` | `high` |
| `goa config get teams.definitions.qa-team.members.critic.thinking_level` | `teams.definitions.qa-team.members.critic.thinking_level` | `high` |
| `goa config set teams.definitions.qa-team.review framework` | `teams.definitions.qa-team.review` | `framework` |
| `goa config get teams.definitions.qa-team.review` | `teams.definitions.qa-team.review` | `framework` |
| `goa config set teams.definitions.qa-team.delegation off` | `teams.definitions.qa-team.delegation` | `off` |
| `goa config get teams.definitions.qa-team.delegation` | `teams.definitions.qa-team.delegation` | `off` |

If `goa config get <key>` or `/config:get <key>` does not match `expected` after
your edit:

1. Check which layer won: run slash `/config:get <key>` in TUI (prints
   `layer: ... file: ...`) and inspect project `<project>/.goa/config.yaml` and
   local `<project>/.goa/config.local.yaml` for the same key. Higher layers
   shadow home edits.
2. Check `GOA_*` environment overrides (`env | grep ^GOA_` via `bash`) and CLI
   flags the session was started with — both outrank every YAML file.
3. If you edited YAML in a non-watching (headless) session, run `/config:reload`
   or restart Goa — non-watching sessions do not auto-reload file edits.
4. If `goa config` CLI refuses a write with `config load failed` / strict load
   refusal, an existing config file has invalid YAML or failed validation and
   `LoadWithReport` dropped a layer or fell back to defaults — `read` and fix the
   broken file first (nothing is overwritten on refusal).

### Common pitfalls

- **Section name `multi_agent`:** write `multi_agent` (with an underscore, not
  `multiagent`). Keys like `multi_agent.companion_model`,
  `multi_agent.companion_provider`, `multi_agent.coder_model` live under
  `multi_agent:`. In YAML merge `multi_agent.enabled` and `max_companion_cycles`
  only override when `true`/non-zero — use `/config:set` (or `goa config set`)
  when you need to set `multi_agent.enabled false` reliably across layers.
- **`subagent_type` vs role names:** `subagent_type` on `agent` and `agent_swarm`
  is only `coder`, `explore`, or `plan` — never `"reviewer"`. In `roles` maps under
  `tools.agent` / `tools.agent_swarm` the key is `plan` (not `planner`), while
  `thinking_levels` and `multi_agent` use `planner` (`thinking_levels.planner`,
  `multi_agent.planner_model`). `tools.delegate_to.roles` accepts `coder`,
  `companion`, `planner`, and defined team member names.
- **`delegate_to` parameter is `agent`:** canonical parameter is `agent` (with
  `task`); `role` is only a legacy alias and mismatching both errors. Do not pass
  `model` or `provider` as tool arguments to `agent`, `agent_swarm`, or
  `delegate_to` — set `tools.<name>[.roles.<r>]` config keys instead.
- **`goa` tool is off by default:** enable with `goa config set tools.enabled.goa true`
  (project file) or `edit` YAML, then wait for watcher apply or `/config:reload`.
  Until enabled it is not in your tool list. `agent`, `agent_swarm`,
  `delegate_to` are also default-OFF. `goa`, `agent`, `agent_swarm`, `delegate_to`
  are direct tools when enabled; `request_review` is deferred behind `tool` proxy.
- **No `/config` menus or `=` separators in `command_string`:** bare
  `/config` is refused by `goa` tool. Always write `/config:set <key> <value>`
  (one space, raw unquoted value — for JSON objects write `{"k":"v"}` directly
  without surrounding single quotes inside `command_string`). In `bash` shell
  commands do the opposite: wrap JSON values in single quotes
  `goa config set <key> '{"k":"v"}'` so the shell strips the quotes before `goa`
  sees them. Never write `/config:set key=value` — `=` is not a separator.
- **`/config:set` spaces vs slash `config set`:** slash command requires a colon
  after `config` (`/config:set k v`, `/config:set:k:v`). Space-only
  `/config set k v` does **not** route (`ConfigCommand` is not `SpaceArgsCapable`).
  No `/cfg` alias exists (`Aliases()` is empty).
- **`teams.active` lives in local file:** default write target is
  `<project>/.goa/config.local.yaml` — check local (and project/home) files if a
  team stays active after you edited home YAML. `teams.active` YAML merge adopts
  non-empty strings only.
- **Whole-definition replacement on YAML `teams.definitions` and
  `orchestrator.roles`:** YAML merge replaces the complete team or role entry for
  that key (`c.Teams.Definitions[name] = def`, `c.Orchestrator.Roles[name] = r`).
  Omitting `main` or `members` in a partial team YAML replaces the whole team
  with one missing a `main` member (invalid). Use `edit` on the specific leaf or
  write the complete definition.
- **Non-empty YAML merge on `thinking_levels.*` and `tools.*` bindings:** setting
  `model: ""` or `thinking_level: ""` in a higher YAML file does not clear a lower
  file's value. (`thinking_levels` merge skips empty strings; `off` is a
  non-empty value and does override.) To clear a string/pointer override via
  setter, pass `""` (`/config:set <key> ""` sets empty string and is subject to
  candidate validation — required fields like `model` on roles reject `""`); use
  `/config:remove <key>` to delete the leaf from its highest defining layer so
  lower layers re-merge on reload, or remove the leaf key with `edit`.
- **`review: off` requires no reviewers:** `review: off` on a team that has
  `reviewer` members fails `Config.Validate()` (and loader heals to `agent` on
  load). Remove reviewer roles (switch them to `worker` or drop them, keeping one
  `main`) before using `review: off`. Never mix `members` with `main`/`companion`
  shorthand, and never omit `main` (exactly one `main` required). `TeamMember`
  has no `prompt` key. Keep `review_gates.quorum` lowercase `all` or `any` and
  member names lowercase (`[a-z0-9][a-z0-9-]{0,63}`).
- **`GOA_*` env overrides and higher cascade layers:** environment variables
  (`GOA_*`) and CLI flags outrank all YAML layers, and project/local YAML
  outrank home YAML. A successful `set` that does not show up in `get` usually
  means a higher layer or env var is winning — verify with slash
  `/config:get <key>` which prints `(layer: ..., file: ...)`.
- **Never clobber user config files with `write`:** use `goa` tool `/config:set`
  or `goa config set` (both validate and roll back atomically on error), or
  `read` + `edit` YAML surgically. Only create a file with `write` after `read`
  confirms it does not exist.

## Config File Structure

```yaml
# ── Provider ──────────────────────────────────────────────────────
active_provider: local               # Active provider ID
active_model: llama-3.2-1b-instruct  # Active model name

providers:
  - id: local                        # Unique provider identifier
    name: Local LLM                  # Display name
    endpoint: http://localhost:1234/v1/chat/completions
    api_key: ""                      # Optional API key
    default_model: llama-3.2-1b-instruct
    timeout: 60s                     # Request timeout
    max_retries: 5                   # Per-provider max retries (overrides execution.retries)
    max_retry_delay: 2s              # Cap exponential backoff
    transport: sse                   # sse | websocket
    cache_retention: none            # none | short | long
    session_id: ""                   # Cache-affinity session id (WARNING: pins ALL
                                     # conversations, sub-agents, and one-shot calls to a
                                     # single provider cache key — diverging contexts that
                                     # share a key evict each other's cache, surfacing as
                                     # unexplained cache misses. Leave empty unless you
                                     # know the provider requires it; see AGENTS.md Rule 7)
    headers:                         # Custom HTTP headers
      X-Custom: value
    metadata:                        # Provider-specific metadata
      project: goa
    preferred: true                  # Auto-select this provider

    # Per-provider configuration overrides (optional).
    # These customize provider-specific behavior without code changes.
    extra:
      normalize_null_descriptions: true   # Convert "null" → null in tool schemas
      thinking_extra_body: true            # Send thinking config in extra_body
      tool_call_id_max_length: 64          # Truncate tool call IDs (0 = no limit)
      reasoning_key: "reasoning_content"   # Field name for reasoning content

    # Agentic provider identity. Usually inferred from the preset
    # or endpoint, but can be forced for compat detection.
    provider: lm-studio              # openai | anthropic | google | ...
    api: openai-completions          # openai-completions | anthropic-messages | ...

  - id: openai
    name: OpenAI
    endpoint: https://api.openai.com/v1/chat/completions
    api_key: ${OPENAI_API_KEY}       # Env var interpolation
    default_model: gpt-4o
    provider: openai
    api: openai-completions

# ── Models ────────────────────────────────────────────────────────
models:
  - id: default
    provider: local
    model: llama-3.2-1b-instruct
    temperature: 0.2
    max_tokens: 4096
    reasoning: false                 # Enable thinking/reasoning
    thinking_level: off              # off | minimal | low | medium | high | xhigh
    thinking_budget: 0               # Per-request thinking token budget
    thinking_level_native_map:       # Optional: per-key wire override (see below)
      xhigh: max
    input_types:                     # text | image
      - text
    headers:                         # Per-model HTTP headers
      X-Model-Header: "1"
    compat: '{"toolResultAsUser":true}' # Provider-specific compat JSON
    compress_output: false              # false | true

# ── Execution ──────────────────────────────────────────────────────
execution:
  mode: yolo                         # yolo | confirm | review
  retries: 2                         # Default max retries for provider stream requests (per-provider max_retries overrides)
  max_tool_repeat_total: 0          # Max identical tool calls in the entire turn (0 = disabled)
  max_tool_repeat_consecutive: 2    # Max consecutive identical tool calls (soft hint at 2, hard at limit)
  max_tool_calls: 200               # Max duplicate occurrences of the same call within the rolling window (0 = unlimited)
  tool_call_limit_reset_window: 10  # Number of recent calls inspected for the duplicate-window limit above
  token_warning: 70                  # % of budget → warning
  token_critical: 90                  # % of budget → critical
  loop_warning: 10                    # Consecutive same-tool calls before warning
  loop_interrupt: 15                 # Consecutive same-tool calls → interrupt
  activity_timeout: 2m               # Byte-idle budget per stream (event watchdog retries at 3/4: 1m30s)
  activity_warn_after: 1m20s         # Stall warning lead, must be inside the event stall
  error_threshold: 0.5               # Error rate % → mode auto-downgrade
  worktree_mode: multi_agent         # always | multi_agent
  auto_save_model: true              # Persist model changes to project .goa (home only as fallback); false = legacy home-only

# ── Context Compression ────────────────────────────────────────────
context_compression:
  enabled: true
  max_tokens: 8192                   # Target context window (0 = auto: model window)
  # Proactive fill levels (% of the effective window). Every layer is
  # OPT-IN: 0 disables it — there is no implicit engine default-on. The
  # embedded default.yaml enables only the hard ceiling (95, summarize).
  # Valid values: 0 (disabled), -1 (legacy disable spelling), or 5..100
  # in 5% steps.
  thresholds:
    soft_percent: 0                  # Early-maintenance layer (0 = off)
    trigger_percent: 0               # Trigger layer (0 = off)
    hard_percent: 95                 # Emergency ceiling (0 = off)
  # Per-layer methods. Any method works on any layer; empty = SDK default
  # (micro / tool_elision / summarize for soft/trigger/hard).
  strategies:
    soft: ""
    trigger: ""
    hard: ""                         # Options: micro | tool_elision |
                                     #          selective | hybrid | summarize
  on_context_error: true             # Reactive net: compress on context-length errors
  on_error_strategy: hybrid          # Recovery method: hybrid (elision →
                                     # selective → summarize) | summarize |
                                     # tool_elision | selective | micro
  strategy: ""                       # Legacy trigger-layer strategy alias
  preserve_recent_turns: 4           # Keep last N turns uncompressed
  idle_summarize:
    trigger_percent: 10              # Min projected context occupancy; 0 = any nonempty history
    delay_seconds: 240               # Post-stop inactivity delay; 0 = disabled
  per_model:
    my-model-id:                     # Stable models[].id, not the provider API name
      idle_summarize:
        trigger_percent: 25          # Optional; omit to inherit the global value
        delay_seconds: 60            # Optional; explicit 0 disables only this model
  micro_compaction:
    keep_recent_messages: 20         # Messages to never truncate
    min_content_tokens: 100          # Min content before truncating
    cache_miss_threshold: "1h"       # Idle time before micro triggers
    truncated_marker: "[Old tool result content cleared]"
    min_context_ratio: 0.5           # Min context usage to trigger (0.0-1.0)
  tool_result_pruning:               # CX1: pre-compaction pruner (ahead of summarize)
    threshold_chars: 8192            # Prune tool results over this many Unicode code points
    head_chars: 4096                 # Leading code points retained
    tail_chars: 1024                 # Trailing code points retained

# ── Mode ─────────────────────────────────────────────────────────
mode:
  default:
    major: coder                     # Default major mode (coder|planner|reviewer|<custom>)
    autonomy: solo                   # Default autonomy (yolo|solo|confirm|review)
    skills:                          # Default skill stack
      - test-gen
  defaults:
    coder: solo                      # Per-mode autonomy overrides
    planner: review
    reviewer: review

# Custom modes are defined as .goa/prompts/mode/<name>/definition.md files.
# See docs/PROFILES.md for the definition format.

# ── Skills ─────────────────────────────────────────────────────────
skills:
  dirs:                              # Extra skill directories
    - ~/.goa/skills
    - .goa/skills
  embedded: true
  execution_mode: subagent           # subagent | inline
  # Shipped default allowlist: the telegram skill is ON out of the box;
  # every other embedded skill stays OFF. An explicit pin in any config
  # layer REPLACES this default list and acts as a global allowlist across
  # all skill sources; until then the default list is embedded-scoped and
  # never suppresses file-based skills.
  enabled:
    - telegram
  disabled: []                       # Explicit off wins over enabled
  embedded_enabled: []               # Embedded-scoped opt-ins (home layer)
  sticky:                            # Force knowledge skills always-on (project level)
    - telegram
  sticky_off: []                     # Turn frontmatter-sticky skills back to on-demand

# ── Tools ──────────────────────────────────────────────────────────
tools:
  strip_ansi: true                 # Remove ANSI escapes from untrusted tool output
                                   # (default on). false keeps visible `\e[...]`.
  max_inline_bytes: 0            # Spill policy: cap on model-facing tool-result bytes
                                 # (0=disabled). Over-cap plain-text results are saved
                                 # verbatim to ~/.goa/spill/<session>/ and replaced by a
                                 # bounded head/tail preview + locator notice.
  # Tool toggles (defaults match config/configs/default.yaml — see the full
  # defaults table in "Tool enable defaults (tools.enabled)" below).
  # Enabled by default: bg_exec, webfetch, lsp, mcp, goal (autonomous-create
  # caveat), ask_user_question (inverted clarify_disabled: false), and
  # generate_image (via tools.image_generation.enabled below). All other
  # switches ship false.
  # Note: smartsearch lives at tools.smartsearch.enabled (below), not here.
  enabled:
    bg_exec: true             # background process execution
    delegate_to: false       # multi-agent delegation (direct tool when enabled)
    goal: true               # false blocks ONLY autonomous goal create when no goal exists
    memento: false           # memory file tools
    terminals: false         # persistent terminal sessions
    request_review: false    # multi-agent review requests (deferred-eligible)
    ssh_bash: false          # remote shell execution
    webfetch: true           # web fetching (on by default, deferred-eligible)
    verify: false            # verify tool (run the test suite)
    python: false            # embedded gpython interpreter
    run_code: false          # code-mode multi-tool dispatch
    agent: false             # sub-agent tool (direct tool when enabled)
    agent_swarm: false       # swarm fan-out tool (direct tool when enabled)
    goa: false               # model-run slash commands (direct tool when enabled)
    lsp: true                # LSP code navigation (default on, opt-out)
    todo_list: false         # session todo list (goal-linked when a goal is active)
    clarify_disabled: false  # set true to remove ask_user_question (default enabled)
    mcp: true                # drive MCP servers via agent-mcp (default on, direct tool)
    schedule: false          # schedule_create/schedule_delete/schedule_list family
    session: false           # session_search/session_event_read family
  # Per-tool model/provider/thinking bindings (all optional; empty = inherit).
  # Allowed roles.<role> keys: coder|explore|plan for agent and agent_swarm
  # (never planner or reviewer); coder|companion|planner plus any defined team
  # member name for delegate_to. Resolution chains in
  # "Sub-agent tool bindings (tools.agent, tools.agent_swarm, tools.delegate_to)".
  agent:
    provider: ""
    model: ""
    thinking_level: ""
    roles: {}
    # roles:
    #   coder: {provider: "", model: "fast-model", thinking_level: "low"}
    #   plan: {provider: "", model: "review-model", thinking_level: "high"}
  agent_swarm:
    provider: ""
    model: ""
    thinking_level: ""
    roles: {}
  delegate_to:
    provider: ""
    model: ""
    thinking_level: ""
    roles: {}
  edit:
    allow_fuzz_on_edits: true        # DEFAULT: enabled
                                     # 3-tier fuzzy matching:
                                     #   1. Exact match (byte-for-byte)
                                     #   2. Trailing whitespace normalized
                                     #   3. Full fuzzy + auto-reindent
                                     # When disabled: exact match only
  search:
    threads: 4                       # Concurrent search threads
    max_results: 20                  # Max search results per query
    exclude:                         # Directories to skip
      - node_modules
      - .git
      - vendor
      - dist
  bash:
    blocked_commands:                # Never execute these
      - rm -rf /
      - sudo
      - chmod -R
    allowed_commands: []             # Empty = allow all (except blocked)
    env_mask_patterns:               # Mask in logs
      - API_KEY
      - SECRET
      - TOKEN
      - PASSWORD
    max_output_bytes: 10485760       # Max output before truncation (10MB)
    compress_output: null            # null = auto (local=on, remote=off)
    enable_complexity_analysis: false # AST-based command complexity analysis
    max_complexity_score: 5          # Max complexity score (0=disabled)
    jail: false                      # Force project-directory jail
    shell: bash                      # Always run bash (B48); "user" = login shell ($SHELL)
  python:
    timeout_seconds: 60              # Default execution timeout
  smartsearch:
    enabled: false                   # Enable BM25 relevance search (default: false)
    max_results: 20                  # Max results per query
    min_score: 0.0                   # Minimum relevance score threshold
    exclude_dirs: []                 # Additional exclusion dirs
    k1: 1.5                          # BM25 k1 parameter (term frequency saturation)
    b: 0.75                          # BM25 b parameter (length normalisation)
  terminal:
    sandbox:
      enabled: true                  # Enable sandbox (default: true)
      blocked_commands:              # Never execute these in sandbox
        - rm -rf /
        - sudo
        - curl
        - ssh
      allowed_commands: []           # Empty = allow all (except blocked)
      timeout_seconds: 60            # Default timeout
      max_output_chars: 100000       # Max output characters
      bypass_allowed: false          # Allow bypassing sandbox via config
  webfetch:
    enabled: true                    # Enable web fetching
    max_lines_default: 250           # Default max lines per fetch
    max_lines_hard: 4096             # Absolute max lines per fetch
    max_total_bytes: 20971520        # Max response body size (20MB)
    timeout_seconds: 30              # Request timeout
    user_agent: "Goa/1.0"            # Custom User-Agent header
    max_redirects: 5                 # Max redirects to follow
    allowed_schemes:                 # Allowed URL schemes
      - https
      - http
    blocked_hosts: []                # Hosts to block
    cache:
      enabled: true                  # Cache fetched pages
      dir: ""                        # Cache dir (default: .goa/cache/webfetch)
      ttl_hours: 24                  # Cache TTL
      max_entries: 1000              # Max cache entries per session
      max_bytes: 524288000           # Max cache size (500MB)
      cleanup_interval_hours: 24     # Cleanup interval
    summary:
      enabled: false                 # Enable sub-agent summarization
      sub_agent_role: "companion"    # Role for summarization
      max_input_lines: 1000          # Max lines for summarization
      default_prompt: |              # Default summarization prompt
        Summarize the following web page in 3-5 concise paragraphs...
  ssh:
    hosts:
      - id: server1
        host: server1.example.com
        port: 22
        user: deploy
        key_file: ~/.ssh/deploy_key
        # host_key_policy: strict     # strict (default) | accept-new | insecure
        # known_hosts: ~/.ssh/known_hosts
        # agent_auth: true           # use ssh-agent when available
        # Password auth: the VALUE is never stored in config. Give the name of
        # an environment variable, or a command that prints the password
        # (keychain). It is held in the session's memory only and redacted from
        # everything the model can see.
        # password_env: SERVER1_SSH_PASSWORD
        # password_command: security find-generic-password -s server1 -w
        # Login recipe for hosts that gate the shell behind prompts or a wait:
        # expect/send steps run ONCE per connection. ${password}, ${user},
        # ${host}, ${port} are substituted in `send`.
        # init_timeout_seconds: 30
        # init:
        #   - expect: "Press ENTER to continue\\.\\.\\."
        #     send: "\\n"
        #   - expect: "Continuing in 1 sec"
        #     timeout_seconds: 100
  # ── Image generation ─────────────────────────────────────────────
  # generate_image is ON by default and gated by PROVIDER capability, not by
  # any model list: if any configured provider can serve an image (OpenAI,
  # OpenRouter, Google, or a Codex/ChatGPT login), the tool exists and any
  # chat model may call it. See "Image generation" below.
  image_generation:
    enabled: true                    # nil = true; false removes the tool
    auto_detect: true                # nil = true; false = no discovery, only `models`
    models: []                       # explicit "provider/model" set; entry 0 = default,
                                     # the order is also the fallback order;
                                     # a non-empty list REPLACES discovery wholesale
    disabled_models: []              # subtracted last, always wins: "provider/model",
                                     # "provider/*" or "provider"
    output_dir: generated-images     # relative to the project (absolute paths allowed)
    save_root: project               # project | session (~/.goa/images/<session>/)
    max_outputs: 1                   # images per call (ceiling 4); each one is billed
    max_input_images: 4              # reference/edit inputs per call
    max_input_bytes: 20971520        # per input image (20 MiB)
    timeout_seconds: 180             # provider call budget
    download_timeout_seconds: 30     # fetching a remote input image
    jail: null                       # null = inherit tools.bash.jail; false = no jail
    overwrite: ask                   # ask | always | never
    default_aspect: "1:1"            # shape when the model names neither aspect nor size
    default_resolution: "1K"         # … and no resolution
    image_cost_usd: 0                # per-image price for the cost line (0 = unknown)

# ── LSP (language servers) ─────────────────────────────────────────
# `tools.enabled.lsp` is the master switch for the whole integration:
# navigation tool, edit/write/read → server linking, and background server
# spawns. Off means off — nothing spawns, nothing is touched (default: on).
# Toggle live at runtime with /tools:lsp:on | /tools:lsp:off.
# Servers spawn ASYNCHRONOUSLY per file type and never block file tools;
# diagnostics appear on edit/write for every supported language, labeled
# with their analyzer (gopls, pyright, typescript-language-server, …).
# Node servers auto-download via `npx --yes` on first use.
#
# lsp: false                  # disable LSP globally (blocks even /tools:lsp:on)
lsp:
  disable_download: false     # true = only already-installed servers (no npx/install)
  servers:                    # per-server disable/override/custom (OpenCode schema)
    pyright: { disabled: true }
    myls:
      command: ["myls", "--stdio"]
      extensions: [".my"]
      markers: ["my.toml"]
      language_id: "mylang"
# ── TUI ────────────────────────────────────────────────────────────
tui:
  theme: dark                        # dark | light | custom
  layout: default                    # default | wide | minimal | debug
  # max_scrollback_lines (*int, default 50000): in-memory rendered transcript
  # line cap. 0 = unlimited scrollback; nil/unset or <0 = 50000. Applies on the
  # NEXT TUI start (SetMaxScrollbackLines is called only at TUI startup).
  max_scrollback_lines: 50000
  spinner: hexagon                   # hexagon (default), arc, dots, line, star, orbit, quadrant, flare, none
  animated_title: true               # Animate the terminal title with the spinner while working (default: true)
  show_timestamps: false             # Show timestamps in the chat viewport
  modeline:                           # Optional first-row override; null keeps standard footer
    left: null
    right: null
  transparency:
    show_thinking: true              # Show reasoning/thinking blocks
    show_streaming: true             # Show streaming status indicators
    show_tool_calls: true            # Show tool execution in chat
    show_token_stats: true           # Show token usage in footer
    show_logs: false                 # Show log pane overlay
    thinking_collapsed: false        # Collapse thinking blocks by default
    thinking_pane_position: "side"   # side | bottom
    highlight_tool_input: true
  # Tool call display in the chat.
  tools:
    view: summary                    # summary (N-line preview) | full (everything)
    preview_lines: 10                # lines shown per tool block in summary mode
  # Font style toggles (all enabled by default — disable if your terminal
  # renders them poorly).
  font_styles:
    bold: true                       # **bold** → \e[1m
    italic: true                     # *italic* / _italic_ → \e[3m
    underline: true                  # links → \e[4m
    strikethrough: true              # ~~strikethrough~~ → \e[9m
  # Input history configuration.
  history:
    max_loaded: 100                  # Max history entries loaded from disk on
                                     # startup and session restore (0 = disabled)

# ── Memory ─────────────────────────────────────────────────────────
memory:
  enabled: true
  dir: .goa/memory
  auto_summarize: true
  dream:
    enabled: false                # enable memory consolidation (dream mode)
    auto: false                   # automatically run dreams after sessions
    interval: 7d                  # minimum time between auto-dreams
    min_sessions: 5               # minimum sessions since last dream
    model: ""                     # dedicated dream model (empty = active model)
    provider: ""                  # dedicated dream provider (empty = active provider)
    max_tokens: 8192              # max output tokens for the dream model
    temperature: 0.2              # dream model temperature
    output_dir: .goa/memory.dream        # review directory
    consolidated_dir: .goa/memory.consolidated  # applied memory location
    apply_after_review: false     # auto-apply without manual review

# ── Multi-Agent ────────────────────────────────────────────────────
# Section name is `multi_agent` (with an underscore — never `multiagent`).
# Role thinking levels live in `thinking_levels` below, never in `multi_agent`.
multi_agent:
  enabled: false
  pattern: pair
  max_companion_cycles: 2
  companion_provider: ""              # "" = inherit (role model's provider, then active provider)
  companion_model: ""                 # "" = inherit (active model); RoleDefault for companion
  planner_model: ""                   # RoleDefault model for plan/planner targets
  coder_model: ""                     # RoleDefault model for coder targets
  planner_provider: ""                # RoleDefault provider for plan/planner targets
  coder_provider: ""                  # RoleDefault provider for coder targets
  explore_model: ""                   # RoleDefault model for explore targets (no companion fallback)
  explore_provider: ""                # RoleDefault provider for explore targets
  message_timeout: 120s
  show_inter_agent_messages: true

# ── Thinking levels ──────────────────────────────────────────────────
# Per-role thinking levels; values: off | minimal | low | medium | high | xhigh,
# or "" (unset) to inherit. All six keys default to "" in embedded defaults.
# Higher YAML layers override per NON-EMPTY value (thinking_levels merges only
# non-empty strings — `off` is a non-empty value and DOES override!).
# Precedence by consumer:
#   - agent / agent_swarm / delegate_to bindings: thinking_levels.<role> where
#     <role> is plan->planner (roles.plan maps to planner), coder, explore,
#     companion, or main_agent — see "Sub-agent tool bindings" below.
#   - pool managed roles (companion/planner/coder): thinking_levels.<role> via
#     RoleThinkingLevel (companion also falls back to companion model's level).
#   - orchestrator.roles.<role>: does NOT read thinking_levels.<role>; an
#     orchestrator role falls back to its model's thinking_level, then default.
#   - main agent session: active model's thinking_level wins over main_agent.
thinking_levels:
  default: ""                         # global fallback level ("" = model/provider default unless chain forces medium)
  main_agent: ""                      # main agent level (active model's models[].thinking_level outranks this)
  companion: ""                       # companion / first team reviewer fallback level
  planner: ""                         # planner level (also `plan` in sub-agent tools)
  coder: ""                           # coder role level
  explore: ""                         # explore level (never inherits `companion`; empty falls to model level)

# ── Orchestrator ───────────────────────────────────────────────────
# Layer merge is section-specific (see "Orchestrator and named templates" below):
# roles merge per role name; templates merge per template ID by whole-template
# replacement; default_template adopts non-empty values from higher layers.
orchestrator:
  # Legacy roles used for Legacy runs (picker "Legacy roles / active model" or
  # noninteractive runs with no default_template and an empty orchestrator.templates).
  # provider optional here; if roles is empty and active_model is set, Goa
  # synthesizes orchestrator/coder/reviewer roles on active_model for legacy runs.
  roles:
    orchestrator:
      model: my-model-id             # models[].id or "main" (= live active_model at run start)
    coder:
      model: my-model-id
      provider: ""                   # optional override; fallback: provider of model in models[] → active_provider
      thinking_level: ""             # off|minimal|low|medium|high|xhigh; "" → model thinking_level → thinking_levels.default
      allowed_tools: [bash, edit]     # optional tool allowlist
  pool:
    max_total_agents: 8              # embedded default 8; pool treats 0 as unlimited,
                                     # but layer merge ignores 0 (keeps inherited cap)
    max_agents_per_model:
      my-model-id: 4                 # optional per-model cap (each >= 1)
  defaults:
    topology: hub                    # embedded default hub; hub | fanout | pipeline
    entry_role: orchestrator         # hub request-receiving role (canonical lowercase; auto when unset)
    # idle_summarize_seconds: 300    # YAML-only; default 300s (5m); 0 explicitly disables
                                     # (overrides context_compression.idle_summarize.delay_seconds)
    run_timeout: 10m                 # embedded default 10m; fallback 1h if empty/invalid
    # activity_timeout: 2m           # inactivity budget; unset/invalid falls back to 2m
  # Run-record retention (merges per explicitly stated YAML key — enabledSet/daysSet).
  # An omitted key inherits the lower layer's value; explicit enabled: false
  # overrides true (while omitted days still inherits 7) and explicit days: 0
  # overrides 7 (while omitted enabled still inherits true). days must be >= 0.
  # enabled: false OR days: 0 disables pruning (finished runs are kept forever).
  # When enabled && days > 0, finished runs whose UpdatedAt is older than days
  # are deleted at startup and every 60m by the cleanup goroutine — which reads
  # the BOOT config snapshot (s.cfg), so changed retention applies to cleanup
  # after a restart (though /config:set / /config:reload update config & YAML).
  retention:
    enabled: true
    days: 7

  # Optional named templates: topology + optional entry_role + role map.
  # Managed per-ID by whole-template replacement across layers (higher layer
  # replaces all roles of the same ID). Template IDs are free-form and
  # case-sensitive: 1-64 runes, no leading/trailing whitespace, first rune
  # Unicode letter/digit, remaining letters/digits/ASCII space/'.'/'_'/'-'
  # (e.g. "My orchestrator" or review-hub; quote YAML keys containing spaces).
  # Built-in template "default"
  # is included in effective templates unless you define templates.default.
  # Non-empty default_template must name an ID present in effective templates
  # (including built-in "default"); it is the noninteractive default AND the
  # marked/pre-highlighted picker item.
  default_template: "review-hub"
  templates:
    review-hub:
      topology: hub                  # required: hub | fanout | pipeline (lowercase)
      # entry_role: orchestrator     # optional hub request-receiving role; falls back to
                                     # defaults.entry_role, then "orchestrator"
      roles:
        # Role names are case-insensitive and canonicalized to lowercase
        # (Executor == executor; two case variants of one name are rejected).
        # Keys must be non-empty, trimmed, no whitespace/control chars or :/\\.
        # Hub drives entry_role; fanout/pipeline run roles other than "orchestrator".
        # model is a models[].id OR "main" (session's active model at run start).
        orchestrator:
          provider: kimi-code        # required unless omitted on model: main
          model: k3-1-pro            # models[].id in catalog, or "main"
          thinking_level: xhigh      # optional: off|minimal|low|medium|high|xhigh (omit = model default)
          # prompt: |                # optional role instructions (coordinator or specialist);
          #   Break the objective into ordered tasks and delegate implementation.
          #   In UI, "Instructions / prompt" offers orchestration / reviewer /
          #   executor prompt presets (or custom text) and writes inline prompt text here.
        worker:
          model: main                # "main" binds to session active_model at run start
          # provider optional for model: main; when omitted uses model's catalog
          # provider, else active_provider. Non-main models require provider set
          # and matching models[].provider.
          thinking_level: xhigh
          allowed_tools: [read, write, edit, bash]
          # context_window: 0        # tokens; 0 = model default
          # max_tokens: 0            # compression threshold; 0 = default
          # prompt: |                # role instructions (inline > <promptDir>/orchestrate/roles/<role>.md)
          #   Write regression tests before changing code.
# Manage in UI: bare /orchestrate (or /orchestrator) runs directly; /orchestrate:manage
# opens management; /config → Orchestrator edits roles/templates/entry_role
# (writes home config on explicit Save and updates live session config). Select per run (colon syntax):
#   /orchestrate:template:review-hub
#   /orchestrate :template:review-hub
#   /orchestrate:new:template=review-hub,objective=Review auth
#   /orchestrate:template:My orchestrator          # free-form IDs with spaces work too
# Run resume (/orchestrate:resume:id=<run-id> or `goa --orchestrate <run-id>`) uses
# the per-run resolved_config snapshot in run_started, not later template edits or
# deletion. Pool, retention, and run/activity timeouts stay global.

# ── Sessions ───────────────────────────────────────────────────────
# Session logs (<project>/.goa/sessions/*.jsonl) are pruned after the retention
# window, counted from each file's last write. The window defaults to 7 days and
# is never applied to the session currently open.
sessions:
  retention:
    enabled: true                    # false keeps every session log forever
    days: 7                          # 0 = keep forever; N = keep N days

# ── Plugins ────────────────────────────────────────────────────────
plugins:
  enabled: ["*"]                     # Enable all plugins, or list specific IDs
  dirs:
    - ~/.goa/plugins
    - .goa/plugins
  bundled:                           # Disable built-in bundled plugins
    provider-quota: true             #   false → skip the provider-quota plugin

# ── Aliases ───────────────────────────────────────────────────────
aliases:
  n: session:new              # /n → /session:new
  r: session:restore          # /r → session restore picker
  # Aliases support baked-in args: "session:new" is a shortcut for
  # "/session:new". Plain command names like "session" also work.

# Define custom shortcuts for any command. The key is the alias name,
# the value is the target command (optionally with colon-separated args).
# Aliases appear in tab completion and support the full command syntax
# including subcommands and doc suffixes.

# ── Logging ────────────────────────────────────────────────────────
logging:
  level: info                        # error | warn | info | debug
  file: ""                           # Log file path (empty=stderr)

# ── Features (opt-in gates; all default OFF) ───────────────────────
features:
  # Server-side conversation compaction (Codex Phase 2b, POST
  # /responses/compact). Default off: the local compression ladder runs.
  remote_compaction: false
  # Multi-agent TUI scrollback replay on tab switch (plan T3). Default off:
  # switching agent tabs repaints only the visible window. When on, switching
  # replays the target agent's committed transcript rows into the real
  # terminal scrollback (via a dedicated ReplayRunner goroutine), so the
  # switched-to agent's history is faithful and scrollable.
  multi_agent_scrollback_replay: false
```

### Tool enable defaults (tools.enabled)

Every switch in `ToolEnabledConfig` (`tools.enabled.*`) defaults to the embedded
value in `config/configs/default.yaml` and is mirrored by `tools/registry.go`
`ConfigurableTools()` (`Default` field), pinned by
`config/tools_default_mirror_test.go`. `smartsearch` (`tools.smartsearch.enabled`)
and `generate_image` (`tools.image_generation.enabled`) have their own sections
and are listed in the same 22-entry `ConfigurableTools()` table:

| Toggle name (`/tools`, `tools.enabled.<name>`) | Embedded default | Canonical YAML path written on set | Exposure / notes |
|---|---|---|---|
| `webfetch` | `true` | `tools.enabled.webfetch` | Deferred-eligible (behind `tool` proxy when withheld) |
| `lsp` | `true` | `tools.enabled.lsp` | Deferred-eligible |
| `mcp` | `true` | `tools.enabled.mcp` | Direct (non-deferred) |
| `goal` | `true` | `tools.enabled.goal` | Direct (non-deferred); always registered even when false — `false` blocks **only** autonomous `goal` `create` when no goal exists (`--goal` also permits create); all other goal actions and `create` while a goal exists keep working |
| `ask_user_question` | `true` (via `clarify_disabled: false`) | `tools.enabled.clarify_disabled` (**inverted raw bool**) | Direct (non-deferred); registered in interactive sessions when `clarify_disabled` is `false` (omitted in headless mode); `tools.enabled.ask_user_question true` stores `clarify_disabled: false`; `goa config get tools.enabled.clarify_disabled` returns the raw stored `false` |
| `generate_image` | `true` (`tools.image_generation.enabled: true`) | `tools.image_generation.enabled` | Deferred-eligible; also gated by provider image capability (`ToolGateReasonText`) |
| `smartsearch` | `false` (`tools.smartsearch.enabled: false`) | `tools.smartsearch.enabled` | Deferred-eligible; **restart-only** live toggle (registration changes need restart) |
| `agent` | `false` | `tools.enabled.agent` | Direct (non-deferred) tool when enabled |
| `agent_swarm` | `false` | `tools.enabled.agent_swarm` | Direct (non-deferred) tool when enabled |
| `goa` | `false` | `tools.enabled.goa` | Direct (non-deferred) tool when enabled |
| `delegate_to` | `false` (`tools.enabled.delegate_to`) | `tools.enabled.delegate_to` | Direct (non-deferred) tool when registered; also gated by agent-driven session state (see `goa://TOOLS` `delegate_to`) and team `delegation: off` |
| `request_review` | `false` (`tools.enabled.request_review`) | `tools.enabled.request_review` | Deferred-eligible (`Deferred() == true`); availability also reconciles with agent-driven session state (see `goa://TOOLS` `request_review`); team `review: gated` internal gates do **not** require this tool |
| `verify` | `false` | `tools.enabled.verify` | Deferred-eligible |
| `python` | `false` | `tools.enabled.python` | Deferred-eligible |
| `run_code` | `false` | `tools.enabled.run_code` | Direct (non-deferred) |
| `bg_exec` | `true` | `tools.enabled.bg_exec` | Deferred-eligible |
| `memento` | `false` | `tools.enabled.memento` | Deferred-eligible |
| `terminals` | `false` | `tools.enabled.terminals` | Deferred-eligible |
| `ssh_bash` | `false` | `tools.enabled.ssh_bash` | Deferred-eligible |
| `todo_list` | `false` | `tools.enabled.todo_list` | Deferred-eligible |
| `schedule` | `false` | `tools.enabled.schedule` | Deferred-eligible; family flag for `schedule_create`/`schedule_delete`/`schedule_list` (persisted in `<project>/.goa/schedule/jobs.json` across restarts) |
| `session` | `false` | `tools.enabled.session` | Deferred-eligible; family flag for `session_search`/`session_event_read` |

Always-on ungated tools (`read`, `write`, `edit`, `bash`, `search`, `tool` proxy,
`run_skill`, etc.) are outside `tools.enabled` and ship in the base tool set.

**Direct vs deferred (`tool` proxy)**: tools implementing `Deferred() bool` with
`true` are *withheld-eligible*: `agentic.PartitionWithheld` (`WithholdThreshold = 2`)
places them behind the `tool` search/dispatch proxy only when **at least 2**
deferred-eligible tools are in the candidate tool set; below 2 all tools are
declared directly. The default deferred-eligible set on a fresh install is
`webfetch` (`tools.enabled.webfetch: true`), `lsp` (`tools.enabled.lsp: true`), and
always-on `run_skill`, plus `generate_image` (`tools.image_generation.enabled: true`)
when an image-capable provider is configured. Because that set already reaches at
least 2 deferred-eligible tools, withholding is active by default and those
deferred-eligible tools (plus any additional deferred-eligible tool you enable,
such as `request_review` or `python`) are reached through the `tool` proxy.
`agent`, `agent_swarm`, `goa`, `run_code`, `delegate_to`, `goal`,
`ask_user_question`, and `mcp` do **not** implement `Deferred()` — when
enabled/registered they always appear directly in the tool list, never behind
`tool` proxy search (they are also callable through `tool` `exec`). In particular,
`mcp` is direct even though it ships default-on, while default-on `goal` and
`ask_user_question` (interactive sessions) are also direct.

Tool toggles persist to the **project** layer `<project>/.goa/config.yaml` at the
canonical YAML path in the table (including `tools.enabled.*` aliases —
`/config:set tools.enabled.agent true` and `goa config set tools.enabled.agent true`
both write `agent: true` under `tools.enabled` into `<project>/.goa/config.yaml`). In a running interactive TUI,
toggle changes apply live through `ApplyToolToggleLive` (registry membership, tool
`SetEnabled` gates, pushed tool list, and `request_review`/`delegate_to` singleton
reconciliation) — both via `/config:set` and via the config watcher when you edit
or `goa config set` a project toggle file.

### Sub-agent tool bindings (tools.agent, tools.agent_swarm, tools.delegate_to)

`tools.agent`, `tools.agent_swarm`, and `tools.delegate_to` are `ToolModelBindingConfig`
structs with yaml keys `provider`, `model`, `thinking_level`, and `roles` (all
`omitempty`, all default empty):

| Section | Purpose | Allowed `roles.<role>` keys | Tool parameters (`Schema()`) |
|---|---|---|---|
| `tools.agent` | Default & per-role model binding for `agent` sub-agents | `coder`, `explore`, `plan` (never `planner`, never `reviewer`) | `prompt` (req), `description` (req), `subagent_type` (`coder\|explore\|plan`, default `coder`), `resume`, `run_in_background` — **no per-call `model` param** |
| `tools.agent_swarm` | Default & per-role model binding for `agent_swarm` fan-out | `coder`, `explore`, `plan` | `task` (req), `items` (req array of strings), `subagent_type` (`coder\|explore\|plan`, default `coder`), `prompt_template` — **required non-empty in `parse()` when `items` provided**, use `{{item}}` placeholder; `subagent_type` outside enum rejected before pool calls — **no per-call `model` param** |
| `tools.delegate_to` | Default & per-role model binding for `delegate_to` | `coder`, `companion`, `planner`, **plus any defined team member name** across `teams.definitions` | `agent` (canonical target name; schema enum `AllowedAgentNames()` = built-ins `coder`/`companion`/`planner` + role names from config/active team), `role` (optional alias that must equal `agent` when both set), `task` (schema `required` is `task`; execution also requires `agent` or `role`) — **no per-call `model` param** |

Validation (`Config.Validate()` → `validateToolingBindings`):
- `provider` (top-level and `roles.<r>.provider`) must be `""` or an existing
  `providers[].id`. `multi_agent.{planner,coder,explore}_provider` have the same rule.
- `thinking_level` (top-level and `roles.<r>.thinking_level`) must be `""` or one of
  `off`, `minimal`, `low`, `medium`, `high`, `xhigh` (lowercase in YAML `Config.Validate()`).
- `model` is **not** required by `Config.Validate()` to be a `models[].id` — `""`
  (inherit), `"main"` (live main model keyword), a `models[].id`, or a raw model
  string all pass validation. Prefer `models[].id` or `"main"` so
  `ProviderForModel` can resolve the model's configured provider and the model
  is actually servable by your providers.
- `tools.agent`/`agent_swarm` extra `roles` keys (such as `planner` or `reviewer`)
  are rejected with `unknown role ... (allowed: coder, explore, plan)`.

**Exact resolution chains at runtime (`Config.ResolveToolBinding`)** — all three
tools read live config per call and pass `Explicit = ModelBinding{}` (none has
caller-supplied model/provider/thinking parameters), with `LiveMainModel` = live
`active_model` and `LiveActiveProvider` = live `active_provider`:

- **Model**: `tools.<t>.roles.<role>.model` → `tools.<t>.model` →
  `RoleDefault.Model` → live `active_model`. At the winning value, literal
  **`"main"`** resolves to live `active_model` (`resolveBindingModelKeyword`).
- **Provider**: `tools.<t>.roles.<role>.provider` → `tools.<t>.provider` →
  **`ProviderForModel(resolvedModel)`** (provider of the model matching
  `models[].id` first, then `models[].model` API name) → `RoleDefault.Provider` →
  live `active_provider`. Notice `ProviderForModel` ranks **above**
  `RoleDefault.Provider` (`multi_agent.<role>_provider`).
- **Thinking level**: `tools.<t>.roles.<role>.thinking_level` →
  `tools.<t>.thinking_level` → `thinking_levels.<mapped-role>` →
  `RoleDefault.ThinkingLevel` → `models[resolvedModel].thinking_level` (matched by
  `models[].id` only) → `thinking_levels.default` → `"medium"`.
  Mapped thinking roles: `plan`/`planner` → `thinking_levels.planner`, `coder` →
  `thinking_levels.coder`, `explore` → `thinking_levels.explore`, `companion` →
  `thinking_levels.companion`. Team member names (e.g. `worker`) have **no**
  `thinking_levels` key. `explore` with empty `thinking_levels.explore` **never**
  inherits `thinking_levels.companion`.

What supplies `RoleDefault` per target:

| Target | `RoleDefault` passed to `ResolveToolBinding` |
|---|---|
| `agent` or `agent_swarm` with `subagent_type: coder` (also default `coder`) | `{provider: multi_agent.coder_provider, model: multi_agent.coder_model, thinking_level: ""}` (`thinking_levels.coder` applies via thinking chain above) |
| `agent` or `agent_swarm` with `subagent_type: plan` | `{provider: multi_agent.planner_provider, model: multi_agent.planner_model, thinking_level: ""}` (role binding key is `roles.plan`, thinking key is `thinking_levels.planner`) |
| `agent` or `agent_swarm` with `subagent_type: explore` | `{provider: multi_agent.explore_provider, model: multi_agent.explore_model, thinking_level: ""}` (uses `explore_*`, **not** `companion_*`) |
| `delegate_to` to built-in non-team-member target (`coder`/`planner`/`companion` when not overridden by a team member match) | `MultiAgentRoleDefault(target)`: `coder` → `coder_*`, `planner` → `planner_*`, `companion` → `companion_*` |
| `delegate_to` to a target that is a member of a team (`teams.definitions` — active team first, else defined teams sorted by name) | `{provider: member.provider, model: member.model, thinking_level: member.thinking_level}` from that team member — **not** `multi_agent` defaults |

Additional per-tool notes:
- `agent` mode prompt, tool set, and temperature come from `ModeResolver` / sub-agent
  mode mapping (`subagent_type: explore` maps to the read-only reviewer major
  mode's tool set and prompt); `subagent_type` only selects binding/role config
  keys here. `subagent_type` `""` defaults to `coder`. In planner major mode,
  `agent` restricts `subagent_type` to `plan` (`forbidden_subagent` error
  otherwise). Passing `resume` (an existing task ID) early-returns to resume that
  task's existing agent/session **before** applying `tools.agent` bindings (schema
  still requires `prompt` and `description`).
- `agent_swarm` `parse()` validates `task` non-empty, `items` non-empty and bounded
  by `maxSwarmSubagents`, non-empty trimmed `prompt_template` (with `{{item}}`
  placeholder convention), and `subagent_type` in `coder|explore|plan` (`""` →
  `coder`; anything else returns `ToolError` `unknown subagent_type ...`). It
  resolves one binding per swarm call via `ResolveToolRoleBinding(lcfg,
  lcfg.Tools.AgentSwarm, subagentType)`.
- `delegate_to` canonical parameter is `agent`; `role` is an accepted alias but
  passing both with different values fails with `agent and role must match when
  both are provided`. Valid targets are checked on every `Execute` against live
  `AllowedAgentNames()` (built-ins + `RoleNamesFunc()` host role names + active
  team member names) — team member names work even if a cached wire schema enum
  has not rebuilt yet (`Execute` validates live, `Schema()` builds a fresh enum).
- `delegate_to` and `request_review` are **singleton tools** whose registration
  is reconciled from `tools.enabled.*`, session agent-driven state, and explicit
  session toggles (full truth table in `goa://TOOLS`); `agent` and `agent_swarm`
  are ordinary config-toggle tools (`tools.enabled.agent`, `tools.enabled.agent_swarm`).
- **Cascade merge and `/config:set` persistence for bindings**: file merge
  (`mergeToolModelBinding`) merges `roles` per role key **field by field on non-empty
  strings** — so `thinking_level: ""` in a higher YAML file does **not** clear a
  lower layer's `thinking_level` on reload. `/config:set` and `goa config set` on
  `tools.<t>.roles.<role>` or `tools.<t>.roles.<role>.<field>` write the **complete
  `ModelBinding` map entry** (sibling fields from the validated candidate are
  preserved) to the highest layer (`local > project > home`) whose YAML already
  defines `tools.<t>.roles.<role>`, else home `<home>/.goa/config.yaml`. Top-level
  leaves `tools.<t>.model` / `.provider` / `.thinking_level` write to the highest
  layer defining that leaf, else home. To clear a binding value across reloads,
  clear it on every YAML layer where it is non-empty (or `/config:remove` the
  higher-layer key and ensure no lower YAML layer re-states it).
- **Live timing**: `/config:set` and watcher/`/config:reload` apply `tools.*`
  binding changes via `reconfigurePoolRolesLive` and publish a new live config
  snapshot; `AgentTool.ConfigFunc`, `AgentSwarmTool.ConfigFunc`, and
  `DelegateTool.ConfigFunc` read that live snapshot per call, so **new** sub-agent,
  swarm, and delegation calls use the updated bindings without restart. Pool
  managed roles (`companion`, `planner`, `coder`) also reconfigure live from
  `multi_agent.*` and `thinking_levels.*`.

### Team member bindings and thinking inheritance

Team members are defined in `teams.definitions.<team>` either with the
`members` map or with `main`/`companion` shorthand — **never mix both** in one
definition (`cannot mix 'members' with 'main'/'companion' shorthand`). `main` +
optional `companion` shorthand expands to role `main` and role `reviewer`
respectively (`ResolvedMembers`); in `members`, `role` is `main`, `reviewer`, or
`worker` (default `worker` when omitted) and **exactly one** member must have
`role: main`. A `TeamMember` has yaml fields `model` (required; must be in
`models[].id` when `models` is non-empty), `provider` (optional; must be `""` or
in `providers[].id` when set), `mode`, `thinking_level`, and `role` — there is
**no** per-member `prompt` field.

**Model and provider binding at runtime**:
- Pool non-main members are registered under their **member name** (the first
  reviewer is also registered under the pool role name `companion` for
  compatibility); `main` is not registered as a pool member — the `main` member
  drives the **session agent** (switched in-session via `SwitchModel` to
  `main.model`, session-only, never persisted over your `active_model` in YAML).
- Pool member provider chain: `member.provider` (when non-empty) → provider of
  `member.model` from `models[]` (`providerIDForModelConfig` / `ProviderForModel`)
  → pool active provider fallback.
- Workflow `main` stage (`GetOrCreate("main")`) uses the live session default
  model (i.e. the team-switched session model).
- When `delegate_to` targets a team member by member name, `tools.delegate_to`
  bindings still outrank member defaults (exact order in the table above: role
  binding → tool default → `ProviderForModel` → member `provider`/`model`/`thinking_level` via `RoleDefault`).

**Thinking chains** (two distinct helpers in `config/teams.go` — do not confuse them):
1. **Pool member runtime chain (`TeamMemberThinking`, non-main pool roles)**:
   `member.thinking_level` → (only if member is the **first reviewer**,
   `def.Reviewers()[0].Name == member`) `thinking_levels.companion` →
   `models[member.model].thinking_level` (by `models[].id`). If still `""` when the
   pool resolves effort for the stream (`resolveTargetEffort` →
   `ThinkingLevelForModel`), it applies `models[resolvedModel].thinking_level` →
   `thinking_levels.default`; if that is **still `""`**, no role override is
   passed (`roleThinkingLevel = ""` to `BuildStreamOptionsFor`) so the model's
   own default reasoning effort is used — **no forced `"medium"`**.
2. **UI preview, `/team:status` `thinking=`, and `main` member session chain
   (`TeamMemberEffectiveThinking`)**: `TeamMemberThinking` →
   `ThinkingLevelForModel` (`models[].thinking_level` → `thinking_levels.default`)
   → `GetThinkingLevel("main_agent")` (`mainAgentThinkingLevel`: active model
   `thinking_level` → `thinking_levels.main_agent` → `thinking_levels.default` →
   `"medium"`).

**Team validation, loader heals, and startup repair prompts** (reference summary;
full rules and exact strings in Recipe 5 above and `goa://TEAMS` §3.5 / §8.4):
`Config.Validate()` calls `config.ValidateTeamsSection` (`config/teams.go`), so
`/config:set` and `goa config set` reject invalid `teams.*` values before writing
(`review: off` with reviewers → `pointless configuration`, `review != off` without
reviewers → `requires at least one reviewer member`, `turn_budget < 0`, empty
`gated` triggers, invalid `quorum`/`delegation`, `member.model` not in `models[].id`).
On **file load**, narrow team field heals run in memory before `Validate()`
(`healTeamReviewFields`): unknown `review` → `agent` (reviewers present) or `off`;
review-requiring policy with 0 reviewers → `off`; `off` with reviewers → `agent`
(**members/models kept**); unknown triggers dropped and `gated` with 0 valid
triggers → `[turn_end]`; invalid `quorum` → `""` (inherits `all`); invalid
`delegation` → `""` (inherits `agent`); negative `turn_budget` → `0`. Heals never
rewrite YAML on their own (`UsedDefaults=false`, `FallbackErr` nil, `Dropped`
empty — accepted by watcher, `goa config` CLI, and `/config:reload`), flash
`Config corrected in memory, file unchanged: <Heal.Describe()>` at startup
(exact `Heal.Describe()` layout: `<Key> in <Source>: <Bad> is invalid — <Reason>; <fix>`,
where `<Bad>` and non-empty `<Fixed>` are `strconv.Quote` double-quoted or `(empty)`
when empty, and `<fix>` is `loaded as "<Fixed>"` when `Fixed != ""` else
`override dropped, goa derives the value automatically`), and offer the closed
`"Repair configuration files?"` selector with row 0 `"Yes — write corrected values (backup kept)"`
(writes `.bak-<timestamp>` backups via `RepairLayerFile`) and row 1 `"No — leave the files; I'll fix them"`
(or Esc: files byte-identical, no `.bak`, corrections kept in memory and re-asked
next start). If structural team errors still fail validation after field heals,
`recoverInvalidTeamsOnly` drops **only** the failing team definitions in memory
(and clears a dangling `teams.active`) rather than falling back to embedded
defaults that would lose your `models`/`providers`.

### Scrollback budget (`tui.max_scrollback_lines`)

`tui.max_scrollback_lines` is an `*int` (`yaml:"max_scrollback_lines,omitempty"`):
embedded default `50000` (`default.yaml`), explicit `0` = unlimited scrollback
lines kept in memory, and `nil` (unset) or a negative value resolves to `50000`
(`TUIConfig.EffectiveMaxScrollbackLines()`). It is settable like any scalar leaf:

- `/config:set tui.max_scrollback_lines 25000`
- `goa config set tui.max_scrollback_lines 25000`
- YAML `tui: {max_scrollback_lines: 25000}` in a layer file.

It persists to the default **home** layer `<home>/.goa/config.yaml` (or the
highest layer `local > project > home` whose YAML already defines that leaf).
Because `chat.SetMaxScrollbackLines(cfg.TUI.EffectiveMaxScrollbackLines())` runs
only during TUI construction at startup (`internal/app/tui.go`), changing the key
applies to the **next TUI start** — a running TUI keeps its current scrollback cap
until restarted. Explicit `0` on a higher layer overrides a lower non-zero value
(pointer merge).

### SSH host field reference

For machine-wide SSH access, add each entry under `tools.ssh.hosts` in the
global `~/.goa/config.yaml`. Every `ssh_bash` host needs this entry, even when
a skill passes an inline `init` recipe: inline steps can override the recipe
for a new connection, but cannot define the host, user, address, or
credentials. Append to an existing `hosts` list instead of replacing its other
entries. Since configuration slices are replaced rather than merged, a
project/local `tools.ssh.hosts` value also replaces the global list.

After adding or changing SSH hosts, **restart Goa** before calling `ssh_bash`;
the running process does not hot-reload its SSH host set. Use
`{"action":"sessions"}` after restart to verify that the host is configured.

Each entry under `tools.ssh.hosts` accepts:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `id` | string | (required) | Host ID used as `host_id` in `ssh_bash` calls |
| `host` | string | (required) | Hostname or IP |
| `port` | int | 22 | SSH port |
| `user` | string | local `$USER` | Login name |
| `key_file` | path | none | Private key for publickey auth |
| `agent_auth` | bool | true | Use ssh-agent (`SSH_AUTH_SOCK`) when available |
| `password_env` | string | none | Name of the env var holding the password (read at connect time) |
| `password_command` | string | none | Command that prints the password on stdout (e.g. a keychain lookup); used only when `password_env` is empty |
| `known_hosts` | path | `~/.ssh/known_hosts` | Host-key verification file |
| `host_key_policy` | string | `strict` | `strict` (must match known_hosts), `accept-new` (record an unknown key once, still reject a CHANGED key), `insecure` (no verification — throwaway hosts only) |
| `term` | string | `xterm-256color` | TERM requested for the remote pty |
| `init_timeout_seconds` | int | 30 | Per-step `expect` wait during the login recipe |
| `init` | list | none | Login recipe: expect/send steps run ONCE per connection (see below) |

Each `init` step:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `expect` | regex | (required) | RE2 pattern awaited in session output |
| `send` | string | empty (pure drain) | Bytes sent on match; `${password}`, `${user}`, `${host}`, `${port}` substituted, `\n` `\r` `\t` `\\` decoded |
| `timeout_seconds` | int | `init_timeout_seconds` | Bound on this step's `expect` wait |
| `optional` | bool | false | Continue when `expect` never appears instead of failing the connect |

**Worked example — global segfault.net setup** (a press-key → 60 s wait gate;
this recipe is Goa's live integration-test target). Add this to
`~/.goa/config.yaml`:

```yaml
# ~/.goa/config.yaml
tools:
  ssh:
    hosts:
      - id: segfault
        host: segfault.net
        user: root
        # segfault.net's password is documented as public, so this
        # self-contained command is suitable for this host only:
        password_command: "printf %s segfault"
        # For a private host, use a secret environment variable instead:
        # password_env: SEGFAULT_SSH_PASSWORD
        # Export it in Goa's environment before starting Goa:
        # export SEGFAULT_SSH_PASSWORD='...'
        host_key_policy: accept-new           # throwaway host: record key once, still reject a changed one
        init:
          - expect: "Press ENTER to continue\\.\\.\\."
            send: "\\n"
          - expect: "Press ENTER to continue\\.\\.\\."
            send: "\\n"
            optional: true                    # some runs ask twice
          - expect: "Continuing in \\d+ sec"
            optional: true                    # confirms the countdown started
          - expect: "Continuing in 1 sec"
            timeout_seconds: 100              # outlast the 60 s countdown
```

With that entry the agent never needs to repeat the recipe. After restarting
Goa, verify configuration, connect, prove session reuse, and clean up:

```json
{"action":"sessions"}
{"action":"connect","host_id":"segfault"}
{"action":"run","host_id":"segfault","command":"hostname && id","timeout":60}
{"action":"close","host_id":"segfault"}
```

The `run` result must say `Session: reused`, because `connect` already paid the
login gate. The first connection takes over a minute; do not abort and restart
it. A skill may instead pass the recipe inline as `init` on the first connection,
but the `tools.ssh.hosts` entry is still mandatory — see "Authoring an ssh_bash
skill" in SKILLS.

### Idle Summarize After a Stop or During a Long Tool Wait

`context_compression.idle_summarize` runs the explicit `/compact:summarize`
path once after a completed turn remains idle, and also while an in-flight
tool batch stays running longer than the delay. The default delay is 240
seconds, and the default minimum projected context occupancy is 10%. Set
`delay_seconds: 0` to disable the feature, or `trigger_percent: 0` to permit
any non-empty history.

Both settings can be overridden independently for a configured model:

```yaml
context_compression:
  per_model:
    my-model-id:                 # Must match models[].id
      idle_summarize:
        trigger_percent: 25
        delay_seconds: 60
```

Absent per-model fields inherit the global values. Explicit
`delay_seconds: 0` disables idle summarization only for that model; explicit
`trigger_percent: 0` means any non-empty history, not inheritance. Compression
enablement is still resolved per model and gates the timer. The same settings
are available under `/config → Compression → Per-model overrides`,
including **inherit (clear)** choices, or through `/config:set`:

```text
/config:set context_compression.per_model.my-model-id.idle_summarize.trigger_percent 25
/config:set context_compression.per_model.my-model-id.idle_summarize.delay_seconds 0
```

Starting an exchange, stopping the agent, or clearing/restoring history
cancels and invalidates pending work. Completion does not rearm until a later
exchange stops. A new exchange cancels an in-flight summarize and waits for the
provider to unwind before appending history. A completed checkpoint advances
the provider cache generation, so the next request uses the compressed context
under a fresh cache identity.

When `delay_seconds` arrives during an **in-flight tool call or user-question
wait** (for example `ask_user_question` waiting on the user, a permission
prompt, or a slow command), the timer fires in tool-wait mode instead:

- It summarizes only the conversation **before** the open tool call
  (`history[:toolRoundStartIdx]`) on an unmodified snapshot, subject to the
  same `trigger_percent` gate. Live history is not mutated while the summarize
  request is in flight (if that input overflows the context window, a local
  copy is shrunk chain-safe and retried once).
- On landing, the checkpoint user message replaces the pre-tool history and
  the pending tool call request is appended verbatim right after the
  checkpoint; when the batch finishes, tool results/replies follow it in
  protocol order. The tool call request/reply are never fed through the
  summarizer or dropped, so tool_call/tool_result pairing and exact tool
  output survive.
- This order avoids a post-TTL cache miss: at `delay_seconds` (default 240s,
  before typical 5m provider cache TTL expiry) the summarize request replays
  the exact pre-tool prefix that is still warm in the provider cache. When the
  user answer or tool result finally arrives — often past TTL — the next model
  request carries only the compact checkpoint plus the verbatim tool call
  request/reply instead of re-sending the whole expired transcript as fresh
  uncached input.
- Any still-running tool-wait summarize is cancelled and drained before tool
  results are appended or the next conversation stream opens; generation and
  open-round tail guards discard stale landings. Failure notices are parked
  and delivered after tool results, never between tool calls and results.
  Landing bumps the cache generation (fresh `SessionID`/cache identity) and
  records the preserved tail on the compaction transaction
  (`CompactionTx.Tail`, `ShadowedStart=0`) so session replay matches live
  context.

### Per-Model Thinking-Level Remap (`thinking_level_native_map`)

`thinking_level` is strict-canonical: it accepts only Goa's six levels
(`off | minimal | low | medium | high | xhigh`). Provider-native values such as
`max` are rejected at validation. When a model expects a native value outside
the canonical set — always-thinking or level-restricted models like opencode's
`x-preview-f-free` (which accepts only `low | high | max` and HTTP-400s on
anything else) — remap per model with `thinking_level_native_map`:

```yaml
models:
- id: x-preview-f-free
  provider: opencode
  model: x-preview-f-free
  thinking_level: xhigh            # canonical level you pick in the UI
  thinking_level_native_map:       # what actually goes on the wire
    xhigh: max                     # xhigh -> "max" (the value the model accepts)
```

Each entry maps one canonical level (key) to the provider-native string sent on
the wire (value). The merge is **per key**: a listed level overrides the
corresponding entry of the built-in variant profile's map (e.g. kimi-code maps
every level to `max`; listing `high: high` sends `high` for that level), while
levels you do not list keep the profile's mapping. Profiles without a map
(e.g. opencode) get the listed entries verbatim. With no map, the canonical
level is sent unchanged.

When you add a custom model through the TUI (`/model add` or the `/config`
model manager), Goa auto-creates this entry seeded with the model's current
effective mapping (or the identity map when the profile defines none), so the
knob is visible and you only edit the values the model actually accepts.

## Orchestrator and named templates

An orchestration run uses one of three topologies:

- **`hub`** — drives the request-receiving coordinator role (`entry_role`:
  template `entry_role` → `orchestrator.defaults.entry_role` → `"orchestrator"`,
  resolved via `ResolveEntryRole`) in one persistent conversation with
  `delegate`/`rework` and `ask_user` tools, read-only default tools, and the
  six-stage hub workflow + `STATUS:` handoff contract. Falls back to fanout over
  managed roles when the resolved coordinator role is absent from `roles`.
- **`fanout`** — runs every *managed* role (every role other than the reserved
  `orchestrator` role and coordinator role) once in parallel against the objective.
- **`pipeline`** — runs managed roles sequentially in **lexicographically sorted
  role-name order** (not YAML or map insertion order), feeding each role's last
  message plus the original objective to the next stage. For non-hub topologies
  the coordinator role is fixed to `"orchestrator"` (`entry_role` selects the hub
  coordinator only).

Legacy `orchestrator.roles` merges per role name across layers. `orchestrator.roles`
are only used by **legacy** runs (picker choice `Legacy roles / active model`, or
noninteractive new runs with no explicit template and no `default_template`). When
a legacy run finds `orchestrator.roles` empty and `active_model` set, Goa synthesizes
`orchestrator`, `coder`, and `reviewer` roles on `active_model` and flashes a notice.

### Layer merge rules for `orchestrator`

Orchestrator file layers merge via `Config.DeepMerge` → `mergeOrchestrator`
(`config/config_merge.go`):

| Key | Merge rule across cascade layers |
|---|---|
| `roles` | Per role name: higher layer overrides individual role entries (a role entry from a higher layer replaces that role's whole struct in the map). |
| `templates` | **Per template ID, whole-template replacement**: a higher layer defining `templates.<id>` replaces the entire template (its `topology` and all its `roles`) for that `<id>`; other template IDs are preserved. Role maps *inside* a template are not deep-merged across layers. |
| `default_template` | Adopted from a higher layer only when **non-empty**. `default_template: ""` in project/local YAML does **not** clear an inherited home default — clear it on the layer that set it (or use `/config → Orchestrator → Templates → Default template → (none)` and clear higher-layer overrides). |
| `pool.max_total_agents` | Non-zero value overrides inherited value. Embedded default `8`. Pool logic treats `0` as unlimited, but merge ignores `0`, so `0` in a higher layer keeps the inherited non-zero cap. |
| `pool.max_agents_per_model` | Merged per model key when non-nil in the higher layer (each cap must be `>= 1`). |
| `defaults.topology`, `defaults.entry_role`, `defaults.run_timeout`, `defaults.activity_timeout` | Non-empty value overrides inherited value. Embedded defaults: `topology: hub`, `entry_role` unset (resolves to `orchestrator`), `run_timeout: "10m"` (`1h` fallback if empty/unparseable/non-positive), `activity_timeout` unset (`2m` fallback if empty/unparseable/non-positive). |
| `defaults.idle_summarize_seconds` | `*int` pointer merged by deep copy: non-nil value in a higher layer overrides inherited value **including explicit `0`** (`0` disables orchestration idle summarize; unlike `*string` timeouts, `0` is meaningful here). Unset (`nil`) leaves inherited value, then falls back to explicit `context_compression.idle_summarize.delay_seconds` or `300` at run time. Must be `>= 0` (negative fails `Config.Validate()`). |
| `retention` | **Merged per explicitly stated YAML key** (`mergeOrchestratorRetention` via `UnmarshalYAML` flags `enabledSet`/`daysSet`): a higher layer's `enabled:` overrides `Enabled` (including explicit `false`) and `days:` overrides `Days` (including explicit `0`) independently; omitted keys inherit the lower layer's value (embedded default `enabled: true, days: 7`). `Config.Validate()` requires `days >= 0`. `enabled: false` or `days: 0` disables cleanup (keep runs forever); when `enabled && days > 0`, finished runs with `UpdatedAt` older than `days` are pruned at startup and every 60 minutes. The cleanup goroutine reads the **boot** config snapshot `s.cfg.Orchestrator.Retention`, so retention changes written by `/config:set` or reloaded from YAML take effect for pruning after **restart** (though the live config snapshot and YAML update immediately). |

**Pool limits, retention, and run/activity timeouts are global `orchestrator`
settings, never template-scoped.** A template carries `topology`, optional
`entry_role` (its run `defaults.entry_role`), and `roles` (global
`idle_summarize_seconds` also applies to every role in the run — see below).

### Template IDs, role bindings, and validation

- **Template IDs**: map keys under `orchestrator.templates` validated by
  `config.ValidateOrchestratorTemplateID` (shared by YAML `Config.Validate()`,
  draft/wizard saves, and `/orchestrate` command parsing):
  - **1–64 runes** (Unicode code points, not bytes).
  - **No leading or trailing whitespace** (`strings.TrimSpace(id) == id`).
  - **First rune is a Unicode letter or digit** (`unicode.IsLetter` / `unicode.IsDigit`).
  - **Remaining runes** must be a Unicode letter, Unicode digit, ASCII space
    (`' '`), `.`, `_`, or `-`. Only plain ASCII space is allowed internally —
    tabs and other Unicode whitespace are rejected.
  - **Case-sensitive** as map keys (`My orchestrator` and `my orchestrator` are
    distinct IDs; there is no canonical case folding for template IDs — unlike
    role names, which are canonicalized to lowercase).
  - Valid examples: `default`, `review-hub`, `build_review.v2`, `My orchestrator`,
    `Équipe QA`, `2nd pass`. Quote YAML keys containing spaces (`"My orchestrator":`)
    or write them bare (`My orchestrator:` — both are valid YAML mapping keys).
  - Rejected: empty or >64-rune strings, leading/trailing spaces, leading `.` or
    `-` or space, tabs, and any other punctuation (`:`, `/`, `\`, `=`, `,`, `$`,
    etc.). On the command line `,` also starts the trailing `key=value` option
    list after the ID.
- **`default_template`**: optional; when non-empty it must name an ID present in
  effective templates (`orchestrator.templates` plus built-in `"default"` unless
  user-overridden — so `default_template: "default"` is valid). It is used as the
  default for noninteractive new runs without an explicit template and is marked
  `(default)` + initially highlighted in the interactive picker (when unset,
  built-in `"default"` is initially highlighted).
- **Role names**: case-insensitive — `Config.Validate()` rejects two keys that
  differ only in case (`Executor` and `executor`) via `DuplicateOrchestratorRoleName`,
  and run-time/template boundaries canonicalize keys to lowercase
  (`NormalizeOrchestratorRoles` in `orchestrator_adapter.go` and
  `core/orchestrator`). `mergeOrchestratorRoles` and YAML maps store keys verbatim
  as written, so write lowercase role keys (e.g. `coder`) in YAML and `/config:set`.
  Non-empty, trimmed, no whitespace or control characters, and none of `:`, `/`, `\`.
  Arbitrary custom role names (not only `orchestrator`/`coder`/`reviewer`) are
  allowed as long as each role sets a valid `model` (`"main"` or `models[].id`).
- **Global `orchestrator.roles` `model` and `provider` validation**: in
  `orchestrator.roles` (unlike template roles), `model` must be non-empty and
  either `main` or in `models[].id` when `models` is non-empty (`validateRoles`),
  while `provider` is **not** cross-checked against `providers[].id` by
  `Config.Validate()` — a non-empty `role.provider` is used verbatim first by
  `resolveRoleProvider`, so set it to a real `providers[].id` (template roles
  additionally enforce provider/model consistency via
  `ValidateOrchestratorTemplate`).
  Templates are validated after normalization too, so capitalized roles like
  `Orchestrator`/`Executor` run proper hub coordination rather than falling back
  to fanout.
- **Required bindings in templates**:
  - `model` must be non-empty and either name a `models[].id` in the configured
    catalog OR be the sentinel `"main"` (`config.ModelMain`). Other than `main`,
    `model` is never filled from `active_model` during template resolution.
  - For non-`main` models, `provider` must be set, exist in configured providers,
    and match the model's provider (`models[].provider`) when the model declares
    one. For `model: main`, `provider` is optional: when set it must exist in
    `providers:`; when omitted it resolves at run start to the catalog provider
    of `active_model` (`models[active_model].provider`) or else `active_provider`.
    `model: main` resolves to `active_model` on a **cloned** run configuration
    only — it never rewrites `active_model`, `active_provider`, or persisted
    template roles, is skipped by startup dangling-model healing and
    `ClearModelReferences`, and fails with an explicit error if `active_model` is
    empty. Provider+model are always selected together on a single
    `Model & provider` row in both global and template role detail (no separate
    free-text `Provider` row). The `Role model (<name>):` picker offers
    `main (same as default — active session model)` first, then configured
    catalog models (provider resolved from `models[].provider`), then
    `— other model —` (browse a provider's model list or enter a model string).
    Every choice passes `resolveCatalogRoleModel`, which requires `main` or a
    `models[].id` present in `models:`: an unconfigured model ID flashes an
    error (`Model "..." is not configured. Add it under /config → Models first;
    role was not changed.`) and leaves the role unchanged. Role editors never
    auto-add unknown models to `models:`.
  - `fanout` and `pipeline` templates must define at least one role other than
    `orchestrator`.
  - `topology` on a template is required and must be lowercase `hub`, `fanout`, or
    `pipeline`.
- **Built-in `default` template**: `BuiltinOrchestratorTemplate()` is a hub
  template with `entry_role: "orchestrator"` and three roles (`orchestrator`,
  `executor`, `reviewer`), each `model: main` with its own adapted role `prompt`
  (coordinator delegates to executor then reviewer, loops via rework on
  `STATUS: ISSUES`, reports only verified completion or `STATUS: BLOCKED`;
  executor implements, runs checks, reports exact files/commands; reviewer
  inspects read-only and reports `STATUS: PASS`/`APPROVE` or `STATUS: ISSUES`/
  `CHANGES_REQUESTED`) and reviewer `allowed_tools` restricted to
  `[read, grep, glob, search, lsp, smartsearch, webfetch]`. It is included in
  `EffectiveOrchestratorTemplates` (deep-cloned; `oCfg.Templates` is never
  mutated) unless the user defines `orchestrator.templates.default`, which
  overrides it. Built-in `default` is non-deletable in pickers until user-owned;
  deleting a user `default` override restores the built-in.
- **Optional role fields**: `thinking_level` (`off`, `minimal`, `low`, `medium`,
  `high`, `xhigh`, or omitted/`""` to inherit — exact chain below); `provider`
  (provider ID override); `allowed_tools` (tool allowlist — see coordinator
  default tools below); `context_window` and `max_tokens` (`>= 0`, `0` = default);
  `prompt` (inline role instructions — "a role = a prompt" — honored for **both
  coordinator and specialist roles**).
- **Orchestrator role `model`, `provider`, and `thinking_level` runtime chains**:
  - `model`: `orchestrator.roles.<role>.model` (`"main"` → session `active_model`
    at run start on a **cloned** run config, never rewriting `active_model`;
    otherwise a `models[].id`). Whole-role YAML merge applies per role name, so a
    higher YAML layer redefining `roles.coder` with only `model:` resets
    `thinking_level`/`provider`/`allowed_tools` to zero values on reload — while
    `/config:set orchestrator.roles.coder.<field>` writes the **complete** candidate
    role entry to the highest layer defining `orchestrator.roles.<role>` (else home),
    preserving siblings. Note role leaves for a **brand-new** role name require
    setting a whole role object first (e.g.
    `/config:set orchestrator.roles.tester '{"model":"m","thinking_level":"low"}'`)
    or writing complete `roles.<name>` YAML because `Validate` rejects a role with
    missing `model`.
  - `provider` (`resolveRoleProvider` → `cfg.ResolveProviderPrecedence` on live
    config when the role handle is created): `role.provider` (non-empty, verbatim)
    → `ProviderForModel(role.model)` (provider of model matching `models[].id`
    then `models[].model` in live `models`) → live `active_provider`.
  - `thinking_level`: `orchestrator.roles.<role>.thinking_level` (becomes the
    pool target `agentConfig.ReasoningEffort`) → when `""`, pool `resolveTargetEffort`
    applies `ThinkingLevelForModel(streamModelID)` =
    `models[streamModelID].thinking_level` (by `models[].id`) → `thinking_levels.default`
    → passed to `BuildStreamOptionsFor` as role thinking (if still `""`, model's
    own `thinking_level` / provider default applies — **no forced `"medium"`**).
    Orchestrator role thinking **does not** consult `thinking_levels.coder` or
    other `thinking_levels.<role>` keys (those apply to pool managed roles and
    `agent`/`agent_swarm`/`delegate_to` tool bindings).
  - **In-flight vs new runs and hot reload**: a running orchestrator `Runtime`
    keeps its per-run resolved role config (`oCfg` model/prompt/thinking snapshot)
    for that run; **new** runs resolve roles from the live config snapshot
    (provider lookup also reads live config at handle creation). In an
    interactive TUI, `orchestrator.*` edits in YAML are picked up by the config
    watcher or `/config:reload` without restarting Goa (headless/non-watching
    sessions need `/config:reload` via `goa` tool where applicable or restart).
    Programmatic configuration recipes (outside a source checkout) are in
    [Model self-service configuration](#model-self-service-configuration) and
    `goa://CONFIGURATION`.
- **Role prompt presets (UI)**: choosing `Instructions / prompt` on global role
  detail (`/config → Orchestrator → Roles` → role) or template role detail — or
  reaching the prompt step of an add-role flow — opens `Role prompt (<role>):`
  (`pickRolePromptPreset` in `core/commands/orchestrator_role_presets.go`).
  It offers three prepopulated presets rendered for the **actual role name**
  (`{{.Role}}`) followed by prompt-management choices:
  - `orchestration` (preset key `orchestrator`): coordinator workflow ownership
    (intake/plan, delegate implementation to `executor` or matching specialist,
    send to `reviewer`, bounded rework on `STATUS: ISSUES`, verified synthesis
    or `STATUS: BLOCKED`) combined with the built-in default orchestrator role
    prompt (`{{.BasePrompt}}` from `BuiltinOrchestratorTemplate().Roles["orchestrator"].Prompt`).
  - `reviewer` (preset key `reviewer`): independent read-only review, built-in
    default reviewer prompt (`BasePrompt`), the `When reviewing:` checklist
    section extracted from the embedded `reviewer` mode body
    (`prompts.LoadModeBody("reviewer")`), and explicit mapping to `STATUS: PASS`
    (`APPROVE`) vs `STATUS: ISSUES` (`CHANGES_REQUESTED`).
  - `executor` (preset key `executor`): implementation specialist, built-in
    default executor prompt (`BasePrompt`), and an adapted coding posture from
    the embedded `coding-posture` mode (`Priority:` section via
    `prompts.LoadModeBody("coding-posture")`) with instructions to pick and
    briefly report the risk posture in `Summary` rather than pausing for
    interactive confirmation.
  - Management options after the presets: `Keep current prompt` (shown only
    when the current prompt is non-empty; emits current text unchanged),
    `Custom prompt…` (opens `Custom role prompt (<role>):` input seeded from
    the current prompt or the role's default preset — executor preset when
    the role name has no default preset), and `(no extra prompt)` (sets inline
    `role.prompt` to `""` so the built-in role focus and workflow prompt apply
    without extra instructions).
  - Preset templates are embedded at `prompts/orchestrate/preset_<key>.md`
    (`preset_orchestrator.md`, `preset_reviewer.md`, `preset_executor.md`) and
    can be overridden by `<prompts.dir>/orchestrate/preset_<key>.md` when
    `prompts.dir` is set (`LoadOrchestratePrompt`). Reused `coding-posture` and
    `reviewer` mode sections intentionally come from **embedded defaults only**
    (`prompts.LoadModeBody`) so preset output stays deterministic.
  - Choosing a preset stores its rendered string into inline `role.prompt` —
    it becomes ordinary inline prompt text (no live preset reference), so the
    **Role prompt precedence** rules below apply unchanged. When a preset is
    chosen during an add-role flow (`presetKey != ""`) and `allowed_tools` is
    still empty, `rolePresetSuggestedTools` fills built-in read-only reviewer
    `allowed_tools` for the `reviewer` preset and leaves `nil` (pool defaults)
    for `orchestrator`/`executor`. Initial highlight in the preset selector:
    exact match to a rendered preset → that preset; otherwise non-empty
    current prompt → `Keep current prompt`; empty current prompt →
    `defaultPresetKeyForRole` (`orchestrator`/`coordinator`/`lead` →
    `orchestrator`, `reviewer`/`review` → `reviewer`,
    `executor`/`coder`/`developer` → `executor`) or `Custom prompt…` when the
    role name has no default preset.
- **Role prompt precedence**: inline `role.prompt` (non-empty) wins over the role
  prompt file `<promptDir>/orchestrate/roles/<role>.md` (`promptDir` =
  `prompts.dir` if non-empty, else `<project>/.goa/prompts`; `<role>` is the
  canonical lowercase role name; `..` or path separators rejected). When
  neither is set, `roleInstructions` is empty:
  - **Coordinator** (`orchestratorSystemPrompt`): system prompt renders
    `orchestrate/hub_orchestrator.md` (workflow stages, `STATUS:` handoff
    contract, tool rules, specialist roster `{{.Roles}}`) with the resolved role
    instructions in `{{.Instructions}}` — and appends instructions explicitly if
    a user's `hub_orchestrator.md` override omits `{{.Instructions}}` — followed
    by base context (`<tool_usage>`, `<project_context>` from `AGENTS.md` /
    context files, `<workspace_scope>`). Computed once at agent creation, so the
    system prompt is byte-identical across turns.
  - **Specialists** (`specialistSystemPrompt`): system prompt renders
    `orchestrate/hub_specialist.md` with built-in role focus `defaultRoleFocus(role)`
    (`{{.RoleFocus}}`) and the handoff contract followed by `{{.Instructions}}`
    (the resolved inline/file instructions, last in the template), followed by
    base context. Coordinator `prompt` never leaks into `hub_specialist.md` and
    specialist prompts never replace the coordinator's instructions.
- **Coordinator vs specialist tool policy**: for the hub coordinator
  (`isCoordinator` true, i.e. canonical role equals `coordinatorRole()` —
  `ResolveEntryRole` for hub, `"orchestrator"` otherwise), omitted
  `allowed_tools` resolves to the read-only pool intersection (`glob`, `grep`,
  `lsp`, `read`, `read_media_file`, `search`, `smartsearch`, `webfetch` present in
  pool tools) with `ExactAllowedTools: true`, plus `delegate`, `rework`, and
  `ask_user` attached only to the coordinator handle. `bash`/`edit`/`write` are
  excluded unless explicitly listed in `allowed_tools`; a non-empty explicit
  `allowed_tools` is honored verbatim (`ExactAllowedTools` ensures an explicit
  allowlist is not widened to all pool tools). Specialists keep pool tools by
  default (`allowed_tools` empty/nil) and never receive `delegate`/`rework`.
  `delegate`'s available role list (`delegateRoles`) excludes the coordinator
  role, sorted deterministically, with role summaries from `roleDescription`
  (first line of role prompt when present).
- **Env overrides**: scalar leaves follow the `GOA_` reflection walk:
  `GOA_ORCHESTRATOR_DEFAULT_TEMPLATE`, `GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY`,
  `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE`, `GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT`,
  `GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT`, and
  `GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS`. Map fields (`orchestrator.templates`
  and `orchestrator.roles`) are **not** settable through `GOA_*` env vars.

### Startup load vs run-time/draft validation

Two stages apply different rules — do not conflate them:

1. **Config cascade load** (`Load` / `/config:reload`):
   - Unparseable YAML files are **dropped** as layers (`ignoring invalid config ...`
     warning) and the remaining layers merge onto embedded defaults.
   - Layers merge first, then env interpolation, `GOA_*` env and CLI overrides,
     migrations, and **dangling-model healing** (`sanitizeDanglingModelRefs`):
     when `models:` is non-empty, any legacy or template role `model` (other than
     `"main"`) naming an ID absent from `models:` is rebound to `active_model`
     (if in `models:`, else `models[0].id`) with a warning, and per-model pool caps
     for deleted models are dropped. `role.provider` is **not** rewritten by this
     heal, and `"main"` is skipped by both `sanitizeDanglingModelRefs` and
     `ClearModelReferences`.
   - `Config.Validate()` then runs on the merged result. It checks
     `default_template` existence in effective templates, template ID grammar,
     non-empty/lowercase `topology`, non-empty roles, duplicate case-insensitive
     role names, `idle_summarize_seconds >= 0`, `model` presence in a non-empty
     `models:` catalog (or `"main"`), `context_window`/`max_tokens >= 0`, and
     `thinking_level` vocabulary (for non-`main` models; it does not require
     template role `provider` or check provider/model match on non-`main` roles —
     `ValidateOrchestratorTemplate` checks non-`main` provider match). If
     `Validate()` fails, `LoadWithReport` starts on **embedded defaults** (plus
     env/CLI overrides, without home/project/local file layers) with
     `UsedDefaults` and `FallbackErr` set in the load report so the UI can report
     the failure and offer repair; config files on disk are left untouched until
     repaired.
 2. **Draft save / CRUD and run-time template resolution** (stricter):
    - Saving a template in `/config` or the wizard calls
      `ValidateOrchestratorTemplatesForUse` / `ValidateOrchestratorTemplate`,
      which validate non-`main` role `provider` (set, known, matching model) and
      `entry_role` binding (when non-empty, must match a role in the template
      case-insensitively) and validate the whole candidate atomically before
      writing. A failed validation or failed write leaves the live template
      unchanged.
    - Starting a template run validates the selected template (strict
      `ValidateOrchestratorTemplate` when `providers:` is non-empty; structural
      validation otherwise, still requiring non-empty `model`, valid topology,
      valid `entry_role`, and managed roles for fanout/pipeline) **before**
      resolving `model: main` to `active_model`. Unknown explicit template IDs
      fail listing sorted available IDs from effective templates. Explicit
      non-`main` role models never fall back to `active_model`; only `model: main`
      intentionally binds to the active session model on the run's cloned config.

### Selecting templates and editing them in UI

Selection uses `/orchestrate` **colon syntax** (the router splits on `:`):

- `/orchestrate:template:<id>` or `/orchestrate:new:template:<id>` or
  `/orchestrate:new:template=<id>,objective=<text>`
- Space-before-colon literal marker forms: `/orchestrate :template:<id>`,
  `/orchestrate new :template:<id>`, `/orchestrate new template:<id>`.
- Free-form IDs containing spaces work in the colon and `key=value` forms because
  the slash router only splits on `:` (and the first space before `:`):
  `/orchestrate:template:My orchestrator`,
  `/orchestrate:template:My orchestrator,topology=fanout`,
  `/orchestrate:template=My orchestrator`,
  `/orchestrate:new:template=My orchestrator,topology=pipeline`, and
  `/orchestrate::template:My orchestrator`. Avoid spaces-only subcommand forms
  like `/orchestrate new template My orchestrator` (without a `:` after
  `/orchestrate`, `splitColonHead` leaves the line unrouted by the slash router).
  Explicit subcommand `:` form `/orchestrate:new:template:My orchestrator` is also
  verified. Template argument parser `parseOrchestrateInput` additionally accepts
  bare token pairs (`[]string{"template", "My orchestrator"}` or
  `[]string{"new", "template=My orchestrator"}`) when invoked programmatically.

Interactive hosts (native TUI and WebUI) start **bare** `/orchestrate` (or
`/orchestrator`) in the **direct flow**: `Orchestration template:` picker →
`Objective` input prompt → run (no intermediate action menu). Management lives
under `/orchestrate:manage` (`Orchestrate manage:` menu: `new`, `templates`,
`roles`, `request role (entry_role)`, `resume`, `list`, `delete`, `browser`,
`steer` — all `NonDeletable` and `PreserveOrder`; `Esc` from a config page opened
from there returns to `Orchestrate manage:`). Space-only `/orchestrate manage` is
not routed by the colon-only slash router; use `/orchestrate:manage` (aliases
`/orch:manage`, `/orchestrator:manage` work too).

Tab completions under `/orchestrate` emit **only** clean `template:<id>` (or
`new:template:<id>` under `new:`) and clean subcommand values — never `::`
double colons and never `"select an orchestration template"` placeholder rows —
from effective templates (including built-in `"default"`), matched
**case-insensitively** against the typed prefix. Parser legacy forms above
remain accepted.

Completion works **across spaces inside template IDs**: typing
`/orchestrate:template:My ` keeps the completion popup open with the full
slash-line prefix (`/orchestrate:template:My `), typing `orche` narrows to
matching IDs, and `Tab` replaces the full template prefix once with
`/orchestrate:template:My orchestrator` (no duplicated `template:` fragments).
The editor adopts the whole slash line up to the cursor as the completion
prefix only when its command completer returns a candidate starting with that
whole line (case-insensitive; `completionPrefix()` in `tui/editor_completion.go`).
Because `/orchestrate` argument completions only propose `template:<id>` /
`new:template:<id>` values, objective text such as
`/orchestrate:new:objective=Fix race condition` gets no full-line match and
still uses last-word completion (`condition`).

Noninteractive invocations without picker callbacks use `default_template`
when set (checked against effective templates, so `default_template: "default"`
resolves the built-in template). Without `default_template`, they fall back to
legacy `roles` **only** when the user `orchestrator.templates` map is empty
(built-in `default` lives only in effective templates and is not auto-chosen
noninteractively — set `default_template: "default"` to select it), and fail
explicitly listing sorted user template IDs when user `orchestrator.templates`
is non-empty without `default_template`. `goa --orchestrate <run-id>` only
**resumes** a persisted run headless.

Manage templates in `/config → Orchestrator → Templates` (`Orchestrator
templates:` list), in `/orchestrate:manage` (`templates` / `roles` / `entry_role`),
or via `+` / `+ New template` in the `/orchestrate` picker. Template lists and
the `/orchestrate` template picker support `+`/`-` when the search filter is
empty; template detail pages expose an explicit `Delete template` row for
user-owned templates and mark all their rows `NonDeletable`:

- `+` (or `+ New template`) opens the creation wizard (roles-first — below).
- `-` or `Delete` on a user template row asks `Delete template <id>?` (default
  `no`). Confirming deletes via `deleteOrchestratorTemplateByID` (or list delete
  helper in `/config`), which atomically clears `default_template` in the same
  write when deleting the default template, and reopens the picker/list (in
  `/config`, list-page deletes re-render the list directly so `Esc` still
  returns to `Orchestrator settings:`).
- Non-deletable rows (`NonDeletable: true`) — `Legacy roles / active model`,
  `+ New template`, `Default template`, built-in non-overridden `default`,
  template detail action/role rows, `Default template:` selector rows, and
  `/orchestrate:manage` rows — consume `-` and `Delete` without emitting or
  closing. When no row is deletable, the Selector footer hides the `- delete`
  hint.

Template list, detail, `Default template:`, and `customized` wizard:

- `/config → Orchestrator → Templates` opens `Orchestrator templates:` with
  effective template IDs in lexicographic order (`PreserveOrder: true`): current
  `default_template` is labelled `<id> (default)`, built-in non-overridden
  `default` is labelled `default (built-in)` and is `NonDeletable: true` (when
  `default_template` is also `"default"` and still non-overridden, the label
  becomes `default (default) (built-in)`). Descriptions
  show `<topology> · <N> role(s)`. Action rows `+ New template` and
  `Default template` (description = current default or `(none)`) are
  `NonDeletable: true`.
- Selecting `Default template` on that list calls `m.open(m.openOrchestratorDefaultTemplate)`
  and opens `Default template:`:
  - Rows (all `NonDeletable: true`, in order): every effective template ID sorted
    lexicographically, then **`customized`**, then **`(none)`**. Current row is
    `default_template` when present in effective templates, otherwise `(none)`.
  - Selecting an existing ID or `(none)` calls `setDefaultOrchestratorTemplateByID`
    (one validated home-config write setting or clearing `default_template`),
    flashes on success, and calls `m.back()` (returns to `Orchestrator templates:`
    when opened from the list). On failure it flashes and reopens `Default template:`.
  - Selecting `customized` (`:customized`) opens the **customized model wizard**
    (`m.openDefaultModelsWizard()` in `core/commands/orchestrator_default_models_wizard.go`)
    without pushing an extra history entry.
- **Customized model wizard (`Default template` → `customized`)**:
  - **Base template**: uses `orchestrator.default_template` when non-empty and
    present in effective templates, otherwise built-in `default` (`<baseID>`).
    It edits a deep-copied `templateDraft` of that template and **never** changes
    `active_model` or `active_provider`.
  - **Bindings page** `Customize models (<baseID>):` lists roles sorted by name
    (`Value` `role:<name>`) with description `<binding> · <level>` (`level` is
    `thinking_level` or `default` when empty), all `NonDeletable: true`, followed
    by:
    - `same as default for all roles` — sets every draft role's `Model` to `main`
      and clears its `Provider` override (`""`) in the draft, then re-renders.
    - `Review & save…` — opens the review page.
    - `Cancel` — discards the draft and returns to `Default template:` (Esc does
      the same; `m.history` is left unchanged so `Esc` on `Default template:`
      still backs out to its original caller).
  - **Per-role edit**: choosing a role opens `Role model (<name>):` (atomic model
    picker above) then `Role thinking level (<name>):` (`(inherit)` or `off`…
    `xhigh`). Model, provider, and thinking level are committed to the draft
    role **together only after both steps succeed** and the thinking value is
    validated (`inheritClearValue` or `internal.IsValidThinkingLevel`). Cancelling
    either step returns to `Customize models (<baseID>):` with that role unchanged.
  - **Review page** `Review & save models (<baseID>):` has a **multiline title**
    listing `  <role>: <binding> · <level>` for every role in sorted order and
    five options:
    1. `Save as <baseID> user override & set default` — saves under `<baseID>` in
       `orchestrator.templates` and sets `default_template` to `<baseID>` (for
       built-in `default` this writes the user override `templates.default`).
    2. `Save as new template & set default` — prompts `Template ID:` and saves
       under a new ID with `default_template` set to it.
    3. `Save as new template only` — prompts `Template ID:` and saves under a new
       ID keeping current `default_template` unchanged.
    4. `Back to bindings` — returns to `Customize models (<baseID>):`.
    5. `Cancel` (or Esc) — returns to `Default template:` without saving.
  - **New-ID validation** on targets 2 and 3 trims input and requires both
    `ValidateOrchestratorTemplateID(id)` and non-existence in
    `EffectiveOrchestratorTemplates` (so an ID already configured in another
    layer is rejected too — unlike `promptNewID` in the full template wizard,
    which checks `oCfg.Templates`). Invalid input flashes
    `Invalid template ID: <err>` and re-prompts with the typed text; cancelling
    the input returns to `Review & save models (<baseID>):`.
  - **Single-write persistence and failure handling**: each save goes through
    `saveOrchestratorTemplateDraft` — one validated `orchestrator` home-config
    write (`ValidateOrchestratorTemplateID`, `ValidateOrchestratorTemplatesForUse`,
    catalog model check) with in-memory `ctx.Config.Orchestrator` updated only
    after the write succeeds. On error it flashes `Cannot save template: <err>`
    and stays on the review page so you can retry. If a higher-precedence project
    or local layer still overrides the template/default after cascade reload, it
    flashes a warning (`...but a higher-precedence project/local layer overrides
    it.`) and returns to `Default template:`. On clean success it flashes
    (`Template "<id>" saved and set as default template.` or `Template "<id>" saved.`)
    and returns via `m.back()` (to `Orchestrator templates:`) when history is
    non-empty, or opens `Default template:` otherwise.

Template detail and draft editor facts:

- Template detail (`Template <id>:`, opened by selecting an ID on
  `Orchestrator templates:`) rows are all `NonDeletable: true`:
  - `Edit template` — opens the draft editor hub directly (for built-in
    non-overridden `default` this row is labelled `Create user override in
    editor`, and saving creates `orchestrator.templates.default` in home
    config; deleting that user override later restores the built-in).
  - `Set as default template` or `Clear default template` — toggles
    `default_template` directly via `toggleTemplateDefaultFromDetail` (one
    validated write) and reopens detail.
  - `Delete template` — only on user-owned templates; opens confirmation, and
    confirmed deletion atomically clears `default_template` when deleting the
    default.
  - `Topology` — opens `Template topology (<id>):` (`hub`/`fanout`/`pipeline`) and
    persists via `saveOrchestratorTemplateDraft` on change.
  - `Request role (entry_role)` — flashes configured and effective request role
    (informational on the detail page; edit per-template `entry_role` in the
    draft editor hub `Edit template`).
  - `Role: <name>` — informational summary rows (flash full role details).
- **Roles-first creation flow** (`launchTemplateEditor` with `d == nil`, shared by
  `/config → Orchestrator → Templates` `+`/`+ New template` and `/orchestrate`
  picker `+`/`+ New template`):
  1. `Template ID:` input — input is trimmed and validated by
     `checkNewTemplateID` (`ValidateOrchestratorTemplateID` plus
     non-existence in `orchestrator.templates` user map). Invalid input flashes
     `Invalid template ID: <err>` and re-prompts. Cancelling discards the draft.
  2. `Template roles (<draftID>):` roles list **immediately** (before topology)
     with action row label `Continue`.
  3. Choosing `Continue` opens `Template topology:` (`hub`, `fanout`, `pipeline`)
     — preselected from draft topology or `defaults.topology` — then the draft
     hub `New template <draftID>:`. Esc on topology cancels the draft.
  - Choosing `Edit template` on an existing template skips steps 1–3 and opens
    the draft hub `Edit template <id>:` directly on a deep-copied draft.
- **Draft hub** (`New template <id>:` / `Edit template <id>:`, all rows
  `NonDeletable: true`): `Topology`, `Request role (entry_role)` (picker
  `Template request role (<id>):` with `auto (template default / orchestrator)`
  plus sorted draft role names and `orchestrator`; per-template `entry_role`
  overrides `orchestrator.defaults.entry_role`, which is itself editable in
  `/config → Orchestrator → Request role (entry_role)`), `Roles` (description
  `rolesHubSummary`: `N role(s): ...` or `0 roles — add from known roles on the
  Roles list`), `Default template` (opens `Default template on save:` with
  `Keep current default` / `Set as default template` / `Clear default
  template`), `Save template`, and `Cancel`. Hub `Roles` row opens the roles
  list with `Done` (returns to hub). `Save template` validates and writes once
  via `saveOrchestratorTemplateDraft`; `Cancel` discards all draft changes.
- **Template roles list and known-role dropdown**
  (`core/commands/orchestrator_template_role_list.go`):
  - Page `Template roles (<draftID>):` lists draft role names in sorted order as
    `role:<name>` rows (`Label` = role name, `Description` = role binding +
    thinking + prompt summary via `formatRoleSummary` and `promptSummary` —
    `promptSummary` trims and replaces newlines with spaces and truncates to
    80 chars, or returns `(none)` when empty), with `Editable: true` and `NonDeletable: false`
    (deletable in draft). Appended rows `+ Add role` (`Value` `__add__`) and
    `Continue`/`Done` (`Value` `:done`) are `NonDeletable: true`. Draft role
    rows leave `CompactDescription` empty so prompt summaries are never
    swapped out on wide terminals.
  - With an empty search filter, list hotkeys follow standard `Selector`
    semantics (`tui/selector.go`):
    - `+` (or choosing `+ Add role`) opens the **known-role dropdown**
      `Add role (<draftID>):` (`pickKnownRoleToAdd`).
    - `-` or `Delete` on a role row emits `__delete__role:<name>` and removes
      that role from `draft.Roles` **immediately, with no confirmation dialog
      and zero config writes**, moves highlight to the neighbor role (or none
      if the list is now empty), and clears `draft.EntryRole` if it matched the
      removed role case-insensitively (`removeDraftRole`).
    - `e` (on `Editable` role rows) or `Enter` opens `Role <name>:` draft role
      detail (`showRoleEditorWithBack`). All role detail rows are
      `NonDeletable: true` (so `-` is ignored there): `Model & provider`,
      `Thinking level`, `Instructions / prompt` (opens the `Role prompt (<role>):`
      preset picker), `Allowed tools`, `Context window`, `Max tokens`,
      `Remove role` (confirmed via `Remove role <name> from draft?` default
      `no`, then applies `removeDraftRole`), and `Back to roles list`. Esc
      returns to the roles list with the role re-highlighted.
  - **Known-role dropdown** `Add role (<draftID>):` options (in order, all
    `PreserveOrder` and `NonDeletable`):
    1. **Built-in known roles** `orchestrator`, `reviewer`, `executor` (in that
       preset order) — each omitted if its canonical name is already in
       `draft.Roles`. `Label` is the role key and `Description` previews the
       associated rendered preset prompt (`promptSummary` of
       `RenderRolePromptPreset` for that key).
    2. **Configured global roles** from `orchestrator.roles` (sorted) — each
       omitted if its canonical name is already in `draft.Roles`. `Label` is
       the global role name, `Value` is `:global:<name>`, description is
       `<binding> · <prompt summary>`.
    3. `Custom role name…` (`Value` `:custom`).
  - **Add sub-steps** buffer a `pending config.OrchestratorRole` and run
    `model` (`Role model (<name>):` atomic picker, prefilled) → `thinking level`
    (`Role thinking level (<name>):`) → `prompt` (`Role prompt (<role>):` preset
    picker). Only when all three succeed is the role written to
    `draft.Roles[name]`; cancelling at **any** sub-step returns to
    `Template roles (<draftID>):` with no partial role added and zero writes.
    Seeds per choice:
    - Built-in known role: `Model: main` and `Prompt` = its rendered preset.
    - Global role: copies model/provider/thinking_level/prompt/allowed_tools/
      context_window/max_tokens from the global role (substituting `main` for
      empty model, and the matching preset prompt when its inline prompt is
      blank and the name matches a default preset).
    - `Custom role name…`: prompts `Role name:` first, validated with
      `checkNewRoleName` (`ValidateOrchestratorRoleName` — non-empty, trimmed,
      no whitespace/control chars or `:`, `/`, `\` — plus case-insensitive
      duplicate check against `draft.Roles`), stored canonical lowercase,
      `Model: main`, and then runs the same model → thinking → prompt steps.
  - Global role add (`— add role —` or `+` on `Orchestrator roles:`) still asks
    `Role name:` first (validated by `ValidateOrchestratorRoleName`, raw input
    not trimmed first so leading/trailing whitespace is rejected, canonical
    duplicate check against existing roles) → model (`main` default) → thinking
    → `Role prompt (<name>):` preset picker, and saves `orchestrator.roles` once
    at the end (cancel at any step writes nothing). Unlike draft roles, global
    role detail has no `Context window` or `Max tokens` rows — only `Model &
    provider`, `Thinking level`, `Instructions / prompt`, `Allowed tools`, and
    `Remove role` (confirmed).

Template draft editor and `/orchestrate` `+ New template` share the same draft
editor, known-role dropdown, preset picker, and atomic provider+model picker.
UI template writes go to **home config** (`~/.goa/config.yaml`, or
`$GOA_HOME/.goa/config.yaml` when `GOA_HOME` is set) on explicit `Save template`
confirmation and update the live session config. Higher-precedence project or
local layers still override home values — when an override survives reload,
the UI warns and shows the effective value. Hand-edited YAML files (such as
`orchestrator.defaults.idle_summarize_seconds`) require **restarting Goa** (or
`/config:reload` to reload the config cascade) to apply (`/reload` reloads
skills and context files only).

### Idle summarize while models wait (provider cache TTL guard)

Orchestration roles (the hub coordinator waiting between turns or on `ask_user`
and specialist models sitting idle between delegations) can summarize their
context after sitting idle past `X` seconds so they do not pay a silent provider
prompt-cache miss when they next wake up.

- Setting: `orchestrator.defaults.idle_summarize_seconds` (`*int`, YAML only;
  not in `/config` menu or `/config:set`).
  - Non-nil value in effective config wins — **`0` explicitly disables**
    orchestration idle summarize even when global idle summarize is enabled.
  - When unset (`nil`), an explicit non-nil global
    `context_compression.idle_summarize.delay_seconds` is honored.
  - Otherwise the default is **300 seconds (5 minutes)**.
- Validation requires `idle_summarize_seconds >= 0`.
- Trigger condition: orchestration idle summarize sets `TriggerPercent: 0` so
  **any non-empty history** summarizes on idle regardless of context occupancy
  (the 240s/10% sub-agent compression inheritance does not apply). With
  `TriggerPercent <= 0` the `maxTokens <= 0` guard is bypassed, so models with
  unknown context windows also summarize. Non-orchestration `AgentPool` callers
  pass nil `AgentConfig.IdleSummarize` and keep their inherited behavior.
- Safety: the timer is armed after a completed turn and also while a tool
  batch is in flight (including `ask_user`/`ask_user_question` waits), and is
  cancelled on the next turn start (post-turn work serialized via activity
  mutex). During a tool wait it compresses only the conversation before the
  open tool call and appends the tool call request/reply verbatim after the
  checkpoint, cancelling and draining any in-flight attempt before tool
  results append. Post-turn compaction goes through normal history compaction
  (`landCheckpoint`) which bumps `cacheGeneration`, rotating `SessionID` and
  `CacheSeqID` on the next turn (append-only contract preserved); tool-wait
  landings likewise bump `cacheGeneration` and persist `CompactionTx.Tail` for
  faithful replay.
- Every agent stream and remote compaction also stamps a non-empty `SessionID`
  (defaulting to `CacheSeqID` when empty), so OpenCode providers always receive a
  non-empty `x-opencode-session` header (`applyOpenCodeHeaders`/`AuthHook`),
  avoiding `MissingSessionID` errors on `opencode-go`. Stable across append-only
  turns, distinct per agent, rotated on non-append history rewrites.
- Failure reporting: failed agent turns emit finish markers with their reason
  (`■ <role> crashed: <reason>`), and `runDelegateTurn` records
  `DELEGATION FAILED (<err>): <err>` on the failed agent so the coordinator's next
  synthesis prompt sees that the delegation failed instead of silently dropping
  it. User-cancelled turns emit `outcome: "cancelled"` (`■ <role> cancelled`),
  mark status `AgentCancelled` (`cancelled`), do not record `DELEGATION FAILED`,
  and return `context.Canceled` so the hub does not resume after user stop.

Every new run writes provenance and a deep copy of its resolved roles + topology
into `run_started.payload.resolved_config` (`snapshot_version: 1`, `config_digest`
SHA-256, `config_source: template|legacy`, `template` ID for template runs) before
starting any agent turn; the `templates` catalog and `default_template` are omitted
from `resolved_config` and credentials are never stored there. Both
`/orchestrate:resume:id=<run-id>` and `goa --orchestrate <run-id>` restore from that
snapshot, so later template edits or deletion do not change a resumed run. Old
logs without snapshot data use current global roles and the saved topology. Pool
limits, retention, and run/activity timeouts always come from current global
config. See [ORCHESTRATOR.md](ORCHESTRATOR.md) and `/orchestrate??` for the full
command reference.

## Image generation

`generate_image` is **on by default** and needs no configuration on a machine
that already has an image-capable provider. Three things are worth knowing,
because they are the questions users actually ask.

### The gate is provider capability, not a model list

The tool is offered when the *provider set* can serve an image. It is never
gated on the active chat model — a text-only local LLM can generate images
through a remote provider, because the chat model only writes the prompt. Four
conditions, and the closed-gate reason names whichever failed:

1. `tools.image_generation.enabled` is not false;
2. at least one configured provider is image-capable (by provider id or
   endpoint host — `docs/PROVIDERS.md` lists the six APIs and the host families);
3. that provider's credential resolves (config `api_key`, an environment key,
   or a `/login` OAuth token — the same resolution chat requests use);
4. `disabled_models` did not empty the resulting set.

### Turning it off

```yaml
tools:
  image_generation:
    enabled: false
```

or `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false` for one shell.

### Changing it in the UI

`/config` → **Image generation** is the tool's own page: the switch, the live
model set, and every knob in the block above, editable in place — the same page
that `/config` → **Tools** reaches through the optional-tool list. `/tools`
prints the inventory from the live registry, so with the gate closed the tool is
absent there and the switch reads *on · blocked: <reason>* rather than *on*.

A change applies to the running session immediately: the switch registers or
unregisters the tool through the same gate the startup path uses, so nothing
restarts and no reload is needed. Values are written to the **project** file
(`.goa/config.yaml`) — the same layer the switch lives in — whichever layer the
previous value happened to come from. One section in one file is what makes a
toggle reversible; an override that resolves back to *inherit* (for example
`jail`) is written as a key **removal**, never as a null or a string, because a
string in a `*bool` field makes the file unloadable.

### The model set

In priority order:

1. **`models`** — explicit `provider/model` refs. A non-empty list **replaces**
discovery wholesale; entry 0 is the default and the order is the priority. The
agent may pass any entry as its `model` argument and nothing else.
2. **Discovery** — each provider's image route, minus `disabled_models`. For
   `openai-codex` the set is *every model configured under that provider*,
   because the account's chat model draws the image.
3. **Route default** — when nothing is listed and discovery found nothing, the
   route's own default (`gpt-image-1`, `google/gemini-3-pro-image`, …) is used
   and the result says so once.

`disabled_models` is subtracted last and always wins, so an explicit off beats
an explicit allow. Patterns are `provider/model`, `provider/*` or `provider`.
The three list fields (`models`, `disabled_models`, and a model entry's
`output_types`) are **YAML only** — the env-var walker has no slice support.

**Fallback on refusal.** The set is also the attempt order. When a provider
refuses a call *before any billable work* — a spent key (`insufficient_quota`),
a refused credential (`auth`) or a throttle (`rate_limit`) — the next model in
the set is asked, and the result names the model that refused and the one that
answered. Nothing else falls back: a content-policy refusal, a bad option or a
malformed request would be refused by another host too, and a `server`/`network`
failure may already have been billed, where a second model would pay for the
same image twice. When every allowed model refuses, the error reports the first
model's own diagnosis plus the rest of the attempt list.

### Making a model discoverable

Add `output_types: [image]` to its entry in
`internal/agentic/provider/models/model_overrides.yaml`, or to its entry in your
own config. This only affects *discovery*: it never gates the tool. The tracked
`models/api.json` catalog carries no image-output models today, so it cannot
drive discovery on its own.

### Worked example — an OpenAI-compatible image host

```yaml
providers:
  - id: myimagehost          # `api:` is optional: the endpoint host decides
    endpoint: https://images.example.com/v1
    api_key: ${IMAGEHOST_KEY}   # or leave empty and export it
models:
  - id: flux-1-dev
    provider: myimagehost
    output_types: [image]      # makes it discoverable (otherwise list it below)
tools:
  image_generation:
    models:
      - myimagehost/flux-1-dev # default (entry 0)
    output_dir: assets/generated
```

## Server Web UI (`server.ui`)

`server.ui` sets the default page surface served by `goa server`:

- `chat` (default): Native Chat (Goa Chat), a clean-room semantic chat surface
  (`plane=chat`, classic scripts under `window.GoaChat`, `/chat/*` routes).
- `blocks`: HTML conversation blocks with the live terminal band.
- `cells`: legacy whole-screen terminal cell grid.

Precedence for the server default UI is: `--server-ui` > legacy `--server-cells`
(only when `--server-ui` is not set; `--server-cells` beats `GOA_SERVER_UI` and
YAML `server.ui`) > config cascade (`GOA_SERVER_UI` environment variable > YAML
`server.ui` from project local/project/home/default layers) > `chat`.
`--server-cells` cannot be combined with `--server-ui chat` or
`--server-ui blocks` (the process refuses to start on conflicting flags; using
`--server-cells` together with `--server-ui cells` is allowed because they
agree). Invalid values fail validation instead of silently falling back to a
default.

```yaml
server:
  ui: chat   # chat (default) | blocks | cells
```

```bash
GOA_SERVER_UI=blocks goa server           # env override (flag --server-ui blocks still wins)
goa server --server-ui blocks              # explicit flag override
```

Setting `server.ui` via `/config:set server.ui chat` or `goa config set
server.ui chat` applies to **future** `goa server` starts; already-open tabs
and running `goa server` processes keep their default. Any running `goa server`
can be opened with `?ui=chat`, `?ui=blocks`, or `?ui=cells` on `/s/<sessionID>`
to switch just that tab (`?ui=` beats the server default per page load).
`?mode=plain`, `/page`, and `/text` always serve the plain/console views
regardless of `server.ui` or `?ui=`. `goa attach` always requests the `cells`
plane and works on `blocks`, `chat`, and `cells` default servers (the terminal
`renderLoop` starts lazily on first console/`attach` client).

Full Native Chat reference — precedence, parity matrix, supervisor behavior,
theming, keyboard shortcuts, security/limits, `/chat/*` routes, metrics, and
clean-room notes — is in
[WEBUI.md — Native Chat (Goa Chat)](WEBUI.md#8-native-chat-goa-chat) and
[HOTKEYS.md](HOTKEYS.md). CLI flags are summarized in [CLI.md](CLI.md).

## Env Var Overrides

Environment variables use the `GOA_` prefix with `_` as path separator:

```bash
# Set active model
export GOA_ACTIVE_MODEL="gpt-4o"

# Override provider endpoint
export GOA_PROVIDERS_0_ENDPOINT="http://192.168.1.100:8080/v1/chat/completions"

# Change execution mode
export GOA_EXECUTION_MODE="confirm"
export GOA_EXECUTION_MAX_TOOL_CALLS="10"

# Enable auto-dreams
export GOA_MEMORY_DREAM_ENABLED="true"
export GOA_MEMORY_DREAM_AUTO="true"
export GOA_TUI_THEME="light"
export GOA_TUI_TRANSPARENCY_SHOW_THINKING="true"
export GOA_TUI_TRANSPARENCY_THINKING_COLLAPSED="false"
export GOA_SERVER_UI="blocks"

# Set API key via env (avoids plaintext in config)
export OPENAI_API_KEY="sk-..."
```

Env vars support `${VAR}` and `${VAR:-default}` interpolation in config values.

## Stall Timing (provider silence)

`execution.activity_timeout` is the **byte-idle budget** of a stream: the window
of *complete* silence — not one single byte — after which goa stops waiting. It
is deliberately long, because a **reasoning model emits nothing at all while it
thinks**. A captured z.ai request ran 80.7s of pure silence before its first
token; the earlier shipped window of 45s (with a 2-minute fallback) cut healthy
reasoning turns short. The shipped default is `2m` — still clear of the
observed 80.7s thinking window, with the event watchdog retrying dead streams
at the 1m30s mark instead of waiting out a longer budget.

That one budget is split between two guards, so they never race on it:

| Guard | Reset by | Deadline | Role |
|---|---|---|---|
| Stall warning (`execution.activity_warn_after`) | any visible event | `1m20s` (derived `2/3` of the event stall when unset) | tells the user the provider is quiet, and when the retry runs |
| **Event-stall watchdog** | mapped stream events only (text/thinking deltas, tool calls, done) | `3/4` of the byte budget = `1m30s` | **owns** the window: warns, then retries; a round that already delivered a complete answer is finalized instead of replayed |
| Byte-idle reader | *any* byte, SSE keep-alive comments (`: ping`) included | the full `2m` | backstop for a socket that delivers nothing at all |

So a completely silent stream is terminated by the watchdog (with the
warn-then-retry path, and a `stream stalled` error the retry logic understands),
never by the byte reader racing it. A stream that sends keep-alive bytes but no
*events* only the watchdog can catch.

The warning lead must land **strictly inside the event stall** — a lead between
the event stall and the byte budget could never fire. Goa refuses such a pair
at load time (per cascade layer) and when set through `/config:set`; otherwise
it derives two thirds of the event stall.

**Tuning.** Lower the values on a fast local model, raise them on a slow
reasoning model:

```yaml
execution:
  activity_timeout: "2m"        # local 7B on a fast GPU
  activity_warn_after: "45s"    # must be < 1m30s (the 2m window's event stall)

execution:
  activity_timeout: "10m"       # a slow reasoning model with long thinking phases
  activity_warn_after: ""       # let goa derive it (two thirds of the event stall)
```

A per-provider `providers[].idle_timeout` overrides the byte budget for that
provider only; the same `3/4` split applies. Both keys are editable live at
`/config` → Retry settings or with `/config:set execution.activity_timeout 2m` (note: a space or colon separates key and value — `key=value` is **not** supported)
(the running session picks them up without a restart).

## Provider Custom Registry

Goa can fetch provider and model definitions from remote JSON URLs, enabling
team-shared configurations:

```yaml
registry_loaders:
  sources:
    - url: "https://example.com/api.json"
      bearer_token: "${REGISTRY_TOKEN}"   # optional
```

The registry endpoint should return:
```json
{
  "providers": [
    {"id": "team-openai", "endpoint": "https://proxy.example.com/v1", "api_key": "sk-..."}
  ],
  "models": [
    {"id": "gpt-4o", "provider": "team-openai", "model": "gpt-4o", "max_context_size": 128000}
  ]
}
```

## CLI Flags

All CLI flags override the corresponding config file value:

```bash
goa --model gpt-4o                 # Override active model
goa --profile planner              # Override active mode
goa --provider openai              # Override active provider
goa --endpoint http://localhost:1234/v1/chat/completions
goa --api-key sk-...               # Override provider API key
goa --temperature 0.7              # Override model temperature
goa --max-tokens 4096              # Override model max output tokens
goa --max-tool-repeat 5            # Override max identical tool calls in a turn
goa --max-tool-repeat-consecutive 2  # Override max consecutive identical tool calls
goa --max-tool-calls 10            # Override max duplicate calls in the rolling window
goa --tool-call-limit-reset-window 20  # Override rolling-window size
goa --skill-mode inline            # inline | subagent
goa --reasoning                    # Enable model reasoning
goa --thinking-level medium        # off | minimal | low | medium | high | xhigh
goa --thinking-blocks on           # Expand thinking blocks by default
goa --show-thinking                # Show main-agent thinking blocks
goa --theme light                  # dark | light
goa --compression                  # Enable context compression
goa --config ./custom.yaml         # Explicit config path (skips cascade)
goa --debug                        # Enable debug logging

goa --logfile ./goa.log            # Write agent/LLM trace logs to file
# When --logfile is set, --debug is implied and every agent output event is
# traced to the file. Useful for diagnosing hangs or missing responses.
```

## Status Modeline

By default, `tui.modeline.left` and `tui.modeline.right` are `null`. This preserves
the standard two-row footer: working directory/git and mode state on row 1, followed
by complete live statistics/activity/steering and model/team/workflow/plugin state
on row 2. No application badge or help hint is added to this default layout.

```yaml
tui:
  modeline:
    left: null
    right: null
```

Set either side to a list to customize the first footer row. Entries render in
their declared left/right order. The supported segment names are:

- `app-badge`: the Goa brand (`⬡ goa`).
- `mode-badge`: profile, active-goal markers, and autonomy mode.
- `current-file`: working directory and git branch/status.
- `token-bar`: token, cache, cost, tool, and context statistics.
- `activity`: the current agent activity label.
- `help-hint`: the `/help` command hint.

For example, this custom layout puts the path first and adds the application and
help badges:

```yaml
tui:
  modeline:
    left: [current-file, app-badge, mode-badge]
    right: [token-bar, activity, help-hint]
```

With a configured modeline, the second row retains the essential model, team,
workflow, steering, and plugin display. Token statistics and activity move to the
configured modeline instead of being duplicated on that row. Unknown or empty
entries render nothing. Use `[]` for an explicitly empty side. In YAML, an omitted
list inherits the next-lower cascade layer (the shipped null defaults when no
override exists). Under width pressure, the existing footer priority ladder drops
low-value fields first, starting with the help hint.

Compatibility: the exact six-segment default lists shipped before modeline
rendering existed were inert and may remain in generated user configs. An unchanged
copy still selects the standard two-row footer. Change or reorder the lists to opt
into the custom layout, as in the example above.

The Web UI renders the same footer cells as the terminal, so no separate Web
modeline configuration is needed.

## Runtime TUI Toggles

Some TUI settings can be changed without editing config files:

```bash
/thinking-blocks                 # Show current thinking-block state
/thinking-blocks:on              # Expand main-agent thinking blocks
/thinking-blocks:off             # Collapse main-agent thinking blocks
```

`/thinking-blocks` updates `tui.transparency.thinking_collapsed` in
`~/.goa/config.yaml` using a targeted write that preserves your other settings.

**Collapse/expand (Shift+←).** Press `Shift+←` at runtime to flip **every** tool
block between **Summary** (a compact N-line preview, the default) and **Full**
(the complete input/output). The same key also collapses/expands the goal bubble
and background task panel. The tool toggle applies for the rest of the session;
the starting mode and Summary line count come from
`tui.tools.view` and `tui.tools.preview_lines` (see [Config File Structure](#config-file-structure)).

## Tool Call Display

Each tool call renders as a single widget in the chat that progresses through
`pending → running → success/error`. The widget is created the moment a tool
call is detected — even while its arguments are still streaming from the model
— so you always see what is happening as fast as possible:

- **Header** — the tool name and its key argument (file path, command, …),
  with a status icon (`◉` pending, spinner running, `✓` success, `✗` error).
- **Body** — a uniform preview of the call's content: the **first** N lines of
  streamed input (file content, code, diff) and the **last** N lines of output
  (command stdout, search results). N is `tui.tools.preview_lines` (default 10).
- **Stats line** — a live counter (`streaming… 42 lines in · 7 lines out`)
  so long calls stay honest about how much has arrived, plus a `Shift+← to
  expand` hint when collapsed.

`Shift+←` toggles **all** tool blocks between Summary and Full for the session.
A per-widget expand (focus + `Enter`) is also available as a secondary
affordance.

### Configuration

```yaml
tui:
  tools:
    view: summary        # summary (collapsed, N-line preview) | full (everything)
    preview_lines: 10    # lines per tool block in summary mode
```

Defaults: `view: summary`, `preview_lines: 10`. The `preview_lines` value is
the single source of truth for the collapsed line count across **all** tools.

## First Run Detection

Goa detects whether it has been configured by checking for `~/.goa/config.yaml`. If missing, `Config.FirstRun` is `true` and the [Setup Wizard](SETUP.md) is launched on startup.

## Custom Configuration Files

Beyond the main config cascade, Goa supports custom user override files
in `~/.goa/` for specific subsystems:

| File | Purpose | Format |
|------|---------|--------|
| `~/.goa/spinner.json` | Custom spinner animations | `{"name": {"interval": 100, "frames": ["◜","◠"]}}` |
| `~/.goa/search_priority.json` | Custom file extension priority for search results | `{"extensions": {".go": 10, ".md": 100}}` |

**Spinner customization:** Create `~/.goa/spinner.json` with spinner definitions
in the same format as the built-in list. All spinners defined in the file are
available for selection via `/config` → Spinner. Example:

```json
{
  "customSpinner": {
    "interval": 120,
    "frames": ["▖", "▘", "▝", "▗"]
  },
  "pulse": {
    "interval": 80,
    "frames": ["█", "▓", "▒", "░", "▒", "▓"]
  }
}
```

**Search priority customization:** Create `~/.goa/search_priority.json` to
override which file types appear first in search results. Lower priority
numbers = higher display rank (shown first). The built-in defaults use:
source code (10), config files (50), data/doc files (100), media (200).
User values are merged on top of the embedded defaults.

```json
{
  "extensions": {
    ".go": 5,
    \“.rs": 5,
    ".txt": 200
  }
}
```

## Hooks

Goa runs lifecycle command hooks at four interception points. Hooks execute
with a JSON payload on stdin; a `beforeTool` hook can veto a tool call by
exiting non-zero (goa dialect) or with the Claude Code deny contract (CC
dialect). All executions are recorded in `<project>/.goa/hooks.log`.

### Goa-native hooks (`hooks.yaml`)

Configured in `~/.goa/hooks.yaml` (user) and `<project>/.goa/hooks.yaml`
(project; project hooks append after user hooks).

```yaml
hooks:
  - event: beforeTool
    command: /path/to/guard.sh
    args: []          # optional fixed args prepended to the payload
  - event: afterTool
    command: /path/to/log.sh
  - event: sessionStart
    command: /path/to/start.sh
  - event: sessionEnd
    command: /path/to/end.sh
```

Events: `beforeTool` (can veto — non-zero exit), `afterTool` (never vetoes),
`sessionStart`, `sessionEnd`. Payloads are goa-shaped
(`event`, `tool_name`, `tool_input`, `call_id`, `output`, `error`,
`session_id`, `cwd`).

### Claude Code hooks (`hooks.json` / `settings.json`)

An existing Claude Code hook config is accepted as an additional source (gap
TL4): `~/.claude/hooks.json`, `~/.claude/settings.json` (user scope) and
`<project>/.claude/hooks.json`, `<project>/.claude/settings.json` (project
scope). Both the bare event map and the `{"hooks": {...}}` settings shape are
supported; only `type: "command"` hooks run — `http`, `mcp_tool`, `prompt`,
and `agent` hooks are skipped with a warning.

Supported CC events map onto goa's points: `PreToolUse` → `beforeTool`,
`PostToolUse` → `afterTool`, `SessionStart` → `sessionStart`, `SessionEnd` →
`sessionEnd`. Tool events keep their matcher (tool name; CC literal
alternatives match case-insensitively, regex matchers use Go RE2); session
matchers are ignored. Hooks receive CC-shaped stdin (`hook_event_name`,
`tool_name`, `tool_input`, `tool_use_id`, `tool_response`, `session_id`,
`cwd`), run with `sh -c` (shell form) or exec form when `args` is present, in
the project directory with `CLAUDE_PROJECT_DIR` exported and
`${CLAUDE_PROJECT_DIR}` substituted. The CC default 600s timeout applies.

CC output follows the Claude Code contract: stdout JSON is read on every exit
code; exit 2 blocks (JSON cannot override it); otherwise a valid JSON object
alone decides via `hookSpecificOutput.permissionDecision`
(`allow`/`deny`/`ask`/`defer`) or the legacy top-level `decision`
(`approve`/`block`). Matching hooks run serially and fold most-restrictively
(`deny`/`block` > `ask`/`defer` > `allow`); a `beforeTool` veto error carries
every vetoing hook's reason plus the accumulated `additionalContext` so the
model sees it. `additionalContext` is capped at Claude Code's 10,000-character
limit.

Example (denies all `Bash` calls):

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PROJECT_DIR}/.claude/hooks/deny.sh"
          }
        ]
      }
    ]
  }
}
```

Known limitations (mirroring dsh's bridge): `PostToolUse` feedback and
`SessionStart`/`SessionEnd` context are recorded in the audit log but not
injected into the conversation; `UserPromptSubmit`, `Stop`, `SubagentStart`,
`SubagentStop`, and the other CC events are not supported; `if`, `async`,
`once`, `statusMessage`, and `updatedInput` are not honored.

## Saving Config Changes

`/config:set` (slash command or via `goa` tool), `goa config set` (CLI), and the
interactive `/config` menu write YAML layer files and — where live sync applies —
update the running session without editing user source code. They do **not** all
write `~/.goa/config.yaml`: target layer depends on the key and on which layer
already defines it (tables below). For a model-facing executable runbook from any
directory, see [Model self-service configuration](#model-self-service-configuration).

### Slash `/config` syntax and subcommands

`ConfigCommand` has name `config` (`Aliases()` returns none — there is **no** `/cfg`
alias in code). It is **not** `SpaceArgsCapable`,
so a space-only line `/config set k v` (no colon after `config`) does **not**
resolve in `CommandRouter`. Always put a colon after `config`:

- Colon form: `/config:set:<key>:<value>` (and `/config:get:<key>`)
- Mixed colon+space form: `/config:set <key> <value>` (colon after `config`, space
  or colon between `<key>` and `<value>`)

Subcommands (`runConfigSubcommand`):

| Subcommand | Exact behavior |
|---|---|
| `/config` (bare) | In interactive TUI opens the `Settings:` selector with rows: Mode, Active model, Provider, Manage models, Execution mode, Retry settings, Compression, Theme, Spinner, Spinner location, Thinking level, Thinking blocks, Show thinking, Multi-agent, Orchestrator, Teams, Tools, Image generation, Bash, MCP servers, Sandbox, Loop detection, Skills, Goals. When `NonInteractive` (or via `goa` tool — `goa` tool refuses bare `/config` with an error before invoking it), emits the non-interactive `ConfigGetBareSummary()` text and opens no selector. |
| `/config:get [<key>]` | With `<key>`: prints `<canonical-key> = <formatted> (layer: <layer>, file: <path>)` (`file:` omitted when path empty), where `<formatted>` is `config.FormatConfigValue` (strings raw unquoted, bools/ints plain, structs/maps/slices compact JSON with snake_case yaml keys). `layer:`/`file:` come from `LayerSourceForPath`: highest-precedence YAML file on disk (`local > project > home`) whose YAML defines that path, else default layer file (with `--config`, layer = default layer label and file = explicit path). Without `<key>`: prints `ConfigGetBareSummary()` (count of settable patterns + top-level section names + usage hint), never an interactive selector. |
| `/config:schema [<filter>]` | Lists settable key patterns as `<pattern> — <summary> (e.g. <exampleKey> = <exampleValue>)`, one per line. Optional `<filter>` is a case-insensitive substring matched against pattern or summary; zero matches returns error `no settable config keys match filter "<filter>"`. (Contrast CLI `goa config schema`, which takes no filter argument and supports `--json`.) |
| `/config:set <key> <value>` | Validates on a `DeepCopy` candidate (`PreviewConfigField` typed setter + `ValidateSetCandidate` including `Config.Validate()`, `teams.active` existence, and stall warn/window pair rules), plans persistence, snapshots target files, writes them, runs live diff sync on the command loop and publishes a new immutable live snapshot. If persistence or live sync fails, rolls back all target files to exact prior bytes (deleting files that did not exist before) and rolls back live state/snapshot. Success outputs `Set <key> = <value>` (in human TUI also a chat system line; markdown rendering collapses double spaces visually while file and `get` keep them). Human TUI errors `Flash` (`Invalid value for <key>: <detail>` for field parse/set errors) and write nothing; non-interactive tool runs return non-nil errors. |
| `/config:remove <key>` and legacy targets | `/config:remove <key>` (`ApplyConfigRemoveStrict`) runs the same validate-preview → file-snapshot → persist → live-sync pipeline as `set` with `remove=true` and rolls back on failure. What it removes on YAML and live candidate: whole map entries (`orchestrator.roles.<name>`, `orchestrator.templates.<id>`, `teams.definitions.<name>`, `tools.<t>.roles.<role>`) and sequence items (`models.<id>`) are removed as whole entries from the layer file that defines them; `teams.active` deletes the local `teams.active` key in `<project>/.goa/config.local.yaml`; tool toggles (`tools.enabled.<name>` or canonical flag path) delete the canonical flag YAML key from the defining layer file (project by default) and reset the live toggle to its tool default; general scalar/pointer leaves remove the YAML key from the **highest** layer file (`local > project > home`) defining that leaf (set leaf in candidate zeroed; lower layers' YAML values re-merge on next cascade load/reload; removing a path defined in several layers removes the highest layer's copy per call). Removing a team definition that `teams.active` points to also clears `teams.active` in candidate. Legacy forms `/config:remove provider <id>` (removes provider and its models) and `/config:remove model <id>` keep their dedicated handlers. |
| `/config:add provider <id> <endpoint> [api-key]` / `/config:add model <id> <provider-id> <model-name>` | Legacy add helpers for providers and models only — `/config:add` is **not** a generic key setter (use `/config:set` or `goa config set` for arbitrary keys). |
| `/config:reload` | Calls host `ReloadConfigFunc` (`reloadConfigFromDisk` → strict cascade load `loadStrictCascadeForReload`). Refuses on `LoadWithReport` error, `FallbackErr != nil`, `UsedDefaults == true`, **any** `len(rep.Dropped) > 0` (even nonexistent-layer entries if reported), or nil config — keeps last-good config and fails with `config reload failed: <cause>` (Flash / tool error). On success applies `SyncRuntimeConfigDiff` (`explicitKey == ""`) + host apply on the command loop, keeps session `/model` selection (`keepSessionSelection`), and emits `Config reloaded from all cascade layers.` (via `goa` tool `/config:reload` returns `config reloaded successfully`). Unlike `ConfigWatcher`/`goa config` CLI, it refuses on **any** non-empty `Dropped` list. Distinct from `/reload`, which reloads only skills and `AGENTS.md` context files. |
| `/config:temp <setting> <on\|off>` | Session-only loop-detector override — **never persisted** to any YAML file or session state store. `<setting>` must be exactly one of `think_loop_detection`, `tool_loop_detection`, `stream_loop_detection`, `thinking_stall_detection`. `<on\|off>` accepts case-insensitive `on`/`true`/`1`/`yes` or `off`/`false`/`0`/`no` (anything else errors `value must be 'on' or 'off'`). Calls `ctx.LoopDetector.SetTempOverride(kind, !enabled)`. With `ctx.LoopDetector == nil` (headless), flashes `Loop detector not available (headless mode). Override not applied.` and performs no write. Persistent equivalents (persisted to home YAML via normal set): `/config:set execution.disable_thinking_loop_detection true\|false`, `/config:set execution.disable_tool_loop_detection true\|false`, `/config:set execution.disable_stream_loop_detection true\|false`, `/config:set execution.disable_thinking_stall_detection true\|false` (printed after each temp override as `To persist across sessions: /config:set <key> <bool>`). |

#### `/config:set` value parsing rules (slash and `goa` tool)

- Exactly **one** separator (`:` for colon form, one space/tab for space form)
  after `<key>` is consumed. Missing `<value>` separator or empty key returns
  `usage: /config:set <key> <value>` with zero disk writes.
- The value is everything after that single separator (trailing `\r`/`\n`
  stripped): interior multiple spaces and colons (URLs like
  `http://127.0.0.1:8080/v1`, JSON objects) are preserved verbatim. Strings unquote
  one surrounding pair of double quotes (`"hello world"` → `hello world`).
- `[]string` fields accept JSON array (`["a","b"]`) or comma-separated list (`a,b`).
- Struct/map/slice values (e.g. whole `orchestrator.roles.<name>` object, whole
  `teams.definitions.<name>` definition, `teams.definitions` map) accept **JSON or
  YAML** text (quote JSON with double quotes inside shell single quotes when using
  `goa config set`, or unquoted in `/config:set`).
- Pointer fields (`*string`/`*int`/`*bool`) clear to `nil` on `""`, `"null"`,
  `"inherit"`, or `"(inherit)"`. For non-pointer `string` leaves, `set key ""`
  stores `""` (for `teams.active`, `BuildPersistPlan` treats `""` as removing the
  local override and reports `local override removed`, plus
  `; lower layer teams.active = <val> remains` if a home/project file also sets it).
- Thinking level values for `thinking_levels.*` and tool `thinking_level` bindings
  (`tools.*.thinking_level`, `tools.*.roles.*.thinking_level`, and team member
  `thinking_level` via struct set) are trimmed and lowercased by setters — `""` is
  accepted to mean inherit, and non-empty must be one of `off`, `minimal`, `low`,
  `medium`, `high`, `xhigh` (error mentions `thinking_level must be one of: off,
  minimal, low, medium, high, xhigh`). YAML `Config.Validate()` checks
  case-sensitively (lowercase values in YAML files). The legacy alias
  `thinking_level` maps to `thinking_levels.main_agent`, **rejects `""`**, and sets
  the main-agent thinking level (live setter also saves the model's
  `thinking_level`). Only two canonical key aliases exist
  (`config.CanonicalConfigKey`): `thinking_level` → `thinking_levels.main_agent`
  and `execution.max_tool_repeat` → `execution.max_tool_repeat_total`.

### Persistence layer locations and target selection

Home root `H` (the **parent** of `.goa`) resolves in `internal.GoaHome()` as:
`--home` CLI flag (or `goa config --home <dir>`) → `GOA_HOME` environment variable
→ `os.UserHomeDir()` (`$HOME`). Project root `P` is the working project directory
passed to `CascadeLoader` (normally the current project root). With these, the
cascade YAML files are:

| Layer | Label | Exact file path |
|---|---|---|
| Embedded defaults | (compiled in) | `config/configs/default.yaml` embedded in binary |
| Home | `home` | `<H>/.goa/config.yaml` (normally `~/.goa/config.yaml`; `$GOA_HOME/.goa/config.yaml` when `GOA_HOME` is set — note `.goa` is INSIDE `GOA_HOME`) |
| Project | `project` | `<P>/.goa/config.yaml` |
| Local | `local` | `<P>/.goa/config.local.yaml` (in the **project**, never in `$HOME`) |

**With `--config <path>`** (explicit config file): cascade load merges embedded
defaults + `<H>/.goa/config.yaml` + `<path>` + `GOA_*` env + CLI flags (the two
project layers `<P>/.goa/config.yaml` and `<P>/.goa/config.local.yaml` are skipped).
All persistence (`set`/`remove` plans, `/config:set` via `ConfigSaver` bound to the
loader, and `goa config set` when given `--config`) is redirected to `<path>`
(`adjustPlanLayer` is a no-op and `PersistFilePath` returns `cl.configPath`), and
the watcher watches `<H>/.goa/config.yaml` and `<path>`.

Without `--config`, **default target layer** (`config.PersistLayerForKey` /
`buildPersistPlan`) is:

| Key group | Default layer (label) | Default file | Canonical YAML path written |
|---|---|---|---|
| `teams.active` | `local` | `<P>/.goa/config.local.yaml` | `teams.active` (always pinned to local by `adjustPlanLayer`; setting `""` or `/config:remove teams.active` removes the key from that local file) |
| `tools.enabled.<tool>` and canonical toggle paths (`tools.enabled.clarify_disabled`, `tools.smartsearch.enabled`, `tools.image_generation.enabled`) | `project` | `<P>/.goa/config.yaml` | `ct.FlagPath()` with raw stored polarity (`ask_user_question` → `tools.enabled.clarify_disabled` inverted; `smartsearch` → `tools.smartsearch.enabled`) |
| `tools.image_generation.*` (other keys), `execution.auto_heal_tool_calls` | `project` | `<P>/.goa/config.yaml` | Key's canonical YAML segments |
| Everything else — `orchestrator.*` (roles, templates, defaults, retention, pool), `multi_agent.*`, `thinking_levels.*`, `tools.agent.*`, `tools.agent_swarm.*`, `tools.delegate_to.*`, `teams.definitions.*`, `providers*`, `models*`, `tui.*` (including `tui.max_scrollback_lines`), `active_model`, `active_provider` | `home` | `<H>/.goa/config.yaml` | Key's canonical YAML segments |

**Actual write layer after `adjustPlanLayer` (`config/field_persist_loader.go`)** —
plans are adjusted to avoid being shadowed by a higher layer:

1. `teams.active` stays pinned to `local` (`<P>/.goa/config.local.yaml`) in all cases.
2. Sequence items (`providers`/`models` elements or element leaves): written as
the **complete element** (by `id`) to the highest layer (`local > project > home`)
whose YAML sequence contains that `id`; if no layer file contains the `id`, to the
default layer (home).
3. Whole map entries — `orchestrator.roles.<name>`, `orchestrator.templates.<id>`,
`teams.definitions.<name>` (3-segment prefix) and
`tools.{agent,agent_swarm,delegate_to}.roles.<role>` (5-segment prefix): written as
the **complete map entry** computed from the validated candidate (so editing one
field via `set` never drops sibling fields inside that entry!) to the highest
layer (`local > project > home`) whose YAML already contains that entry path;
otherwise home. (Note: whole-entry removal `remove=true` removes the entry key
from the matching file; general leaf removals remove from the highest layer
containing the leaf path.)
4. General leaves and side-effect plans: written to the highest layer
(`local > project > home`) whose YAML already contains that exact leaf path;
if no layer file contains it, to the **default layer** from the table above.

Consequence: in a clean non-repo directory with only a home `config.yaml` (or no
YAML files at all), setting `tools.agent.model` or `orchestrator.roles.coder.model`
writes `<H>/.goa/config.yaml`, while `goa config set tools.enabled.goa true`
writes `<P>/.goa/config.yaml` and `/config:set teams.active qa` writes
`<P>/.goa/config.local.yaml`.

**Side plans that accompany `set`** (`BuildPersistPlans`): setting
`active_provider` also sets and persists a compatible `active_model` on that
provider (`modelIDForProviderSwitch`); setting `active_model` also persists
`active_provider` when its provider changed; clearing `execution.activity_timeout`
when `activity_warn_after` was set removes stale warn-after; legacy threshold
aliases clean up old keys. `active_provider`/`active_model` default layer is home.

### Strict load rules, live sync, and config watcher

**Strict load refusal (`goa config get/set` and watcher)**:
`goa config` CLI (`loadStrictConfigCLICascade`) and `ConfigWatcher` (`w.reload`)
load via `CascadeLoader.LoadWithReport()` and refuse to apply/publish when:
- `LoadWithReport` returns an error or `rep == nil`, or
- `rep.FallbackErr != nil` or `rep.UsedDefaults == true` (loader fell back to
  embedded defaults after an invalid non-team config error), or
- any real dropped/unreadable layer is reported in `rep.Dropped` — `goa config`
  CLI ignores `LayerProblem` entries whose `Source` file no longer exists on
  disk (`realDroppedConfigLayers`), whereas `ConfigWatcher` skips on
  `len(rep.Dropped) > 0` (`config/watcher.go`), or
- `/config:reload` specifically: `rep == nil || rep.FallbackErr != nil ||
  rep.UsedDefaults || len(rep.Dropped) > 0` (`loadStrictCascadeForReload`).

In-memory heals (`rep.Healed` non-empty — e.g. corrected invalid team policy
values or startup team-only recovery) have `FallbackErr == nil` and
`UsedDefaults == false` and **are** accepted by `goa config` CLI and the watcher
without failing the load; they are reported via warnings/heal reports and are
**never** written to YAML automatically unless the user accepts startup repair.
When `goa config get`/`set` or `/config:reload` refuses a broken file, existing
files stay byte-identical (exit 1 with stderr `goa config: <err>` for CLI, Flash /
`config reload failed: ...` for slash reload) and a running session keeps its
last-good config.

**What applies live (no restart) vs later** in a running session:

| Config change | Via `/config:set` (or `goa` tool `/config:set`) | Via YAML edit in interactive TUI (watcher) or `/config:reload` |
|---|---|---|
| `tools.enabled.*` toggles (and canonical toggle paths) | Live immediately (`ApplyToolToggleLive`, registry + `AgentManager.SetTools` + singleton reconcile); explicit set also clears session `explicitOff` for that tool | Live immediately via same diff sync (watcher only in interactive TUI; `/config:reload` works in sessions with host reload) |
| `tools.agent.*`, `tools.agent_swarm.*`, `tools.delegate_to.*` (incl. `.roles.*`) and `orchestrator.*` | Pool roles reconfigured (`reconfigurePoolRolesLive`); **new** `agent`, `agent_swarm`, `delegate_to`, and orchestrator runs read live config per call / at run start | Same live snapshot publish + pool reconfigure; in-flight orchestrator runs keep their per-run role `oCfg` snapshot |
| `multi_agent.*` and `thinking_levels.*` | Pool roles + companion limits live (`SetGoaConfig`, `ReconfigurePoolRolesFunc`); `thinking_levels.main_agent` also applies session `RestoreThinkingLevel`; explicit `multi_agent.enabled` also switches workflow mode and session `AgentDrivenEnabled` (persisting for explicit set) | Same live sync with `explicitKey == ""` (`multi_agent.enabled` diff also switches workflow/session agent-driven); session thinking level left untouched when `thinking_levels` unchanged |
| `active_model` / `active_provider` | Immediate session model switch (`pm.SetActive` + stream options + pool reconfig); `active_provider` set also switches to a model on that provider | External reload/watcher/snapshot apply uses `keepSessionSelection()` — preserves user's current session `/model` choice instead of stomping it with file `active_model` |
| `teams.active` | Live activation (`Activate(new)`) when non-empty; clearing `teams.active` (`""`/remove) deactivates **only if** current session active team is still that config team (`shouldDeactivateOnEmptyTeamActive`) — a manually `/team:activate other` team survives | Manual `/team` activations survive external reloads where `teams.active` is unchanged; when `teams.active` changes, activates new value or deactivates per same rule |
| `teams.definitions.*` changed while `teams.active` unchanged | Updates team manager config and **marks active team drifted** (`MarkDrift`) — does **not** overwrite session model/mode/review mid-turn; apply with `/team:sync` or `/team:activate <name>` | Same drift marking (or `UpdateConfig` in host apply); applies on next activation / `/team:sync` |
| Session leaf keys (`tools.strip_ansi`, `execution.*` runtime keys, `context_compression.*`, `goals.*`, `mode.*`) | Live via `syncAgentSessionRuntimeConfig` / host apply where wired | Live via same snapshot diff sync (subject to each section's live hooks) |
| `tui.max_scrollback_lines` | Written to YAML + published in live config snapshot, **not** applied to open chat viewport | **Next TUI start only** (read at `internal/app/tui.go` startup) |
| `smartsearch` (`tools.smartsearch.enabled`) | Persisted to project YAML; **restart required** for tool registration change | **Restart required** |
| `generate_image` toggle when provider capability gate blocks | `ToolToggleRestartRequired` tolerated when blocked by provider capability gate (`ToolGateReasonText != ""`); provider capability changes refresh registration | Provider capability / `image_generation` gate changes refresh imagegen tool registration via `applyHostConfigOnly` |
| `orchestrator.retention.*` | Persisted to YAML and live config snapshot updated; running cleanup goroutine reads boot `s.cfg` (see retention note) | **Restart** for cleanup goroutine schedule/threshold change |

**Interactive TUI `ConfigWatcher` (`config/watcher.go`, started by
`startConfigWatcher` only for interactive TUI — never headless, ACP, dream,
export, or `goa config` CLI)**:
- Watches `CascadeLoader.WritableConfigPaths()`: `<H>/.goa/config.yaml`,
  `<P>/.goa/config.yaml`, and `<P>/.goa/config.local.yaml` — or `<H>/.goa/config.yaml`
  plus `<path>` when `--config <path>` is used.
- Uses `fsnotify` on existing parent directories and pre-registers writable base
  filenames per watched directory, so a **late-created `config.local.yaml`**
  inside an already-existing `.goa` directory is caught on the debounce. Only a
  late-created `.goa` **directory itself** waits for the periodic directory
  rescan (`WatcherDirRescan = 2s`).
- Debounce: `WatcherDebounce = 100ms` (rapid save bursts coalesce). Unchanged
  file bytes are skipped via content cache.
- On clean load (`err == nil`, `rep != nil`, `FallbackErr == nil`,
  `UsedDefaults == false`, `len(rep.Dropped) == 0`), delivers new config to the
  command loop (`applyReloadedConfig` → `applyLiveConfigSnapshot(cfg,
  keepSessionSelection())` under `configApplyMu`) using the same `SyncRuntimeConfigDiff`
  + `applyHostConfigOnly` pipeline. On broken load, skips publishing and keeps
  last-good config (and prior content cache so a later valid write re-triggers).
  Works mid-turn without cancelling the active model stream.

For `goa config` CLI exact commands, flags, stdout/stderr formats and exit codes,
see `goa://CLI` (`Configuration CLI (goa config)`).