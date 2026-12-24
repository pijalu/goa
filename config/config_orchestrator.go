// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import "gopkg.in/yaml.v3"

type MultiAgentConfig struct {
	Enabled                bool   `yaml:"enabled"`
	Pattern                string `yaml:"pattern"`
	MaxCompanionCycles     int    `yaml:"max_companion_cycles"`
	CompanionProvider      string `yaml:"companion_provider"`
	CompanionModel         string `yaml:"companion_model"`
	PlannerModel           string `yaml:"planner_model"`
	CoderModel             string `yaml:"coder_model"`
	PlannerProvider        string `yaml:"planner_provider"`
	CoderProvider          string `yaml:"coder_provider"`
	ExploreModel           string `yaml:"explore_model"`
	ExploreProvider        string `yaml:"explore_provider"`
	MessageTimeout         string `yaml:"message_timeout"`
	ShowInterAgentMessages bool   `yaml:"show_inter_agent_messages"`
}

// OrchestratorConfig configures the orchestrator subsystem: per-run topology
// selection, a config-only role→model map, a bounded agent pool with
// total + per-model caps, and retention settings. See docs/ORCHESTRATION-DESIGN.md.
type OrchestratorConfig struct {
	Roles           map[string]OrchestratorRole     `yaml:"roles,omitempty" json:"roles,omitempty"`
	Templates       map[string]OrchestratorTemplate `yaml:"templates,omitempty" json:"templates,omitempty"`
	DefaultTemplate string                          `yaml:"default_template,omitempty" json:"default_template,omitempty"`
	Pool            OrchestratorPoolConfig          `yaml:"pool,omitempty" json:"pool,omitempty"`
	Defaults        OrchestratorDefaultsConfig      `yaml:"defaults,omitempty" json:"defaults,omitempty"`
	Retention       OrchestratorRetentionConfig     `yaml:"retention,omitempty" json:"retention,omitempty"`
}

// OrchestratorTemplate is a named topology plus a complete role map. The map
// key in OrchestratorConfig.Templates is the template identity.
type OrchestratorTemplate struct {
	Topology  string                      `yaml:"topology" json:"topology"`
	Roles     map[string]OrchestratorRole `yaml:"roles" json:"roles"`
	EntryRole string                      `yaml:"entry_role,omitempty" json:"entry_role,omitempty"`
}

// Clone returns a deep copy of the orchestrator section, including role tools
// and per-model pool maps.
func (c OrchestratorConfig) Clone() OrchestratorConfig {
	out := c
	if c.Defaults.IdleSummarizeSeconds != nil {
		v := *c.Defaults.IdleSummarizeSeconds
		out.Defaults.IdleSummarizeSeconds = &v
	}
	out.Roles = cloneOrchestratorRoles(c.Roles)
	out.Templates = make(map[string]OrchestratorTemplate, len(c.Templates))
	if c.Templates == nil {
		out.Templates = nil
	}
	for id, tmpl := range c.Templates {
		out.Templates[id] = tmpl.Clone()
	}
	if c.Pool.MaxAgentsPerModel != nil {
		out.Pool.MaxAgentsPerModel = make(map[string]int, len(c.Pool.MaxAgentsPerModel))
		for model, count := range c.Pool.MaxAgentsPerModel {
			out.Pool.MaxAgentsPerModel[model] = count
		}
	}
	return out
}

// Clone returns a deep copy of a named template.
func (t OrchestratorTemplate) Clone() OrchestratorTemplate {
	return OrchestratorTemplate{Topology: t.Topology, Roles: cloneOrchestratorRoles(t.Roles), EntryRole: t.EntryRole}
}

func cloneOrchestratorRoles(roles map[string]OrchestratorRole) map[string]OrchestratorRole {
	if roles == nil {
		return nil
	}
	out := make(map[string]OrchestratorRole, len(roles))
	for name, role := range roles {
		if role.AllowedTools != nil {
			role.AllowedTools = append([]string(nil), role.AllowedTools...)
		}
		out[name] = role
	}
	return out
}

