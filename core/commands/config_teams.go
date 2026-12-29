// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/tui"
)

// /config → Teams: full team-definition CRUD (TEAMS.md §8.3), mirroring the
// orchestrator-roles editor (config_orchestrator.go). Definition mutations
// persist via saveHomeSection on the "teams" section and are revalidated
// per §3.5; the active-team selection persists to the project LOCAL layer
// (see saveTeamsActive).

func teamsLabel(cfg *config.Config) string {
	n := len(cfg.Teams.Definitions)
	if cfg.Teams.Active != "" {
		return fmt.Sprintf("%s (%d defined)", cfg.Teams.Active, n)
	}
	return fmt.Sprintf("%d defined", n)
}

// previewTeamsMutation applies mutate to a DeepCopy of cfg's Teams section and
// validates the candidate teams section BEFORE any ConfigSaver write. Neither
// cfg nor m.ctx.Config is mutated.
//
// Pre-existing team validation errors on untouched fields (e.g. a member model
// no longer present in models) never block an unrelated edit that introduces
// zero new validation messages (MG2 noNewValidationErrors contract); a clean
// baseline requires a clean candidate.
func validationErrorLines(err error) []string {
	if err == nil {
		return nil
	}
	if ve, ok := err.(*internal.ValidationError); ok {
		return ve.ErrList
	}
	return strings.Split(err.Error(), "\n")
}

// noNewValidationErrors reports whether candErr introduces zero new validation
// messages relative to baseErr (multiset comparison, independent of map
// iteration order of team definitions).
func noNewValidationErrors(baseErr, candErr error) bool {
	if candErr == nil {
		return true
	}
	remaining := make(map[string]int, len(validationErrorLines(baseErr)))
	for _, msg := range validationErrorLines(baseErr) {
		remaining[msg]++
	}
	for _, msg := range validationErrorLines(candErr) {
		if remaining[msg] == 0 {
			return false
		}
		remaining[msg]--
	}
	return true
}

func previewTeamsMutation(cfg *config.Config, mutate func(t *config.TeamsConfig) error) (*config.Config, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config not available")
	}
	candidate := cfg.DeepCopy()
	if candidate.Teams.Definitions == nil {
		candidate.Teams.Definitions = map[string]config.TeamDefinition{}
	}
	if mutate != nil {
		if err := mutate(&candidate.Teams); err != nil {
			return nil, err
		}
	}
	candErr := config.ValidateTeamsSection(candidate)
	if candErr == nil {
		return candidate, nil
	}
	baseErr := config.ValidateTeamsSection(cfg)
	if baseErr != nil && noNewValidationErrors(baseErr, candErr) {
		return candidate, nil
	}
	return nil, candErr
}

// previewTeamDefinitionMutation previews one team definition edit on a
// deep-copied candidate without mutating m.ctx.Config.
func previewTeamDefinitionMutation(cfg *config.Config, teamName string, mutate func(*config.TeamDefinition)) (*config.Config, error) {
	return previewTeamsMutation(cfg, func(tc *config.TeamsConfig) error {
		def, ok := tc.Definitions[teamName]
		if !ok {
			return fmt.Errorf("team %q is not defined", teamName)
		}
		mutate(&def)
		tc.Definitions[teamName] = def
		return nil
	})
}

// persistTeamsCandidate writes a preview-validated candidate teams section to
// home, committing to m.ctx.Config.Teams only after the saver succeeds. Every
// caller runs previewTeamsMutation / previewTeamDefinitionMutation first.
func (m *configMenu) persistTeamsCandidate(candidate *config.Config) bool {
	if candidate == nil {
		m.flash("Invalid team config: config not available")
		return false
	}
	if m.ctx.ConfigSaver != nil {
		if err := m.ctx.ConfigSaver.SaveHomeFieldValue([]string{"teams"}, candidate.Teams); err != nil {
			m.flash("Failed to save config: " + err.Error())
			return false
		}
	}
	m.ctx.Config.Teams = candidate.Teams
	return true
}

// persistTeamsActiveCandidate persists ONLY teams.active (from a validated
// candidate) to the project local layer, committing m.ctx.Config.Teams.Active
// only after the local write succeeds.
func (m *configMenu) persistTeamsActiveCandidate(candidate *config.Config) bool {
	if candidate == nil {
		m.flash("Invalid team config: config not available")
		return false
	}
	if m.ctx.ConfigSaver != nil {
		if err := m.ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, candidate.Teams.Active); err != nil {
			m.flash("Failed to save config: " + err.Error())
			return false
		}
	}
	m.ctx.Config.Teams.Active = candidate.Teams.Active
	return true
}

// saveTeamsSection validates the current m.ctx.Config.Teams on a DeepCopy
// strictly before saving (for direct callers that already mutated m.ctx.Config).
func (m *configMenu) saveTeamsSection() bool {
	if m.ctx.Config == nil {
		m.flash("Invalid team config: config not available")
		return false
	}
	candidate := m.ctx.Config.DeepCopy()
	if err := config.ValidateTeamsSection(candidate); err != nil {
		m.flash("Invalid team config: " + err.Error())
		return false
	}
	return m.persistTeamsCandidate(candidate)
}

