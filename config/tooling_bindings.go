// SPDX-License-Identifier: GPL-3.0-or-later

package config

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/role"
)

// ModelBinding is one model/provider/thinking binding. Empty fields mean
// "inherit" (or, for ThinkingLevel, follow the thinking precedence chain).
type ModelBinding struct {
	Provider      string `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model         string `yaml:"model,omitempty" json:"model,omitempty"`
	ThinkingLevel string `yaml:"thinking_level,omitempty" json:"thinking_level,omitempty"`
}

// ToolModelBindingConfig configures default and per-role model bindings for a
// sub-agent tool (`tools.agent`, `tools.agent_swarm`, `tools.delegate_to`).
type ToolModelBindingConfig struct {
	Provider      string                  `yaml:"provider,omitempty" json:"provider,omitempty"`
	Model         string                  `yaml:"model,omitempty" json:"model,omitempty"`
	ThinkingLevel string                  `yaml:"thinking_level,omitempty" json:"thinking_level,omitempty"`
	Roles         map[string]ModelBinding `yaml:"roles,omitempty" json:"roles,omitempty"`
}

// ToolBindingContext supplies caller-side layers and live session values for
// (*Config).ResolveToolBinding.
type ToolBindingContext struct {
	// Explicit is an optional per-call binding override that outranks both the
	// per-role binding and the tool default (each field independent).
	Explicit ModelBinding
	// RoleDefault supplies the role default below tool bindings (e.g.
	// MultiAgentRoleDefault(subRole), or a team/pool member default). Its Model
	// and Provider sit below tool bindings and above live session fallbacks; its
	// ThinkingLevel sits below thinking_levels.<role> and above model thinking.
	RoleDefault ModelBinding
	// LiveMainModel is the live session main model ID: used to resolve the
	// literal ModelMain ("main") model keyword and as the final model fallback.
	LiveMainModel string
	// LiveActiveProvider is the live session active provider ID (final provider
	// fallback after explicit provider, model provider and role default provider).
	LiveActiveProvider string
}

// MergeModelBinding overlays non-empty fields of over onto base and returns the
// result (value semantics; maps are not involved).
func MergeModelBinding(base, over ModelBinding) ModelBinding {
	return ModelBinding{
		Provider:      firstNonEmptyString(over.Provider, base.Provider),
		Model:         firstNonEmptyString(over.Model, base.Model),
		ThinkingLevel: firstNonEmptyString(over.ThinkingLevel, base.ThinkingLevel),
	}
}

// ResolveToolModelBinding merges toolCfg.Roles[subRole] over toolCfg's top-level
// {Provider, Model, ThinkingLevel} defaults field by field.
func ResolveToolModelBinding(toolCfg ToolModelBindingConfig, subRole string) ModelBinding {
	base := ModelBinding{Provider: toolCfg.Provider, Model: toolCfg.Model, ThinkingLevel: toolCfg.ThinkingLevel}
	return MergeModelBinding(base, toolCfg.Roles[subRole])
}

// ResolveToolBinding resolves the effective model, provider, and thinking level
// for one sub-agent target of toolCfg. Precedence chains:
//
//   - Model: explicit caller Model → roles[subRole].model → tool default model →
//     RoleDefault.Model (multi_agent role model) → LiveMainModel. At any of those
//     layers the literal keyword ModelMain ("main") resolves to LiveMainModel.
//   - Provider: explicit/caller Provider → role binding Provider → tool default
//     Provider → ProviderForModel(resolved model) (when resolved model matches a
//     configured models[].id or models[].model name) → RoleDefault.Provider
//     (multi_agent role provider) → LiveActiveProvider.
//   - ThinkingLevel: explicit/binding thinking_level → thinking_levels.<role>
//     (plan→planner, planner→planner, coder→coder, explore→explore,
//     companion→companion; unknown role names such as team worker names have no
//     global thinking_levels key) → RoleDefault.ThinkingLevel (member/pool role
//     default thinking) → resolved model's models[].thinking_level (matched by
//     models[].id) → thinking_levels.default → "medium". In particular explore
//     with empty thinking_levels.explore never silently inherits
//     thinking_levels.companion.
func (c *Config) ResolveToolBinding(toolCfg ToolModelBindingConfig, subRole string, rctx ToolBindingContext) ModelBinding {
	binding := MergeModelBinding(ResolveToolModelBinding(toolCfg, subRole), rctx.Explicit)
	model := resolveBindingModelKeyword(firstNonEmptyString(binding.Model, rctx.RoleDefault.Model, rctx.LiveMainModel), rctx.LiveMainModel)
	provider := firstNonEmptyString(binding.Provider, c.ProviderForModel(model), rctx.RoleDefault.Provider, rctx.LiveActiveProvider)
	thinking := firstNonEmptyString(binding.ThinkingLevel, c.explicitRoleThinkingLevel(subRole), rctx.RoleDefault.ThinkingLevel, c.modelThinkingLevel(model), c.ThinkingLevels.Default, "medium")
	return ModelBinding{Provider: provider, Model: model, ThinkingLevel: thinking}
}

func resolveBindingModelKeyword(model, liveMainModel string) string {
	if model == ModelMain {
		return liveMainModel
	}
	return model
}

// MultiAgentRoleDefault maps a sub-role name to its multi_agent default model and
// provider binding (thinking levels live only in thinking_levels.*, never in
// multi_agent):
//   - coder → multi_agent.coder_model / coder_provider
//   - plan (or planner) → multi_agent.planner_model / planner_provider
//   - explore → multi_agent.explore_model / explore_provider
//   - companion → multi_agent.companion_model / companion_provider
//   - anything else → zero ModelBinding (caller supplies team/pool defaults).
func (c *Config) MultiAgentRoleDefault(subRole string) ModelBinding {
	switch strings.ToLower(strings.TrimSpace(subRole)) {
	case role.Coder:
		return ModelBinding{Provider: c.MultiAgent.CoderProvider, Model: c.MultiAgent.CoderModel}
	case "plan", role.Planner:
		return ModelBinding{Provider: c.MultiAgent.PlannerProvider, Model: c.MultiAgent.PlannerModel}
	case "explore":
		return ModelBinding{Provider: c.MultiAgent.ExploreProvider, Model: c.MultiAgent.ExploreModel}
	case role.Companion:
		return ModelBinding{Provider: c.MultiAgent.CompanionProvider, Model: c.MultiAgent.CompanionModel}
	}
	return ModelBinding{}
}

// ProviderForModel returns the ProviderID of a configured models[] entry
// matching model by ID first, then by API model name (models[].model). Returns ""
// for empty model, ModelMain, or unlisted model names.
func (c *Config) ProviderForModel(model string) string {
	if model == "" || model == ModelMain {
		return ""
	}
	if mc := c.GetModelByID(model); mc != nil {
		return mc.ProviderID
	}
	for i := range c.Models {
		if c.Models[i].Model != "" && c.Models[i].Model == model {
			return c.Models[i].ProviderID
		}
	}
	return ""
}

// ResolveProviderPrecedence resolves a provider ID with the canonical chain:
// explicitProvider → provider of configured model (if model matches models[].id
// or models[].model) → roleDefaultProvider → liveActiveProvider.
// Micro-goal 6 wires orchestrator resolveRoleProvider to this method on liveConfig().
func (c *Config) ResolveProviderPrecedence(explicitProvider, model, roleDefaultProvider, liveActiveProvider string) string {
	return firstNonEmptyString(explicitProvider, c.ProviderForModel(model), roleDefaultProvider, liveActiveProvider)
}

func (c *Config) explicitRoleThinkingLevel(subRole string) string {
	switch strings.ToLower(strings.TrimSpace(subRole)) {
	case role.Main, "main_agent":
		return c.ThinkingLevels.MainAgent
	case role.Companion:
		return c.ThinkingLevels.Companion
	case "plan", role.Planner:
		return c.ThinkingLevels.Planner
	case role.Coder:
		return c.ThinkingLevels.Coder
	case "explore":
		return c.ThinkingLevels.Explore
	}
	return ""
}

// validateToolingBindings validates thinking_levels.*, new multi_agent provider
// refs, and tools.agent / tools.agent_swarm / tools.delegate_to bindings.
func (c *Config) validateToolingBindings(ve *internal.ValidationError) {
	validateThinkingLevelsSection(ve, c.ThinkingLevels)
	validateMultiAgentProviderRefs(ve, c, c.MultiAgent)
	c.validateToolBindingSection(ve, "tools.agent", c.Tools.Agent, subagentToolRoleSet(), "coder, explore, plan")
	c.validateToolBindingSection(ve, "tools.agent_swarm", c.Tools.AgentSwarm, subagentToolRoleSet(), "coder, explore, plan")
	c.validateToolBindingSection(ve, "tools.delegate_to", c.Tools.DelegateTo, c.delegateToRoleSet(), "coder, companion, planner, or a defined team member name")
}

func subagentToolRoleSet() map[string]bool {
	return map[string]bool{"coder": true, "explore": true, "plan": true}
}

// ToolBindingRoleNames returns the allowed per-role keys for a tool model
// binding section ("agent", "agent_swarm", or "delegate_to"), or nil for an
// unknown tool. For delegate_to it lists companion, planner, coder followed by
// sorted deduplicated defined team member names. Shared by setters and UI.
func (c *Config) ToolBindingRoleNames(tool string) []string {
	switch tool {
	case "agent", "agent_swarm":
		return []string{"coder", "explore", "plan"}
	case "delegate_to":
		seen := map[string]bool{"companion": true, "planner": true, "coder": true}
		var extra []string
		for name := range definedTeamMemberNames(c.Teams.Definitions) {
			if !seen[name] {
				seen[name] = true
				extra = append(extra, name)
			}
		}
		sort.Strings(extra)
		return append([]string{"companion", "planner", "coder"}, extra...)
	}
	return nil
}

func (c *Config) delegateToRoleSet() map[string]bool {
	allowed := map[string]bool{"coder": true, "companion": true, "planner": true}
	for name := range definedTeamMemberNames(c.Teams.Definitions) {
		allowed[name] = true
	}
	return allowed
}

func definedTeamMemberNames(defs map[string]TeamDefinition) map[string]bool {
	names := make(map[string]bool)
	for _, def := range defs {
		rms, err := def.ResolvedMembers()
		if err != nil {
			for name := range def.Members {
				names[name] = true
			}
			continue
		}
		for _, rm := range rms {
			names[rm.Name] = true
		}
	}
	return names
}

func validateThinkingLevelsSection(ve *internal.ValidationError, tl ThinkingLevelConfig) {
	levels := []struct{ path, val string }{
		{"thinking_levels.default", tl.Default},
		{"thinking_levels.main_agent", tl.MainAgent},
		{"thinking_levels.companion", tl.Companion},
		{"thinking_levels.planner", tl.Planner},
		{"thinking_levels.coder", tl.Coder},
		{"thinking_levels.explore", tl.Explore},
	}
	for _, lv := range levels {
		if err := validateThinkingLevelValue(lv.val); err != nil {
			ve.Add(fmt.Sprintf("%s: %v", lv.path, err))
		}
	}
}

func validateMultiAgentProviderRefs(ve *internal.ValidationError, c *Config, ma MultiAgentConfig) {
	refs := []struct{ path, val string }{
		{"multi_agent.planner_provider", ma.PlannerProvider},
		{"multi_agent.coder_provider", ma.CoderProvider},
		{"multi_agent.explore_provider", ma.ExploreProvider},
	}
	for _, r := range refs {
		validateBindingProviderRef(ve, c, r.path, r.val)
	}
}

func (c *Config) validateToolBindingSection(ve *internal.ValidationError, path string, tbc ToolModelBindingConfig, allowed map[string]bool, allowedDesc string) {
	validateModelBindingFields(ve, c, path, ModelBinding{Provider: tbc.Provider, ThinkingLevel: tbc.ThinkingLevel})
	keys := make([]string, 0, len(tbc.Roles))
	for k := range tbc.Roles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		rolePath := path + ".roles." + k
		validateToolBindingRoleEntry(ve, c, rolePath, k, tbc.Roles[k], allowed, allowedDesc)
	}
}

func validateToolBindingRoleEntry(ve *internal.ValidationError, c *Config, rolePath, key string, b ModelBinding, allowed map[string]bool, allowedDesc string) {
	if !allowed[key] {
		ve.Add(fmt.Sprintf("%s: unknown role %q (allowed: %s)", rolePath, key, allowedDesc))
		return
	}
	validateModelBindingFields(ve, c, rolePath, b)
}

func validateModelBindingFields(ve *internal.ValidationError, c *Config, path string, b ModelBinding) {
	validateBindingProviderRef(ve, c, path+".provider", b.Provider)
	if err := validateThinkingLevelValue(b.ThinkingLevel); err != nil {
		ve.Add(fmt.Sprintf("%s.thinking_level: %v", path, err))
	}
}

func validateBindingProviderRef(ve *internal.ValidationError, c *Config, path, provider string) {
	if provider != "" && c.GetProviderByID(provider) == nil {
		ve.Add(fmt.Sprintf("%s: provider %q not found in providers list", path, provider))
	}
}
