// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/event"
	gorole "github.com/pijalu/goa/internal/role"
	"github.com/pijalu/goa/multiagent"
)

// teamSessionController adapts *core.AgentManager + the provider manager to
// team.SessionController (TEAMS.md §4.2 step 3). Model switches go through
// pm.SetActive + am.SetSessionModel + am.SetStreamOptions (never writing
// c.cfg.ActiveProvider/ActiveModel directly on the live path, and never
// persisting model/mode/thinking/agent-driven state to disk or state store).
// The last switched pair is tracked under mu so CurrentModel() snapshots and
// restores read session state rather than shared config fields.
type teamSessionController struct {
	cfg *config.Config
	pm  core.ProviderManager
	am  *core.AgentManager

	// goalMode optionally receives session-only defaults.turn_budget overrides
	// while a team governs the session (never persisted to goals.default_turn_budget).
	goalMode *goal.GoalMode

	// cfgFn optionally supplies the current config (live-config seam for
	// Micro-goal 6); nil falls back to cfg.
	cfgFn func() *config.Config

	mu          sync.Mutex
	curInit     bool
	curProvider string
	curModel    string
}

func (c *teamSessionController) SetConfigProvider(fn func() *config.Config) {
	c.cfgFn = fn
}

func (c *teamSessionController) config() *config.Config {
	if c.cfgFn != nil {
		if cfg := c.cfgFn(); cfg != nil {
			return cfg
		}
	}
	return c.cfg
}

func (c *teamSessionController) SwitchModel(providerID, modelID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg := c.config()
	curProvider, curModel := c.currentLocked()
	pid := providerID
	if pid == "" {
		// A team member with no explicit provider: binds on the provider its
		// model is configured for (same semantics as /model's
		// providerIDForModel); only when the model names no provider do we
		// keep the session's current provider.
		pid = providerIDForModelConfig(cfg, modelID)
	}
	if pid == "" {
		pid = curProvider
	}
	if _, ok := modelByID(cfg, modelID); !ok && modelID != curModel {
		return fmt.Errorf("model %q not found in models list", modelID)
	}
	if c.pm == nil {
		// Headless construction without a provider manager: config-only view
		// update (e.g. startup config tests with no live subsystems).
		if cfg != nil {
			cfg.ActiveProvider, cfg.ActiveModel = pid, modelID
		}
	} else {
		if err := c.pm.SetActive(pid, modelID); err != nil {
			return fmt.Errorf("switch to %s: %w", modelID, err)
		}
		if c.am != nil {
			if mdl, err := c.pm.ResolveActiveModel(); err == nil {
				c.am.SetSessionModel(mdl)
			}
			c.am.SetStreamOptions(c.pm.BuildStreamOptions())
		}
	}
	c.curProvider, c.curModel, c.curInit = pid, modelID, true
	return nil
}

func (c *teamSessionController) CurrentModel() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentLocked()
}

// currentLocked returns the tracked session pair (once set) or the config's
// initial active pair before the first team switch. Caller holds c.mu.
func (c *teamSessionController) currentLocked() (string, string) {
	if c.curInit {
		return c.curProvider, c.curModel
	}
	if cfg := c.config(); cfg != nil {
		return cfg.ActiveProvider, cfg.ActiveModel
	}
	return "", ""
}

// SessionTurnBudget returns the session-only new-goal turn budget override.
func (c *teamSessionController) SessionTurnBudget() int {
	if c.goalMode == nil {
		return 0
	}
	return c.goalMode.SessionTurnBudget()
}

// SetSessionTurnBudget sets (or clears with 0) the session-only turn budget override.
func (c *teamSessionController) SetSessionTurnBudget(n int) {
	if c.goalMode != nil {
		c.goalMode.SetSessionTurnBudget(n)
	}
}

func (c *teamSessionController) CurrentMode() internal.ModeState {
	if c.am == nil {
		if cfg := c.config(); cfg != nil {
			return cfg.DefaultModeState()
		}
		return internal.ModeState{}
	}
	return c.am.CurrentMode()
}

// SetMode applies team mode state to the runtime session only (team mode
// overrides are session-scoped and never persisted to state.json).
func (c *teamSessionController) SetMode(ms internal.ModeState) error {
	return c.SetSessionMode(ms)
}

