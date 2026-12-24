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

// saveTeamsSection persists the teams config section to the home config.
func (m *configMenu) saveTeamsSection() {
	m.saveHomeSection([]string{"teams"}, m.ctx.Config.Teams)
	if err := m.ctx.Config.Validate(); err != nil {
		m.flash("Saved with validation warning: " + err.Error())
	}
}

// saveTeamsActive persists ONLY teams.active to the project local layer
// (.goa/config.local.yaml — gitignored, per-developer), matching /team
// activation (persistActiveTeam): a team is a project-scoped working set, so
// its selection must neither leak across projects (home layer) nor dirty the
// committed project config.
func (m *configMenu) saveTeamsActive() {
	if m.ctx.ConfigSaver == nil {
		return
	}
	if err := m.ctx.ConfigSaver.SaveLocalFieldValue([]string{"teams", "active"}, m.ctx.Config.Teams.Active); err != nil {
		m.flash("Failed to save config: " + err.Error())
	}
	if err := m.ctx.Config.Validate(); err != nil {
		m.flash("Saved with validation warning: " + err.Error())
	}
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
		{Value: "__add__", Label: "— add team —", Description: "define a new team (wizard)", PreserveOrder: true},
	}
	for _, name := range cfg.TeamNames() {
		def := cfg.Teams.Definitions[name]
		desc := teamOneLiner(def)
		if cfg.Teams.Active == name {
			desc += " · active"
		}
		items = append(items, tui.SelectorItem{Value: name, Label: name, Description: desc, PreserveOrder: true})
	}
	items = append(items, tui.SelectorItem{Value: "active", Label: "Active team", Description: orNone(cfg.Teams.Active), PreserveOrder: true})
	m.selectPage("Teams:", items, "", func(selected string, ok bool) {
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
	items := []tui.SelectorItem{{Value: "", Label: "(none)", Description: "no active team"}}
	for _, name := range cfg.TeamNames() {
		def := cfg.Teams.Definitions[name]
		items = append(items, tui.SelectorItem{Value: name, Label: name, Description: teamOneLiner(def)})
	}
	m.selectPage("Active team:", items, cfg.Teams.Active, func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		// Route through the team manager so config and RUNTIME state move
		// together — previously this selector wrote config only, so the team
		// stayed active (hidden) until restart, and teams.active resurrected
		// it at the next start (RC-4). Fall back to config-only when no
		// manager is wired (headless contexts).
		if tm := teamManager(m.ctx); tm != nil {
			if selected == "" {
				if err := tm.Deactivate(); err != nil {
					m.flash("Cannot deactivate team: " + err.Error())
					m.backOr(m.openTeams)
					return
				}
			} else if err := tm.Activate(selected); err != nil {
				m.flash("Cannot activate team " + selected + ": " + err.Error())
				m.backOr(m.openTeams)
				return
			}
		}
		cfg.Teams.Active = selected
		m.saveTeamsActive()
		m.ctx.FooterRefresh()
		m.backOr(m.openTeams)
	})
}

