// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"log"
	"strings"
	"sync"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/perms"
	gorole "github.com/pijalu/goa/internal/role"
)

// AgentConfig defines the configuration for a role-specific sub-agent.
type AgentConfig struct {
	ModelName       string // may differ from main agent model
	ProviderID      string // optional per-role provider override
	SystemPrompt    string
	Temperature     float64
	ReasoningEffort agentic.ReasoningEffort
	AllowedTools    []string // if non-empty, restrict available tools to these names
	// ExactAllowedTools, when true, applies AllowedTools verbatim even when
	// empty: an empty list then yields ZERO pool tools instead of all pool
	// tools. Used by orchestration coordinators whose default allow-list is
	// the read-only pool tools (which may be empty in a minimal pool).
	ExactAllowedTools bool
	// IdleSummarize, when non-nil, overrides the pool's inherited idle-summarize
	// policy for this role (nil keeps CompressionConfigFor settings).
	IdleSummarize *agentic.IdleSummarizeConfig
}

// AgentPool lazily creates and caches agents for different roles.
// Each agent is created using the Model + StreamOptions path through
// agentic.Config (the new streaming architecture). Per-role model isolation
// is achieved by setting ModelFactory — each role with a distinct ModelName
// gets its own Model resolved through this factory.
type AgentPool struct {
	mu      sync.Mutex
	agents  map[string]*agentic.Agent // role name → agent
	configs map[string]AgentConfig    // role → config

	// defaultModel is the fallback model when no per-role model is configured.
	defaultModel provider.Model
	// defaultOpts are stream options applied to all agents.
	defaultOpts provider.StreamOptions
	tools       []agentic.Tool

	// ModelFactory creates a Model for a given model name (per-role isolation).
	// When set, each role with a distinct ModelName gets its own Model resolved
	// through this factory, avoiding model interference between roles.
	ModelFactory func(modelName string) (provider.Model, error)

	// ProviderModelFactory creates a Model for a given provider and model name.
	// When set and a role config has ProviderID, this factory is used instead of
	// ModelFactory so the role can use a different provider than the main agent.
	ProviderModelFactory func(providerID, modelName string) (provider.Model, error)

	// StreamOptionsForRole resolves the stream options for a role's provider
	// and model (both are optional config ids: empty provider = active provider,
	// empty model = provider defaults) at the role's own thinking level (the
	// role's explicit ReasoningEffort, empty = the model's level). When set,
	// every role agent is built with the options of ITS OWN provider/model — API
	// key, timeouts, retries, transport, cache retention, headers, temperature,
	// max_tokens and the thinking level — instead of inheriting the active
	// pair's options. Without this hook a role bound to another provider is
	// sent the active provider's key (401) and the active model's reasoning
	// level.
	// Nil falls back to defaultOpts (single-provider legacy behaviour).
	StreamOptionsForRole func(providerID, modelID, roleThinkingLevel string) provider.StreamOptions

	// CompressionConfigFor resolves the context-compression policy for a model
	// id (global context_compression folded with the per-model override,
	// including idle-summarize, micro compaction, layer strategies, tool-result
	// pruning and fresh-window). When set, sub-agents get the same policy the
	// main agent gets for that model, so a specialist that waits longer than
	// the cache TTL auto-summarises instead of paying a silent cache miss.
	// Nil falls back to the legacy global-only copy (no idle summarize).
	CompressionConfigFor func(modelID string) agentic.ContextCompressionConfig

	// ReasoningEffortFor resolves the reasoning-effort label for a model id
	// (the model's configured thinking_level, falling back to the global
	// default). It is the displayed level (stats table, status); the wire
	// level travels in StreamOptionsForRole's result. Nil falls back to the
	// active model's level (legacy behaviour).
	ReasoningEffortFor func(modelID string) agentic.ReasoningEffort

	// OnAgentCreated is called for every newly created agent.
	// Used by ForegroundOrchestrator to wire output observers.
	OnAgentCreated func(role string, agent *agentic.Agent)

	// PromptRegistry loads system prompts for roles.
	// If set, GetOrCreate loads "{role}.system" from the registry instead of
	// using the generic fallback prompt.
	PromptRegistry interface {
		Load(name string) (string, error)
		Render(name string, data interface{}) (string, error)
	}

	// Config holds the Goa configuration used to build agentic.Config for
	// sub-agents. When nil, sub-agents are created with minimal defaults.
	Config *config.Config

	// pluginHookSink is inherited by every pool-built agent config (M2 §3.5).
	pluginHookSink agentic.PluginHookSink

	// PolicySource supplies the autonomy level, guard rules, and tool
	// confirmation callback that sub-agents must inherit so they are subject to
	// the SAME safety gating as the main agent. Without it, a spawned coder
	// sub-agent would run tools (e.g. bash) unconfirmed even when the session
	// is in an ask/confirm autonomy mode — a safety and transparency hole (C2).
	// Sourced from the host's AgentManager at pool construction.
	GetAutonomy    func() internal.AutonomyLevel
	GetGuardConfig func() perms.GuardConfig
	ConfirmTool    func(ctx context.Context, toolName, input string) (bool, error)
	// ProjectDir scopes SOLO-mode filesystem/shell restrictions for sub-agents.
	ProjectDir string

	// stickyProvider supplies always-on instruction blocks (sticky knowledge
	// skills) inherited by every agent the pool creates — including ephemeral
	// orchestration delegates ("new context" agents) — so sticky skills
	// propagate to the whole session tree. Nil disables sticky injection.
	stickyProvider agentic.StickyProvider

	// agentBus enables agent-to-agent messaging via send_message tools.
	agentBus *agentic.AgentBus
	// connectors keeps CommConnector instances alive for the agent lifetime.
	connectors map[string]*agentic.CommConnector

	// orch is the orchestrator that runs workflows. When set, agents created
	// by this pool get the WorkflowNextTool for stage advancement.
	orch *ForegroundOrchestrator

	// specs records the resolved build fingerprint per cached role so live
	// model/provider/effort changes rebuild cached agents on lookup.
	specs map[string]poolAgentSpec
	// roleRunLocks serializes tool-driven turns per shared pooled role so
	// concurrent tool callers never call Run concurrently on one Agent.
	roleRunLocks map[string]*sync.Mutex
	// managedRoles tracks roles owned by ConfigureRoles reconciliation.
	managedRoles map[string]bool
	// configGen increments on explicit config changes so in-flight builds
	// never overwrite newer configuration.
	configGen map[string]uint64
	// defaultModelProvider resolves the live main model when a role inherits it.
	defaultModelProvider func() provider.Model
	// DefaultProviderIDFor resolves the live active provider ID when a role
	// does not pin a provider.
	DefaultProviderIDFor func() string
}