// SetSessionMode implements team.SessionModeController.
func (c *teamSessionController) SetSessionMode(ms internal.ModeState) error {
	if c.am != nil {
		c.am.SetSessionMode(ms)
	}
	return nil
}

// SetThinkingLevel applies a team thinking level to the runtime session only.
func (c *teamSessionController) SetThinkingLevel(level string) error {
	return c.SetSessionThinkingLevel(level)
}

// SetSessionThinkingLevel implements team.SessionThinkingController.
func (c *teamSessionController) SetSessionThinkingLevel(level string) error {
	if c.am == nil {
		return nil
	}
	return c.am.SetSessionThinkingLevel(level)
}

func (c *teamSessionController) CurrentThinkingLevel() string {
	if c.am != nil {
		return c.am.GetThinkingLevel()
	}
	if cfg := c.config(); cfg != nil {
		return string(cfg.GetThinkingLevel("main_agent"))
	}
	return ""
}

// AgentDrivenEnabled reports the runtime agent-driven gate state.
func (c *teamSessionController) AgentDrivenEnabled() bool {
	return c.am != nil && c.am.AgentDrivenEnabled()
}

// SetSessionAgentDrivenEnabled implements team.SessionAgentDrivenController
// (runtime gate + system prompt only; user's persisted preference untouched).
func (c *teamSessionController) SetSessionAgentDrivenEnabled(enabled bool) error {
	if c.am == nil {
		return nil
	}
	return c.am.SetSessionAgentDrivenEnabled(enabled)
}

// SuppressModelPersistence implements team.ModelPersistenceGuard (RC-5):
// while a team governs the session model, saving active_provider/active_model
// to config files is gated so the team's model is never persisted as the
// user's saved choice.
func (c *teamSessionController) SuppressModelPersistence(suppressed bool) {
	if c.am != nil {
		c.am.SetModelPersistenceSuppressed(suppressed)
	}
}

// modelByID reports whether a model ID exists in the config.
func modelByID(cfg *config.Config, id string) (config.ModelConfig, bool) {
	if cfg == nil {
		return config.ModelConfig{}, false
	}
	for _, m := range cfg.Models {
		if m.ID == id {
			return m, true
		}
	}
	return config.ModelConfig{}, false
}

// providerIDForModelConfig returns the provider ID a model is configured
// for. Returns "" when the model is not configured or names no provider —
// callers then fall back to their legacy default. The rule itself lives on
// config.Config.ProviderIDForModel so this host never drifts from /model and
// the CLI override path.
func providerIDForModelConfig(cfg *config.Config, modelID string) string {
	return cfg.ProviderIDForModel(modelID)
}

// teamPoolConfigurer adapts *multiagent.AgentPool to team.PoolConfigurer.
type teamPoolConfigurer struct {
	pool *multiagent.AgentPool
}

func (p *teamPoolConfigurer) ApplyMember(role string, cfg multiagent.AgentConfig) error {
	if p.pool == nil {
		return nil
	}
	p.pool.SetConfig(role, cfg)
	return nil
}

func (p *teamPoolConfigurer) RoleConfig(role string) multiagent.AgentConfig {
	if p.pool == nil {
		return multiagent.AgentConfig{}
	}
	return p.pool.RoleConfig(role)
}

func (p *teamPoolConfigurer) Evict(role string) {
	if p.pool != nil {
		p.pool.Evict(role)
	}
}

// teamReviewController adapts the companion subsystem (*core.AgentManager +
// *multiagent.ForegroundOrchestrator) to team.ReviewController (§4.2 step 5).
// All policy flags are applied through non-persisting session setters.
// Gated policies delegate to applyGated (Micro-goal 5 replaces its body with
// the real WorkflowCompanionGated runtime without touching ApplyReview).
type teamReviewController struct {
	am   *core.AgentManager
	orch *multiagent.ForegroundOrchestrator

	pool              *multiagent.AgentPool
	projectDir        string
	requestReviewTool *multiagent.RequestReviewTool
	teamDefFn         func() (config.TeamDefinition, bool)
	gitHeadFn         func(ctx context.Context, dir string) string

	mu             sync.Mutex
	gatedTriggers  []string // triggers of last applied gated policy, reported by CurrentReview
	lastTeamDef    config.TeamDefinition
	lastTeamDefSet bool
}

