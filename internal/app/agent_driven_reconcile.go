// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"sort"
	"sync"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
)

// agentDrivenToolWantEnabled computes the single effective enabled state for a
// request_review or delegate_to singleton from three inputs. Truth table:
//
//	cfgOn  sessionOn  explicitOff → want
//	false  false      false       → false
//	false  false      true        → false
//	false  true       false       → true
//	false  true       true        → false
//	true   false      false       → true
//	true   false      true        → true
//	true   true       false       → true
//	true   true       true        → true
func agentDrivenToolWantEnabled(cfgOn, sessionOn, explicitOff bool) bool {
	return cfgOn || (sessionOn && !explicitOff)
}

// agentDrivenToolReconciler keeps one request_review and one delegate_to
// singleton's runtime gate and registry membership in sync across config flags,
// session agent-driven state, and explicit user toggles. refresh runs outside mu.
type agentDrivenToolReconciler struct {
	mu          sync.Mutex
	explicitOff map[string]bool
	registry    *tools.ToolRegistry
	rr          *multiagent.RequestReviewTool
	dt          *multiagent.DelegateTool
	cfg         func() *config.Config
	sessionOn   func() bool
	refresh     func()
}

func newAgentDrivenToolReconciler(registry *tools.ToolRegistry, rr *multiagent.RequestReviewTool, dt *multiagent.DelegateTool, cfgFn func() *config.Config, sessionOnFn func() bool, refreshFn func()) *agentDrivenToolReconciler {
	return &agentDrivenToolReconciler{
		registry:    registry,
		rr:          rr,
		dt:          dt,
		explicitOff: map[string]bool{},
		cfg:         cfgFn,
		sessionOn:   sessionOnFn,
		refresh:     refreshFn,
	}
}

func (r *agentDrivenToolReconciler) reconcile() {
	r.mu.Lock()
	r.reconcileLocked(nil)
	r.mu.Unlock()
	r.runRefresh()
}

func (r *agentDrivenToolReconciler) reconcileWithConfig(cfg *config.Config) {
	r.mu.Lock()
	r.reconcileLocked(cfg)
	r.mu.Unlock()
	r.runRefresh()
}

// explicitToggle records an explicit user toggle for name (after the caller
// updated the config flag) and reconciles the singleton pair.
func (r *agentDrivenToolReconciler) explicitToggle(name string, enabled bool) {
	r.mu.Lock()
	if agentDrivenToolName(name) {
		if r.explicitOff == nil {
			r.explicitOff = map[string]bool{}
		}
		r.explicitOff[name] = !enabled
	}
	r.reconcileLocked(nil)
	r.mu.Unlock()
	r.runRefresh()
}

// onAgentDrivenChanged reacts to agent-driven session state changes. A fresh
// activation (enabled == true) clears prior session explicit-off overrides.
func (r *agentDrivenToolReconciler) onAgentDrivenChanged(enabled bool) {
	r.mu.Lock()
	if enabled {
		r.explicitOff = make(map[string]bool)
	}
	r.reconcileLocked(nil)
	r.mu.Unlock()
	r.runRefresh()
}

func (r *agentDrivenToolReconciler) reconcileLocked(cfg *config.Config) {
	if cfg == nil && r.cfg != nil {
		cfg = r.cfg()
	}
	sessionOn := false
	if r.sessionOn != nil {
		sessionOn = r.sessionOn()
	}
	cfgRR, cfgDT := false, false
	if cfg != nil {
		cfgRR = cfg.Tools.Enabled.RequestReview
		cfgDT = cfg.Tools.Enabled.DelegateTo
	}
	applyAgentDrivenToolState(r.registry, "request_review", r.rr, agentDrivenToolWantEnabled(cfgRR, sessionOn, r.explicitOff["request_review"]))
	applyAgentDrivenToolState(r.registry, "delegate_to", r.dt, agentDrivenToolWantEnabled(cfgDT, sessionOn, r.explicitOff["delegate_to"]))
}

func (r *agentDrivenToolReconciler) runRefresh() {
	if r.refresh != nil {
		r.refresh()
	}
}