// SetOrchestrator sets the orchestrator for this pool, enabling workflow tools.
func (p *AgentPool) SetOrchestrator(orch *ForegroundOrchestrator) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.orch = orch
}

// Orchestrator returns the orchestrator associated with this pool.
func (p *AgentPool) Orchestrator() *ForegroundOrchestrator {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.orch
}

// NewAgentPool creates an AgentPool with the given default model and stream options.
func NewAgentPool(defaultModel provider.Model, defaultOpts provider.StreamOptions, tools []agentic.Tool) *AgentPool {
	return &AgentPool{
		agents:       make(map[string]*agentic.Agent),
		configs:      make(map[string]AgentConfig),
		connectors:   make(map[string]*agentic.CommConnector),
		defaultModel: defaultModel,
		defaultOpts:  defaultOpts,
		tools:        tools,
	}
}

// SetGoaConfig sets the Goa configuration used for creating sub-agents.
// When set, sub-agents inherit MaxToolRepeatTotal, MaxToolRepeatConsecutive, context compression,
// reasoning effort, tool-result-as-user, and skill execution mode.
func (p *AgentPool) SetGoaConfig(cfg *config.Config) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Config = cfg
}

// SetStickyProvider sets the always-on instruction source inherited by every
// agent this pool creates (cached, task, and ephemeral). Call before agents
// are created.
func (p *AgentPool) SetStickyProvider(sp agentic.StickyProvider) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stickyProvider = sp
}

