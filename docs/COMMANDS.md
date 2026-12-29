<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Command System

Goa commands are the primary way users interact with the agent. They are prefixed with `/` and self-register via `init()` in individual files under `core/commands/`.

Commands behave identically wherever the UI runs: `./goa` in a terminal,
`goa server` in a browser, and `goa attach` driving a served session from
another terminal (the same router, the same handlers — see [WEBUI.md](WEBUI.md)
for the transports, terminal interop and security model).

## Architecture

```
User types "/command arg1 arg2"
                      │
    ▼
┌─────────────────────┐
│  CommandRouter      │
│  (core/router.go)   │
│                     │
│  1. Parse "/cmd"    │
│  2. Check suffix:   │
│     /cmd → execute  │
│     /cmd? → short   │
│     /cmd?? → long   │
│  3. Resolve in      │
│     CommandRegistry │
└────────┬────────────┘
                      │
         ▼
┌─────────────────────┐
│  Command.Run()      │
│  (core/command.go)  │
│                     │
│  Receives:          │
│  • Context          │
│    - Config         │
│    - AgentManager   │
│    - SessionStore   │
│    - ExecutionCtrl  │
│    - ToolRegistry   │
│  • args []string    │
└─────────────────────┘
```

## Command Interface

Every command implements:

```go
type Command interface {
    Name() string
    Aliases() []string
    ShortHelp() string      // ≤100 chars, for /help listing
    LongHelp() string       // ≤2000 chars, for /help <cmd>
    Run(ctx Context, args []string) error
}
```

Commands register themselves:

```go
func init() {
    core.RegisterCommand(&ModeCommand{})
}
```

## Routing Rules

| Input | Behavior |
|-------|----------|
| `/cmd` | Execute the command with no arguments |
| `/cmd?` | Show short help (one-line description) |
| `/cmd??` | Show long help (full documentation + examples) |
| `/cmd:arg1:arg2` | Split on `:` after command name → `Run()` receives `["arg1", "arg2"]` |
| `/cmd:arg1 arg2` (or `/cmd arg1:arg2`) | Colon after command name routes to command; spaces inside the first colon segment split into leading args (`splitColonHead`) and command handlers may also parse `ctx.CommandLine` raw tail |
| `/cmd arg1 arg2` (space-only, no colon at all) | Routed **only** for `SpaceArgsCapable` commands (`AcceptsSpaceArgs() == true` — currently `/team` only, `resolveSpaceOnlyHead` in `core/router.go`). For non-`SpaceArgsCapable` commands such as `/config`, a space-only subcommand line like `/config set k v` does **not** resolve — write `/config:set k v` with a colon after `config`. |

## Command Reference

### `/clone` — Branch session tree

```
Usage: /clone:<parent-node-id>
Aliases: (none)

Create a new branch in the session tree from the given parent node.
See also `/tree`, `/fork`.
  /clone:node-abc    → Branch from node-abc
```

### `/companion` — Toggle companion sub-agent

```
Usage: /companion [:on|:off|:agent|:framework]
Aliases: (none)

Enable or disable the companion sub-agent for code review.
  /companion              → Show current status
  /companion:on           → Enable companion (agent-driven mode)
  /companion:agent        → Enable agent-driven mode (default)
  /companion:framework    → Enable framework-driven mode (auto-review)
  /companion:off          → Disable companion entirely
```

