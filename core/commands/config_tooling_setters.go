// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
)

// Typed setters for per-tooling model bindings, multi_agent role providers and
// thinking_levels.* keys. Static keys merge into configSetters (same pattern as
// config_imagegen.go) so MG6 sees them in the single table; dynamic per-role keys
// (tools.<tool>.roles.<role>.<field>) route through setToolRoleBindingKey in
// setConfigField. Canonical YAML save paths equal the dotted key paths, so
// configSavePaths needs no overrides.

func init() {
	for key, setter := range toolingBindingStaticSetters() {
		configSetters[key] = setter
	}
	for _, tool := range []string{"agent", "agent_swarm", "delegate_to"} {
		for _, field := range []string{"provider", "model", "thinking_level"} {
			configSetters["tools."+tool+"."+field] = toolBindingFieldSetter(tool, "", field)
		}
	}
}

func toolingBindingStaticSetters() map[string]configSetter {
	m := map[string]configSetter{
		"multi_agent.planner_provider":     setProviderIDField(func(c *config.Config) *string { return &c.MultiAgent.PlannerProvider }),
		"multi_agent.coder_provider":       setProviderIDField(func(c *config.Config) *string { return &c.MultiAgent.CoderProvider }),
		"multi_agent.explore_provider":     setProviderIDField(func(c *config.Config) *string { return &c.MultiAgent.ExploreProvider }),
		"multi_agent.explore_model":        setStringWithValidate(func(c *config.Config) *string { return &c.MultiAgent.ExploreModel }, validateActiveModel),
		"multi_agent.planner_model":        setStringWithValidate(func(c *config.Config) *string { return &c.MultiAgent.PlannerModel }, validateActiveModel),
		"multi_agent.coder_model":          setStringWithValidate(func(c *config.Config) *string { return &c.MultiAgent.CoderModel }, validateActiveModel),
		"multi_agent.pattern":              setString(func(c *config.Config) *string { return &c.MultiAgent.Pattern }),
		"multi_agent.max_companion_cycles": setInt(func(c *config.Config) *int { return &c.MultiAgent.MaxCompanionCycles }),
	}
	thinkingGetters := map[string]func(*config.Config) *string{
		"thinking_levels.default":   func(c *config.Config) *string { return &c.ThinkingLevels.Default },
		"thinking_levels.main_agent": func(c *config.Config) *string { return &c.ThinkingLevels.MainAgent },
		"thinking_levels.companion": func(c *config.Config) *string { return &c.ThinkingLevels.Companion },
		"thinking_levels.planner":   func(c *config.Config) *string { return &c.ThinkingLevels.Planner },
		"thinking_levels.coder":     func(c *config.Config) *string { return &c.ThinkingLevels.Coder },
		"thinking_levels.explore":   func(c *config.Config) *string { return &c.ThinkingLevels.Explore },
	}
	for key, getter := range thinkingGetters {
		m[key] = setThinkingLevelField(getter)
	}
	return m
}

// setProviderIDField sets a provider ID field, validating non-empty values
// against cfg.Providers so explicit typos are refused before persist.
func setProviderIDField(getter func(*config.Config) *string) configSetter {
	return func(cfg *config.Config, value string) error {
		if err := validateOptionalProviderID(cfg, value); err != nil {
			return err
		}
		*getter(cfg) = value
		return nil
	}
}

func validateOptionalProviderID(cfg *config.Config, value string) error {
	if value != "" && cfg.GetProviderByID(value) == nil {
		return fmt.Errorf("provider %q not found in providers list", value)
	}
	return nil
}

// setThinkingLevelField sets a thinking_levels.* string field: "" clears the
// override (inherit); otherwise value must be a valid thinking level and is
// stored lowercase.
func setThinkingLevelField(getter func(*config.Config) *string) configSetter {
	return func(cfg *config.Config, value string) error {
		v, err := normalizeOptionalThinkingLevel(value)
		if err != nil {
			return err
		}
		*getter(cfg) = v
		return nil
	}
}

