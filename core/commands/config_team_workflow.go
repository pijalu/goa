// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

// Workflow editor UI (/config → Teams → <team> → Workflow (N stages)).
// All saves go through saveTeamWorkflowCandidate, which validates a candidate
// DeepCopy (Config.Validate + TeamDefinition.ValidateWorkflow) BEFORE touching
// live config or calling saveTeamsSection, so invalid workflows never reach disk.
// loop_back_to stores the EARLIER stage's member name (config.TeamWorkflowStage.LoopBackTo).

const noLoopOptionValue = "__none__"

func teamWorkflowRowLabel(def config.TeamDefinition) string {
	return fmt.Sprintf("Workflow (%d stages)", len(def.Workflow))
}

func workflowRowDescription(def config.TeamDefinition) string {
	if !def.HasWorkflow() {
		return "no workflow defined — add ordered stages to enable /team:run"
	}
	return "ordered stages for /team:run (" + teamWorkflowMembersChain(def.Workflow) + ")"
}

func teamWorkflowMembersChain(stages []config.TeamWorkflowStage) string {
	names := make([]string, 0, len(stages))
	for _, s := range stages {
		names = append(names, s.Member)
	}
	return strings.Join(names, " → ")
}

func cloneWorkflowStages(stages []config.TeamWorkflowStage) []config.TeamWorkflowStage {
	out := make([]config.TeamWorkflowStage, len(stages))
	copy(out, stages)
	return out
}

// workflowStagesValid runs TeamDefinition's own workflow validator against a
// candidate stage list without mutating def.
func workflowStagesValid(def config.TeamDefinition, stages []config.TeamWorkflowStage) error {
	cand := def
	cand.Workflow = cloneWorkflowStages(stages)
	return cand.ValidateWorkflow()
}

func stageIndexInWorkflow(stages []config.TeamWorkflowStage, member string) int {
	for i, s := range stages {
		if s.Member == member {
			return i
		}
	}
	return -1
}

// availableWorkflowMembers returns resolved team member names usable at stage
// position stageIdx (stageIdx < 0 = appending a new stage): every defined
// member except those already referenced by other stages.
func availableWorkflowMembers(def config.TeamDefinition, stageIdx int) []string {
	members, err := def.ResolvedMembers()
	if err != nil {
		return nil
	}
	used := make(map[string]bool, len(def.Workflow))
	for i, s := range def.Workflow {
		if i != stageIdx {
			used[s.Member] = true
		}
	}
	out := make([]string, 0, len(members))
	for _, rm := range members {
		if !used[rm.Name] {
			out = append(out, rm.Name)
		}
	}
	return out
}

// saveTeamWorkflowCandidate validates stages on a candidate config DeepCopy
// before mutating m.ctx.Config or saving to disk. Returns true when saved.
func (m *configMenu) saveTeamWorkflowCandidate(teamName string, stages []config.TeamWorkflowStage) bool {
	cfg := m.ctx.Config
	if cfg == nil {
		m.flash("Config not available")
		return false
	}
	def, ok := cfg.Teams.Definitions[teamName]
	if !ok {
		m.flash(fmt.Sprintf("Team %q is not defined", teamName))
		return false
	}
	candDef := def
	candDef.Workflow = cloneWorkflowStages(stages)
	if err := candDef.ValidateWorkflow(); err != nil {
		m.flash("Invalid workflow: " + err.Error())
		return false
	}
	candidate := cfg.DeepCopy()
	if candidate.Teams.Definitions == nil {
		candidate.Teams.Definitions = map[string]config.TeamDefinition{}
	}
	candidate.Teams.Definitions[teamName] = candDef
	if err := candidate.Validate(); err != nil {
		m.flash("Invalid workflow: " + err.Error())
		return false
	}
	if cfg.Teams.Definitions == nil {
		cfg.Teams.Definitions = map[string]config.TeamDefinition{}
	}
	cfg.Teams.Definitions[teamName] = candDef
	m.saveTeamsSection()
	m.markActiveTeamDrift(teamName)
	return true
}

// ── Workflow list page ─────────────────────────────────────────────────────

