// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/telemetry"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/prompts"
)

// OrchestratorAdapter builds an orchestrator.Runtime whose AgentFactory
// bridges to a real multiagent.AgentPool. It is the production wiring between
// the pure core/orchestrator package and the agentic stack.
//
// Each role is resolved to a live *agentic.Agent via the multiagent pool
// (which handles model isolation, tool wiring, and prompt registry). The
// agent's output observer is translated into orchestrator AgentStats updates
// and AgentMessage events, so the runtime and TUI see uniform progress.
type OrchestratorAdapter struct {
	pool              *multiagent.AgentPool
	cfg               *config.Config
	cfgFn             func() *config.Config
	promptDir         string
	tel               orchestrator.Telemetry
	basePromptBuilder func(role string) string
}

// SetConfigProvider wires a live config getter used by role/runtime builders
// instead of the boot cfg snapshot.
func (a *OrchestratorAdapter) SetConfigProvider(fn func() *config.Config) {
	a.cfgFn = fn
}

func (a *OrchestratorAdapter) liveCfg() *config.Config {
	if a == nil {
		return nil
	}
	if a.cfgFn != nil {
		if c := a.cfgFn(); c != nil {
			return c
		}
	}
	return a.cfg
}

// NewOrchestratorAdapter constructs an adapter over an existing multiagent pool.
func NewOrchestratorAdapter(pool *multiagent.AgentPool, cfg *config.Config, promptDir string) *OrchestratorAdapter {
	return &OrchestratorAdapter{
		pool:      pool,
		cfg:       cfg,
		promptDir: promptDir,
	}
}

// SetTelemetry attaches a lifecycle tracker to every Runtime this adapter builds.
func (a *OrchestratorAdapter) SetTelemetry(t orchestrator.Telemetry) { a.tel = t }

// SetBasePromptBuilder installs a function returning the shared project/tool
// context (AGENTS.md, tool usage rules, workspace scope) appended to each role's
// system prompt. Computed once per agent creation so it stays static per agent.
func (a *OrchestratorAdapter) SetBasePromptBuilder(fn func(role string) string) {
	a.basePromptBuilder = fn
}

func (a *OrchestratorAdapter) baseContextForRole(role string) string {
	if a.basePromptBuilder != nil {
		return strings.TrimSpace(a.basePromptBuilder(role))
	}
	return defaultWorkspaceScope()
}

func (a *OrchestratorAdapter) poolToolNames() []string {
	if a.pool == nil {
		return nil
	}
	return a.pool.ToolNames()
}

// NewRuntime builds a fully-wired orchestrator.Runtime from the orchestrator
// config section. The event store is rooted at rootDir (typically ".goa/orchestrator").
func (a *OrchestratorAdapter) NewRuntime(oCfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	var rt *orchestrator.Runtime

	fac := newRuntimeAgentFactory(a, oCfg, &rt)
	bounded := orchestrator.NewBoundedAgentPool(oCfg, fac.build)
	runID := internal.PrefixedHexID("run", 4)
	store := orchestrator.NewFileEventStore(rootDir, runID)
	var err error
	rt, err = orchestrator.NewRuntime(oCfg, bounded, store, rootDir)
	if err != nil {
		return nil, err
	}
	rt.SetIDGenerator(func() string { return runID })
	rt.SetPromptDir(a.promptDir)
	if a.tel != nil {
		rt.SetTelemetry(a.tel)
	}
	return rt, nil
}

// runtimeAgentFactory is the per-runtime state behind the AgentFactory passed
// to the bounded agent pool. It owns a small pool of idle specialist agents so
// sequential delegations to the same role can reuse an agent instead of
// creating a new one each time.
type runtimeAgentFactory struct {
	adapter *OrchestratorAdapter
	oCfg    config.OrchestratorConfig
	rt      **orchestrator.Runtime
	pool    map[string][]pooledAgent
	mu      sync.Mutex
}

type pooledAgent struct {
	agent *agentic.Agent
	cfg   multiagent.AgentConfig
}

