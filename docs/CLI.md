<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Goa — Command-Line Manual

Goa is a terminal-native AI coding agent. Started with no arguments it opens the
interactive full-screen TUI; the same binary also runs headless prompts, serves
the TUI as a web page, manages MCP servers and performs maintenance work.

This manual is the complete command-line reference: every mode, every option,
every configuration layer and every embedded document. `goa --help` prints it in
full, without starting the TUI.

## Synopsis

```
goa [options]                      Interactive TUI (default mode)
goa --resume [options]             Resume the project's most recent session
goa server [options]               Serve the TUI as a web page (Web UI)
goa config <subcommand> [options]  Read or change config keys offline from the shell
goa mcp <subcommand> [args]        Manage MCP servers from the shell
goa cleanup                        Reconcile project configuration (console only)
goa help [topic]                   This manual, or one topic in isolation
```

Apart from the documented subcommands, Goa takes **no positional arguments**. A
prompt is passed with `--prompt` (or `--prompt-file`); a stray word is reported
as an unknown command rather than silently ignored.

## Modes

| Mode | Selected by | What it does |
|------|-------------|--------------|
| **Interactive TUI** | `goa` (default) | Full-screen session: chat, tool calls, diffs, overlays, agent tabs |
| **Session resume** | `--resume` | Loads the most recent session of the current project before running (TUI, Web UI, or headless; see *Resuming the last session*) |
| **Headless** | `--prompt "<text>"`, `--prompt-file <path>` | Runs one prompt to completion, prints the result, exits (see *Headless mode*) |
| **Autonomous goal** | `--prompt "<objective>" --goal` | Runs the prompt as a goal objective (headless) |
| **Web UI** | `goa server` | Serves the *same* session over HTTP/WebSocket to a browser (see *Web UI*) |
| **Configuration CLI** | `goa config <subcommand>` | `get`, `set`, `schema` config keys offline and persist to the same layers as `/config:set` (see *Configuration CLI*) |
| **MCP servers** | `goa mcp <subcommand>` | Install, list, enable/disable, remove MCP servers — no TUI, no agent |
| **Project cleanup** | `goa cleanup` | Compare home/project configuration and confirm each removal — no TUI, no agent |
| **ACP server** | `--acp` | Speaks the Agent Client Protocol over stdin/stdout for editor clients |
| **Orchestrator resume** | `--orchestrate <run-id>` | Replays a persisted multi-agent run and resumes it headless |
| **Memory consolidation** | `--dream`, `--dream-apply` | Merges `.goa/memory/*.md`; `--dream-apply` writes the consolidated result |
| **Diagnostic export** | `--export-output <zip>` (`--export-session`, `--include-global-log`) | Writes a redacted ZIP bundle of session, logs and config for one issue |
| **Update check** | `--check-update` | Checks for a newer release and exits |
| **Profiling** | `--with-profiling`, `--cpuprofile`, `--memprofile`, `--trace` | Captures Go profiles for the run and writes them on exit |
| **Performance load** | `--perf-load` (`--perf-load-duration`) | Synthetic TUI load instead of an agent turn (rendering benchmarks) |
| **Help** | `goa --help`, `goa help [topic]` | Prints documentation and exits — never starts a session |

## Headless mode

`--prompt` (or `--prompt-file`) switches to a non-interactive session: one turn
(or a goal/orchestrator run) executes, the answer is printed to stdout, and the
process exits. Useful in CI, scripts and batch jobs.

```bash
# One prompt, plain output, no confirmation prompts, 10-turn ceiling
goa --prompt "summarise the changes in git status" --plain --yes --max-turns 10

# Autonomous goal with a budget
goa --prompt "make the test suite pass" --goal --max-turns 40 --timeout 30m

# Continue the current project's most recent session headless
goa --resume --prompt "now run the test suite" --plain --yes
```

Exit codes:

| Code | Meaning |
|------|---------|
| `0` | Success |
| `1` | Configuration or empty-prompt error |
| `2` | Provider/session start failure |
| `3` | `--max-turns` exceeded |
| `4` | `--timeout` expired |
| `5` | Goal not achieved |
| `6` | Orchestrator run failed |

