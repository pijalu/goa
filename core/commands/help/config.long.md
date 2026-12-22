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
  Roles          Legacy role bindings: Model, Provider, Allowed tools, Remove role,
                 or add a role.
  Templates      Named orchestration templates (default_template + topology + roles):
                 sorted list (<id> (default) marker on the default), "+ New template",
                 "Default template" picker (or "(none)" to clear). Template detail
                 offers Edit template, set/clear default, and Delete template with
                 confirmation (deleting the default also clears default_template).
                 Draft editor: Topology (hub | fanout | pipeline), per-role Model &
                 provider (atomic picker), Thinking level ((inherit) or off..xhigh),
                 Instructions / prompt, Allowed tools, Context window, Max tokens,
                 and "Default template" choice on save (Keep current / Set as default
                 / Clear default). Writes only on "Save template" confirmation.
  Pool           Max total agents (embedded default 8; pool treats 0 as unlimited,
                 though layer merge ignores 0) and Max agents per model rules (>=1).
  Defaults       Default topology: hub (embedded default), fanout, or pipeline.
  Retention      Enabled (default true) and Retention days (default 7): finished
                 runs last updated >Days ago are deleted at startup and hourly.
                 Note: orchestrator.retention is not merged from YAML layers on
                 load, so changes here apply to this session only and revert to
                 embedded defaults on restart or /config:reload.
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