func newRuntimeAgentFactory(adapter *OrchestratorAdapter, oCfg config.OrchestratorConfig, rt **orchestrator.Runtime) *runtimeAgentFactory {
	oCfg.Roles = config.NormalizeOrchestratorRoles(oCfg.Roles)
	return &runtimeAgentFactory{adapter: adapter, oCfg: oCfg, rt: rt, pool: map[string][]pooledAgent{}}
}

func (f *runtimeAgentFactory) build(role, model string, opts orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
	maCfg := f.agentConfig(role, model)
	agent, err := f.acquire(role, maCfg, opts.Fresh)
	if err != nil {
		return nil, err
	}

	h := f.newHandle(role, model, agent, maCfg)
	removeObs := agent.AddObserver(agentic.OutputObserverFunc(func(ev agentic.OutputEvent) {
		applyOutputEvent(h, *f.rt, ev)
	}))
	go func() {
		<-h.Done()
		removeObs()
		f.release(role, agent, maCfg)
	}()
	return h, nil
}

// coordinatorRole returns the canonical request-receiving role for this run.
func (f *runtimeAgentFactory) coordinatorRole() string {
	return config.ResolveEntryRole(f.oCfg, f.oCfg.Roles)
}

func (f *runtimeAgentFactory) agentConfig(role, model string) multiagent.AgentConfig {
	role = config.CanonicalOrchestratorRoleName(role)
	rcfg := f.oCfg.Roles[role]
	idle := orchestratorIdleSummarizeConfig(f.oCfg, f.adapter.liveCfg())
	isCoordinator := role == f.coordinatorRole()
	baseCtx := f.adapter.baseContextForRole(role)
	return multiagent.AgentConfig{
		ModelName:  model,
		ProviderID: rcfg.Provider,
		AllowedTools: toolsForRole(
			rcfg.AllowedTools, f.adapter.poolToolNames(), isCoordinator,
		),
		ExactAllowedTools: isCoordinator,
		SystemPrompt:      f.systemPromptForRole(role, rcfg, baseCtx),
		IdleSummarize:     &idle,
		// A role's explicit thinking_level is a role override: it wins over the
		// model's own level on the wire (via StreamOptionsForRole) AND on the
		// display side, so two roles on the same model can run at different
		// levels. Empty leaves the per-model resolution to the pool.
		ReasoningEffort: agentic.ReasoningEffort(rcfg.ThinkingLevel),
	}
}

func (f *runtimeAgentFactory) systemPromptForRole(role string, rcfg config.OrchestratorRole, baseCtx string) string {
	if role == f.coordinatorRole() {
		return orchestratorSystemPrompt(coordinatorPromptSpec{
			Role:         role,
			PromptDir:    f.adapter.promptDir,
			InlinePrompt: rcfg.Prompt,
			Roles:        f.oCfg.Roles,
			BaseContext:  baseCtx,
		})
	}
	spec := specialistSystemPrompt(role, f.adapter.promptDir, rcfg.Prompt)
	if spec == "" {
		// Never fall back to the pool's generic 54-char role prompt: always give
		// the specialist its role focus and handoff contract.
		spec = defaultRoleFocus(role) + "\n\nReport to the orchestrator with a self-contained final message."
		if instr := roleInstructions(role, f.adapter.promptDir, rcfg.Prompt); instr != "" {
			spec += "\n\nYour role instructions:\n\n" + instr
		}
	}
	if strings.TrimSpace(baseCtx) != "" {
		return strings.TrimRight(spec, "\n") + "\n\n" + strings.TrimSpace(baseCtx)
	}
	return spec
}

// defaultOrchestratorIdleSummarizeSeconds is the orchestration idle-wait
// threshold (5 minutes): after this much idle time following a turn, a role's
// model summarizes its history into a fresh compact window before provider
// context cache TTL expiry causes a cache miss/failure on the next turn.
const defaultOrchestratorIdleSummarizeSeconds = 300