func applyAgentDrivenToolState(reg *tools.ToolRegistry, name string, t agentic.Tool, want bool) {
	if t == nil {
		return
	}
	if s, ok := t.(interface{ SetEnabled(bool) }); ok {
		s.SetEnabled(want)
	}
	if reg == nil {
		return
	}
	cur, present := reg.Get(name)
	if want {
		if !present || cur != t {
			reg.Register(t)
		}
		return
	}
	if present {
		reg.Unregister(name)
	}
}

func agentDrivenToolName(name string) bool {
	return name == "request_review" || name == "delegate_to"
}

func delegateRoleNamesFromConfig(lcfg *config.Config, teamMgr *team.Manager) []string {
	if lcfg == nil {
		return nil
	}
	seen := map[string]bool{}
	var names []string
	for _, n := range lcfg.ToolBindingRoleNames("delegate_to") {
		if n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, n := range activeTeamMemberNames(teamMgr) {
		if n != "" && !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

func activeTeamMemberNames(teamMgr *team.Manager) []string {
	if teamMgr == nil {
		return nil
	}
	active := teamMgr.EffectiveTeam()
	if active == "" {
		return nil
	}
	def, ok := teamMgr.Resolve(active)
	if !ok {
		return nil
	}
	members, err := def.ResolvedMembers()
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(members))
	for _, rm := range members {
		names = append(names, rm.Name)
	}
	return names
}

func configureDelegateToolResolvers(d *multiagent.DelegateTool, subs *subsystems) {
	if d == nil || subs == nil {
		return
	}
	d.SetRoleNamesFunc(func() []string {
		return delegateRoleNamesFromConfig(subs.liveConfig(), subs.teamManager)
	})
	d.SetConfigFunc(func() *config.Config {
		return subs.liveConfig()
	})
	d.SetActiveTeamFunc(func() string {
		if subs.teamManager != nil {
			return subs.teamManager.EffectiveTeam()
		}
		return ""
	})
}

func agentDrivenToolAvailabilityFn(subs *subsystems) func(string) bool {
	return func(name string) bool {
		if subs == nil || subs.toolRegistry == nil {
			return false
		}
		if _, ok := subs.toolRegistry.Get(name); !ok {
			return false
		}
		if name == "delegate_to" && !teamDelegationToolAvailable(subs) {
			return false
		}
		return agentDrivenSingletonEnabled(subs, name)
	}
}

func agentDrivenSingletonEnabled(subs *subsystems, name string) bool {
	switch name {
	case "request_review":
		return subs.requestReviewTool != nil && subs.requestReviewTool.IsEnabled()
	case "delegate_to":
		return subs.delegateTool != nil && subs.delegateTool.IsEnabled()
	default:
		return true
	}
}

func refreshAgentDrivenToolSurfaces(subs *subsystems) {
	if subs == nil || subs.agentMgr == nil {
		return
	}
	subs.agentMgr.SetToolAvailabilityFunc(agentDrivenToolAvailabilityFn(subs))
	_ = subs.agentMgr.SetTools(liveToolSetProvider(subs)())
}

func (s *subsystems) agentDrivenSingletonMutex() *sync.Mutex {
	s.pluginRTMu.Lock()
	defer s.pluginRTMu.Unlock()
	if s.agentDrivenEnsureMu == nil {
		s.agentDrivenEnsureMu = &sync.Mutex{}
	}
	return s.agentDrivenEnsureMu
}

func (s *subsystems) getAgentDrivenRec() *agentDrivenToolReconciler {
	mu := s.agentDrivenSingletonMutex()
	mu.Lock()
	defer mu.Unlock()
	return s.agentDrivenRec
}

func ensureAgentDrivenSingletons(subs *subsystems) {
	if subs == nil || subs.agentPool == nil {
		return
	}
	mu := subs.agentDrivenSingletonMutex()
	mu.Lock()
	defer mu.Unlock()
	fillMissingAgentDrivenPair(subs)
	wireAgentDrivenSingletonFields(subs)
	ensureAgentDrivenReconcilerLocked(subs)
}

func fillMissingAgentDrivenPair(subs *subsystems) {
	if subs.requestReviewTool != nil && subs.delegateTool != nil {
		return
	}
	for _, t := range multiagent.AgentDrivenTools(subs.foregroundOrch, subs.agentPool) {
		if rr, ok := t.(*multiagent.RequestReviewTool); ok && subs.requestReviewTool == nil {
			subs.requestReviewTool = rr
		}
		if dt, ok := t.(*multiagent.DelegateTool); ok && subs.delegateTool == nil {
			subs.delegateTool = dt
		}
	}
}

func wireAgentDrivenSingletonFields(subs *subsystems) {
	orch := subs.foregroundOrch
	if orch == nil {
		orch = subs.agentPool.Orchestrator()
	}
	rr := subs.requestReviewTool
	if rr.Pool == nil {
		rr.Pool = subs.agentPool
	}
	if rr.Orchestrator == nil {
		rr.Orchestrator = orch
	}
	dt := subs.delegateTool
	if dt.Pool == nil {
		dt.Pool = subs.agentPool
	}
	if dt.Orchestrator == nil {
		dt.Orchestrator = orch
	}
	configureDelegateToolResolvers(dt, subs)
}

func ensureAgentDrivenReconcilerLocked(subs *subsystems) {
	if subs.agentDrivenRec != nil {
		return
	}
	subs.agentDrivenRec = newAgentDrivenToolReconciler(
		subs.toolRegistry, subs.requestReviewTool, subs.delegateTool,
		func() *config.Config {
			if c := subs.liveConfig(); c != nil {
				return c
			}
			return subs.cfg
		},
		func() bool {
			return subs.agentMgr != nil && subs.agentMgr.AgentDrivenEnabled()
		},
		func() {
			refreshAgentDrivenToolSurfaces(subs)
		},
	)
}

func reconcileAgentDrivenTools(subs *subsystems, cfg *config.Config) {
	if subs == nil {
		return
	}
	ensureAgentDrivenSingletons(subs)
	if rec := subs.getAgentDrivenRec(); rec != nil {
		rec.reconcileWithConfig(cfg)
	}
}

func (s *subsystems) applyAgentDrivenToolExplicitToggle(name string, enabled bool) {
	if s == nil || !agentDrivenToolName(name) {
		return
	}
	ensureAgentDrivenSingletons(s)
	if rec := s.getAgentDrivenRec(); rec != nil {
		rec.explicitToggle(name, enabled)
	}
}

func finishAgentDrivenToolWiring(subs *subsystems, rec *agentDrivenToolReconciler) {
	if subs == nil {
		return
	}
	ensureAgentDrivenSingletons(subs)
	if rec != nil {
		installAgentDrivenReconciler(subs, rec)
		rec.reconcile()
	} else {
		reconcileAgentDrivenTools(subs, nil)
	}
	if subs.agentMgr != nil {
		subs.agentMgr.SetToolAvailabilityFunc(agentDrivenToolAvailabilityFn(subs))
	}
}

// restoreAgentDrivenSessionState builds the startup reconciler and restores the
// session state using its callback. Refresh runs in finishAgentDrivenToolWiring
// once assembled subsystems exist (gates and registry are applied immediately).
func restoreAgentDrivenSessionState(toolRegistry *tools.ToolRegistry, agentMgr *core.AgentManager, snap core.SessionStateSnapshot, rr *multiagent.RequestReviewTool, dt *multiagent.DelegateTool, cfg *config.Config) *agentDrivenToolReconciler {
	rec := newAgentDrivenToolReconciler(toolRegistry, rr, dt,
		func() *config.Config { return cfg },
		agentMgr.AgentDrivenEnabled,
		nil)
	restoreSessionState(agentMgr, snap, rr, dt, cfg, rec.onAgentDrivenChanged)
	return rec
}

func installAgentDrivenReconciler(subs *subsystems, rec *agentDrivenToolReconciler) {
	mu := subs.agentDrivenSingletonMutex()
	mu.Lock()
	subs.agentDrivenRec = rec
	mu.Unlock()

	rec.mu.Lock()
	rec.registry = subs.toolRegistry
	rec.cfg = func() *config.Config {
		if c := subs.liveConfig(); c != nil {
			return c
		}
		return subs.cfg
	}
	rec.sessionOn = func() bool {
		return subs.agentMgr != nil && subs.agentMgr.AgentDrivenEnabled()
	}
	rec.refresh = func() { refreshAgentDrivenToolSurfaces(subs) }
	rec.mu.Unlock()
}