func (r *teamReviewController) ApplyReview(policy string, triggers []string) error {
	r.mu.Lock()
	r.lastTeamDefSet = false
	r.mu.Unlock()
	def := config.TeamDefinition{
		Review:      policy,
		ReviewGates: config.TeamReviewGates{Triggers: append([]string(nil), triggers...)},
	}
	return r.applyDefinition(def)
}

// ApplyReviewDefinition implements team.DefinitionReviewController so the
// full team definition (including ReviewGates quorum) reaches applyGated.
func (r *teamReviewController) ApplyReviewDefinition(def config.TeamDefinition) error {
	r.mu.Lock()
	r.lastTeamDef = def
	r.lastTeamDefSet = true
	r.mu.Unlock()
	return r.applyDefinition(def)
}

// CurrentReviewDefinition lets TeamManager snapshot the full applied team
// definition (quorum, reviewers, gates) so restore re-applies the exact policy.
func (r *teamReviewController) CurrentReviewDefinition() (config.TeamDefinition, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastTeamDef, r.lastTeamDefSet
}

func (r *teamReviewController) setRequestReviewOverride(fn func(ctx context.Context, content string) (string, error)) {
	if r.requestReviewTool != nil {
		r.requestReviewTool.SetTeamReviewFunc(fn)
	}
}

func (r *teamReviewController) applyDefinition(def config.TeamDefinition) error {
	policy := def.EffectiveReview()
	if policy == "" {
		policy = team.ReviewApplyOff
	}
	switch policy {
	case team.ReviewApplyAgent:
		if len(def.Reviewers()) > 0 {
			r.setRequestReviewOverride(r.runTeamRequestReview)
		} else {
			r.setRequestReviewOverride(nil)
		}
		return r.applySessionReviewPolicy(multiagent.WorkflowAgentDriven, true)
	case team.ReviewApplyFramework:
		r.setRequestReviewOverride(nil)
		return r.applySessionReviewPolicy(multiagent.WorkflowCompanionMinor, false)
	case team.ReviewApplyGated:
		r.setRequestReviewOverride(nil)
		return r.applyGated(def)
	case team.ReviewApplyOff:
		r.setRequestReviewOverride(nil)
		return r.applySessionReviewPolicy(multiagent.WorkflowInactive, false)
	default:
		return fmt.Errorf("unknown review policy %q", policy)
	}
}

func (r *teamReviewController) applySessionReviewPolicy(mode multiagent.WorkflowMode, agentDriven bool) error {
	r.setGatedTriggers(nil)
	if r.orch != nil {
		r.orch.SetReviewGate(nil)
		r.orch.SetMode(mode)
	}
	if r.am == nil {
		return nil
	}
	if err := r.am.SetSessionAgentDrivenEnabled(agentDriven); err != nil {
		return err
	}
	return r.am.InjectCompanionReview(agentDriven)
}

// applyGated applies the gated review policy session-only, attaching a real
// ReviewGate (configured triggers, reviewers, quorum) to WorkflowCompanionGated.
func (r *teamReviewController) applyGated(def config.TeamDefinition) error {
	triggers := append([]string(nil), def.ReviewGates.Triggers...)
	if len(triggers) == 0 {
		triggers = []string{config.TeamTriggerTurnEnd}
	}
	r.setGatedTriggers(triggers)
	roles := reviewerRoleNames(def)
	gate := &multiagent.ReviewGate{
		Triggers:  triggers,
		Quorum:    def.EffectiveQuorum(),
		Reviewers: roles,
		RunFn:     r.runGatedReviewer,
		Deliver:   func(ctx context.Context, res multiagent.ReviewRoundResult) { r.deliverGatedResult(ctx, res) },
	}
	if slices.Contains(triggers, config.TeamTriggerFileCommit) && r.projectDir != "" {
		headFn := r.gitHeadFn
		if headFn == nil {
			headFn = defaultGitHEAD
		}
		gate.SeedGitHEAD(headFn(context.Background(), r.projectDir))
	}
	if r.orch != nil {
		r.orch.SetReviewGate(gate)
		r.orch.SetMode(multiagent.WorkflowCompanionGated)
	}
	if r.am == nil {
		return nil
	}
	if err := r.am.SetSessionAgentDrivenEnabled(false); err != nil {
		return err
	}
	return r.am.InjectCompanionReview(false)
}