// orchestratorIdleSummarizeConfig resolves the idle-summarize policy for an
// orchestration role:
//   - orchestrator.defaults.idle_summarize_seconds when set (0 disables),
//   - else explicit global context_compression.idle_summarize.delay_seconds,
//   - else 300s (5 minutes).
//
// TriggerPercent is 0 because provider context cache expiry depends on idle
// wall-clock time, not on context-window occupancy: any non-empty waiting
// history must compact.
func orchestratorIdleSummarizeConfig(oCfg config.OrchestratorConfig, cfg *config.Config) agentic.IdleSummarizeConfig {
	seconds := defaultOrchestratorIdleSummarizeSeconds
	switch {
	case oCfg.Defaults.IdleSummarizeSeconds != nil:
		seconds = *oCfg.Defaults.IdleSummarizeSeconds
	case cfg != nil && cfg.ContextCompression.IdleSummarize.DelaySeconds != nil:
		seconds = *cfg.ContextCompression.IdleSummarize.DelaySeconds
	}
	if seconds < 0 {
		seconds = 0
	}
	return agentic.IdleSummarizeConfig{
		TriggerPercent: 0,
		Delay:          time.Duration(seconds) * time.Second,
	}
}

// specialistSystemPrompt renders the system prompt of a delegated role: the
// hub specialist role prompt (orchestrate/hub_specialist.md) so the specialist
// knows it is one member of an orchestrated team and must report
// self-contained results to the orchestrator, followed by the role's OWN
// instructions (roleInstructions) when it has any — a user-defined tester role
// can be told to run the test suite, a reviewer to gate on a checklist. The
// orchestrator role and an unrenderable template return "" (the coordinator
// system prompt is built by orchestratorSystemPrompt instead).
func specialistSystemPrompt(role, promptDir, inlinePrompt string) string {
	role = config.CanonicalOrchestratorRoleName(role)
	if role == "orchestrator" {
		return ""
	}
	tpl, err := prompts.LoadOrchestratePrompt("hub_specialist", promptDir)
	if err != nil {
		return ""
	}
	t, err := template.New("hub_specialist").Parse(tpl)
	if err != nil {
		return ""
	}
	data := map[string]any{
		"Role":         role,
		"RoleFocus":    defaultRoleFocus(role),
		"Instructions": roleInstructions(role, promptDir, inlinePrompt),
	}
	var buf strings.Builder
	if err := t.Execute(&buf, data); err != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}

// roleInstructions resolves a role's own instructions: the inline
// orchestrator.roles.<role>.prompt when set, else the user file
// <promptDir>/orchestrate/roles/<role>.md, else "" (generic specialist).
func roleInstructions(role, promptDir, inlinePrompt string) string {
	if inlinePrompt != "" {
		return inlinePrompt
	}
	if promptDir == "" {
		return ""
	}
	fromFile, err := prompts.LoadOrchestrateRolePrompt(role, promptDir)
	if err != nil {
		return ""
	}
	return fromFile
}

// acquire returns the pooled agent for the role — reused WITH its accumulated
// conversation content — or creates a fresh one. The default (fresh=false)
// keeps specialist agents minimal and context-preserving: sequential
// delegations to the same role continue the same conversation. fresh=true
// forces a brand-new agent with no prior context, honoring the delegate
// tool's explicit "new agent" choice.
func (f *runtimeAgentFactory) acquire(role string, maCfg multiagent.AgentConfig, fresh bool) (*agentic.Agent, error) {
	role = config.CanonicalOrchestratorRoleName(role)
	// The orchestrator role is NOT pooled here: the runtime now keeps ONE
	// orchestrator handle for the whole run (core/orchestrator C1), so the
	// factory builds it once and never sees a second acquisition. Specialists
	// are pooled for reuse across sequential delegations.
	if role != f.coordinatorRole() && !fresh {
		f.mu.Lock()
		if pool := f.pool[role]; len(pool) > 0 {
			pa := pool[0]
			f.pool[role] = pool[1:]
			f.mu.Unlock()
			return pa.agent, nil
		}
		f.mu.Unlock()
	}
	return f.adapter.pool.CreateEphemeralAgent(role, maCfg)
}

