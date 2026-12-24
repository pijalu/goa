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
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// Team policy subpages and multi-select helpers (/config → Teams → <team>):
// delegation policy, defaults (autonomy, turn_budget), gated triggers
// multi-select via ConfirmMulti, and quorum selector. All persistence runs
// through candidate DeepCopy validation BEFORE any ConfigSaver call.

func inheritOrValueLabel(val, fallback string) string {
	if val == "" {
		return fmt.Sprintf("%s (default)", fallback)
	}
	return val
}

func teamDefaultsSummary(def config.TeamDefinition) string {
	autonomy := def.Defaults.Autonomy
	if autonomy == "" {
		autonomy = "inherit"
	}
	return fmt.Sprintf("autonomy: %s · turn budget: %d (0 = inherit)", autonomy, def.Defaults.TurnBudget)
}

func teamReviewPolicyItems(hasReviewers bool) []tui.SelectorItem {
	if !hasReviewers {
		return []tui.SelectorItem{
			{Value: inheritClearValue, Label: "(inherit)", Description: "inherit default (no review without reviewer members)", PreserveOrder: true},
			{Value: config.TeamReviewOff, Label: "off", Description: "no review — main and workers only", PreserveOrder: true},
		}
	}
	return []tui.SelectorItem{
		{Value: config.TeamReviewAgent, Label: "agent", Description: "main agent requests reviews", PreserveOrder: true},
		{Value: config.TeamReviewFramework, Label: "framework", Description: "review after every main turn", PreserveOrder: true},
		{Value: config.TeamReviewGated, Label: "gated", Description: "review only on configured triggers", PreserveOrder: true},
	}
}

func defaultTeamMemberModel(cfg *config.Config, def config.TeamDefinition) string {
	if main, ok := def.MainMember(); ok && main.Member.Model != "" {
		return main.Member.Model
	}
	if cfg.ActiveModel != "" {
		return cfg.ActiveModel
	}
	if len(cfg.Models) > 0 {
		return cfg.Models[0].ID
	}
	return ""
}

// ── Gated triggers multi-select & quorum ──────────────────────────────────

func canonicalTeamTriggers() []string {
	return []string{
		config.TeamTriggerTurnEnd,
		config.TeamTriggerGoalComplete,
		config.TeamTriggerGoalTurn,
		config.TeamTriggerFileCommit,
		config.TeamTriggerRunComplete,
	}
}

func isCanonicalTeamTrigger(t string) bool {
	switch t {
	case config.TeamTriggerTurnEnd, config.TeamTriggerGoalComplete, config.TeamTriggerGoalTurn,
		config.TeamTriggerFileCommit, config.TeamTriggerRunComplete:
		return true
	default:
		return false
	}
}

func teamTriggerInList(list []string, want string) bool {
	for _, t := range list {
		if t == want {
			return true
		}
	}
	return false
}

func teamTriggerMultiOptions(current []string) []tui.ConfirmOption {
	triggers := canonicalTeamTriggers()
	options := make([]tui.ConfirmOption, 0, len(triggers)+1)
	for _, trig := range triggers {
		options = append(options, tui.ConfirmOption{
			ID:        trig,
			Label:     trig,
			Toggle:    true,
			DefaultOn: teamTriggerInList(current, trig),
		})
	}
	options = append(options, tui.ConfirmOption{
		ID:     "apply",
		Label:  "Apply selected triggers",
		Toggle: false,
	})
	return options
}

// canonicalSortedTriggers maps res.Selected into a deterministic sorted list
// of known trigger IDs (ignoring action rows or unexpected IDs).
func canonicalSortedTriggers(selected []string) []string {
	var chosen []string
	seen := map[string]bool{}
	for _, id := range selected {
		if isCanonicalTeamTrigger(id) && !seen[id] {
			seen[id] = true
			chosen = append(chosen, id)
		}
	}
	sort.Strings(chosen)
	if chosen == nil {
		chosen = []string{}
	}
	return chosen
}

// openGatedTriggersMultiSelect opens ctx.ConfirmMulti for triggers WITHOUT
// pushing a menu history frame (selector already detached on selection per
// MG1). Callbacks are generation-guarded and return to the gates editor once.
func (m *configMenu) openGatedTriggersMultiSelect(name string) {
	def := m.ctx.Config.Teams.Definitions[name]
	m.pageGen++
	m.navSeq++
	gen := m.pageGen
	m.ctx.ConfirmMulti(
		"Gated review triggers",
		"Space toggles a trigger; choose Apply selected triggers to save. At least one trigger is required for gated review.",
		teamTriggerMultiOptions(def.ReviewGates.Triggers),
		"",
		true,
		func(res tui.MultiConfirmResult) {
			m.finishGatedTriggersMultiSelect(name, gen, res)
		},
	)
}

func (m *configMenu) finishGatedTriggersMultiSelect(name string, gen uint64, res tui.MultiConfirmResult) {
	if gen != m.pageGen {
		return
	}
	if !res.Cancelled {
		m.applyGatedTriggersSelection(name, canonicalSortedTriggers(res.Selected))
	}
	m.replace(func() { m.openTeamGates(name) })
}

