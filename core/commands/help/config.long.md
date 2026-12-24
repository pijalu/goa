<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Usage:
  /config                                  Open the interactive settings menu
  /config:get [<key>]                      Read a key's live value and source layer, or summarize sections
  /config:set <key> <value>                Set a key atomically (validated, persisted, live-synced)
  /config:schema [<filter>]                List settable key patterns with example syntax
  /config:remove <key>                     Remove a key or local override
  /config:remove provider <id>             Remove a provider (and its models)
  /config:remove model <id>                Remove a model
  /config:add provider <id> <endpoint> [api-key]
  /config:add model <id> <provider-id> <model-name>
  /config:reload                           Reload config from all cascade layers
  /config:temp <setting> <on|off>          Session-only loop-detector override (not persisted)

Subcommands accept either colon separators (/config:set:key:value) or a space
between subcommand and key (/config:set key value). Values are taken verbatim
from the raw command line after <key>:
  - Only ONE separator space after the key is consumed for the space form
    (/config:set prompt a  b keeps two spaces in "a  b"). Interior multiple
    spaces and colons (URLs like http://localhost:8080/v1, JSON text) are
    preserved verbatim; only trailing newlines are stripped.
  - Colon form /config:set:<key>:<value> keeps everything after the second
    colon verbatim.
  - Strings may be unquoted or wrapped in one pair of double quotes.

Persistence layers (cascade: home → project → local → env → CLI flags):
  - teams.active writes to the LOCAL layer <project>/.goa/config.local.yaml.
    Setting teams.active to "" or running /config:remove teams.active removes
    the local override; if a lower layer still sets teams.active it remains
    visible on reload and the confirmation reports
    "local override removed; lower layer teams.active = <name> remains".
  - Tool enable flags (tools.enabled.<name>, canonical flag paths such as
    tools.enabled.clarify_disabled) write to the PROJECT layer
    <project>/.goa/config.yaml at the tool's canonical flag path and stored
    (un-inverted for flags like clarify_disabled) boolean, matching /tools
    and /config → Tools. For example tools.enabled.ask_user_question false
    stores tools.enabled.clarify_disabled: true on the project layer.
  - Project-scoped keys execution.auto_heal_tool_calls and
    tools.image_generation.* (including tools.image_generation.enabled) write
    to the project layer <project>/.goa/config.yaml.
  - All other keys write to the HOME layer ~/.goa/config.yaml (home dir from
    GOA_HOME when set, else $HOME/.goa), except:
      * Whole map entries (orchestrator.roles.<name>,
        orchestrator.templates.<id>, teams.definitions.<name>,
        tools.<agent|agent_swarm|delegate_to>.roles.<role>) are written as the
        COMPLETE entry so editing one leaf never drops sibling fields on
        reload. A whole entry updates at the highest-precedence layer
        (local > project > home) that already defines it, else home.
      * Sequence elements (providers.<id>.<field>, models.<id>.<field>, and
        whole-element removes) update the complete element in the layer
        sequence that contains that element id.
  - active_provider and active_model stay paired in home config: switching
    active_provider also persists the resolved active_model for that provider,
    and switching active_model also persists its active_provider when the
    provider changed.

Set keys and examples:
  active_provider, active_model, thinking_level (alias for
  thinking_levels.main_agent; values off, minimal, low, medium, high, xhigh),
  thinking_levels.main_agent, execution.mode (yolo|solo|confirm|review),
  execution.max_tool_calls, execution.max_tool_repeat (alias for
  execution.max_tool_repeat_total), execution.activity_timeout,
  execution.activity_warn_after, tui.theme,
  tui.transparency.show_thinking, tui.transparency.thinking_collapsed,
  logging.level, logging.file, orchestrator.roles.<role>.<field>,
  orchestrator.templates.<id>, teams.definitions.<name>, teams.active,
  tools.enabled.<tool>, tools.agent.model, tools.agent.roles.<role>.model,
  context_compression.per_model.<model-id>.<field>.
  Run /config:schema (or goa config schema) for the full machine-readable
  catalog of patterns and examples.

Atomic apply, live sync, and rollback:
  /config:set validates the candidate on a copy first (typed setters, full
  Config.Validate including team definitions and bindings, teams.active
  existence, and stall window vs warning pair rules). It then persists to the
  target layer, applies the runtime diff on the command loop without a second
  persist, and publishes the new immutable live snapshot. If validation,
  persistence, or live sync fails, disk (exact prior file bytes on cascade
  files), live runtime state, and the live snapshot roll back and an error is
  reported via Flash and a chat system message. Successes print
  "Set <key> = <value>" and refresh the footer.

With 'get', <key> prints '<key> = <formatted value> (layer: <layer>, file: <path>)'
using the current live snapshot. Omitting <key> prints a non-interactive
summary (settable pattern count and top-level sections) — it never opens a
selector.
With 'schema', lists settable key patterns as '<pattern> — <summary> (e.g. ...)',
optionally filtered by a substring.
With 'remove', '/config:remove <key>' removes a config key or override (such as
orchestrator.roles.<name> or teams.active); 'provider <id>' and 'model <id>'
keep their dedicated removal behavior.
With 'reload', reloads config from all cascade layers and syncs live runtime
sections and the live snapshot without mutating the old config struct in place
(distinct from /reload, which only reloads skills and AGENTS.md context files).

Orchestrator settings can be set directly with /config:set (for example
orchestrator.roles.coder.model, orchestrator.roles.coder.prompt,
orchestrator.templates.<id>, orchestrator.defaults.topology,
orchestrator.default_template) or via the interactive menu
/config → Orchestrator → Templates and sibling pages:
  Roles          Global role bindings (orchestrator.roles) on "Orchestrator roles:":
                 sorted role rows (description "binding · thinking [(N tools)]") are
                 Editable and deletable; "— add role —" is NonDeletable. Selector
                 list hotkeys (with empty search filter): "+" (or "— add role —")
                 runs the add wizard (Role name: → model → thinking level →
                 Role prompt (<name>): preset picker) and writes home config only
                 after all steps succeed (cancel at any step writes nothing); "-"
                 or Delete asks "Remove role <name>?" (default no), saves and
                 reopens the list without disturbing back history; "e" or Enter
                 opens "Edit role <name>:" detail.
                 Global role detail rows (no separate free-text Provider row):
                   Model & provider   atomic "Role model (<name>):" picker offering
                                      "main (same as default — active session model)"
                                      first, then configured catalog models (provider
                                      resolved from the model's models[].provider),
                                      then "— other model —" (provider model list or
                                      custom model string). Chosen model must be "main"
                                      or in models: — unconfigured IDs flash an error
                                      and leave the role unchanged; never auto-added
                                      to models:. Also used by template roles.
                   Thinking level     (inherit) or off, minimal, low, medium, high, xhigh
                   Instructions / prompt
                                      opens "Role prompt (<role>):" preset picker:
                                        - orchestration (key "orchestrator"): coordinator
                                          ownership + default orchestrator prompt
                                        - reviewer: default reviewer prompt + embedded
                                          reviewer mode "When reviewing:" checklist +
                                          STATUS: PASS/APPROVE vs ISSUES/CHANGES_REQUESTED
                                        - executor: default executor prompt + adapted
                                          coding-posture mode (risk posture choice +
                                          "Priority:" section)
                                        - Keep current prompt (when non-empty), Custom
                                          prompt… ("Custom role prompt (<role>):"),
                                          (no extra prompt) (clears role.prompt).
                                      Presets render {{.Role}} for the actual role name
                                      from embedded prompts/orchestrate/preset_<key>.md
                                      (or <prompts.dir>/orchestrate/preset_<key>.md when
                                      present; reused mode bodies come from embedded
                                      defaults). Picking one stores rendered inline text
                                      in role.prompt. Initial highlight follows exact
                                      preset text match, else non-empty → Keep current,
                                      empty → role-name match (orchestrator/coordinator/
                                      lead, reviewer/review, executor/coder/developer),
                                      else Custom prompt…. On newly added roles with
                                      empty allowed_tools, choosing reviewer preset
                                      also suggests built-in read-only reviewer tools.
                   Allowed tools      comma-separated tool allowlist
                   Remove role        confirmed (default no)
                 Role names are case-insensitive, stored lowercase, no whitespace or
                 ':', '/', '\'; duplicate case variants are rejected. Per-role prompts
                 apply to coordinator and specialist roles (inline prompt wins over
                 <promptDir>/orchestrate/roles/<role>.md, where promptDir is prompts.dir
                 or else <project>/.goa/prompts).
  Templates      Named orchestration templates (default_template + topology + optional
                 entry_role + roles). "Orchestrator templates:" lists sorted effective
                 IDs (<id> (default) marker on default_template) plus built-in "default"
                 unless user-overridden (labelled "default (built-in)", NonDeletable until
                 a user override exists), then "+ New template" and "Default template".
                 "Default template" row opens "Default template:" selector offering
                 sorted effective template IDs plus "customized" and "(none)"
                 (clears default_template; default_template: "default" is valid via
                 effective templates). All rows in "Default template:" are NonDeletable.
                 Picking an existing ID or "(none)" writes once and goes back.
                 "customized" opens the customized model wizard on base template
                 <baseID> (current default_template when present in effective
                 templates, else built-in "default") — never touches active_model:
                   * "Customize models (<baseID>):" lists roles with "<binding> · <level>"
                     plus "same as default for all roles" (sets every draft role to
                     model main, provider ""), "Review & save…", and "Cancel".
                   * Role row → "Role model (<name>):" then
                     "Role thinking level (<name>):"; commits model/provider/
                     thinking_level to draft only when both succeed (validated
                     thinking level; cancel either step keeps role unchanged).
                   * "Review & save…" → multiline "Review & save models (<baseID>):"
                     (one "  <role>: <binding> · <level>" line per role) with:
                       - Save as <baseID> user override & set default
                       - Save as new template & set default
                       - Save as new template only (keeps current default_template)
                       - Back to bindings / Cancel
                     New-template targets prompt "Template ID:" validated for the
                     free-form ID rules below and non-existence in effective templates
                     (invalid input flashes and re-prompts). Save validates the full
                     candidate and writes once to home config; failure flashes and
                     stays on Review; higher-precedence project/local overrides are
                     reported. Cancel/Esc returns to "Default template:" with no write.
                 Template detail ("Template <id>:") offers Edit template (built-in
                 non-overridden "default" instead shows "Create user override in
                 editor", and deleting its user override restores the built-in),
                 Set as default template / Clear default template (toggles
                 default_template directly), Topology (direct picker), Request role
                 (entry_role) summary, Role: <name> summary rows, and Delete template
                 (user-owned only, confirmed; deleting the default also clears
                 default_template in the same save).
                 Keys "+" (or "+ New template") open the creation wizard; "-" or Delete
                 on a user template asks "Delete template <id>?" (default "no") and
                 reopens this list on confirm or cancel. Non-deletable rows (action
                 rows, detail rows, default-picker rows, built-in non-overridden
                 "default") have NonDeletable set: "-"/Delete are consumed without
                 emitting and "- delete" is hidden when nothing is deletable.
                 Template IDs are free-form (case-sensitive, 1-64 runes, no leading or
                 trailing whitespace, first rune Unicode letter/digit, remaining
                 letters/digits/ASCII space/'.'/'_'/'-'; e.g. "My orchestrator"),
                 unlike role names which forbid spaces. Creation is roles-first:
                 "Template ID:" → "Template roles (<id>):" roles list ("Continue" row)
                 → "Template topology:" → draft hub ("New template <id>:"); editing
                 via Edit template opens the hub ("Edit template <id>:") directly.
                 Draft hub rows: Topology (hub | fanout | pipeline), Request role
                 (entry_role, template override of defaults.entry_role; auto option
                 inherits defaults.entry_role), Roles (summary "N role(s): ...",
                 opens roles list with "Done" row), Default template ("Default
                 template on save:": Keep current default / Set as default template /
                 Clear default template), Save template, and Cancel.
                 Roles list "Template roles (<id>):": sorted role rows (Editable,
                 deletable in draft, "binding · prompt summary" description) plus
                 NonDeletable "+ Add role" and "Continue"/"Done". With empty filter:
                   + or "+ Add role" opens known-role dropdown "Add role (<id>):":
                     known built-in roles orchestrator, reviewer, executor not
                     already in draft (canonical match; description previews the
                     associated preset prompt summary), then global roles from
                     orchestrator.roles not already in draft ("binding · prompt
                     summary"), then "Custom role name…".
                   - or Delete removes the highlighted role from the DRAFT immediately
                     (no confirmation, zero writes), highlights a neighbor role, and
                     clears draft entry_role if it pointed at the removed role.
                   e (or Enter) opens "Role <name>:" draft role editor: Model &
                   provider (atomic picker above), Thinking level, Instructions /
                   prompt (same preset picker as global roles), Allowed tools,
                   Context window, Max tokens, Remove role (confirmed, updates draft
                   and clears matching draft entry_role), and Back to roles list.
                 Adding from the dropdown buffers name + model ("Role model (<name>):")
                 → thinking level → Role prompt (<name>): into a pending role and
                 commits it to draft.Roles only at the end: built-in roles start
                 with model main and their associated preset prompt prefilled;
                 global roles copy their full binding (main model and matching
                 preset fallback filled when blank) for confirmation; Custom role
                 name… prompts "Role name:" first. Cancel at any sub-step returns
                 to the roles list with nothing added. Every draft page mutates
                 only the in-memory draft — writes happen once on "Save template"
                 after strict validation (ValidateOrchestratorTemplatesForUse +
                 catalog model check), or zero times on Cancel.
  Request role   Global defaults.entry_role picker ("Request-receiving role
                 (entry_role) (defaults.entry_role):") over "auto (orchestrator)"
                 plus roles in orchestrator.roles (sorted canonical lowercase
                 names, NonDeletable). Selects the hub coordinator role that
                 receives the objective and gets delegate/rework/ask_user +
                 read-only default tools. Template entry_role overrides
                 defaults.entry_role for that template.
  Pool           Max total agents (embedded default 8; pool treats 0 as unlimited,
                 though layer merge ignores 0) and Max agents per model rules (>=1).
  Defaults       Default topology picker: hub (embedded default), fanout, or pipeline.
                 (idle_summarize_seconds is settable via /config:set — see below.)
  Retention      Enabled (default true) and Retention days (default 7): finished
                 runs last updated >Days ago are deleted at startup and hourly.
                 Retention settings merge from YAML layers and persist to home.
  orchestrator.defaults.idle_summarize_seconds (>= 0 integer, settable via
  /config:set orchestrator.defaults.idle_summarize_seconds <seconds>, not on this
  menu page): idle seconds before an orchestration model summarizes its context
  to avoid provider cache expiry. Unset (null or "null") uses an explicit
  context_compression.idle_summarize.delay_seconds or default 300 (5 minutes);
  0 explicitly disables orchestration idle summarize. Uses TriggerPercent: 0 (any
  non-empty history, even on unknown context windows). /config:set applies the
  value to the live config snapshot; run /config:reload after hand-editing YAML.
  See /orchestrate?? for template selection syntax and selection/precedence rules.

Examples:
  /config                    Open settings menu
  /config:get                Summarize settable keys and top-level sections
  /config:get teams.active   Show active team, its layer, and its file
  /config:get:tools.enabled.agent
  /config:schema             List all settable key patterns and examples
  /config:schema orchestrator.roles
  /config:set execution.mode confirm
  /config:set tui.theme light
  /config:set tui.transparency.thinking_collapsed off
  /config:set teams.active qa-pair            Writes <project>/.goa/config.local.yaml
  /config:set teams.active ""                 Removes local teams.active override
  /config:remove teams.active                 Removes local override (reveals lower layer)
  /config:set tools.enabled.agent true        Writes project config via canonical flag path
  /config:set tools.enabled.ask_user_question false
  /config:set:tools.agent.model:qwen-local
  /config:set providers.p-one.endpoint http://127.0.0.1:11434/v1
  /config:set orchestrator.roles.coder.model qwen-local
  /config:set orchestrator.roles.coder {"model":"qwen-local","thinking_level":"high","prompt":"Be concise: review first."}
  /config:set orchestrator.roles.coder.prompt Use  two spaces and http://host:port verbatim
  /config:set thinking_level high
  /config:add provider local http://localhost:1234/v1
  /config:add model qwen local qwen/qwen3.5-9b
  /config:remove provider lmstudio
  /config:remove model qwen
  /config:remove orchestrator.roles.myrole
  /config:reload