// release returns a non-orchestrator agent to the idle pool, keeping at most
// ONE agent per role so the agent set stays minimal. The kept agent retains
// its conversation content for reuse by the next default delegation; a
// freshly-created agent replaces any previously-pooled one so the most
// recently used specialist is the one retained.

func (f *runtimeAgentFactory) release(role string, agent *agentic.Agent, maCfg multiagent.AgentConfig) {
	role = config.CanonicalOrchestratorRoleName(role)
	if role == f.coordinatorRole() {
		return
	}
	pa := pooledAgent{agent: agent, cfg: maCfg}
	f.mu.Lock()
	if len(f.pool[role]) == 0 {
		f.pool[role] = append(f.pool[role], pa)
	} else {
		f.pool[role][0] = pa
	}
	f.mu.Unlock()
}

// handleSteeringSource adapts a handle's canonical Steering queue to
// agentic.SteeringSource so mid-turn steering is polled from the same queue
// RunTurn flushes at turn boundaries (M2.1 single-destination ownership).
type handleSteeringSource struct {
	q *core.SteeringQueue
}

// Drain flushes pending steering texts from the handle queue.
func (s handleSteeringSource) Drain() []string {
	if s.q == nil {
		return nil
	}
	return s.q.Flush()
}

// newHandle creates a populated AgentHandle and, for the orchestrator role,
// injects the delegate tool.
func (f *runtimeAgentFactory) newHandle(role, model string, agent *agentic.Agent, maCfg multiagent.AgentConfig) *orchestrator.AgentHandle {
	role = config.CanonicalOrchestratorRoleName(role)
	rcfg := f.oCfg.Roles[role]
	h := orchestrator.NewAgentHandle("", role, model)
	h.Provider = resolveRoleProvider(rcfg, f.adapter.liveCfg())
	h.Thinking = string(agent.ReasoningEffort())
	h.Run = func(ctx context.Context, prompt string) error {
		// Bind the steering source strictly for THIS Run on this handle so a
		// pooled agent reused by a later handle never drains a stale queue,
		// including on error or cancellation exits.
		agent.SetSteeringSource(handleSteeringSource{q: h.Steering})
		defer agent.SetSteeringSource(nil)
		return agent.Run(ctx, prompt)
	}

	if role == f.coordinatorRole() {
		roles := delegateRoles(f.oCfg)
		summaries := make(map[string]string, len(roles))
		for _, r := range roles {
			summaries[r] = roleDescription(r, f.oCfg.Roles[r].Prompt)
		}
		agent.SetTools(coordinatorHandleTools(agent.Tools(), *f.rt, roles, summaries))
	}
	return h
}

// coordinatorHandleTools returns the coordinator's pool tools (already filtered
// to the role's AllowedTools by CreateEphemeralAgent) plus delegate, rework, and
// ask_user, deduplicated by tool name so reuse never registers duplicates.
func coordinatorHandleTools(cur []agentic.Tool, rt *orchestrator.Runtime, roles []string, summaries map[string]string) []agentic.Tool {
	reserved := map[string]bool{"delegate": true, "rework": true, "ask_user": true}
	seen := map[string]bool{}
	out := make([]agentic.Tool, 0, len(cur)+3)
	for _, t := range cur {
		if t == nil {
			continue
		}
		name := t.Schema().Name
		if reserved[name] || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, t)
	}
	return append(out,
		&OrchestratorDelegateTool{Runtime: rt, Roles: roles, RoleSummaries: summaries},
		&OrchestratorReworkTool{Runtime: rt, Roles: roles, RoleSummaries: summaries},
		&OrchestratorAskUserTool{Runtime: rt},
	)
}

// liveStatsInterval bounds how often in-flight token stats reach the TUI
// during a streaming turn. Tuned for visible live progress without flooding.
const liveStatsInterval = 200 * time.Millisecond