// openTeamDetail edits one team definition.
func (m *configMenu) openTeamDetail(name string) {
	m.current = func() { m.openTeamDetail(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: "description", Label: "Description", Description: orNone(def.Description), PreserveOrder: true},
		{Value: "review", Label: "Review policy", Description: def.EffectiveReview(), PreserveOrder: true},
		{Value: "members", Label: "Members", Description: teamMembersSummary(def), PreserveOrder: true},
		{Value: "workflow", Label: teamWorkflowRowLabel(def), Description: workflowRowDescription(def), PreserveOrder: true},
		{Value: "remove", Label: "Remove team", Description: name, PreserveOrder: true},
	}
	if def.EffectiveReview() == config.TeamReviewGated {
		items = insertSelectorItem(items, 2, tui.SelectorItem{
			Value: "gates", Label: "Gated triggers", Description: fmt.Sprintf("%s (quorum: %s)", strings.Join(def.ReviewGates.Triggers, ","), def.EffectiveQuorum()),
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
		def.Description = strings.TrimSpace(value)
		cfg.Teams.Definitions[name] = def
		m.saveTeamsSection()
		// Return to the (already-pushed) team detail page.
		m.back()
	})
}

// openTeamReviewPolicy selects the review policy.
func (m *configMenu) openTeamReviewPolicy(name string) {
	m.current = func() { m.openTeamReviewPolicy(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: config.TeamReviewOff, Label: "off", Description: "no reviewer"},
		{Value: config.TeamReviewAgent, Label: "agent", Description: "main agent requests reviews"},
		{Value: config.TeamReviewFramework, Label: "framework", Description: "review after every main turn"},
		{Value: config.TeamReviewGated, Label: "gated", Description: "review only on defined triggers"},
	}
	m.selectPage("Review policy:", items, def.EffectiveReview(), func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		def.Review = v
		cfg.Teams.Definitions[name] = def
		m.saveTeamsSection()
		// Return to the (already-pushed) team detail page.
		m.back()
	})
}