`--yes` auto-approves every tool confirmation, which is what makes a headless
run unattended. Without it, confirmations are asked on the terminal when stdin
is a TTY, and refused outright when it is not — a pipe or a CI job cannot answer
a prompt, and blocking on one would hang the run.

## Resuming the last session

`--resume` automatically loads and continues the most recent session of the
current project, without opening the `/session` picker or passing a session
name:

```bash
goa --resume                         # Interactive TUI: open last session
goa server --resume                  # Web UI: resume before browsers connect
goa server --resume --server-ui blocks
goa --resume --prompt "and run the tests" --plain
goa --resume --prompt "finish the migration" --goal
```

Unlike `--orchestrate` (which resumes a specific multi-agent orchestrator run
headless), `--resume` continues an ordinary chat session and appends to its
transcript. Inside a running session, use `/session` (picker) or
`/session restore <name>` to switch sessions mid-flight.

### Which session is resumed

- **Current project only:** sessions are read from `<cwd>/.goa/sessions/` under
  the working directory Goa was started in (the same store `/session` uses).
  Start Goa from the project directory whose conversation you want to continue;
  sessions belonging to other project directories are never selected.
- **Last non-empty session:** regular `.jsonl` files are ordered exactly like
  `ListSessions` — most recent file modification time first, ties broken by
  session name descending — and the newest file containing at least one user or
  assistant message is chosen. Files are scanned lazily in that order, so older
  session logs are not read once a match is found.
- **Empty runs are skipped:** startup session files created by `goa` runs that
  never produced a user/assistant message (only system, token-stats, or
  model-selection markers) are ignored. Opening `goa` and quitting immediately
  therefore does not hide your last real conversation from `--resume`.

### What is restored

- **Conversation context:** rebuilt from the saved session events, honoring
  completed compaction checkpoints and replay payloads so the model sees the
  same post-compaction context the session continued from (plus the current
  system prompt).
- **Session identity and log file:** the original session ID is restored on the
  agent's stream options and in the session store, and the writer reopens
  `<name>.jsonl` in append mode — subsequent turns continue the same session
  file and keep its conversation identity. Replacing agent history still bumps
  the agent's cache generation so provider cache keys never point at a
  diverging context.
- **Editor input history:** the session's input history plus recent global
  history (bounded by `tui.history.max_loaded`) is installed into the prompt
  editor for Up-arrow recall once startup history loading settles.
- **Recorded model (by default):** when the session carries `model_selected`
  markers, its last recorded provider/model is re-applied to the provider
  manager, live config copy, agent stream options and footer — in memory only,
  never written back to `~/.goa/config.yaml`. Legacy sessions without model
  markers keep the current model selection.

### Model precedence with `--resume`

Explicit model selection beats the session's recorded model:

1. If `--model` or `--provider` is passed on the command line, or `GOA_MODEL` or
   `GOA_PROVIDER` is set in the environment, `--resume` keeps that explicit
   selection and only restores the conversation, session identity, and input
   history.
2. Otherwise, a session with model markers resumes on its recorded
   provider/model rather than the ambient `active_model` / `active_provider`
   config defaults (mirroring `/session restore`).

### When no previous session can be resumed

- **Interactive modes** (`goa --resume`, `goa server --resume`, including
  `--server-ui` variants): Goa keeps the freshly started session, shows a
  visible notice in the chat explaining that no previous session was found and
  a new session was started (or naming the load/list error when an existing
  session fails to read), and continues running normally. TUI startup never
  aborts.
- **Headless modes** (`--prompt`, `--prompt-file`, or `--goal` with a prompt):
  Goa restores nothing silently and **never sends the prompt to the model on
  empty context**. It prints an error reporting that no previous session was
  found (or the underlying load error) through the headless error renderer and
  exits with code `1` — the existing configuration/input error code documented
  in the table above. Scripts that resume then prompt can rely on exit `0`
  meaning the resumed conversation actually ran.

### Web UI and multi-project servers

