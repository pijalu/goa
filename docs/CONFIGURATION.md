<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Configuration

## Config Cascade

Goa uses a **6-level cascade** for configuration. Each level may override values from the previous level:

```
# Priority (lowest → highest)
1. Embedded defaults (compiled into binary)
2. ~/.goa/config.yaml         (home/global)
3. .goa/config.yaml           (project-level)
4. .goa/config.local.yaml     (local overrides, gitignored)
5. GOA_* env vars             (environment overrides)
6. CLI flags                  (highest priority)
```

### Merge Rules

- **Maps**: Deep-merged (nested keys from higher-priority sources win)
- **Scalars**: Last-write-wins (highest priority source for each key)
- **Slices**: Replaced entirely (not merged) by higher-priority sources

## Config File Structure

```yaml
# ── Provider ──────────────────────────────────────────────────────
active_provider: local               # Active provider ID
active_model: llama-3.2-1b-instruct  # Active model name

providers:
  - id: local                        # Unique provider identifier
    name: Local LLM                  # Display name
    endpoint: http://localhost:1234/v1/chat/completions
    api_key: ""                      # Optional API key
    default_model: llama-3.2-1b-instruct
    timeout: 60s                     # Request timeout
    max_retries: 5                   # Per-provider max retries (overrides execution.retries)
    max_retry_delay: 2s              # Cap exponential backoff
    transport: sse                   # sse | websocket
    cache_retention: none            # none | short | long
    session_id: ""                   # Cache-affinity session id (WARNING: pins ALL
                                     # conversations, sub-agents, and one-shot calls to a
                                     # single provider cache key — diverging contexts that
                                     # share a key evict each other's cache, surfacing as
                                     # unexplained cache misses. Leave empty unless you
                                     # know the provider requires it; see AGENTS.md Rule 7)
    headers:                         # Custom HTTP headers
      X-Custom: value
    metadata:                        # Provider-specific metadata
      project: goa
    preferred: true                  # Auto-select this provider

    # Per-provider configuration overrides (optional).
    # These customize provider-specific behavior without code changes.
    extra:
      normalize_null_descriptions: true   # Convert "null" → null in tool schemas
      thinking_extra_body: true            # Send thinking config in extra_body
      tool_call_id_max_length: 64          # Truncate tool call IDs (0 = no limit)
      reasoning_key: "reasoning_content"   # Field name for reasoning content

    # Agentic provider identity. Usually inferred from the preset
    # or endpoint, but can be forced for compat detection.
    provider: lm-studio              # openai | anthropic | google | ...
    api: openai-completions          # openai-completions | anthropic-messages | ...

  - id: openai
    name: OpenAI
    endpoint: https://api.openai.com/v1/chat/completions
    api_key: ${OPENAI_API_KEY}       # Env var interpolation
    default_model: gpt-4o
    provider: openai
    api: openai-completions

# ── Models ────────────────────────────────────────────────────────
models:
  - id: default
    provider: local
    model: llama-3.2-1b-instruct
    temperature: 0.2
    max_tokens: 4096
    reasoning: false                 # Enable thinking/reasoning
    thinking_level: off              # off | minimal | low | medium | high | xhigh
    thinking_budget: 0               # Per-request thinking token budget
    thinking_level_native_map:       # Optional: per-key wire override (see below)
      xhigh: max
    input_types:                     # text | image
      - text
    headers:                         # Per-model HTTP headers
      X-Model-Header: "1"
    compat: '{"toolResultAsUser":true}' # Provider-specific compat JSON
    compress_output: false              # false | true

# ── Execution ──────────────────────────────────────────────────────
execution:
  mode: yolo                         # yolo | confirm | review
  retries: 2                         # Default max retries for provider stream requests (per-provider max_retries overrides)
  max_tool_repeat_total: 0          # Max identical tool calls in the entire turn (0 = disabled)
  max_tool_repeat_consecutive: 2    # Max consecutive identical tool calls (soft hint at 2, hard at limit)
  max_tool_calls: 200               # Max duplicate occurrences of the same call within the rolling window (0 = unlimited)
  tool_call_limit_reset_window: 10  # Number of recent calls inspected for the duplicate-window limit above
  token_warning: 70                  # % of budget → warning
  token_critical: 90                  # % of budget → critical
  loop_warning: 10                    # Consecutive same-tool calls before warning
  loop_interrupt: 15                 # Consecutive same-tool calls → interrupt
  activity_timeout: 2m               # Byte-idle budget per stream (event watchdog retries at 3/4: 1m30s)
  activity_warn_after: 1m20s         # Stall warning lead, must be inside the event stall
  error_threshold: 0.5               # Error rate % → mode auto-downgrade
  worktree_mode: multi_agent         # always | multi_agent
  auto_save_model: true              # Persist model changes to project .goa (home only as fallback); false = legacy home-only

# ── Context Compression ────────────────────────────────────────────
context_compression:
  enabled: true
  max_tokens: 8192                   # Target context window (0 = auto: model window)
  # Proactive fill levels (% of the effective window). Every layer is
  # OPT-IN: 0 disables it — there is no implicit engine default-on. The
  # embedded default.yaml enables only the hard ceiling (95, summarize).
  # Valid values: 0 (disabled), -1 (legacy disable spelling), or 5..100
  # in 5% steps.
  thresholds:
    soft_percent: 0                  # Early-maintenance layer (0 = off)
    trigger_percent: 0               # Trigger layer (0 = off)
    hard_percent: 95                 # Emergency ceiling (0 = off)
  # Per-layer methods. Any method works on any layer; empty = SDK default
  # (micro / tool_elision / summarize for soft/trigger/hard).
  strategies:
    soft: ""
    trigger: ""
    hard: ""                         # Options: micro | tool_elision |
                                     #          selective | hybrid | summarize
  on_context_error: true             # Reactive net: compress on context-length errors
  on_error_strategy: hybrid          # Recovery method: hybrid (elision →
                                     # selective → summarize) | summarize |
                                     # tool_elision | selective | micro
  strategy: ""                       # Legacy trigger-layer strategy alias
  preserve_recent_turns: 4           # Keep last N turns uncompressed
  idle_summarize:
    trigger_percent: 10              # Min projected context occupancy; 0 = any nonempty history
    delay_seconds: 240               # Post-stop inactivity delay; 0 = disabled
  per_model:
    my-model-id:                     # Stable models[].id, not the provider API name
      idle_summarize:
        trigger_percent: 25          # Optional; omit to inherit the global value
        delay_seconds: 60            # Optional; explicit 0 disables only this model
  micro_compaction:
    keep_recent_messages: 20         # Messages to never truncate
    min_content_tokens: 100          # Min content before truncating
    cache_miss_threshold: "1h"       # Idle time before micro triggers
    truncated_marker: "[Old tool result content cleared]"
    min_context_ratio: 0.5           # Min context usage to trigger (0.0-1.0)
  tool_result_pruning:               # CX1: pre-compaction pruner (ahead of summarize)
    threshold_chars: 8192            # Prune tool results over this many Unicode code points
    head_chars: 4096                 # Leading code points retained
    tail_chars: 1024                 # Trailing code points retained

# ── Mode ─────────────────────────────────────────────────────────
mode:
  default:
    major: coder                     # Default major mode (coder|planner|reviewer|<custom>)
    autonomy: solo                   # Default autonomy (yolo|solo|confirm|review)
    skills:                          # Default skill stack
      - test-gen
  defaults:
    coder: solo                      # Per-mode autonomy overrides
    planner: review
    reviewer: review

# Custom modes are defined as .goa/prompts/mode/<name>/definition.md files.
# See docs/PROFILES.md for the definition format.

# ── Skills ─────────────────────────────────────────────────────────
skills:
  dirs:                              # Extra skill directories
    - ~/.goa/skills
    - .goa/skills
  embedded: true
  execution_mode: subagent           # subagent | inline
  # Shipped default allowlist: the telegram skill is ON out of the box;
  # every other embedded skill stays OFF. An explicit pin in any config
  # layer REPLACES this default list and acts as a global allowlist across
  # all skill sources; until then the default list is embedded-scoped and
  # never suppresses file-based skills.
  enabled:
    - telegram
  disabled: []                       # Explicit off wins over enabled
  embedded_enabled: []               # Embedded-scoped opt-ins (home layer)
  sticky:                            # Force knowledge skills always-on (project level)
    - telegram
  sticky_off: []                     # Turn frontmatter-sticky skills back to on-demand

# ── Tools ──────────────────────────────────────────────────────────
tools:
  strip_ansi: true                 # Remove ANSI escapes from untrusted tool output
                                   # (default on). false keeps visible `\e[...]`.
  max_inline_bytes: 0            # Spill policy: cap on model-facing tool-result bytes
                                 # (0=disabled). Over-cap plain-text results are saved
                                 # verbatim to ~/.goa/spill/<session>/ and replaced by a
                                 # bounded head/tail preview + locator notice.
  # Optional tools toggles. Most are opt-IN (default false).
  # `clarify_disabled` is the exception: it is opt-OUT (default false),
  # so the ask_user_question tool is ENABLED by default.
  # The default set is: bash/edit/write/read (ungated), goal, lsp,
  # webfetch, and mcp — everything else ships off and is discovered via
  # tool search.
  enabled:
    bg_exec: false            # background process execution
    memento: false           # thinking artifacts
    terminals: false          # Persistent terminal sessions
    ssh_bash: false          # remote shell execution
    delegate_to: false       # multi-agent delegation
    request_review: false    # multi-agent review requests
    webfetch: true            # web fetching (on by default)
    python: false            # embedded gpython interpreter (opt-in since B46)
    todo_list: false         # session todo list (opt-in; goal-linked when a goal is active)
    mcp: true                # drive MCP servers via agent-mcp (default on, opt-out)
    lsp: true                # LSP code navigation (default on, opt-out)
    clarify_disabled: false  # set true to remove the ask_user_question tool
  edit:
    allow_fuzz_on_edits: true        # DEFAULT: enabled
                                     # 3-tier fuzzy matching:
                                     #   1. Exact match (byte-for-byte)
                                     #   2. Trailing whitespace normalized
                                     #   3. Full fuzzy + auto-reindent
                                     # When disabled: exact match only
  search:
    threads: 4                       # Concurrent search threads
    max_results: 20                  # Max search results per query
    exclude:                         # Directories to skip
      - node_modules
      - .git
      - vendor
      - dist
  bash:
    blocked_commands:                # Never execute these
      - rm -rf /
      - sudo
      - chmod -R
    allowed_commands: []             # Empty = allow all (except blocked)
    env_mask_patterns:               # Mask in logs
      - API_KEY
      - SECRET
      - TOKEN
      - PASSWORD
    max_output_bytes: 10485760       # Max output before truncation (10MB)
    compress_output: null            # null = auto (local=on, remote=off)
    enable_complexity_analysis: false # AST-based command complexity analysis
    max_complexity_score: 5          # Max complexity score (0=disabled)
    jail: false                      # Force project-directory jail
    shell: bash                      # Always run bash (B48); "user" = login shell ($SHELL)
  python:
    timeout_seconds: 60              # Default execution timeout
  smartsearch:
    enabled: false                   # Enable BM25 relevance search (default: false)
    max_results: 20                  # Max results per query
    min_score: 0.0                   # Minimum relevance score threshold
    exclude_dirs: []                 # Additional exclusion dirs
    k1: 1.5                          # BM25 k1 parameter (term frequency saturation)
    b: 0.75                          # BM25 b parameter (length normalisation)
  terminal:
    sandbox:
      enabled: true                  # Enable sandbox (default: true)
      blocked_commands:              # Never execute these in sandbox
        - rm -rf /
        - sudo
        - curl
        - ssh
      allowed_commands: []           # Empty = allow all (except blocked)
      timeout_seconds: 60            # Default timeout
      max_output_chars: 100000       # Max output characters
      bypass_allowed: false          # Allow bypassing sandbox via config
  webfetch:
    enabled: true                    # Enable web fetching
    max_lines_default: 250           # Default max lines per fetch
    max_lines_hard: 4096             # Absolute max lines per fetch
    max_total_bytes: 20971520        # Max response body size (20MB)
    timeout_seconds: 30              # Request timeout
    user_agent: "Goa/1.0"            # Custom User-Agent header
    max_redirects: 5                 # Max redirects to follow
    allowed_schemes:                 # Allowed URL schemes
      - https
      - http
    blocked_hosts: []                # Hosts to block
    cache:
      enabled: true                  # Cache fetched pages
      dir: ""                        # Cache dir (default: .goa/cache/webfetch)
      ttl_hours: 24                  # Cache TTL
      max_entries: 1000              # Max cache entries per session
      max_bytes: 524288000           # Max cache size (500MB)
      cleanup_interval_hours: 24     # Cleanup interval
    summary:
      enabled: false                 # Enable sub-agent summarization
      sub_agent_role: "companion"    # Role for summarization
      max_input_lines: 1000          # Max lines for summarization
      default_prompt: |              # Default summarization prompt
        Summarize the following web page in 3-5 concise paragraphs...
  ssh:
    hosts:
      - id: server1
        host: server1.example.com
        port: 22
        user: deploy
        key_file: ~/.ssh/deploy_key
        # host_key_policy: strict     # strict (default) | accept-new | insecure
        # known_hosts: ~/.ssh/known_hosts
        # agent_auth: true           # use ssh-agent when available
        # Password auth: the VALUE is never stored in config. Give the name of
        # an environment variable, or a command that prints the password
        # (keychain). It is held in the session's memory only and redacted from
        # everything the model can see.
        # password_env: SERVER1_SSH_PASSWORD
        # password_command: security find-generic-password -s server1 -w
        # Login recipe for hosts that gate the shell behind prompts or a wait:
        # expect/send steps run ONCE per connection. ${password}, ${user},
        # ${host}, ${port} are substituted in `send`.
        # init_timeout_seconds: 30
        # init:
        #   - expect: "Press ENTER to continue\\.\\.\\."
        #     send: "\\n"
        #   - expect: "Continuing in 1 sec"
        #     timeout_seconds: 100
  # ── Image generation ─────────────────────────────────────────────
  # generate_image is ON by default and gated by PROVIDER capability, not by
  # any model list: if any configured provider can serve an image (OpenAI,
  # OpenRouter, Google, or a Codex/ChatGPT login), the tool exists and any
  # chat model may call it. See "Image generation" below.
  image_generation:
    enabled: true                    # nil = true; false removes the tool
    auto_detect: true                # nil = true; false = no discovery, only `models`
    models: []                       # explicit "provider/model" set; entry 0 = default,
                                     # the order is also the fallback order;
                                     # a non-empty list REPLACES discovery wholesale
    disabled_models: []              # subtracted last, always wins: "provider/model",
                                     # "provider/*" or "provider"
    output_dir: generated-images     # relative to the project (absolute paths allowed)
    save_root: project               # project | session (~/.goa/images/<session>/)
    max_outputs: 1                   # images per call (ceiling 4); each one is billed
    max_input_images: 4              # reference/edit inputs per call
    max_input_bytes: 20971520        # per input image (20 MiB)
    timeout_seconds: 180             # provider call budget
    download_timeout_seconds: 30     # fetching a remote input image
    jail: null                       # null = inherit tools.bash.jail; false = no jail
    overwrite: ask                   # ask | always | never
    default_aspect: "1:1"            # shape when the model names neither aspect nor size
    default_resolution: "1K"         # … and no resolution
    image_cost_usd: 0                # per-image price for the cost line (0 = unknown)

# ── LSP (language servers) ─────────────────────────────────────────
# `tools.enabled.lsp` is the master switch for the whole integration:
# navigation tool, edit/write/read → server linking, and background server
# spawns. Off means off — nothing spawns, nothing is touched (default: on).
# Toggle live at runtime with /tools:lsp:on | /tools:lsp:off.
# Servers spawn ASYNCHRONOUSLY per file type and never block file tools;
# diagnostics appear on edit/write for every supported language, labeled
# with their analyzer (gopls, pyright, typescript-language-server, …).
# Node servers auto-download via `npx --yes` on first use.
#
# lsp: false                  # disable LSP globally (blocks even /tools:lsp:on)
lsp:
  disable_download: false     # true = only already-installed servers (no npx/install)
  servers:                    # per-server disable/override/custom (OpenCode schema)
    pyright: { disabled: true }
    myls:
      command: ["myls", "--stdio"]
      extensions: [".my"]
      markers: ["my.toml"]
      language_id: "mylang"
# ── TUI ────────────────────────────────────────────────────────────
tui:
  theme: dark                        # dark | light | custom
  layout: default                    # default | wide | minimal | debug
  spinner: hexagon                   # hexagon (default), arc, dots, line, star, orbit, quadrant, flare, none
  animated_title: true               # Animate the terminal title with the spinner while working (default: true)
  show_timestamps: false             # Show timestamps in the chat viewport
  modeline:                           # Optional first-row override; null keeps standard footer
    left: null
    right: null
  transparency:
    show_thinking: true              # Show reasoning/thinking blocks
    show_streaming: true             # Show streaming status indicators
    show_tool_calls: true            # Show tool execution in chat
    show_token_stats: true           # Show token usage in footer
    show_logs: false                 # Show log pane overlay
    thinking_collapsed: false        # Collapse thinking blocks by default
    thinking_pane_position: "side"   # side | bottom
    highlight_tool_input: true
  # Tool call display in the chat.
  tools:
    view: summary                    # summary (N-line preview) | full (everything)
    preview_lines: 10                # lines shown per tool block in summary mode
  # Font style toggles (all enabled by default — disable if your terminal
  # renders them poorly).
  font_styles:
    bold: true                       # **bold** → \e[1m
    italic: true                     # *italic* / _italic_ → \e[3m
    underline: true                  # links → \e[4m
    strikethrough: true              # ~~strikethrough~~ → \e[9m
  # Input history configuration.
  history:
    max_loaded: 100                  # Max history entries loaded from disk on
                                     # startup and session restore (0 = disabled)

# ── Memory ─────────────────────────────────────────────────────────
memory:
  enabled: true
  dir: .goa/memory
  auto_summarize: true
  dream:
    enabled: false                # enable memory consolidation (dream mode)
    auto: false                   # automatically run dreams after sessions
    interval: 7d                  # minimum time between auto-dreams
    min_sessions: 5               # minimum sessions since last dream
    model: ""                     # dedicated dream model (empty = active model)
    provider: ""                  # dedicated dream provider (empty = active provider)
    max_tokens: 8192              # max output tokens for the dream model
    temperature: 0.2              # dream model temperature
    output_dir: .goa/memory.dream        # review directory
    consolidated_dir: .goa/memory.consolidated  # applied memory location
    apply_after_review: false     # auto-apply without manual review

# ── Multi-Agent ────────────────────────────────────────────────────
multi_agent:
  enabled: false
  pattern: pair
  max_companion_cycles: 2
  companion_provider: ""
  companion_model: ""
  planner_model: ""
  coder_model: ""
  message_timeout: 120s
  show_inter_agent_messages: true

# ── Orchestrator ───────────────────────────────────────────────────
# Layer merge is section-specific (see "Orchestrator and named templates" below):
# roles merge per role name; templates merge per template ID by whole-template
# replacement; default_template adopts non-empty values from higher layers.
orchestrator:
  # Legacy roles used for Legacy runs (picker "Legacy roles / active model" or
  # noninteractive runs with no default_template and an empty orchestrator.templates).
  # provider optional here; if roles is empty and active_model is set, Goa
  # synthesizes orchestrator/coder/reviewer roles on active_model for legacy runs.
  roles:
    orchestrator:
      model: my-model-id
    coder:
      model: my-model-id
      provider: ""                   # optional per-role provider override
      allowed_tools: [bash, edit]     # optional tool allowlist
  pool:
    max_total_agents: 8              # embedded default 8; pool treats 0 as unlimited,
                                     # but layer merge ignores 0 (keeps inherited cap)
    max_agents_per_model:
      my-model-id: 4                 # optional per-model cap (each >= 1)
  defaults:
    topology: hub                    # embedded default hub; hub | fanout | pipeline
    entry_role: orchestrator         # hub request-receiving role (canonical lowercase; auto when unset)
    # idle_summarize_seconds: 300    # YAML-only; default 300s (5m); 0 explicitly disables
                                     # (overrides context_compression.idle_summarize.delay_seconds)
    run_timeout: 10m                 # embedded default 10m; fallback 1h if empty/invalid
    # activity_timeout: 2m           # inactivity budget; unset/invalid falls back to 2m
  # retention:                     # NOTE: mergeOrchestrator currently does NOT
  #   enabled: true                  # merge retention from YAML layers: YAML
  #   days: 7                        # retention keys are ignored on load. Embedded
                                     # defaults true/7 always load; /config →
                                     # Orchestrator → Retention changes apply only
                                     # to the current session (revert on restart
                                     # or /config:reload). Finished runs older
                                     # than days (by UpdatedAt) are cleaned at
                                     # startup and hourly when enabled.

  # Optional named templates: topology + optional entry_role + role map.
  # Managed per-ID by whole-template replacement across layers (higher layer
  # replaces all roles of the same ID). Template IDs are free-form and
  # case-sensitive: 1-64 runes, no leading/trailing whitespace, first rune
  # Unicode letter/digit, remaining letters/digits/ASCII space/'.'/'_'/'-'
  # (e.g. "My orchestrator" or review-hub; quote YAML keys containing spaces).
  # Built-in template "default"
  # is included in effective templates unless you define templates.default.
  # Non-empty default_template must name an ID present in effective templates
  # (including built-in "default"); it is the noninteractive default AND the
  # marked/pre-highlighted picker item.
  default_template: "review-hub"
  templates:
    review-hub:
      topology: hub                  # required: hub | fanout | pipeline (lowercase)
      # entry_role: orchestrator     # optional hub request-receiving role; falls back to
                                     # defaults.entry_role, then "orchestrator"
      roles:
        # Role names are case-insensitive and canonicalized to lowercase
        # (Executor == executor; two case variants of one name are rejected).
        # Keys must be non-empty, trimmed, no whitespace/control chars or :/\\.
        # Hub drives entry_role; fanout/pipeline run roles other than "orchestrator".
        # model is a models[].id OR "main" (session's active model at run start).
        orchestrator:
          provider: kimi-code        # required unless omitted on model: main
          model: k3-1-pro            # models[].id in catalog, or "main"
          thinking_level: xhigh      # optional: off|minimal|low|medium|high|xhigh (omit = model default)
          # prompt: |                # optional role instructions (coordinator or specialist);
          #   Break the objective into ordered tasks and delegate implementation.
          #   In UI, "Instructions / prompt" offers orchestration / reviewer /
          #   executor prompt presets (or custom text) and writes inline prompt text here.
        worker:
          model: main                # "main" binds to session active_model at run start
          # provider optional for model: main; when omitted uses model's catalog
          # provider, else active_provider. Non-main models require provider set
          # and matching models[].provider.
          thinking_level: xhigh
          allowed_tools: [read, write, edit, bash]
          # context_window: 0        # tokens; 0 = model default
          # max_tokens: 0            # compression threshold; 0 = default
          # prompt: |                # role instructions (inline > <promptDir>/orchestrate/roles/<role>.md)
          #   Write regression tests before changing code.
# Manage in UI: bare /orchestrate (or /orchestrator) runs directly; /orchestrate:manage
# opens management; /config → Orchestrator edits roles/templates/entry_role
# (writes home config on explicit Save and updates live session config). Select per run (colon syntax):
#   /orchestrate:template:review-hub
#   /orchestrate :template:review-hub
#   /orchestrate:new:template=review-hub,objective=Review auth
#   /orchestrate:template:My orchestrator          # free-form IDs with spaces work too
# Run resume (/orchestrate:resume:id=<run-id> or `goa --orchestrate <run-id>`) uses
# the per-run resolved_config snapshot in run_started, not later template edits or
# deletion. Pool, retention, and run/activity timeouts stay global.

# ── Sessions ───────────────────────────────────────────────────────
# Session logs (<project>/.goa/sessions/*.jsonl) are pruned after the retention
# window, counted from each file's last write. The window defaults to 7 days and
# is never applied to the session currently open.
sessions:
  retention:
    enabled: true                    # false keeps every session log forever
    days: 7                          # 0 = keep forever; N = keep N days

# ── Plugins ────────────────────────────────────────────────────────
plugins:
  enabled: ["*"]                     # Enable all plugins, or list specific IDs
  dirs:
    - ~/.goa/plugins
    - .goa/plugins
  bundled:                           # Disable built-in bundled plugins
    provider-quota: true             #   false → skip the provider-quota plugin

# ── Aliases ───────────────────────────────────────────────────────
aliases:
  n: session:new              # /n → /session:new
  r: session:restore          # /r → session restore picker
  # Aliases support baked-in args: "session:new" is a shortcut for
  # "/session:new". Plain command names like "session" also work.

Define custom shortcuts for any command. The key is the alias name,
the value is the target command (optionally with colon-separated args).
Aliases appear in tab completion and support the full command syntax
including subcommands and doc suffixes.

# ── Logging ────────────────────────────────────────────────────────
logging:
  level: info                        # error | warn | info | debug
  file: ""                           # Log file path (empty=stderr)

# ── Features (opt-in gates; all default OFF) ───────────────────────
features:
  # Server-side conversation compaction (Codex Phase 2b, POST
  # /responses/compact). Default off: the local compression ladder runs.
  remote_compaction: false
  # Multi-agent TUI scrollback replay on tab switch (plan T3). Default off:
  # switching agent tabs repaints only the visible window. When on, switching
  # replays the target agent's committed transcript rows into the real
  # terminal scrollback (via a dedicated ReplayRunner goroutine), so the
  # switched-to agent's history is faithful and scrollable.
  multi_agent_scrollback_replay: false
```