// saveTeamsActive validates teams.active on a DeepCopy strictly before saving.
func (m *configMenu) saveTeamsActive() bool {
	if m.ctx.Config == nil {
		m.flash("Invalid team config: config not available")
		return false
	}
	candidate := m.ctx.Config.DeepCopy()
	if err := config.ValidateTeamsSection(candidate); err != nil {
		m.flash("Invalid team config: " + err.Error())
		return false
	}
	return m.persistTeamsActiveCandidate(candidate)
}

// openTeams is the entry point for /config → Teams. It presents one flat,
// wizard-forward list (mirroring /config → Models): — add team — first (the
// creation wizard), then every defined team (select to edit/remove), then the
// active-team row. Creation is one tap instead of buried under a definitions
// submenu; selecting a team opens its detail for edit/remove.
func (m *configMenu) openTeams() {
	m.current = m.openTeams
	cfg := m.ctx.Config
	items := []tui.SelectorItem{
		{Value: "__add__", Label: "— add team —", Description: "define a new team (wizard)", PreserveOrder: true, NonDeletable: true},
	}
	for _, name := range cfg.TeamNames() {
		def := cfg.Teams.Definitions[name]
		desc := teamOneLiner(def)
		if cfg.Teams.Active == name {
			desc += " · active"
		}
		items = append(items, tui.SelectorItem{Value: name, Label: name, Description: desc, PreserveOrder: true})
	}
	items = append(items, tui.SelectorItem{Value: "active", Label: "Active team", Description: orNone(cfg.Teams.Active), PreserveOrder: true, NonDeletable: true})
	m.selectPageWith("Teams:", items, "", tui.SelectorKeymap{}, false, func(selected string, ok bool) {
		if !ok || selected == "" {
			m.back()
			return
		}
		switch selected {
		case "__add__":
			m.open(m.addTeamWizard)
		case "active":
			m.open(m.openTeamsActive)
		default:
			// Selector delete hotkeys encode the selected value as a
			// __delete__ prefix. Handle it here rather than treating the
			// encoded value as a literal team name (which opened, for
			// example, "__delete__Local" as an edit page).
			if name, deleted := strings.CutPrefix(selected, "__delete__"); deleted {
				if _, exists := cfg.Teams.Definitions[name]; exists {
					m.open(func() { m.confirmRemoveTeam(name) })
				}
				return
			}
			// Push the Teams list so ESC from the detail returns here (one
			// level up) instead of closing the menu.
			m.open(func() { m.openTeamDetail(selected) })
		}
	})
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// openTeamsActive selects the session's active team (same set as /team).
func (m *configMenu) openTeamsActive() {
	m.current = m.openTeamsActive
	cfg := m.ctx.Config
	items := []tui.SelectorItem{{Value: inheritClearValue, Label: "(none)", Description: "no active team"}}
	for _, name := range cfg.TeamNames() {
		def := cfg.Teams.Definitions[name]
		items = append(items, tui.SelectorItem{Value: name, Label: name, Description: teamOneLiner(def), PreserveOrder: true})
	}
	m.selectPage("Active team:", items, curOrInheritValue(cfg.Teams.Active), func(selected string, ok bool) {
		m.applyActiveTeamSelection(selected, ok)
	})
}

func (m *configMenu) applyActiveTeamSelection(selected string, ok bool) {
	if !ok {
		m.back()
		return
	}
	if selected == inheritClearValue {
		selected = ""
	}
	cfg := m.ctx.Config
	candidate, err := previewTeamsMutation(cfg, func(tc *config.TeamsConfig) error {
		tc.Active = selected
		return nil
	})
	if err != nil {
		m.flash("Invalid team config: " + err.Error())
		m.renderCurrent()
		return
	}
	if !m.activateTeamInRuntime(selected) {
		m.renderCurrent()
		return
	}
	if !m.persistTeamsActiveCandidate(candidate) {
		m.renderCurrent()
		return
	}
	m.ctx.FooterRefresh()
	m.backOr(m.openTeams)
}

// activateTeamInRuntime routes runtime activation/deactivation through the
// team manager so config and RUNTIME state move together, after candidate
// validation passed and before persisting m.ctx.Config.Teams.Active. Falls back
// to config-only when no manager is wired (headless contexts).
func (m *configMenu) activateTeamInRuntime(selected string) bool {
	tm := teamManager(m.ctx)
	if tm == nil {
		return true
	}
	if selected == "" {
		if err := tm.Deactivate(); err != nil {
			m.flash("Cannot deactivate team: " + err.Error())
			return false
		}
		return true
	}
	if err := tm.Activate(selected); err != nil {
		m.flash("Cannot activate team " + selected + ": " + err.Error())
		return false
	}
	return true
}

// openTeamDetail edits one team definition.
func (m *configMenu) openTeamDetail(name string) {
	m.current = func() { m.openTeamDetail(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: "description", Label: "Description", Description: orNone(def.Description), PreserveOrder: true},
		{Value: "review", Label: "Review policy", Description: def.EffectiveReview(), PreserveOrder: true},
		{Value: "delegation", Label: "Delegation", Description: inheritOrValueLabel(def.Delegation, config.TeamDelegationAgent), PreserveOrder: true},
		{Value: "members", Label: "Members", Description: teamMembersSummary(def), PreserveOrder: true},
		{Value: "workflow", Label: teamWorkflowRowLabel(def), Description: workflowRowDescription(def), PreserveOrder: true},
		{Value: "defaults", Label: "Defaults", Description: teamDefaultsSummary(def), PreserveOrder: true},
		{Value: "remove", Label: "Remove team", Description: name, PreserveOrder: true},
	}
	if def.EffectiveReview() == config.TeamReviewGated {
		items = insertSelectorItem(items, 2, tui.SelectorItem{
			Value: "gates", Label: "Gated triggers", Description: fmt.Sprintf("%s (quorum: %s)", strings.Join(def.ReviewGates.Triggers, ","), def.EffectiveQuorum()), PreserveOrder: true,
		})
	}
	m.selectPage("Edit team "+name+":", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		// Push the detail page so ESC from any sub-page returns here (one
		// level up) instead of closing the menu.
		switch field {
		case "description":
			m.open(func() { m.promptTeamField(name, "description") })
		case "review":
			m.open(func() { m.openTeamReviewPolicy(name) })
		case "gates":
			m.open(func() { m.openTeamGates(name) })
		case "delegation":
			m.open(func() { m.openTeamDelegation(name) })
		case "defaults":
			m.open(func() { m.openTeamDefaults(name) })
		case "members":
			m.open(func() { m.openTeamMembers(name) })
		case "workflow":
			m.open(func() { m.openTeamWorkflow(name) })
		case "remove":
			m.open(func() { m.confirmRemoveTeam(name) })
		}
	})
}

