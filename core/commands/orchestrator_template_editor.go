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

// orchestrator_template_editor.go — shared template creation/edit wizard used
// by BOTH /config → Orchestrator → Templates and /orchestrate's "+ New template".
// All edits mutate only templateDraft; Save performs one validated write.

type templateEditor struct {
	m        *configMenu
	draft    *templateDraft
	baseLen  int
	onFinish func(saved bool, id string)
}

// launchTemplateEditor opens the shared editor on m. When d is nil a new
// template draft is created starting from the ID prompt; otherwise the editor
// hub opens directly on a deep-copied draft of the given template.
// When onFinish is nil, finishing pops back to m's caller page; otherwise
// onFinish is invoked and m's standalone stack is cleared.
func launchTemplateEditor(m *configMenu, d *templateDraft, onFinish func(saved bool, id string)) {
	if m.ctx.Config == nil {
		m.flash("Configuration is not available.")
		return
	}
	if d == nil {
		d = newTemplateDraft(m.ctx.Config.Orchestrator)
	}
	e := &templateEditor{m: m, draft: d, onFinish: onFinish}
	if m.current != nil {
		m.history = append(m.history, m.current)
	}
	e.baseLen = len(m.history)
	if d.IsNew && d.ID == "" {
		e.promptNewID()
		return
	}
	e.showHub()
}

func (e *templateEditor) finish(saved bool) {
	if len(e.m.history) > e.baseLen {
		e.m.history = e.m.history[:e.baseLen]
	}
	if e.onFinish != nil {
		e.m.current = nil
		e.onFinish(saved, e.draft.ID)
		return
	}
	e.m.back()
}

// popChild and backToHub are intentionally absent: child pages are rendered
// directly inside selector/input callbacks (which run after the selector
// overlay has already closed). Pushing child pages with m.open or returning
// with m.back()/m.returnTo() renders a parent selector before the child result
// runs, stacking multiple capturing overlays on the TUI overlay stack.

func (e *templateEditor) flashErr(prefix string, err error) {
	e.m.flash(prefix + ": " + err.Error())
}

// --- create flow: ID then topology --------------------------------------------

func (e *templateEditor) promptNewID() {
	e.m.current = e.promptNewID
	e.m.ctx.ShowInput("Template ID:", e.draft.ID, func(value string, ok bool) {
		if !ok {
			e.finish(false)
			return
		}
		id := strings.TrimSpace(value)
		if err := e.checkNewTemplateID(id); err != nil {
			e.flashErr("Invalid template ID", err)
			e.promptNewID()
			return
		}
		e.draft.ID = id
		e.pickInitialTopology()
	})
}

func (e *templateEditor) checkNewTemplateID(id string) error {
	if err := config.ValidateOrchestratorTemplateID(id); err != nil {
		return err
	}
	if _, exists := e.m.ctx.Config.Orchestrator.Templates[id]; exists {
		return fmt.Errorf("template %q already exists", id)
	}
	return nil
}

func (e *templateEditor) pickInitialTopology() {
	e.m.current = e.pickInitialTopology
	current := e.draft.Topology
	if current == "" {
		current = defaultNewTemplateTopology(e.m.ctx.Config.Orchestrator)
	}
	e.m.ctx.SelectOption("Template topology:", templateTopologyItems(), current, func(v string, ok bool) {
		if !ok || v == "" {
			e.finish(false)
			return
		}
		e.draft.Topology = v
		e.showHub()
	})
}

// --- draft hub ---------------------------------------------------------------

func (e *templateEditor) showHub() {
	e.m.current = e.showHub
	items := []tui.SelectorItem{
		{Value: "topology", Label: "Topology", Description: e.draft.Topology, PreserveOrder: true, NonDeletable: true},
		{Value: "entry_role", Label: "Request role (entry_role)", Description: entryRoleLabel(e.draft.EntryRole), PreserveOrder: true, NonDeletable: true},
	}
	for _, name := range sortedTemplateRoleNames(e.draft.Roles) {
		role := e.draft.Roles[name]
		items = append(items, tui.SelectorItem{
			Value:              "role:" + name,
			Label:              "Role: " + name,
			Description:        formatRoleSummary(role),
			CompactDescription: formatBindingLabel(role),
			SearchLabel:        "role " + name + " " + formatRoleSummary(role),
			PreserveOrder:      true,
		})
	}
	defaultDesc, defaultCompact := e.defaultDraftSummary()
	items = append(items,
		tui.SelectorItem{Value: "__add_role__", Label: "+ Add role", Description: "add a role binding to the draft", PreserveOrder: true},
		tui.SelectorItem{Value: "__default__", Label: "Default template", Description: defaultDesc, CompactDescription: defaultCompact, PreserveOrder: true},
		tui.SelectorItem{Value: "__save__", Label: "Save template", Description: "validate and save template", PreserveOrder: true},
		tui.SelectorItem{Value: "__cancel__", Label: "Cancel", Description: "discard changes without saving", PreserveOrder: true},
	)
	kind := "Edit"
	if e.draft.IsNew {
		kind = "New"
	}
	e.m.ctx.SelectOption(fmt.Sprintf("%s template %s:", kind, e.draft.ID), items, "", e.onHubSelected)
}