See [USER-GUIDE.md](USER-GUIDE.md#3-companion--sub-agent-code-review) for full documentation.

### `/compress` — Force context compression

```
Usage: /compress[:strategy][:force]
Aliases: /compact

Trigger context compression on the active agent session. Reduces token
usage by summarizing older conversation turns or eliding tool results.
A manual invocation always forces compression, bypassing configured thresholds.

Available strategies:
  tool_elision  → Replace old tool args/results with placeholders
  selective     → Drop oldest messages, keep system + recent turns
  summarize     → Ask the LLM to summarize older turns
  hybrid        → Tool elision → selective → summarize
  micro         → Truncate old tool result bodies (default, after 1h idle)

Examples:
  /compress              Compress with configured strategy (forced)
  /compress:micro        Force micro compaction
  /compress:summarize    Force summarization
  /compact:summarize     Alias for the same explicit summarize path
```

With `context_compression.idle_summarize`, the same explicit summarize path
can run once after a completed turn remains idle. Defaults: 240 seconds and
10% minimum projected context occupancy. New exchanges cancel/reset pending
work; `delay_seconds: 0` disables the timer. Both values can be overridden per
configured model under `context_compression.per_model.<model-id>.idle_summarize`;
omitted fields inherit the global values, while explicit zeroes remain
model-specific. Edit them under `/config → Compression → Per-model
overrides`. See CONFIGURATION.md.

Manual and idle summarization land the bare checkpoint pair (the framed request
plus the summary), because they run at a turn boundary where your next message
is the continuation point. An AUTOMATIC summarize that fires while a turn is in
flight additionally preserves the current turn — your request and the tool
results the agent has not acted on yet — so the agent keeps working instead of
answering with its own checkpoint. See `LIMITS.md` →
“Checkpoint landing shape”.

### `/copy` — Copy last response to clipboard

```
Usage: /copy
Aliases: (none)

Copies the most recent agent response text to your system clipboard
using platform-native tools or OSC 52 escape sequence.
```

### `/debug` — Toggle debug mode

```
Usage: /debug
Aliases: /dbg

Toggle debug mode or show debug information about the current session.
Useful for diagnosing agent behavior and tool execution flow.
```

### `/docs` — Browse embedded documentation

```
Usage: /docs:topic
Aliases: (none)

List all available embedded documentation, or show a specific document.
Documents cover architecture, commands, configuration, tools, profiles,
orchestrator, workflows, and more.

Examples:
  /docs                  List all available documents
  /docs:ARCHITECTURE     Show the architecture document
  /docs:TOOLS            Show the tools reference
```

### `/exchange` — Show LLM exchange details

```
Usage: /exchange[:turn-number]
Aliases: (none)

Dump the complete LLM exchange for a turn, including stats, user input,
thinking blocks, tool calls/results, and assistant responses.

Examples:
  /exchange         Show last turn
  /exchange:3       Show turn 3
```

### `/export` — Export diagnostic bundle

```
Usage: /export [path] [description]
Aliases: (none)

/export                         → Export to .goa/exports/goa-export-<timestamp>.zip
/export /tmp/my-debug-session   → Export to custom path
/export:/tmp/my-debug-session   → Same, using colon syntax
/export /tmp/debug.zip "agent hangs" → Export with inline issue description
```

Create a self-contained ZIP bundle with everything needed to investigate
the current session. If no description is provided on the command line,
`/export` asks for one on the **main input line** (the regular prompt at the
bottom of the screen) so an agent can understand what went wrong.

The bundle contains:
- `manifest.json` — structured metadata (session id, Goa version, Go version,
  OS/arch, workspace, config dir, active profile/model/provider, bundled files,
  missing files)
- `issue.md` — the issue description you entered
- `session/events.jsonl` — raw agent event stream
- `logs/goa.log` — agent/LLM debug log
- `logs/keys.log` — raw TUI keystroke trace (when available)
- `config/project.yaml` — project `.goa/config.yaml`
- `config/user.yaml` — user `~/.goa/config.yaml`
- `config/local.yaml` — project `.goa/config.local.yaml`
- `system/info.json` — runtime environment (shell, terminal, Go version, etc.)
- `session.md` — human-readable session summary
- `README.md` — agent-facing investigation guide

Sensitive values are redacted in-memory before being written to the bundle.
API keys, tokens, secrets, and passwords in config files are replaced with
`[REDACTED]`. Bearer tokens in logs are also redacted. Original files on disk
are left untouched.

`goa` can also export from the command line:

```bash
# Export the current session
echo "The agent hangs after bash" | goa -export-output ./debug.zip

# Export a saved session by ID
echo "Wrong model used" | goa -export-session s_abc123 -export-output ./debug.zip

# Exclude the global agent log
echo "TUI input issue" | goa -export-output ./debug.zip -include-global-log=false
```

To review a bundle (request timeline, cache-miss forensics with per-miss
verdicts, trace anomalies) use the standalone analyzer — see
[`scripts/export/README.md`](../scripts/export/README.md):

```bash
python3 scripts/export/review_export.py .goa/exports/goa-export-<timestamp>.zip
```

### `/fork` — Branch session tree from node

```
Usage: /fork:<parent-node-id>
Aliases: (none)

Create a new branch in the session tree from a specific parent node.
Similar to `/clone` but explicitly selects a branching operation.
See `/tree` to list available nodes.

Examples:
  /fork:node-abc    → Create branch from node-abc
```

### `/go` — Continue paused pipeline

```
Usage: /go
Aliases: (none)

Continues a paused pipeline by approving the current gate.
Only works when a pipeline is paused at an approval gate.
See also `/pipeline`.

Examples:
  /go    → Approve current gate and continue pipeline
```

### `/goa` — Show Goa information

```
Usage: /goa
Aliases: (none)

Show information about the Goa agent itself, including version,
configuration, and available subsystems.
```

### `/goal` — Manage coding goals

```
Usage: /goal <subcommand> [args]
Subcommands: create, status, pause, resume, cancel, list
```

Track long-running coding tasks. Goals persist across session restarts.

```
/goal create "Refactor the auth module"  → Create a new goal
/goal status                              → Show active goal
/goal pause                               → Pause current goal
/goal resume goal-1719000000              → Resume a paused goal
/goal cancel                              → Cancel active goal
/goal list                                → List all goals
```

When a goal is active, it is injected into the system prompt so the LLM
tracks progress.

### `/help` — Show help

```
Usage: /help [command]
Aliases: /h, /?

Show all available commands, or detailed help for a specific command.
  /help       → List all commands
  /help mode  → Show /mode documentation
```

### `/mode` — Switch agent mode

```
Usage: /mode [coder|planner|reviewer|<custom>]
Aliases: /m (built-in), /profile (compat alias)

Switch the active agent mode. Changes system prompt, default autonomy, and sub-agent tool access.
Without arguments opens an interactive mode picker.
  /mode               → Open interactive mode picker
  /mode:coder         → Switch to coder mode (full coding)
  /mode:planner       → Switch to planner mode (architecture)
  /mode:reviewer      → Switch to reviewer mode (code review)
```

### `/autonomy` — Set autonomy level

```
Usage: /autonomy [yolo|solo|confirm|review]
Aliases: (none)

Change the autonomy level for the current mode. The change persists to the
project configuration.
  /autonomy           → Show current autonomy (or open picker)
  /autonomy:yolo      → Execute all tool calls automatically
  /autonomy:solo      → Auto-run tools constrained to the codebase
  /autonomy:confirm   → Pause before each tool call
  /autonomy:review    → Queue writes for batch approval at turn end
```

### `/profile` — Alias for /mode

```
Usage: /profile [coder|planner|reviewer|<custom>]
Aliases: /p

Compatibility alias for /mode. All mode operations should use /mode.
  /profile           → Open interactive mode picker
  /profile:coder     → Switch to coder mode

### `/model` — Switch model

```
Usage: /model [name]
Aliases: (none)

Switch the active LLM model at runtime. Without arguments opens an
interactive picker. If auto_save_model is enabled (default), the change is
pinned to the project's .goa/config.yaml — each project keeps its own model;
~/.goa is updated only when the project config cannot be written, or when
auto_save_model is disabled (legacy home-only persistence). Use
backspace/delete on a selected item in the picker to
remove the model (with confirmation).
  /model               → Open interactive model picker
  /model gpt-4o        → Switch to GPT-4o
  /model llama-3.2-1b  → Switch to local model
```

### `/orchestrate` — Run multi-agent orchestration

```
Usage: /orchestrate[:subcommand][:key=value,...]
Aliases: /orch, /orchestration, /orchestrator

Subcommands:
  (none)                         Direct flow (interactive): template picker → Objective prompt → run
  manage                         Open "Orchestrate manage:" menu (must use :manage — see below)
  new[:template=<id>|:template:<id>][,topology=<hub|fanout|pipeline>][,name=<name>][,objective=<text>]
  template:<id>                  Select template <id> for a new run (also :template:<id>, template=<id>)
  list                           Interactive selector of runs (choosing one resumes it)
  resume:id=<run-id>             Resume an unfinished persisted run (no template args allowed)
  delete:id=<run-id|*>[,confirm=true]  Delete one run or all runs (confirm=true skips prompt)
  steer:id=<agent-id|all|orchestrator>,message=<text>
  tab:<stats|conversation|1|2>    Select internal run-view tab and flash its label
  browser                        Open the two-pane run browser overlay
```

Run a multi-agent orchestration with per-run topology selection (hub, fanout,
pipeline), named orchestration templates (`orchestrator.templates` +
`orchestrator.default_template` plus the built-in `default` template), goal
binding in goal-enabled hosts, and live observability. Orchestrations are
event-sourced under `.goa/orchestrator/<run-id>/` and resumable from a persisted
`resolved_config` snapshot.

The command router splits on `:` only. Space-separated forms like
`/orchestrate new hub ...`, `/orchestrate resume <id>`, `/orchestrate list`, or
`/orchestrate manage` are **not** resolved by the router — use `/orchestrate:manage`
for the management menu (or the bare interactive `/orchestrate` / `/orchestrator`
command, which starts the direct flow). Options on `new` are comma-separated
`key=value` pairs. Tab completions propose only clean `template:<id>` (or
`new:template:<id>`) values — no `::` double separators and no placeholder rows —
while the parser also accepts `/orchestrate:template:<id>`, `/orchestrate::template:<id>`,
`/orchestrate:template=<id>`, `/orchestrate:new:template:<id>`, and the
space-before-colon forms `/orchestrate :template:<id>` and
`/orchestrate new :template:<id>`. Template selection never changes the active
session model (`model: main` roles bind to the active session model on the cloned
run config only).

Template IDs are free-form (`ValidateOrchestratorTemplateID`: 1–64 runes, no
leading or trailing whitespace, first rune Unicode letter or digit, remaining
runes letters, digits, ASCII space, `.`, `_`, or `-`; case-sensitive), so names
like `My orchestrator` and `Équipe QA` work inline (e.g.
`/orchestrate:template:My orchestrator`,
`/orchestrate:template:My orchestrator,topology=fanout`,
`/orchestrate:template=My orchestrator`, and
`/orchestrate:new:template=My orchestrator,topology=pipeline`). Keep the `:`
before the template token — a space-only colon-less line is not routed. Tab
completion crosses spaces when a real completion candidate still matches the
full command prefix up to the cursor (`/orchestrate:template:My ` → type `orche`
→ `Tab` replaces the line once with `/orchestrate:template:My orchestrator`, no
duplicated `template:`), while free-text objective tokens such as
`/orchestrate:new:objective=Fix race condition` complete only the last word.

Examples:

```
  /orchestrate:template:review
  /orchestrate :template:review
  /orchestrate:new:template=review,objective=Review auth layer
  /orchestrate:template:My orchestrator
  /orchestrate:template:My orchestrator,topology=fanout
  /orchestrate:new:template=My orchestrator,topology=pipeline
  /orchestrate:new:topology=fanout,objective=Research X and summarize
  /orchestrate:list
  /orchestrate:resume:id=happy.hare
  /orchestrate:steer:id=all,message=consider edge cases
  /orchestrate:delete:id=happy.hare,confirm=true
  /orchestrate:manage
```

Selection rules for a new run without an explicit template:

- Bare interactive `/orchestrate` (or `/orchestrator`, `/orch`, `/orchestration`)
  goes straight to the `Orchestration template:` picker, then the `Objective`
  prompt, then starts the run — there is no intermediate action menu. Management
  lives under `/orchestrate:manage` (`Orchestrate manage:` menu with `new`,
  `templates`, `roles`, `request role (entry_role)`, `resume`, `list`, `delete`,
  `browser`, `steer`; all rows `NonDeletable`; `Esc` from a config page opened
  there returns to `Orchestrate manage:`).
- The picker lists effective template IDs in sorted order (`PreserveOrder`),
  including built-in `default` (`orchestrator` + `executor` + `reviewer` hub
  roles, all `model: main`, role-specific prompts, `entry_role: orchestrator`,
  reviewer read-only tools) unless overridden by `orchestrator.templates.default`.
  Built-in `default` is labelled `default (built-in)` and is non-deletable until a
  user override is created; a valid `default_template` is labelled `<id> (default)`
  and preselected (otherwise built-in `default` is initially highlighted).
  Followed by `Legacy roles / active model` and `+ New template`.
- **`+` / `-` in template pickers and lists**: with an empty filter, `+` (and
  `+ New template`) opens the roles-first template creation wizard (`Template ID:`
  → `Template roles (<id>):` known-role roles list → `Continue` → `Template
  topology:` → `New template <id>:` hub) and returns to the picker preselecting a
  saved template (or previous highlight on cancel) without starting a run. `-` or
  `Delete` on a user template row asks `Delete template <id>?` (default `no`);
  confirming deletes it (atomically clearing `default_template` if it was
  default), flashes the result, and reopens the picker. Non-deletable rows ignore
  `-`/`Delete` without closing.
- **Free-form template IDs vs role names**: template IDs follow
  `ValidateOrchestratorTemplateID` (1–64 runes, trimmed, first rune Unicode
  letter/digit, rest letters/digits/ASCII space/`.`/`_`/`-`, case-sensitive keys),
  so `My orchestrator` is valid; role names still follow
  `ValidateOrchestratorRoleName` (no whitespace or `:/\`, case-insensitive,
  canonicalized lowercase, duplicate case variants rejected). `model: main` binds
  to the active session model at run start (provider optional); non-`main` template
  roles need both `model` (in `models[].id`) and matching `provider`.
- **Global role lists and detail (`/config → Orchestrator → Roles`)**: the
  `Orchestrator roles:` list has role rows, `— add role —` (`__add__`,
  `NonDeletable`), and supports `+` (empty filter) to start add, `-` to confirm
  `Remove role <name>?`, and `e` on a role row to open `Edit role <name>:`;
  `Delete` works even with non-empty filter text on deletable rows, while
  `Backspace` only edits the filter. Role detail rows are `Model & provider`,
  `Thinking level`, `Instructions / prompt`, `Allowed tools`, and `Remove role`
  (each confirmed choice saves to home config via `saveOrchestratorSection` and
  reopens `Edit role <name>:`). Role add is buffered (`Role name:` → `Role model
  (<name>):` → `Role thinking level (<name>):` → `Role prompt (<role>):`) and
  writes only on the final prompt step; cancelling an add step backs out without
  adding the role.
- **`Model & provider` and prompt presets (roles)**:
  - `Model & provider` uses one atomic picker (`Role model (<name>):`):
    `main (same as default — active session model)` (`main` with empty provider)
    first, then configured catalog models, then `— other model —` (provider
    picker → provider model list / custom model input). `resolveCatalogRoleModel`
    accepts only `main` or a configured `models[].id` (never upserts into
    `models:`) and flashes an error without changing the role otherwise. There is
    no separate free-text `Provider` row. Picking `main` sets provider to `""`.
  - `Role prompt (<role>):` offers `orchestration` (preset key `orchestrator`),
    `reviewer`, and `executor` presets first, then `Keep current prompt` (only
    when current prompt is non-empty), `Custom prompt…` (`Custom role prompt
    (<role>):` input seeded from current prompt or role default preset, else
    `executor` preset), and `(no extra prompt)`. Presets live in embedded
    `prompts/orchestrate/preset_<key>.md` (overridable under `<prompts.dir>/orchestrate/`),
    render `{{.Role}}` with the actual role name, and reuse the built-in default
    role prompt (`BasePrompt`) plus `coding-posture` from `Priority:` for
    `executor` and `reviewer` from `When reviewing:` for `reviewer` (both loaded
    via embedded `LoadModeBody`). Initial highlight is a matching rendered preset,
    else `Keep current prompt` when non-empty, else the role-name default preset
    (`orchestrator`/`coordinator`/`lead` → `orchestrator` key;
    `reviewer`/`review` → `reviewer`; `executor`/`coder`/`developer` →
    `executor`), else `Custom prompt…`. Choosing a preset on a newly added role
    with empty `allowed_tools` applies the suggested read-only set for `reviewer`
    (other presets leave pool defaults).
- **Template draft roles (roles first)**: new templates open `Template roles
  (<id>):` right after `Template ID:`; hub `Roles` reopens the same list with a
  `Done` row (`Continue` during initial creation). Draft roles are `Editable`
  rows (`role:<name>`) followed by `NonDeletable` `+ Add role` and `Continue`/`Done`.
  With an empty filter: `+` opens `Add role (<id>):`, `-` removes the highlighted
  draft role immediately from the draft (highlighting the nearest remaining role
  and clearing `draft.EntryRole` if it pointed at that role), and `e` opens
  `Role <name>:` on `Editable` rows (`Delete` also removes from the draft even
  with non-empty filter text). Esc/`Continue`/`Done` only move within the
  in-memory draft:
  - `Add role (<id>):` known-role dropdown lists built-in `orchestrator`,
    `reviewer`, `executor` (labels = keys, descriptions = associated preset
    prompt summaries, omitting preset keys already in the draft
    case-insensitively), then configured global roles not already in the draft
    (label = global role name, description = binding + prompt summary), then
    `Custom role name…`.
  - Add sub-flow is buffered: `Role model (<name>):` → `Role thinking level
    (<name>):` → `Role prompt (<role>):`, committed to `draft.Roles` only on the
    last step. Preset dropdown picks seed the rendered preset prompt and `main`
    model; global-role dropdown picks seed the global role's fields (falling
    back to the role's default preset prompt when its prompt is empty, and `main`
    when model is empty); `Custom role name…` asks `Role name:` first and seeds
    `main`. Cancelling any sub-step returns to `Template roles (<id>):` with
    nothing added.
  - `Role <name>:` detail rows are `Model & provider`, `Thinking level`,
    `Instructions / prompt`, `Allowed tools`, `Context window`, `Max tokens`,
    `Remove role` (confirmed), and `Back to roles list` (or `Back to template
    draft` for direct callers). All edits mutate only `draft.Roles`; nothing is
    written to config or disk until `Save template`.
- **`Default template` and `customized` models**: on `/config → Orchestrator →
  Templates` (`Orchestrator templates:` list), the `Default template` row opens
  `Default template:` with sorted effective IDs plus `customized` and `(none)`.
  Picking an existing ID or `(none)` writes once via
  `setDefaultOrchestratorTemplateByID` (template detail pages instead toggle
  `Set as default template` / `Clear default template` directly). Picking
  `customized` opens the model-customization wizard described under `/config`.
- Noninteractive runs (no picker/input callbacks) use `default_template` when set
  (checked against effective templates, so `default_template: "default"` works).
  Without `default_template`, they use legacy `orchestrator.roles` only when the
  user `orchestrator.templates` map is empty (built-in `default` is not auto-chosen
  noninteractively), and fail explicitly listing sorted user template IDs when
  user templates exist without `default_template`.
- `goa --orchestrate <run-id>` only resumes a persisted run headless; it never
  starts a new run.

During a run the footer keeps workdir/git branch and mode badge on line 1 and shows
per-role rows (spinner by busy role label, right-aligned `(provider) model • level`
and per-provider quota). Press **`Esc`** (even with the completion popup open) to
stop running models (`⏹ orchestration stop requested (Esc)` flash; outcomes
reported as `cancelled`, not `crashed`).

See `docs/ORCHESTRATOR.md` and `docs/CONFIGURATION.md` (Orchestrator and named
templates) or `/orchestrate??` for full semantics.

### `/provider` — Manage providers

```
Usage: /provider [list|set <id>]
Aliases: /prov

Manage LLM providers.
  /provider        → Show current provider
  /provider list   → List all configured providers
  /provider set local → Switch to "local" provider
```

### `/session` — Session management

```
Usage: /session [list | save [name] | restore [name] | delete [name] | new | import <path>]
Aliases: (none)

Manage saved sessions and session lifecycle.
  /session                        → Show interactive restore picker (default)
  /session list                   → List all saved sessions
  /session save my-work           → Save the current session as "my-work"
  /session restore my-work        → Restore the "my-work" session
  /session delete my-work         → Delete the "my-work" session
  /session:new                    → Start a fresh session (clears history, stats)
  /session:import:./debug.zip     → Import a session from an export ZIP
```

The `new` subcommand replaces the former `/new`, `/reset`, `/clear` commands.
The `import` subcommand reads a ZIP file produced by `/export` and adds its
session to the saved sessions list, using the ZIP filename as the session name.

### `/undo` — Undo last turn

```
Usage: /undo
Aliases: /u

Remove the last conversation turn from history. Only works if the
previous turn was a tool execution.
```

### `/stop` — Stop agent

```
Usage: /stop
Aliases: (none)

Signal the agent to stop its current operation and return control to the user.
```

### `/retry` — Retry last agent turn

```
Usage: /retry
Aliases: (none)

Re-run the last agent turn. Useful if a tool failed transiently.
```

### `/memory` — Manage memory

```
Usage: /memory <list|read|write|append|delete> [name] [content]
Aliases: /mem

Manage persistent memory files stored in .goa/memory/.
  /memory list         → List all memory files
  /memory read foo     → Read the "foo" memory
  /memory write foo ...  → Write/replace "foo" memory
  /memory append foo ... → Append to "foo" memory
  /memory delete foo   → Delete "foo" memory
```

### `/dream` — Consolidate memories

```
Usage: /dream [apply|review|status]
Aliases: (none)

Consolidate raw memory files into a single, cleaned memory file.
  /dream            → Run a dream and write a review file to .goa/memory.dream/
  /dream apply      → Run a dream and apply the result to .goa/memory.consolidated/
  /dream review     → Run a dream and show a diff summary
  /dream status     → Show dream configuration
```

Dreams are non-destructive: the input `.goa/memory/` files are never
modified. When applied, the original memories are backed up to
`.goa/memory.backup/<timestamp>/` before the consolidated file is written.

### `/config` — View/edit config

```
Usage:
  /config                                  Open the interactive settings menu (non-interactive: print summary)
  /config:get [<key>]                      Print '<key> = <value> (layer: <layer>, file: <file>)', or bare summary
  /config:set <key> <value>                Set a key atomically (also /config:set:<key>:<value>)
  /config:schema [<filter>]                List settable key patterns with examples (optional substring filter)
  /config:remove <key>                     Remove a key or override (also /config:remove:<key>)
  /config:remove provider <id>             Remove a provider (and its models)
  /config:remove model <id>                Remove a model
  /config:add provider <id> <endpoint> [api-key]
  /config:add model <id> <provider-id> <model-name>
  /config:reload                           Strictly reload config from all cascade layers
  /config:temp <setting> <on|off>          Session-only loop-detector override (never persisted)
Aliases: (none)
```

**Syntax rule**: `/config` is not `SpaceArgsCapable` — always put a colon right
after `config` (`/config:set ...`, never `/config set ...`, because space-only
`/config set k v` does not route). Between `<key>` and `<value>` a space or colon
works (`/config:set tools.enabled.agent true` and
`/config:set:tools.enabled.agent:true` are equivalent). Slash `set` consumes
exactly ONE separator after `<key>` so interior spaces and colons (`http://...`,
JSON objects) survive verbatim; pass one pair of double quotes around a string
to unquote it (`""` clears string / `teams.active` override; `""`, `"null"`,
`"inherit"` clear pointer fields). Whole map entries (`orchestrator.roles.*`,
`teams.definitions.*`, `tools.*.roles.*`) accept JSON or YAML objects and are
persisted as complete entries so sibling fields are not lost.

