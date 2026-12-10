<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Skills System

Skills are reusable prompt templates that extend Goa's capabilities. They are defined as plain Markdown files with YAML frontmatter. Each skill has two orthogonal dimensions:

- **Execution mode** — `inline` (executed by the main agent, body submitted as a user message) or `sub-agent` (executed as a separate agent via `run_skill`)
- **Category** — `knowledge` (provides rules/instructions for the main agent) or `action` (performs a task when invoked)

Skill bodies are never injected into the system prompt; skills always run through the normal execution behavior (`run_skill` tool or `/skill:run`, which submits the body as a user message).

## Skill Architecture

```
┌──────────────────────────────────────────────┐
│  SKILL.md with YAML frontmatter              │
│  ───                                         │
│  name: my-skill                              │
│  description: Does something                 │
│  inline: false                               │
│  category: action                            │
│  ───                                         │
│                                              │
│  # Skill Instructions                        │
│  1. Do step one                              │
│  2. Do step two                              │
│  3. Return result                            │
└──────────────────────────────────────────────┘
                                               │
        ▼
┌────────────────┐     ┌───────────────────────┐
│  Inline Skill  │     │  Sub-agent Skill      │
│  (main agent,  │     │  (via run_skill tool) │
│   user message)│     │                       │
│                │     │  ┌────────────────┐   │
│  Skill body    │     │  │  Sub-agent     │   │
│  → user msg    │     │  │  Agentic Agent │   │
│  → LLM executes│     │  │  with tools:   │   │
│  as instruct.  │     │  │  read     │        │
│                │     │  │  edit     │        │
│                │     │  │  run_command   │   │
│                │     │  │  rest_api      │   │
│                │     │  └────────────────┘   │
└────────────────┘     └────────────────────── ┘
```

## Skill Structure

### SKILL.md Format

```markdown
---
name: my-skill
description: What this skill does and when to use it
inline: false          # optional, default false
category: action       # optional, "action" (default) or "knowledge"
profile: coder         # optional, linked profile
temperature: 0.3       # optional, overrides agent temp
tools: ["read"]   # optional, parent tools to inherit
skills: ["other-skill"]# optional, parent skills to inherit
input-schema: >-       # optional, JSON Schema for task input
  {"type":"object","properties":{"file_path":{"type":"string"}},"required":["file_path"]}
---

# Skill Instructions

Full Markdown body with step-by-step instructions.
```

### Categories

| Category | Behavior | Example |
|----------|----------|---------|
| `action` (default) | Skill must be explicitly invoked via `/skill:run:<name>` or the `run_skill` tool. Listed in `<available_skills>` but body is not auto-injected. | `golang-check`, `refactor` |
| `knowledge` | Provides rules, style guides, or context the LLM should always follow. When activated via `/skill:run`, the body is submitted to the agent as a user message (never injected into the system prompt). | `telegram` |

### Execution Modes

| Mode | Description |
|------|-------------|
| `inline` | Skill body is submitted to the main agent as a user message. No sub-agent is spawned. |
| `sub-agent` | Skill is executed by spawning an isolated sub-agent via AgentPool. The skill body becomes the sub-agent's system prompt. |

A `knowledge` skill is typically also `inline: true` (its body is submitted as a user message when activated). An `action` skill is typically `sub-agent` (runs in isolation) but can be `inline` if the instructions are simple enough for the main agent to follow directly.

### Where Skills Live

| Location | Priority | Description |
|----------|----------|-------------|
| Embedded (compiled-in) | Highest | Built-in skills (refactor, test-gen, document, review, explain, commit-msg, debug, telegram, thoughtfull) |
| `~/.goa/skills/` | Medium | User/global skills |
| `.goa/skills/` | Lowest | Project-specific skills |

Later sources override earlier ones when names collide.

## Built-in Skills

| Skill | Type | Category | Description |
|-------|------|----------|-------------|
| `refactor` | Sub-agent | Action | Refactor code with specific patterns |
| `test-gen` | Sub-agent | Action | Generate tests for source files |
| `document` | Sub-agent | Action | Generate documentation |
| `review` | Sub-agent | Action | Review code changes |
| `explain` | Sub-agent | Action | Explain code or concepts |
| `commit-msg` | Sub-agent | Action | Generate commit messages |
| `debug` | Sub-agent | Action | Debug code issues |
| `telegram` | Inline | Knowledge | Telegraphic thinking style |
| `thoughtfull` | Inline | Knowledge | Thinking discipline — validate premises, commit to one approach, treat checked results as settled; opt-in (off by default, enable via `/config` → Skills → Embedded or `skills.embedded_enabled`) |

## Skill Registry

Skills are discovered and loaded by `skills.SkillRegistry`:

```go
registry := skills.NewSkillRegistry(dirs)
registry.LoadAll()  // loads from embedded + directories

skill, ok := registry.Get("review")
summaries := registry.List()  // []SkillSummary

// Check if a skill is inline
if registry.IsInline("explain") {
    // runs in the main agent (body submitted as a user message)
}
```

## Running Skills

### Inline Skills

