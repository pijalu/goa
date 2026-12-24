// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	gorole "github.com/pijalu/goa/internal/role"
)

// runtimeEnabledGate backs Enabled bool struct literals with an atomic runtime
// flag: the plain field is read ONLY inside sync.Once on first use (never
// written after construction) so SetEnabled/IsEnabled are race-free alongside
// concurrent Execute calls and legacy `Enabled: true` literals keep working.
type runtimeEnabledGate struct {
	once  sync.Once
	value atomic.Bool
}

func (g *runtimeEnabledGate) set(v, legacyField bool) {
	g.once.Do(func() { g.value.Store(legacyField) })
	g.value.Store(v)
}

func (g *runtimeEnabledGate) get(legacyField bool) bool {
	g.once.Do(func() { g.value.Store(legacyField) })
	return g.value.Load()
}

// RequestReviewTool allows the main agent to request a code review
// from the companion sub-agent via the AgentPool and AgentBus.
type RequestReviewTool struct {
	agentic.BaseTool
	Pool         *AgentPool
	Orchestrator *ForegroundOrchestrator
	// Enabled is the initial execution gate for struct literals. After
	// construction use SetEnabled/IsEnabled (which never write Enabled).
	Enabled bool
	gate    runtimeEnabledGate

	// ids mints per-role delegation ids (`dlg-<role>-<NN>`) so the review's
	// stream is attributable to its own per-delegation view (T4). Shared with
	// DelegateTool's minter shape; concurrency-safe.
	ids delegationIDMinter

	mu           sync.RWMutex
	teamReviewFn func(ctx context.Context, content string) (string, error)
}

// SetTeamReviewFunc installs (or clears with nil) the active-team review
// override. When set, review runs through the team quorum coordinator and its
// text is returned directly as the tool result (no sendToMain duplicate).
func (t *RequestReviewTool) SetTeamReviewFunc(fn func(ctx context.Context, content string) (string, error)) {
	t.mu.Lock()
	t.teamReviewFn = fn
	t.mu.Unlock()
}

func (t *RequestReviewTool) teamReviewFunc() func(ctx context.Context, content string) (string, error) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.teamReviewFn
}

// SetEnabled updates the runtime execution gate atomically.
func (t *RequestReviewTool) SetEnabled(enabled bool) {
	t.gate.set(enabled, t.Enabled)
}

// IsEnabled reports the effective runtime execution gate.
func (t *RequestReviewTool) IsEnabled() bool {
	return t.gate.get(t.Enabled)
}

func (t *RequestReviewTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        "request_review",
		Description: "Request a code review from the companion agent.",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"content": map[string]any{
					"type":        "string",
					"description": "The code or implementation to review",
				},
			},
			"required": []string{"content"},
		},
	}
}

// Deferred reports that request_review's schema is withheld from the eager
// block and reached through the `tool` proxy (B57). It is an opt-in-heavy
// companion tool; core tools stay eager.
func (*RequestReviewTool) Deferred() bool { return true }

// delegationContext returns the orchestrator's cancellation context when
// available, else a background context.
func delegationContext(orch *ForegroundOrchestrator) context.Context {
	if orch != nil {
		return orch.Context()
	}
	return context.Background()
}

// emitDelegationState nil-safely reports a delegation lifecycle transition so
// tools stay correct when the orchestrator is not wired yet.
func emitDelegationState(orch *ForegroundOrchestrator, role, delegationID, state, errMsg string) {
	if orch != nil {
		orch.EmitDelegationState(role, delegationID, state, errMsg)
	}
}

// beginDelegation binds delegationID to role for the run's duration and marks
// the delegation running. The returned func clears the binding (defer it).
func beginDelegation(orch *ForegroundOrchestrator, role, delegationID string) func() {
	if orch == nil {
		return func() {}
	}
	orch.SetActiveDelegation(role, delegationID)
	orch.EmitDelegationState(role, delegationID, DelegationRunning, "")
	return func() { orch.ClearActiveDelegation(role, delegationID) }
}

func (t *RequestReviewTool) Execute(input string) (string, error) {
	return t.executeReview(delegationContext(t.Orchestrator), input)
}

// ExecuteContext implements agentic.ContextTool so team review rounds inherit
// the calling main turn's cancellation context.
func (t *RequestReviewTool) ExecuteContext(ctx context.Context, input string) (string, error) {
	return t.executeReview(ctx, input)
}

