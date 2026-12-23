<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Usage: /orchestrate[:subcommand][:key=value,...]  (aliases: /orch, /orchestration, /orchestrator)

Bare interactive /orchestrate (and /orchestrator) starts a run directly:
select template → enter objective → run. Management lives under /orchestrate:manage.
Each run gets a friendly name like happy.hare (or name=<name> when valid and unused).

Command syntax (colon router):
  The slash router splits on ':' only; space-only subcommands such as
  "/orchestrate manage", "/orchestrate new hub ...", or "/orchestrate list"
  are NOT resolved by the slash router — use "/orchestrate:manage" (or call
  parseOrchestrateInput with argument "manage"). Separate options with commas
  using key=value (e.g. topology=fanout,objective=<text>). Commas inside
  objective=... are preserved unless followed by another known key= option.
  A space before the first ':' is also accepted for template markers (see below).

Template selection (literal :template:<id> marker or template=<id> key):
  /orchestrate:template:xyz            Select template "xyz" for a new run.
  /orchestrate::template:xyz           Same literal :template:xyz marker after a double colon.
  /orchestrate:template=xyz            Explicit key=value spelling without "new".
  /orchestrate :template:xyz           Literal marker after a space (router splits space-before-colon head).
  /orchestrate new :template:xyz       Explicit "new" before a space, then :template:<id>.
  /orchestrate new template:xyz        Explicit "new" + template:<id> before a space/colon.
  /orchestrate:new:template:xyz        Colon-token form under "new".
  /orchestrate:new:template=xyz,objective=<text>
  /orchestrate:template:xyz,topology=fanout,objective=<text>
  /orchestrate:new:template=xyz,topology=fanout,objective=<text>

  Option tokens: "template" (case-insensitive) or "template:" / "template=" take the
  template ID from that token or the next token; ":template:<id>" is the literal marker.
  The key "template" is case-insensitive; the template ID is case-sensitive and must
  match ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$. Recognition is per router-split token:
  because the router splits on every ':', avoid ":template:" or "template:" inside
  an inline objective= string (enter such objectives at the Objective prompt instead).

  Template selection NEVER changes the active session model (or provider) and
  never rewrites orchestrator.roles or default_template. Roles bound to
  model: main resolve to active_model (and its provider, unless role.provider is
  set) on the cloned run configuration; other roles keep their own bindings.
  Built-in template "default" (hub: orchestrator, executor, reviewer; model: main
  and adapted prompts; read-only reviewer tools) is always available unless
  overridden by a user orchestrator.templates.default entry.
  Errors are explicit:
    - malformed/empty ID or duplicate template arguments (even the same ID twice)
    - extra colon components (e.g. :template:xyz:extra)
    - any template argument on a subcommand other than new (resume, delete, steer,
      list, tab, browser, status, or an unknown subcommand)
    - unknown template ID (lists sorted available IDs, or reports empty catalog)

Selection and precedence rules:
  - Explicit template argument: uses that template or fails (above). Skips the
    template picker. Prompts for objective when omitted/blank in an interactive
    host; noninteractive hosts fail with "missing required argument 'objective'".
  - Interactive new run without an explicit template (native TUI and WebUI both
    provide selector/input prompts): opens the "Orchestration template:" picker.
    A non-empty default_template that is missing from orchestrator.templates fails
    with an explicit error before opening the picker.
    Picker contents (when default_template is valid or unset):
      * template IDs in lexicographic order (includes built-in "default" unless
        user-overridden); default_template (when valid) is labelled
        "<id> (default)" and initially highlighted, built-in "default" is
        labelled "default (built-in)" and is NonDeletable; otherwise built-in
        "default" is initially highlighted
      * "Legacy roles / active model" (runs legacy orchestrator.roles, or synthesized
        active-model roles when orchestrator.roles is empty and active_model is set)
      * "+ New template" (always present, even with an empty catalog)
    Choosing a template or Legacy prompts for objective (unless already supplied)
    and starts the run on a non-empty objective; an empty objective starts nothing.
    "+ New template" opens the shared creation wizard, saves to home config only on
    explicit "Save template" confirmation, and returns to the picker preselecting
    the new ID WITHOUT starting a run. Cancelling the wizard discards the draft;
    cancelling/Escape on the picker starts no run and writes nothing.
  - Noninteractive new run without an explicit template (no selector/input
    callbacks; note CLI flag `goa --orchestrate <run-id>` is headless RESUME only,
    never a new run):
      no templates / no default_template → legacy orchestrator.roles behavior
      default_template set               → uses default_template (must exist)
      templates exist, no default set    → explicit error listing sorted template IDs
  - Topology precedence for a template run:
      explicit run topology (e.g. topology=fanout or topology:fanout)
      → template topology → orchestrator.defaults.topology → hub.
    Topologies are hub, fanout, or pipeline. Hub drives the request-receiving
    role chosen by template entry_role → orchestrator.defaults.entry_role →
    "orchestrator" (when present in resolved roles, else fanout fallback with a note).
  - Pool caps (pool.*), retention (retention.*), and run/activity timeouts
    remain global orchestrator settings — never template-scoped. Embedded
    defaults: max_total_agents 8 (pool treats 0 as unlimited, but layer merge
    ignores 0 so inherited caps are kept), defaults.topology hub, run_timeout 10m
    (1h fallback if empty/invalid), activity_timeout unset (2m fallback), and
    retention enabled with days 7 (finished runs last updated >7 days ago are
    cleaned at startup and hourly). Note: mergeOrchestrator does not currently
    merge retention from YAML layers, so YAML retention: keys are ignored on load
    and /config:reload; toggling Retention in /config applies to the running
    session only and reverts to the embedded true/7 defaults on restart.