Canonical aliases exist for only two keys: `thinking_level` →
`thinking_levels.main_agent` and `execution.max_tool_repeat` →
`execution.max_tool_repeat_total`.

`/config:temp` accepts only `think_loop_detection`, `tool_loop_detection`,
`stream_loop_detection`, or `thinking_stall_detection` and applies a
session-only override to the loop detector (never written to YAML; headless
sessions without a loop detector flash that it is unavailable). `/config:reload`
strictly reloads home + project + local layers (refusing broken/dropped layers
and keeping last-good config on failure) and syncs live runtime sections —
unlike `/reload`, which reloads only skills and `AGENTS.md` context files.

Persistence layers (`goa config set` CLI uses the exact same layer rules):
  - `teams.active` → local `<project>/.goa/config.local.yaml` (setting `""` or
    `/config:remove teams.active` removes the local override).
  - `tools.enabled.*` and canonical toggle flags (`tools.image_generation.enabled`,
    `tools.smartsearch.enabled`, `tools.enabled.clarify_disabled`) and other
    `tools.image_generation.*` plus `execution.auto_heal_tool_calls` → project
    `<project>/.goa/config.yaml` (at each tool's canonical `FlagPath`, with raw
    inverted storage for `clarify_disabled`: `tools.enabled.ask_user_question
    false` stores `tools.enabled.clarify_disabled: true`).
  - Everything else → home `<home>/.goa/config.yaml` (`~/.goa/config.yaml` by
    default; `<GOA_HOME>/.goa/config.yaml` when `GOA_HOME` is set), **except**
    `adjustPlanLayer` placement: general leaves and complete map entries write
    to the highest layer (`local > project > home`) whose YAML file already
    contains that path, and sequence elements (`providers`/`models` by `id`)
    write the complete element to the layer containing that `id`, falling back
    to the default layer above when not yet present in any file. `active_provider`
    and `active_model` are paired (switching one persists the matching other).
  - With `--config <path>`: project/local layers are not loaded and **all**
    persistence goes to `<path>`.