Inline skills work via the `<available_skills>` XML block injected into the
system prompt. Each skill is listed with its name, description, file path,
and category. The LLM is instructed to use the `read` tool to load the SKILL.md
file when a task matches the skill description.

The skill body stays **on disk** — it is never injected into the context
window unless the LLM explicitly reads it. This is token-efficient and
follows the inline skill approach used by Pi and other coding agents.

Knowledge-category skills that are activated (via `/skill:run` or the
`run_skill` tool) get their body submitted to the agent as a regular user
message — the same normal execution path as action skills. Skill bodies are
never injected into the system prompt.

```
<available_skills>
  <skill>
    <name>telegram</name>
    <description>Think and respond in telegraphic style</description>
    <category>knowledge</category>
    <location>/path/to/skills/telegram/SKILL.md</location>
  </skill>
  <skill>
    <name>refactor</name>
    <description>Refactor code for clarity</description>
    <category>action</category>
    <location>/path/to/skills/refactor/SKILL.md</location>
  </skill>
</available_skills>
```

### Sub-agent Skills

Sub-agent skills are invoked via the `run_skill` tool, which is registered
only when `skills.execution_mode` is set to `sub-agent`. The LLM calls:

```json
{
  "tool": "run_skill",
  "input": {
    "skill_name": "refactor",
    "task": "Refactor src/main.go to use interfaces"
  }
}
```

The `SkillRunnerTool` (`skills/runner.go`) spawns a sub-agent via AgentPool
with the skill body as its system prompt, runs the task, and returns the
final assistant content. Thinking tokens, intermediate tool calls, and
metadata are filtered out, giving the parent agent a clean result.

### Sticky Skills (always-on)

A `knowledge` skill can be marked always-on: its body is persisted into every
agent's conversation history (main agent and all sub-agents) once per session,
re-persisted after context compression, and re-deduped on session restore.

Two ways to make a skill sticky:

- **Frontmatter**: `sticky: true` in SKILL.md (ships always-on).
- **Config override**: `skills.sticky` (force a plain knowledge skill sticky)
  and `skills.sticky_off` (turn a frontmatter-sticky skill back to on-demand).
  A name in both lists is not sticky (explicit off wins). These lists are
  persisted at PROJECT level (`.goa/config.yaml`) — sticky state is per
  project and survives sessions, including embedded skills like `telegram`.

Toggle and inspect:

- `/skill:sticky <name>` — toggle the sticky state of a knowledge skill
  (rejects action skills; persists to the project config and reloads).
- `/skills` — sticky skills are marked `(sticky)` in the listing.
- `/config` → Skills → **Sticky skills (per project)** — on/off toggle list.
- Startup banner — `⟡ Sticky skills (always-on): telegram, ...`.

### User Commands

Skills can also be executed directly via the `/skill:run:<name>` command,
which supports both inline and sub-agent execution depending on the
skill's frontmatter and the global `skills.execution_mode` config.

## Sub-Skills

Skills can have nested sub-skills in subdirectories:

```
skills/
└── genSentence/
    ├── SKILL.md
    ├── genSubject/
    │   └── SKILL.md
    ├── genVerb/
    │   └── SKILL.md
    └── genObject/
        └── SKILL.md
```

Sub-skills are available to the parent skill's sub-agent via the same `run_skill` tool.

## Skill Input Schema

Skills can define an input schema for structured task input:

```yaml
input-schema: >
  {"type":"object","properties":
    {"file_path":{"type":"string"}},
    "required":["file_path"]}
```

If the schema expects a single string field and the task is a plain string, the runner automatically wraps it.

## Skill→Profile Linkage

The `profile` frontmatter links a skill to an agent profile:

```yaml
---
name: code-review
profile: reviewer
---
```

Running a skill can temporarily activate its linked profile, restoring the previous one on completion.

## JS Extension Skills

Skills can also be provided by [JS plugins](PLUGINS.md). A plugin registers
custom tools and commands that the agent can invoke, effectively adding new
capabilities without creating SKILL.md files.

| Approach | Description | When to Use |
|----------|-------------|-------------|
| SKILL.md | Markdown file with YAML frontmatter | Pure instruction/guidance for the agent |
| JS Plugin | JavaScript code via Goja runtime | Complex logic, external APIs, custom tools |
| Hybrid | SKILL.md that references a tool registered by a JS plugin | Best of both: instructions + computation |

### Creating a Skill via JS Plugin

A JS plugin can register a tool that acts as a skill:

```javascript
goa.registerTool({
  name: "my-skill",
  description: "Does something useful — acts as a skill",
  execute: function(params) {
    // Custom logic in JavaScript
    return "Skill executed with: " + JSON.stringify(params);
  }
});
```

The agent will see this tool in its available tools and can invoke it
when the task matches the description. See [PLUGINS.md](PLUGINS.md) for
the full plugin development guide.

### Skill Directories (`.agents/skills/`)

Goa supports the cross-agent skill directory convention:

| Directory | Scope | Priority |
|-----------|-------|----------|
| `~/.agents/skills/` | User-global | Highest (overrides all) |
| `$PWD/.agents/skills/` | Project-local | Medium |
| Embedded (compiled-in) | Built-in | Lowest |