// openTeamGates edits gated triggers (comma list) and quorum.
func (m *configMenu) openTeamGates(name string) {
	m.current = func() { m.openTeamGates(name) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[name]
	items := []tui.SelectorItem{
		{Value: "triggers", Label: "Triggers", Description: strings.Join(def.ReviewGates.Triggers, ",")},
		{Value: "quorum", Label: "Quorum", Description: def.EffectiveQuorum()},
	}
	m.selectPage("Gated review:", items, "", func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		switch v {
		case "triggers":
			m.showPrompt("Triggers (comma-separated: turn_end,goal_complete,goal_turn,file_commit,run_complete):", strings.Join(def.ReviewGates.Triggers, ","), func(value string, ok bool) {
				if !ok {
					m.back()
					return
				}
				def.ReviewGates.Triggers = splitTrim(value, ",")
				cfg.Teams.Definitions[name] = def
				m.saveTeamsSection()
				// Return to the (already-pushed) team detail page.
				m.back()
			})
		case "quorum":
			m.selectPage("Quorum:", []tui.SelectorItem{
				{Value: config.TeamQuorumAll, Label: "all", Description: "every reviewer must PASS"},
				{Value: config.TeamQuorumAny, Label: "any", Description: "first PASS wins"},
			}, def.EffectiveQuorum(), func(q string, ok bool) {
				if !ok {
					m.back()
					return
				}
				def.ReviewGates.Quorum = q
				cfg.Teams.Definitions[name] = def
				m.saveTeamsSection()
				// Return to the (already-pushed) team detail page.
				m.back()
			})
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
	m.selectPage("Members of "+name+":", items, "", func(v string, ok bool) {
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

// saveMember writes a member back, persists, and marks drift when the edited
// team is active. Navigation is owned by callers so pages render at most once.
func (m *configMenu) saveMember(teamName, member string, mem config.TeamMember) {
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[teamName]
	setTeamMemberByName(&def, member, mem)
	cfg.Teams.Definitions[teamName] = def
	m.saveTeamsSection()
	m.markActiveTeamDrift(teamName)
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

// teamMemberValidationProbe returns a candidate Config carrying only teamName's
// definition plus cfg's Models/Providers so validation runs the real team rules
// without failing on unrelated teams.
func teamMemberValidationProbe(cfg *config.Config, teamName string, def config.TeamDefinition) *config.Config {
	return &config.Config{
		Models:    cfg.Models,
		Providers: cfg.Providers,
		Teams:     config.TeamsConfig{Definitions: map[string]config.TeamDefinition{teamName: def}},
	}
}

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
// messages relative to baseErr (pre-existing warnings on untouched fields never
// block an edit, and no edit can introduce a new invalid save path).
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

// saveMemberValidated pre-checks the edited member on a candidate DeepCopy via
// Config.Validate: saves only when the edit introduces no new validation errors
// compared with the pre-edit candidate. Does not render or navigate.
func (m *configMenu) saveMemberValidated(teamName, member string, mem config.TeamMember) bool {
	cfg := m.ctx.Config
	candidate := cfg.DeepCopy()
	candDef := candidate.Teams.Definitions[teamName]
	setTeamMemberByName(&candDef, member, mem)
	baseDef := cfg.Teams.Definitions[teamName]
	baseErr := teamMemberValidationProbe(candidate, teamName, baseDef).Validate()
	candErr := teamMemberValidationProbe(candidate, teamName, candDef).Validate()
	if !noNewValidationErrors(baseErr, candErr) {
		m.flash("Invalid member settings: " + candErr.Error())
		return false
	}
	m.saveMember(teamName, member, mem)
	return true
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
		m.saveMember(teamName, member, mem)
		m.back()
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
		m.saveMember(teamName, member, mem)
		m.back()
	})
}

// selectMemberRole picks the role tag; promoting to main demotes the
// previous main to worker after the write (validation keeps exactly one).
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
		if v == config.TeamRoleMain {
			m.demoteExistingMain(teamName, member)
		}
		mem.Role = v
		m.saveMember(teamName, member, mem)
		m.back()
	})
}

// demoteExistingMain sets any current main member (other than keepMember)
// to worker, so promoting a new main keeps exactly one.
func (m *configMenu) demoteExistingMain(teamName, keepMember string) {
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[teamName]
	members, err := def.ResolvedMembers()
	if err != nil {
		return
	}
	for _, rm := range members {
		if rm.Member.Role == config.TeamRoleMain && rm.Name != keepMember {
			demoted := rm.Member
			demoted.Role = config.TeamRoleWorker
			setTeamMemberByName(&def, rm.Name, demoted)
		}
	}
	cfg.Teams.Definitions[teamName] = def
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
		// Shorthand teams upgrade to the canonical members map on first add
		// (the shorthand only holds main+companion).
		if len(def.Members) == 0 {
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
		def.Members[name] = config.TeamMember{Role: config.TeamRoleWorker}
		cfg.Teams.Definitions[teamName] = def
		m.saveTeamsSection()
		m.replace(func() { m.openMemberDetail(teamName, name) })
	})
}

// confirmRemoveMember deletes a member after confirmation; removing the last
// main is refused (validation would reject the team).
func (m *configMenu) confirmRemoveMember(teamName, member string) {
	m.current = func() { m.confirmRemoveMember(teamName, member) }
	cfg := m.ctx.Config
	def := cfg.Teams.Definitions[teamName]
	mem, _ := teamMemberByName(def, member)
	if mem.Role == config.TeamRoleMain {
		m.flash("Cannot remove the main member — promote another member to main first")
		m.backOr(func() { m.openTeamMembers(teamName) })
		return
	}
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Remove " + member},
		{Value: "no", Label: "Cancel"},
	}
	m.selectPage("Remove member "+member+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.back()
			return
		}
		removeTeamMemberByName(&def, member)
		cfg.Teams.Definitions[teamName] = def
		m.saveTeamsSection()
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
	cfg := m.ctx.Config
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Remove " + name},
		{Value: "no", Label: "Cancel"},
	}
	m.selectPage("Remove team "+name+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.backOr(func() { m.openTeamDetail(name) })
			return
		}
		delete(cfg.Teams.Definitions, name)
		if cfg.Teams.Active == name {
			cfg.Teams.Active = ""
			m.saveTeamsActive()
		}
		m.saveTeamsSection()
		m.backToPage(m.openTeams)
	})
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
	cfg.Teams.Definitions[teamName] = def
	m.saveTeamsSection()
	// Land on a clean Teams-list-rooted stack so Esc from the post-save
	// workflow prompt / team detail never bounces back into wizard steps.
	m.history = nil
	m.current = m.openTeams
	m.open(func() { m.offerWizardWorkflowPrompt(teamName) })
}