### SSH host field reference

For machine-wide SSH access, add each entry under `tools.ssh.hosts` in the
global `~/.goa/config.yaml`. Every `ssh_bash` host needs this entry, even when
a skill passes an inline `init` recipe: inline steps can override the recipe
for a new connection, but cannot define the host, user, address, or
credentials. Append to an existing `hosts` list instead of replacing its other
entries. Since configuration slices are replaced rather than merged, a
project/local `tools.ssh.hosts` value also replaces the global list.

After adding or changing SSH hosts, **restart Goa** before calling `ssh_bash`;
the running process does not hot-reload its SSH host set. Use
`{"action":"sessions"}` after restart to verify that the host is configured.

Each entry under `tools.ssh.hosts` accepts:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `id` | string | (required) | Host ID used as `host_id` in `ssh_bash` calls |
| `host` | string | (required) | Hostname or IP |
| `port` | int | 22 | SSH port |
| `user` | string | local `$USER` | Login name |
| `key_file` | path | none | Private key for publickey auth |
| `agent_auth` | bool | true | Use ssh-agent (`SSH_AUTH_SOCK`) when available |
| `password_env` | string | none | Name of the env var holding the password (read at connect time) |
| `password_command` | string | none | Command that prints the password on stdout (e.g. a keychain lookup); used only when `password_env` is empty |
| `known_hosts` | path | `~/.ssh/known_hosts` | Host-key verification file |
| `host_key_policy` | string | `strict` | `strict` (must match known_hosts), `accept-new` (record an unknown key once, still reject a CHANGED key), `insecure` (no verification — throwaway hosts only) |
| `term` | string | `xterm-256color` | TERM requested for the remote pty |
| `init_timeout_seconds` | int | 30 | Per-step `expect` wait during the login recipe |
| `init` | list | none | Login recipe: expect/send steps run ONCE per connection (see below) |