func (t *RequestReviewTool) executeReview(ctx context.Context, input string) (string, error) {
	if !t.IsEnabled() {
		return "", fmt.Errorf("agent-driven workflows are disabled. Enable with /companion:on, or use framework-driven companion mode with /companion:framework")
	}
	var params struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}

	if params.Content == "" {
		return "", fmt.Errorf("content is required")
	}
	if t.Pool == nil {
		return "", fmt.Errorf("agent pool not configured")
	}
	if ctx == nil {
		ctx = delegationContext(t.Orchestrator)
	}
	if fn := t.teamReviewFunc(); fn != nil {
		return fn(ctx, params.Content)
	}

	releaseRun := t.Pool.LockRoleRun(gorole.Companion)
	defer releaseRun()

	companion, err := t.Pool.GetOrCreate(gorole.Companion)
	if err != nil {
		return "", fmt.Errorf("create companion: %w", err)
	}

	// Mint a stable id for THIS review and bind it to the companion role for
	// the run's duration, so the review's streamed messages carry it and land
	// in their own per-delegation transcript (T4 — same seam as delegate_to).
	delegationID := t.ids.mint(gorole.Companion)
	defer beginDelegation(t.Orchestrator, gorole.Companion, delegationID)()

	if err := runFreshRoleTurn(ctx, companion, params.Content); err != nil {
		emitDelegationState(t.Orchestrator, gorole.Companion, delegationID, DelegationFailed, err.Error())
		return "", fmt.Errorf("companion run: %w", err)
	}

	review := collectAgentOutput(t.Pool, gorole.Companion)
	if review == "" {
		emitDelegationState(t.Orchestrator, gorole.Companion, delegationID, DelegationCompleted, "")
		return fmt.Sprintf(`{"status":"review_complete","id":"%s","message":"no review output"}`, delegationID), nil
	}

	if err := sendToMain(t.Pool, gorole.Companion, review); err != nil {
		emitDelegationState(t.Orchestrator, gorole.Companion, delegationID, DelegationFailed, err.Error())
		return "", fmt.Errorf("send review to main: %w", err)
	}
	emitDelegationState(t.Orchestrator, gorole.Companion, delegationID, DelegationCompleted, "")
	return fmt.Sprintf(`{"status":"review_complete","id":"%s"}`, delegationID), nil
}

// DelegateTool allows the main agent to delegate a task to a sub-agent.
type DelegateTool struct {
	agentic.BaseTool
	Orchestrator *ForegroundOrchestrator
	Pool         *AgentPool
	// Enabled is the initial execution gate for struct literals. After
	// construction use SetEnabled/IsEnabled (which never write Enabled).
	Enabled bool
	gate    runtimeEnabledGate

	mu sync.RWMutex // guards RoleNamesFunc, ConfigFunc, ActiveTeamFunc, delegationAllowedFn

	// RoleNamesFunc optionally supplies dynamic target role names (such as
	// defined/active team member names). When nil, built-in roles plus existing
	// pool roles are accepted. Schema() calls it fresh on every invocation so
	// the role enum never goes stale across team changes. Read under mu.
	RoleNamesFunc func() []string
	// ConfigFunc returns live config for tools.delegate_to bindings and team
	// member defaults. Nil defaults to Pool.GoaConfig(). Read under mu.
	ConfigFunc func() *config.Config
	// ActiveTeamFunc optionally returns the active team name (session/overrides)
	// ahead of cfg.Teams.Active for team member default lookup. Read under mu.
	ActiveTeamFunc func() string
	// delegationAllowedFn optionally checks team delegation policy for a target
	// role before any role binding, pool lock, or sub-agent creation. A nil
	// function means allow. Read under mu.
	delegationAllowedFn func(agentRole string) (bool, string)

	// ids mints per-role delegation ids (`dlg-<role>-<NN>`). Keyed by role so
	// two concurrent delegations to DIFFERENT roles never collide, and two to
	// the SAME role get 01/02/… in call order. Concurrency-safe.
	ids delegationIDMinter
}

// SetRoleNamesFunc sets the dynamic target role name provider for delegate_to.
func (t *DelegateTool) SetRoleNamesFunc(fn func() []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.RoleNamesFunc = fn
}

// SetConfigFunc sets the live config provider for delegate_to bindings.
func (t *DelegateTool) SetConfigFunc(fn func() *config.Config) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ConfigFunc = fn
}

// SetActiveTeamFunc sets the active team name provider for member defaults.
func (t *DelegateTool) SetActiveTeamFunc(fn func() string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.ActiveTeamFunc = fn
}

// SetDelegationAllowedFunc sets the runtime policy predicate consulted on
// delegate_to Execute calls before pool locking or agent creation. Nil clears
// the hook (default allow). Thread-safe.
func (t *DelegateTool) SetDelegationAllowedFunc(fn func(agentRole string) (bool, string)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.delegationAllowedFn = fn
}

