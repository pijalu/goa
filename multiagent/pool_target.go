// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"fmt"
	"log"
	"reflect"
	"sync"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	gorole "github.com/pijalu/goa/internal/role"
)

// poolRoleTarget is one resolved sub-agent execution target. The model on
// agentic.Config.Model and the StreamOptions passed to StreamOptionsForRole are
// BOTH built from this single resolution so they never target different models.
type poolRoleTarget struct {
	mdl           provider.Model
	providerID    string // resolved provider config ID for stream options
	streamModelID string // model config ID (models[].id) or model name for stream options
	effort        agentic.ReasoningEffort
	roleEffortArg string // thinking level argument for StreamOptionsForRole
}

// poolAgentSpec fingerprints everything that determines a cached pool agent's
// model, provider, thinking effort, prompt, and tool/role configuration.
type poolAgentSpec struct {
	cfg          AgentConfig
	systemPrompt string
	modelID      string
	providerID   string
	streamModel  string
	effort       agentic.ReasoningEffort
	api          provider.Api
}

func samePoolAgentSpec(a, b poolAgentSpec) bool {
	return a.modelID == b.modelID &&
		a.providerID == b.providerID &&
		a.streamModel == b.streamModel &&
		a.effort == b.effort &&
		a.api == b.api &&
		a.systemPrompt == b.systemPrompt &&
		reflect.DeepEqual(a.cfg, b.cfg)
}

func makePoolAgentSpec(cfg AgentConfig, systemPrompt string, t poolRoleTarget) poolAgentSpec {
	return poolAgentSpec{
		cfg:          cfg,
		systemPrompt: systemPrompt,
		modelID:      t.mdl.ID,
		providerID:   t.providerID,
		streamModel:  t.streamModelID,
		effort:       t.effort,
		api:          t.mdl.Api,
	}
}

type poolTargetHooks struct {
	goaCfg           *config.Config
	fallbackModel    provider.Model
	modelFactory     func(string) (provider.Model, error)
	provModelFactory func(string, string) (provider.Model, error)
	defaultModelFn   func() provider.Model
	providerIDForFn  func() string
	effortForFn      func(string) agentic.ReasoningEffort
}

func (p *AgentPool) ensureMapsLocked() {
	if p.agents == nil {
		p.agents = make(map[string]*agentic.Agent)
	}
	if p.configs == nil {
		p.configs = make(map[string]AgentConfig)
	}
	if p.connectors == nil {
		p.connectors = make(map[string]*agentic.CommConnector)
	}
	if p.specs == nil {
		p.specs = make(map[string]poolAgentSpec)
	}
	if p.managedRoles == nil {
		p.managedRoles = make(map[string]bool)
	}
	if p.configGen == nil {
		p.configGen = make(map[string]uint64)
	}
	if p.roleRunLocks == nil {
		p.roleRunLocks = make(map[string]*sync.Mutex)
	}
}

func (p *AgentPool) snapshotTargetHooks() poolTargetHooks {
	p.mu.Lock()
	defer p.mu.Unlock()
	return poolTargetHooks{
		goaCfg:           p.Config,
		fallbackModel:    p.defaultModel,
		modelFactory:     p.ModelFactory,
		provModelFactory: p.ProviderModelFactory,
		defaultModelFn:   p.defaultModelProvider,
		providerIDForFn:  p.DefaultProviderIDFor,
		effortForFn:      p.ReasoningEffortFor,
	}
}

// GoaConfig returns the Goa configuration currently stored on the pool.
// Readers (including ReasoningEffortFor closures) read it under the pool lock.
func (p *AgentPool) GoaConfig() *config.Config {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Config
}