func (e *templateEditor) defaultDraftSummary() (string, string) {
	current := e.m.ctx.Config.Orchestrator.DefaultTemplate
	if current == "" {
		current = "(none)"
	}
	switch e.draft.DefaultMode {
	case templateDefaultSet:
		return fmt.Sprintf("will set %s as default on save", e.draft.ID), "will set default"
	case templateDefaultClear:
		return "will clear default_template on save", "will clear default"
	default:
		return "keep current default: " + current, "keep current default"
	}
}

func (e *templateEditor) onHubSelected(v string, ok bool) {
	if !ok || v == "" || v == "__cancel__" {
		e.finish(false)
		return
	}
	switch v {
	case "topology":
		e.pickTopologyField()
	case "entry_role":
		e.pickEntryRoleField()
	case "__add_role__":
		e.promptAddRoleName()
	case "__default__":
		e.pickDefaultMode()
	case "__save__":
		e.saveDraft()
	default:
		if strings.HasPrefix(v, "role:") {
			name := strings.TrimPrefix(v, "role:")
			e.showRoleEditor(name)
		}
	}
}

func (e *templateEditor) saveDraft() {
	overridden, err := saveOrchestratorTemplateDraft(e.m.ctx, e.draft)
	if err != nil {
		e.flashErr("Cannot save template", err)
		e.showHub()
		return
	}
	id := e.draft.ID
	e.finish(true)
	if overridden {
		e.m.flash(fmt.Sprintf("Template %q written to home config, but a higher-precedence project/local layer overrides the effective template or default_template.", id))
		return
	}
	e.m.flash(fmt.Sprintf("Template %q saved.", id))
}

func templateTopologyItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: config.OrchestratorTopologyHub, Label: "hub", Description: "central coordinator role"},
		{Value: config.OrchestratorTopologyFanout, Label: "fanout", Description: "all roles in parallel"},
		{Value: config.OrchestratorTopologyPipeline, Label: "pipeline", Description: "roles in sequence"},
	}
}

func (e *templateEditor) pickTopologyField() {
	e.m.current = e.pickTopologyField
	e.m.ctx.SelectOption("Template topology:", templateTopologyItems(), e.draft.Topology, func(v string, ok bool) {
		if ok && v != "" {
			e.draft.Topology = v
		}
		e.showHub()
	})
}

func (e *templateEditor) pickEntryRoleField() {
	e.m.current = e.pickEntryRoleField
	seen := map[string]bool{}
	var names []string
	for name := range e.draft.Roles {
		canon := config.CanonicalOrchestratorRoleName(name)
		if canon == "" || seen[canon] {
			continue
		}
		seen[canon] = true
		names = append(names, canon)
	}
	if !seen["orchestrator"] {
		names = append(names, "orchestrator")
	}
	items := []tui.SelectorItem{{
		Value: ":auto", Label: "auto (template default / orchestrator)",
		Description: "inherit orchestrator.defaults.entry_role, else orchestrator", PreserveOrder: true, NonDeletable: true,
	}}
	sort.Strings(names)
	for _, name := range names {
		items = append(items, tui.SelectorItem{
			Value: name, Label: name, Description: "this role receives the user objective in hub runs",
			PreserveOrder: true, NonDeletable: true,
		})
	}
	cur := e.draft.EntryRole
	if cur == "" {
		cur = ":auto"
	}
	e.m.ctx.SelectOption("Template request role ("+e.draft.ID+"):", items, cur, func(v string, ok bool) {
		if ok && v != "" {
			if v == ":auto" {
				e.draft.EntryRole = ""
			} else {
				e.draft.EntryRole = v
			}
		}
		e.showHub()
	})
}

func (e *templateEditor) pickDefaultMode() {
	e.m.current = e.pickDefaultMode
	items := []tui.SelectorItem{
		{Value: "keep", Label: "Keep current default", Description: "do not change default_template"},
		{Value: "set", Label: "Set as default template", Description: e.draft.ID},
		{Value: "clear", Label: "Clear default template", Description: "clear default_template on save"},
	}
	current := "keep"
	switch e.draft.DefaultMode {
	case templateDefaultSet:
		current = "set"
	case templateDefaultClear:
		current = "clear"
	}
	e.m.ctx.SelectOption("Default template on save:", items, current, func(v string, ok bool) {
		if ok {
			switch v {
			case "keep":
				e.draft.DefaultMode = templateDefaultKeep
			case "set":
				e.draft.DefaultMode = templateDefaultSet
			case "clear":
				e.draft.DefaultMode = templateDefaultClear
			}
		}
		e.showHub()
	})
}

// --- thinking vocabulary (shared teams pattern) --------------------------------

func templateThinkingItems() ([]tui.SelectorItem, string) {
	items := []tui.SelectorItem{{
		Value:       inheritClearValue,
		Label:       "(inherit)",
		Description: "use model's thinking level (or thinking_levels.default)",
	}}
	for _, lvl := range internal.AllThinkingLevels() {
		items = append(items, tui.SelectorItem{Value: string(lvl), Label: string(lvl)})
	}
	return items, inheritClearValue
}

func thinkingPickerCurrent(level string) string {
	if level == "" {
		return inheritClearValue
	}
	return level
}

func normalizeThinkingSelection(v string) string {
	if v == inheritClearValue {
		return ""
	}
	return v
}
