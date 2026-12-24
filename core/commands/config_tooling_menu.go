// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// /config multi-agent settings subpages and per-tool model binding subpages.
// All navigation uses MG1 configMenu transitions: m.open to enter children,
// m.back on Esc/cancel and after custom picker selections, m.renderCurrent to
// refresh a toggled page in place. selectModelPageFull self-unwinds via
// finishChildSelection, so model picker callbacks never call m.back().

func multiAgentPatternSummary(cfg *config.Config) string {
	if cfg.MultiAgent.Pattern == "" {
		return "pair"
	}
	return cfg.MultiAgent.Pattern
}

func roleModelSummary(model, provider string) string {
	switch {
	case model == "" && provider == "":
		return "inherit (main model)"
	case provider == "":
		return model
	case model == "":
		return provider
	default:
		return provider + " / " + model
	}
}

func multiAgentRoleThinkingValue(cfg *config.Config, roleName string) string {
	switch roleName {
	case "companion":
		return cfg.ThinkingLevels.Companion
	case "planner":
		return cfg.ThinkingLevels.Planner
	case "coder":
		return cfg.ThinkingLevels.Coder
	case "explore":
		return cfg.ThinkingLevels.Explore
	}
	return ""
}

func multiAgentThinkingSummary(cfg *config.Config, roleName string) string {
	cur := multiAgentRoleThinkingValue(cfg, roleName)
	inh := string(cfg.GetThinkingLevel(roleName))
	if inh == "" {
		inh = "medium"
	}
	desc, _ := valueHintRow(cur != "", cur, inh, "")
	return desc
}

func multiAgentSettingsItems(cfg *config.Config) []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "enabled", Label: "Multi-agent enabled", Description: boolLabel(cfg.MultiAgent.Enabled), PreserveOrder: true},
		{Value: "pattern", Label: "Pattern", Description: multiAgentPatternSummary(cfg), PreserveOrder: true},
		{Value: "max_companion_cycles", Label: "Max companion cycles", Description: strconv.Itoa(cfg.MultiAgent.MaxCompanionCycles), PreserveOrder: true},
		{Value: "companion_model", Label: "Companion model & provider", Description: companionBindingSummary(cfg), PreserveOrder: true},
		{Value: "companion_thinking", Label: "Companion thinking", Description: multiAgentThinkingSummary(cfg, "companion"), PreserveOrder: true},
		{Value: "planner_model", Label: "Planner model & provider", Description: roleModelSummary(cfg.MultiAgent.PlannerModel, cfg.MultiAgent.PlannerProvider), PreserveOrder: true},
		{Value: "planner_thinking", Label: "Planner thinking", Description: multiAgentThinkingSummary(cfg, "planner"), PreserveOrder: true},
		{Value: "coder_model", Label: "Coder model & provider", Description: roleModelSummary(cfg.MultiAgent.CoderModel, cfg.MultiAgent.CoderProvider), PreserveOrder: true},
		{Value: "coder_thinking", Label: "Coder thinking", Description: multiAgentThinkingSummary(cfg, "coder"), PreserveOrder: true},
		{Value: "explore_model", Label: "Explore model & provider", Description: roleModelSummary(cfg.MultiAgent.ExploreModel, cfg.MultiAgent.ExploreProvider), PreserveOrder: true},
		{Value: "explore_thinking", Label: "Explore thinking", Description: multiAgentThinkingSummary(cfg, "explore"), PreserveOrder: true},
		{Value: "tool_bindings", Label: "Tool model bindings", Description: "agent, agent_swarm, delegate_to defaults and role bindings", PreserveOrder: true},
	}
}

func (m *configMenu) openMultiAgentChild(selected string) {
	switch selected {
	case "enabled":
		m.settingMultiAgentEnabled()
		return
	case "tool_bindings":
		m.open(m.openToolModelBindings)
		return
	}
	if m.openMultiAgentModelChild(selected) {
		return
	}
	m.openMultiAgentThinkingOrPromptChild(selected)
}

func (m *configMenu) openMultiAgentModelChild(selected string) bool {
	switch selected {
	case "companion_model":
		m.open(m.settingCompanionModel)
	case "planner_model":
		m.open(m.settingPlannerModel)
	case "coder_model":
		m.open(m.settingCoderModel)
	case "explore_model":
		m.open(m.settingExploreModel)
	default:
		return false
	}
	return true
}