Each `init` step:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `expect` | regex | (required) | RE2 pattern awaited in session output |
| `send` | string | empty (pure drain) | Bytes sent on match; `${password}`, `${user}`, `${host}`, `${port}` substituted, `\n` `\r` `\t` `\\` decoded |
| `timeout_seconds` | int | `init_timeout_seconds` | Bound on this step's `expect` wait |
| `optional` | bool | false | Continue when `expect` never appears instead of failing the connect |

**Worked example — global segfault.net setup** (a press-key → 60 s wait gate;
this recipe is Goa's live integration-test target). Add this to
`~/.goa/config.yaml`:

```yaml
# ~/.goa/config.yaml
tools:
  ssh:
    hosts:
      - id: segfault
        host: segfault.net
        user: root
        # segfault.net's password is documented as public, so this
        # self-contained command is suitable for this host only:
        password_command: "printf %s segfault"
        # For a private host, use a secret environment variable instead:
        # password_env: SEGFAULT_SSH_PASSWORD
        # Export it in Goa's environment before starting Goa:
        # export SEGFAULT_SSH_PASSWORD='...'
        host_key_policy: accept-new           # throwaway host: record key once, still reject a changed one
        init:
          - expect: "Press ENTER to continue\\.\\.\\."
            send: "\\n"
          - expect: "Press ENTER to continue\\.\\.\\."
            send: "\\n"
            optional: true                    # some runs ask twice
          - expect: "Continuing in \\d+ sec"
            optional: true                    # confirms the countdown started
          - expect: "Continuing in 1 sec"
            timeout_seconds: 100              # outlast the 60 s countdown
```

With that entry the agent never needs to repeat the recipe. After restarting
Goa, verify configuration, connect, prove session reuse, and clean up:

```json
{"action":"sessions"}
{"action":"connect","host_id":"segfault"}
{"action":"run","host_id":"segfault","command":"hostname && id","timeout":60}
{"action":"close","host_id":"segfault"}
```

The `run` result must say `Session: reused`, because `connect` already paid the
login gate. The first connection takes over a minute; do not abort and restart
it. A skill may instead pass the recipe inline as `init` on the first connection,
but the `tools.ssh.hosts` entry is still mandatory — see "Authoring an ssh_bash
skill" in SKILLS.

### Idle Summarize After a Stop

`context_compression.idle_summarize` runs the explicit `/compact:summarize`
path once after a completed turn remains idle. The default delay is 240
seconds, and the default minimum projected context occupancy is 10%. Set
`delay_seconds: 0` to disable the feature, or `trigger_percent: 0` to permit
any non-empty history.

Both settings can be overridden independently for a configured model:

```yaml
context_compression:
  per_model:
    my-model-id:                 # Must match models[].id
      idle_summarize:
        trigger_percent: 25
        delay_seconds: 60
```

Absent per-model fields inherit the global values. Explicit
`delay_seconds: 0` disables idle summarization only for that model; explicit
`trigger_percent: 0` means any non-empty history, not inheritance. Compression
enablement is still resolved per model and gates the timer. The same settings
are available under `/config → Compression → Per-model overrides`,
including **inherit (clear)** choices, or through `/config:set`:

```text
/config:set context_compression.per_model.my-model-id.idle_summarize.trigger_percent 25
/config:set context_compression.per_model.my-model-id.idle_summarize.delay_seconds 0
```

Starting an exchange, stopping the agent, or clearing/restoring history
cancels and invalidates pending work. Completion does not rearm until a later
exchange stops. A new exchange cancels an in-flight summarize and waits for the
provider to unwind before appending history. A completed checkpoint advances
the provider cache generation, so the next request uses the compressed context
under a fresh cache identity.

### Per-Model Thinking-Level Remap (`thinking_level_native_map`)

`thinking_level` is strict-canonical: it accepts only Goa's six levels
(`off | minimal | low | medium | high | xhigh`). Provider-native values such as
`max` are rejected at validation. When a model expects a native value outside
the canonical set — always-thinking or level-restricted models like opencode's
`x-preview-f-free` (which accepts only `low | high | max` and HTTP-400s on
anything else) — remap per model with `thinking_level_native_map`:

```yaml
models:
- id: x-preview-f-free
  provider: opencode
  model: x-preview-f-free
  thinking_level: xhigh            # canonical level you pick in the UI
  thinking_level_native_map:       # what actually goes on the wire
    xhigh: max                     # xhigh -> "max" (the value the model accepts)
```

Each entry maps one canonical level (key) to the provider-native string sent on
the wire (value). The merge is **per key**: a listed level overrides the
corresponding entry of the built-in variant profile's map (e.g. kimi-code maps
every level to `max`; listing `high: high` sends `high` for that level), while
levels you do not list keep the profile's mapping. Profiles without a map
(e.g. opencode) get the listed entries verbatim. With no map, the canonical
level is sent unchanged.

When you add a custom model through the TUI (`/model add` or the `/config`
model manager), Goa auto-creates this entry seeded with the model's current
effective mapping (or the identity map when the profile defines none), so the
knob is visible and you only edit the values the model actually accepts.

## Orchestrator and named templates

An orchestration run uses one of three topologies:

- **`hub`** — drives the request-receiving coordinator role (`entry_role`:
  template `entry_role` → `orchestrator.defaults.entry_role` → `"orchestrator"`,
  resolved via `ResolveEntryRole`) in one persistent conversation with
  `delegate`/`rework` and `ask_user` tools, read-only default tools, and the
  six-stage hub workflow + `STATUS:` handoff contract. Falls back to fanout over
  managed roles when the resolved coordinator role is absent from `roles`.
- **`fanout`** — runs every *managed* role (every role other than the reserved
  `orchestrator` role and coordinator role) once in parallel against the objective.
- **`pipeline`** — runs managed roles sequentially in **lexicographically sorted
  role-name order** (not YAML or map insertion order), feeding each role's last
  message plus the original objective to the next stage. For non-hub topologies
  the coordinator role is fixed to `"orchestrator"` (`entry_role` selects the hub
  coordinator only).

Legacy `orchestrator.roles` merges per role name across layers. `orchestrator.roles`
are only used by **legacy** runs (picker choice `Legacy roles / active model`, or
noninteractive new runs with no explicit template and no `default_template`). When
a legacy run finds `orchestrator.roles` empty and `active_model` set, Goa synthesizes
`orchestrator`, `coder`, and `reviewer` roles on `active_model` and flashes a notice.