// applyOutputEvent translates an agentic.OutputEvent into AgentStats updates
// and runtime events. It is safe to call from the agent's observer goroutine.
func applyOutputEvent(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	if h == nil {
		return
	}
	switch ev.Type {
	case agentic.EventToolCall:
		applyToolCall(h, rt, ev)
	case agentic.EventToolResult:
		applyToolResult(h, rt, ev)
	case agentic.EventTokenStats:
		applyTokenStats(h, rt, ev)
	case agentic.EventContextStats:
		applyContextStats(h, rt, ev)
	case agentic.EventContent:
		if isUserSteeringDrainedEvent(ev) {
			if rt != nil {
				rt.RecordAgentSteeringDrained(h, ev.Text)
			}
			return
		}
		applyContent(h, rt, ev)
	}
}

// isUserSteeringDrainedEvent reports whether ev is the user message the agent
// appends to its history tail when weaving mid-turn steering between stream
// rounds. It must be detected BEFORE applyContent's assistant-role filter so
// the live view retires the matching pending bubble and renders the steer line
// once, without ever folding the text into assistant output.
func isUserSteeringDrainedEvent(ev agentic.OutputEvent) bool {
	return ev.Role == agentic.User && ev.Text != "" && isSteeringDrained(&ev)
}

func applyToolCall(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	// Only the complete (non-delta) call is a tool call: streamed input
	// deltas are chunks of ONE call and must not inflate the counter (a single
	// delegate call reported 54 tool calls in a real run).
	if !ev.IsDelta {
		h.Stats.IncToolCall()
	}
	if rt != nil {
		rt.RecordAgentToolCall(h, ev.ToolName, ev.ToolInput, ev.ToolCallID, ev.IsDelta)
	}
}

func applyToolResult(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	if rt != nil {
		rt.RecordAgentToolResult(h, ev.ToolCallID, ev.Text, !isErrorResult(ev.Text))
	}
}

func applyTokenStats(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	if ev.Timings != nil {
		h.Stats.AddUsage(ev.Timings.PromptN, ev.Timings.PredictedN,
			ev.Timings.CacheReadTokens, ev.Timings.CacheWriteTokens)
	}
	// Push a throttled live stats event so the TUI table updates in real
	// time during long turns (not just at turn end).
	if rt != nil {
		rt.EmitLiveStats(h, liveStatsInterval)
	}
}

func applyContextStats(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	if ev.ContextStats == nil {
		return
	}
	h.Stats.SetContext(ev.ContextStats.EstimatedTokens, ev.ContextStats.ProjectedTokens, ev.ContextStats.MaxTokens, ev.ContextStats.AutoMax)
	if rt != nil {
		rt.EmitLiveStats(h, liveStatsInterval)
	}
}

func applyContent(h *orchestrator.AgentHandle, rt *orchestrator.Runtime, ev agentic.OutputEvent) {
	if ev.Role != agentic.Assistant || ev.Text == "" || rt == nil {
		return
	}
	switch ev.State {
	case agentic.StateThinking:
		rt.RecordAgentThinking(h, ev.Text)
	case agentic.StateContent:
		rt.RecordAgentMessage(h, ev.Text)
	}
}

// isErrorResult reports whether a tool result text should be treated as failed
// or as a synthetic guardrail message. Guardrail messages (budget exceeded,
// duplicate call hints, loop guardrails) are not real tool results and are
// rendered as warnings rather than successful results.
func isErrorResult(s string) bool {
	trimmed := strings.TrimSpace(s)
	return strings.HasPrefix(trimmed, "Error:") || agentic.IsGuardrailResult(s)
}

// OrchestratorDelegateTool is the tool the orchestrator agent uses to delegate
// a sub-task to a specialist role. It calls Runtime.Delegate, which acquires a
// bounded-pool slot, runs one turn, and returns the sub-agent's answer.
//
// It is distinct from multiagent.DelegateTool (the foreground-orchestrator
// delegator) and lives here so core/orchestrator stays free of agentic imports.
//
// The tool keeps a short per-role conversation history so the orchestrator can
// continue a specialist conversation across multiple delegate calls instead of
// fire-and-forgetting each one. Each new call to the same role receives the
// previous task/response pairs as context, capped to avoid flooding the model.
type OrchestratorDelegateTool struct {
	agentic.BaseTool
	Runtime *orchestrator.Runtime
	// Roles enumerates the roles the orchestrator may delegate to (excludes
	// "orchestrator" itself), populated from config so the schema enum is exact.
	Roles []string
	// RoleSummaries maps role name to a short prompt-based summary so the
	// model sees what each role does without inspecting code. Optional.
	RoleSummaries map[string]string
}