Actions:
  /orchestrate                      Direct new-run flow (interactive): select template
                                    (built-in "default" preselected unless default_template
                                    is set) → objective prompt → start on active model.
                                    Noninteractive bare invocation prints usage text.
  /orchestrator                     Alias of /orchestrate (same bare direct flow and flags).
  /orchestrate:manage               Management menu ("Orchestrate manage:"): new, templates,
                                    roles, entry_role (request-receiving role), resume,
                                    list, delete, browser, steer. Esc from a config page
                                    opened here returns to "Orchestrate manage:".
  /orchestrate:new                 Start a new run (picker and/or objective prompt as above).
  /orchestrate:new:objective=<text>
  /orchestrate:new:topology=<hub|fanout|pipeline>,objective=<text>
  /orchestrate:new:name=<name>,objective=<text>
                                   Custom run name: lowercased; used only when it matches
                                   [a-z0-9._-]+ and is not already used by a persisted run,
                                   otherwise a generated friendly name is chosen.
  /orchestrate:list                Interactive selector of runs; picking one resumes it.
  /orchestrate:resume:id=<run-id>  Resume an unfinished run by run ID or friendly name
                                   (prompts if id omitted; reports and returns if already
                                   finished; template arguments are rejected).
  /orchestrate:delete:id=<run-id>  Delete a run (asks Yes/No unless confirm=true).
  /orchestrate:delete:id=*         Delete all runs (asks Yes/No unless confirm=true).
  /orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>
                                   Steer "all" (broadcast), "orchestrator" (alias "orch"),
                                   or a live agent ID. Missing id or message prompts
                                   interactively in UI hosts.
  /orchestrate:tab:<stats|conversation|1|2>
                                   Select internal run-view tab key stats/conversation
                                   (or 1-based index 1/2) and flash its label. The main
                                   chat transcript stays visible (see below).
  /orchestrate:browser             Open the two-pane run browser overlay (run list on the
                                   left, selected run details on the right; Esc or q closes).