Settings menu entries (`Settings:` selector rows in exact order):
  Mode, Active model, Provider, Manage models, Execution mode, Retry settings,
  Compression, Theme, Spinner, Spinner location, Thinking level, Thinking blocks,
  Show thinking, Multi-agent, Orchestrator, Teams, Tools, Image generation,
  Bash, MCP servers, Sandbox, Loop detection, Skills, Goals.

Full syntax/layer/atomicity/watcher reference and copy-pasteable model recipes
for `orchestrator`, `delegate_to`, `agent`, `agent_swarm`, and `teams` are in
`goa://CONFIGURATION` (sections `Model self-service configuration` and
`Saving Config Changes`). For non-interactive shell configuration, see the
`goa config` CLI (`goa://CLI` → `Configuration CLI (goa config)`):
`goa config get <key>`, `goa config set <key> <value>`, and
`goa config schema` (no `goa config remove` or `goa config reload` subcommands —
use `/config:remove` and `/config:reload` inside Goa).

The **Image generation** entry is `generate_image`'s own page: its switch, the
live model set, and every `tools.image_generation.*` knob. The switch registers
or unregisters the tool in the running session through the image gate and
persists to the project config, so no restart is needed. With no image-capable
provider the row reads `on · blocked: <reason>` and `/tools` does not list the
tool at all.