// OrchestratorRetentionConfig controls how long finished orchestration runs
// are kept on disk. Enabled=false or Days=0 means "keep forever".
//
// enabledSet/daysSet record YAML key presence so cascade merges distinguish an
// omitted key from an explicit `enabled: false` / `days: 0` override while keeping
// plain bool/int struct literals source-compatible.
type OrchestratorRetentionConfig struct {
	Enabled bool `yaml:"enabled" json:"enabled"`
	Days    int  `yaml:"days" json:"days"`

	enabledSet bool
	daysSet    bool
}

// UnmarshalYAML decodes retention and records which keys this YAML layer stated.
func (r *OrchestratorRetentionConfig) UnmarshalYAML(value *yaml.Node) error {
	var raw struct {
		Enabled *bool `yaml:"enabled"`
		Days    *int  `yaml:"days"`
	}
	if err := value.Decode(&raw); err != nil {
		return err
	}
	if raw.Enabled != nil {
		r.Enabled = *raw.Enabled
		r.enabledSet = true
	}
	if raw.Days != nil {
		r.Days = *raw.Days
		r.daysSet = true
	}
	return nil
}

// OrchestratorRole binds a role to a specific model/provider, tool allowlist,
// and optional context-window/max-tokens limits for worker agents.
type OrchestratorRole struct {
	Model         string   `yaml:"model" json:"model"`
	Provider      string   `yaml:"provider,omitempty" json:"provider,omitempty"`
	AllowedTools  []string `yaml:"allowed_tools,omitempty" json:"allowed_tools,omitempty"`
	ContextWindow int      `yaml:"context_window,omitempty" json:"context_window,omitempty"` // tokens; 0 = model default
	MaxTokens     int      `yaml:"max_tokens,omitempty" json:"max_tokens,omitempty"`         // compression threshold; 0 = default
	// ThinkingLevel overrides the model's thinking_level for THIS role only
	// (same vocabulary as models[].thinking_level). Two roles bound to the same
	// model can run at different levels — xhigh for review, high for work.
	// Empty: the role runs at its model's level (else thinking_levels.default).
	ThinkingLevel string `yaml:"thinking_level,omitempty" json:"thinking_level,omitempty"`
	// Prompt carries the role's OWN instructions (e.g. a tester that runs the
	// test suite and reports failing packages). It is appended after the role
	// system prompt so the team/reporting contract is kept. A user override
	// file <prompts dir>/orchestrate/roles/<role>.md is used when this is empty
	// (the inline prompt wins when both exist). Applies to specialist roles;
	// the request-receiving role (defaults.entry_role or "orchestrator") gets
	// the hub orchestrator prompt with Prompt appended as instructions.
	Prompt string `yaml:"prompt,omitempty" json:"prompt,omitempty"`
}

// OrchestratorPoolConfig bounds the live agent pool.
type OrchestratorPoolConfig struct {
	MaxTotalAgents    int            `yaml:"max_total_agents" json:"max_total_agents"`
	MaxAgentsPerModel map[string]int `yaml:"max_agents_per_model,omitempty" json:"max_agents_per_model,omitempty"`
}

// OrchestratorDefaultsConfig holds default topology selection for new runs.
type OrchestratorDefaultsConfig struct {
	Topology             string `yaml:"topology" json:"topology"`
	EntryRole            string `yaml:"entry_role,omitempty" json:"entry_role,omitempty"`                         // hub request-receiving role; empty or missing role falls back to "orchestrator"
	RunTimeout           string `yaml:"run_timeout,omitempty" json:"run_timeout,omitempty"`                       // per-run absolute wall-clock budget, e.g. "1h"; empty/invalid falls back to 1h
	ActivityTimeout      string `yaml:"activity_timeout,omitempty" json:"activity_timeout,omitempty"`             // reset while events flow; empty/invalid falls back to 2m
	IdleSummarizeSeconds *int   `yaml:"idle_summarize_seconds,omitempty" json:"idle_summarize_seconds,omitempty"` // idle wait before summarize compression (default 300 = 5m; explicit 0 disables)
}

// GoalsConfig controls the durable goal subsystem.
