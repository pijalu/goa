<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Usage: /config[:set <key> <value> | :add <provider|model> ... | :remove <provider|model> <id> | :reload]

Note: after the subcommand, keys and values are space-separated (the config
command re-splits on whitespace), e.g. /config:set execution.mode confirm.

Without arguments, opens an interactive settings menu.
With 'set', updates a configuration key. Keys use dotted notation:
  active_profile, active_provider, active_model
  execution.mode, execution.max_tool_calls, execution.max_tool_repeat
  tui.theme
  tui.transparency.show_thinking, tui.transparency.thinking_collapsed
  logging.level, logging.file

With 'add', register a new provider or model:
  /config:add provider <id> <endpoint> [api-key]
  /config:add model <id> <provider-id> <model-name>

With 'remove', remove a provider or model:
  /config:remove provider <id>
  /config:remove model <id>

With 'reload', reloads config from all cascade layers (distinct from /reload,
which only reloads skills and AGENTS.md context files).

Orchestrator settings (not supported by 'config:set'; use the interactive menu
/config → Orchestrator, which writes home config and updates the live session):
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
                 (idle_summarize_seconds is YAML-only — see below.)
  Retention      Enabled (default true) and Retention days (default 7): finished
                 runs last updated >Days ago are deleted at startup and hourly.
                 Note: orchestrator.retention is not merged from YAML layers on
                 load, so changes here apply to this session only and revert to
                 embedded defaults on restart or /config:reload.
  YAML-only orchestrator.defaults.idle_summarize_seconds (>= 0 integer, not in this
  menu and not supported by config:set): idle seconds before an orchestration model
  summarizes its context to avoid provider cache expiry. Unset uses an explicit
  context_compression.idle_summarize.delay_seconds or default 300 (5 minutes); 0
  explicitly disables orchestration idle summarize. Uses TriggerPercent: 0 (any
  non-empty history, even on unknown context windows). Restart Goa or run
  /config:reload after hand-editing YAML.
  See /orchestrate?? for template selection syntax and selection/precedence rules.

Examples:
  /config                    Open settings menu
  /config:set execution.mode confirm
  /config:set tui.theme light
  /config:set tui.transparency.thinking_collapsed off
  /config:add provider local http://localhost:1234/v1
  /config:add model qwen local qwen/qwen3.5-9b
  /config:remove provider lmstudio
  /config:remove model qwen
  /config:reload