func (m *configMenu) openTeamWorkflow(name string) {
	m.current = func() { m.openTeamWorkflow(name) }
	def, ok := m.ctx.Config.Teams.Definitions[name]
	if !ok {
		m.flash("Team " + name + " not defined")
		m.back()
		return
	}
	items := make([]tui.SelectorItem, 0, len(def.Workflow)+2)
	for i, s := range def.Workflow {
		items = append(items, tui.SelectorItem{
			Value:         fmt.Sprintf("stage:%d", i),
			Label:         fmt.Sprintf("%d. %s — %s", i+1, s.Member, teamStagePromptSummary(s.Prompt)),
			Description:   workflowLoopSummary(s),
			PreserveOrder: true,
		})
	}
	if len(availableWorkflowMembers(def, -1)) > 0 {
		items = append(items, tui.SelectorItem{
			Value:         "__add_stage__",
			Label:         "Add stage",
			Description:   "append a team member stage to this workflow",
			PreserveOrder: true,
		})
	}
	items = append(items, tui.SelectorItem{
		Value:         "__back__",
		Label:         "Back",
		Description:   "return to team detail",
		PreserveOrder: true,
	})
	m.selectPage(fmt.Sprintf("Workflow for %s (%d stages):", name, len(def.Workflow)), items, "", func(sel string, ok bool) {
		m.handleTeamWorkflowSelect(name, sel, ok)
	})
}

func workflowLoopSummary(s config.TeamWorkflowStage) string {
	if s.LoopBackTo == "" {
		return "runs once (no loop back)"
	}
	return fmt.Sprintf("loops back to %s (max iterations %d)", s.LoopBackTo, s.MaxIterations)
}

func (m *configMenu) handleTeamWorkflowSelect(name, sel string, ok bool) {
	if !ok || sel == "" || sel == "__back__" {
		m.back()
		return
	}
	if sel == "__add_stage__" {
		m.open(func() { m.chooseWorkflowStageMember(name, -1) })
		return
	}
	if strings.HasPrefix(sel, "stage:") {
		idx, err := strconv.Atoi(strings.TrimPrefix(sel, "stage:"))
		if err == nil {
			m.open(func() { m.openWorkflowStage(name, idx) })
			return
		}
	}
	m.renderCurrent()
}

// ── Stage editor page ──────────────────────────────────────────────────────

func (m *configMenu) openWorkflowStage(name string, idx int) {
	m.current = func() { m.openWorkflowStage(name, idx) }
	def, ok := m.ctx.Config.Teams.Definitions[name]
	if !ok || idx < 0 || idx >= len(def.Workflow) {
		m.flash("Stage not found in workflow")
		m.backOr(func() { m.openTeamWorkflow(name) })
		return
	}
	s := def.Workflow[idx]
	items := []tui.SelectorItem{
		{Value: "member", Label: "Member", Description: s.Member, PreserveOrder: true},
		{Value: "prompt", Label: "Prompt", Description: teamStagePromptSummary(s.Prompt), PreserveOrder: true},
		{Value: "loop", Label: "Loop back to", Description: workflowLoopTargetLabel(s.LoopBackTo), PreserveOrder: true},
		{Value: "max_iterations", Label: "Max iterations", Description: strconv.Itoa(s.MaxIterations) + " (0 = run once, no repeat)", PreserveOrder: true},
		{Value: "move_up", Label: "Move up", Description: "move this stage earlier (keeps loop_back_to backward)", PreserveOrder: true},
		{Value: "move_down", Label: "Move down", Description: "move this stage later (keeps loop_back_to backward)", PreserveOrder: true},
		{Value: "remove", Label: "Remove stage", Description: "remove stage for " + s.Member + " from workflow", PreserveOrder: true},
		{Value: "__back__", Label: "Back", Description: "return to workflow list", PreserveOrder: true},
	}
	m.selectPage(fmt.Sprintf("Stage %d — %s:", idx+1, s.Member), items, "", func(sel string, ok bool) {
		m.handleWorkflowStageAction(name, idx, sel, ok)
	})
}

func workflowLoopTargetLabel(loop string) string {
	if loop == "" {
		return "none"
	}
	return loop
}

func (m *configMenu) handleWorkflowStageAction(name string, idx int, sel string, ok bool) {
	if !ok || sel == "" || sel == "__back__" {
		m.back()
		return
	}
	handlers := map[string]func(){
		"member":         func() { m.open(func() { m.chooseWorkflowStageMember(name, idx) }) },
		"prompt":         func() { m.open(func() { m.promptWorkflowStagePrompt(name, idx) }) },
		"loop":           func() { m.open(func() { m.selectWorkflowStageLoop(name, idx) }) },
		"max_iterations": func() { m.open(func() { m.promptWorkflowStageMaxIterations(name, idx) }) },
		"move_up":        func() { m.moveTeamWorkflowStage(name, idx, -1) },
		"move_down":      func() { m.moveTeamWorkflowStage(name, idx, 1) },
		"remove":         func() { m.removeTeamWorkflowStageAt(name, idx) },
	}
	if fn, found := handlers[sel]; found {
		fn()
		return
	}
	m.renderCurrent()
}

