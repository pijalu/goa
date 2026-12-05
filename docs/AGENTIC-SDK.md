<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

# Agent SDK

Goa's **Agent SDK** lives in [`internal/agentic/`](../internal/agentic/).

## SDK Architecture

```
┌──────────────────────────────────────────────────────┐
│  Agent (orchestrator)                                │
│  • Manages conversation history                      │
│  • Creates sessions with LLM provider                │
│  • Executes tools when LLM requests them             │
│  • Emits events to OutputObservers                   │
└───────────────────────┬──────────────────────────────┘
                        │
          ┌─────────────┼──────────────┐
          ▼             ▼              ▼
   ┌──────────────┐ ┌──────────┐ ┌────────────────┐
   │ LLMProvider  │ │   Tool   │ │ OutputObserver │
   │  Interface   │ │ Interface│ │   Interface    │
   │   Stream()   │ │ Schema() │ │   OnEvent()    │
   │              │ │ Execute()│ │                │
   └──────────────┘ └──────────┘ └────────────────┘
```

### Agent (`internal/agentic.Agent`)

The core orchestrator. Goa instantiates one (or more for multi-agent) via `AgentManager`:

```go
agent := agentic.NewAgent(agentic.Config{
    Provider:     provider,
    SystemPrompt: prompt,
    Logger:       logger,
    Tools:        tools,     // []agentic.Tool from ToolRegistry
})
agent.AddObserver(observer)  // connects to TUI event bus
agent.Run(ctx, input)        // blocks until response
```

### LLMProvider Interface (`internal/agentic.LLMProvider`)

Abstraction for any LLM backend. Goa uses the built-in `OpenAIProvider`:

```go
provider := &agentic.OpenAIProvider{
    Endpoint: "http://localhost:1234/v1/chat/completions",
    Model:    "llama-3.2-1b-instruct",
    Client:   &http.Client{},
    Logger:   log,
}
```

Compatible with: OpenAI API, llama.cpp, LM Studio, Ollama (OpenAI-compatible mode).

### Tool Interface (`internal/agentic.Tool`)

Every tool in Goa's `tools/` package implements this interface:

```go
type Tool interface {
    Schema() agentic.ToolSchema
    Execute(input string) (string, error)
}

type ToolSchema struct {
    Name        string
    Description string
    Schema      map[string]interface{}  // JSON Schema
}
```

Goa uses its own `ToolRegistry` that wraps `agentic.ToolRegistry` with `Documentable` support for self-documenting tools.

### ImageProvider Interface (`internal/agentic/provider/images`)

Image generation is a second, narrower provider axis: a codec turns an
`ImageRequest` into bytes, and nothing about it knows what a conversation is.

```go
type ImageProvider interface {
    API() schema.Api                                   // the wire protocol
    Capabilities() schema.ImageCapabilities            // what it supports
    Generate(ctx context.Context, endpoint ImageEndpoint,
             req schema.ImageRequest) (*schema.ImageResponse, error)
}
```

Codecs self-register from their package `init()`
(`images.RegisterImageProvider(&MyProvider{})`), so the binary opts in by
importing the package — the same pattern the LLM backends use. The registry is
keyed by `schema.Api`, one codec per protocol, and registration panics on a
duplicate or on an API that is not an image protocol: a silent second decoder
would make the bytes depend on import order.

A caller supplies `ImageEndpoint` — base URL, key, headers, timeout,
`extra` pass-through, input byte cap — so the layer stays config-free and
reusable; `tools/imagegen` is the only place that knows about
`config.Config`. `Capabilities()` is the protocol default, merged with the
model's published parameter descriptors by `CapabilitiesFor(ref)`, and
`images.ValidateRequest` / `ValidateOptions` check a request against it before
the call, so an unsupported knob never reaches a paid host.

`Generate` must not retry: image generation is billed per completed image.

**Adding a protocol** takes ~80 lines: implement the three methods, register in
`init()`, add the API constant, and add it to the static `imageProtocols` map
(kept static so config validation and the capability gate work even when a
provider package was never imported).

### OutputObserver Interface (`internal/agentic.OutputObserver`)

Goa's TUI subscribes to agent events via observers:

```go
type OutputObserver interface {
    OnEvent(event OutputEvent)
}

type OutputEvent interface {
    Type() OutputEventType
    Message() Message
}
```

Goa's `AgentManager` bridges agent events to TUI panes (chat, thinking, tools, logs).

## SDK Features Used by Goa

| Feature | Goa Usage | Location |
|---------|-----------|----------|
| `Agent.Run()` | Core agent loop | `core/agentmanager.go` |
| `OpenAIProvider` | LLM provider | `provider/manager.go` → `CreateProvider()` |
| `Tool` interface | All 10+ tools | `tools/*.go` |
| `ToolRegistry` | Schema aggregation | `tools/registry.go` |
| `OutputObserver` | TUI event bridge | `core/agentmanager.go` → `tui/` |
| `SkillRunner` | Sub-agent skill execution | `skills/runner.go` |
| `AgentBus` | Multi-agent messaging | `multiagent/orchestrator.go` |
| `SendMessageTool` | Inter-agent communication | `multiagent/` |
| `CommConnector` | Auto-receive messages | `multiagent/` |
| `Helper.ConsoleObserver` | Terminal output | (debug mode) |
| `Helper.MessageLogObserver` | Structured logs | `core/sessionstore.go` |

## How Goa Creates and Uses an Agent

```
main.go
  │
  ├── config.NewCascadeLoader()     → load config
  ├── provider.NewProviderManager() → manage providers
  ├── tools.NewToolRegistry()       → register tools
  ├── core.NewAgentManager()        → manages agent lifecycle
  │     │
  │     ▼
  │   agentic.NewAgent(Config{...})
  │     │
  │     ├── add OutputObserver → events forwarded to TUI
  │     │
  │     └── agent.Run(ctx, input)  → blocks, streams events
  │
  └── tui.NewAppModel()            → event consumer
```

## SkillRunner Integration

Goa's `skills/runner.go` wraps [`internal/agentic/skillrunner`](../internal/agentic/skillrunner/):

```go
runner, _ := skillrunner.NewRunner(skillrunner.Config{
    Loader:   skillLoader,
    Provider: provider,
    WorkDir:  projectDir,
})
// Add runner as a tool so the LLM can invoke skills
toolRegistry.Register(runner)
```

Skills are SKILL.md files with YAML frontmatter. When invoked via `run_skill`, the runner creates a sub-agent with limited tools (read, edit, run_command, rest_api).

## Inter-Agent Communication (AgentBus)

Goa uses `internal/agentic.AgentBus` for multi-agent patterns:

```go
bus := agentic.NewAgentBus()
plannerInbox, _ := bus.Register("planner")
coderInbox, _ := bus.Register("coder")

plannerSend := &agentic.SendMessageTool{Bus: bus, FromName: "planner"}
plannerConn := agentic.NewCommConnector(plannerAgent, plannerInbox)

// Messages flow automatically
plannerAgent.Run(ctx, "Decompose and implement...")
```

Two Goa orchestrators consume this:
- `PairOrchestrator`: planner → coder → planner
- `ReviewerOrchestrator`: coder → reviewer → coder (up to N cycles)