func (t *OrchestratorDelegateTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name: "delegate",
		Description: delegationToolDescription(
			"Delegate a sub-task to a specialist agent role. The specialist runs asynchronously; the tool returns immediately so you can end your turn. The specialist's output will be available in your next turn. The specialist sees ONLY this task text, so make it self-contained.",
			t.Roles, t.RoleSummaries,
		),
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"role": map[string]any{
					"type":        "string",
					"description": "The role to delegate to (must be one of the enum values)",
					"enum":        t.Roles,
				},
				"task": map[string]any{
					"type":        "string",
					"description": "Self-contained brief for the sub-agent: goal, known findings with exact file paths, scope/constraints (what not to touch), deliverables, and verification criteria",
				},
				"new_agent": map[string]any{
					"type":        "boolean",
					"description": "If true, use a brand-new agent with no prior context for this task (default false: reuse the role's agent and its accumulated context).",
				},
			},
			"required": []string{"role", "task"},
		},
	}
}

func (t *OrchestratorDelegateTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

func (t *OrchestratorDelegateTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	var params struct {
		Role     string `json:"role"`
		Task     string `json:"task"`
		NewAgent bool   `json:"new_agent"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}
	if params.Role == "" || params.Task == "" {
		return "", fmt.Errorf("role and task are required")
	}
	if t.Runtime == nil {
		return "", fmt.Errorf("orchestrator runtime unavailable")
	}

	// Conversation-style hub: the specialist runs in a background goroutine
	// after the orchestrator's planning turn ends. The runtime waits for all
	// async delegations before the synthesis turn, so the orchestrator does not
	// block here. Default to reusing the role's pooled agent; new_agent=true
	// requests a fresh, clean-slate specialist.
	out, err := t.Runtime.DelegateAsync(ctx, params.Role, params.Task, orchestrator.AcquireOptions{Fresh: params.NewAgent})
	if err != nil {
		return "", err
	}
	if out == "" {
		out = fmt.Sprintf("[%s] task delegated.", params.Role)
	}
	return out, nil
}

// delegateRoles returns the roles the orchestrator may delegate to (everything
// except "orchestrator"), used to populate the DelegateTool and ReworkTool
// schema enums.
func delegateRoles(oCfg config.OrchestratorConfig) []string {
	norm := config.NormalizeOrchestratorRoles(oCfg.Roles)
	coord := config.ResolveEntryRole(oCfg, norm)
	roles := make([]string, 0, len(norm))
	for name := range norm {
		if name == coord {
			continue
		}
		roles = append(roles, name)
	}
	sort.Strings(roles)
	return roles
}

// OrchestratorReworkTool is the tool the orchestrator agent uses to ask a
// specialist to revise its previous output. It is a semantic variant of
// delegate_to that makes the intent explicit.
type OrchestratorReworkTool struct {
	agentic.BaseTool
	Runtime *orchestrator.Runtime
	// Roles enumerates the roles the orchestrator may ask to rework.
	Roles []string
	// RoleSummaries maps role name to a short summary for the tool description.
	RoleSummaries map[string]string
}

func (t *OrchestratorReworkTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name: "rework",
		Description: delegationToolDescription(
			"Ask a specialist role to revise its previous output based on your feedback. The specialist runs asynchronously and its revised output will be available in the next turn. Reference exact issues and file paths.",
			t.Roles, t.RoleSummaries,
		),
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"role": map[string]any{
					"type":        "string",
					"description": "The role to ask for a revision",
					"enum":        t.Roles,
				},
				"feedback": map[string]any{
					"type":        "string",
					"description": "Concrete feedback explaining what needs to be changed",
				},
				"new_agent": map[string]any{
					"type":        "boolean",
					"description": "If true, use a brand-new agent with no prior context for this revision (default false: reuse the role's agent).",
				},
			},
			"required": []string{"role", "feedback"},
		},
	}
}

func (t *OrchestratorReworkTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

func (t *OrchestratorReworkTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	var params struct {
		Role     string `json:"role"`
		Feedback string `json:"feedback"`
		NewAgent bool   `json:"new_agent"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}
	if params.Role == "" || params.Feedback == "" {
		return "", fmt.Errorf("role and feedback are required")
	}
	if t.Runtime == nil {
		return "", fmt.Errorf("orchestrator runtime unavailable")
	}

	out, err := t.Runtime.ReworkAsync(ctx, params.Role, params.Feedback, orchestrator.AcquireOptions{Fresh: params.NewAgent})
	if err != nil {
		return "", err
	}
	if out == "" {
		out = fmt.Sprintf("[%s] rework requested.", params.Role)
	}
	return out, nil
}

// OrchestratorAskUserTool is the tool the orchestrator agent uses to ask the
// user a clarifying question. The runtime pauses the loop until the user
// answers.
type OrchestratorAskUserTool struct {
	agentic.BaseTool
	Runtime *orchestrator.Runtime
}

func (t *OrchestratorAskUserTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "ask_user",
		Description: "Ask the user a clarifying question when you need more information to proceed. The conversation will pause until the user answers.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"question": map[string]any{
					"type":        "string",
					"description": "The question to ask the user",
				},
			},
			"required": []string{"question"},
		},
	}
}