The **Orchestrator** entry opens `Orchestrator settings:` with `Roles`,
`Templates`, `Request role (entry_role)`, `Pool`, `Defaults`, and `Retention`.
Role lists, `Model & provider`, and prompt presets behave as described in the
`/orchestrate` section above:

- **Roles**: `Orchestrator roles:` (`+` add with empty filter, `-` confirm
  remove, `e` or `Enter` opens `Edit role <name>:` with `Model & provider`,
  `Thinking level`, `Instructions / prompt` preset picker, `Allowed tools`,
  `Remove role`); global role edits write home config on each confirmed field.
- **Templates**: `Orchestrator templates:` lists effective templates sorted by
  ID (label `<id>` plus ` (default)` when current default and ` (built-in)` for
  non-overridden built-in `default`; `NonDeletable` only for non-overridden
  built-in `default`), then `+ New template` and `Default template` (both
  `NonDeletable`). `+` on the list (empty filter) or `+ New template` launches
  the roles-first creation wizard; selecting a template opens `Template <id>:`
  (`Edit template` or `Create user override in editor` for non-overridden
  built-in `default`, `Set as default template`/`Clear default template`,
  `Delete template` on user-owned templates, `Topology`, `Request role
  (entry_role)`, and `Role: <name>` rows — all `NonDeletable`, so `-`/`Delete`
  do nothing on the detail page). `default_template` is also the config key
  used by noninteractive template selection.