func insertSelectorItem(items []tui.SelectorItem, at int, item tui.SelectorItem) []tui.SelectorItem {
	if at > len(items) {
		at = len(items)
	}
	return append(items[:at], append([]tui.SelectorItem{item}, items[at:]...)...)
}

// teamMembersSummary renders the member list compactly.
func teamMembersSummary(def config.TeamDefinition) string {
	members, err := def.ResolvedMembers()
	if err != nil {
		return "<invalid>"
	}
	parts := make([]string, 0, len(members))
	for _, rm := range members {
		parts = append(parts, rm.Name+":"+rm.Member.Role)
	}
	return strings.Join(parts, ", ")
}

// promptTeamField edits a scalar team field (description).
func (m *configMenu) promptTeamField(name, field string) {
	m.current = func() { m.promptTeamField(name, field) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	m.showPrompt("Team "+field+":", def.Description, func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		candidate, err := previewTeamDefinitionMutation(cfg, name, func(d *config.TeamDefinition) {
			d.Description = strings.TrimSpace(value)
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
		// Return to the (already-pushed) team detail page.
		m.back()
	})
}

// openTeamReviewPolicy selects the review policy.
func (m *configMenu) openTeamReviewPolicy(name string) {
	m.current = func() { m.openTeamReviewPolicy(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	hasReviewers := len(def.Reviewers()) > 0
	items := teamReviewPolicyItems(hasReviewers)
	current := def.Review
	if current == "" {
		if hasReviewers {
			current = def.EffectiveReview()
		} else {
			current = inheritClearValue
		}
	}
	title := "Review policy:"
	if hasReviewers {
		title = "Review policy (switch reviewer roles to worker for off):"
	}
	m.selectPage(title, items, current, func(v string, ok bool) {
		m.applyTeamReviewPolicyChoice(name, v, ok)
	})
}

func (m *configMenu) applyTeamReviewPolicyChoice(name, v string, ok bool) {
	if !ok {
		m.back()
		return
	}
	if v == inheritClearValue {
		v = ""
	}
	candidate, err := previewTeamDefinitionMutation(m.ctx.Config, name, func(d *config.TeamDefinition) {
		d.Review = v
		if v == config.TeamReviewGated && len(d.ReviewGates.Triggers) == 0 {
			d.ReviewGates.Triggers = []string{config.TeamTriggerTurnEnd}
		}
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
	// Return to the (already-pushed) team detail page.
	m.back()
}

// openTeamGates edits gated triggers (multi-select) and quorum.
func (m *configMenu) openTeamGates(name string) {
	m.current = func() { m.openTeamGates(name) }
	def := m.ctx.Config.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: "triggers", Label: "Triggers", Description: orNone(strings.Join(def.ReviewGates.Triggers, ",")), PreserveOrder: true},
		{Value: "quorum", Label: "Quorum", Description: inheritOrValueLabel(def.ReviewGates.Quorum, config.TeamQuorumAll), PreserveOrder: true},
	}
	m.selectPage("Gated review:", items, "", func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		switch v {
		case "triggers":
			m.openGatedTriggersMultiSelect(name)
		case "quorum":
			m.open(func() { m.openTeamQuorum(name) })
		}
	})
}

// openTeamMembers lists members with add entry point.
func (m *configMenu) openTeamMembers(name string) {
	m.current = func() { m.openTeamMembers(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	members, _ := def.ResolvedMembers()
	var items []tui.SelectorItem
	for _, rm := range members {
		items = append(items, tui.SelectorItem{
			Value:       rm.Name,
			Label:       rm.Name,
			Description: fmt.Sprintf("%s · %s%s", rm.Member.Role, rm.Member.Model, memberThinkingSuffix(rm.Member)),
		})
	}
	items = append(items, tui.SelectorItem{Value: "__add__", Label: "— add member —", Description: "add a member to this team"})
	m.selectPageWith("Members of "+name+":", items, "", tui.SelectorKeymap{}, true, func(v string, ok bool) {
		if !ok || v == "" {
			m.back()
			return
		}
		if v == "__add__" {
			m.open(func() { m.addTeamMember(name) })
			return
		}
		m.open(func() { m.openMemberDetail(name, v) })
	})
}

func memberThinkingSuffix(mem config.TeamMember) string {
	if mem.ThinkingLevel == "" {
		return ""
	}
	return "/" + mem.ThinkingLevel
}

// teamMemberByName returns a pointer-style accessor to a member (canonical
// Members map or shorthand) for editing.
func teamMemberByName(def config.TeamDefinition, member string) (config.TeamMember, bool) {
	if len(def.Members) > 0 {
		mem, ok := def.Members[member]
		return mem, ok
	}
	switch member {
	case "main":
		if def.Main != nil {
			return *def.Main, true
		}
	case "companion":
		if def.Companion != nil {
			return *def.Companion, true
		}
	}
	return config.TeamMember{}, false
}

// setTeamMemberByName writes a member back (canonical or shorthand form).
func setTeamMemberByName(def *config.TeamDefinition, member string, mem config.TeamMember) {
	if len(def.Members) > 0 {
		def.Members[member] = mem
		return
	}
	switch member {
	case "main":
		def.Main = &mem
	case "companion":
		def.Companion = &mem
	}
}

// removeTeamMemberByName deletes a member (canonical or shorthand form).
func removeTeamMemberByName(def *config.TeamDefinition, member string) {
	if len(def.Members) > 0 {
		delete(def.Members, member)
		return
	}
	switch member {
	case "main":
		def.Main = nil
	case "companion":
		def.Companion = nil
	}
}

// openMemberDetail edits one member: model, provider, mode, thinking, role, remove.
func (m *configMenu) openMemberDetail(teamName, member string) {
	m.current = func() { m.openMemberDetail(teamName, member) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[teamName]
	mem, ok := teamMemberByName(def, member)
	if !ok {
		m.flash("Member " + member + " not found")
		m.back()
		return
	}
	role := mem.Role
	if role == "" {
		role = config.TeamRoleWorker
	}
	rm := resolvedMemberForEdit(def, member, mem)
	modelDesc := mem.Model
	if modelDesc == "" {
		modelDesc = "required (not set)"
	}
	provDesc, provCompact := memberProviderRowHints(cfg, mem)
	modeDesc, modeCompact := valueHintRow(mem.Mode != "", mem.Mode, m.memberModeInheritValue(cfg, rm), "")
	thinkDesc, thinkCompact := valueHintRow(mem.ThinkingLevel != "", mem.ThinkingLevel, m.memberThinkingInheritValue(cfg, def, rm), "")
	items := []tui.SelectorItem{
		{Value: "model", Label: "Model", Description: modelDesc},
		{Value: "provider", Label: "Provider", Description: provDesc, CompactDescription: provCompact},
		{Value: "mode", Label: "Mode", Description: modeDesc, CompactDescription: modeCompact},
		{Value: "thinking", Label: "Thinking level", Description: thinkDesc, CompactDescription: thinkCompact},
		{Value: "role", Label: "Role", Description: role},
		{Value: "remove", Label: "Remove member", Description: member},
	}
	m.selectPage(fmt.Sprintf("Edit %s.%s:", teamName, member), items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		switch field {
		case "model":
			m.open(func() {
				m.selectModelPage("Member model:", mem.Model, func(modelID string) {
					mem.Model = modelID
					// Contract: Model row sets model ID only and leaves an explicit
					// member.Provider override unchanged (Provider row owns it).
					// selectModelPage self-unwinds and renders parent once.
					m.saveMemberValidated(teamName, member, mem)
				})
			})
		case "provider":
			m.open(func() { m.selectMemberProvider(teamName, member, mem) })
		case "mode":
			m.open(func() { m.selectMemberMode(teamName, member, mem) })
		case "thinking":
			m.open(func() { m.selectMemberThinking(teamName, member, mem) })
		case "role":
			m.open(func() { m.selectMemberRole(teamName, member, mem) })
		case "remove":
			m.open(func() { m.confirmRemoveMember(teamName, member) })
		}
	})
}

// saveMember validates the edited team on a candidate DeepCopy BEFORE
// persisting, then commits to m.ctx.Config and marks active-team drift.
// Navigation is owned by callers so pages render at most once; returns false
// (with flash, zero ConfigSaver writes, and m.ctx.Config untouched) on error.
func (m *configMenu) saveMember(teamName, member string, mem config.TeamMember) bool {
	candidate, err := previewTeamDefinitionMutation(m.ctx.Config, teamName, func(def *config.TeamDefinition) {
		setTeamMemberByName(def, member, mem)
		normalizeTeamReviewForMembers(def)
	})
	if err != nil {
		m.flash("Invalid team config: " + err.Error())
		return false
	}
	if !m.persistTeamsCandidate(candidate) {
		return false
	}
	m.markActiveTeamDrift(teamName)
	return true
}

// memberInheritedProvider resolves the provider a member inherits when its
// Provider override is empty (model's provider, else active provider).
func memberInheritedProvider(cfg *config.Config, mem config.TeamMember) string {
	inh := providerIDForModel(cfg, mem.Model)
	if inh == "" {
		inh = cfg.ProviderForModel(mem.Model)
	}
	if inh == "" {
		inh = cfg.ActiveProvider
	}
	if inh == "" {
		inh = "active provider"
	}
	return inh
}

func memberProviderRowHints(cfg *config.Config, mem config.TeamMember) (string, string) {
	if mem.Provider != "" {
		return mem.Provider + " (override; Model keeps provider)", mem.Provider
	}
	return valueHintRow(false, "", memberInheritedProvider(cfg, mem), "")
}

// Member validation goes through previewTeamDefinitionMutation /
// ValidateTeamsSection on a candidate DeepCopy (see saveMember).
// saveMemberValidated pre-checks the edited member on a candidate DeepCopy via
// ValidateTeamsSection before persisting. Does not render or navigate.
func (m *configMenu) saveMemberValidated(teamName, member string, mem config.TeamMember) bool {
	return m.saveMember(teamName, member, mem)
}

// selectMemberProvider picks a provider override or (inherit) for one member.
func (m *configMenu) selectMemberProvider(teamName, member string, mem config.TeamMember) {
	m.current = func() { m.selectMemberProvider(teamName, member, mem) }
	cfg := m.ctx.Config
	items := []tui.SelectorItem{inheritPickerItem(memberInheritedProvider(cfg, mem))}
	for _, it := range configuredProviderItems(cfg) {
		if it.Value == "" {
			continue
		}
		it.PreserveOrder = true
		items = append(items, it)
	}
	m.selectPage("Member provider:", items, curOrInheritValue(mem.Provider), func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		mem.Provider = v
		if m.saveMemberValidated(teamName, member, mem) {
			m.back()
			return
		}
		m.renderCurrent()
	})
}

// markActiveTeamDrift flags the active team drifted after a definition edit
// (TEAMS.md §8.3 live-effect semantics).
func (m *configMenu) markActiveTeamDrift(teamName string) {
	if m.ctx.Config.Teams.Active != teamName {
		return
	}
	if tm := teamManager(m.ctx); tm != nil && tm.Active() == teamName {
		tm.MarkDrift()
		m.ctx.FooterRefresh()
	}
}

// resolvedMemberForEdit returns the normalized ResolvedMember for a member in
// the editor so role checks (main vs pool) and first-reviewer thinking
// resolution match TeamManager/applyPoolMembersLocked semantics.
func resolvedMemberForEdit(def config.TeamDefinition, member string, mem config.TeamMember) config.ResolvedMember {
	if members, err := def.ResolvedMembers(); err == nil {
		for _, rm := range members {
			if rm.Name == member {
				return rm
			}
		}
	}
	if mem.Role == "" {
		mem.Role = config.TeamRoleWorker
		if member == config.TeamRoleMain && def.Main != nil {
			mem.Role = config.TeamRoleMain
		}
	}
	return config.ResolvedMember{Name: member, Member: mem}
}

// memberModeInheritValue resolves what an unset member Mode inherits at runtime:
// main keeps the session's current major mode (cfg.ActiveMajor() fallback, as in
// showRoot); pool members get no mode tool filter ("all pool tools").
func (m *configMenu) memberModeInheritValue(cfg *config.Config, rm config.ResolvedMember) string {
	if rm.Member.Role != config.TeamRoleMain {
		return "all pool tools"
	}
	major := string(m.ctx.CurrentMode().Major)
	if major == "" {
		major = cfg.ActiveMajor()
	}
	return major
}

// memberThinkingInheritValue resolves what an unset member ThinkingLevel
// inherits at runtime: main keeps the model's level (or default) else live
// session thinking else GetThinkingLevel("main_agent"); pool members follow
// TeamMemberEffectiveThinking.
func (m *configMenu) memberThinkingInheritValue(cfg *config.Config, def config.TeamDefinition, rm config.ResolvedMember) string {
	if rm.Member.Role != config.TeamRoleMain {
		// Preview what clearing inherits: TeamMemberEffectiveThinking starts at
		// TeamMemberThinking (which includes rm.Member.ThinkingLevel), so zero
		// the member override on a local copy while keeping rm.Name/def for
		// first-reviewer resolution.
		rm.Member.ThinkingLevel = ""
		return cfg.TeamMemberEffectiveThinking(def, rm)
	}
	if level := cfg.ThinkingLevelForModel(rm.Member.Model); level != "" {
		return level
	}
	if m.ctx.AgentManager != nil {
		if level := m.ctx.GetThinkingLevel(); level != "" {
			return level
		}
	}
	return string(cfg.GetThinkingLevel("main_agent"))
}

// selectMemberMode picks a behavioral mode from the mode registry.
// The (inherit) row carries inheritClearValue (never "", which production
// selector delivery treats as Escape) and maps back to "" on select.
func (m *configMenu) selectMemberMode(teamName, member string, mem config.TeamMember) {
	m.current = func() { m.selectMemberMode(teamName, member, mem) }
	cfg := m.ctx.Config
	inheritDesc := "inherit: " + m.memberModeInheritValue(cfg, resolvedMemberForEdit(cfg.Teams.Definitions[teamName], member, mem))
	items := []tui.SelectorItem{{
		Value:              inheritClearValue,
		Label:              "(inherit)",
		Description:        inheritDesc,
		CompactDescription: inheritDesc,
		SearchLabel:        "(inherit)",
	}}
	if m.ctx.ModeRegistry != nil {
		majors := m.ctx.ModeRegistry.Majors()
		sort.Slice(majors, func(i, j int) bool { return majors[i] < majors[j] })
		for _, mj := range majors {
			items = append(items, tui.SelectorItem{Value: string(mj), Label: string(mj)})
		}
	}
	current := mem.Mode
	if current == "" {
		current = inheritClearValue
	}
	m.selectPage("Member mode:", items, current, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		mem.Mode = v
		if m.saveMember(teamName, member, mem) {
			m.back()
			return
		}
		m.renderCurrent()
	})
}

// selectMemberThinking picks a thinking level (or inherit via inheritClearValue).
func (m *configMenu) selectMemberThinking(teamName, member string, mem config.TeamMember) {
	m.current = func() { m.selectMemberThinking(teamName, member, mem) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[teamName]
	inheritDesc := "inherit: " + m.memberThinkingInheritValue(cfg, def, resolvedMemberForEdit(def, member, mem))
	items := []tui.SelectorItem{{
		Value:              inheritClearValue,
		Label:              "(inherit)",
		Description:        inheritDesc,
		CompactDescription: inheritDesc,
		SearchLabel:        "(inherit)",
	}}
	for _, lvl := range internal.AllThinkingLevels() {
		items = append(items, tui.SelectorItem{Value: string(lvl), Label: string(lvl)})
	}
	current := mem.ThinkingLevel
	if current == "" {
		current = inheritClearValue
	}
	m.selectPage("Member thinking level:", items, current, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		mem.ThinkingLevel = v
		if m.saveMember(teamName, member, mem) {
			m.back()
			return
		}
		m.renderCurrent()
	})
}

// selectMemberRole picks the role tag; promoting to main demotes the
// previous main to worker on the candidate before validation and save.
func (m *configMenu) selectMemberRole(teamName, member string, mem config.TeamMember) {
	m.current = func() { m.selectMemberRole(teamName, member, mem) }
	role := mem.Role
	if role == "" {
		role = config.TeamRoleWorker
	}
	items := []tui.SelectorItem{
		{Value: config.TeamRoleMain, Label: "main", Description: "drives turns (exactly one per team)"},
		{Value: config.TeamRoleReviewer, Label: "reviewer", Description: "reviews the main member's output"},
		{Value: config.TeamRoleWorker, Label: "worker", Description: "delegatable specialist"},
	}
	m.selectPage("Member role:", items, role, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, teamName, func(def *config.TeamDefinition) {
			if v == config.TeamRoleMain {
				demoteMainInDefinition(def, member)
			}
			mem.Role = v
			setTeamMemberByName(def, member, mem)
			normalizeTeamReviewForMembers(def)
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
		m.markActiveTeamDrift(teamName)
		m.back()
	})
}

// demoteMainInDefinition sets any current main member (other than keepMember)
// to worker on def so promoting a new main keeps exactly one.
func demoteMainInDefinition(def *config.TeamDefinition, keepMember string) {
	members, err := def.ResolvedMembers()
	if err != nil {
		return
	}
	for _, rm := range members {
		if rm.Member.Role == config.TeamRoleMain && rm.Name != keepMember {
			demoted := rm.Member
			demoted.Role = config.TeamRoleWorker
			setTeamMemberByName(def, rm.Name, demoted)
		}
	}
}

// normalizeTeamReviewForMembers downgrades a review policy that requires
// reviewers to off on candidate definitions that no longer have reviewers.
func normalizeTeamReviewForMembers(def *config.TeamDefinition) {
	if len(def.Reviewers()) > 0 {
		return
	}
	switch def.Review {
	case config.TeamReviewAgent, config.TeamReviewFramework, config.TeamReviewGated:
		def.Review = config.TeamReviewOff
	}
}

// addTeamMember prompts for a member name then opens its detail for editing.
func (m *configMenu) addTeamMember(teamName string) {
	m.current = func() { m.addTeamMember(teamName) }
	m.showPrompt("New member name (e.g. architect, sec-review):", "", func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		name := strings.TrimSpace(value)
		cfg := m.ctx.Config
		def := cfg.Teams.Definitions[teamName]
		if !config.IsValidMemberName(name) {
			m.flash("Invalid member name " + name + " — must match [a-z0-9][a-z0-9-]{0,63} (members become pool roles)")
			m.replace(func() { m.addTeamMember(teamName) })
			return
		}
		if _, exists := teamMemberByName(def, name); exists {
			m.flash("Member " + name + " already exists")
			m.backOr(func() { m.openTeamMembers(teamName) })
			return
		}
		candidate, err := previewTeamDefinitionMutation(cfg, teamName, func(d *config.TeamDefinition) {
			upgradeShorthandMembers(d)
			defaultModel := defaultTeamMemberModel(cfg, *d)
			d.Members[name] = config.TeamMember{Role: config.TeamRoleWorker, Model: defaultModel}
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
		m.markActiveTeamDrift(teamName)
		m.replace(func() { m.openMemberDetail(teamName, name) })
	})
}

// upgradeShorthandMembers converts main/companion shorthand to the canonical
// Members map on a candidate definition (no-op when already canonical).
func upgradeShorthandMembers(def *config.TeamDefinition) {
	if len(def.Members) > 0 {
		return
	}
	def.Members = map[string]config.TeamMember{}
	if def.Main != nil {
		main := *def.Main
		main.Role = config.TeamRoleMain
		def.Members["main"] = main
		def.Main = nil
	}
	if def.Companion != nil {
		comp := *def.Companion
		comp.Role = config.TeamRoleReviewer
		def.Members["companion"] = comp
		def.Companion = nil
	}
}

// confirmRemoveMember asks for confirmation before deleting a member. Last-main
// removal is refused by ValidateTeamsSection on the candidate preview (so the
// confirm prompt and its Cancel/Esc navigation round-trip stay intact).
func (m *configMenu) confirmRemoveMember(teamName, member string) {
	m.current = func() { m.confirmRemoveMember(teamName, member) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Remove " + member},
		{Value: "no", Label: "Cancel"},
	}
	m.selectPage("Remove member "+member+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.back()
			return
		}
		candidate, err := previewTeamDefinitionMutation(m.ctx.Config, teamName, func(d *config.TeamDefinition) {
			removeTeamMemberByName(d, member)
			normalizeTeamReviewForMembers(d)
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
		m.markActiveTeamDrift(teamName)
		// Skip the deleted member's detail frame without rendering it, then
		// pop back to the members list one level up.
		if len(m.history) > 0 {
			m.history = m.history[:len(m.history)-1]
		}
		m.backOr(func() { m.openTeamMembers(teamName) })
	})
}

// confirmRemoveTeam asks for confirmation before deleting a team. If the
// deleted team is active, clear teams.active along with its definition so the
// selector's delete action always has the expected confirm/remove behavior.
func (m *configMenu) confirmRemoveTeam(name string) {
	m.current = func() { m.confirmRemoveTeam(name) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Remove " + name},
		{Value: "no", Label: "Cancel"},
	}
	m.selectPage("Remove team "+name+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.backOr(func() { m.openTeamDetail(name) })
			return
		}
		m.applyConfirmedTeamRemoval(name)
	})
}

func (m *configMenu) applyConfirmedTeamRemoval(name string) {
	candidate, err := previewTeamsMutation(m.ctx.Config, func(tc *config.TeamsConfig) error {
		delete(tc.Definitions, name)
		if tc.Active == name {
			tc.Active = ""
		}
		return nil
	})
	if err != nil {
		m.flash("Invalid team config: " + err.Error())
		m.renderCurrent()
		return
	}
	if !m.persistRemovedTeam(candidate) {
		m.renderCurrent()
		return
	}
	m.backToPage(m.openTeams)
}

func (m *configMenu) persistRemovedTeam(candidate *config.Config) bool {
	prevActive := m.ctx.Config.Teams.Active
	if m.ctx.ConfigSaver != nil {
		if err := m.ctx.ConfigSaver.SaveHomeFieldValue([]string{"teams"}, candidate.Teams); err != nil {
			m.flash("Failed to save config: " + err.Error())
			return false
		}
		if candidate.Teams.Active != prevActive {
			if err := m.ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, candidate.Teams.Active); err != nil {
				m.flash("Failed to save active team clear: " + err.Error())
				m.ctx.Config.Teams = candidate.Teams
				return false
			}
		}
	}
	m.ctx.Config.Teams = candidate.Teams
	return true
}

// addTeamWizard creates a team: name → main model → review policy → reviewer
// model (when policy ≠ off) → save (§8.3). N-member teams are reachable by
// adding members afterwards in the detail view.
func (m *configMenu) addTeamWizard() {
	m.addTeamWizardPrompt("")
}

// addTeamWizardPrompt asks for the team name, pre-filling the input with
// prefill (a normalized suggestion after an invalid attempt). An invalid name
// flashes the rule and re-prompts with the suggested correction so one Enter
// accepts it.
func (m *configMenu) addTeamWizardPrompt(prefill string) {
	m.current = m.addTeamWizard
	m.showPrompt("New team name (letters, digits, spaces, -, _, .):", prefill, func(name string, ok bool) {
		if !ok {
			m.back()
			return
		}
		name = strings.TrimSpace(name)
		cfg := m.ctx.Config
		if !config.IsValidTeamName(name) {
			slug := config.NormalizeTeamNameSlug(name)
			if slug != "" && slug != name {
				m.flash("Invalid team name " + name + " — suggested: " + slug)
				m.replace(func() { m.addTeamWizardPrompt(slug) })
				return
			}
			m.flash("Invalid team name " + name + " — use letters, digits, spaces, -, _, . (start/end alphanumeric)")
			m.replace(func() { m.addTeamWizardPrompt("") })
			return
		}
		if _, exists := cfg.Teams.Definitions[name]; exists {
			m.flash("Team " + name + " already exists")
			m.backOr(m.openTeams)
			return
		}
		m.open(func() { m.wizardMainModel(name) })
	})
}

func (m *configMenu) wizardMainModel(teamName string) {
	m.selectModelPage("Main member model:", m.ctx.Config.ActiveModel, func(modelID string) {
		m.open(func() { m.wizardReviewPolicy(teamName, modelID) })
	})
}

func (m *configMenu) wizardReviewPolicy(teamName, mainModel string) {
	m.current = func() { m.wizardReviewPolicy(teamName, mainModel) }
	items := []tui.SelectorItem{
		{Value: config.TeamReviewAgent, Label: "agent", Description: "main agent requests reviews"},
		{Value: config.TeamReviewFramework, Label: "framework", Description: "review every turn"},
		{Value: config.TeamReviewGated, Label: "gated", Description: "review on triggers only"},
		{Value: config.TeamReviewOff, Label: "off", Description: "solo team (no reviewer)"},
	}
	m.selectPage("Review policy:", items, config.TeamReviewAgent, func(policy string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if policy == config.TeamReviewOff {
			m.wizardSave(teamName, mainModel, policy, "")
			return
		}
		m.open(func() { m.wizardReviewerModel(teamName, mainModel, policy) })
	})
}

func (m *configMenu) wizardReviewerModel(teamName, mainModel, policy string) {
	m.selectModelPage("Reviewer member model:", "", func(modelID string) {
		m.wizardSave(teamName, mainModel, policy, modelID)
	})
}

// wizardSave writes the shorthand-shaped team, persists, and opens detail.
func (m *configMenu) wizardSave(teamName, mainModel, policy, reviewerModel string) {
	cfg := m.ctx.Config
	if cfg.Teams.Definitions == nil {
		cfg.Teams.Definitions = map[string]config.TeamDefinition{}
	}
	def := config.TeamDefinition{
		Main:   &config.TeamMember{Model: mainModel},
		Review: policy,
	}
	if reviewerModel != "" {
		def.Companion = &config.TeamMember{Model: reviewerModel}
	}
	if policy == config.TeamReviewGated {
		def.ReviewGates = config.TeamReviewGates{Triggers: []string{config.TeamTriggerGoalComplete}}
	}
	candidate, err := previewTeamsMutation(cfg, func(tc *config.TeamsConfig) error {
		tc.Definitions[teamName] = def
		return nil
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
	// Land on a clean Teams-list-rooted stack so Esc from the post-save
	// workflow prompt / team detail never bounces back into wizard steps.
	m.history = nil
	m.current = m.openTeams
	m.open(func() { m.offerWizardWorkflowPrompt(teamName) })
}