func (m *configMenu) openMultiAgentThinkingOrPromptChild(selected string) {
	switch selected {
	case "pattern":
		m.open(m.promptMultiAgentPattern)
	case "max_companion_cycles":
		m.open(m.promptMultiAgentMaxCycles)
	case "companion_thinking":
		m.open(m.settingCompanionThinking)
	case "planner_thinking":
		m.open(m.settingPlannerThinking)
	case "coder_thinking":
		m.open(m.settingCoderThinking)
	case "explore_thinking":
		m.open(m.settingExploreThinking)
	}
}

func (m *configMenu) promptMultiAgentPattern() {
	m.current = m.promptMultiAgentPattern
	m.showPrompt("Multi-agent pattern:", m.ctx.Config.MultiAgent.Pattern, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		m.applySet("multi_agent.pattern", v)
		m.back()
	})
}

func (m *configMenu) promptMultiAgentMaxCycles() {
	m.current = m.promptMultiAgentMaxCycles
	cur := strconv.Itoa(m.ctx.Config.MultiAgent.MaxCompanionCycles)
	m.showPrompt("Max companion cycles:", cur, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 0 {
			m.flash("Max companion cycles must be a non-negative integer")
			m.back()
			return
		}
		m.applySet("multi_agent.max_companion_cycles", strconv.Itoa(n))
		m.back()
	})
}

// multiAgentModelProviderSetter persists provider before model (Bug B pair rule)
// and never calls m.back(): selectModelPageFull unwinds and renders parent once.
func (m *configMenu) multiAgentModelProviderSetter(provKey, modelKey string) func(string, string) {
	return func(modelID, providerID string) {
		if providerID != "" {
			m.applySet(provKey, providerID)
		}
		if modelID != "" {
			m.applySet(modelKey, modelID)
		}
	}
}

func (m *configMenu) settingPlannerModel() {
	m.current = m.settingPlannerModel
	m.selectModelPageFull("Select planner model:", m.ctx.Config.MultiAgent.PlannerModel,
		m.multiAgentModelProviderSetter("multi_agent.planner_provider", "multi_agent.planner_model"))
}

func (m *configMenu) settingCoderModel() {
	m.current = m.settingCoderModel
	m.selectModelPageFull("Select coder model:", m.ctx.Config.MultiAgent.CoderModel,
		m.multiAgentModelProviderSetter("multi_agent.coder_provider", "multi_agent.coder_model"))
}

func (m *configMenu) settingExploreModel() {
	m.current = m.settingExploreModel
	m.selectModelPageFull("Select explore model:", m.ctx.Config.MultiAgent.ExploreModel,
		m.multiAgentModelProviderSetter("multi_agent.explore_provider", "multi_agent.explore_model"))
}

func inheritPickerItem(inheritValue string) tui.SelectorItem {
	desc := "inherit: " + inheritValue
	if inheritValue == "" {
		desc = "(inherit)"
	}
	return tui.SelectorItem{
		Value:              inheritClearValue,
		Label:              "(inherit)",
		Description:        desc,
		CompactDescription: desc,
		SearchLabel:        "(inherit)",
		PreserveOrder:      true,
	}
}

func thinkingLevelPickerItems(inheritValue string) []tui.SelectorItem {
	items := []tui.SelectorItem{inheritPickerItem(inheritValue)}
	for _, lvl := range internal.AllThinkingLevels() {
		items = append(items, tui.SelectorItem{Value: string(lvl), Label: string(lvl), PreserveOrder: true})
	}
	return items
}

func (m *configMenu) renderThinkingLevelPicker(title, key, currentVal, inheritVal string) {
	cur := currentVal
	if cur == "" {
		cur = inheritClearValue
	}
	m.selectPage(title, thinkingLevelPickerItems(inheritVal), cur, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		m.applySet(key, v)
		m.back()
	})
}

func (m *configMenu) settingCompanionThinking() {
	m.current = m.settingCompanionThinking
	cfg := m.ctx.Config
	m.renderThinkingLevelPicker("Companion thinking level:", "thinking_levels.companion", cfg.ThinkingLevels.Companion, string(cfg.GetThinkingLevel("companion")))
}

func (m *configMenu) settingPlannerThinking() {
	m.current = m.settingPlannerThinking
	cfg := m.ctx.Config
	m.renderThinkingLevelPicker("Planner thinking level:", "thinking_levels.planner", cfg.ThinkingLevels.Planner, string(cfg.GetThinkingLevel("planner")))
}

func (m *configMenu) settingCoderThinking() {
	m.current = m.settingCoderThinking
	cfg := m.ctx.Config
	m.renderThinkingLevelPicker("Coder thinking level:", "thinking_levels.coder", cfg.ThinkingLevels.Coder, string(cfg.GetThinkingLevel("coder")))
}