- **Default template: `customized` wizard**: `Default template` on `Orchestrator
  templates:` opens `Default template:` with sorted effective IDs, `customized`,
  and `(none)` (preselected when `default_template` is empty or not in effective
  templates; Esc backs out via `m.back()`). Choosing an existing ID or `(none)`
  validates a deep-copied candidate and writes once via
  `setDefaultOrchestratorTemplateByID` (on failure flashes `Cannot update
  default template: ...` and reopens `Default template:`; on a higher-layer
  override flashes that home config was written but project/local overrides
  it). Choosing `customized` opens the wizard on base = `default_template` when
  non-empty and present in `EffectiveOrchestratorTemplates`, else built-in
  `default`:
  1. `Customize models (<baseID>):` lists sorted role rows (label `<name>`,
     description `formatBindingLabel(role) + " · " +` thinking level with
     `default` when unset), then
     `same as default for all roles` (sets every draft role `Model = main`,
     `Provider = ""`), `Review & save…`, and `Cancel`. Selecting a role runs
     `Role model (<name>):` then `Role thinking level (<name>):` and commits
     that pair to the wizard's in-memory draft together (cancel returns to
     `Customize models` with the prior binding).
  2. `Review & save…` opens multiline `Review & save models (<baseID>):` (title
     includes a `  <name>: <binding> · <level>` line per role) with `Save as
     <baseID> user override & set default`, `Save as new template & set
     default`, `Save as new template only` (keeps current `default_template`),
     `Back to bindings`, and `Cancel`. New-template saves ask `Template ID:`:
     input is trimmed, must pass `ValidateOrchestratorTemplateID`, and must not
     exist in `EffectiveOrchestratorTemplates` (invalid input flashes `Invalid
     template ID: ...` and re-prompts; Esc returns to Review).
  3. Each save makes one `saveOrchestratorTemplateDraft` call (one home
     `orchestrator` write). Save failure flashes `Cannot save template: ...`
     and stays on Review so you can retry. Success returns via `m.back()` (or
     `Default template:` if history is empty); a higher-precedence project/local
     override instead flashes that home config was written but overridden and
     reopens `Default template:`. `Cancel` or Esc on bindings/Review calls
     `cancelToDefaultPicker`, reopening `Default template:` directly without
     changing `m.history`. Neither the wizard nor `Default template:` changes
     `active_model` or `active_provider`.

### `/team` — Manage agent teams

`/team` is the one command that implements `SpaceArgsCapable` (`AcceptsSpaceArgs() == true`), so both space (`/team run ...`) and colon (`/team:run:...`, `/team run:...`) forms route.

```
Usage:  (colon "/team:sub:arg" and space "/team sub arg" forms both work)
  /team                       Interactive team picker → action menu (non-interactive: usage + summary)
  /team activate <name>       Activate for this session; persists teams.active to <project>/.goa/config.local.yaml
                              (also /team activate:<name>, /team:activate:<name>, /team:use:<name>, /team:<name>)
  /team off                   Deactivate team and restore prior model/mode/thinking/agent-driven state; clear local teams.active
                              (aliases: deactivate, none; /team:off)
  /team status [name]         Session vs configured teams.active, members (provider, model, thinking, mode, pool),
                              review policy/gates, delegation, defaults, workflow stages, drift, active run (/team:status)
  /team run <name> <task>     Run team workflow on <task> (/team run:<name> <task>, /team:run:<name>[:<task>], /team run <name>:<task>)
  /team list                  List defined teams (/team:list)
  /team show <name>           Show a team definition (/team:show:<name>)
  /team sync                  Re-apply active team definition and clear drift (/team:sync)
  /team add                   Open add-team wizard; offers workflow stage configuration after save (/team:add)
  /team remove <name>         Remove a team after confirmation (/team:remove:<name>)
  /team help                  Show long help (/team:help)
```

- **Activation starts no turn and sends no model message**: activating a team
  switches session model/mode/thinking/review and pool members in memory (session
  overrides are never persisted over your saved `active_model`, mode, or
  agent-driven preferences; prior state is restored on switch/deactivate).
- **`/team:run` session-only activation vs `/team:activate` persistence**:
  `/team run` activates the team for the session **without** writing
  `teams.active` to `.goa/config.local.yaml` (`Session active team` in
  `/team:status` differs from `Configured teams.active`), refuses concurrent
  workflow runs (`workflow for team <name> is already running (Esc to stop)`),
  prompts for `<task>` interactively when omitted (Esc cancels without running;
  empty submit does not start), and preserves colons/URLs in inline `<task>`.
  Press `Esc` (with no input prompt/overlay open) to cancel the running workflow —
  cancels the active stage and remaining stages and posts a cancellation chat
  message without reverting session team activation (`/team off` restores).
- **Via `goa` tool**: only non-interactive `/team:status`, `/team:off`,
  `/team:deactivate`, and `/team:activate <name>` are allowed; bare `/team`,
  `/team:run`, pickers, and input prompts are refused.
- Full policies (`review`, `review_gates`, `delegation`, `defaults`), loader
  heals, and `/config → Teams` UI are documented in `goa://TEAMS`.

### `/skill` — Manage skills

```
Usage: /skill [run <name> [args...] | show <name>]
Aliases: /sk

Manage and execute skills.
  /skill            → List all available skills
  /skill run review src/auth.go  → Run a skill
```

### `/tools` — Tool management and execution

```
Usage: /tools [<name>] [:on|:off] [:<key>=<value>,...]
Aliases: (none)

List, inspect, toggle, or directly execute tools.
  /tools                          → List all registered tools
  /tools:read                     → Show detailed info about a tool
  /tools:memento:on                → Enable a configurable tool
  /tools:bg_exec:off               → Disable a configurable tool
  /tools:python:on                 → Enable the python tool
  /tools:python:off                → Disable the python tool
  /tools:search:pattern=TODO       → Execute a tool directly
  /tools:search:glob=*.go,pattern=test  → With multiple params

Tool execution runs the tool immediately and displays output in the
conversation (not sent to the model). Parameters use comma-separated
key=value syntax. Supported types:
  strings:    pattern=test
  booleans:   case_sensitive=true, recursive=false
  integers:   max_results=50, context_lines=3
```

### `/plugin` — Plugin management

```
Usage: /plugin[:<subcommand>[:<arg>]]
Aliases: /plugins

Manage JS plugins — install, list, enable, disable, remove.

  /plugin                          Interactive selector (Enter to toggle on/off)
  /plugin:list                     List installed plugins with status and hash
  /plugin:install:<git-url>        Install a plugin from a git URL
  /plugin:remove:<id>              Uninstall a plugin
  /plugin:enable:<id>              Activate a disabled plugin (trust-gated)
  /plugin:disable:<id>             Deactivate an enabled plugin
```

Installation workflow:
```
/plugin:install:https://github.com/user/my-plugin.git   → clone + validate + hash
/trust:my-plugin                                          → approve (first time only)
/plugin:enable:my-plugin                                  → activate
/reload                                                   → load the JS runtime
```