- `goa server --resume` restores the session synchronously during startup
  before `webReady` opens. The first browser snapshot therefore already carries
  the restored transcript, session ID, and projector state — browsers never
  see a flash of an empty session that later gets replaced.
- `goa server --resume --server-projects-root DIR` forwards `--resume` to every
  child `goa server` process spawned by the multi-project supervisor. Each
  child runs in its own project directory, so each project resumes its own
  latest session when its child server is opened on demand.

### Incompatible flags

`--resume` composes with `--prompt`, `--prompt-file`, `--goal` (with a prompt),
`--server-ui`, and model/provider overrides. It is rejected at startup with
exit code `1` and a message stating that `--resume` is incompatible with the
other flag, before the TUI or agent session starts, when combined with flags
that run or manage a different kind of session:

- `--orchestrate` (orchestrator run resume has its own event-log continuation)
- `--acp` (ACP clients drive sessions over the Agent Client Protocol)
- `--dream` and `--dream-apply` (memory consolidation maintenance modes)
- `--check-update` and `--perf-load` (exit/synthetic benchmark modes)
- `--export-output`, `--export-session`, and `--include-global-log`
  (diagnostic bundle export; pass `--export-session` for one specific session)

## Web UI (`goa server`)

`goa server` runs the ordinary interactive session against a virtual terminal
and streams the resulting session to browsers — same engine, same agent, same
commands. By default browsers get the `chat` page (Native Chat / Goa Chat).
Nothing about the session changes; only how the page presents it.

Surface selection flags and precedence (full reference in
[WEBUI.md](WEBUI.md)):

| Flag / input | Values | Effect |
|---|---|---|
| `--server-ui` | `chat` (default), `blocks`, `cells` | Default UI served by this `goa server`. `chat` selects Native Chat (Goa Chat); `blocks` the HTML blocks console plus live cell band; `cells` the legacy cell-terminal plane. |
| `--server-cells` | bool | Legacy shorthand for default `cells`. Beats `GOA_SERVER_UI` and YAML `server.ui`. **Conflicts** with `--server-ui chat` or `--server-ui blocks` — the process exits with an error before binding a socket (`--server-ui cells` agrees). |
| `GOA_SERVER_UI` (env) | `blocks`, `chat`, `cells` | Overrides YAML `server.ui`; overridden by `--server-ui` and `--server-cells`. |
| `server.ui` (YAML) | `blocks`, `chat`, `cells` | Config default for `server.ui` (`~/.goa/config.yaml` or `.goa/config.yaml`). |

Precedence for the server default: `--server-ui` > `--server-cells` (when
`--server-ui` unset) > `GOA_SERVER_UI` / YAML `server.ui` > `chat`. Setting
`server.ui` via `/config:set server.ui blocks` affects **future** server starts.

Per-tab overrides work on every running `goa server` regardless of its default:
open `/s/<sessionID>?ui=chat`, `?ui=blocks`, or `?ui=cells`. `?mode=plain`,
`/s/<id>/page`, and `/s/<id>/text` always win over `?ui=chat`. `goa attach`
always requests the `cells` plane and works with any `--server-ui` setting
(`renderLoop` is lazy and starts on first terminal client). In multi-project
mode (`--server-projects-root DIR`), `--server-ui` and `--server-read-only` are
forwarded to child session servers.

Key `goa server` flags:

- `--server-addr <host:port>` — bind address (default `127.0.0.1:8080`; loopback
  only without auth; non-loopback binds require `--server-auth` or explicit
  `--insecure-no-auth`).
- `--server-ui chat|blocks|cells` — default browser UI (see table above).
- `--server-cells` — legacy `cells` default (equivalent to `--server-ui cells`).
- `--server-read-only` — viewers only: browsers see the session but prompts,
  steering and uploads are refused (`read_only`).
- `--server-max-clients N` — maximum browser driver attachments (0 = built-in
  default 8; total Hub attachments cap is 2× drivers, extra slots become
  read-only viewers).
- `--server-auth none|token|basic`, `--server-auth-token`, `--server-auth-user`,
  `--server-auth-password`, `--insecure-no-auth` — authentication
  (`GOA_SERVER_AUTH_TOKEN` / `GOA_SERVER_AUTH_PASSWORD` preferred over passing
  secrets on argv).