// SetAgentBus sets the communication bus used for agent-to-agent messaging.
// When set, every sub-agent created by the pool receives a send_message tool
// and an auto-receive CommConnector.
func (p *AgentPool) SetAgentBus(bus *agentic.AgentBus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.agentBus = bus
}

// SetPluginHookSink wires the plugin hook adapter inherited by every
// pool-built agent (M2 §3.5), mirroring the main agent's injection so
// interception points fire uniformly across main and sub-agents.
func (p *AgentPool) SetPluginHookSink(sink agentic.PluginHookSink) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pluginHookSink = sink
}

// RoleConfig returns the configured AgentConfig for a role, or zero value.
func (p *AgentPool) RoleConfig(role string) AgentConfig {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.configs[role]
}

// CreateTaskAgent creates a one-off agent for a task role using the provided config.
func (p *AgentPool) CreateTaskAgent(role string, cfg AgentConfig) (*agentic.Agent, error) {
	return p.createTaskAgent(role, cfg)
}

// GetOrCreate returns an agent for the given role, creating it if needed.
// The agent is configured using the role's AgentConfig (if set), or falls
// back to the main agent's provider and system prompt.
//
// Model selection (in priority order):
//  1. If ProviderFactory is set and ModelName is configured, create a new
//     provider instance so each role gets full model isolation.
//  2. If the provider supports SetModel, mutate the shared provider (works
//     but shares state across roles — safe under the pool's mutex).
//  3. Use the default provider model.
func (p *AgentPool) GetOrCreate(role string) (*agentic.Agent, error) {
	return p.getOrCreateLive(role)
}

// CreateEphemeralAgent builds a fresh, isolated agent for role that is NOT
// cached and NOT registered on the agent bus. Each call returns a distinct
// *agentic.Agent with its own conversation history and tool instances, so it
// is safe to run concurrently and across many delegations without the
// shared-state leakage of the cached GetOrCreate path.
//
// This is the agent factory for /orchestrate delegation ("delegate to a series
// of workers as required"): every delegate(role, task) call acquires one.
//
// Unlike GetOrCreate/CreateTaskAgent, ephemeral agents:
//   - receive only their allow-listed BASE tools (no WorkflowNextTool, no
//     SendMessageTool), because orchestration specialists are isolated;
//   - are NOT force-tooled (tool_choice=auto), so a specialist can return a
//     plain text answer as its delegation result;
//   - do NOT fire OnAgentCreated, so they do not inherit the foreground
//     orchestrator's companion observer (which would otherwise route their
//     events into the companion renderer — the "companion · cycle" leak).
//
// The caller owns the agent's full lifecycle (it is GC'd once released).
func (p *AgentPool) CreateEphemeralAgent(role string, cfg AgentConfig) (*agentic.Agent, error) {
	return p.buildRoleAgent(role, cfg, true), nil
}

func (p *AgentPool) wireAgentBusLocked(role string, a *agentic.Agent) {
	if p.agentBus == nil {
		return
	}
	inbox, err := p.agentBus.Register(role)
	if err != nil {
		log.Printf("warning: failed to register %q on agent bus: %v", role, err)
		return
	}
	p.connectors[role] = agentic.NewCommConnector(a, inbox)
}