func (t *OrchestratorAskUserTool) Execute(input string) (string, error) {
	return t.ExecuteContext(context.Background(), input)
}

func (t *OrchestratorAskUserTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	var params struct {
		Question string `json:"question"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}
	if params.Question == "" {
		return "", fmt.Errorf("question is required")
	}
	if t.Runtime == nil {
		return "", fmt.Errorf("orchestrator runtime unavailable")
	}

	t.Runtime.AskUser(params.Question)
	return "Question sent to user; the conversation will continue after they answer.", nil
}

// delegationToolDescription appends a deterministic, sorted "Available roles"
// block to base when role summaries (or roles) are provided. Keeps enum order
// untouched and output stable across schema serializations.
func delegationToolDescription(base string, roles []string, summaries map[string]string) string {
	list := append([]string(nil), roles...)
	if len(list) == 0 && len(summaries) > 0 {
		for r := range summaries {
			list = append(list, r)
		}
	}
	if len(list) == 0 {
		return base
	}
	sort.Strings(list)
	var b strings.Builder
	b.WriteString(base)
	b.WriteString("\n\nAvailable roles:\n")
	seen := map[string]bool{}
	for _, r := range list {
		if seen[r] {
			continue
		}
		seen[r] = true
		summary := summaries[r]
		if summary == "" {
			summary = "specialist role"
		}
		fmt.Fprintf(&b, "- %s: %s\n", r, summary)
	}
	return strings.TrimRight(b.String(), "\n")
}

// resolveRoleProvider returns the provider id for an orchestrator role.
// Precedence: role's explicit provider → provider of role's model in live
// models[] (by id or wire model name) → live ActiveProvider.
func resolveRoleProvider(rcfg config.OrchestratorRole, cfg *config.Config) string {
	if cfg == nil {
		return rcfg.Provider
	}
	return cfg.ResolveProviderPrecedence(rcfg.Provider, rcfg.Model, "", cfg.ActiveProvider)
}

// telClientAdapter adapts *telemetry.Client (Record(name, map[string]string))
// to the orchestrator.Telemetry interface (Track(event, map[string]any)).
type telClientAdapter struct {
	client *telemetry.Client
}

// Track converts the props to string metadata and forwards to Record.
func (t *telClientAdapter) Track(event string, props map[string]any) {
	if t == nil || t.client == nil {
		return
	}
	meta := make(map[string]string, len(props))
	for k, v := range props {
		meta[k] = fmt.Sprintf("%v", v)
	}
	t.client.Record(event, meta)
}
