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
  The key "template" is case-insensitive; the template ID is case-sensitive and is
  free-form (config.ValidateOrchestratorTemplateID): 1-64 runes, no leading or
  trailing whitespace, first rune a Unicode letter or digit, remaining runes letters,
  digits, ASCII space (' '), '.', '_' or '-'. So names like "My orchestrator" or
  "Équipe QA" work alongside "review":
    /orchestrate:template:My orchestrator
    /orchestrate:template:My orchestrator,topology=fanout
    /orchestrate:template=My orchestrator
    /orchestrate:new:template=My orchestrator,topology=pipeline
    /orchestrate:new:template:My orchestrator
  Empty IDs, leading/trailing whitespace, leading '.' or '-', tabs, and characters
  such as ',' (reserved for option tails), ':', '/', '\', '=', or '$' are rejected.
  Extra colon components (e.g. :template:xyz:extra) also fail. Recognition is per
  router-split token: because the router splits on every ':', avoid ":template:" or
  "template:" inside an inline objective= string (enter such objectives at the
  Objective prompt instead).
  Tab completions propose ONLY clean template:<id> (or new:template:<id>)
  values — never double-colon "::" values or "select an orchestration template"
  placeholder rows — sourced from effective templates (configured templates
  plus built-in "default" unless user-overridden), matched case-insensitively.
  Completion works across spaces in template IDs: typing
  "/orchestrate:template:My " keeps the completion popup open over the template
  prefix, continues filtering as you type (e.g. "orche"), and Tab inserts the
  whole "template:My orchestrator" token (replacing the full slash-line prefix
  once, with no duplicated fragments). Full-line template completion is scoped
  to template arguments only, so objective text such as
  "/orchestrate:new:objective=Fix race condition" still completes last-word tokens.
  The parser still accepts every literal :template:<id> form listed above.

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
    A non-empty default_template that is missing from effective templates
    (orchestrator.templates plus built-in "default" unless user-overridden)
    fails with an explicit error before opening the picker.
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
    "+ New template" opens the shared creation wizard (Template ID: → roles list
    Template roles (<id>): with Continue → Template topology: → New template <id>:
    hub → Save template), saves to home config only on explicit "Save template"
    confirmation, and returns to the picker preselecting the new ID WITHOUT
    starting a run. Cancelling the wizard discards the draft; cancelling/Escape
    on the picker starts no run and writes nothing.
  - Noninteractive new run without an explicit template (no selector/input
    callbacks; note CLI flag `goa --orchestrate <run-id>` is headless RESUME only,
    never a new run). Checks user orchestrator.templates (built-in "default" is
    in effective templates, not auto-chosen noninteractively):
      user templates empty / no default_template → legacy orchestrator.roles
        (to use built-in default noninteractively, set default_template: default)
      default_template set                       → uses default_template (must exist)
      user templates non-empty, no default set   → explicit error listing sorted
        user template IDs
  - Topology precedence for a template run:
      explicit run topology (e.g. topology=fanout or topology:fanout)
      → template topology → orchestrator.defaults.topology → hub.
    Topologies are hub, fanout, or pipeline. Hub coordinator (entry_role) is
    template entry_role → orchestrator.defaults.entry_role → "orchestrator",
    resolved via ResolveEntryRole (canonical lowercase; falls back to
    "orchestrator" when configured entry_role is absent from resolved roles);
    runHub falls back to runFanout only when that coordinator role is also
    missing from resolved roles.
  - Pool caps (pool.*), retention (retention.*), and run/activity timeouts
    remain global orchestrator settings — never template-scoped. Embedded
    defaults: max_total_agents 8 (pool treats 0 as unlimited, but layer merge
    ignores 0 so inherited caps are kept), defaults.topology hub, run_timeout 10m
    (1h fallback if empty/invalid), activity_timeout unset (2m fallback), and
    retention enabled with days 7 (finished runs whose UpdatedAt is older than
    days are cleaned at startup and every 60 minutes when enabled and days > 0).
    Retention
    merges from YAML layers per explicitly stated key (enabledSet/daysSet):
    enabled: false overrides true while omitted days inherits 7, and days: 0
    overrides 7 while omitted enabled inherits true. Setting enabled: false or
    days: 0 disables pruning (runs kept forever); days < 0 fails validation. The
    background cleanup goroutine reads the boot config snapshot (s.cfg), so
    changed retention values persist to YAML and update the live config snapshot
    immediately via /config:set or /config:reload and apply to cleanup after a
    restart.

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
                                   Steer "all" (broadcast, wakes delegation wait and
                                   ask_user), "orchestrator" (aliases "orch", coordinator
                                   entry role, or live coordinator AgentID such as
                                   "orchestrator-1"; resumes ask_user), or a live specialist
                                   agent ID (buffers without ask_user resume). Missing id
                                   or message prompts interactively in UI hosts.
  /orchestrate:tab:<stats|conversation|1|2>
                                   Select internal run-view tab key stats/conversation
                                   (or 1-based index 1/2) and flash its label. The main
                                   chat transcript stays visible (see below).
  /orchestrate:browser             Open the centered two-pane run browser overlay:
                                   exact-width box with aligned ┌─┬─┐ / ├─┼─┤ / └─┴─┘
                                   junctions, padded left/right panes, and footer
                                   ("loaded ...") inside the box above the bottom
                                   border. Up/Down arrows select a run; q, Esc, or
                                   Ctrl+C closes it (Enter does not close/resume).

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
                                    and takes precedence over defaults.entry_role. For
                                    fanout/pipeline the coordinatorRole() is fixed to
                                    "orchestrator" and managedRoles() excludes both
                                    coordinatorRole() and "orchestrator" (sorted).
  Role model "main":                model: main binds a role to the session's active_model
                                    (provider from role.provider, else model's provider, else
                                    active_provider) at run start only; it is never written
                                    over active_model and is exempt from dangling-model healing.
  Built-in "default" template:      Shipped hub template (orchestrator → executor → reviewer)
                                    with role-specific prompts (the same orchestration /
                                    reviewer / executor preset bases), model: main, and
                                    read-only reviewer tools. Always present in pickers and
                                    effective catalog. Non-deletable when built-in;
                                    "Create user override in editor" on its /config detail
                                    creates a user override in orchestrator.templates.default
                                    (deleting that user override restores the built-in).
  /config → Orchestrator → Templates
                                    Manage named templates on "Orchestrator templates:":
                                    sorted effective IDs (labelled "<id> (default)" and/or
                                    "default (built-in)"), "+ New template", and a
                                    "Default template" row that opens the "Default template:"
                                    selector. That selector offers every effective ID plus
                                    "customized" (opens the customized model wizard below)
                                    and "(none)" (clears default_template). Picking an ID or
                                    "(none)" writes once and returns to its caller.
                                    Template detail ("Template <id>:") offers Edit template
                                    (Create user override in editor for built-in default),
                                    Set as default template / Clear default template (toggles
                                    default_template directly), Delete template (user-owned,
                                    confirmed; deleting the default also clears
                                    default_template in the same save), Topology (direct
                                    edit), Request role (entry_role) summary, and read-only
                                    Role: <name> summary rows. Shared draft editor, roles-first
                                    creation, known-role dropdown, and atomic provider+model
                                    picker are identical to "+ New template" in /orchestrate.
                                    Edits are written to home config on explicit Save and
                                    applied to the running session's config; project/local
                                    layers with higher precedence override and are reported
                                    as overrides. Hand-edited YAML is read at startup (restart
                                    Goa or /config:reload to apply file edits; /reload only
                                    reloads skills and context files).
  Default template → customized:    Choosing "customized" in "Default template:" (via
                                    /config → Orchestrator → Templates → Default template)
                                    opens "Customize models (<baseID>):" — base is current
                                    default_template when present in effective templates,
                                    else built-in "default". Lists each role with
                                    "<binding> · <level>" plus "same as default for all roles"
                                    (sets every draft role model to main and clears its
                                    provider override in draft), "Review & save…", and
                                    "Cancel" (returns to "Default template:" without saving
                                    or pushing history). Picking a role asks model
                                    ("Role model (<name>):") then thinking level
                                    ("Role thinking level (<name>):") and commits model,
                                    provider, and thinking_level to the draft together only
                                    after both succeed (cancel either step = role unchanged).
                                    "Review & save…" opens a multiline summary titled
                                    "Review & save models (<baseID>):" listing each role's
                                    resolved binding and level, with three single-write targets:
                                      * Save as <baseID> user override & set default
                                      * Save as new template & set default (prompts Template ID:)
                                      * Save as new template only (keeps current default_template)
                                    plus Back to bindings and Cancel. New IDs must pass
                                    ValidateOrchestratorTemplateID and not already exist in
                                    effective templates (invalid input flashes and re-prompts).
                                    Each save validates the whole candidate and performs ONE
                                    home-config write via saveOrchestratorTemplateDraft; on
                                    failure it flashes and stays on Review to retry. Higher-
                                    precedence project/local layers overriding after reload
                                    are reported with a warning. Neither the wizard nor
                                    template runs ever change active_model or active_provider.
  Role names case-insensitive:     Role keys are canonicalized to lowercase
                                   ("Orchestrator" == "orchestrator", "Executor" runs hub
                                   coordination/delegation). Configs defining two
                                   case variants of one role (e.g. Executor and
                                   executor) fail validation with a duplicate error.
                                   Role-add wizards validate raw input (leading/trailing
                                   whitespace rejected) and store the lowercase name.
  Role bindings (template roles): model must be non-empty and either a configured
                                   models[].id or the sentinel "main" (active session
                                   model). For non-main models, provider must be set,
                                   exist in providers:, and match the model's provider.
                                   For model: main, provider is optional but must exist
                                   in providers: when set; when omitted it resolves to
                                   the model's catalog provider then active_provider.
                                   thinking_level is optional ("", off, minimal, low,
                                   medium, high, xhigh; empty inherits the model's level,
                                   else thinking_levels.default). context_window and
                                   max_tokens must be >= 0. Role names must be non-empty,
                                   trimmed, and contain no whitespace, control chars,
                                   ':', '/', or '\' (role names, unlike template IDs,
                                   cannot contain spaces).
                                   Provider and model are always chosen together on a single
                                   "Model & provider" row ("Role model (<name>):") —
                                   no separate free-text Provider row on role detail:
                                     1. "main (same as default — active session model)"
                                     2. configured catalog models (provider resolved from
                                        the model's models[].provider entry)
                                     3. "— other model —" (provider picker + provider model
                                        list, or custom model string input). The chosen model
                                        must still be in models: — an unconfigured model ID is
                                        rejected with a flash ("Model ... is not configured.
                                        Add it under /config → Models first...") and leaves
                                        the role unchanged. Unknown models are never
                                        auto-added to models: by a role editor.
                                   Role detail rows: global role detail ("Edit role <name>:")
                                   has Model & provider, Thinking level, Instructions / prompt,
                                   Allowed tools, and Remove role (confirmed); template role
                                   detail ("Role <name>:") has those plus Context window, Max
                                   tokens, and Back to roles list / Back to template draft.
  Role prompt precedence:          Inline role prompt (role.prompt) > role prompt file
                                   <promptDir>/orchestrate/roles/<role>.md (promptDir =
                                   prompts.dir when set, else <project>/.goa/prompts;
                                   <role> is the canonical lowercase name; path
                                   separators and ".." rejected) > none (empty extra
                                   instructions). The file supplies user instructions
                                   only — specialists ALWAYS get their built-in role
                                   focus and handoff contract from hub_specialist.md
                                   before those instructions, and ALWAYS get base
                                   context (<tool_usage>, <project_context> AGENTS.md,
                                   <workspace_scope>) appended. The coordinator role
                                   gets hub_orchestrator.md (six workflow stages, role
                                   roster, STATUS: handoff contract, coordinator tools
                                   rules) with its own role instructions injected (and
                                   appended explicitly if a user hub_orchestrator.md
                                   override omits {{.Instructions}}), plus the same base
                                   context. A coordinator's prompt is injected into the
                                   coordinator's own system prompt, never into
                                   hub_specialist.md, and specialists never see the
                                   coordinator's prompt. System prompts are computed
                                   once at agent creation so they are byte-identical
                                   across turns. fanout and pipeline require at least
                                   one role other than the reserved "orchestrator" role.

  Role prompt presets:             Choosing "Instructions / prompt" on global role detail or
                                   template role detail opens the preset picker
                                   "Role prompt (<role>):" with three prepopulated presets
                                   (rendered with {{.Role}} = the actual role name) plus
                                   prompt-management choices:
                                     * orchestration (preset key "orchestrator") — coordinator
                                       ownership, intake/plan, delegate to executor, review and
                                       bounded rework; reuses the built-in default orchestrator
                                       prompt (BasePrompt).
                                     * reviewer (preset key "reviewer") — independent read-only
                                       review; reuses the built-in default reviewer prompt plus
                                       the "When reviewing:" checklist section from the embedded
                                       reviewer mode and maps findings to STATUS: PASS / APPROVE
                                       vs STATUS: ISSUES / CHANGES_REQUESTED.
                                     * executor (preset key "executor") — implementation
                                       specialist; reuses the built-in default executor prompt
                                       plus an adapted coding-posture section (risk posture
                                       selection reported in Summary rather than interactive
                                       confirmation, and the "Priority:" section of the embedded
                                       coding-posture mode).
                                     * Keep current prompt (shown when current prompt non-empty;
                                       also initially highlighted when current text is custom)
                                     * Custom prompt… (opens "Custom role prompt (<role>):" input,
                                       prefilled from current prompt or the role's matching preset)
                                     * (no extra prompt) (clears inline role.prompt so the built-in
                                       role focus / workflow prompt applies without extra text)
                                   Preset Markdown templates are prompts/orchestrate/preset_<key>.md
                                   and can be overridden by placing orchestrate/preset_<key>.md
                                   under prompts.dir; the reused mode bodies (coding-posture,
                                   reviewer) are read from embedded defaults for determinism.
                                   Picking a preset writes its rendered text into inline
                                   role.prompt — it is plain text afterwards, not a live link
                                   to the preset. When a preset is selected for a newly added
                                   role whose allowed_tools is empty, the reviewer preset also
                                   suggests the built-in reviewer read-only allowed_tools;
                                   orchestrator/executor leave tools at pool defaults. When
                                   the current prompt is empty, the initial highlight follows
                                   role name: orchestrator/coordinator/lead → orchestration,
                                   reviewer/review → reviewer, executor/coder/developer →
                                   executor (otherwise Custom prompt…).
  Global roles list:               "Orchestrator roles:" (/config → Orchestrator → Roles) lists
                                   orchestrator.roles in sorted order with binding · thinking
                                   summary and Editable: true; action row "— add role —" is
                                   NonDeletable. With an empty search filter:
                                     + (or "— add role —") opens the global role add wizard:
                                       Role name: → model (main first) → thinking level →
                                       Role prompt (<name>): preset picker; the role is inserted
                                       and saved to home config only after all steps succeed
                                       (cancel at any step writes nothing).
                                     - or Delete on a role row asks "Remove role <name>?"
                                       (default no); confirming removes it, saves home config,
                                       and reopens the list without changing the back stack.
                                     e (on Editable rows) or Enter opens "Edit role <name>:":
                                       Model & provider, Thinking level, Instructions / prompt
                                       (preset picker), Allowed tools, Remove role (confirmed).
                                   Role names are case-insensitive, stored canonical lowercase,
                                   and reject whitespace, ':', '/', '\' and duplicate case variants.
  Template draft roles list        Roles-first creation: entering a valid free-form ID at
  and known-role dropdown:         "Template ID:" opens "Template roles (<id>):" immediately
                                   (with a "Continue" action row) before topology selection;
                                   the draft hub ("New template <id>:" or "Edit template <id>:")
                                   also has a "Roles" row (summary "N role(s): ...") that opens
                                   the same list with a "Done" row returning to the hub.
                                   Hub rows are Topology, Request role (entry_role), Roles,
                                   Default template ("Default template on save:": Keep current
                                   default / Set as default template / Clear default template),
                                   Save template, and Cancel.
                                   In "Template roles (<id>):" roles are listed sorted by name
                                   (description "binding · prompt summary"), Editable and
                                   deletable in draft; "+ Add role" and Done/Continue are
                                   NonDeletable. With an empty search filter:
                                     + or "+ Add role" opens the known-role dropdown
                                       "Add role (<id>):":
                                       1. Known built-in roles not already in the draft
                                          (canonical match): orchestrator, reviewer, executor —
                                          label is the role key and description previews the
                                          associated preset prompt summary.
                                       2. Configured global roles from orchestrator.roles whose
                                          canonical name is not already in the draft (label =
                                          role name, description "binding · prompt summary").
                                       3. Custom role name…
                                     - or Delete on a role row removes it from the draft
                                       IMMEDIATELY (no confirmation dialog, zero config writes),
                                       moves highlight to the neighbor role, and clears draft
                                       entry_role if it pointed at the removed role.
                                     e (on role rows) or Enter opens "Role <name>:" draft role
                                       detail; removing from detail still asks confirmation.
                                   Adding from the dropdown runs model ("Role model (<name>):")
                                   → thinking level → Role prompt (<name>): preset picker and
                                   inserts the role into the draft only after all three succeed:
                                     * Built-in known role: starts from model main and that
                                       role's associated preset prompt prefilled.
                                     * Global role: copies model/provider/thinking/prompt/tools/
                                       token limits from the global role (main model and a
                                       matching preset prompt substituted when blank), then
                                       confirms through the same model → thinking → prompt steps.
                                     * Custom role name…: prompts "Role name:" (validated,
                                       canonical lowercase, no duplicate case variants) then
                                       model (main default) → thinking → prompt.
                                   Cancelling any add sub-step returns to "Template roles (<id>):"
                                   with NO partial role added. Every edit mutates only the
                                   in-memory templateDraft — nothing is written to config until
                                   "Save template" passes strict validation and writes once.
  Coordinator default tools:       When len(allowed_tools) == 0 (omitted or empty), a
                                  coordinator gets the read-only pool intersection
                                  (glob, grep, lsp, read, read_media_file, search,
                                  smartsearch, webfetch — those present in the pool)
                                  with ExactAllowedTools: true, plus delegate, rework,
                                  and ask_user attached ONLY to the coordinator handle.
                                  No bash/edit/write unless explicitly listed in the
                                  role's allowed_tools. An explicit non-empty
                                  allowed_tools list is honored verbatim (also with
                                  ExactAllowedTools: true on the coordinator). Specialists
                                  keep their own allowed_tools (len == 0 means pool
                                  tools) and never get delegate/rework. delegate/rework
                                  schema roles (delegateRoles) list all roles except
                                  coordinatorRole(), sorted.
  Topology execution:              hub drives the request-receiving role (entry_role) in
                                   one persistent conversation through six stages:
                                   (1) intake/clarification (coordinator, ask_user for
                                   blocking ambiguity), (2) plan (coordinator or planner
                                   role when present), (3) implementation (delegate to
                                   executor/coder/domain role — coordinator does not
                                   self-implement), (4) review (delegate to reviewer
                                   when present, else labelled read-only self-review),
                                   (5) bounded rework (rework tool, max 3 rounds per
                                   issue, then report honestly), (6) final synthesis
                                   (no tool calls, exact paths and actually run
                                   commands, remaining issues). delegate/rework calls
                                   return immediately and end the coordinator turn;
                                   parallel delegate in one round is for different
                                   roles only. Briefs carry Goal, Context/findings
                                   (exact file paths), Scope/constraints, Deliverables,
                                   Verification. Specialists are context-isolated
                                   (they see only their specialist system prompt plus
                                   the delegated task/brief) and finish with the
                                   STATUS: handoff contract: STATUS: PASS|ISSUES|BLOCKED
                                   (APPROVE == PASS, CHANGES_REQUESTED == ISSUES) plus
                                   Summary, Files, Verification, Issues, Next steps;
                                   INCOMPLETE: marks partial work. Continuation prompts
                                   summarize specialist final reports to the coordinator
                                   and route next actions from STATUS:.
                                   fanout runs every managed role (all roles except
                                   coordinatorRole() and "orchestrator") once in
                                   parallel against the objective. pipeline runs managed
                                   roles sequentially in lexicographic (sorted role-name)
                                   order, feeding each role's last message plus the
                                   original objective to the next stage — not YAML or
                                   map insertion order.
  Idle summarize (cache TTL guard): Orchestration roles (coordinator and specialists)
                                   auto-summarize their context when idle after a
                                   completed turn longer than X seconds, avoiding
                                   provider prompt-cache expiry on their next turn.
                                   Delay from orchestrator.defaults.idle_summarize_seconds
                                   (YAML only; restart Goa or /config:reload after
                                   hand-editing): non-nil value wins, including 0 which
                                   explicitly DISABLES orchestration idle summarize;
                                   when unset, an explicit non-nil global
                                   context_compression.idle_summarize.delay_seconds
                                   is honored; else default 300 seconds (5 minutes).
                                   Orchestration idle summarize uses TriggerPercent: 0
                                   (any non-empty history summarizes regardless of
                                   context occupancy and even on models with unknown
                                   context window). Timer is cancelled when a new turn
                                   starts and serialized with activity state; summarize
                                   rewrites history via normal compaction, bumping
                                   cacheGeneration so the next turn rotates SessionID
                                   and CacheSeqID (never reuses a cache ID across a
                                   non-append rewrite).
  SessionID / OpenCode headers:    Every stream (and remote compaction) stamps a
                                   non-empty SessionID — when unset it defaults to
                                   CacheSeqID (derived from per-agent cache context ID
                                   + generation + provider/model hash). It is stable
                                   across append-only turns, distinct per agent context,
                                   and rotated on non-append rewrites; explicit
                                   SessionID is never overwritten. OpenCode requests
                                   therefore always carry a non-empty x-opencode-session
                                   header (fixing "MissingSessionID" crashes on
                                   opencode-go).
  Startup dangling-model healing:  When models: is non-empty at config load, a non-empty
                                   role model (legacy or template, other than "main")
                                   referencing an unconfigured model ID is rebound to
                                   active_model (if configured, else models[0].id) with
                                   a startup warning so a deleted model does not block
                                   startup; role.provider is NOT rewritten, and "main"
                                   is never rewritten. Direct validation
                                   (Config.Validate and CRUD/draft save) still rejects
                                   unknown non-main model IDs.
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

Live run view, footer, and stopping:
  While a run is active the chat viewport stays visible and streams labelled agent
  blocks (thinking, content, tool calls and results) with lifecycle markers such as
  "▶ role (model) started", delegated "↳ role ← task" cards, and turn/finish markers
  "■ role ok", "■ role cancelled" (user stop via Esc — never labelled crashed, and
  the coordinator is not resumed after cancel), or "■ role crashed: <reason>"
  (non-cancelled failures append their error/reason text, and failed delegations
  are recorded as "DELEGATION FAILED (<err>): <err>" in the coordinator's next
  synthesis input rather than silently dropped).

  During orchestration the footer keeps line 1 at full width with location and git
  branch (⎇ branch when width > 50) on the left and the mode badge on the right, and
  renders up to 5 aggregated per-role rows (most recent distinct roles) beneath it,
  each spanning full width:
    - Left: work spinner immediately before the busy role label (e.g.
      "⟳ Orchestrator: ↑118.2K ↓3.9K") or a matching-width blank indent for idle
      labels so all role labels align in one column. Spinner is NEVER next to the
      model, and there is NO " - " separator.
    - Right (flush right): "(provider) model • level" (thinking level omitted when
      empty or "off") plus a space and per-provider quota from the provider-quota
      plugin (e.g. "(kimi-code) k3-1-pro • xhigh [42%|18%]"), green when running,
      faint when idle (peak-window colors still apply).
  Per-provider quota comes from the plugin's registered "quota" provider-status
  renderer reading its cache (never fetching from JS on render): local providers
  show "[∞]", non-local providers with no quota fetcher show nothing, and cold cache
  shows "[…]". When the plugin VM is busy or a render is skipped (ok=false), the
  footer keeps the last-good quota string cached for that provider; authoritative
  empty results (e.g. no_api_key) clear it. Plugin segment refresh ticks also
  refresh role-row quotas. Structured rows survive unrelated SetData partial
  updates and clear explicitly when the run ends, restoring the two idle chrome
  lines (legacy string OrchestrationStats rendering is kept only when no
  structured rows are set).

  Stopping with Esc: pressing Esc is a hard stop for running models. It cancels an
  active main agent turn, pending command/input requests, active goal driving,
  foreground orchestration (run context and any armed pipeline stage context),
  and any active /orchestrate runtime (rt.Cancel()). It works across hub, fanout,
  and pipeline topologies and EVEN WHEN THE COMPLETION POPUP IS OPEN (Esc closes
  the popup and still triggers OnEscape; Esc in history-search mode exits search
  only). Foreground child model streams launched by the agent tool inherit the
  turn's context, so they stop too, and the hub waits on delegations via
  WaitForDelegationsContext(ctx) so a hung specialist cannot keep the run stuck
  after Cancel. When an orchestration run is being stopped, chat flashes
  "⏹ orchestration stop requested (Esc)". Run finished events carry
  ok=false, cancelled=true, per-agent snapshot status is "cancelled" (not
  "crashed"), and cancelled runs remain resumable.

  Per-delegation views: delegated specialists also register per-delegation views on
  the multi-agent tab strip above the editor. Switch them with Tab / Shift+Tab (or
  Alt+] / Alt+[; Tab yields to a visible completion popup), jump with Alt+1..Alt+9,
  or use /agent:tab:<id|label>. Use /agent:replay to re-emit the active tab's history.

  Steering and picker + / - / e management:
  Selector hotkeys apply when the type-to-filter search text is empty (when a
  filter is typed, printable characters such as '+'/'-'/'e' filter text):
  Template pickers (/orchestrate, /orchestrate:manage → templates, etc.) and
  /config → Orchestrator → Templates lists support "+" (or "+ New template" row)
  to open the creation wizard and "-" / Delete key on user template rows to open
  "Delete template <id>?" (default "no"). Confirmed deletion saves (atomically
  clearing default_template when deleting the default), flashes the result, and
  reopens the list/picker without starting a run. Non-deletable rows (Legacy
  roles / active model, + New template, built-in non-overridden "default", and
  template detail/default-picker action rows marked NonDeletable) consume "-"
  and Delete without emitting or closing, and the "- delete" footer hint is
  hidden when no row is deletable. Rows marked Editable (global role list rows
  and template draft role list rows) additionally support "e" to emit
  "__edit__"+value and open role edit directly; on non-Editable rows "e" starts
  a filter instead. In "Orchestrate manage:" all nine action rows are
  NonDeletable (footer shows "↑↓ nav  /  type filter  /  enter  /  esc").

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