func reviewerRoleNames(def config.TeamDefinition) []string {
	var roles []string
	for _, rm := range def.Reviewers() {
		roles = append(roles, rm.Name)
	}
	if len(roles) == 0 {
		roles = []string{gorole.Companion}
	}
	return roles
}

func (r *teamReviewController) runGatedReviewer(ctx context.Context, reviewer string) (string, error) {
	sig, _ := multiagent.TriggerSignalFromContext(ctx)
	return multiagent.RunRoleReview(ctx, r.pool, r.orch, reviewer, buildGatedReviewPrompt(sig))
}

// deliverGatedResult mirrors minor review's channel: silent on pass/cancel,
// consolidated findings via append-only bus feedback on changes requested.
func (r *teamReviewController) deliverGatedResult(ctx context.Context, res multiagent.ReviewRoundResult) {
	if ctx == nil || ctx.Err() != nil || res.Err != nil || res.Pass || strings.TrimSpace(res.Feedback) == "" {
		return
	}
	if r.orch == nil {
		return
	}
	if err := r.orch.DeliverReviewFeedback(ctx, res.Feedback); err != nil && !errors.Is(err, context.Canceled) {
		log.Printf("team gated review feedback delivery: %v", err)
	}
}

func (r *teamReviewController) currentTeamDef() (config.TeamDefinition, bool) {
	if r.teamDefFn != nil {
		if def, ok := r.teamDefFn(); ok {
			return def, true
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lastTeamDef, r.lastTeamDefSet
}

// runTeamRequestReview is the request_review TeamReviewFunc override while a
// team with review: agent and reviewers is active. Returns text as tool result.
func (r *teamReviewController) runTeamRequestReview(ctx context.Context, content string) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	def, ok := r.currentTeamDef()
	roles := reviewerRoleNames(def)
	quorum := config.TeamQuorumAll
	if ok {
		quorum = def.EffectiveQuorum()
	}
	res := multiagent.RunQuorumReview(ctx, roles, quorum, func(rctx context.Context, role string) (string, error) {
		return multiagent.RunRoleReview(rctx, r.pool, r.orch, role, content)
	})
	if res.Err != nil {
		return "", res.Err
	}
	if res.Pass {
		return "Team review quorum approved (no changes requested).", nil
	}
	return res.Feedback, nil
}

func (r *teamReviewController) setGatedTriggers(triggers []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.gatedTriggers = append([]string(nil), triggers...)
}

func (r *teamReviewController) CurrentReview() (string, []string) {
	if r.orch == nil {
		return "", nil
	}
	switch r.orch.Mode() {
	case multiagent.WorkflowAgentDriven:
		return team.ReviewApplyAgent, nil
	case multiagent.WorkflowCompanionMinor:
		return team.ReviewApplyFramework, nil
	case multiagent.WorkflowCompanionGated:
		r.mu.Lock()
		defer r.mu.Unlock()
		return team.ReviewApplyGated, append([]string(nil), r.gatedTriggers...)
	default:
		return "", nil
	}
}

// teamMemberApplier builds pool AgentConfigs for team members: per-member
// model/provider, §3.6 thinking resolution, and mode-derived tool allowlist
// (mirrors configureRoleModels' resolveAllowed).
type teamMemberApplier struct {
	cfg          *config.Config
	modeRegistry *core.ModeRegistry

	// cfgFn optionally supplies the current config (live-config seam for
	// Micro-goal 6); nil falls back to cfg.
	cfgFn func() *config.Config
}

func (a *teamMemberApplier) SetConfigProvider(fn func() *config.Config) {
	a.cfgFn = fn
}

func (a *teamMemberApplier) config() *config.Config {
	if a.cfgFn != nil {
		if cfg := a.cfgFn(); cfg != nil {
			return cfg
		}
	}
	return a.cfg
}

func (a *teamMemberApplier) MemberConfig(def config.TeamDefinition, rm config.ResolvedMember) (multiagent.AgentConfig, error) {
	if rm.Member.Model == "" {
		return multiagent.AgentConfig{}, fmt.Errorf("member %q has no model", rm.Name)
	}
	cfg := a.config()
	// A member with no explicit provider: binds on the provider its model is
	// configured for, so pool members land on the right endpoint. When the
	// model names no provider either, ProviderID stays empty and the pool
	// keeps its legacy default wiring.
	providerID := rm.Member.Provider
	if providerID == "" {
		providerID = providerIDForModelConfig(cfg, rm.Member.Model)
	}
	thinking := ""
	if cfg != nil {
		thinking = cfg.TeamMemberThinking(def, rm)
	}
	ac := multiagent.AgentConfig{
		ModelName:       rm.Member.Model,
		ProviderID:      providerID,
		ReasoningEffort: agentic.ReasoningEffort(thinking),
	}
	if rm.Member.Mode != "" && a.modeRegistry != nil {
		if spec, err := a.modeRegistry.Resolve(internal.MajorMode(rm.Member.Mode)); err == nil && len(spec.AllowedTools) > 0 {
			ac.AllowedTools = spec.AllowedTools
		}
	}
	return ac, nil
}

// applyStartupTeam activates the configured teams.active (RC-4): the saved
// selection is APPLIED at boot so the configured team is real from the first
// turn — previously the config value was inert and the team stayed hidden
// until manually activated. Failures flash a warning; the session continues
// without the team (same as a missing team definition).
func (s *subsystems) applyStartupTeam() {
	name := ""
	if s != nil && s.liveConfig() != nil {
		name = s.liveConfig().Teams.Active
	}
	if name == "" || s.teamManager == nil {
		return
	}
	if err := s.teamManager.Activate(name); err != nil {
		log.Printf("warning: startup team activation %q failed: %v", name, err)
		if s.events != nil {
			select {
			case s.events.Chat <- event.ChatEvent{Flash: &event.Flash{Text: fmt.Sprintf("Team %q failed to activate: %v", name, err)}}:
			default:
			}
		}
	}
}

// teamChangeAnnouncement renders the chat flash for a team transition so no
// team activation/overlay/removal is ever hidden from the user (RC-4).
func teamChangeAnnouncement(effective, reason string) string {
	if reason == "overlay removed" && effective == "" {
		return "Team overlay removed — session model restored"
	}
	if effective == "" {
		return "Team deactivated — prior model/companion restored"
	}
	switch reason {
	case "overlay":
		return fmt.Sprintf("Team overlay active: %s (goal-scoped — governs until the bound goal ends)", effective)
	case "overlay removed":
		return fmt.Sprintf("Team overlay removed — team %s governs again", effective)
	default:
		return fmt.Sprintf("Team active: %s", effective)
	}
}

// newTeamManager constructs the TeamManager and its adapters (TEAMS-PLAN
// Phase 2 step 13). Nil pool/orchestrator/agentMgr are tolerated for
// headless construction; activation then reduces to config-level switches.
func newTeamManager(cfg *config.Config, pm core.ProviderManager, agentMgr *core.AgentManager, pool *multiagent.AgentPool, orch *multiagent.ForegroundOrchestrator, modeRegistry *core.ModeRegistry, emitLog func(string, map[string]any), configure ...func(*teamSessionController, *teamReviewController)) *team.Manager {
	rc := &teamReviewController{am: agentMgr, orch: orch, pool: pool}
	sc := &teamSessionController{cfg: cfg, pm: pm, am: agentMgr}
	for _, fn := range configure {
		if fn != nil {
			fn(sc, rc)
		}
	}
	return team.NewManager(
		cfg,
		sc,
		&teamPoolConfigurer{pool: pool},
		rc,
		&teamMemberApplier{cfg: cfg, modeRegistry: modeRegistry},
		emitLog,
	)
}

// appTeamManagerConfigure builds the teamManager configure option for
// assembleSubsystems without nesting closures inside the subsystems literal
// (keeps assembleSubsystems cognitive complexity low). tmFn supplies the
// constructed *team.Manager once assembly completes.
func appTeamManagerConfigure(goalManager *core.GoalManager, projectDir string, requestReviewTool *multiagent.RequestReviewTool, tmFn func() *team.Manager) func(*teamSessionController, *teamReviewController) {
	return func(sc *teamSessionController, rc *teamReviewController) {
		if goalManager != nil {
			sc.goalMode = goalManager.Mode
		}
		rc.projectDir = projectDir
		rc.requestReviewTool = requestReviewTool
		rc.teamDefFn = func() (config.TeamDefinition, bool) {
			if tm := tmFn(); tm != nil {
				return tm.EffectiveDefinition()
			}
			return config.TeamDefinition{}, false
		}
	}
}
