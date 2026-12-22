<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Usage: /orchestrate[:subcommand][:key=value,...]  (aliases: /orch, /orchestration)

Run and manage multi-agent orchestrations with hub, fanout, or pipeline topology.
Each run gets a memorable friendly name like happy.hare.

Template selection (literal :template:<id> marker):
  /orchestrate:template:xyz            Select template "xyz" for a new run (router colon form).
  /orchestrate::template:xyz           Same literal :template:xyz marker after a colon separator.
  /orchestrate:new:template:xyz        Same selection under the explicit new subcommand.
  /orchestrate:new:template=xyz,objective=<text>
  /orchestrate:new:template=xyz,topology=fanout,objective=<text>
  (Parser calls also accept standalone tokens :template:xyz, new :template:xyz,
   and new template:xyz. The marker is only recognized as a standalone option
   token — never inside objective text.)

  Template selection NEVER changes the active session model (or provider), and
  never rewrites orchestrator.roles. Selected templates run with their own role
  bindings; missing or unknown bindings fail with an explicit error.

Selection and precedence rules:
  - Explicit template argument: uses that template or fails listing available IDs.
  - Noninteractive new run without a template:
      no templates / no default_template → existing orchestrator.roles behavior
      default_template set               → uses default_template
      templates exist, no default set    → explicit selection error
  - Interactive new run without a template opens the template picker:
    sorted template IDs (default marked and initially highlighted),
    "Legacy roles / active model", and "+ New template" (also with an empty catalog).
    "+ New template" opens the shared creation wizard, saves only on explicit
    confirmation, and returns to the picker preselecting the new ID without
    starting a run. Choosing a template or Legacy and supplying a valid
    objective starts the run. Cancelling never creates a template or run.
  - Topology precedence for a template run:
      explicit run topology (e.g. topology=fanout or topology:fanout)
      → template topology → orchestrator.defaults.topology.
  - Pool, retention, and timeout settings remain global orchestrator settings.

Actions:
  /orchestrate                      Open the interactive action menu (new / resume / delete / list).
  /orchestrate:new                 Start a new run; prompts for objective if missing.
  /orchestrate:new:objective=<text>
  /orchestrate:new:topology=<hub|fanout|pipeline>,objective=<text>
  /orchestrate:new:name=<alias>,objective=<text>
  /orchestrate:list                Interactive filterable list of all runs.
  /orchestrate:resume:id=<run-id>  Resume an unfinished run (template arguments are not allowed).
  /orchestrate:delete:id=<run-id>  Delete a run (requires confirmation).
  /orchestrate:delete:id=*         Delete all runs (requires confirmation).
  /orchestrate:steer:id=<agent-id|all|orchestrator>,message=<text>
  /orchestrate:tab:<key|index>      Switch the orchestration view tab (stats/all/<agent> or 1-based index).
  /orchestrate:browser            Open the dedicated run browser overlay.

Configuration:
  /config → Orchestrator → Templates
                                   Manage named templates: sorted list, detail view, create,
                                   edit topology/roles/models/thinking/prompts/tools, set or
                                   clear default, and delete with confirmation. Uses the same
                                   editor, draft validation, and atomic provider+model picker
                                   as "+ New template" in /orchestrate. Edits are written to
                                   home config on explicit Save; project/local layers with
                                   higher precedence are reported as overrides.
  Default roles:                   When no orchestrator.roles are configured and no
                                   template is selected, Goa auto-creates coder, reviewer
                                   and orchestrator roles mapped to active_model so
                                   /orchestrate works out of the box.
  Pipeline order:                  Pipeline topologies execute roles in sorted role-name
                                   order (lexicographic), not YAML or map insertion order.
  Snapshot resume:                 New runs persist provenance (source, template ID,
                                   schema version, SHA-256 digest) and a deep copy of
                                   resolved roles + topology in run_started before agents
                                   start. Interactive and headless (goa --orchestrate)
                                   resume share restoration from that snapshot, so later
                                   template edits/deletion do not alter role bindings.
                                   Old logs without snapshot data resume with current
                                   roles and the saved topology. Pool limits, retention,
                                   and run/activity timeouts stay on current global config
                                   (operational, not template-scoped).

Steering:
  While an orchestration run is active the chat region is replaced by a
  persistent TABBED VIEW: a Stats tab, one tab per agent, and an All tab.
  Cycle tabs with Ctrl+x (opens a numbered tab picker: jump by number or
  arrow+enter), or /orchestrate:tab.
  The input line prompt shows the steering target for the active tab
  ("steer <role>:" on an agent tab, "steer all:" on Stats/All); submitted
  text steers that target. You can still type explicit /orchestrate:steer
  commands for directed steering.

Stats tab columns:
  role   (provider) model   think   in   out   CH
  CH = cache-hit tokens ("-" when 0); think = effective reasoning level.
  A footer line sums the aggregate token totals for the run.

Examples:
  /orchestrate:template:review
  /orchestrate:new:template=review,topology=fanout,objective=Refactor auth layer
  /orchestrate:new:topology=fanout,objective=Refactor auth layer
  /orchestrate:delete:id=happy.hare,confirm=true
  /orchestrate:steer:id=coder-1,message=use bcrypt

Aliases: /orch, /orchestration
