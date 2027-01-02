<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Tool System

Goa's tool system provides the agent with interfaces to the filesystem, shell, network, and more. Tools implement the [`agentic.Tool`](../internal/agentic/tool.go) interface and are registered in a `ToolRegistry` that wraps the SDK's registry with documentation support.

## Tool Interface

```go
// internal/agentic/tool.go
type Tool interface {
    Schema() ToolSchema
    Execute(input string) (string, error)
}

type ToolSchema struct {
    Name        string
    Description string
    Schema      map[string]interface{}  // JSON Schema
}
```

Goa extends this with the `Documentable` interface for self-documenting tools:

```go
// tools/documentable.go
type Documentable interface {
    ShortDoc() string
    LongDoc() string
    Examples() []ToolExample
}

type ToolExample struct {
    Description string
    Input       string
    Output      string
}
```

## Tool Registry

```go
// tools/registry.go
type ToolRegistry struct {
    tools    map[string]agentic.Tool
    docTools map[string]Documentable
}

func NewToolRegistry() *ToolRegistry
func (r *ToolRegistry) Register(tool agentic.Tool)
func (r *ToolRegistry) Get(name string) (agentic.Tool, bool)
func (r *ToolRegistry) All() []agentic.Tool
func (r *ToolRegistry) Schemas() []agentic.ToolSchema
func (r *ToolRegistry) AllDocumented() []DocumentedTool
```

## Withheld tools and the `tool` proxy

Some tools are **withheld**: they stay registered and executable, but their
call schemas are kept out of every request to save context. Withholding
activates when at least 2 tools declare it (`agentic.WithholdThreshold`);
otherwise every schema is declared.

The model reaches a withheld tool through the always-declared `tool` proxy,
which names the tool in its **arguments** rather than in the function name:

```
tool {"operation":"exec","name":"lsp","args":{"operation":"definition", ...}}
tool {"operation":"search"}                          // full catalog
tool {"operation":"search","query":"select:lsp,verify"}  // exact schemas
tool {"operation":"search","query":"language server"}    // keyword discovery
```

`search` is information only: nothing is "loaded" and nothing becomes
callable, because everything registered is already callable through `exec`.
`exec` re-enters the guarded pipeline, so guard policy, solo policy,
confirmation, jail and hooks apply to the inner call exactly as for a direct
call; its arguments are validated against the inner tool's own schema first.

The request's tool array is therefore **constant**: registering a tool at
runtime (`/tools:*`, `/config`, MCP connect / disconnect, plugin load/unload)
changes neither the declared schemas nor `prompt_cache_key`. Runtime toggles
are still announced to the model as one batched `[goa-tools]` user message
listing what was enabled/disabled, and the system prompt's
`<deferred_tools>` block lists every withheld tool with a one-line
description plus the proxy invocation form.

The proxy cannot exec itself, and nested chains (`exec` → `run_code` →
`exec` …) are capped by `tools.tool.max_chain_depth` (default 4).

## Default-enabled tools

Summary of what a fresh install enables, matching `config/configs/default.yaml`
and `ConfigurableTools()` (`tools/registry.go`):