func normalizeOptionalThinkingLevel(value string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(value))
	if v == "" {
		return "", nil
	}
	if !validThinkingLevels[v] {
		return "", fmt.Errorf("thinking_level must be one of: off, minimal, low, medium, high, xhigh (got %q)", value)
	}
	return v, nil
}

func toolBindingSectionPtr(cfg *config.Config, tool string) (*config.ToolModelBindingConfig, bool) {
	switch tool {
	case "agent":
		return &cfg.Tools.Agent, true
	case "agent_swarm":
		return &cfg.Tools.AgentSwarm, true
	case "delegate_to":
		return &cfg.Tools.DelegateTo, true
	}
	return nil, false
}

func modelBindingFieldPtr(b *config.ModelBinding, field string) *string {
	switch field {
	case "provider":
		return &b.Provider
	case "model":
		return &b.Model
	case "thinking_level":
		return &b.ThinkingLevel
	}
	return nil
}

func containsRoleName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

func validateToolBindingRoleName(cfg *config.Config, tool, roleName string) error {
	if roleName == "" {
		return nil
	}
	allowed := cfg.ToolBindingRoleNames(tool)
	if !containsRoleName(allowed, roleName) {
		return fmt.Errorf("unknown role %q for tools.%s.roles (allowed: %s)", roleName, tool, strings.Join(allowed, ", "))
	}
	return nil
}

func validateToolBindingFieldValue(cfg *config.Config, field, value string) (string, error) {
	switch field {
	case "provider":
		return value, validateOptionalProviderID(cfg, value)
	case "model":
		return value, validateActiveModel(value)
	case "thinking_level":
		return normalizeOptionalThinkingLevel(value)
	}
	return "", fmt.Errorf("unknown binding field %q (allowed: provider, model, thinking_level)", field)
}

func storeToolBinding(tbc *config.ToolModelBindingConfig, roleName string, binding config.ModelBinding) {
	if roleName == "" {
		tbc.Provider, tbc.Model, tbc.ThinkingLevel = binding.Provider, binding.Model, binding.ThinkingLevel
		return
	}
	if tbc.Roles == nil {
		tbc.Roles = make(map[string]config.ModelBinding)
	}
	tbc.Roles[roleName] = binding
}

func toolBindingFieldSetter(tool, roleName, field string) configSetter {
	return func(cfg *config.Config, value string) error {
		tbc, ok := toolBindingSectionPtr(cfg, tool)
		if !ok {
			return fmt.Errorf("unknown tool binding section %q (allowed: agent, agent_swarm, delegate_to)", tool)
		}
		if err := validateToolBindingRoleName(cfg, tool, roleName); err != nil {
			return err
		}
		binding := config.ModelBinding{Provider: tbc.Provider, Model: tbc.Model, ThinkingLevel: tbc.ThinkingLevel}
		if roleName != "" {
			binding = tbc.Roles[roleName]
		}
		dst := modelBindingFieldPtr(&binding, field)
		if dst == nil {
			return fmt.Errorf("unknown binding field %q (allowed: provider, model, thinking_level)", field)
		}
		norm, err := validateToolBindingFieldValue(cfg, field, value)
		if err != nil {
			return err
		}
		*dst = norm
		storeToolBinding(tbc, roleName, binding)
		return nil
	}
}

// setToolRoleBindingKey handles tools.<agent|agent_swarm|delegate_to>.roles.<role>.<field>.
func setToolRoleBindingKey(cfg *config.Config, path []string, value string) (err error, handled bool) {
	if len(path) != 5 || path[0] != "tools" || path[2] != "roles" {
		return nil, false
	}
	switch path[1] {
	case "agent", "agent_swarm", "delegate_to":
		return toolBindingFieldSetter(path[1], path[3], path[4])(cfg, value), true
	}
	return nil, false
}