// LockRoleRun acquires the exclusive turn lock for role on this pool and returns
// its release function. Cached role agents are shared singletons, and calling
// agentic.Agent.Run concurrently on one instance is unsafe (its initial
// system-prompt emit and observer state transitions run outside a.mu, and
// overlapping callers otherwise enqueue into another caller's turn loop and
// return before their own task runs). Tool callers executing pooled role agents
// must hold this lock across binding/lookup, delegation-id binding, Run, and
// output collection for that role; different roles still run concurrently.
func (p *AgentPool) LockRoleRun(role string) func() {
	p.mu.Lock()
	p.ensureMapsLocked()
	m := p.roleRunLocks[role]
	if m == nil {
		m = &sync.Mutex{}
		p.roleRunLocks[role] = m
	}
	p.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// SetDefaultModel updates the fallback model used when no live default-model
// provider is available.
func (p *AgentPool) SetDefaultModel(mdl provider.Model) {
	p.mu.Lock()
	p.defaultModel = mdl
	p.mu.Unlock()
}

// SetDefaultModelProvider registers a live resolver for the session's main
// model. Roles with empty ModelName (or ModelMain) follow this model rather than
// the startup model captured in NewAgentPool.
func (p *AgentPool) SetDefaultModelProvider(fn func() provider.Model) {
	p.mu.Lock()
	p.defaultModelProvider = fn
	p.mu.Unlock()
}

// SetConfig sets the configuration for a role owned by the caller (not managed
// by ConfigureRoles). Cached agents for the role are invalidated when the
// effective configuration changes.
func (p *AgentPool) SetConfig(role string, cfg AgentConfig) {
	p.mu.Lock()
	p.ensureMapsLocked()
	changed := !reflect.DeepEqual(p.configs[role], cfg)
	delete(p.managedRoles, role)
	p.configs[role] = cfg
	var conns []*agentic.CommConnector
	if changed {
		p.configGen[role]++
		conns = p.removeCachedRoleLocked(role)
	}
	p.mu.Unlock()
	stopPoolConnectors(conns)
}

// ConfigureRoles reconciles the pool's managed role configurations in one lock
// acquisition. Roles present in roleCfgs are set and marked managed; previously
// managed roles omitted from roleCfgs are removed. Only roles whose AgentConfig
// actually changed (or were removed) have their cached agent evicted; unchanged
// roles and non-managed per-task roles (CreateTaskAgent / SetConfig keys) keep
// their cached agents and history. Connector teardown runs outside the lock.
func (p *AgentPool) ConfigureRoles(roleCfgs map[string]AgentConfig) {
	p.mu.Lock()
	p.ensureMapsLocked()
	conns := p.applyManagedRolesLocked(roleCfgs)
	p.mu.Unlock()
	stopPoolConnectors(conns)
}

func (p *AgentPool) applyManagedRolesLocked(roleCfgs map[string]AgentConfig) []*agentic.CommConnector {
	var conns []*agentic.CommConnector
	for role, rcfg := range roleCfgs {
		conns = append(conns, p.applyManagedRoleLocked(role, rcfg)...)
	}
	for role := range p.managedRoles {
		if _, keep := roleCfgs[role]; !keep {
			delete(p.managedRoles, role)
			delete(p.configs, role)
			p.configGen[role]++
			conns = append(conns, p.removeCachedRoleLocked(role)...)
		}
	}
	return conns
}

func (p *AgentPool) applyManagedRoleLocked(role string, rcfg AgentConfig) []*agentic.CommConnector {
	p.managedRoles[role] = true
	old, existed := p.configs[role]
	p.configs[role] = rcfg
	if !existed || reflect.DeepEqual(old, rcfg) {
		return nil
	}
	p.configGen[role]++
	return p.removeCachedRoleLocked(role)
}

// ConfigureRole sets a single role configuration and marks it managed by
// ConfigureRoles, without reconciling any other roles.
func (p *AgentPool) ConfigureRole(role string, cfg AgentConfig) {
	p.ConfigureRolesKeepOthers(map[string]AgentConfig{role: cfg})
}

// ConfigureRolesKeepOthers applies the given role configs without removing
// managed roles absent from roleCfgs.
func (p *AgentPool) ConfigureRolesKeepOthers(roleCfgs map[string]AgentConfig) {
	p.mu.Lock()
	p.ensureMapsLocked()
	var conns []*agentic.CommConnector
	for role, rcfg := range roleCfgs {
		conns = append(conns, p.applyManagedRoleLocked(role, rcfg)...)
	}
	p.mu.Unlock()
	stopPoolConnectors(conns)
}

// ApplyRoleBinding overlays the model, provider, and thinking fields of b onto
// role's existing pool config (preserving AllowedTools, SystemPrompt,
// Temperature and other policy fields) and evicts the cached agent only when one
// of those three fields changed.
func (p *AgentPool) ApplyRoleBinding(role string, b config.ModelBinding) {
	p.mu.Lock()
	p.ensureMapsLocked()
	rc := p.configs[role]
	rc.ModelName = b.Model
	rc.ProviderID = b.Provider
	rc.ReasoningEffort = agentic.ReasoningEffort(b.ThinkingLevel)
	var conns []*agentic.CommConnector
	if !reflect.DeepEqual(p.configs[role], rc) {
		p.configs[role] = rc
		p.configGen[role]++
		conns = p.removeCachedRoleLocked(role)
	}
	p.mu.Unlock()
	stopPoolConnectors(conns)
}

// removeCachedRoleLocked drops cached agent/spec/connector for role WITHOUT
// touching p.configs. Caller must hold p.mu and stop returned connectors after
// releasing p.mu.
func (p *AgentPool) removeCachedRoleLocked(role string) []*agentic.CommConnector {
	delete(p.agents, role)
	delete(p.specs, role)
	conn, ok := p.connectors[role]
	if !ok {
		return nil
	}
	delete(p.connectors, role)
	if conn == nil {
		return nil
	}
	return []*agentic.CommConnector{conn}
}

func (p *AgentPool) takeConnectorLocked(role string) *agentic.CommConnector {
	conn, ok := p.connectors[role]
	if !ok {
		return nil
	}
	delete(p.connectors, role)
	return conn
}

func stopPoolConnectors(conns []*agentic.CommConnector) {
	for _, c := range conns {
		if c != nil {
			c.Stop()
		}
	}
}

func (p *AgentPool) evictRole(role string) {
	p.mu.Lock()
	p.ensureMapsLocked()
	delete(p.agents, role)
	delete(p.configs, role)
	delete(p.specs, role)
	delete(p.managedRoles, role)
	p.configGen[role]++
	conn := p.takeConnectorLocked(role)
	p.mu.Unlock()
	if conn != nil {
		conn.Stop()
	}
}

func activeProviderID(h poolTargetHooks) string {
	if h.providerIDForFn != nil {
		if id := h.providerIDForFn(); id != "" {
			return id
		}
	}
	if h.goaCfg != nil {
		if h.goaCfg.ActiveProvider != "" {
			return h.goaCfg.ActiveProvider
		}
		if pc := h.goaCfg.GetActiveProviderConfig(); pc != nil {
			return pc.ID
		}
	}
	return ""
}

// activeModelConfigID returns the models[].id (or raw ActiveModel when not a
// listed model config ID) for the live active model.
func activeModelConfigID(h poolTargetHooks) string {
	if h.goaCfg == nil {
		return ""
	}
	if am := h.goaCfg.ActiveModel; am != "" {
		if mc := h.goaCfg.GetModelByID(am); mc != nil {
			return mc.ID
		}
		return am
	}
	if mc, err := h.goaCfg.GetActiveModelConfig(); err == nil {
		return mc.ID
	}
	return ""
}

func (h poolTargetHooks) factoryModel(providerID, modelName string) (provider.Model, bool) {
	if providerID != "" && h.provModelFactory != nil {
		if m, err := h.provModelFactory(providerID, modelName); err == nil && m.ID != "" {
			return m, true
		}
		return provider.Model{}, false
	}
	if h.modelFactory != nil {
		if m, err := h.modelFactory(modelName); err == nil && m.ID != "" {
			return m, true
		}
	}
	return provider.Model{}, false
}

func (h poolTargetHooks) liveDefaultModel(providerID string) provider.Model {
	if h.defaultModelFn != nil {
		if m := h.defaultModelFn(); m.ID != "" {
			return m
		}
	}
	if modelID := activeModelConfigID(h); modelID != "" {
		if m, ok := h.factoryModel(providerID, modelID); ok {
			return m
		}
	}
	return h.fallbackModel
}

func (p *AgentPool) resolveRoleTarget(cfg AgentConfig) poolRoleTarget {
	h := p.snapshotTargetHooks()
	inherit := cfg.ModelName == "" || cfg.ModelName == config.ModelMain
	mdl, providerID := resolveModelForConfig(h, cfg, inherit)
	p.rememberDefaultModel(inherit, mdl)
	providerID, streamModelID := resolveStreamIdentifiers(h, cfg, inherit, mdl, providerID)
	eff, roleArg := resolveTargetEffort(h, cfg, streamModelID)
	return poolRoleTarget{mdl: mdl, providerID: providerID, streamModelID: streamModelID, effort: eff, roleEffortArg: roleArg}
}

func (p *AgentPool) targetForModel(cfg AgentConfig, mdl provider.Model) poolRoleTarget {
	h := p.snapshotTargetHooks()
	inherit := cfg.ModelName == "" || cfg.ModelName == config.ModelMain
	providerID, streamModelID := resolveStreamIdentifiers(h, cfg, inherit, mdl, cfg.ProviderID)
	eff, roleArg := resolveTargetEffort(h, cfg, streamModelID)
	return poolRoleTarget{mdl: mdl, providerID: providerID, streamModelID: streamModelID, effort: eff, roleEffortArg: roleArg}
}

func (p *AgentPool) rememberDefaultModel(inherit bool, mdl provider.Model) {
	if !inherit || mdl.ID == "" {
		return
	}
	p.mu.Lock()
	p.defaultModel = mdl
	p.mu.Unlock()
}

func resolveModelForConfig(h poolTargetHooks, cfg AgentConfig, inherit bool) (provider.Model, string) {
	providerID := cfg.ProviderID
	if inherit {
		if providerID == "" {
			providerID = activeProviderID(h)
		}
		return h.liveDefaultModel(providerID), providerID
	}
	if providerID == "" && h.goaCfg != nil {
		providerID = h.goaCfg.ProviderForModel(cfg.ModelName)
	}
	if m, ok := h.factoryModel(providerID, cfg.ModelName); ok {
		return m, providerID
	}
	log.Printf("warning: model factory failed for provider %q model %q, using live default model", providerID, cfg.ModelName)
	return h.liveDefaultModel(providerID), providerID
}

func resolveStreamIdentifiers(h poolTargetHooks, cfg AgentConfig, inherit bool, mdl provider.Model, providerID string) (string, string) {
	mc := findModelConfigForTarget(h.goaCfg, providerID, cfg.ModelName, inherit, mdl.ID)
	streamModelID := ""
	if mc != nil {
		streamModelID = mc.ID
		if providerID == "" {
			providerID = mc.ProviderID
		}
	}
	if streamModelID == "" {
		if !inherit {
			streamModelID = cfg.ModelName
		} else {
			streamModelID = mdl.ID
		}
	}
	if streamModelID == "" {
		streamModelID = mdl.ID
	}
	if providerID == "" {
		providerID = activeProviderID(h)
	}
	return providerID, streamModelID
}

func resolveTargetEffort(h poolTargetHooks, cfg AgentConfig, streamModelID string) (agentic.ReasoningEffort, string) {
	if cfg.ReasoningEffort != "" {
		return cfg.ReasoningEffort, string(cfg.ReasoningEffort)
	}
	var eff agentic.ReasoningEffort
	if h.effortForFn != nil {
		eff = h.effortForFn(streamModelID)
	}
	if eff == "" && h.goaCfg != nil {
		eff = agentic.ReasoningEffort(h.goaCfg.ThinkingLevelForModel(streamModelID))
	}
	return eff, string(eff)
}

func findModelConfigForTarget(goaCfg *config.Config, providerID, modelName string, inherit bool, mdlID string) *config.ModelConfig {
	if goaCfg == nil {
		return nil
	}
	if !inherit && modelName != "" {
		if mc := goaCfg.GetModelByID(modelName); mc != nil {
			return mc
		}
		if mc := matchModelByAPIName(goaCfg, providerID, modelName); mc != nil {
			return mc
		}
	}
	if mc := matchModelByIDOrName(goaCfg, providerID, mdlID); mc != nil {
		return mc
	}
	return nil
}

func matchModelByAPIName(goaCfg *config.Config, providerID, name string) *config.ModelConfig {
	var fallback *config.ModelConfig
	for i := range goaCfg.Models {
		mc := &goaCfg.Models[i]
		if mc.Model != name || name == "" {
			continue
		}
		if providerID != "" && mc.ProviderID == providerID {
			return mc
		}
		if fallback == nil {
			fallback = mc
		}
	}
	return fallback
}

func matchModelByIDOrName(goaCfg *config.Config, providerID, mdlID string) *config.ModelConfig {
	if mdlID == "" {
		return nil
	}
	if mc := matchModelByScoped(goaCfg, providerID, mdlID, true); mc != nil {
		return mc
	}
	return matchModelByScoped(goaCfg, providerID, mdlID, false)
}

func matchModelByScoped(goaCfg *config.Config, providerID, idOrName string, scoped bool) *config.ModelConfig {
	for i := range goaCfg.Models {
		mc := &goaCfg.Models[i]
		if scoped && providerID != "" && mc.ProviderID != providerID {
			continue
		}
		if mc.ID == idOrName || (mc.Model != "" && mc.Model == idOrName) {
			return mc
		}
	}
	return nil
}

func forceStageRole(role string) bool {
	return role == gorole.Planner || role == gorole.Coder || role == gorole.Reviewer || role == gorole.Companion
}

func (p *AgentPool) buildRoleAgent(role string, cfg AgentConfig, ephemeral bool) *agentic.Agent {
	systemPrompt := p.resolveSystemPrompt(role, cfg)
	target := p.resolveRoleTarget(cfg)
	return p.newAgentWithTarget(role, cfg, systemPrompt, target, ephemeral)
}

func (p *AgentPool) newAgentWithTarget(role string, cfg AgentConfig, systemPrompt string, target poolRoleTarget, ephemeral bool) *agentic.Agent {
	var tools []agentic.Tool
	force := false
	if ephemeral {
		tools = p.baseToolsForConfig(role, cfg)
	} else {
		tools = p.toolsForRole(role, cfg.AllowedTools)
		force = forceStageRole(role)
	}
	ac := p.assembleConfigWithTarget(target.mdl, cfg, systemPrompt, tools, force, target)
	return agentic.NewAgent(ac)
}

func (p *AgentPool) assembleConfigWithTarget(mdl provider.Model, cfg AgentConfig, systemPrompt string, tools []agentic.Tool, forceToolUse bool, target poolRoleTarget) agentic.Config {
	opts := p.streamOptionsForTarget(target)
	if forceToolUse {
		opts.ToolChoice = "required"
		systemPrompt = appendToolDirective(systemPrompt, tools)
	}
	ac := agentic.Config{
		Model:              mdl,
		APIKey:             opts.APIKey,
		StreamOptions:      opts,
		SystemPrompt:       systemPrompt,
		Tools:              tools,
		AllowEmptyResponse: true,
		ReasoningEffort:    target.effort,
	}

	p.mu.Lock()
	sp := p.stickyProvider
	goaCfg := p.Config
	compFor := p.CompressionConfigFor
	p.mu.Unlock()
	ac.StickyProvider = sp

	p.inheritSafetyPolicy(&ac)
	p.applyGoaExecutionPolicy(&ac, goaCfg)
	if compFor != nil {
		ac.ContextCompression = compFor(target.streamModelID)
	} else if goaCfg != nil && (goaCfg.ContextCompression.EnabledValue() || goaCfg.ContextCompression.MaxTokens > 0) {
		ac.ContextCompression = legacyGlobalCompression(*goaCfg)
	}
	if cfg.IdleSummarize != nil {
		ac.ContextCompression.IdleSummarize = *cfg.IdleSummarize
	}
	return ac
}

func (p *AgentPool) applyGoaExecutionPolicy(ac *agentic.Config, goaCfg *config.Config) {
	if goaCfg == nil {
		return
	}
	if ac.ReasoningEffort == "" {
		ac.ReasoningEffort = agentic.ReasoningEffort(goaCfg.GetReasoningEffort())
	}
	ac.MaxToolRepeatTotal = goaCfg.Execution.MaxToolRepeatTotal
	ac.MaxToolRepeatConsecutive = goaCfg.Execution.MaxToolRepeatConsecutive
	ac.MaxToolCalls = goaCfg.Execution.MaxToolCalls
	ac.MaxToolErrorStreak = goaCfg.Execution.MaxToolErrorStreak
	ac.DisableToolBudget = goaCfg.Execution.DisableToolBudget
	ac.ToolCallLimitResetWindow = goaCfg.Execution.ToolCallLimitResetWindow
	ac.ToolResultAsUser = goaCfg.GetToolResultAsUser()
	ac.SkillExecutionMode = agentic.SkillExecutionMode(goaCfg.Skills.ExecutionMode)
}

func (p *AgentPool) streamOptionsForTarget(target poolRoleTarget) provider.StreamOptions {
	p.mu.Lock()
	sof := p.StreamOptionsForRole
	def := p.defaultOpts
	p.mu.Unlock()
	if sof != nil {
		return sof(target.providerID, target.streamModelID, target.roleEffortArg)
	}
	return def
}

func (p *AgentPool) createTaskAgent(role string, cfg AgentConfig) (*agentic.Agent, error) {
	systemPrompt := p.resolveSystemPrompt(role, cfg)
	target := p.resolveRoleTarget(cfg)
	spec := makePoolAgentSpec(cfg, systemPrompt, target)
	a := p.newAgentWithTarget(role, cfg, systemPrompt, target, false)

	p.mu.Lock()
	p.ensureMapsLocked()
	p.configs[role] = cfg
	p.configGen[role]++
	oldConn := p.takeConnectorLocked(role)
	p.agents[role] = a
	p.specs[role] = spec
	p.wireAgentBusLocked(role, a)
	onCreated := p.OnAgentCreated
	p.mu.Unlock()

	if oldConn != nil {
		oldConn.Stop()
	}
	if onCreated != nil {
		onCreated(role, a)
	}
	return a, nil
}

func (p *AgentPool) getOrCreateLive(role string) (*agentic.Agent, error) {
	for attempt := 0; attempt < 8; attempt++ {
		p.mu.Lock()
		p.ensureMapsLocked()
		cfg := p.configs[role]
		gen := p.configGen[role]
		cached := p.agents[role]
		cachedSpec := p.specs[role]
		_, hasSpec := p.specs[role]
		p.mu.Unlock()

		systemPrompt := p.resolveSystemPrompt(role, cfg)
		target := p.resolveRoleTarget(cfg)
		spec := makePoolAgentSpec(cfg, systemPrompt, target)

		if cached != nil && hasSpec && samePoolAgentSpec(cachedSpec, spec) && p.cachedRoleStillCurrent(role, cached, gen) {
			return cached, nil
		}
		a := p.newAgentWithTarget(role, cfg, systemPrompt, target, false)
		if got, done := p.publishBuiltRole(role, gen, a, spec); done {
			return got, nil
		}
	}
	return nil, fmt.Errorf("agent pool: role %q configuration changed continuously during creation", role)
}

func (p *AgentPool) cachedRoleStillCurrent(role string, cached *agentic.Agent, gen uint64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agents[role] == cached && p.configGen[role] == gen
}

func (p *AgentPool) publishBuiltRole(role string, gen uint64, a *agentic.Agent, spec poolAgentSpec) (*agentic.Agent, bool) {
	p.mu.Lock()
	if p.configGen[role] != gen {
		p.mu.Unlock()
		return nil, false
	}
	if existing := p.agents[role]; existing != nil && samePoolAgentSpec(p.specs[role], spec) {
		p.mu.Unlock()
		return existing, true
	}
	oldConn := p.takeConnectorLocked(role)
	p.agents[role] = a
	p.specs[role] = spec
	p.wireAgentBusLocked(role, a)
	onCreated := p.OnAgentCreated
	p.mu.Unlock()

	if oldConn != nil {
		oldConn.Stop()
	}
	if onCreated != nil {
		onCreated(role, a)
	}
	return a, true
}