- **`webfetch`** — `tools.enabled.webfetch: true`; deferred-eligible.
- **`lsp`** — `tools.enabled.lsp: true`; deferred-eligible.
- **`bg_exec`** — `tools.enabled.bg_exec: true`; deferred-eligible.
- **`mcp`** — `tools.enabled.mcp: true`; direct, non-deferred (schema declared
  directly in the request's tool array, never withheld).
- **`goal`** — `tools.enabled.goal: true`; direct, non-deferred. Always
  registered even when `goal: false` (that flag only blocks autonomous `create`
  when no goal exists).
- **`ask_user_question`** — enabled by the inverted switch
  `tools.enabled.clarify_disabled: false`; direct, non-deferred. Registered in
  interactive sessions (omitted in headless mode).
- **`generate_image`** — `tools.image_generation.enabled: true`;
  deferred-eligible; offered only when an image-capable provider is configured.

All other 15 `ConfigurableTools()` entries default **OFF**: `smartsearch` at
`tools.smartsearch.enabled: false`, and `tools.enabled.<name>: false` for
`delegate_to`, `memento`, `terminals`, `request_review`, `ssh_bash`,
`verify`, `python`, `run_code`, `agent`, `agent_swarm`, `goa`, `todo_list`,
`schedule`, and `session`.

The default deferred-eligible tools on a fresh install are `bg_exec`,
`webfetch`, `lsp`, and `run_skill` (plus `generate_image` when an
image-capable provider is configured). Because there are already at least 2
deferred-eligible tools, withholding is active by default: those
deferred-eligible tools are reached through the `tool` proxy, while
default-on direct tools (`mcp`, `goal`, and `ask_user_question` in
interactive sessions) appear directly in the model's tool list. Base tools
outside `ConfigurableTools()` (`read`, `write`, `edit`,
`bash`, `search`, `tool` proxy, `run_skill`, etc.) also ship in the base set.

## Tool Reference

### `read` — Read file contents

Reads files from the project directory (or worktree, if isolated).
A leading `@` expands to the current working directory, and a
`fuzzy_match` fallback finds the closest filename when the exact path does
not exist.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Path to file (required) |
| `start_line` | number | First line to read, 1-indexed (optional) |
| `end_line` | number | Last line to read, 1-indexed (optional) |
| `max_lines` | number | Max lines (optional, default 500) |
| `max_bytes` | number | Max bytes (optional, default 50000) |
| `show_numbers` | boolean | Show line numbers (optional, default true) |
| `include_image` | boolean | Attach PNG/JPEG/GIF/WebP image content for vision-capable models (optional, default false) |

**Text example:**
```json
{
  "path": "src/main.go",
  "start_line": 1,
  "max_lines": 50
}
```

**Image example:**
```json
{
  "path": "screenshot.png",
  "include_image": true
}
```

With `include_image: true`, Goa detects PNG, JPEG, GIF, and WebP content by
signature and attaches the image through the provider's image pipeline. The
active model must support image input. Text-only models receive an explicit
`(tool image omitted: model does not support images)` notice and never receive
image bytes. Invalid image content returns an `invalid_image` error. Without
this option, images retain the ordinary binary-file behavior.

### `write` — Write file contents

Creates or overwrites a file. A leading `@` expands to the current working
directory, and `fuzzy_match` can resolve a misspelled filename to an existing
file. In review mode, writes are queued for approval.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Path to file (required) |
| `content` | string | File content (required) |
| `create_dirs` | boolean | Create parent directories (default: true) |

**Example:**
```json
{
  "file_path": "src/hello.go",
  "content": "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"
}
```

### `edit` — Edit a file

Performs targeted search/replace edits on an existing file. Like `read` and
`write`, a leading `@` expands to the current working directory and
`fuzzy_match` resolves misspelled filenames. The search/replace content uses
3-tier fuzzy matching controlled by `tools.edit.allow_fuzz_on_edits`.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Path to file (required) |
| `old_string` | string | Text to search for (required) |
| `new_string` | string | Replacement text (required) |

**Fuzzy matching (enabled by default via `tools.edit.allow_fuzz_on_edits`):**
| Tier | Strategy | Example |
|------|----------|---------|
| 1 | Exact match (after CRLF normalization) | `old_string` matches byte-for-byte |
| 2 | Trailing whitespace normalized | `"func foo() {  "` matches `"func foo() {"` |
| 3 | Full fuzzy + auto-reindent | Indentation differences are auto-corrected |

When fuzzy matching is disabled (`tools.edit.allow_fuzz_on_edits: false`), only
exact match (tier 1) is attempted.

**Example:**
```json
{
  "path": "src/main.go",
  "old_string": "fmt.Println(\"hello\")",
  "new_string": "fmt.Println(\"world\")"
}
```

### `search` — Search files

Full-text regex search across the project with concurrent file scanning.
Results are ordered by file extension priority (source code first), then by
match count per file (most matches first).

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `pattern` | string | Regex pattern (required) |
| `path` | string | Root directory (default: project root) |
| `glob` | string | File glob filter (e.g. `"*.go"`, `"**/*.test.js"`) |
| `recursive` | boolean | Search subdirectories (default: true) |
| `case_sensitive` | boolean | Case-sensitive search (default: false) |
| `max_results` | number | Max results to show (default: 30) |
| `context_lines` | number | Context lines per match (default: 1) |
| `exclude` | array | Additional directory exclude patterns |

**Glob patterns:** Supports `**` (match any number of directories),
`*` (match filename component), and standard filepath.Match patterns.

**Fuzzy fallback:** When a pattern contains `|` and returns no results,
the tool automatically splits on `|` and searches each term separately.

**Priority ordering:** Built-in `search_priority.json` maps file extensions
to priority tiers. Source code (.go, .py, .rs) sorts first, then config
files (.json, .yaml), then data/doc files (.md, .csv, .html), then media.
Users can override via `~/.goa/search_priority.json`.

**Example:**
```json
{
  "pattern": "func.*Handler",
  "glob": "*.go",
  "max_results": 10
}
```

### `bash` — Execute shell commands

Runs shell commands with security controls (blocked/allowed command
filtering, env masking, output truncation, and an optional project-directory
jail). Commands always run in **bash** regardless of the account's login
shell (`tools.bash.shell: bash`, the default); set `tools.bash.shell: user`
to run the login shell instead — the tool description then names the
resolved shell so the model emits matching syntax.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `command` | string | Shell command (required) |
| `timeout` | number | Timeout in seconds (default: 60, max: 300) |
| `workdir` | string | Working directory (default: project root) |
| `env` | object | Extra environment variables (optional) |

**Security:**
- `blocked_commands` — Never execute these (configurable)
- `allowed_commands` — Whitelist (empty = allow all except blocked)
- `env_mask_patterns` — Mask sensitive values in output
- `jail` — In SOLO mode, reject commands that escape the project directory

**Output:** Long output is truncated to the tail and a truncation notice is
included. The full output is saved to a temp file when truncated.

### Output Compression

Tool output compression reduces verbose command output into a compact form
before returning it to the agent. This saves tokens and is especially
beneficial for local models with tighter context windows.

| Command | Compression | Example |
|---------|-------------|---------|
| `ls -la` | Strips permissions/owner/group/size — filenames only | `file.go` vs `-rw-r--r--  user group  1024 Jan 1 file.go` |
| `git status` | One line per changed file | `M  file.go` vs full porcelain |
| `git diff` | Condensed per-file diff with only changed lines | `--- file.go` + changed lines |
| `git log` | Deduplicated, author email stripped | `feat: add foo` vs full commit metadata |
| `grep` / `rg` | Grouped by file, long lines truncated at 200 chars | `file.go:  func foo()` |
| `cat` / `head` / `tail` | Line-numbered output | `    1  package main` |
| `go test` | PASS lines stripped, stack traces compressed, pass/fail summary | `2 passed, 0 failed` |

Compression is **disabled by default** for cloud providers. For **local
providers** (LM Studio, Ollama, and any provider with a localhost endpoint)
it is enabled by default since local models benefit most from token savings.

You can override the default in three ways:

**1. Per-model** (highest precedence) — add `compress_output` to a model definition:
```yaml
models:
  - id: my-local-model
    model: qwen/qwen3.5-9b
    provider: lmstudio
    compress_output: true     # enable for this model
```

**2. Global config** — set `tools.bash.compress_output`:
```yaml
tools:
  bash:
    compress_output: false    # disable globally
```

**3. Provider auto-detect** (default) — local providers (lm-studio, ollama,
endpoints with localhost/127.0.0.1) get compression enabled automatically;
remote providers get it disabled.

**Example:**
```json
{
  "command": "go build ./...",
  "timeout": 60
}
```

### `python` — Execute Python code in an embedded interpreter

Runs Python code using the embedded gpython interpreter. Each call gets a
fresh isolated interpreter context with stdout and stderr captured. Supports
Python 3.4 language subset and stdlib modules provided by gpython.

**Withheld:** like other opt-in-heavy tools, the `python` schema stays out
of the request and runs through the `tool` proxy (see "Withheld tools" above):
`{"operation":"exec","name":"python","args":{...}}`.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `code` | string | Python code to execute (required) |
| `timeout` | number | Timeout in seconds (default: 60, max: 300) |

**Security:**
- Runs in-process with an isolated gpython context per call
- No filesystem or network access unless the Python code explicitly uses
  available stdlib modules
- Disable via `/tools python:off` or `/config` → Tools

**Example:**
```json
{
  "code": "print(sum(range(10)))"
}
```

### `run_code` — Python program with multi-tool dispatch (code-mode)

Executes a Python program that can call other tools from inside the code
(`dispatch("tool_name", {"param": ...})`), sharing the same guarded
permission/jail path as direct calls. Best for looping over candidates,
fan-out/fan-in patterns, and parsing intermediate results without shipping
each step through the model. Like `python`, it runs in the embedded gpython
interpreter.

**Default and exposure:** OFF by default (`tools.enabled.run_code` is `false` in
`default.yaml` — i.e. `tools.enabled.run_code: false`). Enable it with
`goa config set tools.enabled.run_code true`, `/config:set tools.enabled.run_code true`,
or `/tools run_code:on`. When enabled, `run_code` is **direct non-deferred**:
`tools.RunCodeTool` does not implement `Deferred()`, so its schema is declared
directly in the request's tool array and is never withheld behind the `tool`
proxy. It is also callable via the `tool` proxy `exec` operation:
`{"operation":"exec","name":"run_code","args":{...}}`.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `code` | string | Python program; use `dispatch(tool, args)` for sub-calls (required) |
| `timeout` | number | Timeout in seconds (default: 60, max: 300) |

**Example:**
```json
{
  "code": "for i in range(3):\n    r = dispatch('search', {'pattern': f'v{i}', 'glob': '*.go'})\n    print(len(r))"
}
```

### `ssh_bash` — Execute commands on remote hosts over reused sessions

Runs commands on a remote host over ONE authenticated SSH session per host,
kept for the lifetime of the goa process. The first call connects (and runs the
host's `init` login recipe if it needs one); later calls run on the same shell
— a login gate is paid once, not once per command. Sessions are in-memory only
and are closed on shutdown.

**A configured host is mandatory.** `host_id` must match an entry under
`tools.ssh.hosts`. The inline `init` parameter supplies or overrides only that
entry's login recipe for a new connection; it **cannot create a host** and
cannot supply its address, user, port, or authentication. For machine-wide
access, add the host to `~/.goa/config.yaml` using the worked example in
CONFIGURATION (`SSH host field reference`), preserving existing host entries.
After adding or changing SSH hosts, **restart Goa**; SSH host configuration is
loaded at process startup rather than hot-reloaded. Then call
`{"action":"sessions"}` and confirm that the host ID is listed before trying
to connect. A project or local `tools.ssh.hosts` list replaces the global list
rather than appending to it.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `action` | string | `run` (default), `connect`, `sessions`, `close` |
| `host_id` | string | Host ID from config (required except for `sessions`) |
| `command` | string | Command to run (required for `run`) |
| `workdir` | string | Working directory for THIS command only (subshell-confined) |
| `timeout` | number | Command timeout in seconds (default 60); a timeout drops the session |
| `init` | array | `{expect, send, timeout, optional}` login steps used when the call has to connect |

**Example:**
```json
{
  "action": "run",
  "host_id": "server1",
  "command": "systemctl status app",
  "timeout": 30
}
```

**Interactive hosts (a skill's job):** when a host gates its shell behind
prompts or a wait, describe the sequence once as an `init` recipe — or in
`tools.ssh.hosts[].init` — and the session pays it a single time:

```json
{
  "action": "connect",
  "host_id": "gateway",
  "init": [
    {"expect": "Press ENTER", "send": "\\n"},
    {"expect": "Continuing in \\d+ sec", "optional": true},
    {"expect": "Continuing in 1 sec", "timeout": 100}
  ]
}
```

**Secrets:** a password is never a tool parameter or a literal `send` value.
Configure `password_env` (variable name) or `password_command` (for example, a
keychain lookup); its value is redacted from all tool output, including the
echoed command header. In an init step, `${password}` is substituted in memory.
A `password_env` variable must be present in Goa's environment when the session
connects. For a host with a documented public password, a self-contained
`password_command` such as the segfault.net example in CONFIGURATION is also
supported.

**Init step reference** (each step is `{expect, send, timeout, optional}`):

| Field | Type | Description |
|-------|------|-------------|
| `expect` | string | Regular expression (RE2) matched against the raw session output; the step blocks until it matches |
| `send` | string | Bytes written once `expect` matches. `${password}`, `${user}`, `${host}`, `${port}` are substituted; `\n`, `\r`, `\t`, `\\` are decoded. In JSON, a literal newline keypress is `"\\n"`. An empty/absent `send` is legal — the step just drains output |
| `timeout` | number | Seconds to wait for `expect` (default: host's `init_timeout_seconds`, else 30) |
| `optional` | boolean | Continue when `expect` never appears instead of failing the connect — use for banner lines that may or may not print |

A press-key → wait → press-key gate (e.g. segfault.net, whose recipe is the
feature's integration-test target) is expressed as:

```json
"init": [
  {"expect": "Press ENTER to continue\\.\\.\\.", "send": "\\n"},
  {"expect": "Press ENTER to continue\\.\\.\\.", "send": "\\n", "optional": true},
  {"expect": "Continuing in \\d+ sec", "optional": true},
  {"expect": "Continuing in 1 sec", "timeout": 100}
]
```

The first step answers the gate's keypress prompt; the repeat is `optional`
because some runs ask twice; the third step confirms the countdown started; the
last step blocks through the ~60 s wait until the countdown reaches 1 and the
shell appears. Give the final step a timeout comfortably longer than the wait —
the init `timeout` is independent of the command `timeout`. A shell-prompt
regex like `"\\$ $"` works as the final `expect` too.

**Recipe debugging workflow:** call `{"action": "connect", "host_id": ..., "init": [...]}`
to pay the login cost on its own and see a connect failure isolated from any
command. A failed exchange (timeout, closed channel) drops the session; the
next call reconnects and re-runs the recipe. Use `{"action": "sessions"}` to
list configured host IDs and live sessions.

**Error taxonomy:** `host_not_found` (the `host_id` has no configured entry —
run `sessions`, add/fix `tools.ssh.hosts`, and restart Goa; adding inline `init`
does not fix it),
`timeout` (command exceeded its budget; session dropped, next call
reconnects), `cancelled` (turn was stopped), `invalid_input` /
`missing_parameter` (fix the JSON), `ssh_error` (connect/auth/recipe failure —
rerun with `action=connect` to isolate). `not_configured` means the tool has no
SSH session manager (host wiring); an empty host list instead produces
`host_not_found` when a `host_id` is used.

### `bg_exec` — Background process execution

Manages long-running background processes with pipe I/O (stdin/stdout/stderr).
Output is buffered in a 10,000-line ring buffer per stream and teed to disk.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `action` | string | `start` \| `status` \| `read` \| `write` \| `stop` \| `list` (required) |
| `command` | string | Shell command to run (required for `start`) |
| `id` | string | Process id, e.g. `proc-1` (required for `status`/`read`/`write`/`stop`) |
| `workdir` | string | Working directory (optional) |
| `env` | object | Extra environment variables (optional) |
| `input` | string | Stdin text for `write` (optional) |
| `tail_lines` | integer | Lines per stream for `read` (default 20) |
| `notify` | boolean | `start` only: ask to be told when the process exits on its own (optional) |

**Completion notifications.** `start` with `notify: true` registers a
completion request. When the process exits on its own, the agent receives a
`[bg_exec] Background process proc-N exited …` system message — at its next
step if it is still working, or as a new turn if it is idle — carrying the
exit code, duration and how to `read` the output (never the output itself,
which is untrusted). This replaces status polling and `sleep` loops: start
the build, keep working, act on the notification. No notification is sent
when the process is stopped (`stop`, goa shutdown) or when it outlives a goa
restart.

**Panel.** While at least one background process runs, the chat shows a
`Background (N)` box under the transcript. `N` counts *running* processes only,
so the box disappears the moment the last one exits. It shows three rows at a
time and names the keys that drive it in the box itself:

| Key | Action |
|-----|--------|
| `Shift+↓` / `Shift+↑` | Select the next / previous running task; the row window follows the selection and the selected row uses a distinct background |
| `Shift+←` | Collapse the box to its title and border (count only), or expand it again; shared with tool output and the goal bubble |

Navigation needs no focus: the editor keeps receiving everything you type, and
the keys are only claimed while a task is actually running.

**Example:**
```json
{
  "action": "start",
  "command": "go test ./...",
  "notify": true
}
```

### `memento` — Read/write thinking artifacts

Persists agent thoughts as markdown files in `.goa/memory/`. The agent can
also read the full content of memory files via `read` when memory summaries
are injected into the system prompt.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `action` | string | `read` | `write` | `append` | `list` | `delete` (required) |
| `name` | string | Memory name (required for read/write/append/delete) |
| `content` | string | Content (required for write/append) |

**Example:**
```json
{
  "action": "write",
  "name": "architecture-notes",
  "content": "## Database Schema\n\nThe users table needs a unique constraint on email."
}
```

### `goa` — Execute Goa slash commands from the model

Runs a tightly scoped allowlist of non-interactive Goa slash commands from
the model. It does **not** run arbitrary slash commands as if the user typed
them, refuses interactive selectors/prompts and session-lifecycle commands,
and never returns fake success.

- **Default**: OFF (`tools.enabled.goa: false`). Enable with
  `goa config set tools.enabled.goa true` (in `bash`, works even while `goa` is
  OFF), `/config:set tools.enabled.goa true` typed by the user, or YAML
  `tools.enabled.goa: true`. Applied live (no restart needed).
- **Exposure**: direct non-deferred tool when enabled (does not implement
  `Deferred()` — never placed behind the `tool` search proxy). `IsRetryable`
  is `false` (command errors are deterministic).
- **Config self-service**: see `goa://CONFIGURATION` section
  `Model self-service configuration` for complete recipes.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `command_string` | string | Non-interactive slash command string, e.g. `/config:get active_model` or `/config:set tools.agent.model fast-model` (required) |

**Allowed commands (built-ins):**
- `/config` — only subcommands `/config:get <key>`, `/config:set <key> <value>`,
  `/config:schema`, `/config:reload`. Bare `/config` is refused with
  `bare /config opens an interactive menu; use /config:get <key>, /config:set <key> <value>, or /config:schema`.
  Bare `/config:get` returns a usage line plus key-pattern list; `/config:get schema`
  and `/config:schema` return the settable key-pattern schema list.
- `/help` — bare `/help` prints the full command/tool index text; `/help <name>`
  prints short + long help for one command (or pointers for tools/docs).
  Writes text only — never opens a selector.
- `/docs` — bare `/docs` lists embedded docs with descriptions; `/docs <NAME>`
  prints the embedded document text. (Models can also read `goa://CONFIGURATION`
  and other `goa://` URLs directly with `read` or `webfetch` — offline, no `goa`
  tool required.)
- `/mode <mode>` — non-empty `<mode>` required; bare `/mode` is refused
  (`bare /mode opens a selector and is not supported by the goa tool; ...`).
- `/model <model-id>` — non-empty `<model-id>` required; bare `/model` is refused
  (`bare /model opens a selector and is not supported by the goa tool; ...`).
- `/thinking [level]` — optional level argument.
- `/team` — **only** `/team:status`, `/team:off`, `/team:deactivate`, and
  `/team:activate <name>` (non-empty name required). Bare `/team`, `/team:run`,
  `/team:list`, `/team:add`, `/team:remove`, `/team:sync`, etc. are refused with
  `team subcommand /team:<sub> is not supported by the goa tool; use /team:status, /team:activate <name>, or /team:off (or /team:deactivate)`
  (or the bare-`/team` / bare-`/team:activate` form of that message).
- Custom (non-builtin) slash commands — commands registered from packages
  outside `github.com/pijalu/goa/core/commands` (and its subpackages) are
  admitted, still subject to the interactive-callback guard below.
- Unknown (unregistered) command names — pass admission and return the
  router's `Unknown command: /<name>. Type /help for available commands.`
  message as normal tool output (no tool error).

**Refusals (returned as tool errors):**
- Session lifecycle denylist `/quit`, `/exit`, `/new`, `/clear`, `/restart`,
  `/kill`, `/shutdown`: `command /<name> is not allowed from the goa tool (session lifecycle)`.
- Non-allowlisted built-in commands: `command /<name> is not supported by the goa tool; allowed non-interactive commands include ...`.
- Interactive callback guard: nine `Context` callbacks are replaced with
  non-blocking guards (`SelectOptionFunc`, `SelectOptionKeyedFunc`,
  `SelectOptionAsyncFunc`, `SelectOptionStickyFunc`, `ConfirmMultiFunc`,
  `UpdateSelectorItemsFunc`, `ShowInputFunc`, `ClarifyFunc`,
  `RequestMainInput`). If any is invoked, the call fails with
  `command /<name> requires interactive selection/input and cannot be run by the goa tool; use non-interactive syntax such as /config:get <key> or /config:set <key> <value>`.
- Empty command string: `no command provided; non-interactive examples: ...`.

**`/config` round-trip semantics inside `goa`:**
- `/config:set <key> <value>`: parsing consumes exactly **one** separator
  character (space, tab, or `:`) after `<key>` and keeps the rest of `<value>`
  verbatim. Write `/config:set <key> <value>` with **one space** between key and
  value — never `=` and never shell single quotes around the value.
  - Good: `/config:set tools.agent.model fast-model`,
    `/config:set orchestrator.roles.coder {"provider":"local","model":"main-model","thinking_level":"medium"}`,
    `/config:set teams.definitions.qa-team.description Pair review team`.
  - Bad: `/config:set tools.agent.model=fast-model` (parsed as key
    `tools.agent.model=fast-model` with empty value → `unknown config key:
    tools.agent.model=fast-model`).
  - Values run through strict validation (`SetConfigKeyFunc` →
    `ApplyConfigSetStrict`): invalid keys, bad enums, or bad JSON return the
    validation error and persist nothing.
  - On success returns `set <key> = <shown>` where `<shown>` is read back live
    from `GetConfigKeyFunc(key)` (`FormatConfigValue`: bare strings, compact
    JSON for structs/maps/slices, sorted map keys).
- `/config:get <key>`: returns bare `FormatConfigValue` (`fast-model`, `true`,
  `{"model":...}`) with no quotes around strings, no `<key> = ` prefix, and no
  `(layer: ...)` suffix (unlike the interactive TUI slash `/config:get`, which
  prints `<key> = <value> (layer: ..., file: ...)`).
- `/config:schema`: returns the formatted settable key-pattern list.
- `/config:reload`: strictly reloads all cascade layers (refuses fallback to
  defaults or dropped layers) and applies live without overwriting the current
  session model selection; returns `config reloaded successfully` on success.
- `/config:add`, `/config:remove`, `/config:temp` are not handled by the
  dedicated config callback and are not recommended here — use `/config:set`
  (or `goa config set` via `bash`) instead.

**Examples (valid `command_string` arguments):**
```json
{"command_string": "/config:get active_model"}
```
```json
{"command_string": "/config:set tools.agent.model fast-model"}
```
```json
{"command_string": "/config:schema"}
```
```json
{"command_string": "/team:status"}
```

### `ask_user_question` — Ask clarifying questions

Lets the LLM ask the user one or more clarifying questions when requirements
are ambiguous. Each question is shown as a card in the conversation
(title / summary / question / numbered options) and answered through the
**main input line**; the card never captures input. Registered by default;
disable with `tools.enabled.clarify_disabled: true`. **Not registered in
headless mode** (`goa -p`, `--goal`, `--orchestrate`) — there is no user at
the input line to answer.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `questions` | array | One or more questions; each asked separately (required) |
| &nbsp;&nbsp;`question` | string | The question (required) |
| &nbsp;&nbsp;`title` | string | Short label for the card / input title |
| &nbsp;&nbsp;`summary` | string | Optional context |
| &nbsp;&nbsp;`options` | string[] | Up to 6 choices (type number or text) |
| &nbsp;&nbsp;`required` | bool | If true, cancellation is an error |
| &nbsp;&nbsp;`allow_free_text` | bool | If false with options, restrict to listed options |

**Example:**
```json
{
  "questions": [
    {
      "title": "Target branch",
      "summary": "Two release branches are active",
      "question": "Which branch should I target?",
      "options": ["main", "release-2.x"]
    }
  ]
}
```

### `verify` — Run project test suite

Runs the project's test suite and returns a structured report with pass/fail
status and failure summaries. Supports Go (`go test`), Node (`npm test`),
and Python (`pytest`) projects. Framework auto-detection from project root.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `command` | string | Optional explicit test command |
| `args` | array | Optional extra arguments to pass to the test command |
| `timeout_seconds` | number | Maximum time in seconds (default: 60) |

**Example:**
```json
{
  "command": "go test ./...",
  "timeout_seconds": 120
}
```

### `todo_list` — Session todo list

Tracks work items as a checklist — a single tool with action parameters
(keeps the tool array small). Todos are lightweight items, **not goals**: no
lifecycle, turns, budget, or completion criterion. Use them to break the
current task into visible steps; use goals for autonomous multi-turn work.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `action` | string | `add` \| `update` \| `complete` \| `remove` \| `list` \| `clear` (required) |
| `id` | string | Todo ID for update/complete/remove |
| `description` | string | Todo text for add |
| `status` | string | `pending` \| `in_progress` \| `done` (for update) |

**Goal linkage (bugs.md):**
- **No goal active** — items live in the session list (conversation scratchpad).
- **Goal active** — the list is **linked to the goal**: blank at goal start,
  items added belong to the goal (the framework surfaces them each turn and
  the stall watchdog counts their transitions as progress), and they are
  contained by it — when the goal ends, its todos end with it and the session
  list resurfaces unchanged. `remove`/`clear` are refused while goal-linked.
  A goal completed with open todos reminds the model of them so unfinished
  work is not silently dropped.

Enabled via `tools.enabled.todo_list` (default off — goal todos cover
tracking while a goal is active); toggle at runtime with
`/tools:todo_list:on|off`.

### `terminals` — Sandboxed shell execution

Executes shell commands in a hardened sandbox environment with process group
isolation, credential stripping, and a command-position blocklist. Unlike
the `bash` tool, `terminals` runs in a per-session sandbox directory with
repointed HOME/TMPDIR and stricter security defaults. Sessions persist
across calls (stateful shell), so `cd`, exports and background jobs survive
between invocations.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `command` | string | Shell command to execute (required) |
| `timeout` | number | Timeout in seconds (optional) |

**Security:**
- Runs in a per-session sandbox directory with repointed HOME/TMPDIR
- Command-position blocklist (rm, sudo, curl, ssh, etc.)
- Credential stripping from child environment
- Process group isolation and timeout enforcement

### `read_media_file` — Read media files for multimodal models

Reads image and video files and returns base64-encoded content for vision-
and multimodal-capable models. Only available when the active model supports
image inputs (`input_types: [text, image]` in model config).

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `path` | string | Path to the media file (required) |

### `generate_image` — Create or edit images through an image-capable provider

Generates an image (or edits one from reference images) and writes it to disk.
The file path comes back in `ToolResult.Images`, so a follow-up `read_media_file`
or `write` can use it without guessing a name.

**On by default.** The tool is offered when the *provider set* can serve an
image, not when the chat model can: the chat model only writes the prompt. A
workspace with an OpenAI, OpenRouter, Google or Codex/ChatGPT provider has the
tool; a workspace with none does not, and the reason names the missing
capability. Turn it off with `tools.image_generation.enabled: false`; see
`docs/CONFIGURATION.md` for the block and
[the kill switch](CONFIGURATION.md#image-generation).

It is a **withheld** tool: its schema is not in the request's tool array. Run
it through the `tool` proxy (`{"operation":"exec","name":"generate_image","args":{...}}`),
or ask for its schema first with
`{"operation":"search","query":"select:generate_image"}`.

**Where you see it, and where you change it.** Three inventories list it and
they agree, because all three read the same live registry:

| Surface | Shows |
|---|---|
| `/tools` | the tool inventory for the running session |
| `/config` → `Tools` | the optional-tool list, with its switch |
| `/config` → `Image generation` | its own page: the switch plus every knob below |

With the gate closed the tool is **absent from `/tools`** — the model cannot
call it, so advertising it would be a lie — and every surface that still shows
the switch says *on · blocked: <reason>* instead of *on*. Toggling it there
registers or unregisters it in the running session (no restart) and writes the
setting to the project config file; see
[`docs/CONFIGURATION.md`](CONFIGURATION.md#changing-it-in-the-ui).

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `prompt` | string | What to draw. Required, except for a reference edit where it describes the change |
| `images` | string[] | Reference/edit inputs: project paths, `~` paths, URLs or data URIs (bounded by `max_input_images` / `max_input_bytes`) |
| `path` | string | Output path (extension decided by the bytes returned). Omit for `<output_dir>/image_<id>.png` |
| `model` | string | `provider/model` from the allowed set, or a bare model id when it is unique. Omit for the default |
| `aspect` | string | `1:1`, `3:2`, `2:3`, `16:9`, `9:16`, … (routes that publish it) |
| `resolution` | string | `1K`, `2K`, `4K` (routes that publish it) |
| `size` | string | Exact `WIDTHxHEIGHT`; mutually exclusive with `aspect`/`resolution` |
| `output_format` | string | `png`, `jpeg`, `webp` — the host may still answer in another format, and the extension follows the bytes |
| `background` | string | `auto`, `opaque`, `transparent` (routes that publish it) |
| `n` | integer | Images per call, bounded by `max_outputs`; one call, n files, **every image billed** |

**Which model answers** (`docs/CONFIGURATION.md` has the full order):

1. `model` from the agent — must be in the allowed set, which is what the agent
   sees as the field's enum. An outside value is refused with
   `model_not_allowed` and the allowed list, never silently substituted: the
   user allowed a set, and a substitution spends against a provider they did
   not pick.
2. `tools.image_generation.models` when set — a non-empty list replaces
   discovery wholesale, and entry 0 is the default.
3. Otherwise the provider's image route (auto-detected from the provider id or
   endpoint host), minus `disabled_models`, which always wins.

A model that refuses the call before any billable work (spent key, refused
credential, throttle) hands the request to the next model in the set, and the
result names the substitution. Request problems and host failures that may
already have been billed never fall back.

A Codex/ChatGPT account is the special case worth knowing: it names no image
model because the account's own chat model draws the picture, so every model
configured under that provider is selectable, and generation needs no separate
subscription or key.

**Where files land:** `tools.image_generation.output_dir` (default
`generated-images`, relative to the project) or `save_root: session` for
`~/.goa/images/<session>/`. A `path` arg is resolved against the project, and
the tool refuses `..`, protected paths (`.goa`, `.git`) and — with the jail on
— anything outside the project.

**Permission model:** ask mode confirms the call like a write, because it
writes a file the caller usually did not name and every call spends money;
"authorize always" is keyed on the output path, so the same image does not ask
twice and a different one still does. Solo mode polices `path`.

**Failure taxonomy** (`internal.ToolError.Type`): `invalid_input` (bad
parameters, unwritable path), `unavailable` (the gate is closed and the message
says which condition), `model_not_allowed`, `protected_path`,
`outside_project`, `file_exists` (collision with `overwrite: ask`),
`unsupported_option` (the route does not publish that knob, and the message
lists what it does), `insufficient_quota`, `moderation`, `invalid_request`,
`auth`, `server`. The tool never retries: a retry can bill twice.

**Example — create:**
```json
{"prompt": "a red fox in snow, flat vector style", "aspect": "16:9", "path": "assets/fox.png"}
```

**Example — edit:**
```json
{"prompt": "same scene at dusk", "images": ["assets/fox.png"], "output_format": "webp"}
```

### `smartsearch` — BM25 relevance-ranked code search

Performs relevance-ranked code search using BM25Okapi ranking. Unlike the
regex-based `search` tool, `smartsearch` accepts natural language queries
and returns files ranked by topical relevance. It builds and maintains a
persistent BM25 index under `.goa/smartsearch/` that refreshes incrementally
as files change (via edit/write tools).

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `query` | string | Natural language query (required) |
| `glob` | string | File glob filter (e.g. `"*.go"`) |
| `path` | string | Root directory to search (default: project root) |
| `max_results` | number | Maximum results to return (default: 20) |
| `min_score` | float | Minimum relevance score threshold (0.0–1.0) |

**Configuration:**
```yaml
tools:
  smartsearch:
    enabled: true             # Enable smartsearch (default: false)
    max_results: 20           # Max results per query
    min_score: 0.0            # Minimum relevance score threshold
    exclude_dirs: []          # Additional exclusion dirs
    k1: 1.5                   # BM25 k1 parameter (term frequency saturation)
    b: 0.75                   # BM25 b parameter (length normalisation)
```

**Best for:**
- Finding code by what it does, not by an exact pattern
- Broad concept queries ("database migration", "error handling")
- Exploring unfamiliar codebases

For exact pattern matching (regex, function names), use `search` instead.

### `lsp` — Language-server code navigation

Queries the language server for precise, compiler-grade code navigation:
**definition**, **references**, **hover**, and **document symbols**. Replaces
grep-and-guess with exact locations. Works for **every language with a
configured server** — the manager selects the right server per file by
extension (Go/gopls, Python/pyright, TypeScript/typescript-language-server,
Rust, Java, C/C++, Ruby, Zig, Lua, Bash, Terraform, Dockerfile, and more from
the embedded 34-server registry).

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `op` | string | `definition` \| `references` \| `hover` \| `symbols` (required) |
| `path` | string | Source file path, any supported language (required) |
| `line` | integer | 0-indexed line of the symbol (not needed for `symbols`) |
| `character` | integer | 0-indexed column of the symbol (not needed for `symbols`) |

**Diagnostics on edit/write:** every `edit`/`write` also notifies the file's
language server (any supported type, not just Go) and appends a
`Diagnostics (<server>):` block to the tool result when the server reports
problems — the label names the actual analyzer (gopls, pyright,
typescript-language-server, …).

**Non-blocking guarantee:** language servers spawn **asynchronously** and
file touches never wait on a server start (a cold `npx` download can take a
minute — reads/edits used to block for the full duration). While a server is
starting, touches are skipped and the next touch re-opens the document once
it is up; the first edit on a cold server may therefore miss diagnostics —
they appear from the next one onward. Explicit `lsp` navigation queries wait
for the server (bounded by the turn context / 3-minute handshake cap).

**Configuration:**
```yaml
tools:
  enabled:
    lsp: true        # master switch for the WHOLE LSP integration (default on;
                     # opt-out). Covers the navigation tool + edit/write/read
                     # linking + server spawns. Off means off — no background
                     # servers. Toggle live at runtime: /tools:lsp:on | :off
lsp:                 # optional schema-level tuning (OpenCode parity)
  disable_download: false   # only use servers already installed
  servers:
    pyright: { disabled: true }          # disable a builtin server
    myls:   { command: ["myls","--stdio"], extensions: [".my"],
              markers: ["my.toml"], language_id: "mylang" }
# `lsp: false` disables LSP globally (blocks even /tools:lsp:on).
```

Servers resolve in order: PATH binary → `npx --yes` fallback (Node servers,
downloaded on first run) → optional installer into `~/.goa/bin`
(`lsp.disable_download` skips both downloads).

### `webfetch` — Fetch web pages as Markdown

Fetches any URL and converts the HTML page to structured Markdown. Acts like
a remote `read` tool with session-scoped caching, line-range requests, and
optional AI summarization via sub-agent.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `url` | string | Absolute URL to fetch (required) |
| `action` | string | `fetch` (default) or `summarize` |
| `start_line` | number | First line to return, 1-indexed |
| `end_line` | number | Last line to return, 1-indexed |
| `max_lines` | number | Maximum lines to return |
| `prompt` | string | Steering prompt for summarize action |

**Actions:**
- `fetch` (default): download URL, convert HTML to Markdown, cache, return lines
- `summarize`: ask configured sub-agent to summarize cached Markdown

**Example:**
```json
{"url": "https://example.com", "start_line": 1, "end_line": 50}
```

See `docs/tools/webfetch.md` for full configuration reference.

### `mcp` — Drive MCP servers (agent-mcp)

Drives MCP servers through the agent-mcp library compiled into goa and its
shared daemon — discovery, tool calls, resources, and prompts stay warm across
goa runs and are shared with other agent-mcp clients. Goa auto-starts the
daemon itself; no `agent-mcp` executable installation is required. **Enabled
by default** (opt out with `tools.enabled.mcp: false`) as a direct non-deferred
tool (no `Deferred()`): the full schema ships directly in the request's tool
array, so calls go straight to `mcp` without needing the `tool` proxy (it also
works through the `tool` proxy `{"operation":"exec","name":"mcp","args":{...}}`).

**Actions:** `list_servers`, `list_tools`, `call_tool`, `list_resources`,
`read_resource`, `list_prompts`, `get_prompt`, `config_add`, `shutdown`.

**Autonomous connect-and-use workflow (no user, no restart):**
1. **Connect** — `config_add` upserts a stdio (`command`/`argv`) or remote
   (`url`, optional `transport`/`headers`) server into the agent-mcp config
   by name, e.g. `{"action":"config_add","name":"docs","command":"npx",
   "argv":["-y","@modelcontextprotocol/server-docs"]}`. The result names the
   next step.
2. **Discover** — `list_servers` answers from the config; `list_tools` with
   `server` lists what the server offers **compactly by default** (`name`,
   `title`, one-line `description` — no `inputSchema` bodies; default `limit`
   20 when omitted, `0` = all, `search` filters by name/description/title).
   Fetch full schemas only for what you need: `{"action":"list_tools","server":"S","tool":"<exact name>"}`
   (returns that tool's `inputSchema`) or `compact: false` with a small
   `limit`/`search`. Results report `total`, `count` and, when more remain,
   `next_cursor` + `next_offset` — page by passing `cursor: <next_cursor>` or
   `offset: <next_offset>` so items beyond local `limit` are never dropped
   and pages never exceed the tool-result size cap (`raw: true` returns the
   raw MCP payload).
3. **Use** — `call_tool` (`server`, `tool`, `args`) invokes a tool: `args`
   accepts any JSON value passed straight to the tool — an object
   (`{"query":"..."}`) in normal cases, or a JSON array/string/number/bool
   (`[1,2]`, `"text"`) when the server expects non-object top-level arguments
   (`get_prompt` `args` remains a string-to-string map); `read_resource`
   (`server`, `uri`) reads a resource; `get_prompt`
   (`server`, `prompt`, `args`) renders a prompt template.

The first daemon-backed call auto-starts the daemon; it picks up new config
entries on its next client call. `/docs mcp` has the full action reference.

**Errors:** `invalid_params`, `mcp_error` (unreachable server, tool-reported
failures), `internal_error`. Unknown server/tool names are parameter
mistakes — run `list_servers` / `list_tools` first.

### `tool` — Discover or run any registered tool

The single entry point for every tool whose schema is not declared in the
request. It keeps the provider's function-name vocabulary fixed: the tool you
want is named in the `name` argument, not in the function name, so
registering a tool at runtime never changes the wire tool array and never
invalidates the prompt cache.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `operation` | string | `search` (discovery) or `exec` (run one tool) (required) |
| `query` | string | search only: empty returns the catalog, `select:Name1,Name2` returns exact schemas, anything else matches names/descriptions |
| `name` | string | exec only: exact registered tool name |
| `args` | object \| string | exec only: the inner tool's arguments (a JSON string is accepted too) |

`search` carries no state — nothing is loaded, nothing becomes callable.
`exec` validates `args` against the inner tool's own schema (a violation
returns a validation error naming the failing field and executes nothing) and
re-enters the full guarded pipeline, so permissions, confirmation, jail and
hooks behave exactly as for a direct call. Withheld tools are ordinary
registered tools: there is no load step and no redirect.

### `run_skill` — Execute a skill

Runs a loaded skill with a task. Available skills are listed in the system
prompt with their category — read knowledge skills via `/skills <name>`
(or the `read` tool) and act on them; action skills are executed through
this tool.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `skill_name` | string | Name of the skill to execute (required) |
| `task` | string | Task description for the skill to accomplish (can be null for knowledge skills) |

### `goal` — Autonomous goal lifecycle

Single-action-parameter tool that manages autonomous goals: one ACTIVE goal
pursued across turns plus an ordered queue. The framework surfaces the
active goal every turn and auto-starts the next queued goal on completion;
the stall watchdog challenges turns without measurable progress.

**Actions:** `create`, `update` (`active`/`complete`/`paused`/`blocked`),
`get`, `list`, `cancel`, `reorder`, `postpone`, `promote`, `set_budget`,
`add_todo`, `update_todo`.

**Key parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `action` | string | The goal operation (required) |
| `objective` | string | create: what to achieve |
| `completionCriterion` | string | create: verifiable end state — completion is enforced against it |
| `verifyCommand` | string | create: shell check run after completion; exit 0 = pass |
| `todos` / `add_todo` | — | Ordered sub-tasks linked to the goal (`todoTitle`, `todoId`, `todoStatus`) |
| `goalId` | string | Target goal: id, name, `current` (active), `all` |

**Default and exposure:** ON by default (`tools.enabled.goal` is `true`) and
**direct non-deferred** (no `Deferred()` method — its schema ships directly in
the tool array, never behind the `tool` proxy). The goal tool is always
registered even when `tools.enabled.goal` is `false`: the flag gates ONLY
autonomous `create` when no goal exists (`--goal` also permits create); every
other action and `create` while a goal exists work regardless of the flag.
See `goa://GOALS` for the full lifecycle.

### `delegate_to` — Delegate a task to a sub-agent

Hands a task to a specific sub-agent role (built-ins `coder`, `companion`,
`planner`, plus configured `tools.delegate_to.roles` targets and active team
member names). Each run gets a per-role delegation id `dlg-<target>-<NN>` for
attribution and mid-turn steering.

- **Default**: OFF (`tools.enabled.delegate_to: false`). Enable via
  `goa config set tools.enabled.delegate_to true`, `/config:set tools.enabled.delegate_to true`,
  or YAML. Config cross-link: `goa://CONFIGURATION` → `Model self-service configuration`
  → `Recipe 2: Delegate (delegate_to)`.
- **Effective availability** reconciles three inputs (`agentDrivenToolWantEnabled`):
  `want = cfgOn || (sessionOn && !explicitOff)` where `cfgOn` is
  `tools.enabled.delegate_to`, `sessionOn` is session agent-driven mode
  (e.g. `/companion:on` or an active team with `review: agent`), and
  `explicitOff` is set by an explicit user toggle (`/tools` or tool toggle
  command): an explicit OFF sets `explicitOff = true` (explicit ON sets
  `explicitOff = false`); a fresh session agent-driven activation
  (`onAgentDrivenChanged(true)`) clears all `explicitOff` flags.

| `cfgOn` (`tools.enabled.delegate_to`) | `sessionOn` (agent-driven) | `explicitOff` | `delegate_to` available |
|---|---|---|---|
| `false` | `false` | `false` | `false` |
| `false` | `false` | `true` | `false` |
| `false` | `true` | `false` | `true` |
| `false` | `true` | `true` | `false` |
| `true` | `false` | `false` | `true` |
| `true` | `false` | `true` | `true` |
| `true` | `true` | `false` | `true` |
| `true` | `true` | `true` | `true` |

- **Exposure**: direct non-deferred tool when registered (no `Deferred()`).
- **Team `delegation: off` policy**: denies **every** `delegate_to` call to
  **any** target with exact error
  `delegation is disabled by active team '<name>' (delegation: off)`. It is a
  hard `Execute` gate checked after target allow-list validation and before
  `LockRoleRun`, binding application, or pool agent creation; it also omits
  `delegate_to` from the agent-driven tool availability prompt instructions.
  It does **not** block `request_review`, `agent`, `agent_swarm`, or pool
  member registration. Delegation is restored when `delegation` returns to
  `agent`/`""` or the team is deactivated.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `task` | string | Task description for the sub-agent (required in JSON schema and `Execute`) |
| `agent` | string | Canonical target name (`enum` in schema = `AllowedAgentNames()`). Required at runtime unless `role` is given |
| `role` | string | Optional alias of `agent` with the same enum. If both are set they must match (`agent and role must match when both are provided`). Prefer `agent` |

Notes:
- Schema `required` lists only `["task"]` so `role`-only calls pass schema
  validation, but `Execute` requires `agent` or `role` (`agent is required`)
  and non-empty `task` (`task is required`).
- There is **no** `model` parameter — never pass one. Model/provider/thinking
  come from config bindings below.
- Accepted `agent` targets at `Execute`: `coder`, `companion`, `planner` plus
  `RoleNamesFunc()` entries (`ToolBindingRoleNames("delegate_to")` from
  `tools.delegate_to.roles` ∪ active team member names) ∪ existing pool roles.

**Model/provider/thinking binding precedence (`applyDelegateBinding` → `ResolveToolBinding` with `subRole = target`):**
`RoleDefault` for `<target>` = member binding `{provider, model, thinking_level}`
from the active team first, else the first sorted defined team containing that
member; if not a team member, `MultiAgentRoleDefault(target)` (`multi_agent.*`
for built-in roles, empty for others).
1. **Model**: `tools.delegate_to.roles.<target>.model` →
   `tools.delegate_to.model` → `RoleDefault.model` (member `model` or
   `multi_agent.<role>_model` for built-ins) → live main model (`active_model`,
   else active model's `ID`). Literal `"main"` at the winning value resolves
   to the live main model.
2. **Provider**: `tools.delegate_to.roles.<target>.provider` →
   `tools.delegate_to.provider` → `ProviderForModel(resolvedModel)` (configured
   model entry's `provider` ID) → `RoleDefault.provider` (member `provider` or
   `multi_agent.<role>_provider`) → live `active_provider`.
3. **Thinking level**: `tools.delegate_to.roles.<target>.thinking_level` →
   `tools.delegate_to.thinking_level` → `thinking_levels.<target>` for built-in
   roles only (`coder`/`companion`/`planner`) → `RoleDefault.thinking_level`
   (member `thinking_level`) → `models[id].thinking_level` for resolved model
   → `thinking_levels.default` → `"medium"`.

**Result:**
- Runs the target role under `Pool.LockRoleRun(target)` after `ResetLoopStop`.
- Relays the sub-agent's final assistant output back to the main agent via
  `sendToMain` for **every** target role (best effort).
- Returns JSON ack `{"status":"completed","agent":"<target>","id":"dlg-<target>-NN"}`.

**Examples (valid arguments):**
```json
{"task": "Implement the parser fix and run its unit tests", "agent": "coder"}
```
```json
{"task": "Review the auth diff for edge cases", "agent": "coder", "role": "coder"}
```
```json
{"task": "Summarize alternative designs", "role": "planner"}
```

### `request_review` — Request a companion code review

Requests a code review from the companion agent (default behavior) or from
all reviewers of the active team under its quorum policy when the active team
sets `review: agent`.

- **Default**: OFF (`tools.enabled.request_review: false`). Enable via
  `goa config set tools.enabled.request_review true` or
  `/config:set tools.enabled.request_review true` (note: as a deferred tool it
  is still reached through `tool` proxy by default — see below). Runtime
  execution also checks `IsEnabled()`: when disabled, `Execute` fails with
  `agent-driven workflows are disabled. Enable with /companion:on, or use framework-driven companion mode with /companion:framework`.
- **Effective availability**: uses the **same** reconciler and truth table as
  `delegate_to` (`want = cfgOn || (sessionOn && !explicitOff)` with
  `cfgOn = tools.enabled.request_review`, session agent-driven state, and
  per-tool `explicitOff` from explicit user toggles). See the 8-row truth table
  under `delegate_to` above.
- **Deferred exposure**: implements `Deferred() bool` returning `true`.
  `agentic.PartitionWithheld` (`WithholdThreshold = 2`) withholds it behind the
  `tool` search/dispatch proxy whenever at least 2 deferred-eligible tools are
  in the candidate set. On a fresh install the default deferred-eligible tools
  (`webfetch`, `lsp`, `run_skill`) already exceed that threshold (`mcp` is
  direct non-deferred and does not count), so enabling `request_review` puts
  it behind the `tool` proxy, where the model
  calls it via `{"operation":"exec","name":"request_review","args":{...}}`
  (there is no load step; withheld tools execute through `exec`).

**Team `review` policy interaction:**
| Active team `review` | `TeamReviewFunc` override on `request_review` | Review behavior |
|---|---|---|
| `agent` | Set (when team has reviewers) | Model `request_review` runs team quorum review across `def.Reviewers()` with `def.EffectiveQuorum()` via `RunQuorumReview` and returns **pure result text** directly as the tool result (`Team review quorum approved (no changes requested).` on pass, or reviewer feedback text on fail) — never a duplicate bus message. Companion review prompt block is injected append-only into the system prompt only while `request_review` is available |
| `framework` | Cleared (`nil`) | Framework runs minor review via pool `companion` after main turns; model `request_review` (if enabled/loaded) uses default non-quorum companion path below; no team review prompt injected |
| `gated` | Cleared (`nil`) | Model `request_review` keeps default non-quorum behavior. Internal `ReviewGate` triggers run `RunRoleReview` (`LockRoleRun` + `ResetLoopStop`) directly and **never** call `RequestReviewTool.Execute` — internal gates fire even when `tools.enabled.request_review: false` and regardless of `tool` proxy withholding |
| `off` | Cleared (`nil`) | Workflow inactive; no review prompt, no framework minor review, no internal gates |

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `content` | string | The code or implementation to review (required, non-empty; `content is required` when empty) |

**Default (non-team-override) execution and result:**
Runs pool role `companion` under `LockRoleRun(companion)` with delegation id
`dlg-companion-<NN>`, then returns
`{"status":"review_complete","id":"dlg-companion-<NN>"}` (or with
`"message":"no review output"` if empty) and relays the review text to main
via `sendToMain`.

**Example (valid arguments):**
```json
{"content": "func Add(a, b int) int { return a - b }"}
```

### `schedule_create` — Create a persistent reminder

Creates one persistent reminder delivered on the next turn after its target
passes while a session is running. Jobs are persisted on disk in
`<project>/.goa/schedule/jobs.json` and survive restarts and carry over to new
sessions within the project. Supply a non-empty `prompt` and EXACTLY ONE selector.
The schedule tools are OFF by default (`tools.enabled.schedule` is `false`) and
deferred-eligible when enabled.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `prompt` | string | Reminder content presented when due (required) |
| `after_seconds` | integer | One-shot delay in seconds |
| `at` | string | Absolute target: strict RFC 3339 instant, or local date/time object with explicit IANA `time_zone` |
| `every_seconds` | integer | Fixed-rate recurrence interval (creation-aligned, skips missed occurrences) |

### `schedule_delete` — Delete a persistent reminder

Deletes one active reminder by the exact id returned by `schedule_create`
or `schedule_list`. Unknown or already-finished ids return `deleted: false`
instead of an error.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `id` | string | Exact schedule id returned by `schedule_create`/`schedule_list` (required) |

### `schedule_list` — List persisted reminders

Lists every active reminder stored for this project (loaded from
`<project>/.goa/schedule/jobs.json` across restarts) in creation order, with
its exact id, UTC target, scheduled/overdue state, and delivery mode. Takes
no parameters.

### `session_search` — Search prior sessions

Full-text search over persisted sessions. Returns the strongest matching
event per session with a snippet and the event's sequence number for
`session_event_read`. Read-only: never modifies sessions.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `query` | string | Full-text query, case-insensitive, all terms must match (required) |
| `session_ids` | string[] | Optional session ids to restrict the search to |
| `max_results` | integer | Maximum sessions to return (default 10, hard cap 50) |

### `session_event_read` — Read one session event

Reads one full event plus optional neighboring event summaries from a
session. Omit `session_id` to read the current session. Read-only.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `seq` | integer | Target event sequence number (1-based line in the session file) (required) |
| `session_id` | string | Target session id; omit for the current session |
| `before` | integer | Preceding raw events to summarize (default 0, max 20) |
| `after` | integer | Following raw events to summarize (default 0, max 20) |

### `agent` — Spawn a sub-agent

Spawns a focused one-shot sub-agent in an isolated context to execute a task
and returns its final result. Supports background execution for concurrent
work. One-shot foreground/background agents are evicted from the pool on
completion (`resume` queries the background `TaskBus`, not pool history).

- **Default**: OFF (`tools.enabled.agent: false`). Enable with
  `goa config set tools.enabled.agent true`, `/config:set tools.enabled.agent true`,
  or YAML `tools.enabled.agent: true`. Applied live.
- **Exposure**: direct non-deferred tool when enabled (no `Deferred()`).
- **Config bindings**: `goa://CONFIGURATION` → `Model self-service configuration`
  → `Recipe 3: Agent (agent)`. Config prefix is `tools.agent.*`
  (`tools.agent.model`, `tools.agent.provider`, `tools.agent.thinking_level`,
  `tools.agent.roles.<type>.{model,provider,thinking_level}`).
- **Model/provider/thinking precedence** (`ResolveToolRoleBinding` with
  `RoleDefault = MultiAgentRoleDefault(type)` where `plan` maps to
  `planner_model`/`planner_provider`):
  - **Model**: `tools.agent.roles.<type>.model` → `tools.agent.model` →
    `multi_agent.<role>_model` (`coder_model`, `explore_model`, `planner_model`
    for `plan`) → live main model (`active_model` else active model `ID`).
  - **Provider**: `tools.agent.roles.<type>.provider` → `tools.agent.provider`
    → `ProviderForModel(resolvedModel)` → `multi_agent.<role>_provider` → live
    `active_provider`.
  - **Thinking level**: `tools.agent.roles.<type>.thinking_level` →
    `tools.agent.thinking_level` → `thinking_levels.<type>` (`plan` reads
    `thinking_levels.planner`, `explore` reads `thinking_levels.explore` —
    never inherits `thinking_levels.companion`) → `models[id].thinking_level`
    → `thinking_levels.default` → `"medium"`.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `prompt` | string | Complete task description for the sub-agent (required; non-blank enforced) |
| `description` | string | Short task summary (3-5 words recommended for UI display; non-blank required, word count not enforced) (required) |
| `subagent_type` | string | Enum: `coder` (default), `explore`, or `plan`. `explore` uses internal read-only reviewer major mode; `plan` uses planner major mode. `reviewer` is **not** a valid enum value — and in `tools.agent.roles` the planner key is `plan`, not `planner` |
| `resume` | string | Optional background task ID to query/resume via the task bus |
| `run_in_background` | boolean | If `true`, start in background and return immediately with `task_id` |

Notes and errors:
- Schema `required` is `["prompt", "description"]`. `parseAndValidate` also
  rejects whitespace-only values with `ToolError` types `missing_prompt` and
  `missing_description` (and `invalid_input` for malformed JSON).
- There is **no** `model` parameter in the schema — never pass one.
- `resume` non-empty is handled **before** the pool check, planner-mode check,
  and binding resolution, so `resume` still needs non-blank `prompt` and
  `description` to pass `parseAndValidate`. Unknown/failed task IDs return
  `task_not_found` / `execution_failed` `ToolError`.
- Planner major mode restriction: when current major mode is `planner`, only
  `subagent_type: "plan"` is allowed — other types fail with `ToolError` type
  `forbidden_subagent`.
- Sub-agent spawn failure returns `ToolError` type `spawn_failed`; foreground
  run failure returns `execution_failed`.
- Sub-agent tool param names are fixed (`subagent_type` is not `role`, and
  `subagent_type` never takes a `reviewer` value — use `explore` for read-only
  exploration).

**Examples (valid arguments):**
```json
{
  "prompt": "Inspect config/tooling_bindings.go and summarize ResolveToolBinding precedence.",
  "description": "Inspect binding precedence",
  "subagent_type": "explore"
}
```
```json
{
  "prompt": "Write a table-driven unit test for parseGoaConfigSetTail covering colon separators.",
  "description": "Add parser unit tests",
  "subagent_type": "coder",
  "run_in_background": false
}
```
```json
{
  "prompt": "Continue the investigation and report remaining files.",
  "description": "Continue prior exploration",
  "resume": "task-1234567890"
}
```

### `agent_swarm` — Spawn parallel sub-agents

Spawns up to 128 one-shot sub-agents in parallel to process a list of items.
Each normalized item launches one sub-agent using `prompt_template` with
`{{item}}` substituted, and results are rendered into one XML result block.

- **Default**: OFF (`tools.enabled.agent_swarm: false`). Enable with
  `goa config set tools.enabled.agent_swarm true`,
  `/config:set tools.enabled.agent_swarm true`, or YAML
  `tools.enabled.agent_swarm: true`. Applied live.
- **Exposure**: direct non-deferred tool when enabled (no `Deferred()`).
- **Config bindings**: `goa://CONFIGURATION` → `Model self-service configuration`
  → `Recipe 4: Agent swarm (agent_swarm)`. Config keys live under
  `tools.agent_swarm.*` (`model`, `provider`, `thinking_level`,
  `roles.<type>.{model,provider,thinking_level}`).
- **Model/provider/thinking precedence** (`ResolveToolRoleBinding` with
  `subRole = subagent_type` defaulting to `"coder"`, and
  `RoleDefault = MultiAgentRoleDefault(subRole)`):
  - **Model**: `tools.agent_swarm.roles.<type>.model` → `tools.agent_swarm.model`
    → `multi_agent.<role>_model` (`coder_model`, `explore_model`, `planner_model`
    for `plan`) → live main model (`active_model` else active model `ID`).
  - **Provider**: `tools.agent_swarm.roles.<type>.provider` →
    `tools.agent_swarm.provider` → `ProviderForModel(resolvedModel)` →
    `multi_agent.<role>_provider` → live `active_provider`.
  - **Thinking level**: `tools.agent_swarm.roles.<type>.thinking_level` →
    `tools.agent_swarm.thinking_level` → `thinking_levels.<type>` (`plan` →
    `thinking_levels.planner`; `explore` → `thinking_levels.explore`, never
    `companion`) → `models[id].thinking_level` → `thinking_levels.default` →
    `"medium"`.

**Parameters:**
| Field | Type | Description |
|-------|------|-------------|
| `task` | string | Overall swarm task description (in schema `required`; also must be non-blank at runtime) |
| `items` | array of strings | Items substituted for `{{item}}` (in schema `required`; runtime trims whitespace, drops empty items, requires 1–128 remaining items) |
| `prompt_template` | string | Template containing literal `{{item}}` (not listed in schema `required`, but **required at runtime** whenever `items` are provided, must contain `{{item}}`, and must expand to distinct prompts per item) |
| `subagent_type` | string | Enum: `coder` (default), `explore`, or `plan`. `reviewer` is **not** valid — use `explore` for read-only review. Roles config key is `plan`, not `planner` |

Runtime validation (`parse()` — stricter than schema `required` alone):
1. Invalid `subagent_type` (anything other than `""`, `"coder"`, `"explore"`,
   `"plan"`) fails first with `ToolError` type `invalid_subagent_type`.
2. Blank `task` → `missing_task`.
3. `items` after trimming/dropping blanks empty → `missing_items`; more than
   128 (`maxSwarmSubagents`) → `too_many_items`.
4. Blank `prompt_template` → `missing_template`; template without `{{item}}`
   → `bad_template`.
5. Two items expanding to the identical prompt after `strings.ReplaceAll` →
   `duplicate_prompts`.
6. Planner major mode with non-empty `subagent_type` other than `plan` →
   `forbidden_subagent`. Missing pool after valid parse → `not_configured`.

**Examples (valid arguments — every example includes `prompt_template`):**
```json
{
  "task": "Review Go files for error-handling bugs",
  "items": ["src/main.go", "src/utils.go"],
  "subagent_type": "explore",
  "prompt_template": "Inspect {{item}} for error-handling bugs and report file:line findings."
}
```
```json
{
  "task": "Summarize package responsibilities",
  "items": ["config", "multiagent", "tools"],
  "prompt_template": "Summarize the responsibility of package {{item}} in three bullets."
}
```

## Documentable Tool Update

To make a tool self-documenting, implement the `Documentable` interface:

```go
type MyTool struct{}

func (t *MyTool) Schema() agentic.ToolSchema { ... }
func (t *MyTool) Execute(input string) (string, error) { ... }

// Documentable interface
func (t *MyTool) ShortDoc() string { return "Does something useful" }
func (t *MyTool) LongDoc() string  { return "Detailed explanation..." }
func (t *MyTool) Examples() []ToolExample {
    return []ToolExample{
        {Description: "Basic usage", Input: `{"key": "value"}`, Output: "result"},
    }
}
```

## Tool Registration

Tools are registered in `main.go`:

```go
func registerTools(reg *tools.ToolRegistry, wm *internal.WorktreeManager, projectDir string, cfg *config.Config) {
    gitStager := tools.NewGitStager(projectDir)
    reg.Register(&tools.ReadFileTool{WorktreeMgr: wm})
    reg.Register(&tools.WriteFileTool{WorktreeMgr: wm, ProjectDir: projectDir, GitStager: gitStager})
    reg.Register(&tools.EditFileTool{WorktreeMgr: wm, ProjectDir: projectDir, GitStager: gitStager})
    reg.Register(&tools.SearchTool{WorktreeMgr: wm, Threads: cfg.Tools.Search.Threads, ...})
    reg.Register(&tools.BashTool{WorktreeMgr: wm, Blocked: cfg.Tools.Bash.BlockedCommands, ...})
    reg.Register(&tools.PythonTool{TimeoutSeconds: cfg.Tools.Python.TimeoutSeconds})
    reg.Register(&tools.SSHBashTool{Hosts: sshHosts(cfg)})
    reg.Register(tools.NewBGExecTool())
    reg.Register(&tools.MementoTool{ProjectDir: projectDir, GlobalDir: cfg.ConfigDir})
}
```

## Concurrent Tool Execution

Goa supports concurrent execution of non-conflicting tool calls. When the LLM
issues multiple tool calls in a single turn, tools with independent resource
accesses run in parallel, while conflicting tools are serialized.

### Resource Access Declaration

Each tool implements the `Accessor` interface to declare what resources it
accesses:

```go
type Accessor interface {
    Access(input string) toolaccess.Access
}

type Access struct {
    ReadPaths  []string  // file paths this tool reads
    WritePaths []string  // file paths this tool writes to
    Category   string    // "shell", "network", "memory" for broad conflict
}
```

### Conflict Rules

| Scenario | Executes |
|----------|----------|
| Two reads on different files | ✅ Parallel |
| Two reads on the same file | ✅ Parallel (reads are safe) |
| Read + write on different files | ✅ Parallel |
| Read + write on the same file | ❌ Serialized |
| Two writes on the same file | ❌ Serialized |
| Two shell commands | ❌ Serialized (same category) |
| Shell + file read | ✅ Parallel (different categories) |

### Scheduling

The `ToolScheduler` dispatches non-conflicting tools in goroutines and queues
conflicting ones until their dependencies complete. Results are returned in
provider order (the order the LLM issued them), regardless of completion order.

This is transparent to the LLM — it sees the same tool result sequence as
sequential execution, but with lower latency for multi-tool turns.
```