func (t *DelegateTool) delegationAllowedFunc() func(string) (bool, string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.delegationAllowedFn
}

func (t *DelegateTool) checkDelegationPolicy(agentName string) error {
	fn := t.delegationAllowedFunc()
	if fn == nil {
		return nil
	}
	allow, reason := fn(agentName)
	if allow {
		return nil
	}
	if strings.TrimSpace(reason) == "" {
		reason = fmt.Sprintf("delegation to %q is disabled by the active team policy", agentName)
	}
	return fmt.Errorf("%s", reason)
}

// SetEnabled updates the runtime execution gate atomically.
func (t *DelegateTool) SetEnabled(enabled bool) {
	t.gate.set(enabled, t.Enabled)
}

// IsEnabled reports the effective runtime execution gate.
func (t *DelegateTool) IsEnabled() bool {
	return t.gate.get(t.Enabled)
}

// AllowedAgentNames returns the sorted deduplicated set of configured target
// names: built-ins (coder, companion, planner) union non-empty RoleNamesFunc
// entries. Pool-only cached roles are accepted additionally by Execute.
func (t *DelegateTool) AllowedAgentNames() []string {
	seen := map[string]bool{}
	var names []string
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			names = append(names, s)
		}
	}
	for _, r := range delegateBuiltinRoleNames() {
		add(r)
	}
	t.mu.RLock()
	fn := t.RoleNamesFunc
	t.mu.RUnlock()
	if fn != nil {
		for _, r := range fn() {
			add(r)
		}
	}
	sort.Strings(names)
	return names
}

func delegateBuiltinRoleNames() []string {
	return []string{gorole.Coder, gorole.Companion, gorole.Planner}
}

// delegationIDMinter allocates `dlg-<role>-<NN>` ids. The per-role counter is
// created lazily and incremented atomically, so ids are unique across
// concurrent calls without a global lock. Shared by DelegateTool and
// RequestReviewTool (T4) so a delegate_to and a request_review for the same
// role never collide either.
type delegationIDMinter struct {
	seq sync.Map // role string → *atomic.Int64
}

// mint returns the next unique `dlg-<role>-<NN>` id for a role.
func (m *delegationIDMinter) mint(role string) string {
	v, _ := m.seq.LoadOrStore(role, &atomic.Int64{})
	n := v.(*atomic.Int64).Add(1)
	return fmt.Sprintf("dlg-%s-%02d", role, n)
}

// mintDelegationID returns the next unique `dlg-<role>-<NN>` id for a role.
// Kept as a thin wrapper over the shared minter (T0 tests exercise it
// directly).
func (t *DelegateTool) mintDelegationID(role string) string {
	return t.ids.mint(role)
}

// Schema builds a fresh schema (maps and slices) on every call. The agent enum
// is computed dynamically from AllowedAgentNames; `agent` is canonical and
// `role` is an optional alias (static required lists only `task` so role-only
// calls pass schema validation; Execute enforces agent-or-role presence).
func (t *DelegateTool) Schema() agentic.ToolSchema {
	allowed := t.AllowedAgentNames()
	return agentic.ToolSchema{
		Name:        "delegate_to",
		Description: "Delegate a task to a specific sub-agent (built-ins: coder, companion, planner, plus defined team member names).",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"agent": map[string]any{
					"type":        "string",
					"description": "Canonical target role to delegate to: a built-in role (coder, companion, planner) or a defined team member name. Model, provider, and thinking level resolve from tools.delegate_to bindings (roles.<target> over tool defaults, then role defaults and live session values).",
					"enum":        append([]string(nil), allowed...),
				},
				"role": map[string]any{
					"type":        "string",
					"description": "Optional alias of agent (same built-in and team member targets and tools.delegate_to bindings). If both agent and role are set, they must match.",
					"enum":        append([]string(nil), allowed...),
				},
				"task": map[string]any{
					"type":        "string",
					"description": "The task description for the sub-agent",
				},
			},
			"required": []string{"task"},
		},
	}
}

func resolveDelegateTargetName(agent, roleAlias string) (string, error) {
	if agent != "" && roleAlias != "" && agent != roleAlias {
		return "", fmt.Errorf("agent and role must match when both are provided (got agent=%q, role=%q)", agent, roleAlias)
	}
	if agent == "" {
		return roleAlias, nil
	}
	return agent, nil
}

func (t *DelegateTool) isAllowedExecuteTarget(target string) bool {
	if containsString(t.AllowedAgentNames(), target) {
		return true
	}
	return t.Pool != nil && containsString(t.Pool.Roles(), target)
}