See [PLUGINS.md](PLUGINS.md) for the full plugin development guide and API
reference. The **provider-quota** plugin (bundled) is the canonical reference
implementation.

### `/hotkeys` — Show keyboard shortcuts

```
Usage: /hotkeys
Aliases: (none)

Display every keyboard shortcut grouped by category (navigation, editing,
application actions). Shortcuts come from the default keybinding set.
  /hotkeys     Show the shortcut table
```

### `/login` — provider credentials (OAuth sign-in and API keys)

```
Usage: /login[:<provider>[:<kind>[:<token>]]]
Aliases: (none)

Manage credentials for providers: OAuth sign-in, device-code sign-in, and API
keys. ANY provider in the catalog can be given a key — including gateways with
no dedicated sign-on flow (e.g. /login:vercel:apikey).
  /login                          → List stored providers + the sign-on surface
  /login:<provider>               → Default (or only) sign-on flow for a provider
  /login:<provider>:apikey        → Store an API key for a provider
  /login:<provider>:oauth         → Start OAuth sign-in (copilot/github/openai-codex/zai/bigmodel)
  /login:<provider>:oauth:device  → Headless device-code sign-in
  /login:<provider>:<token>       → Legacy form: stored as an API key

Credential resolution order: provider `api_key` in config → auth store
(~/.goa/tokens.json) → the provider's catalog environment variable (e.g.
AI_GATEWAY_API_KEY for vercel, OPENROUTER_API_KEY for openrouter).

z.ai / BigModel Coding Plan: `/login:zai:oauth` (alias `z.ai`, or
`/login:bigmodel:oauth`) opens a browser authorization and stores BOTH Coding
Plan credentials — the business access token and the zcode JWT. The flow polls
for the result rather than listening on a local callback, so it also completes
over SSH/headless. These are what the Coding Plan reset-credit surface needs
(`/quota:resets`); the API key alone cannot authenticate there. Sign-in is
independent of the API key: use both, one for inference, the other for reset
credits. See PLUGINS.md → "z.ai Coding Plan reset credits".

Z.ai / BigModel Start Plan (free GLM tier): the same `/login:zai:oauth` /
`/login:bigmodel:oauth` sign-in also covers the dedicated Start Plan providers
(`zai-start-plan`, `bigmodel-start-plan`) — the runtime resolves their zcode
JWT from the family login. They appear in `/login`'s curated list, in
`/quota` with per-model balance rows, and serve GLM-5.3-Flash, GLM-5.2 and
GLM-5-Turbo on the quota-based plan backend. See PROVIDERS.md → "Z.ai /
BigModel Start Plan".
```

### `/logout` — Clear provider tokens

```
Usage: /logout:<provider>
Aliases: (none)

Remove stored authentication tokens for the specified provider.
  /logout:openai    → Remove OpenAI tokens
```

### `/pair` — Pair programming mode

```
Usage: /pair:<task description>
Aliases: (none)

Enable pair programming mode with planner + coder agents.
The planner decomposes the task and the coder implements it.

Examples:
  /pair:Implement user authentication
  /pair:Refactor the database layer
```

### `/permission` — Manage tool permission rules

```
Usage: /permission [list|add|remove|clear]
Aliases: (none)

Manage access control rules for tool execution. Patterns support
`*` (single-segment) and `**` (multi-segment) wildcards.
  /permission                          → Show current rules
  /permission:list                      → Alias for show
  /permission:add:<pattern>:<decision>  → Add a rule (allow|deny|ask)
  /permission:remove:<id>               → Remove a rule by index
  /permission:clear                     → Remove all rules
```

### `/pipeline` — Multi-agent pipeline management

```
Usage: /pipeline [subcommand]
Aliases: (none)

Manage multi-agent pipeline runs. A pipeline executes stages sequentially
(planner → coder → reviewer) with each agent building on the previous output.

  /pipeline                   → List active pipelines
  /pipeline:list              → List all pipeline runs
  /pipeline:cancel            → Cancel the current pipeline
```

See [WORKFLOWS.md](WORKFLOWS.md) for workflow-based pipelines.

### `/prompt` — Show assembled system prompt

```
Usage: /prompt
Aliases: /sp

Display the assembled system prompt including the active profile,
memory injections, and skill content. Useful for debugging what
the agent currently sees.
Also accessible via Ctrl+P and the side panel prompt tab.
```

### `/pty` — Manage Pseudo-Terminal sessions

```
Usage: /pty[:subcommand[:args]]
Aliases: (none)

Manage pseudo-terminal sessions started by the agent via the terminals tool.
  /pty                    → List active PTY sessions
  /pty:ps                 → List active PTY sessions
  /pty:kill:<id>          → Terminate a session (SIGTERM → SIGKILL)
  /pty:read:<id>          → Read last 100 lines of output
  /pty:read:<id>:<N>      → Read last N lines
  /pty:read:<id>:N:ansi   → Read last N lines with ANSI codes preserved
  /pty:monitor:<id>       → Open live monitor overlay
  /pty:write:<id>:<text>  → Send input to a session
```

### `/quit` — Exit Goa

```
Usage: /quit
Aliases: /q, /exit

Exit Goa. If an agent session is running, you will be prompted to confirm.
```

### `/reload` — Reload skills and context

```
Usage: /reload
Aliases: (none)

Reloads all skill directories and context files (AGENTS.md) from disk,
updates the skill registry, and rebuilds the system prompt. No restart needed.

What gets reloaded:
  - Skills: re-scans all SKILL.md directories
  - Context: re-scans for AGENTS.md/CLAUDE.md files (ancestor walk)
  - Shortcuts: re-registers /<command> shortcuts for skills with
    "command:" frontmatter
```

### `/review` — Interactive code review

```
Usage: /review[:commit]
Aliases: (none)

Start an interactive code review against a git commit or working tree changes.
Opens a pager where you can scroll, add comments, and submit to the agent.

  /review              → Review working tree vs HEAD (or HEAD^1..HEAD)
  /review:<commit>     → Review against a specific base commit
  /review:file:<path>  → Review a single text file (no git required)
  /review:list         → List last 10 commits
  /review:status       → Show active review sessions
  /review:submit       → Send the review to the main agent
  /review:export       → Export review to review_<base>_<timestamp>.md

Example:

  /review:file:internal/app/tui.go

Pager keys: ↑/↓ (scroll), c (comment), e (edit comment), d (delete comment),
b (change base), s (submit), x (export), q/Esc (close). The single-file pager
(/review:file:<path>) shares all keys except b.
```

### `/reviewer` — Code review with coder+reviewer cycle