func (m *configMenu) applyGatedTriggersSelection(name string, chosen []string) bool {
	if m.ctx.Config.Teams.Definitions[name].EffectiveReview() == config.TeamReviewGated && len(chosen) == 0 {
		m.flash("Invalid team config: gated review requires at least one trigger")
		return false
	}
	candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
		d.ReviewGates.Triggers = chosen
	})
	if err != nil {
		m.flash("Invalid team config: " + err.Error())
		return false
	}
	if !m.persistTeamsCandidate(candidate) {
		return false
	}
	m.markActiveTeamDrift(name)
	return true
}

func (m *configMenu) openTeamQuorum(name string) {
	m.current = func() { m.openTeamQuorum(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: inheritClearValue, Label: "(default: all)", Description: "inherit quorum default (every reviewer must approve)", PreserveOrder: true},
		{Value: config.TeamQuorumAll, Label: "all", Description: "every reviewer must approve", PreserveOrder: true},
		{Value: config.TeamQuorumAny, Label: "any", Description: "at least one reviewer approves (remaining reviews cancelled)", PreserveOrder: true},
	}
	m.selectPage("Quorum:", items, curOrInheritValue(def.ReviewGates.Quorum), func(q string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if q == inheritClearValue {
			q = ""
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
			d.ReviewGates.Quorum = q
		})
		if err != nil {
			m.flash("Invalid team config: " + err.Error())
			m.renderCurrent()
			return
		}
		if !m.persistTeamsCandidate(candidate) {
			m.renderCurrent()
			return
		}
		m.markActiveTeamDrift(name)
		m.back()
	})
}

// ── Delegation & defaults ─────────────────────────────────────────────────

func (m *configMenu) openTeamDelegation(name string) {
	m.current = func() { m.openTeamDelegation(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: inheritClearValue, Label: "(inherit: agent)", Description: "use default delegation policy (agent)", PreserveOrder: true},
		{Value: config.TeamDelegationAgent, Label: "agent", Description: "workers may be delegated to via delegation tools", PreserveOrder: true},
		{Value: config.TeamDelegationOff, Label: "off", Description: "disable delegation tool for this team (workers stay registered for runs)", PreserveOrder: true},
	}
	m.selectPage("Delegation:", items, curOrInheritValue(def.Delegation), func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
			d.Delegation = v
		})
		if err != nil {
			m.flash("Invalid team config: " + err.Error())
			m.renderCurrent()
			return
		}
		if !m.persistTeamsCandidate(candidate) {
			m.renderCurrent()
			return
		}
		m.markActiveTeamDrift(name)
		m.back()
	})
}

func (m *configMenu) openTeamDefaults(name string) {
	m.current = func() { m.openTeamDefaults(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: "autonomy", Label: "Autonomy", Description: inheritOrValueLabel(def.Defaults.Autonomy, "inherit"), PreserveOrder: true},
		{Value: "turn_budget", Label: "Turn budget", Description: strconv.Itoa(def.Defaults.TurnBudget) + " (0 = inherit goals.default_turn_budget)", PreserveOrder: true},
	}
	m.selectPage("Defaults:", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		switch field {
		case "autonomy":
			m.open(func() { m.openTeamAutonomy(name) })
		case "turn_budget":
			m.open(func() { m.promptTeamTurnBudget(name) })
		}
	})
}

func (m *configMenu) openTeamAutonomy(name string) {
	m.current = func() { m.openTeamAutonomy(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: inheritClearValue, Label: "(inherit)", Description: "inherit session autonomy mode", PreserveOrder: true},
		{Value: string(internal.AutonomyYolo), Label: "yolo", Description: "auto-execute tool calls without confirmation", PreserveOrder: true},
		{Value: string(internal.AutonomyConfirm), Label: "confirm", Description: "confirm each tool call", PreserveOrder: true},
		{Value: string(internal.AutonomyReview), Label: "review", Description: "queue writes for batch review at turn end", PreserveOrder: true},
		{Value: string(internal.AutonomySolo), Label: "solo", Description: "auto-execute inside codebase with git commit/diff only", PreserveOrder: true},
	}
	m.selectPage("Team autonomy:", items, curOrInheritValue(def.Defaults.Autonomy), func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
			d.Defaults.Autonomy = v
		})
		if err != nil {
			m.flash("Invalid team config: " + err.Error())
			m.renderCurrent()
			return
		}
		if !m.persistTeamsCandidate(candidate) {
			m.renderCurrent()
			return
		}
		m.markActiveTeamDrift(name)
		m.back()
	})
}

func (m *configMenu) promptTeamTurnBudget(name string) {
	m.current = func() { m.promptTeamTurnBudget(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	m.showPrompt("Default turn budget for team goals (integer >= 0; 0 or empty inherits goals.default_turn_budget):", strconv.Itoa(def.Defaults.TurnBudget), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		budget, valid := parseTeamTurnBudgetInput(value)
		if !valid {
			m.flash("Turn budget must be a non-negative integer (>= 0); 0 or empty inherits default")
			m.renderCurrent()
			return
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
			d.Defaults.TurnBudget = budget
		})
		if err != nil {
			m.flash("Invalid team config: " + err.Error())
			m.renderCurrent()
			return
		}
		if !m.persistTeamsCandidate(candidate) {
			m.renderCurrent()
			return
		}
		m.markActiveTeamDrift(name)
		m.back()
	})
}

func parseTeamTurnBudgetInput(value string) (int, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return 0, true
	}
	n, err := strconv.Atoi(trimmed)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}