// chooseWorkflowStageMember picks a defined member not already used by another
// stage. stageIdx < 0 appends a new stage then opens its editor; stageIdx >= 0
// changes stage stageIdx's member in place.
func (m *configMenu) chooseWorkflowStageMember(name string, stageIdx int) {
	m.current = func() { m.chooseWorkflowStageMember(name, stageIdx) }
	def, ok := m.ctx.Config.Teams.Definitions[name]
	if !ok {
		m.flash("Team " + name + " not defined")
		m.back()
		return
	}
	names := availableWorkflowMembers(def, stageIdx)
	if len(names) == 0 {
		m.flash("All team members already have a workflow stage (or no members are defined).")
		m.back()
		return
	}
	items := make([]tui.SelectorItem, 0, len(names))
	for _, memberName := range names {
		items = append(items, tui.SelectorItem{
			Value:         memberName,
			Label:         memberName,
			Description:   "member of team " + name,
			PreserveOrder: true,
		})
	}
	title := "Workflow stage member:"
	if stageIdx < 0 {
		title = "Member for new workflow stage:"
	}
	m.selectPage(title, items, "", func(memberName string, ok bool) {
		m.applyChosenWorkflowStageMember(name, stageIdx, memberName, ok)
	})
}

func (m *configMenu) applyChosenWorkflowStageMember(name string, stageIdx int, memberName string, ok bool) {
	if !ok || memberName == "" {
		m.back()
		return
	}
	def := m.ctx.Config.Teams.Definitions[name]
	stages := cloneWorkflowStages(def.Workflow)
	if stageIdx < 0 {
		stages = append(stages, config.TeamWorkflowStage{Member: memberName})
		newIdx := len(stages) - 1
		if m.saveTeamWorkflowCandidate(name, stages) {
			m.replace(func() { m.openWorkflowStage(name, newIdx) })
			return
		}
		m.renderCurrent()
		return
	}
	if stageIdx >= len(stages) {
		m.back()
		return
	}
	oldMember := stages[stageIdx].Member
	stages[stageIdx].Member = memberName
	// Keep later stages' loop_back_to references pointing at this stage.
	if oldMember != memberName {
		for j := stageIdx + 1; j < len(stages); j++ {
			if stages[j].LoopBackTo == oldMember {
				stages[j].LoopBackTo = memberName
			}
		}
	}
	if m.saveTeamWorkflowCandidate(name, stages) {
		m.back()
		return
	}
	m.renderCurrent()
}

func (m *configMenu) promptWorkflowStagePrompt(name string, idx int) {
	m.current = func() { m.promptWorkflowStagePrompt(name, idx) }
	stages := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
	if idx < 0 || idx >= len(stages) {
		m.back()
		return
	}
	m.showPrompt("Stage prompt (Esc to cancel; submit empty to use default role prompt):", stages[idx].Prompt, func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		updated := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
		if idx < 0 || idx >= len(updated) {
			m.back()
			return
		}
		updated[idx].Prompt = value
		if m.saveTeamWorkflowCandidate(name, updated) {
			m.back()
			return
		}
		m.renderCurrent()
	})
}

func (m *configMenu) selectWorkflowStageLoop(name string, idx int) {
	m.current = func() { m.selectWorkflowStageLoop(name, idx) }
	stages := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
	if idx < 0 || idx >= len(stages) {
		m.back()
		return
	}
	m.selectPage(fmt.Sprintf("Loop back to stage for %s (Esc to cancel):", stages[idx].Member), workflowLoopItems(stages, idx), "", func(sel string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if applyWorkflowLoopSelection(m, name, idx, sel) {
			m.back()
			return
		}
		m.renderCurrent()
	})
}

func workflowLoopItems(stages []config.TeamWorkflowStage, idx int) []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, idx+1)
	items = append(items, tui.SelectorItem{Value: noLoopOptionValue, Label: "none", Description: "no loop back — run once and advance", PreserveOrder: true})
	for j := 0; j < idx; j++ {
		items = append(items, tui.SelectorItem{
			Value:         stages[j].Member,
			Label:         fmt.Sprintf("%s (stage %d)", stages[j].Member, j+1),
			Description:   "loop back to this earlier stage",
			PreserveOrder: true,
		})
	}
	return items
}