### Layer merge rules for `orchestrator`

Orchestrator file layers merge via `Config.DeepMerge` → `mergeOrchestrator`
(`config/config_merge.go`):

| Key | Merge rule across cascade layers |
|---|---|
| `roles` | Per role name: higher layer overrides individual role entries (a role entry from a higher layer replaces that role's whole struct in the map). |
| `templates` | **Per template ID, whole-template replacement**: a higher layer defining `templates.<id>` replaces the entire template (its `topology` and all its `roles`) for that `<id>`; other template IDs are preserved. Role maps *inside* a template are not deep-merged across layers. |
| `default_template` | Adopted from a higher layer only when **non-empty**. `default_template: ""` in project/local YAML does **not** clear an inherited home default — clear it on the layer that set it (or use `/config → Orchestrator → Templates → Default template → (none)` and clear higher-layer overrides). |
| `pool.max_total_agents` | Non-zero value overrides inherited value. Embedded default `8`. Pool logic treats `0` as unlimited, but merge ignores `0`, so `0` in a higher layer keeps the inherited non-zero cap. |
| `pool.max_agents_per_model` | Merged per model key when non-nil in the higher layer (each cap must be `>= 1`). |
| `defaults.topology`, `defaults.entry_role`, `defaults.run_timeout`, `defaults.activity_timeout` | Non-empty value overrides inherited value. Embedded defaults: `topology: hub`, `entry_role` unset (resolves to `orchestrator`), `run_timeout: "10m"` (`1h` fallback if empty/unparseable/non-positive), `activity_timeout` unset (`2m` fallback if empty/unparseable/non-positive). |
| `defaults.idle_summarize_seconds` | `*int` pointer merged by deep copy: non-nil value in a higher layer overrides inherited value **including explicit `0`** (`0` disables orchestration idle summarize; unlike `*string` timeouts, `0` is meaningful here). Unset (`nil`) leaves inherited value, then falls back to explicit `context_compression.idle_summarize.delay_seconds` or `300` at run time. Must be `>= 0` (negative fails `Config.Validate()`). |
| `retention` | **Not merged from YAML layers**: `mergeOrchestrator` does not copy `Retention`, so YAML `retention:` keys are ignored on load and `/config:reload`. Embedded defaults (`enabled: true, days: 7`) always load. `/config → Orchestrator → Retention` updates the running session's `cfg.Orchestrator.Retention` (and writes home YAML), but restart or `/config:reload` reverts it to `true/7`. When enabled with `days > 0`, cleanup deletes finished runs whose `UpdatedAt` is older than `days` at startup and every hour. |

**Pool limits, retention, and run/activity timeouts are global `orchestrator`
settings, never template-scoped.** A template carries `topology`, optional
`entry_role` (its run `defaults.entry_role`), and `roles` (global
`idle_summarize_seconds` also applies to every role in the run — see below).

### Template IDs, role bindings, and validation

- **Template IDs**: map keys under `orchestrator.templates` validated by
  `config.ValidateOrchestratorTemplateID` (shared by YAML `Config.Validate()`,
  draft/wizard saves, and `/orchestrate` command parsing):
  - **1–64 runes** (Unicode code points, not bytes).
  - **No leading or trailing whitespace** (`strings.TrimSpace(id) == id`).
  - **First rune is a Unicode letter or digit** (`unicode.IsLetter` / `unicode.IsDigit`).
  - **Remaining runes** must be a Unicode letter, Unicode digit, ASCII space
    (`' '`), `.`, `_`, or `-`. Only plain ASCII space is allowed internally —
    tabs and other Unicode whitespace are rejected.
  - **Case-sensitive** as map keys (`My orchestrator` and `my orchestrator` are
    distinct IDs; there is no canonical case folding for template IDs — unlike
    role names, which are canonicalized to lowercase).
  - Valid examples: `default`, `review-hub`, `build_review.v2`, `My orchestrator`,
    `Équipe QA`, `2nd pass`. Quote YAML keys containing spaces (`"My orchestrator":`)
    or write them bare (`My orchestrator:` — both are valid YAML mapping keys).
  - Rejected: empty or >64-rune strings, leading/trailing spaces, leading `.` or
    `-` or space, tabs, and any other punctuation (`:`, `/`, `\`, `=`, `,`, `$`,
    etc.). On the command line `,` also starts the trailing `key=value` option
    list after the ID.
- **`default_template`**: optional; when non-empty it must name an ID present in
  effective templates (`orchestrator.templates` plus built-in `"default"` unless
  user-overridden — so `default_template: "default"` is valid). It is used as the
  default for noninteractive new runs without an explicit template and is marked
  `(default)` + initially highlighted in the interactive picker (when unset,
  built-in `"default"` is initially highlighted).
- **Role names**: case-insensitive, canonicalized to lowercase at config
  validation/runtime boundaries (`CanonicalOrchestratorRoleName`,
  `NormalizeOrchestratorRoles`). Defining two keys that differ only in case (e.g.
  `Executor` and `executor`) is rejected as a duplicate role error. Non-empty,
  trimmed, no whitespace or control characters, and none of `:`, `/`, `\`.
  Templates are validated after normalization too, so capitalized roles like
  `Orchestrator`/`Executor` run proper hub coordination rather than falling back
  to fanout.
- **Required bindings in templates**:
  - `model` must be non-empty and either name a `models[].id` in the configured
    catalog OR be the sentinel `"main"` (`config.ModelMain`). Other than `main`,
    `model` is never filled from `active_model` during template resolution.
  - For non-`main` models, `provider` must be set, exist in configured providers,
    and match the model's provider (`models[].provider`) when the model declares
    one. For `model: main`, `provider` is optional: when set it must exist in
    `providers:`; when omitted it resolves at run start to the catalog provider
    of `active_model` (`models[active_model].provider`) or else `active_provider`.
    `model: main` resolves to `active_model` on a **cloned** run configuration
    only — it never rewrites `active_model`, `active_provider`, or persisted
    template roles, is skipped by startup dangling-model healing and
    `ClearModelReferences`, and fails with an explicit error if `active_model` is
    empty. Provider+model are always selected together on a single
    `Model & provider` row in both global and template role detail (no separate
    free-text `Provider` row). The `Role model (<name>):` picker offers
    `main (same as default — active session model)` first, then configured
    catalog models (provider resolved from `models[].provider`), then
    `— other model —` (browse a provider's model list or enter a model string).
    Every choice passes `resolveCatalogRoleModel`, which requires `main` or a
    `models[].id` present in `models:`: an unconfigured model ID flashes an
    error (`Model "..." is not configured. Add it under /config → Models first;
    role was not changed.`) and leaves the role unchanged. Role editors never
    auto-add unknown models to `models:`.
  - `fanout` and `pipeline` templates must define at least one role other than
    `orchestrator`.
  - `topology` on a template is required and must be lowercase `hub`, `fanout`, or
    `pipeline`.
- **Built-in `default` template**: `BuiltinOrchestratorTemplate()` is a hub
  template with `entry_role: "orchestrator"` and three roles (`orchestrator`,
  `executor`, `reviewer`), each `model: main` with its own adapted role `prompt`
  (coordinator delegates to executor then reviewer, loops via rework on
  `STATUS: ISSUES`, reports only verified completion or `STATUS: BLOCKED`;
  executor implements, runs checks, reports exact files/commands; reviewer
  inspects read-only and reports `STATUS: PASS`/`APPROVE` or `STATUS: ISSUES`/
  `CHANGES_REQUESTED`) and reviewer `allowed_tools` restricted to
  `[read, grep, glob, search, lsp, smartsearch, webfetch]`. It is included in
  `EffectiveOrchestratorTemplates` (deep-cloned; `oCfg.Templates` is never
  mutated) unless the user defines `orchestrator.templates.default`, which
  overrides it. Built-in `default` is non-deletable in pickers until user-owned;
  deleting a user `default` override restores the built-in.
- **Optional role fields**: `thinking_level` (`off`, `minimal`, `low`, `medium`,
  `high`, `xhigh`, or omitted/`""` to inherit `models[].thinking_level` then
  `thinking_levels.default`); `allowed_tools` (tool allowlist — see coordinator
  default tools below); `context_window` and `max_tokens` (`>= 0`, `0` = default);
  `prompt` (inline role instructions — "a role = a prompt" — honored for **both
  coordinator and specialist roles**).
- **Role prompt presets (UI)**: choosing `Instructions / prompt` on global role
  detail (`/config → Orchestrator → Roles` → role) or template role detail — or
  reaching the prompt step of an add-role flow — opens `Role prompt (<role>):`
  (`pickRolePromptPreset` in `core/commands/orchestrator_role_presets.go`).
  It offers three prepopulated presets rendered for the **actual role name**
  (`{{.Role}}`) followed by prompt-management choices:
  - `orchestration` (preset key `orchestrator`): coordinator workflow ownership
    (intake/plan, delegate implementation to `executor` or matching specialist,
    send to `reviewer`, bounded rework on `STATUS: ISSUES`, verified synthesis
    or `STATUS: BLOCKED`) combined with the built-in default orchestrator role
    prompt (`{{.BasePrompt}}` from `BuiltinOrchestratorTemplate().Roles["orchestrator"].Prompt`).
  - `reviewer` (preset key `reviewer`): independent read-only review, built-in
    default reviewer prompt (`BasePrompt`), the `When reviewing:` checklist
    section extracted from the embedded `reviewer` mode body
    (`prompts.LoadModeBody("reviewer")`), and explicit mapping to `STATUS: PASS`
    (`APPROVE`) vs `STATUS: ISSUES` (`CHANGES_REQUESTED`).
  - `executor` (preset key `executor`): implementation specialist, built-in
    default executor prompt (`BasePrompt`), and an adapted coding posture from
    the embedded `coding-posture` mode (`Priority:` section via
    `prompts.LoadModeBody("coding-posture")`) with instructions to pick and
    briefly report the risk posture in `Summary` rather than pausing for
    interactive confirmation.
  - Management options after the presets: `Keep current prompt` (shown only
    when the current prompt is non-empty; emits current text unchanged),
    `Custom prompt…` (opens `Custom role prompt (<role>):` input seeded from
    the current prompt or the role's default preset — executor preset when
    the role name has no default preset), and `(no extra prompt)` (sets inline
    `role.prompt` to `""` so the built-in role focus and workflow prompt apply
    without extra instructions).
  - Preset templates are embedded at `prompts/orchestrate/preset_<key>.md`
    (`preset_orchestrator.md`, `preset_reviewer.md`, `preset_executor.md`) and
    can be overridden by `<prompts.dir>/orchestrate/preset_<key>.md` when
    `prompts.dir` is set (`LoadOrchestratePrompt`). Reused `coding-posture` and
    `reviewer` mode sections intentionally come from **embedded defaults only**
    (`prompts.LoadModeBody`) so preset output stays deterministic.
  - Choosing a preset stores its rendered string into inline `role.prompt` —
    it becomes ordinary inline prompt text (no live preset reference), so the
    **Role prompt precedence** rules below apply unchanged. When a preset is
    chosen during an add-role flow (`presetKey != ""`) and `allowed_tools` is
    still empty, `rolePresetSuggestedTools` fills built-in read-only reviewer
    `allowed_tools` for the `reviewer` preset and leaves `nil` (pool defaults)
    for `orchestrator`/`executor`. Initial highlight in the preset selector:
    exact match to a rendered preset → that preset; otherwise non-empty
    current prompt → `Keep current prompt`; empty current prompt →
    `defaultPresetKeyForRole` (`orchestrator`/`coordinator`/`lead` →
    `orchestrator`, `reviewer`/`review` → `reviewer`,
    `executor`/`coder`/`developer` → `executor`) or `Custom prompt…` when the
    role name has no default preset.
- **Role prompt precedence**: inline `role.prompt` (non-empty) wins over the role
  prompt file `<promptDir>/orchestrate/roles/<role>.md` (`promptDir` =
  `prompts.dir` if non-empty, else `<project>/.goa/prompts`; `<role>` is the
  canonical lowercase role name; `..` or path separators rejected). When
  neither is set, `roleInstructions` is empty:
  - **Coordinator** (`orchestratorSystemPrompt`): system prompt renders
    `orchestrate/hub_orchestrator.md` (workflow stages, `STATUS:` handoff
    contract, tool rules, specialist roster `{{.Roles}}`) with the resolved role
    instructions in `{{.Instructions}}` — and appends instructions explicitly if
    a user's `hub_orchestrator.md` override omits `{{.Instructions}}` — followed
    by base context (`<tool_usage>`, `<project_context>` from `AGENTS.md` /
    context files, `<workspace_scope>`). Computed once at agent creation, so the
    system prompt is byte-identical across turns.
  - **Specialists** (`specialistSystemPrompt`): system prompt renders
    `orchestrate/hub_specialist.md` with built-in role focus `defaultRoleFocus(role)`
    (`{{.RoleFocus}}`) and the handoff contract followed by `{{.Instructions}}`
    (the resolved inline/file instructions, last in the template), followed by
    base context. Coordinator `prompt` never leaks into `hub_specialist.md` and
    specialist prompts never replace the coordinator's instructions.
- **Coordinator vs specialist tool policy**: for the hub coordinator
  (`isCoordinator` true, i.e. canonical role equals `coordinatorRole()` —
  `ResolveEntryRole` for hub, `"orchestrator"` otherwise), omitted
  `allowed_tools` resolves to the read-only pool intersection (`glob`, `grep`,
  `lsp`, `read`, `read_media_file`, `search`, `smartsearch`, `webfetch` present in
  pool tools) with `ExactAllowedTools: true`, plus `delegate`, `rework`, and
  `ask_user` attached only to the coordinator handle. `bash`/`edit`/`write` are
  excluded unless explicitly listed in `allowed_tools`; a non-empty explicit
  `allowed_tools` is honored verbatim (`ExactAllowedTools` ensures an explicit
  allowlist is not widened to all pool tools). Specialists keep pool tools by
  default (`allowed_tools` empty/nil) and never receive `delegate`/`rework`.
  `delegate`'s available role list (`delegateRoles`) excludes the coordinator
  role, sorted deterministically, with role summaries from `roleDescription`
  (first line of role prompt when present).
- **Env overrides**: scalar leaves follow the `GOA_` reflection walk:
  `GOA_ORCHESTRATOR_DEFAULT_TEMPLATE`, `GOA_ORCHESTRATOR_DEFAULTS_TOPOLOGY`,
  `GOA_ORCHESTRATOR_DEFAULTS_ENTRY_ROLE`, `GOA_ORCHESTRATOR_DEFAULTS_RUN_TIMEOUT`,
  `GOA_ORCHESTRATOR_DEFAULTS_ACTIVITY_TIMEOUT`, and
  `GOA_ORCHESTRATOR_POOL_MAX_TOTAL_AGENTS`. Map fields (`orchestrator.templates`
  and `orchestrator.roles`) are **not** settable through `GOA_*` env vars.

### Startup load vs run-time/draft validation

Two stages apply different rules — do not conflate them:

1. **Config cascade load** (`Load` / `/config:reload`):
   - Unparseable YAML files are **dropped** as layers (`ignoring invalid config ...`
     warning) and the remaining layers merge onto embedded defaults.
   - Layers merge first, then env interpolation, `GOA_*` env and CLI overrides,
     migrations, and **dangling-model healing** (`sanitizeDanglingModelRefs`):
     when `models:` is non-empty, any legacy or template role `model` (other than
     `"main"`) naming an ID absent from `models:` is rebound to `active_model`
     (if in `models:`, else `models[0].id`) with a warning, and per-model pool caps
     for deleted models are dropped. `role.provider` is **not** rewritten by this
     heal, and `"main"` is skipped by both `sanitizeDanglingModelRefs` and
     `ClearModelReferences`.
   - `Config.Validate()` then runs on the merged result. It checks
     `default_template` existence in effective templates, template ID grammar,
     non-empty/lowercase `topology`, non-empty roles, duplicate case-insensitive
     role names, `idle_summarize_seconds >= 0`, `model` presence in a non-empty
     `models:` catalog (or `"main"`), `context_window`/`max_tokens >= 0`, and
     `thinking_level` vocabulary (for non-`main` models; it does not require
     template role `provider` or check provider/model match on non-`main` roles —
     `ValidateOrchestratorTemplate` checks non-`main` provider match). If
     `Validate()` fails, `LoadWithReport` starts on **embedded defaults** (plus
     env/CLI overrides, without home/project/local file layers) with
     `UsedDefaults` and `FallbackErr` set in the load report so the UI can report
     the failure and offer repair; config files on disk are left untouched until
     repaired.
 2. **Draft save / CRUD and run-time template resolution** (stricter):
    - Saving a template in `/config` or the wizard calls
      `ValidateOrchestratorTemplatesForUse` / `ValidateOrchestratorTemplate`,
      which validate non-`main` role `provider` (set, known, matching model) and
      `entry_role` binding (when non-empty, must match a role in the template
      case-insensitively) and validate the whole candidate atomically before
      writing. A failed validation or failed write leaves the live template
      unchanged.
    - Starting a template run validates the selected template (strict
      `ValidateOrchestratorTemplate` when `providers:` is non-empty; structural
      validation otherwise, still requiring non-empty `model`, valid topology,
      valid `entry_role`, and managed roles for fanout/pipeline) **before**
      resolving `model: main` to `active_model`. Unknown explicit template IDs
      fail listing sorted available IDs from effective templates. Explicit
      non-`main` role models never fall back to `active_model`; only `model: main`
      intentionally binds to the active session model on the run's cloned config.

### Selecting templates and editing them in UI

Selection uses `/orchestrate` **colon syntax** (the router splits on `:`):

- `/orchestrate:template:<id>` or `/orchestrate:new:template:<id>` or
  `/orchestrate:new:template=<id>,objective=<text>`
- Space-before-colon literal marker forms: `/orchestrate :template:<id>`,
  `/orchestrate new :template:<id>`, `/orchestrate new template:<id>`.
- Free-form IDs containing spaces work in the colon and `key=value` forms because
  the slash router only splits on `:` (and the first space before `:`):
  `/orchestrate:template:My orchestrator`,
  `/orchestrate:template:My orchestrator,topology=fanout`,
  `/orchestrate:template=My orchestrator`,
  `/orchestrate:new:template=My orchestrator,topology=pipeline`, and
  `/orchestrate::template:My orchestrator`. Avoid spaces-only subcommand forms
  like `/orchestrate new template My orchestrator` (without a `:` after
  `/orchestrate`, `splitColonHead` leaves the line unrouted by the slash router).
  Explicit subcommand `:` form `/orchestrate:new:template:My orchestrator` is also
  verified. Template argument parser `parseOrchestrateInput` additionally accepts
  bare token pairs (`[]string{"template", "My orchestrator"}` or
  `[]string{"new", "template=My orchestrator"}`) when invoked programmatically.

Interactive hosts (native TUI and WebUI) start **bare** `/orchestrate` (or
`/orchestrator`) in the **direct flow**: `Orchestration template:` picker →
`Objective` input prompt → run (no intermediate action menu). Management lives
under `/orchestrate:manage` (`Orchestrate manage:` menu: `new`, `templates`,
`roles`, `request role (entry_role)`, `resume`, `list`, `delete`, `browser`,
`steer` — all `NonDeletable` and `PreserveOrder`; `Esc` from a config page opened
from there returns to `Orchestrate manage:`). Space-only `/orchestrate manage` is
not routed by the colon-only slash router; use `/orchestrate:manage` (aliases
`/orch:manage`, `/orchestrator:manage` work too).

Tab completions under `/orchestrate` emit **only** clean `template:<id>` (or
`new:template:<id>` under `new:`) and clean subcommand values — never `::`
double colons and never `"select an orchestration template"` placeholder rows —
from effective templates (including built-in `"default"`), matched
**case-insensitively** against the typed prefix. Parser legacy forms above
remain accepted.

Completion works **across spaces inside template IDs**: typing
`/orchestrate:template:My ` keeps the completion popup open with the full
slash-line prefix (`/orchestrate:template:My `), typing `orche` narrows to
matching IDs, and `Tab` replaces the full template prefix once with
`/orchestrate:template:My orchestrator` (no duplicated `template:` fragments).
The editor adopts the whole slash line up to the cursor as the completion
prefix only when its command completer returns a candidate starting with that
whole line (case-insensitive; `completionPrefix()` in `tui/editor_completion.go`).
Because `/orchestrate` argument completions only propose `template:<id>` /
`new:template:<id>` values, objective text such as
`/orchestrate:new:objective=Fix race condition` gets no full-line match and
still uses last-word completion (`condition`).

Noninteractive invocations without picker callbacks use `default_template`
when set (checked against effective templates, so `default_template: "default"`
resolves the built-in template). Without `default_template`, they fall back to
legacy `roles` **only** when the user `orchestrator.templates` map is empty
(built-in `default` lives only in effective templates and is not auto-chosen
noninteractively — set `default_template: "default"` to select it), and fail
explicitly listing sorted user template IDs when user `orchestrator.templates`
is non-empty without `default_template`. `goa --orchestrate <run-id>` only
**resumes** a persisted run headless.

Manage templates in `/config → Orchestrator → Templates` (`Orchestrator
templates:` list), in `/orchestrate:manage` (`templates` / `roles` / `entry_role`),
or via `+` / `+ New template` in the `/orchestrate` picker. Template lists and
the `/orchestrate` template picker support `+`/`-` when the search filter is
empty; template detail pages expose an explicit `Delete template` row for
user-owned templates and mark all their rows `NonDeletable`:

- `+` (or `+ New template`) opens the creation wizard (roles-first — below).
- `-` or `Delete` on a user template row asks `Delete template <id>?` (default
  `no`). Confirming deletes via `deleteOrchestratorTemplateByID` (or list delete
  helper in `/config`), which atomically clears `default_template` in the same
  write when deleting the default template, and reopens the picker/list (in
  `/config`, list-page deletes re-render the list directly so `Esc` still
  returns to `Orchestrator settings:`).
- Non-deletable rows (`NonDeletable: true`) — `Legacy roles / active model`,
  `+ New template`, `Default template`, built-in non-overridden `default`,
  template detail action/role rows, `Default template:` selector rows, and
  `/orchestrate:manage` rows — consume `-` and `Delete` without emitting or
  closing. When no row is deletable, the Selector footer hides the `- delete`
  hint.

Template list, detail, `Default template:`, and `customized` wizard:

- `/config → Orchestrator → Templates` opens `Orchestrator templates:` with
  effective template IDs in lexicographic order (`PreserveOrder: true`): current
  `default_template` is labelled `<id> (default)`, built-in non-overridden
  `default` is labelled `default (built-in)` and is `NonDeletable: true` (when
  `default_template` is also `"default"` and still non-overridden, the label
  becomes `default (default) (built-in)`). Descriptions
  show `<topology> · <N> role(s)`. Action rows `+ New template` and
  `Default template` (description = current default or `(none)`) are
  `NonDeletable: true`.
- Selecting `Default template` on that list calls `m.open(m.openOrchestratorDefaultTemplate)`
  and opens `Default template:`:
  - Rows (all `NonDeletable: true`, in order): every effective template ID sorted
    lexicographically, then **`customized`**, then **`(none)`**. Current row is
    `default_template` when present in effective templates, otherwise `(none)`.
  - Selecting an existing ID or `(none)` calls `setDefaultOrchestratorTemplateByID`
    (one validated home-config write setting or clearing `default_template`),
    flashes on success, and calls `m.back()` (returns to `Orchestrator templates:`
    when opened from the list). On failure it flashes and reopens `Default template:`.
  - Selecting `customized` (`:customized`) opens the **customized model wizard**
    (`m.openDefaultModelsWizard()` in `core/commands/orchestrator_default_models_wizard.go`)
    without pushing an extra history entry.
- **Customized model wizard (`Default template` → `customized`)**:
  - **Base template**: uses `orchestrator.default_template` when non-empty and
    present in effective templates, otherwise built-in `default` (`<baseID>`).
    It edits a deep-copied `templateDraft` of that template and **never** changes
    `active_model` or `active_provider`.
  - **Bindings page** `Customize models (<baseID>):` lists roles sorted by name
    (`Value` `role:<name>`) with description `<binding> · <level>` (`level` is
    `thinking_level` or `default` when empty), all `NonDeletable: true`, followed
    by:
    - `same as default for all roles` — sets every draft role's `Model` to `main`
      and clears its `Provider` override (`""`) in the draft, then re-renders.
    - `Review & save…` — opens the review page.
    - `Cancel` — discards the draft and returns to `Default template:` (Esc does
      the same; `m.history` is left unchanged so `Esc` on `Default template:`
      still backs out to its original caller).
  - **Per-role edit**: choosing a role opens `Role model (<name>):` (atomic model
    picker above) then `Role thinking level (<name>):` (`(inherit)` or `off`…
    `xhigh`). Model, provider, and thinking level are committed to the draft
    role **together only after both steps succeed** and the thinking value is
    validated (`inheritClearValue` or `internal.IsValidThinkingLevel`). Cancelling
    either step returns to `Customize models (<baseID>):` with that role unchanged.
  - **Review page** `Review & save models (<baseID>):` has a **multiline title**
    listing `  <role>: <binding> · <level>` for every role in sorted order and
    five options:
    1. `Save as <baseID> user override & set default` — saves under `<baseID>` in
       `orchestrator.templates` and sets `default_template` to `<baseID>` (for
       built-in `default` this writes the user override `templates.default`).
    2. `Save as new template & set default` — prompts `Template ID:` and saves
       under a new ID with `default_template` set to it.
    3. `Save as new template only` — prompts `Template ID:` and saves under a new
       ID keeping current `default_template` unchanged.
    4. `Back to bindings` — returns to `Customize models (<baseID>):`.
    5. `Cancel` (or Esc) — returns to `Default template:` without saving.
  - **New-ID validation** on targets 2 and 3 trims input and requires both
    `ValidateOrchestratorTemplateID(id)` and non-existence in
    `EffectiveOrchestratorTemplates` (so an ID already configured in another
    layer is rejected too — unlike `promptNewID` in the full template wizard,
    which checks `oCfg.Templates`). Invalid input flashes
    `Invalid template ID: <err>` and re-prompts with the typed text; cancelling
    the input returns to `Review & save models (<baseID>):`.
  - **Single-write persistence and failure handling**: each save goes through
    `saveOrchestratorTemplateDraft` — one validated `orchestrator` home-config
    write (`ValidateOrchestratorTemplateID`, `ValidateOrchestratorTemplatesForUse`,
    catalog model check) with in-memory `ctx.Config.Orchestrator` updated only
    after the write succeeds. On error it flashes `Cannot save template: <err>`
    and stays on the review page so you can retry. If a higher-precedence project
    or local layer still overrides the template/default after cascade reload, it
    flashes a warning (`...but a higher-precedence project/local layer overrides
    it.`) and returns to `Default template:`. On clean success it flashes
    (`Template "<id>" saved and set as default template.` or `Template "<id>" saved.`)
    and returns via `m.back()` (to `Orchestrator templates:`) when history is
    non-empty, or opens `Default template:` otherwise.

Template detail and draft editor facts:

- Template detail (`Template <id>:`, opened by selecting an ID on
  `Orchestrator templates:`) rows are all `NonDeletable: true`:
  - `Edit template` — opens the draft editor hub directly (for built-in
    non-overridden `default` this row is labelled `Create user override in
    editor`, and saving creates `orchestrator.templates.default` in home
    config; deleting that user override later restores the built-in).
  - `Set as default template` or `Clear default template` — toggles
    `default_template` directly via `toggleTemplateDefaultFromDetail` (one
    validated write) and reopens detail.
  - `Delete template` — only on user-owned templates; opens confirmation, and
    confirmed deletion atomically clears `default_template` when deleting the
    default.
  - `Topology` — opens `Template topology (<id>):` (`hub`/`fanout`/`pipeline`) and
    persists via `saveOrchestratorTemplateDraft` on change.
  - `Request role (entry_role)` — flashes configured and effective request role
    (informational on the detail page; edit per-template `entry_role` in the
    draft editor hub `Edit template`).
  - `Role: <name>` — informational summary rows (flash full role details).
- **Roles-first creation flow** (`launchTemplateEditor` with `d == nil`, shared by
  `/config → Orchestrator → Templates` `+`/`+ New template` and `/orchestrate`
  picker `+`/`+ New template`):
  1. `Template ID:` input — input is trimmed and validated by
     `checkNewTemplateID` (`ValidateOrchestratorTemplateID` plus
     non-existence in `orchestrator.templates` user map). Invalid input flashes
     `Invalid template ID: <err>` and re-prompts. Cancelling discards the draft.
  2. `Template roles (<draftID>):` roles list **immediately** (before topology)
     with action row label `Continue`.
  3. Choosing `Continue` opens `Template topology:` (`hub`, `fanout`, `pipeline`)
     — preselected from draft topology or `defaults.topology` — then the draft
     hub `New template <draftID>:`. Esc on topology cancels the draft.
  - Choosing `Edit template` on an existing template skips steps 1–3 and opens
    the draft hub `Edit template <id>:` directly on a deep-copied draft.
- **Draft hub** (`New template <id>:` / `Edit template <id>:`, all rows
  `NonDeletable: true`): `Topology`, `Request role (entry_role)` (picker
  `Template request role (<id>):` with `auto (template default / orchestrator)`
  plus sorted draft role names and `orchestrator`; per-template `entry_role`
  overrides `orchestrator.defaults.entry_role`, which is itself editable in
  `/config → Orchestrator → Request role (entry_role)`), `Roles` (description
  `rolesHubSummary`: `N role(s): ...` or `0 roles — add from known roles on the
  Roles list`), `Default template` (opens `Default template on save:` with
  `Keep current default` / `Set as default template` / `Clear default
  template`), `Save template`, and `Cancel`. Hub `Roles` row opens the roles
  list with `Done` (returns to hub). `Save template` validates and writes once
  via `saveOrchestratorTemplateDraft`; `Cancel` discards all draft changes.
- **Template roles list and known-role dropdown**
  (`core/commands/orchestrator_template_role_list.go`):
  - Page `Template roles (<draftID>):` lists draft role names in sorted order as
    `role:<name>` rows (`Label` = role name, `Description` = role binding +
    thinking + prompt summary via `formatRoleSummary` and `promptSummary` —
    `promptSummary` trims and replaces newlines with spaces and truncates to
    80 chars, or returns `(none)` when empty), with `Editable: true` and `NonDeletable: false`
    (deletable in draft). Appended rows `+ Add role` (`Value` `__add__`) and
    `Continue`/`Done` (`Value` `:done`) are `NonDeletable: true`. Draft role
    rows leave `CompactDescription` empty so prompt summaries are never
    swapped out on wide terminals.
  - With an empty search filter, list hotkeys follow standard `Selector`
    semantics (`tui/selector.go`):
    - `+` (or choosing `+ Add role`) opens the **known-role dropdown**
      `Add role (<draftID>):` (`pickKnownRoleToAdd`).
    - `-` or `Delete` on a role row emits `__delete__role:<name>` and removes
      that role from `draft.Roles` **immediately, with no confirmation dialog
      and zero config writes**, moves highlight to the neighbor role (or none
      if the list is now empty), and clears `draft.EntryRole` if it matched the
      removed role case-insensitively (`removeDraftRole`).
    - `e` (on `Editable` role rows) or `Enter` opens `Role <name>:` draft role
      detail (`showRoleEditorWithBack`). All role detail rows are
      `NonDeletable: true` (so `-` is ignored there): `Model & provider`,
      `Thinking level`, `Instructions / prompt` (opens the `Role prompt (<role>):`
      preset picker), `Allowed tools`, `Context window`, `Max tokens`,
      `Remove role` (confirmed via `Remove role <name> from draft?` default
      `no`, then applies `removeDraftRole`), and `Back to roles list`. Esc
      returns to the roles list with the role re-highlighted.
  - **Known-role dropdown** `Add role (<draftID>):` options (in order, all
    `PreserveOrder` and `NonDeletable`):
    1. **Built-in known roles** `orchestrator`, `reviewer`, `executor` (in that
       preset order) — each omitted if its canonical name is already in
       `draft.Roles`. `Label` is the role key and `Description` previews the
       associated rendered preset prompt (`promptSummary` of
       `RenderRolePromptPreset` for that key).
    2. **Configured global roles** from `orchestrator.roles` (sorted) — each
       omitted if its canonical name is already in `draft.Roles`. `Label` is
       the global role name, `Value` is `:global:<name>`, description is
       `<binding> · <prompt summary>`.
    3. `Custom role name…` (`Value` `:custom`).
  - **Add sub-steps** buffer a `pending config.OrchestratorRole` and run
    `model` (`Role model (<name>):` atomic picker, prefilled) → `thinking level`
    (`Role thinking level (<name>):`) → `prompt` (`Role prompt (<role>):` preset
    picker). Only when all three succeed is the role written to
    `draft.Roles[name]`; cancelling at **any** sub-step returns to
    `Template roles (<draftID>):` with no partial role added and zero writes.
    Seeds per choice:
    - Built-in known role: `Model: main` and `Prompt` = its rendered preset.
    - Global role: copies model/provider/thinking_level/prompt/allowed_tools/
      context_window/max_tokens from the global role (substituting `main` for
      empty model, and the matching preset prompt when its inline prompt is
      blank and the name matches a default preset).
    - `Custom role name…`: prompts `Role name:` first, validated with
      `checkNewRoleName` (`ValidateOrchestratorRoleName` — non-empty, trimmed,
      no whitespace/control chars or `:`, `/`, `\` — plus case-insensitive
      duplicate check against `draft.Roles`), stored canonical lowercase,
      `Model: main`, and then runs the same model → thinking → prompt steps.
  - Global role add (`— add role —` or `+` on `Orchestrator roles:`) still asks
    `Role name:` first (validated by `ValidateOrchestratorRoleName`, raw input
    not trimmed first so leading/trailing whitespace is rejected, canonical
    duplicate check against existing roles) → model (`main` default) → thinking
    → `Role prompt (<name>):` preset picker, and saves `orchestrator.roles` once
    at the end (cancel at any step writes nothing). Unlike draft roles, global
    role detail has no `Context window` or `Max tokens` rows — only `Model &
    provider`, `Thinking level`, `Instructions / prompt`, `Allowed tools`, and
    `Remove role` (confirmed).

Template draft editor and `/orchestrate` `+ New template` share the same draft
editor, known-role dropdown, preset picker, and atomic provider+model picker.
UI template writes go to **home config** (`~/.goa/config.yaml`, or
`$GOA_HOME/.goa/config.yaml` when `GOA_HOME` is set) on explicit `Save template`
confirmation and update the live session config. Higher-precedence project or
local layers still override home values — when an override survives reload,
the UI warns and shows the effective value. Hand-edited YAML files (such as
`orchestrator.defaults.idle_summarize_seconds`) require **restarting Goa** (or
`/config:reload` to reload the config cascade) to apply (`/reload` reloads
skills and context files only).

### Idle summarize while models wait (provider cache TTL guard)

Orchestration roles (the hub coordinator waiting between turns or on `ask_user`
and specialist models sitting idle between delegations) can summarize their
context after sitting idle past `X` seconds so they do not pay a silent provider
prompt-cache miss when they next wake up.

- Setting: `orchestrator.defaults.idle_summarize_seconds` (`*int`, YAML only;
  not in `/config` menu or `config:set`).
  - Non-nil value in effective config wins — **`0` explicitly disables**
    orchestration idle summarize even when global idle summarize is enabled.
  - When unset (`nil`), an explicit non-nil global
    `context_compression.idle_summarize.delay_seconds` is honored.
  - Otherwise the default is **300 seconds (5 minutes)**.
- Validation requires `idle_summarize_seconds >= 0`.
- Trigger condition: orchestration idle summarize sets `TriggerPercent: 0` so
  **any non-empty history** summarizes on idle regardless of context occupancy
  (the 240s/10% sub-agent compression inheritance does not apply). With
  `TriggerPercent <= 0` the `maxTokens <= 0` guard is bypassed, so models with
  unknown context windows also summarize. Non-orchestration `AgentPool` callers
  pass nil `AgentConfig.IdleSummarize` and keep their inherited behavior.
- Safety: the timer is armed only after a completed turn and cancelled on the
  next turn start (serialized via activity mutex). Compaction goes through normal
  history compaction (`landCheckpoint`) which bumps `cacheGeneration`, rotating
  `SessionID` and `CacheSeqID` on the next turn (append-only contract preserved).
- Every agent stream and remote compaction also stamps a non-empty `SessionID`
  (defaulting to `CacheSeqID` when empty), so OpenCode providers always receive a
  non-empty `x-opencode-session` header (`applyOpenCodeHeaders`/`AuthHook`),
  avoiding `MissingSessionID` errors on `opencode-go`. Stable across append-only
  turns, distinct per agent, rotated on non-append history rewrites.
- Failure reporting: failed agent turns emit finish markers with their reason
  (`■ <role> crashed: <reason>`), and `runDelegateTurn` records
  `DELEGATION FAILED (<err>): <err>` on the failed agent so the coordinator's next
  synthesis prompt sees that the delegation failed instead of silently dropping
  it. User-cancelled turns emit `outcome: "cancelled"` (`■ <role> cancelled`),
  mark status `AgentCancelled` (`cancelled`), do not record `DELEGATION FAILED`,
  and return `context.Canceled` so the hub does not resume after user stop.

Every new run writes provenance and a deep copy of its resolved roles + topology
into `run_started.payload.resolved_config` (`snapshot_version: 1`, `config_digest`
SHA-256, `config_source: template|legacy`, `template` ID for template runs) before
starting any agent turn; the `templates` catalog and `default_template` are omitted
from `resolved_config` and credentials are never stored there. Both
`/orchestrate:resume:id=<run-id>` and `goa --orchestrate <run-id>` restore from that
snapshot, so later template edits or deletion do not change a resumed run. Old
logs without snapshot data use current global roles and the saved topology. Pool
limits, retention, and run/activity timeouts always come from current global
config. See [ORCHESTRATOR.md](ORCHESTRATOR.md) and `/orchestrate??` for the full
command reference.

## Image generation

`generate_image` is **on by default** and needs no configuration on a machine
that already has an image-capable provider. Three things are worth knowing,
because they are the questions users actually ask.

### The gate is provider capability, not a model list

The tool is offered when the *provider set* can serve an image. It is never
gated on the active chat model — a text-only local LLM can generate images
through a remote provider, because the chat model only writes the prompt. Four
conditions, and the closed-gate reason names whichever failed:

1. `tools.image_generation.enabled` is not false;
2. at least one configured provider is image-capable (by provider id or
   endpoint host — `docs/PROVIDERS.md` lists the six APIs and the host families);
3. that provider's credential resolves (config `api_key`, an environment key,
   or a `/login` OAuth token — the same resolution chat requests use);
4. `disabled_models` did not empty the resulting set.

### Turning it off

```yaml
tools:
  image_generation:
    enabled: false
```

or `GOA_TOOLS_IMAGE_GENERATION_ENABLED=false` for one shell.

### Changing it in the UI

`/config` → **Image generation** is the tool's own page: the switch, the live
model set, and every knob in the block above, editable in place — the same page
that `/config` → **Tools** reaches through the optional-tool list. `/tools`
prints the inventory from the live registry, so with the gate closed the tool is
absent there and the switch reads *on · blocked: <reason>* rather than *on*.

A change applies to the running session immediately: the switch registers or
unregisters the tool through the same gate the startup path uses, so nothing
restarts and no reload is needed. Values are written to the **project** file
(`.goa/config.yaml`) — the same layer the switch lives in — whichever layer the
previous value happened to come from. One section in one file is what makes a
toggle reversible; an override that resolves back to *inherit* (for example
`jail`) is written as a key **removal**, never as a null or a string, because a
string in a `*bool` field makes the file unloadable.

### The model set

In priority order:

1. **`models`** — explicit `provider/model` refs. A non-empty list **replaces**
discovery wholesale; entry 0 is the default and the order is the priority. The
agent may pass any entry as its `model` argument and nothing else.
2. **Discovery** — each provider's image route, minus `disabled_models`. For
   `openai-codex` the set is *every model configured under that provider*,
   because the account's chat model draws the image.
3. **Route default** — when nothing is listed and discovery found nothing, the
   route's own default (`gpt-image-1`, `google/gemini-3-pro-image`, …) is used
   and the result says so once.

`disabled_models` is subtracted last and always wins, so an explicit off beats
an explicit allow. Patterns are `provider/model`, `provider/*` or `provider`.
The three list fields (`models`, `disabled_models`, and a model entry's
`output_types`) are **YAML only** — the env-var walker has no slice support.

**Fallback on refusal.** The set is also the attempt order. When a provider
refuses a call *before any billable work* — a spent key (`insufficient_quota`),
a refused credential (`auth`) or a throttle (`rate_limit`) — the next model in
the set is asked, and the result names the model that refused and the one that
answered. Nothing else falls back: a content-policy refusal, a bad option or a
malformed request would be refused by another host too, and a `server`/`network`
failure may already have been billed, where a second model would pay for the
same image twice. When every allowed model refuses, the error reports the first
model's own diagnosis plus the rest of the attempt list.

### Making a model discoverable

Add `output_types: [image]` to its entry in
`internal/agentic/provider/models/model_overrides.yaml`, or to its entry in your
own config. This only affects *discovery*: it never gates the tool. The tracked
`models/api.json` catalog carries no image-output models today, so it cannot
drive discovery on its own.

### Worked example — an OpenAI-compatible image host

```yaml
providers:
  - id: myimagehost          # `api:` is optional: the endpoint host decides
    endpoint: https://images.example.com/v1
    api_key: ${IMAGEHOST_KEY}   # or leave empty and export it
models:
  - id: flux-1-dev
    provider: myimagehost
    output_types: [image]      # makes it discoverable (otherwise list it below)
tools:
  image_generation:
    models:
      - myimagehost/flux-1-dev # default (entry 0)
    output_dir: assets/generated
```

## Env Var Overrides

Environment variables use the `GOA_` prefix with `_` as path separator:

```bash
# Set active model
export GOA_ACTIVE_MODEL="gpt-4o"

# Override provider endpoint
export GOA_PROVIDERS_0_ENDPOINT="http://192.168.1.100:8080/v1/chat/completions"

# Change execution mode
export GOA_EXECUTION_MODE="confirm"
export GOA_EXECUTION_MAX_TOOL_CALLS="10"

# Enable auto-dreams
export GOA_MEMORY_DREAM_ENABLED="true"
export GOA_MEMORY_DREAM_AUTO="true"
export GOA_TUI_THEME="light"
export GOA_TUI_TRANSPARENCY_SHOW_THINKING="true"
export GOA_TUI_TRANSPARENCY_THINKING_COLLAPSED="false"

# Set API key via env (avoids plaintext in config)
export OPENAI_API_KEY="sk-..."
```

Env vars support `${VAR}` and `${VAR:-default}` interpolation in config values.

## Stall Timing (provider silence)

`execution.activity_timeout` is the **byte-idle budget** of a stream: the window
of *complete* silence — not one single byte — after which goa stops waiting. It
is deliberately long, because a **reasoning model emits nothing at all while it
thinks**. A captured z.ai request ran 80.7s of pure silence before its first
token; the earlier shipped window of 45s (with a 2-minute fallback) cut healthy
reasoning turns short. The shipped default is `2m` — still clear of the
observed 80.7s thinking window, with the event watchdog retrying dead streams
at the 1m30s mark instead of waiting out a longer budget.

That one budget is split between two guards, so they never race on it:

| Guard | Reset by | Deadline | Role |
|---|---|---|---|
| Stall warning (`execution.activity_warn_after`) | any visible event | `1m20s` (derived `2/3` of the event stall when unset) | tells the user the provider is quiet, and when the retry runs |
| **Event-stall watchdog** | mapped stream events only (text/thinking deltas, tool calls, done) | `3/4` of the byte budget = `1m30s` | **owns** the window: warns, then retries; a round that already delivered a complete answer is finalized instead of replayed |
| Byte-idle reader | *any* byte, SSE keep-alive comments (`: ping`) included | the full `2m` | backstop for a socket that delivers nothing at all |

So a completely silent stream is terminated by the watchdog (with the
warn-then-retry path, and a `stream stalled` error the retry logic understands),
never by the byte reader racing it. A stream that sends keep-alive bytes but no
*events* only the watchdog can catch.

The warning lead must land **strictly inside the event stall** — a lead between
the event stall and the byte budget could never fire. Goa refuses such a pair
at load time (per cascade layer) and when set through `/config:set`; otherwise
it derives two thirds of the event stall.

**Tuning.** Lower the values on a fast local model, raise them on a slow
reasoning model:

```yaml
execution:
  activity_timeout: "2m"        # local 7B on a fast GPU
  activity_warn_after: "45s"    # must be < 1m30s (the 2m window's event stall)

execution:
  activity_timeout: "10m"       # a slow reasoning model with long thinking phases
  activity_warn_after: ""       # let goa derive it (two thirds of the event stall)
```

A per-provider `providers[].idle_timeout` overrides the byte budget for that
provider only; the same `3/4` split applies. Both keys are editable live at
`/config` → Retry settings or with `/config:set execution.activity_timeout=…`
(the running session picks them up without a restart).

## Provider Custom Registry

Goa can fetch provider and model definitions from remote JSON URLs, enabling
team-shared configurations:

```yaml
registry_loaders:
  sources:
    - url: "https://example.com/api.json"
      bearer_token: "${REGISTRY_TOKEN}"   # optional
```

The registry endpoint should return:
```json
{
  "providers": [
    {"id": "team-openai", "endpoint": "https://proxy.example.com/v1", "api_key": "sk-..."}
  ],
  "models": [
    {"id": "gpt-4o", "provider": "team-openai", "model": "gpt-4o", "max_context_size": 128000}
  ]
}
```

## CLI Flags

All CLI flags override the corresponding config file value:

```bash
goa --model gpt-4o                 # Override active model
goa --profile planner              # Override active mode
goa --provider openai              # Override active provider
goa --endpoint http://localhost:1234/v1/chat/completions
goa --api-key sk-...               # Override provider API key
goa --temperature 0.7              # Override model temperature
goa --max-tokens 4096              # Override model max output tokens
goa --max-tool-repeat 5            # Override max identical tool calls in a turn
goa --max-tool-repeat-consecutive 2  # Override max consecutive identical tool calls
goa --max-tool-calls 10            # Override max duplicate calls in the rolling window
goa --tool-call-limit-reset-window 20  # Override rolling-window size
goa --skill-mode inline            # inline | subagent
goa --reasoning                    # Enable model reasoning
goa --thinking-level medium        # off | minimal | low | medium | high | xhigh
goa --thinking-blocks on           # Expand thinking blocks by default
goa --show-thinking                # Show main-agent thinking blocks
goa --theme light                  # dark | light
goa --compression                  # Enable context compression
goa --config ./custom.yaml         # Explicit config path (skips cascade)
goa --debug                        # Enable debug logging

goa --logfile ./goa.log            # Write agent/LLM trace logs to file
# When --logfile is set, --debug is implied and every agent output event is
# traced to the file. Useful for diagnosing hangs or missing responses.
```

## Status Modeline

By default, `tui.modeline.left` and `tui.modeline.right` are `null`. This preserves
the standard two-row footer: working directory/git and mode state on row 1, followed
by complete live statistics/activity/steering and model/team/workflow/plugin state
on row 2. No application badge or help hint is added to this default layout.

```yaml
tui:
  modeline:
    left: null
    right: null
```

Set either side to a list to customize the first footer row. Entries render in
their declared left/right order. The supported segment names are:

- `app-badge`: the Goa brand (`⬡ goa`).
- `mode-badge`: profile, active-goal markers, and autonomy mode.
- `current-file`: working directory and git branch/status.
- `token-bar`: token, cache, cost, tool, and context statistics.
- `activity`: the current agent activity label.
- `help-hint`: the `/help` command hint.

For example, this custom layout puts the path first and adds the application and
help badges:

```yaml
tui:
  modeline:
    left: [current-file, app-badge, mode-badge]
    right: [token-bar, activity, help-hint]
```

With a configured modeline, the second row retains the essential model, team,
workflow, steering, and plugin display. Token statistics and activity move to the
configured modeline instead of being duplicated on that row. Unknown or empty
entries render nothing. Use `[]` for an explicitly empty side. In YAML, an omitted
list inherits the next-lower cascade layer (the shipped null defaults when no
override exists). Under width pressure, the existing footer priority ladder drops
low-value fields first, starting with the help hint.

Compatibility: the exact six-segment default lists shipped before modeline
rendering existed were inert and may remain in generated user configs. An unchanged
copy still selects the standard two-row footer. Change or reorder the lists to opt
into the custom layout, as in the example above.

The Web UI renders the same footer cells as the terminal, so no separate Web
modeline configuration is needed.

## Runtime TUI Toggles

Some TUI settings can be changed without editing config files:

```bash
/thinking-blocks                 # Show current thinking-block state
/thinking-blocks:on              # Expand main-agent thinking blocks
/thinking-blocks:off             # Collapse main-agent thinking blocks
```

`/thinking-blocks` updates `tui.transparency.thinking_collapsed` in
`~/.goa/config.yaml` using a targeted write that preserves your other settings.

**Collapse/expand (Shift+←).** Press `Shift+←` at runtime to flip **every** tool
block between **Summary** (a compact N-line preview, the default) and **Full**
(the complete input/output). The same key also collapses/expands the goal bubble
and background task panel. The tool toggle applies for the rest of the session;
the starting mode and Summary line count come from
`tui.tools.view` and `tui.tools.preview_lines` (see [Config File Structure](#config-file-structure)).

## Tool Call Display

Each tool call renders as a single widget in the chat that progresses through
`pending → running → success/error`. The widget is created the moment a tool
call is detected — even while its arguments are still streaming from the model
— so you always see what is happening as fast as possible:

- **Header** — the tool name and its key argument (file path, command, …),
  with a status icon (`◉` pending, spinner running, `✓` success, `✗` error).
- **Body** — a uniform preview of the call's content: the **first** N lines of
  streamed input (file content, code, diff) and the **last** N lines of output
  (command stdout, search results). N is `tui.tools.preview_lines` (default 10).
- **Stats line** — a live counter (`streaming… 42 lines in · 7 lines out`)
  so long calls stay honest about how much has arrived, plus a `Shift+← to
  expand` hint when collapsed.

`Shift+←` toggles **all** tool blocks between Summary and Full for the session.
A per-widget expand (focus + `Enter`) is also available as a secondary
affordance.

### Configuration

```yaml
tui:
  tools:
    view: summary        # summary (collapsed, N-line preview) | full (everything)
    preview_lines: 10    # lines per tool block in summary mode
```

Defaults: `view: summary`, `preview_lines: 10`. The `preview_lines` value is
the single source of truth for the collapsed line count across **all** tools.

## First Run Detection

Goa detects whether it has been configured by checking for `~/.goa/config.yaml`. If missing, `Config.FirstRun` is `true` and the [Setup Wizard](SETUP.md) is launched on startup.

## Custom Configuration Files

Beyond the main config cascade, Goa supports custom user override files
in `~/.goa/` for specific subsystems:

| File | Purpose | Format |
|------|---------|--------|
| `~/.goa/spinner.json` | Custom spinner animations | `{"name": {"interval": 100, "frames": ["◜","◠"]}}` |
| `~/.goa/search_priority.json` | Custom file extension priority for search results | `{"extensions": {".go": 10, ".md": 100}}` |

**Spinner customization:** Create `~/.goa/spinner.json` with spinner definitions
in the same format as the built-in list. All spinners defined in the file are
available for selection via `/config` → Spinner. Example:

```json
{
  "customSpinner": {
    "interval": 120,
    "frames": ["▖", "▘", "▝", "▗"]
  },
  "pulse": {
    "interval": 80,
    "frames": ["█", "▓", "▒", "░", "▒", "▓"]
  }
}
```

**Search priority customization:** Create `~/.goa/search_priority.json` to
override which file types appear first in search results. Lower priority
numbers = higher display rank (shown first). The built-in defaults use:
source code (10), config files (50), data/doc files (100), media (200).
User values are merged on top of the embedded defaults.

```json
{
  "extensions": {
    ".go": 5,
    \“.rs": 5,
    ".txt": 200
  }
}
```

## Hooks

Goa runs lifecycle command hooks at four interception points. Hooks execute
with a JSON payload on stdin; a `beforeTool` hook can veto a tool call by
exiting non-zero (goa dialect) or with the Claude Code deny contract (CC
dialect). All executions are recorded in `<project>/.goa/hooks.log`.

### Goa-native hooks (`hooks.yaml`)

Configured in `~/.goa/hooks.yaml` (user) and `<project>/.goa/hooks.yaml`
(project; project hooks append after user hooks).

```yaml
hooks:
  - event: beforeTool
    command: /path/to/guard.sh
    args: []          # optional fixed args prepended to the payload
  - event: afterTool
    command: /path/to/log.sh
  - event: sessionStart
    command: /path/to/start.sh
  - event: sessionEnd
    command: /path/to/end.sh
```

Events: `beforeTool` (can veto — non-zero exit), `afterTool` (never vetoes),
`sessionStart`, `sessionEnd`. Payloads are goa-shaped
(`event`, `tool_name`, `tool_input`, `call_id`, `output`, `error`,
`session_id`, `cwd`).

### Claude Code hooks (`hooks.json` / `settings.json`)

An existing Claude Code hook config is accepted as an additional source (gap
TL4): `~/.claude/hooks.json`, `~/.claude/settings.json` (user scope) and
`<project>/.claude/hooks.json`, `<project>/.claude/settings.json` (project
scope). Both the bare event map and the `{"hooks": {...}}` settings shape are
supported; only `type: "command"` hooks run — `http`, `mcp_tool`, `prompt`,
and `agent` hooks are skipped with a warning.

Supported CC events map onto goa's points: `PreToolUse` → `beforeTool`,
`PostToolUse` → `afterTool`, `SessionStart` → `sessionStart`, `SessionEnd` →
`sessionEnd`. Tool events keep their matcher (tool name; CC literal
alternatives match case-insensitively, regex matchers use Go RE2); session
matchers are ignored. Hooks receive CC-shaped stdin (`hook_event_name`,
`tool_name`, `tool_input`, `tool_use_id`, `tool_response`, `session_id`,
`cwd`), run with `sh -c` (shell form) or exec form when `args` is present, in
the project directory with `CLAUDE_PROJECT_DIR` exported and
`${CLAUDE_PROJECT_DIR}` substituted. The CC default 600s timeout applies.

CC output follows the Claude Code contract: stdout JSON is read on every exit
code; exit 2 blocks (JSON cannot override it); otherwise a valid JSON object
alone decides via `hookSpecificOutput.permissionDecision`
(`allow`/`deny`/`ask`/`defer`) or the legacy top-level `decision`
(`approve`/`block`). Matching hooks run serially and fold most-restrictively
(`deny`/`block` > `ask`/`defer` > `allow`); a `beforeTool` veto error carries
every vetoing hook's reason plus the accumulated `additionalContext` so the
model sees it. `additionalContext` is capped at Claude Code's 10,000-character
limit.

Example (denies all `Bash` calls):

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {
            "type": "command",
            "command": "${CLAUDE_PROJECT_DIR}/.claude/hooks/deny.sh"
          }
        ]
      }
    ]
  }
}
```

Known limitations (mirroring dsh's bridge): `PostToolUse` feedback and
`SessionStart`/`SessionEnd` context are recorded in the audit log but not
injected into the conversation; `UserPromptSubmit`, `Stop`, `SubagentStart`,
`SubagentStop`, and the other CC events are not supported; `if`, `async`,
`once`, `statusMessage`, and `updatedInput` are not honored.

## Saving Config Changes

Runtime config changes (e.g., via `/config set`) are persisted to `~/.goa/config.yaml` via `ConfigSaver`: