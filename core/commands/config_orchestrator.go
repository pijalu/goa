// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

// saveOrchestratorSection persists the orchestrator config section to the
// home config, preserving other home settings (no full-config dump).
func (m *configMenu) saveOrchestratorSection() {
	m.saveHomeSection([]string{"orchestrator"}, m.ctx.Config.Orchestrator)
}

// saveGoalsSection persists the goals config section to the home config,
// preserving other home settings (no full-config dump).
func (m *configMenu) saveGoalsSection() {
	m.saveHomeSection([]string{"goals"}, m.ctx.Config.Goals)
}

// openOrchestratorMenu is the entry point for /config -> Orchestrator.
func (m *configMenu) openOrchestrator() {
	m.current = m.openOrchestrator
	cfg := m.ctx.Config
	items := []tui.SelectorItem{
		{Value: "roles", Label: "Roles", Description: fmt.Sprintf("%d configured", len(cfg.Orchestrator.Roles))},
		{Value: "templates", Label: "Templates", Description: orchestratorTemplatesLabel(cfg.Orchestrator)},
		{Value: "entry_role", Label: "Request role (entry_role)", Description: entryRoleLabel(cfg.Orchestrator.Defaults.EntryRole)},
		{Value: "pool", Label: "Pool", Description: poolLabel(cfg.Orchestrator.Pool)},
		{Value: "defaults", Label: "Defaults", Description: cfg.Orchestrator.Defaults.Topology},
		{Value: "retention", Label: "Retention", Description: retentionLabel(cfg.Orchestrator.Retention)},
	}
	m.ctx.SelectOption("Orchestrator settings:", items, "", func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		switch selected {
		case "roles":
			m.open(m.openOrchestratorRoles)
		case "templates":
			m.open(m.openOrchestratorTemplates)
		case "entry_role":
			m.open(m.openOrchestratorEntryRole)
		case "pool":
			m.open(m.openOrchestratorPool)
		case "defaults":
			m.open(m.openOrchestratorDefaults)
		case "retention":
			m.open(m.openOrchestratorRetention)
		}
	})
}

func entryRoleLabel(entryRole string) string {
	if strings.TrimSpace(entryRole) == "" {
		return "auto (orchestrator)"
	}
	return entryRole
}

func (m *configMenu) openOrchestratorEntryRole() {
	m.current = m.openOrchestratorEntryRole
	oCfg := m.ctx.Config.Orchestrator
	seen := map[string]bool{"orchestrator": true}
	var canonNames []string
	for name := range oCfg.Roles {
		canon := config.CanonicalOrchestratorRoleName(name)
		if canon == "" || seen[canon] {
			continue
		}
		seen[canon] = true
		canonNames = append(canonNames, canon)
	}
	canonNames = append(canonNames, "orchestrator")
	sort.Strings(canonNames)
	items := []tui.SelectorItem{{
		Value:         ":auto",
		Label:         "auto (orchestrator role)",
		Description:   "use template entry_role, else orchestrator",
		PreserveOrder: true,
		NonDeletable:  true,
	}}
	for _, canon := range canonNames {
		items = append(items, tui.SelectorItem{
			Value:         canon,
			Label:         canon,
			Description:   "receive user objective in this role (hub topology)",
			PreserveOrder: true,
			NonDeletable:  true,
		})
	}
	current := config.CanonicalOrchestratorRoleName(oCfg.Defaults.EntryRole)
	if current == "" {
		current = ":auto"
	}
	m.ctx.SelectOption("Request-receiving role (defaults.entry_role):", items, current, func(v string, ok bool) {
		if !ok || v == "" {
			m.back()
			return
		}
		if v == ":auto" {
			m.ctx.Config.Orchestrator.Defaults.EntryRole = ""
		} else {
			m.ctx.Config.Orchestrator.Defaults.EntryRole = config.CanonicalOrchestratorRoleName(v)
		}
		m.saveOrchestratorSection()
		m.openOrchestratorEntryRole()
	})
}

func poolLabel(p config.OrchestratorPoolConfig) string {
	if p.MaxTotalAgents <= 0 {
		return "unlimited total"
	}
	return fmt.Sprintf("max %d agents", p.MaxTotalAgents)
}

func retentionLabel(r config.OrchestratorRetentionConfig) string {
	if !r.Enabled || r.Days <= 0 {
		return "never"
	}
	return fmt.Sprintf("%d days", r.Days)
}

func orchestratorLabel(cfg *config.Config) string {
	return fmt.Sprintf("%d roles, %s", len(cfg.Orchestrator.Roles), cfg.Orchestrator.Defaults.Topology)
}

func orchestratorTemplatesLabel(o config.OrchestratorConfig) string {
	if o.DefaultTemplate != "" {
		return fmt.Sprintf("%d configured, default %s", len(o.Templates), o.DefaultTemplate)
	}
	return fmt.Sprintf("%d configured", len(o.Templates))
}

// --- roles -------------------------------------------------------------------

func (m *configMenu) openOrchestratorRoles() {
	m.current = m.openOrchestratorRoles
	items := orchestratorRoleItems(m.ctx.Config)
	items = append(items, tui.SelectorItem{
		Value: "__add__", Label: "— add role —",
		Description:   "configure a new orchestrator role (prompt presets or custom)",
		PreserveOrder: true, NonDeletable: true,
	})
	m.ctx.SelectOption("Orchestrator roles:", items, "", m.onOrchestratorRolesSelected)
}

func (m *configMenu) onOrchestratorRolesSelected(v string, ok bool) {
	if !ok || v == "" {
		m.back()
		return
	}
	switch {
	case v == "__add__":
		m.open(m.addOrchestratorRole)
	case strings.HasPrefix(v, "__delete__"):
		m.confirmRemoveRoleFromList(strings.TrimPrefix(v, "__delete__"))
	case strings.HasPrefix(v, "__edit__"):
		name := strings.TrimPrefix(v, "__edit__")
		m.open(func() { m.openRoleDetail(name) })
	default:
		m.open(func() { m.openRoleDetail(v) })
	}
}

func orchestratorRoleItems(cfg *config.Config) []tui.SelectorItem {
	names := make([]string, 0, len(cfg.Orchestrator.Roles))
	for name := range cfg.Orchestrator.Roles {
		names = append(names, name)
	}
	sort.Strings(names)
	items := make([]tui.SelectorItem, 0, len(names))
	for _, name := range names {
		role := cfg.Orchestrator.Roles[name]
		desc := formatBindingLabel(role) + " · " + thinkingLabel(role.ThinkingLevel)
		if len(role.AllowedTools) > 0 {
			desc += fmt.Sprintf(" (%d tools)", len(role.AllowedTools))
		}
		items = append(items, tui.SelectorItem{
			Value: name, Label: name, Description: desc,
			SearchLabel:   name + " " + desc + " " + role.Prompt,
			PreserveOrder: true, Editable: true,
		})
	}
	return items
}

func (m *configMenu) openRoleDetail(name string) {
	m.current = func() { m.openRoleDetail(name) }
	cfg := m.ctx.Config
	role, exists := cfg.Orchestrator.Roles[name]
	if !exists {
		m.openOrchestratorRoles()
		return
	}
	items := []tui.SelectorItem{
		{Value: "model", Label: "Model & provider", Description: formatBindingLabel(role), PreserveOrder: true, NonDeletable: true},
		{Value: "thinking", Label: "Thinking level", Description: thinkingLabel(role.ThinkingLevel), PreserveOrder: true, NonDeletable: true},
		{Value: "prompt", Label: "Instructions / prompt", Description: promptSummary(role.Prompt), PreserveOrder: true, NonDeletable: true},
		{Value: "tools", Label: "Allowed tools", Description: toolsSummary(role.AllowedTools), PreserveOrder: true, NonDeletable: true},
		{Value: "remove", Label: "Remove role", Description: name, PreserveOrder: true, NonDeletable: true},
	}
	m.ctx.SelectOption("Edit role "+name+":", items, "", func(field string, ok bool) {
		m.onRoleDetailField(name, field, ok)
	})
}

func (m *configMenu) onRoleDetailField(name, field string, ok bool) {
	if !ok || field == "" {
		m.back()
		return
	}
	switch field {
	case "remove":
		m.confirmRemoveRole(name)
	case "model":
		m.pickGlobalRoleModelField(name)
	case "thinking":
		m.promptRoleThinking(name)
	case "prompt":
		m.promptRolePrompt(name)
	case "tools":
		m.promptRoleTools(name)
	}
}

func (m *configMenu) pickGlobalRoleModelField(name string) {
	role := m.ctx.Config.Orchestrator.Roles[name]
	m.current = func() { m.pickGlobalRoleModelField(name) }
	m.pickRoleModelCallback("Role model ("+name+"):", role.Model, func(modelID, providerID string, ok bool) {
		if ok {
			if resolved, valid := m.resolveCatalogRoleModel(modelID, providerID); valid {
				updated := m.ctx.Config.Orchestrator.Roles[name]
				updated.Model = resolved.Model
				updated.Provider = resolved.Provider
				m.ctx.Config.Orchestrator.Roles[name] = updated
				m.saveOrchestratorSection()
			}
		}
		m.openRoleDetail(name)
	})
}

func (m *configMenu) promptRoleThinking(name string) {
	role := m.ctx.Config.Orchestrator.Roles[name]
	items, _ := templateThinkingItems()
	m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(role.ThinkingLevel), func(v string, ok bool) {
		if ok && v != "" {
			updated := m.ctx.Config.Orchestrator.Roles[name]
			updated.ThinkingLevel = normalizeThinkingSelection(v)
			m.ctx.Config.Orchestrator.Roles[name] = updated
			m.saveOrchestratorSection()
		}
		m.openRoleDetail(name)
	})
}

func (m *configMenu) promptRolePrompt(name string) {
	role := m.ctx.Config.Orchestrator.Roles[name]
	m.current = func() { m.promptRolePrompt(name) }
	pickRolePromptPreset(m.ctx, promptDirForConfig(m.ctx.Config), name, role.Prompt, func(_ string, value string, ok bool) {
		if ok {
			updated := m.ctx.Config.Orchestrator.Roles[name]
			updated.Prompt = strings.TrimSpace(value)
			m.ctx.Config.Orchestrator.Roles[name] = updated
			m.saveOrchestratorSection()
		}
		m.openRoleDetail(name)
	})
}

func (m *configMenu) promptRoleTools(name string) {
	cfg := m.ctx.Config
	role := cfg.Orchestrator.Roles[name]
	current := strings.Join(role.AllowedTools, ", ")
	m.ctx.ShowInput("Allowed tools (comma-separated):", current, func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		updated := cfg.Orchestrator.Roles[name]
		updated.AllowedTools = splitTrim(value, ",")
		cfg.Orchestrator.Roles[name] = updated
		m.saveOrchestratorSection()
		m.openRoleDetail(name)
	})
}

func (m *configMenu) confirmRemoveRole(name string) {
	m.current = func() { m.confirmRemoveRole(name) }
	m.ctx.SelectOption("Remove role "+name+"?", confirmItems(), "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.openRoleDetail(name)
			return
		}
		m.removeGlobalRole(name)
		if len(m.history) > 0 {
			m.history = m.history[:len(m.history)-1]
		}
		m.openOrchestratorRoles()
	})
}

// confirmRemoveRoleFromList handles '-' / Delete ("__delete__<name>") on the
// roles list without touching m.history, so Escape afterwards still backs up
// to the roles list's parent page.
func (m *configMenu) confirmRemoveRoleFromList(name string) {
	m.current = func() { m.confirmRemoveRoleFromList(name) }
	if _, exists := m.ctx.Config.Orchestrator.Roles[name]; !exists || strings.HasPrefix(name, "__") {
		m.openOrchestratorRoles()
		return
	}
	m.ctx.SelectOption("Remove role "+name+"?", confirmItems(), "no", func(v string, ok bool) {
		if ok && v == "yes" {
			m.removeGlobalRole(name)
		}
		m.openOrchestratorRoles()
	})
}

func (m *configMenu) removeGlobalRole(name string) {
	delete(m.ctx.Config.Orchestrator.Roles, name)
	m.saveOrchestratorSection()
	m.flash(fmt.Sprintf("Role %q removed.", name))
}

func (m *configMenu) addOrchestratorRole() {
	m.current = m.addOrchestratorRole
	m.ctx.ShowInput("Role name:", "", func(value string, ok bool) {
		if !ok || strings.TrimSpace(value) == "" {
			m.back()
			return
		}
		if err := config.ValidateOrchestratorRoleName(value); err != nil {
			m.flash("Invalid role name: " + err.Error())
			m.back()
			return
		}
		name := config.CanonicalOrchestratorRoleName(value)
		for existing := range m.ctx.Config.Orchestrator.Roles {
			if config.CanonicalOrchestratorRoleName(existing) == name {
				m.flash(fmt.Sprintf("Role %q already exists.", existing))
				m.back()
				return
			}
		}
		m.pickNewGlobalRoleModel(name, config.OrchestratorRole{})
	})
}

func (m *configMenu) pickNewGlobalRoleModel(name string, pending config.OrchestratorRole) {
	m.current = func() { m.pickNewGlobalRoleModel(name, pending) }
	m.pickRoleModelCallback("Role model ("+name+"):", config.ModelMain, func(modelID, providerID string, ok bool) {
		if !ok {
			m.back()
			return
		}
		resolved, valid := m.resolveCatalogRoleModel(modelID, providerID)
		if !valid {
			m.back()
			return
		}
		pending.Model = resolved.Model
		pending.Provider = resolved.Provider
		m.pickNewGlobalRoleThinking(name, pending)
	})
}

func (m *configMenu) pickNewGlobalRoleThinking(name string, pending config.OrchestratorRole) {
	m.current = func() { m.pickNewGlobalRoleThinking(name, pending) }
	items, _ := templateThinkingItems()
	m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(pending.ThinkingLevel), func(v string, ok bool) {
		if !ok || v == "" {
			m.back()
			return
		}
		pending.ThinkingLevel = normalizeThinkingSelection(v)
		m.pickNewGlobalRolePrompt(name, pending)
	})
}

func (m *configMenu) pickNewGlobalRolePrompt(name string, pending config.OrchestratorRole) {
	m.current = func() { m.pickNewGlobalRolePrompt(name, pending) }
	pickRolePromptPreset(m.ctx, promptDirForConfig(m.ctx.Config), name, pending.Prompt, func(presetKey, value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		pending.Prompt = strings.TrimSpace(value)
		if presetKey != "" && len(pending.AllowedTools) == 0 {
			pending.AllowedTools = rolePresetSuggestedTools(presetKey)
		}
		if m.ctx.Config.Orchestrator.Roles == nil {
			m.ctx.Config.Orchestrator.Roles = map[string]config.OrchestratorRole{}
		}
		m.ctx.Config.Orchestrator.Roles[name] = pending
		m.saveOrchestratorSection()
		m.openRoleDetail(name)
	})
}

// --- pool --------------------------------------------------------------------

func (m *configMenu) openOrchestratorPool() {
	m.current = m.openOrchestratorPool
	cfg := m.ctx.Config.Orchestrator.Pool
	items := []tui.SelectorItem{
		{Value: "max_total", Label: "Max total agents", Description: intLabel(cfg.MaxTotalAgents)},
		{Value: "per_model", Label: "Max agents per model", Description: fmt.Sprintf("%d rules", len(cfg.MaxAgentsPerModel))},
	}
	m.ctx.SelectOption("Orchestrator pool:", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		switch field {
		case "max_total":
			m.promptPoolInt("Max total agents:", &m.ctx.Config.Orchestrator.Pool.MaxTotalAgents, false)
		case "per_model":
			m.openPerModelPool()
		}
	})
}

func (m *configMenu) promptPoolInt(prompt string, target *int, allowZero bool) {
	m.ctx.ShowInput(prompt, fmt.Sprintf("%d", *target), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			m.flash("Invalid number: " + value)
			m.back()
			return
		}
		if n < 0 || (!allowZero && n == 0) {
			m.flash("Value must be positive")
			m.back()
			return
		}
		*target = n
		m.saveOrchestratorSection()
		m.openOrchestratorPool()
	})
}

func (m *configMenu) openPerModelPool() {
	m.current = m.openPerModelPool
	cfg := m.ctx.Config.Orchestrator.Pool
	models := make([]string, 0, len(cfg.MaxAgentsPerModel))
	for model := range cfg.MaxAgentsPerModel {
		models = append(models, model)
	}
	sort.Strings(models)
	items := make([]tui.SelectorItem, 0, len(models)+1)
	for _, model := range models {
		items = append(items, tui.SelectorItem{Value: model, Label: model, Description: fmt.Sprintf("%d", cfg.MaxAgentsPerModel[model])})
	}
	items = append(items, tui.SelectorItem{Value: "__add__", Label: "— add rule —", Description: "model-name=limit"})
	m.ctx.SelectOption("Per-model limits:", items, "", func(v string, ok bool) {
		if !ok || v == "" {
			m.back()
			return
		}
		if v == "__add__" {
			m.addPerModelRule()
			return
		}
		m.editPerModelRule(v)
	})
}