func (t *DelegateTool) configFn() func() *config.Config {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.ConfigFunc
}

func (t *DelegateTool) activeTeamFn() func() string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.ActiveTeamFunc
}

func (t *DelegateTool) applyDelegateBinding(target string) {
	lcfg := LivePoolConfig(t.configFn(), t.Pool)
	if lcfg == nil || t.Pool == nil {
		return
	}
	roleDefault := t.delegateRoleDefault(lcfg, target)
	if b, ok := ResolveToolRoleBindingWithDefault(lcfg, lcfg.Tools.DelegateTo, target, roleDefault); ok {
		t.Pool.ApplyRoleBinding(target, b)
	}
}

func (t *DelegateTool) delegateRoleDefault(lcfg *config.Config, target string) config.ModelBinding {
	if b, ok := findTeamMemberBinding(lcfg.Teams.Definitions, t.activeTeamName(lcfg), target); ok {
		return b
	}
	return lcfg.MultiAgentRoleDefault(target)
}

func (t *DelegateTool) activeTeamName(lcfg *config.Config) string {
	if fn := t.activeTeamFn(); fn != nil {
		if name := fn(); name != "" {
			return name
		}
	}
	if lcfg != nil {
		return lcfg.Teams.Active
	}
	return ""
}

func findTeamMemberBinding(defs map[string]config.TeamDefinition, activeTeam, target string) (config.ModelBinding, bool) {
	if activeTeam != "" {
		if def, ok := defs[activeTeam]; ok {
			if b, found := memberBindingInDef(def, target); found {
				return b, true
			}
		}
	}
	for _, name := range sortedDefinitionNames(defs) {
		if name == activeTeam {
			continue
		}
		if b, found := memberBindingInDef(defs[name], target); found {
			return b, true
		}
	}
	return config.ModelBinding{}, false
}