func (p *AgentPool) resolveSystemPrompt(role string, cfg AgentConfig) string {
	if cfg.SystemPrompt != "" {
		return cfg.SystemPrompt
	}
	if p.PromptRegistry == nil {
		return defaultRolePrompt(role)
	}
	if loaded, err := p.PromptRegistry.Load(role + ".system"); err == nil {
		return loaded
	}
	if loaded, err := p.PromptRegistry.Load(role); err == nil {
		return p.renderRolePrompt(role, loaded)
	}
	if loaded, err := p.PromptRegistry.Render("fallback_role", map[string]string{"Role": role}); err == nil {
		return loaded
	}
	return defaultRolePrompt(role)
}

func (p *AgentPool) renderRolePrompt(role, loaded string) string {
	if role != gorole.Companion || p.PromptRegistry == nil {
		return loaded
	}
	rendered, err := p.PromptRegistry.Render(gorole.Companion, map[string]string{
		"EndDelimiter": DefaultCompanionEndDelimiter,
	})
	if err == nil {
		return rendered
	}
	return loaded
}

func defaultRolePrompt(role string) string {
	return "You are a " + role + " agent. Be concise and thorough."
}

// assembleConfig builds an agentic.Config from a resolved model, prompt, and
// tool set. forceToolUse sets tool_choice=required and appends the "you MUST
// use these tools" directive (workflow stage agents); orchestration ephemeral
// agents pass false so a specialist can return a plain text answer as its
// delegation result.
func (p *AgentPool) assembleConfig(mdl provider.Model, cfg AgentConfig, systemPrompt string, tools []agentic.Tool, forceToolUse bool) agentic.Config {
	return p.assembleConfigWithTarget(mdl, cfg, systemPrompt, tools, forceToolUse, p.targetForModel(cfg, mdl))
}

// appendToolDirective adds the available-tools list and the "you MUST use
// tools" instruction to the system prompt (workflow stage agents only).
func appendToolDirective(systemPrompt string, tools []agentic.Tool) string {
	toolNames := make([]string, 0, len(tools))
	for _, t := range tools {
		toolNames = append(toolNames, t.Schema().Name)
	}
	return systemPrompt + "\n\nAvailable tools: " + strings.Join(toolNames, ", ") +
		".\nYou MUST use these tools to complete your work — call them by name with the required arguments."
}

func (p *AgentPool) toolsForRole(role string, allowed []string) []agentic.Tool {
	result := p.baseToolsForRole(role, allowed)
	p.mu.Lock()
	bus := p.agentBus
	orch := p.orch
	p.mu.Unlock()
	if bus != nil {
		result = append(result, &agentic.SendMessageTool{
			Bus:      bus,
			FromName: role,
		})
	}
	// Add WorkflowNextTool so stage agents can advance. The tool validates
	// that actual work was done before allowing advancement — see Execute().
	if orch != nil {
		result = append(result, &WorkflowNextTool{
			Orchestrator: orch,
		})
	}
	return result
}

// baseToolsForConfig applies cfg.AllowedTools for CreateEphemeralAgent, honoring
// ExactAllowedTools so an explicit empty allow-list grants zero pool tools.
func (p *AgentPool) baseToolsForConfig(role string, cfg AgentConfig) []agentic.Tool {
	if cfg.ExactAllowedTools && len(cfg.AllowedTools) == 0 {
		return []agentic.Tool{}
	}
	return p.baseToolsForRole(role, cfg.AllowedTools)
}

// baseToolsForRole returns the allow-listed tool set WITHOUT the workflow and
// companion extras. Used by orchestration ephemeral agents, which are isolated
// single-task workers (not companion or workflow-stage agents). The role
// argument is accepted for symmetry with toolsForRole.
func (p *AgentPool) baseToolsForRole(_ string, allowed []string) []agentic.Tool {
	p.mu.Lock()
	poolTools := make([]agentic.Tool, len(p.tools))
	copy(poolTools, p.tools)
	p.mu.Unlock()
	result := make([]agentic.Tool, 0, len(poolTools))
	for _, t := range poolTools {
		if len(allowed) == 0 || containsString(allowed, t.Schema().Name) {
			result = append(result, t)
		}
	}
	return result
}