func (m *configMenu) addPerModelRule() {
	m.current = m.addPerModelRule
	m.ctx.ShowInput("Model name:", "", func(model string, ok bool) {
		if !ok || model == "" {
			m.back()
			return
		}
		m.ctx.ShowInput("Agent limit:", "1", func(limit string, ok bool) {
			if !ok {
				m.back()
				return
			}
			n, err := strconv.Atoi(strings.TrimSpace(limit))
			if err != nil || n < 1 {
				m.flash("Invalid limit")
				m.back()
				return
			}
			if m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel == nil {
				m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel = map[string]int{}
			}
			m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel[strings.TrimSpace(model)] = n
			m.saveOrchestratorSection()
			m.openPerModelPool()
		})
	})
}

func (m *configMenu) editPerModelRule(model string) {
	m.current = func() { m.editPerModelRule(model) }
	limit := m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel[model]
	items := []tui.SelectorItem{
		{Value: "edit", Label: "Edit limit", Description: fmt.Sprintf("%d", limit)},
		{Value: "remove", Label: "Remove rule", Description: model},
	}
	m.ctx.SelectOption("Rule for "+model+":", items, "", func(action string, ok bool) {
		if !ok || action == "" {
			m.back()
			return
		}
		if action == "remove" {
			delete(m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel, model)
			m.saveOrchestratorSection()
			m.openPerModelPool()
			return
		}
		m.ctx.ShowInput("Agent limit:", fmt.Sprintf("%d", limit), func(value string, ok bool) {
			if !ok {
				m.back()
				return
			}
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 1 {
				m.flash("Invalid limit")
				m.back()
				return
			}
			m.ctx.Config.Orchestrator.Pool.MaxAgentsPerModel[model] = n
			m.saveOrchestratorSection()
			m.openPerModelPool()
		})
	})
}

// --- defaults ----------------------------------------------------------------

func (m *configMenu) openOrchestratorDefaults() {
	m.current = m.openOrchestratorDefaults
	items := []tui.SelectorItem{
		{Value: config.OrchestratorTopologyHub, Label: "hub", Description: "central coordinator role"},
		{Value: config.OrchestratorTopologyFanout, Label: "fanout", Description: "all roles in parallel"},
		{Value: config.OrchestratorTopologyPipeline, Label: "pipeline", Description: "roles in sequence"},
	}
	m.ctx.SelectOption("Default topology:", items, m.ctx.Config.Orchestrator.Defaults.Topology, func(v string, ok bool) {
		if !ok || v == "" {
			m.back()
			return
		}
		m.ctx.Config.Orchestrator.Defaults.Topology = v
		m.saveOrchestratorSection()
		m.back()
	})
}

// --- retention ---------------------------------------------------------------

func (m *configMenu) openOrchestratorRetention() {
	m.current = m.openOrchestratorRetention
	cfg := m.ctx.Config.Orchestrator.Retention
	items := []tui.SelectorItem{
		{Value: "enabled", Label: "Enabled", Description: boolLabel(cfg.Enabled)},
		{Value: "days", Label: "Retention days", Description: retentionLabel(cfg)},
	}
	m.ctx.SelectOption("Orchestrator retention:", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		switch field {
		case "enabled":
			cfg.Enabled = !cfg.Enabled
			m.saveOrchestratorSection()
			m.openOrchestratorRetention()
		case "days":
			m.promptRetentionDays(&cfg.Enabled, &cfg.Days, m.saveOrchestratorSection, m.openOrchestratorRetention)
		}
	})
}

func (m *configMenu) promptRetentionDays(enabled *bool, days *int, save func(), reopen func()) {
	m.ctx.ShowInput("Retention days (0 = keep forever):", fmt.Sprintf("%d", *days), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			m.flash("Invalid number")
			m.back()
			return
		}
		*days = n
		if n > 0 {
			*enabled = true
		}
		save()
		reopen()
	})
}

// --- goals -------------------------------------------------------------------