- `--server-projects-root DIR`, `--server-max-sessions N`,
  `--server-session-idle DURATION` — multi-project supervisor mode.

The full server reference is [WEBUI.md](WEBUI.md) (including
[Native Chat](WEBUI.md#8-native-chat-goa-chat)).

## Configuration CLI (`goa config`)

`goa config` is the non-interactive configuration subcommand for shells, scripts,
and models running outside the TUI. It runs **before** crash-log creation, normal
flag parsing, and subsystem startup (`DispatchEarlyCLI` → `runConfigCLI` in
`internal/app/cli_config.go`): no TUI starts, no provider is initialized, no API
keys or network calls are needed, and running `goa config` from any directory does
**not** create `<cwd>/.goa` or `<cwd>/.goa/crash.log` (contrast `goa --help` or
`goa help config`, which go through normal help startup and do create a crash log
file under the working directory's `.goa/`).

```
Usage:
  goa config get [<key>] [-json]
  goa config set <key> <value...>
  goa config schema [-json]
  goa config help | --help | -h
```

Only three subcommands exist: `get`, `set`, and `schema` (plus `help` / `--help` /
`-h`). There are **no** `goa config add`, `goa config remove`, `goa config reload`,
or `goa config temp` subcommands — inside a session use `/config:add`,
`/config:remove`, `/config:reload`, or `/config:temp`.

**Flags** (accepted before or after subcommands):

- `json` (`-json` or the double-dash spelling — both one and two leading dashes
  work like Go's `flag` package): for `get`, prints the pure JSON-encoded value
  (so strings are double-quoted JSON strings); for `schema`, prints a JSON array
  of key specs (`pattern`, `example_key`, `example_value`, `summary`). Pass the
  flag bare without `=...`.
- `--config <path>` (also `-config <path>` or `-config=<path>`; accepted **before**
  `config` too, e.g. `goa --config <path> config get active_model`): replaces the
  two project layers on load (embedded defaults, home config, `GOA_*` variables,
  and CLI flags still apply) and redirects **all** `set` persistence to `<path>`.
- `--home <dir>` (also `-home <dir>` or `-home=<dir>`; accepted **before** `config`
  too): home root `<dir>` that holds `.goa/config.yaml` (`<dir>/.goa/config.yaml`).
- `--`: end of flags — every later token is treated as positional. Only `json`,
  `config`, `home`, `help`, and `h` are recognized as flags, and **unrecognized**
  `-...` tokens are also passed through as positional arguments. So negative
  numbers work directly as values (`goa config set goals.default_turn_budget -1`),
  while `--` is the escape hatch when a literal value equals a recognized flag
  name (e.g. setting a string to the literal text `-json`: put `--` before that
  value so the `json` boolean flag is not triggered). In `get <key>`, only the
  first positional token after `get` is read as `<key>`.

Subcommand behavior and exact output formats:

| Subcommand | Stdout on success | Stderr / exit code |
|---|---|---|
| `goa config get <key>` | Effective merged value + `\n`: strings unquoted raw, numbers/bools plain, structs/maps/slices compact JSON with snake_case yaml keys (`config.FormatConfigValue`). With `-json`: `json.Marshal(config.ToJSONCompatible(val)) + "\n"` (strings quoted). | Stderr empty, exit `0`. Unknown `<key>`: stdout empty, stderr `unknown config key: <key>` (no `goa config:` prefix), exit `1`. |
| `goa config get` (no `<key>`) | Non-secret summary (`ConfigGetBareSummary()`) plus a final hint line pointing to `goa config get <key>` and `goa config schema` — **never** dumps API keys or whole config secrets. | Stderr empty, exit `0`. |
| `goa config set <key> <value...>` | `set <key> = <rawValue> (<targetFile>)` + `\n` (prints the key spelling and raw value string you passed, and the first target file path written). | Stderr empty, exit `0`. On error: stdout empty, stderr `goa config: <err>` (or `usage: goa config set <key> <value...>` + usage text when `<key>` or `<value>` missing), exit `1`. |
| `goa config schema` | One line per settable pattern: `<pattern> — <summary> (e.g. <exampleKey> = <exampleValue>)`. With `-json`: JSON array of `ConfigKeySpec` objects. Extra positional args are **ignored** (unlike slash `/config:schema <filter>`, CLI `schema` has no filter argument). Does **not** load the config cascade — works even when YAML files are broken. | Stderr empty, exit `0`. |
| Bare `goa config` or unknown subcommand | Empty | Bare `goa config` prints usage to stderr; unknown subcommand prints `goa config: unknown subcommand "<sub>"` + usage to stderr. Both exit `1`. |
| `goa config help` / `goa config --help` / `goa config -h` | Full usage text (also `goa help config` prints the same `goa config` usage unit) | Stderr empty, exit `0`. |

**Value tokens for `set`**: with one value token it is used **verbatim**
(including spaces inside quotes the shell stripped); with multiple value tokens
they are joined with a single space. For JSON objects (e.g.
`orchestrator.roles.coder`), wrap the JSON in shell single quotes so double quotes
survive: `goa config set orchestrator.roles.coder '{"model":"m","thinking_level":"high"}'`.
Slash-style syntax and value rules (quoting, YAML/JSON struct values, pointer
clearing, canonical aliases `thinking_level` and `execution.max_tool_repeat`) are
shared with `/config:set` because both call `commands.PreviewStrictConfigSet`.

**Persistence layers and atomicity**:

- `goa config set` persists to the **exact same target layers and files** as
  `/config:set` (unless `--config <path>` redirects all writes to `<path>`):
  `teams.active` → `<work>/.goa/config.local.yaml`; tool toggles
  `tools.enabled.*` (written at canonical `FlagPath` polarity, e.g.
  `ask_user_question` → `tools.enabled.clarify_disabled` inverted) and
  `tools.image_generation.*` and `execution.auto_heal_tool_calls` →
  `<work>/.goa/config.yaml`; most other keys → `<home>/.goa/config.yaml`, all
  subject to `adjustPlanLayer` (updating the highest layer `local > project >
  home` that already defines that leaf / complete map entry / sequence element
  `id`, and falling back to the default layer when absent from files). Full
  placement rules are in `goa://CONFIGURATION` (*Saving Config Changes* →
  *Persistence layer locations and target selection*).
- `get` and `set` strictly load the real cascade via `LoadWithReport` and refuse
  broken states: `LoadWithReport` error, `FallbackErr != nil`,
  `UsedDefaults == true`, or real dropped/unreadable layer files (a `Source`
  file that no longer exists is ignored). In-memory heals reported in `rep.Healed`
  are accepted (disk is not rewritten automatically).
- Invalid `set` values fail validation (`PreviewStrictConfigSet` + `Config.Validate`)
  **before** any file is written. Multi-file writes snapshot every target file
  and roll back in reverse order on failure. Existing layer files stay
  byte-identical on rejected `set` or refused `get`.
- A running **interactive TUI** picks up `goa config set` file changes through
  `ConfigWatcher` (watches `<home>/.goa/config.yaml`, `<project>/.goa/config.yaml`,
  `<project>/.goa/config.local.yaml`; `100ms` debounce; `2s` directory rescan for
  a newly created `.goa` directory; skips broken loads and keeps last-good config).
  Tool toggles apply live via `ApplyToolToggleLive`; new sub-agent/swarm/delegate/
  orchestrator runs pick up new bindings from the live snapshot. Non-watching
  sessions (headless runs, or when watcher is not running) pick up external file
  changes via `/config:reload` inside an active session or on next start. Team
  definition edits to an active team mark it drifted until `/team:sync` or
  `/team:activate <name>`.

## Configuration

Settings are merged in this order, each layer overriding the ones before it:

| Priority | Layer | Location |
|----------|-------|----------|
| 1 | Embedded defaults | compiled in |
| 2 | Home config | `~/.goa/config.yaml` |
| 3 | Project config | `.goa/config.yaml` |
| 4 | Local overrides | `.goa/config.local.yaml` (git-ignored) |
| 5 | Environment | `GOA_*` variables |
| 6 | Command line | `--model`, `--profile`, … |

```bash
goa                                          # defaults + cascade
goa --model gpt-4o --profile planner         # one-off overrides
goa --config ~/.goa/custom-config.yaml       # explicit config file
goa --home /tmp/goa-home                     # relocate the whole home tree
```

`--config` replaces the two project layers (`.goa/config.yaml` and
`.goa/config.local.yaml`) with the single named file — the embedded defaults,
the home config, `GOA_*` variables and the CLI flags still apply. `--home` (or
`GOA_HOME`) relocates the home directory that holds config, cache, logs and
usage state; the project layers stay relative to the working directory.

### Project configuration cleanup

Run `goa cleanup` from a project directory to compare only the home and project
configuration files. The console wizard identifies duplicate active settings,
same-ID provider/model entries, and other shared top-level sections. It explains
conflicting field names without printing credential values and asks `(y/n)`
before every removal. The default
answer is no. Project-only entries and intentional overrides are preserved
unless their removal is explicitly approved; home and local configuration are
never changed. EOF or cancellation before the final write leaves the project
file unchanged. The command exits directly and never starts the TUI.

## Environment variables

| Variable | Effect |
|----------|--------|
| `GOA_<SECTION>_<FIELD>` | Override any config value, `_`-separated path, e.g. `GOA_ACTIVE_MODEL`, `GOA_EXECUTION_MODE`, `GOA_TUI_THEME`, `GOA_PROVIDERS_0_ENDPOINT` |
| `GOA_HOME` | Home directory used for `~/.goa` paths (flag `--home` wins) |
| `GOA_SERVER_AUTH_TOKEN` | Bearer token for `goa server --server-auth=token` (preferred over the flag) |
| `GOA_SERVER_AUTH_PASSWORD` | Password for `goa server --server-auth=basic` (preferred over the flag) |
| `GOA_SERVER_UI` | Default UI for `goa server`: `chat` (default), `blocks` (HTML blocks console), or `cells` (overrides YAML `server.ui`; `--server-ui` and `--server-cells` win) |
| `GOA_CRASH_LOG` | Explicit crash-log path (defaults to `.goa/crash.log`) |

Config values support `${VAR}` and `${VAR:-default}` interpolation, so API keys
can stay out of the config file: `api_key: ${OPENAI_API_KEY}`.

## Files and directories

| Path | Content |
|------|---------|
| `~/.goa/config.yaml` | Home configuration |
| `~/.goa/usage.db` | Token usage history (`/usage`) |
| `~/.goa/cache/` | Cached models.dev catalogue and other fetched data |
| `.goa/config.yaml` | Project configuration |
| `.goa/config.local.yaml` | Local overrides (git-ignored) |
| `.goa/crash.log` | Panic and startup-failure diagnostics for this project |
| `.goa/memory/` | Long-term memory notes (`docs/GOALS.md`, dream consolidation) |
| `.goa/goals/` | Goal state |
| `.goa/orchestrator/<run-id>/` | Orchestrator run state, `events.jsonl` |
| `.goa/exports/` | Default destination of `/export` bundles |

## In-session commands

Inside the TUI, slash commands drive everything the agent does not: `/help` lists
every command, `/docs` lists the embedded documentation, `/config` edits
settings, `/mode` switches profile, `/mcp` manages MCP servers with the same
parser as `goa mcp`, `/export` bundles a diagnosis, and so on. See the
`COMMANDS` document for the complete command reference.

## How this manual is put together

`goa --help` prints four parts in this order:

1. this narrative — modes, configuration, environment, files, examples;
2. one section per command-line surface (`goa server`, `goa mcp`, `goa cleanup`),
   each the same text that surface's own `--help` prints;
3. the **documentation index** — every embedded document, each readable with
   `goa help <topic>` or the `goa://<TOPIC>` namespace;
4. the **option reference** — built from the live flag set, so a newly
   registered flag appears automatically.

Parts 3 and 4 are generated rather than written here; they are also addressable
on their own as `goa help docs` and `goa help options`.