// ToolNames returns the names of all tools registered in the pool. The
// names are stable and can be used with AgentConfig.AllowedTools to restrict
// the tools available to a sub-agent.
func (p *AgentPool) ToolNames() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	names := make([]string, 0, len(p.tools))
	for _, t := range p.tools {
		names = append(names, t.Schema().Name)
	}
	return names
}

// inheritSafetyPolicy copies the main agent's safety gating onto a sub-agent.
// It is independent of p.Config: sub-agents must be subject to the same
// autonomy/guard/confirm gating as the main agent even when no Goa config is
// set (C2). Only copy a field when the pool has a source for it; a nil source
// leaves the agent's zero value (no gating), which callers treat as "not
// configured" rather than "allow all".
func (p *AgentPool) inheritSafetyPolicy(ac *agentic.Config) {
	p.mu.Lock()
	sink := p.pluginHookSink
	p.mu.Unlock()
	if p.GetAutonomy != nil {
		ac.GetAutonomy = p.GetAutonomy
	}
	if p.GetGuardConfig != nil {
		ac.GetGuardConfig = p.GetGuardConfig
	}
	if p.ConfirmTool != nil {
		ac.ConfirmTool = p.ConfirmTool
	}
	if p.ProjectDir != "" {
		ac.ProjectDir = p.ProjectDir
	}
	if sink != nil {
		ac.PluginHookSink = sink
	}
}

// legacyGlobalCompression is the pre-hook copy of the GLOBAL compression
// settings only (no per-model overlay, no idle summarize). Kept for hosts
// that do not wire CompressionConfigFor; production wires it from
// AgentManager.
func legacyGlobalCompression(cfg config.Config) agentic.ContextCompressionConfig {
	return agentic.ContextCompressionConfig{
		MaxTokens: cfg.ContextCompression.MaxTokens,
		Thresholds: agentic.CompressionThresholds{
			SoftPercent: cfg.ContextCompression.Thresholds.SoftPercent,
			HardPercent: cfg.ContextCompression.Thresholds.HardPercent,
		},
		OnContextError:      cfg.ContextCompression.OnContextError,
		PreserveRecentTurns: cfg.ContextCompression.PreserveRecentTurns,
	}
}

// RoleModelInfo reports the provider and model a role's agent is actually
// running, preferring the live agent's resolved model when it exists and
// falling back to the configured values otherwise. The status bar uses this
// to show the delegated agent's real provider/model instead of the main
// agent's (team status bar bug).
func (p *AgentPool) RoleModelInfo(role string) (providerID, modelID string) {
	p.mu.Lock()
	a := p.agents[role]
	cfg := p.configs[role]
	p.mu.Unlock()

	// Live agent: its resolved Model carries the true provider + model ID.
	if a != nil {
		if m := a.Model(); m.ID != "" {
			return string(m.Provider), m.ID
		}
	}
	// Not yet created: fall back to config (provider may be empty → main).
	return cfg.ProviderID, cfg.ModelName
}

// Get returns an existing agent, or nil if not created yet.
func (p *AgentPool) Get(role string) *agentic.Agent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agents[role]
}

// Evict removes a one-shot task agent from the pool's cache, releasing the
// reference so the agent (and its provider/observer state) can be garbage-
// collected. It is intended for agents created via CreateTaskAgent with a
// unique per-task role (e.g. "coder-task-<nanos>"); long-lived role agents
// created via GetOrCreate should generally not be evicted.
//
// Evict also tears down any CommConnector wired for the role and drops the
// per-role config, preventing unbounded growth of the agents/configs/connectors
// maps over a long session (BUG-10). It is safe to call concurrently and is a
// no-op for roles that do not exist.
func (p *AgentPool) Evict(role string) {
	p.evictRole(role)
}

// Roles returns the list of roles that have been created.
func (p *AgentPool) Roles() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var roles []string
	for r := range p.agents {
		roles = append(roles, r)
	}
	return roles
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}