func (m *configMenu) openGoalsRetention() {
	m.current = m.openGoalsRetention
	// Edit through a pointer to the LIVE config: saveGoalsSection serializes
	// m.ctx.Config.Goals, so mutations on a copy would be silently dropped.
	g := &m.ctx.Config.Goals
	items := []tui.SelectorItem{
		{Value: "enabled", Label: "Retention enabled", Description: boolLabel(g.Retention.Enabled)},
		{Value: "days", Label: "Retention days", Description: goalsRetentionLabel(g.Retention)},
		{Value: "auto_unblock", Label: "Auto-unblock goals", Description: boolLabel(g.AutoUnblockEnabled())},
		{Value: "fresh_context", Label: "Fresh context for new goals", Description: boolLabel(g.FreshContextEnabled())},
		{Value: "turn_budget", Label: "Default turn budget", Description: goalTurnBudgetLabel(g.DefaultTurnBudget)},
		{Value: "stall_turns", Label: "Stall watchdog", Description: goalStallTurnsLabel(g.StallTurns)},
	}
	m.ctx.SelectOption("Goals:", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		switch field {
		case "enabled":
			g.Retention.Enabled = !g.Retention.Enabled
			m.saveGoalsSection()
			m.openGoalsRetention()
		case "days":
			m.promptRetentionDays(&g.Retention.Enabled, &g.Retention.Days, m.saveGoalsSection, m.openGoalsRetention)
		case "auto_unblock":
			m.toggleGoalAutoUnblock()
		case "fresh_context":
			m.toggleGoalFreshContext()
		case "turn_budget":
			m.promptGoalLimit("Default turn budget for new goals (-1 = unlimited):", g.DefaultTurnBudget,
				func(n int) {
					g.DefaultTurnBudget = n
					m.saveGoalsSection()
					syncGoalLimits(m.ctx)
				}, m.openGoalsRetention)
		case "stall_turns":
			m.promptGoalLimit("Stall watchdog turns (0 or -1 = disabled):", g.StallTurns,
				func(n int) {
					g.StallTurns = n
					m.saveGoalsSection()
					syncGoalLimits(m.ctx)
				}, m.openGoalsRetention)
		}
	})
}

// goalTurnBudgetLabel renders goals.default_turn_budget for the menu
// (-1 = unlimited; 0 = unset, no implicit ceiling).
func goalTurnBudgetLabel(n int) string {
	switch {
	case n < 0:
		return "unlimited"
	case n == 0:
		return "unset"
	default:
		return fmt.Sprintf("%d turns", n)
	}
}

// goalStallTurnsLabel renders goals.stall_turns for the menu (0/-1 = off).
func goalStallTurnsLabel(n int) string {
	if n <= 0 {
		return "disabled"
	}
	return fmt.Sprintf("%d turns", n)
}

// promptGoalLimit asks for an integer limit value and applies it via onSave.
// Values below -1 are rejected (both goal limits share the >= -1 contract:
// -1 = unlimited/disabled). Invalid input flashes an error and reopens the
// page unchanged; cancel unwinds one level like the other prompts.
func (m *configMenu) promptGoalLimit(prompt string, current int, onSave func(int), reopen func()) {
	m.ctx.ShowInput(prompt, strconv.Itoa(current), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < -1 {
			m.flash("Invalid number (-1 or greater)")
			reopen()
			return
		}
		onSave(n)
		reopen()
	})
}

// toggleGoalAutoUnblock flips goals.auto_unblock and persists it. The field
// is tri-state (*bool); toggling from the default (nil = on) sets an explicit
// false, and back to true, so the choice survives cascade merges.
func (m *configMenu) toggleGoalAutoUnblock() {
	g := &m.ctx.Config.Goals
	next := !g.AutoUnblockEnabled()
	g.AutoUnblock = &next
	m.saveGoalsSection()
	m.flash("Auto-unblock goals " + toggleNextLabel(!next))
	m.openGoalsRetention()
}

// toggleGoalFreshContext flips goals.fresh_context (the default context mode
// for new goals) and persists it. Tri-state (*bool): nil = default true
// (clean context per goal); an explicit false makes new goals reuse the
// current conversation unless overridden per goal.
func (m *configMenu) toggleGoalFreshContext() {
	g := &m.ctx.Config.Goals
	next := !g.FreshContextEnabled()
	g.FreshContext = &next
	m.saveGoalsSection()
	m.flash("Fresh context for new goals " + toggleNextLabel(!next))
	m.openGoalsRetention()
}

func goalsRetentionLabel(r config.GoalsRetentionConfig) string {
	if !r.Enabled || r.Days <= 0 {
		return "never"
	}
	return fmt.Sprintf("%d days", r.Days)
}

func splitTrim(s, sep string) []string {
	parts := strings.Split(s, sep)
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