These directories are always searched regardless of YAML configuration.
They use the same SKILL.md format as `skills/` directories.

### Cross-Agent Compatibility

Skills in `~/.agents/skills/` follow a format shared by other AI
coding agents (inspired by Pi, Claude Code, etc.). This means you can share skills
between agents — a SKILL.md created for one agent works in Goa, and vice versa.

## Authoring an ssh_bash Skill

A common skill shape is "how to reach and drive a specific remote host" — the
skill teaches the agent a host's `ssh_bash` incantation so nobody has to read
`tools/sshbash.go`. Everything below is also in TOOLS (`ssh_bash`) and
CONFIGURATION (`tools.ssh.hosts`); this section is the recipe for packaging it
as a skill.

### What the skill must carry

1. **The mandatory host setup**: `host_id` (pick one stable ID, e.g.
   `segfault`), `host`, `user`, port if not 22, and authentication all come
   from an entry under `tools.ssh.hosts`. Include that complete YAML entry in
   the skill or its setup instructions; `~/.goa/config.yaml` makes it global.
   Inline `init` cannot create an unconfigured host. Tell the user to **restart
   Goa** after adding/changing the entry, then check `{"action":"sessions"}`.
   `host_not_found` means this setup is still missing or hidden by a
   higher-priority project/local hosts list; retrying inline `init` will not
   fix it.
2. **The auth model** — key file, agent, `password_env`, or
   `password_command`. Never put a private password in the skill, a `command`,
   or a literal `send`; use `${password}` in `send` when a gate must receive
   the configured secret. A documented public password may use the
   self-contained `password_command` shown in CONFIGURATION's segfault.net
   example.
3. **The login recipe** for an interactive gate, as `init` expect/send steps.
   Either ship it inline in the skill (the agent passes it as `init` on the
   first connection, overriding the configured recipe) or install it in
   `tools.ssh.hosts[].init` so plain `run` calls suffice. Both forms require
   the host entry from step 1.
4. **Verification and cleanup**: call
   `{"action":"connect","host_id":...,"init":[...]}` to prove the recipe,
   then one cheap `run` (e.g. `hostname`) and require `Session: reused` in the
   output header. Finish with `{"action":"close","host_id":...}` when the
   disposable session is no longer needed.

### Gate recipe patterns

- `expect` is a RE2 regex against raw session output — escape literal dots as
  `\\.` (written `"\\.\\.\\."` in JSON or double-quoted YAML) and use `\\d+`
  for varying numbers.
- `send: "\\n"` is a keypress (newline). `\r`, `\t`, `\\` decode too.
- `optional: true` for prompts that appear only on some runs.
- A wait (countdown, "continuing in N sec") is a step whose `expect` matches
  the END of the wait with a `timeout` longer than the wait itself — e.g.
  `{"expect": "Continuing in 1 sec", "timeout": 100}` for a 60 s countdown.
- Press-key → wait → press-key gates (segfault.net is the worked example in
  CONFIGURATION and goa's live integration target) chain these: keypress,
  optional keypress repeat, optional countdown-start confirmation, long
  countdown-end wait.

### Minimal template

```markdown
---
name: my-host
description: Access root@host.example via ssh_bash, handling its <gate description>.
---

# my-host via ssh_bash

Prerequisite: add the complete `my-host` entry under `tools.ssh.hosts` in
`~/.goa/config.yaml` (host, user, auth, and optional configured init), restart
Goa, and check {"action":"sessions"}. Inline init below only supplies the
login recipe; it does not configure the host.

Connect: {"action":"connect","host_id":"my-host","init":[
  {"expect":"<prompt regex>","send":"\\n"},
  {"expect":"<shell-ready regex>","timeout":90}
]}
Then run commands: {"action":"run","host_id":"my-host","command":"..."}
Password comes from config (password_env MY_HOST_PASSWORD); never type it —
write ${password} in send if the gate asks. On ssh_error, rerun action=connect
and adjust the step whose expect did not match. On host_not_found, fix the
mandatory host entry and restart Goa instead of retrying the recipe. Close the
session with {"action":"close","host_id":"my-host"} when finished.
```

### Distribution

Drop the file at `~/.agents/skills/<name>/SKILL.md` (user-global, highest
priority) or `<project>/.agents/skills/<name>/SKILL.md` — both directories are
always searched. Prefer a `knowledge`/inline skill when the main agent must
run `ssh_bash` itself; a sub-agent only sees `ssh_bash` when it inherits the
parent's tools.

## Registering a New Skill

1. Create a directory with a `SKILL.md` file:

```bash
mkdir -p skills/my-skill
cat > skills/my-skill/SKILL.md << 'EOF'
---
name: my-skill
description: Analyzes code and explains it
category: action
---

# Code Analyzer

You are a code analysis assistant...

## Steps
1. Use read to read the file
2. Analyze the code structure
3. Provide a clear explanation
EOF
```

2. Add the skill directory to config (if not in default paths):

```yaml
skills:
  dirs:
    - .goa/skills
    - ~/.goa/skills
```

3. Skills are auto-discovered on startup.