Configuration and topology semantics:
  Request-receiving role (entry_role):
                                   Template entry_role and orchestrator.defaults.entry_role
                                   select the hub role that receives the user objective,
                                   delegate/rework/ask_user tools, coordinator system prompt,
                                   and steering. Set per template in the template editor
                                   "Request role (entry_role)" row or globally under
                                   /config → Orchestrator → Request role (entry_role) (or
                                   /orchestrate:manage → request role). Template entry_role
                                   must match a role key in template roles (case-insensitive)
                                   and takes precedence over defaults.entry_role.
  Role model "main":                model: main binds a role to the session's active_model
                                   (provider from role.provider, else model's provider, else
                                   active_provider) at run start only; it is never written
                                   over active_model and is exempt from dangling-model healing.
  Built-in "default" template:      Shipped hub template (orchestrator → executor → reviewer)
                                   with adapted prompts, model: main, and read-only reviewer
                                   tools. Always present in pickers and effective catalog.
                                   Non-deletable when built-in; "Edit" on its /config detail
                                   creates a user override in orchestrator.templates.default
                                   (deleting that user override restores the built-in).
  /config → Orchestrator → Templates
                                   Manage named templates: sorted list (including built-in
                                   default), detail view, create,
                                   edit topology/entry_role/roles/models/thinking/prompts/tools/token limits,
                                   set or clear default, and delete with confirmation (deleting
                                   the default template also clears default_template in the same
                                   save). Uses the same draft editor, validation, and provider+model
                                   picker as "+ New template" in /orchestrate. Edits are written
                                   to home config on explicit Save and applied to the running
                                   session's config; project/local layers with higher precedence
                                   override and are reported as overrides. Hand-edited YAML is
                                   read at startup (restart Goa to apply file edits; /reload only
                                   reloads skills and context files).
  Role bindings (template roles): model must be non-empty and (when models: catalog is
                                   non-empty) name a configured models[].id — or the sentinel
                                   "main" (active session model; provider optional and checked
                                   for existence when set). Other models require provider
                                   set, existing in providers:, and matching the model's
                                   provider. thinking_level is optional ("", off, minimal, low,
                                   medium, high, xhigh; empty inherits the model's level, else
                                   thinking_levels.default). context_window and max_tokens must
                                   be >= 0. Role names must be non-empty, trimmed, and contain
                                   no whitespace, control chars, ':', '/', or '\'. Adding a
                                   role collects name, model/provider (including main),
                                   thinking_level, and its own prompt ("a role = a prompt");
                                   cancelling at the prompt step leaves the draft/roles
                                   unchanged. Role prompt instructions (inline prompt= or
                                   <prompts dir>/orchestrate/roles/<role>.md; inline wins)
                                   apply to specialist roles and as extra coordinator
                                   instructions on the entry role. Global orchestrator.roles
                                   also edit model/provider/thinking_level/prompt/tools under
                                   /config → Orchestrator → Roles. fanout and pipeline require
                                   at least one role other than the reserved "orchestrator" role.
  Topology execution:             hub drives the request-receiving role (entry_role) in one
                                   persistent conversation with delegate/rework tools for
                                   specialist roles and read-only default coordinator tools.
                                   Specialists receive hub_specialist + role prompt and finish
                                   with the STATUS: PASS / ISSUES / BLOCKED handoff contract.
                                   fanout runs every managed role (all roles except the
                                   coordinator and "orchestrator") once in parallel against
                                   the objective.
                                   pipeline runs managed roles sequentially in lexicographic
                                   (sorted role-name) order, feeding each role's last message
                                   plus the original objective to the next stage — not YAML
                                   or map insertion order.
  Startup dangling-model healing: When models: is non-empty at config load, a non-empty
                                   role model (legacy or template, other than "main") referencing an unconfigured
                                   model ID is rebound to active_model (if configured, else
                                   models[0].id) with a startup warning so a deleted model
                                   does not block startup; role.provider is NOT rewritten.
                                   Direct validation (Config.Validate and CRUD/draft save)
                                   still rejects unknown model IDs.
  Legacy default roles:           Legacy runs with no orchestrator.roles and active_model set
                                   synthesize orchestrator, coder, and reviewer roles on
                                   active_model and flash a notice; template runs never do.
  Goal binding:                   New runs in a host with a goal manager (TUI and WebUI server)
                                   bind a goal for the run objective automatically. goal=<text>
                                   is accepted as a key for forward compatibility.

Snapshot resume and provenance:
  New runs persist provenance (config_source: template or legacy, template ID when
  template-sourced, snapshot_version: 1, config_digest SHA-256 of canonical JSON) and
  a deep copy of resolved roles + topology in run_started.payload.resolved_config
  BEFORE any agent/provider turn starts (a failed write aborts startup). The
  templates catalog and default_template are omitted from resolved_config, and
  provider credentials are never included.
  Interactive (/orchestrate:resume:id=<run-id>) and headless (`goa --orchestrate <run-id>`)
  resume share restoration from that snapshot, so later template edits/deletion do
  not alter a resumed run (missing templates are informational provenance only).
  Malformed snapshot data fails explicitly rather than falling back. Old logs without
  resolved_config resume with current global roles plus the saved topology. Pool
  limits, retention, and run/activity timeouts stay on current global config.

Live run view and steering:
  While a run is active the chat viewport stays visible and streams labelled agent
  blocks (thinking, content, tool calls and results) with lifecycle markers such as
  "▶ role (model) started", delegated "↳ role ← task" cards, and turn/finish markers.
  The footer below the input line shows per-role aggregate stat lines (up to the 5
  most recent distinct roles, grouped by role) using the standard footer format
  (model/provider, thinking level, token/cache/tool/context counters).

  Per-delegation views: delegated specialists also register per-delegation views on
  the multi-agent tab strip above the editor. Switch them with Tab / Shift+Tab (or
  Alt+] / Alt+[; Tab yields to a visible completion popup), jump with Alt+1..Alt+9,
  or use /agent:tab:<id|label>. Use /agent:replay to re-emit the active tab's history.

  Steering: the orchestration steering target defaults to "all" and is independent
  of tab selection. Press Ctrl+x to open the steering-target picker (all, live agent
  targets; jump by number or arrow+Enter, Esc cancels). The input editor title shows
  the selected target ("steer all" or "steer <role>" inside the border). Non-slash
  text submitted in the editor while an orchestration view is active steers that
  target (slash-prefixed input runs as commands). Explicit /orchestrate:steer
  commands work at any time.

Examples:
  /orchestrate:template:review
  /orchestrate :template:review
  /orchestrate:new:template=review,topology=fanout,objective=Refactor auth layer
  /orchestrate:new:topology=fanout,objective=Refactor auth layer
  /orchestrate:resume:id=happy.hare
  /orchestrate:delete:id=happy.hare,confirm=true
  /orchestrate:steer:id=all,message=consider edge cases
  /orchestrate:steer:id=coder-1,message=use bcrypt

Aliases: /orch, /orchestration, /orchestrator
