// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package multiagent

import (
	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
)

// LivePoolConfig returns cfgFn() when a non-nil config is provided, falling
// back to pool.GoaConfig() when pool is non-nil. Sub-agent tools use this so
// standalone unit tests and tool-factory paths resolve bindings against the
// pool's current GoaConfig without extra wiring, while hosts may override with
// an explicit config getter.
func LivePoolConfig(cfgFn func() *config.Config, pool *AgentPool) *config.Config {
	if cfgFn != nil {
		if c := cfgFn(); c != nil {
			return c
		}
	}
	if pool != nil {
		return pool.GoaConfig()
	}
	return nil
}

// ResolveToolRoleBinding resolves the effective model, provider, and thinking
// level for one sub-role of a tool via Config.ResolveToolBinding using MG2's
// precedence chain (explicit/role/tool default → multi_agent role default →
// live main model/provider). Returns ok=false when lcfg is nil.
func ResolveToolRoleBinding(lcfg *config.Config, toolCfg config.ToolModelBindingConfig, subRole string) (config.ModelBinding, bool) {
	if lcfg == nil {
		return config.ModelBinding{}, false
	}
	return ResolveToolRoleBindingWithDefault(lcfg, toolCfg, subRole, lcfg.MultiAgentRoleDefault(subRole))
}

// ResolveToolRoleBindingWithDefault is ResolveToolRoleBinding with an explicit
// RoleDefault binding (e.g. team member defaults for delegate_to targets).
func ResolveToolRoleBindingWithDefault(lcfg *config.Config, toolCfg config.ToolModelBindingConfig, subRole string, roleDefault config.ModelBinding) (config.ModelBinding, bool) {
	if lcfg == nil {
		return config.ModelBinding{}, false
	}
	liveMain := lcfg.ActiveModel
	if liveMain == "" {
		if mc, err := lcfg.GetActiveModelConfig(); err == nil {
			liveMain = mc.ID
		}
	}
	liveProv := lcfg.ActiveProvider
	if liveProv == "" {
		if pc := lcfg.GetActiveProviderConfig(); pc != nil {
			liveProv = pc.ID
		}
	}
	rctx := config.ToolBindingContext{
		RoleDefault:        roleDefault,
		LiveMainModel:      liveMain,
		LiveActiveProvider: liveProv,
	}
	return lcfg.ResolveToolBinding(toolCfg, subRole, rctx), true
}

// ApplyModelBinding overlays a resolved ModelBinding onto cfg's model, provider,
// and thinking fields, leaving SystemPrompt, AllowedTools, and Temperature intact.
func ApplyModelBinding(cfg *AgentConfig, b config.ModelBinding) {
	if cfg == nil {
		return
	}
	cfg.ModelName = b.Model
	cfg.ProviderID = b.Provider
	cfg.ReasoningEffort = agentic.ReasoningEffort(b.ThinkingLevel)
}