func applyWorkflowLoopSelection(m *configMenu, name string, idx int, sel string) bool {
	updated := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
	if sel == noLoopOptionValue || sel == "" {
		updated[idx].LoopBackTo = ""
	} else {
		// Only accept an earlier stage's member name; anything else is refused.
		target := stageIndexInWorkflow(updated, sel)
		if target < 0 || target >= idx {
			m.flash(fmt.Sprintf("Invalid loop_back_to %q: must name an earlier stage (or none)", sel))
			return false
		}
		updated[idx].LoopBackTo = sel
	}
	return m.saveTeamWorkflowCandidate(name, updated)
}

func (m *configMenu) promptWorkflowStageMaxIterations(name string, idx int) {
	m.current = func() { m.promptWorkflowStageMaxIterations(name, idx) }
	stages := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
	if idx < 0 || idx >= len(stages) {
		m.back()
		return
	}
	m.showPrompt("Max loop iterations (0 = run once; integer >= 0, Esc to cancel):", strconv.Itoa(stages[idx].MaxIterations), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 {
			m.flash("Max iterations must be a non-negative integer (>= 0)")
			m.promptWorkflowStageMaxIterations(name, idx)
			return
		}
		updated := cloneWorkflowStages(m.ctx.Config.Teams.Definitions[name].Workflow)
		updated[idx].MaxIterations = n
		if m.saveTeamWorkflowCandidate(name, updated) {
			m.back()
			return
		}
		m.promptWorkflowStageMaxIterations(name, idx)
	})
}

// ── Pure reorder/remove helpers (loop-safe) ─────────────────────────────────

func (m *configMenu) moveTeamWorkflowStage(name string, idx, delta int) {
	def := m.ctx.Config.Teams.Definitions[name]
	stages, ok := reorderedWorkflowStages(def.Workflow, idx, delta)
	if !ok {
		m.flash("Cannot move stage further in that direction")
		m.renderCurrent()
		return
	}
	if err := workflowStagesValid(def, stages); err != nil {
		m.flash("Cannot move stage — breaks loop_back_to: " + err.Error())
		m.renderCurrent()
		return
	}
	if m.saveTeamWorkflowCandidate(name, stages) {
		m.replace(func() { m.openWorkflowStage(name, idx+delta) })
		return
	}
	m.renderCurrent()
}

func reorderedWorkflowStages(stages []config.TeamWorkflowStage, idx, delta int) ([]config.TeamWorkflowStage, bool) {
	target := idx + delta
	if idx < 0 || idx >= len(stages) || target < 0 || target >= len(stages) {
		return nil, false
	}
	out := cloneWorkflowStages(stages)
	out[idx], out[target] = out[target], out[idx]
	return out, true
}

func (m *configMenu) removeTeamWorkflowStageAt(name string, idx int) {
	def := m.ctx.Config.Teams.Definitions[name]
	stages, ok := removedWorkflowStage(def.Workflow, idx)
	if !ok {
		m.flash("Stage index out of range")
		m.renderCurrent()
		return
	}
	if err := workflowStagesValid(def, stages); err != nil {
		m.flash("Cannot remove stage — another stage loops back to it: " + err.Error())
		m.renderCurrent()
		return
	}
	if m.saveTeamWorkflowCandidate(name, stages) {
		m.back()
		return
	}
	m.renderCurrent()
}

func removedWorkflowStage(stages []config.TeamWorkflowStage, idx int) ([]config.TeamWorkflowStage, bool) {
	if idx < 0 || idx >= len(stages) {
		return nil, false
	}
	out := make([]config.TeamWorkflowStage, 0, len(stages)-1)
	out = append(out, stages[:idx]...)
	out = append(out, stages[idx+1:]...)
	return out, true
}

// ── Wizard workflow prompt (after team save) ───────────────────────────────

func (m *configMenu) offerWizardWorkflowPrompt(teamName string) {
	m.current = func() { m.offerWizardWorkflowPrompt(teamName) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Yes, configure workflow stages", Description: "add ordered stages now for /team run", PreserveOrder: true},
		{Value: "no", Label: "No, just open team details", Description: "keep team without a workflow (can add later in Workflow)", PreserveOrder: true},
	}
	m.selectPage("Configure workflow stages?", items, "no", func(sel string, ok bool) {
		if ok && sel == "yes" {
			// Ensure Back/Esc from workflow editor returns to team detail, then Teams list.
			m.current = func() { m.openTeamDetail(teamName) }
			m.open(func() { m.openTeamWorkflow(teamName) })
			return
		}
		m.replace(func() { m.openTeamDetail(teamName) })
	})
}