func (m *configMenu) settingExploreThinking() {
	m.current = m.settingExploreThinking
	cfg := m.ctx.Config
	m.renderThinkingLevelPicker("Explore thinking level:", "thinking_levels.explore", cfg.ThinkingLevels.Explore, string(cfg.GetThinkingLevel("explore")))
}

// --- Tool model binding subpages ---

var toolBindingShortNames = map[string]string{
	"agent":       "Agent",
	"agent_swarm": "Agent swarm",
	"delegate_to": "Delegate to",
}

var toolBindingDefaultTitles = map[string]string{
	"agent":       "Agent model binding:",
	"agent_swarm": "Agent swarm model binding:",
	"delegate_to": "Delegate to model bindings:",
}

func (m *configMenu) openToolModelBindings() {
	m.current = m.openToolModelBindings
	items := []tui.SelectorItem{
		{Value: "agent", Label: "Agent", Description: "tools.agent default and subagent role bindings", PreserveOrder: true},
		{Value: "agent_swarm", Label: "Agent swarm", Description: "tools.agent_swarm default and swarm role bindings", PreserveOrder: true},
		{Value: "delegate_to", Label: "Delegate to", Description: "tools.delegate_to default and role/team member bindings", PreserveOrder: true},
	}
	m.selectPage("Tool model bindings:", items, "", func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		switch selected {
		case "agent":
			m.open(m.openAgentModelBinding)
		case "agent_swarm":
			m.open(m.openAgentSwarmModelBinding)
		case "delegate_to":
			m.open(m.openDelegateToModelBinding)
		}
	})
}

func (m *configMenu) openAgentModelBinding() {
	m.current = m.openAgentModelBinding
	m.renderToolBindingRows("agent", "")
}

func (m *configMenu) openAgentSwarmModelBinding() {
	m.current = m.openAgentSwarmModelBinding
	m.renderToolBindingRows("agent_swarm", "")
}

func (m *configMenu) openDelegateToModelBinding() {
	m.current = m.openDelegateToModelBinding
	m.renderToolBindingRows("delegate_to", "")
}

func (m *configMenu) openToolRoleBindingPage(toolKey, roleName string) {
	m.current = func() { m.openToolRoleBindingPage(toolKey, roleName) }
	m.renderToolBindingRows(toolKey, roleName)
}

func toolBindingPageTitle(toolKey, roleName string) string {
	if roleName != "" {
		return fmt.Sprintf("%s %s:", toolBindingShortNames[toolKey], roleName)
	}
	return toolBindingDefaultTitles[toolKey]
}

func bindingValueHint(cur, inherited, fallback string) string {
	if cur != "" {
		return cur
	}
	if inherited != "" {
		return inherited + " (inherit)"
	}
	return fallback
}

func toolBindingFieldDesc(cfg *config.Config, b config.ModelBinding, toolKey, field string) string {
	switch field {
	case "provider":
		inh := b.Provider
		if inh == "" {
			inh = cfg.ActiveProvider
		}
		return bindingValueHint(b.Provider, inh, "inherit (model provider or active provider)")
	case "model":
		inh := b.Model
		if inh == "" {
			inh = cfg.ActiveModel
		}
		return bindingValueHint(b.Model, inh, "inherit (role default, then live main model)")
	case "thinking_level":
		inh := b.ThinkingLevel
		if inh == "" {
			inh = cfg.ThinkingLevels.Default
		}
		return bindingValueHint(b.ThinkingLevel, inh, "inherit (thinking_levels.<role>, model thinking, default, medium)")
	}
	return ""
}

func toolBindingTopBinding(cfg *config.Config, toolKey string) config.ModelBinding {
	switch toolKey {
	case "agent":
		return config.ModelBinding{Provider: cfg.Tools.Agent.Provider, Model: cfg.Tools.Agent.Model, ThinkingLevel: cfg.Tools.Agent.ThinkingLevel}
	case "agent_swarm":
		return config.ModelBinding{Provider: cfg.Tools.AgentSwarm.Provider, Model: cfg.Tools.AgentSwarm.Model, ThinkingLevel: cfg.Tools.AgentSwarm.ThinkingLevel}
	case "delegate_to":
		return config.ModelBinding{Provider: cfg.Tools.DelegateTo.Provider, Model: cfg.Tools.DelegateTo.Model, ThinkingLevel: cfg.Tools.DelegateTo.ThinkingLevel}
	}
	return config.ModelBinding{}
}