```
Usage: /reviewer:<task description>
Aliases: /rev

Enable code review mode with coder + reviewer agent cycle.
The coder implements and the reviewer checks for correctness, security, and style.

Examples:
  /reviewer:Add input validation
  /reviewer:Fix the sorting algorithm
```

### `/setup` — Launch setup wizard

```
Usage: /setup
Aliases: /init, /wizard

Launch the interactive setup wizard to configure providers, profiles,
execution mode, and project initialization. Automatically shown on first run.
Use at any time to reconfigure.
```

### `/stats` — Show token usage breakdown

```
Usage: /stats[:turn-number]
Aliases: /tokens, /tok

Show detailed token usage breakdown per turn. With a turn number,
show a detailed tree for that turn.
  /stats        → Show per-turn overview
  /stats:3      → Show detailed breakdown for turn 3
```

### `/swarm` — Swarm mode

```
Usage: /swarm[:on|:off|:<task>]
Aliases: (none)

Enable or disable swarm mode for parallel multi-agent task processing.

  /swarm:on           → Enable swarm mode
  /swarm:off          → Disable swarm mode
  /swarm:<task>       → Run a one-off swarm task
```

### `/telemetry` — Anonymous telemetry

```
Usage: /telemetry [:on|:off]
Aliases: (none)

Control anonymous usage telemetry for improving Goa.
  /telemetry       → Show current status
  /telemetry:on    → Enable anonymous telemetry
  /telemetry:off   → Disable anonymous telemetry
```

### `/theme` — Manage themes

```
Usage: /theme [:set:<name>|:edit:<name>]
Aliases: (none)

List, switch, or edit color themes.

  /theme                  → List available themes
  /theme:set:<name>        → Activate a theme (dark, light, custom)
  /theme:edit:<name>       → Open theme JSON in $EDITOR
```

### `/thinking` — Set reasoning effort level

```
Usage: /thinking [level]
Aliases: (none)

Set the reasoning effort level for the current agent.

Levels:
  off     — No reasoning
  minimal — Very brief reasoning (~1k tokens)
  low     — Light reasoning (~2k tokens)
  medium  — Moderate reasoning (~8k tokens)
  high    — Deep reasoning (~16k tokens)
  xhigh   — Maximum reasoning (~32k tokens)

Examples:
  /thinking       → Show current level
  /thinking:high  → Set deep reasoning
```

### `/thinking-blocks` — Toggle thinking block visibility

```
Usage: /thinking-blocks[:on|:off]
Aliases: (none)

Toggle the visibility of main-agent thinking/reasoning blocks.

  /thinking-blocks       → Show current status
  /thinking-blocks:on    → Expand thinking blocks
  /thinking-blocks:off   → Collapse thinking blocks
```

### `/tree` — Session tree viewer

```
Usage: /tree
Aliases: (none)

Display the session tree showing branches and forks.
See also `/fork`, `/clone`.
```

### `/trust` — Manage trust decisions

```
Usage: /trust [list|allow|deny|prompt]
Aliases: (none)

Manage trust decisions for external domains and resources.

  /trust                        → List trust decisions
  /trust:list                    → List trust decisions
  /trust:allow:<domain>          → Trust a domain
  /trust:deny:<domain>           → Deny a domain
  /trust:prompt:<domain>         → Prompt for a domain
```

### `/usage` — Show cross-session usage statistics

```
Usage: /usage[:scope]
Aliases: (none)

Show cumulative token usage across all Goa sessions (stored in
`~/.goa/usage.db`). Each model turn is recorded with project, provider, and
model tags.

  /usage or /usage:all      Global totals + per-project/provider/model breakdowns
  /usage:project            Usage grouped by project
  /usage:provider           Usage grouped by provider
  /usage:model              Usage grouped by model
  /usage:here               Usage for the current project only

Examples:
  /usage
  /usage:model
  /usage:here
```

### `/ui` — UI control commands

```
Usage: /ui:action[:args]
Aliases: (none)

Fine-grained UI control actions.

  /ui:theme:set:<token>:<color>   → Change a theme token color
  /ui:pane:show:<id>              → Show a pane
  /ui:pane:hide:<id>              → Hide a pane
  /ui:flash:<message>             → Show a flash message

Examples:
  /ui:theme:set:accent:#ff6600
  /ui:flash:Task completed
```

### `/update` — Check for updates

```
Usage: /update
Aliases: (none)

Check for a newer Goa release.
```

### `/version` — Show version

```
Usage: /version
Aliases: /v, /ver

Show the Goa version number and build information.
```

### `/workflows` — Run multi-stage workflows

```
Usage: /workflows [:list|:show:<name>|:run:<name>|:cancel]
Aliases: (none)

Run multi-stage, multi-agent pipelines with pre-defined roles.
  /workflows:list                              → List available workflows
  /workflows:show:implement-feature            → Show workflow details
  /workflows:run:implement-feature "Add auth"  → Run a workflow with input
  /workflows:implement-feature                 → Shorthand (same as :run:)
  /workflows:cancel                            → Cancel running workflow
```

See [USER-GUIDE.md](USER-GUIDE.md#1-workflows--multi-stage-pipelines) for full documentation.

## Registering a New Command

To add a new command, create a file in `core/commands/`:

```go
package commands

import (
    "fmt"
    "github.com/yourorg/goa/core"
)

func init() {
    core.RegisterCommand(&MyCommand{})
}

type MyCommand struct{}

func (c *MyCommand) Name() string    { return "mycommand" }
func (c *MyCommand) Aliases() []string { return []string{"mc"} }
func (c *MyCommand) ShortHelp() string { return "Do a thing" }
func (c *MyCommand) LongHelp() string {
    return "Detailed documentation for the /mycommand command.\n\nUsage: /mycommand <arg>\n\nExamples:\n  /mycommand foo → does foo\n"
}
func (c *MyCommand) Run(ctx core.Context, args []string) error {
    fmt.Println("Running mycommand with args:", args)
    return nil
}
```

## Command Context

The `Context` passed to `Run()` provides access to all Goa subsystems:

```go
type Context struct {
    Config              *config.Config        // Current config
    AgentManager        *AgentManager         // Agent lifecycle
    SessionStore        *SessionStore         // Session persistence
    ExecutionController *ExecutionController  // Mode management
    ToolRegistry        *tools.ToolRegistry   // Tool access
    ModeRegistry        *core.ModeRegistry    // Mode definitions
    ProviderManager     *provider.ProviderManager
    MemoryStore         *memory.MemoryStore
    SkillRegistry       *skills.SkillRegistry
    DocEngine           *DocEngine
    Commands            *CommandRegistry
    GoalManager         *GoalManager          // Goal tracking
    CronManager         *CronManager          // Scheduled tasks
}
```