func sortedDefinitionNames(defs map[string]config.TeamDefinition) []string {
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func memberBindingInDef(def config.TeamDefinition, target string) (config.ModelBinding, bool) {
	members, err := def.ResolvedMembers()
	if err != nil {
		return config.ModelBinding{}, false
	}
	for _, rm := range members {
		if rm.Name == target {
			return config.ModelBinding{Provider: rm.Member.Provider, Model: rm.Member.Model, ThinkingLevel: rm.Member.ThinkingLevel}, true
		}
	}
	return config.ModelBinding{}, false
}

func (t *DelegateTool) Execute(input string) (string, error) {
	if !t.IsEnabled() {
		return "", fmt.Errorf("agent-driven workflows are disabled. Enable with /companion:on, or use framework-driven companion mode with /companion:framework")
	}
	var params struct {
		Agent string `json:"agent"`
		Role  string `json:"role"`
		Task  string `json:"task"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil {
		return "", fmt.Errorf("invalid input: %w", err)
	}

	agentName, err := resolveDelegateTargetName(params.Agent, params.Role)
	if err != nil {
		return "", err
	}
	if agentName == "" {
		return "", fmt.Errorf("agent is required")
	}
	if params.Task == "" {
		return "", fmt.Errorf("task is required")
	}
	if t.Pool == nil {
		return "", fmt.Errorf("agent pool not configured")
	}
	if !t.isAllowedExecuteTarget(agentName) {
		return "", fmt.Errorf("unknown agent role %q (valid targets: %s)", agentName, strings.Join(t.AllowedAgentNames(), ", "))
	}
	if err := t.checkDelegationPolicy(agentName); err != nil {
		return "", err
	}

	releaseRun := t.Pool.LockRoleRun(agentName)
	defer releaseRun()

	t.applyDelegateBinding(agentName)

	subAgent, err := t.Pool.GetOrCreate(agentName)
	if err != nil {
		return "", fmt.Errorf("create sub-agent %q: %w", agentName, err)
	}

	// Mint a stable id for THIS delegation; runDelegation binds it to the role
	// for the run's duration so streamed messages are attributable. Additive to
	// the ack JSON (`id` field); the full DelegationRegistry is out of scope.
	delegationID := t.mintDelegationID(agentName)
	if err := t.runDelegation(subAgent, agentName, params.Task, delegationID); err != nil {
		return "", err
	}
	return fmt.Sprintf(`{"status":"completed","agent":"%s","id":"%s"}`, agentName, delegationID), nil
}

// runDelegation executes one delegated sub-agent run under a minted delegation
// id: it binds the id to the role on the orchestrator (so emitKind stamps it
// onto the streamed OrchestratorMessages), brackets the run with delegation
// lifecycle markers (running → completed|failed — the T4 bug-2 fix so a
// delegation is visible from creation and a failure always leaves a terminal
// marker), runs the agent, and — for the companion role — forwards its output
// back to the main agent.
// runDelegation executes one delegated sub-agent run under a minted delegation
// id, bracketed by running→completed|failed lifecycle events. A per-delegation
// steering queue is bound for the duration of the run and attached to the
// sub-agent as its SteeringSource: user input typed on the delegation's tab
// (routed via ForegroundOrchestrator.SteerDelegation) is drained by the agent
// between stream rounds — the same mid-turn weaving the main agent gets.
func (t *DelegateTool) runDelegation(subAgent *agentic.Agent, role, task, delegationID string) error {
	defer beginDelegation(t.Orchestrator, role, delegationID)()

	// Bind mid-turn steering for this run; unbind + detach afterwards so a
	// reused pooled agent never keeps draining a dead delegation's queue.
	if t.Orchestrator != nil {
		if q := t.Orchestrator.BindDelegationSteering(delegationID); q != nil {
			subAgent.SetSteeringSource(q)
			defer func() {
				subAgent.SetSteeringSource(nil)
				t.Orchestrator.UnbindDelegationSteering(delegationID)
			}()
		}
	}

	ctx := delegationContext(t.Orchestrator)
	err := runFreshRoleTurn(ctx, subAgent, task)
	if err != nil {
		emitDelegationState(t.Orchestrator, role, delegationID, DelegationFailed, err.Error())
		return fmt.Errorf("%s execution failed: %w", role, err)
	}
	emitDelegationState(t.Orchestrator, role, delegationID, DelegationCompleted, "")

	// Relay the sub-agent's final output back to the main agent for EVERY
	// role — previously only the companion's output was relayed, so
	// planner/coder results vanished and the caller kept re-delegating (RC-3).
	// Best effort: a relay failure must not fail an already-successful run.
	if output := collectAgentOutput(t.Pool, role); output != "" {
		_ = sendToMain(t.Pool, role, output)
	}
	return nil
}

// runFreshRoleTurn resets runaway-loop repeat counters for a fresh external
// instruction on a pooled role agent (same contract as AgentManager's human
// turns and goal_driver's turns), so independent tasks never accumulate repeat
// strikes against unrelated earlier answers and latch the shared role stopped.
// Runaway loops within the task's own multi-round turn still latch normally.
// Caller must hold Pool.LockRoleRun(role) for the duration of this call.
func runFreshRoleTurn(ctx context.Context, a *agentic.Agent, input string) error {
	a.ResetLoopStop()
	return a.Run(ctx, input)
}

func collectAgentOutput(pool *AgentPool, role string) string {
	agent := pool.Get(role)
	if agent == nil {
		return ""
	}
	history := agent.GetHistory()
	if len(history) == 0 {
		return ""
	}
	for i := len(history) - 1; i >= 0; i-- {
		msg := history[i]
		if msg.Role == agentic.Assistant && msg.Content != "" {
			return msg.Content
		}
	}
	return ""
}

func sendToMain(pool *AgentPool, role, content string) error {
	if pool.agentBus == nil {
		return fmt.Errorf("agent bus not configured")
	}
	if role == "" {
		role = gorole.Companion
	}
	return pool.agentBus.Send(context.Background(), agentic.CommMessage{
		From:    role,
		To:      gorole.Main,
		Content: fmt.Sprintf("Message from %s:\n```\n%s\n```", role, content),
	})
}

// AgentDrivenTools returns the agent-driven tool set.
//
// Agent-Driven architecture: the main LLM agent decides when to invoke
// multi-agent workflows by calling these tools as part of its reasoning.
// Contrast with Framework-Driven where the user explicitly triggers
// workflows via slash commands.
//
// Tools:
//   - request_review — agent asks the companion sub-agent to critique output
//   - delegate_to    — agent hands a task to coder/companion/planner
//
// These tools are registered on the main agent's tool list so the LLM can
// call them during a turn. When the LLM emits a tool call, the tool executes
// the corresponding workflow through the ForegroundOrchestrator.
//
// The user controls whether agent-driven workflows are active via:
//
//	/agent-driven:on  — allow the LLM to call these tools
//	/agent-driven:off — reject tool calls with a helpful message
//
// Safety: if orchestrator/pool are nil, tools return descriptive errors
// instead of panicking, so they can be registered early and wired later.
func AgentDrivenTools(orch *ForegroundOrchestrator, pool *AgentPool) []agentic.Tool {
	return []agentic.Tool{
		&RequestReviewTool{Pool: pool, Orchestrator: orch},
		&DelegateTool{Orchestrator: orch, Pool: pool},
	}
}