func toolBindingRoleBinding(cfg *config.Config, toolKey, roleName string) config.ModelBinding {
	switch toolKey {
	case "agent":
		return cfg.Tools.Agent.Roles[roleName]
	case "agent_swarm":
		return cfg.Tools.AgentSwarm.Roles[roleName]
	case "delegate_to":
		return cfg.Tools.DelegateTo.Roles[roleName]
	}
	return config.ModelBinding{}
}

func toolBindingEffectiveBinding(cfg *config.Config, toolKey, roleName string) config.ModelBinding {
	if roleName == "" {
		return toolBindingTopBinding(cfg, toolKey)
	}
	top := toolBindingTopBinding(cfg, toolKey)
	return config.MergeModelBinding(top, toolBindingRoleBinding(cfg, toolKey, roleName))
}

func toolBindingFieldItems(cfg *config.Config, b config.ModelBinding, toolKey string) []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "provider", Label: "Provider", Description: toolBindingFieldDesc(cfg, b, toolKey, "provider"), PreserveOrder: true},
		{Value: "model", Label: "Model", Description: toolBindingFieldDesc(cfg, b, toolKey, "model"), PreserveOrder: true},
		{Value: "thinking_level", Label: "Thinking level", Description: toolBindingFieldDesc(cfg, b, toolKey, "thinking_level"), PreserveOrder: true},
	}
}

func toolBindingRowItems(cfg *config.Config, toolKey, roleName string) []tui.SelectorItem {
	items := toolBindingFieldItems(cfg, toolBindingEffectiveBinding(cfg, toolKey, roleName), toolKey)
	if roleName != "" {
		return items
	}
	for _, r := range cfg.ToolBindingRoleNames(toolKey) {
		rb := toolBindingRoleBinding(cfg, toolKey, r)
		desc := roleModelSummary(rb.Model, rb.Provider)
		items = append(items, tui.SelectorItem{Value: "role:" + r, Label: r, Description: desc, PreserveOrder: true})
	}
	return items
}

func (m *configMenu) renderToolBindingRows(toolKey, roleName string) {
	items := toolBindingRowItems(m.ctx.Config, toolKey, roleName)
	m.selectPage(toolBindingPageTitle(toolKey, roleName), items, "", func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if strings.HasPrefix(selected, "role:") {
			r := strings.TrimPrefix(selected, "role:")
			m.open(func() { m.openToolRoleBindingPage(toolKey, r) })
			return
		}
		field := selected
		m.open(func() { m.selectToolBindingField(toolKey, roleName, field) })
	})
}

func (m *configMenu) selectToolBindingField(toolKey, roleName, field string) {
	m.current = func() { m.selectToolBindingField(toolKey, roleName, field) }
	key := "tools." + toolKey + "."
	if roleName != "" {
		key = "tools." + toolKey + ".roles." + roleName + "."
	}
	fullKey := key + field
	b := toolBindingEffectiveBinding(m.ctx.Config, toolKey, roleName)
	switch field {
	case "provider":
		m.selectPage("Tool binding provider:", toolBindingProviderPickerItems(m.ctx.Config), curOrInheritValue(b.Provider), m.toolBindingFieldPickerCallback(fullKey))
	case "model":
		m.selectPage("Tool binding model:", toolBindingModelPickerItems(m.ctx.Config), curOrInheritValue(b.Model), m.toolBindingFieldPickerCallback(fullKey))
	default:
		inherit := m.ctx.Config.ThinkingLevels.Default
		m.selectPage("Tool binding thinking level:", thinkingLevelPickerItems(inherit), curOrInheritValue(b.ThinkingLevel), m.toolBindingFieldPickerCallback(fullKey))
	}
}

func curOrInheritValue(v string) string {
	if v == "" {
		return inheritClearValue
	}
	return v
}

func toolBindingProviderPickerItems(cfg *config.Config) []tui.SelectorItem {
	items := []tui.SelectorItem{inheritPickerItem(cfg.ActiveProvider)}
	for _, it := range configuredProviderItems(cfg) {
		if it.Value == "" {
			continue
		}
		it.PreserveOrder = true
		items = append(items, it)
	}
	return items
}

func toolBindingModelPickerItems(cfg *config.Config) []tui.SelectorItem {
	items := []tui.SelectorItem{
		inheritPickerItem(cfg.ActiveModel),
		{Value: config.ModelMain, Label: config.ModelMain, Description: "live main session model", PreserveOrder: true},
	}
	for _, it := range configuredModelItems(cfg, cfg.ActiveModel) {
		it.PreserveOrder = true
		items = append(items, it)
	}
	return items
}

func (m *configMenu) toolBindingFieldPickerCallback(key string) func(string, bool) {
	return func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		m.applySet(key, v)
		m.back()
	}
}
