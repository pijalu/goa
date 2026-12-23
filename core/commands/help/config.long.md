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
  Roles          Legacy role bindings (orchestrator.roles): role detail edits Model
                 (including "main" = active session model), Provider, Thinking level,
                 Prompt (inline role instructions — "a role = a prompt"), and Allowed
                 tools, plus Remove role (confirmed). "— add role —" asks name → model
                 (main offered first) → thinking level → prompt atomically; cancel at
                 any step writes nothing. Role names are case-insensitive and stored
                 lowercase; duplicate case variants are rejected. Per-role prompts
                 apply to coordinator and specialist roles (inline prompt wins over
                 <promptDir>/orchestrate/roles/<role>.md, where promptDir is prompts.dir
                 or else <project>/.goa/prompts).
  Templates      Named orchestration templates (default_template + topology + optional
                 entry_role + roles). Sorted list from effective templates (<id>
                 (default) marker on default_template) plus built-in "default" unless
                 user-overridden (labelled "default (built-in)", NonDeletable until a
                 user override exists; its detail offers "Create user override in
                 editor", and deleting the user override restores the built-in).
                 "Default template" picker sets default_template or "(none)" clears
                 it (default_template: "default" is valid via effective templates).
                 Template detail offers Edit template, Request role (entry_role),
                 set/clear default, and Delete template with confirmation (deleting
                 the default also clears default_template).
                 Keys "+" (or "+ New template") open the creation wizard; "-" or Delete
                 on a user template asks "Delete template <id>?" (default "no") and
                 reopens this list on confirm or cancel. Non-deletable rows (action
                 rows, detail rows, default-picker rows, built-in non-overridden
                 "default") have NonDeletable set: "-"/Delete are consumed without
                 emitting and "- delete" is hidden when nothing is deletable.
                 Draft editor: Topology (hub | fanout | pipeline), Request role
                 (entry_role, template override of defaults.entry_role), per-role
                 Model & provider ("main" plus atomic catalog picker), Thinking level
                 ((inherit) or off..xhigh), Instructions / prompt, Allowed tools,
                 Context window, Max tokens, and "Default template" choice on save
                 (Keep current / Set as default / Clear default). Adding a role asks
                 name → model → thinking → prompt atomically. Writes only on
                 "Save template" confirmation.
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
