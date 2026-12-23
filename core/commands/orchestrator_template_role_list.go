// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

// orchestrator_template_role_list.go — roles-first list page (with Selector
// +/-/e list mechanics) and known-role dropdown for template drafts.
// Every page mutates only e.draft.Roles (zero persistence until Save) and
// renders exactly one next page (selector/input) per callback so overlays never
// stack and inputs never open underneath a selector.

const (
	roleListAddValue     = "__add__"
	roleListDoneValue    = ":done"
	roleListGlobalValue  = ":global:"
	roleListDefaultDone  = "Done"
	roleListContinueDone = "Continue"
)

func roleListTitle(draftID string) string {
	return "Template roles (" + draftID + "):"
}

func (e *templateEditor) showRoleList(back, next func(), current, doneLabel string) {
	if back == nil {
		back = e.showHub
	}
	if doneLabel == "" {
		doneLabel = roleListDefaultDone
	}
	e.m.current = func() { e.showRoleList(back, next, current, doneLabel) }
	items := e.roleListItems(doneLabel)
	e.m.ctx.SelectOption(roleListTitle(e.draft.ID), items, current, func(v string, ok bool) {
		e.onRoleListSelected(v, ok, back, next, current, doneLabel)
	})
}

func (e *templateEditor) roleListItems(doneLabel string) []tui.SelectorItem {
	names := sortedTemplateRoleNames(e.draft.Roles)
	items := make([]tui.SelectorItem, 0, len(names)+2)
	for _, name := range names {
		role := e.draft.Roles[name]
		items = append(items, tui.SelectorItem{
			Value:         "role:" + name,
			Label:         name,
			Description:   formatRoleSummary(role) + " · " + promptSummary(role.Prompt),
			SearchLabel:   "role " + name + " " + formatRoleSummary(role) + " " + role.Prompt,
			PreserveOrder: true,
			Editable:      true,
		})
	}
	return append(items,
		tui.SelectorItem{
			Value: roleListAddValue, Label: "+ Add role",
			Description:   "choose a known role with its associated prompt, a global role, or a custom name",
			PreserveOrder: true, NonDeletable: true,
		},
		tui.SelectorItem{
			Value: roleListDoneValue, Label: doneLabel,
			Description:   "finish editing draft roles",
			PreserveOrder: true, NonDeletable: true,
		},
	)
}

func (e *templateEditor) onRoleListSelected(v string, ok bool, back, next func(), current, doneLabel string) {
	if !ok || v == "" {
		back()
		return
	}
	switch {
	case v == roleListAddValue || v == "__add_role__":
		e.pickKnownRoleToAdd(back, next, current, doneLabel)
	case v == roleListDoneValue:
		if next != nil {
			next()
		} else {
			back()
		}
	case strings.HasPrefix(v, "__delete__"):
		e.deleteRoleFromList(strings.TrimPrefix(v, "__delete__"), back, next, doneLabel)
	case strings.HasPrefix(v, "__edit__"):
		e.openRoleFromList(strings.TrimPrefix(v, "__edit__"), back, next, current, doneLabel)
	case strings.HasPrefix(v, "role:"):
		e.openRoleFromList(v, back, next, current, doneLabel)
	default:
		e.showRoleList(back, next, current, doneLabel)
	}
}

func (e *templateEditor) findDraftRoleKey(target string) (string, int) {
	names := sortedTemplateRoleNames(e.draft.Roles)
	canonTarget := config.CanonicalOrchestratorRoleName(target)
	for i, name := range names {
		if name == target || config.CanonicalOrchestratorRoleName(name) == canonTarget {
			return name, i
		}
	}
	return "", -1
}

func (e *templateEditor) deleteRoleFromList(rawValue string, back, next func(), doneLabel string) {
	target := strings.TrimPrefix(rawValue, "role:")
	key, idx := e.findDraftRoleKey(target)
	if key == "" {
		e.showRoleList(back, next, "", doneLabel)
		return
	}
	e.removeDraftRole(key)
	names := sortedTemplateRoleNames(e.draft.Roles)
	nextHighlight := ""
	if len(names) > 0 {
		if idx >= len(names) {
			idx = len(names) - 1
		}
		nextHighlight = "role:" + names[idx]
	}
	e.showRoleList(back, next, nextHighlight, doneLabel)
}

// removeDraftRole removes a role from the draft only and clears draft.EntryRole
// if it pointed at the removed role (canonical match). Never touches live config.
func (e *templateEditor) removeDraftRole(name string) {
	delete(e.draft.Roles, name)
	if e.draft.EntryRole != "" &&
		config.CanonicalOrchestratorRoleName(e.draft.EntryRole) == config.CanonicalOrchestratorRoleName(name) {
		e.draft.EntryRole = ""
	}
}

func (e *templateEditor) draftHasCanonicalRole(canonical string) bool {
	for name := range e.draft.Roles {
		if config.CanonicalOrchestratorRoleName(name) == canonical {
			return true
		}
	}
	return false
}

func (e *templateEditor) openRoleFromList(v string, back, next func(), current, doneLabel string) {
	target := strings.TrimPrefix(v, "role:")
	name, idx := e.findDraftRoleKey(target)
	if idx < 0 {
		e.showRoleList(back, next, current, doneLabel)
		return
	}
	roleBack := func() { e.showRoleList(back, next, "role:"+name, doneLabel) }
	e.showRoleEditorWithBack(name, roleBack, "Back to roles list")
}

// --- known-role dropdown -------------------------------------------------------

func isBuiltInKnownRoleKey(key string) bool {
	_, ok := rolePresetLabels[key]
	return ok
}

func (e *templateEditor) presetKnownRoleDropdownItems(promptDir string) []tui.SelectorItem {
	var items []tui.SelectorItem
	for _, key := range rolePresetOrder {
		if e.draftHasCanonicalRole(key) {
			continue
		}
		associated := renderPresetOrFallback(promptDir, key, key)
		items = append(items, tui.SelectorItem{
			Value: key, Label: key, Description: promptSummary(associated),
			SearchLabel:   key + " " + rolePresetSummaries[key] + " " + associated,
			PreserveOrder: true, NonDeletable: true,
		})
	}
	return items
}

func (e *templateEditor) globalKnownRoleDropdownItems(oRoles map[string]config.OrchestratorRole) []tui.SelectorItem {
	var items []tui.SelectorItem
	for _, gName := range sortedTemplateRoleNames(oRoles) {
		canon := config.CanonicalOrchestratorRoleName(gName)
		if canon == "" || e.draftHasCanonicalRole(canon) {
			continue
		}
		g := oRoles[gName]
		items = append(items, tui.SelectorItem{
			Value: roleListGlobalValue + gName, Label: gName,
			Description:   formatBindingLabel(g) + " · " + promptSummary(g.Prompt),
			SearchLabel:   gName + " " + formatBindingLabel(g) + " " + g.Prompt,
			PreserveOrder: true, NonDeletable: true,
		})
	}
	return items
}

func (e *templateEditor) knownRoleDropdownItems() []tui.SelectorItem {
	cfg := e.m.ctx.Config
	promptDir := promptDirForConfig(cfg)
	items := e.presetKnownRoleDropdownItems(promptDir)
	var oRoles map[string]config.OrchestratorRole
	if cfg != nil {
		oRoles = cfg.Orchestrator.Roles
	}
	items = append(items, e.globalKnownRoleDropdownItems(oRoles)...)
	return append(items, tui.SelectorItem{
		Value: rolePromptValueCustom, Label: "Custom role name…",
		Description:   "enter a custom role name and configure model, thinking level, and prompt",
		PreserveOrder: true, NonDeletable: true,
	})
}

func (e *templateEditor) pickKnownRoleToAdd(back, next func(), current, doneLabel string) {
	e.m.current = func() { e.pickKnownRoleToAdd(back, next, current, doneLabel) }
	items := e.knownRoleDropdownItems()
	e.m.ctx.SelectOption("Add role ("+e.draft.ID+"):", items, items[0].Value, func(v string, ok bool) {
		e.onKnownRoleSelected(v, ok, back, next, current, doneLabel)
	})
}

func (e *templateEditor) onKnownRoleSelected(v string, ok bool, back, next func(), current, doneLabel string) {
	if !ok || v == "" {
		e.showRoleList(back, next, current, doneLabel)
		return
	}
	switch {
	case v == rolePromptValueCustom:
		e.promptCustomRoleToAdd(back, next, current, doneLabel)
	case strings.HasPrefix(v, roleListGlobalValue):
		e.addGlobalRoleFromDropdown(strings.TrimPrefix(v, roleListGlobalValue), back, next, current, doneLabel)
	case isBuiltInKnownRoleKey(v):
		e.startPresetKnownRoleAdd(v, back, next, current, doneLabel)
	default:
		e.showRoleList(back, next, current, doneLabel)
	}
}

func (e *templateEditor) promptCustomRoleToAdd(back, next func(), current, doneLabel string) {
	e.m.current = func() { e.promptCustomRoleToAdd(back, next, current, doneLabel) }
	e.m.ctx.ShowInput("Role name:", "", func(value string, ok bool) {
		if !ok {
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		if err := e.checkNewRoleName(value); err != nil {
			e.flashErr("Invalid role name", err)
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		name := config.CanonicalOrchestratorRoleName(value)
		pending := config.OrchestratorRole{Model: config.ModelMain}
		e.pickAddRoleModel(name, pending, back, next, current, doneLabel)
	})
}

func (e *templateEditor) addGlobalRoleFromDropdown(gName string, back, next func(), current, doneLabel string) {
	var oRoles map[string]config.OrchestratorRole
	if e.m.ctx.Config != nil {
		oRoles = e.m.ctx.Config.Orchestrator.Roles
	}
	g, exists := oRoles[gName]
	name := config.CanonicalOrchestratorRoleName(gName)
	if !exists || name == "" || e.draftHasCanonicalRole(name) {
		e.showRoleList(back, next, current, doneLabel)
		return
	}
	prompt := g.Prompt
	if strings.TrimSpace(prompt) == "" {
		if pk := defaultPresetKeyForRole(name); pk != "" {
			prompt = renderPresetOrFallback(promptDirForConfig(e.m.ctx.Config), pk, name)
		}
	}
	model := g.Model
	if model == "" {
		model = config.ModelMain
	}
	pending := config.OrchestratorRole{
		Model: model, Provider: g.Provider, ThinkingLevel: g.ThinkingLevel,
		Prompt: prompt, AllowedTools: append([]string(nil), g.AllowedTools...),
		ContextWindow: g.ContextWindow, MaxTokens: g.MaxTokens,
	}
	e.pickAddRoleModel(name, pending, back, next, current, doneLabel)
}

func (e *templateEditor) startPresetKnownRoleAdd(key string, back, next func(), current, doneLabel string) {
	name := key
	if err := e.checkNewRoleName(name); err != nil {
		e.flashErr("Invalid role name", err)
		e.showRoleList(back, next, current, doneLabel)
		return
	}
	prompt := renderPresetOrFallback(promptDirForConfig(e.m.ctx.Config), key, name)
	pending := config.OrchestratorRole{Model: config.ModelMain, Prompt: prompt}
	e.pickAddRoleModel(name, pending, back, next, current, doneLabel)
}

// --- callback-only add sub-steps: model -> thinking -> prompt -------------------
// Cancel at ANY sub-step returns to the roles list with ZERO partial role added.

func (e *templateEditor) pickAddRoleModel(name string, pending config.OrchestratorRole, back, next func(), current, doneLabel string) {
	e.m.current = func() { e.pickAddRoleModel(name, pending, back, next, current, doneLabel) }
	e.m.pickRoleModelCallback("Role model ("+name+"):", pending.Model, func(modelID, providerID string, ok bool) {
		if !ok {
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		resolved, valid := e.m.resolveCatalogRoleModel(modelID, providerID)
		if !valid {
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		pending.Model = resolved.Model
		pending.Provider = resolved.Provider
		e.pickAddRoleThinking(name, pending, back, next, current, doneLabel)
	})
}

func (e *templateEditor) pickAddRoleThinking(name string, pending config.OrchestratorRole, back, next func(), current, doneLabel string) {
	e.m.current = func() { e.pickAddRoleThinking(name, pending, back, next, current, doneLabel) }
	items, _ := templateThinkingItems()
	e.m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(pending.ThinkingLevel), func(v string, ok bool) {
		if !ok || v == "" {
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		pending.ThinkingLevel = normalizeThinkingSelection(v)
		e.pickAddRolePrompt(name, pending, back, next, current, doneLabel)
	})
}

func (e *templateEditor) pickAddRolePrompt(name string, pending config.OrchestratorRole, back, next func(), current, doneLabel string) {
	e.m.current = func() { e.pickAddRolePrompt(name, pending, back, next, current, doneLabel) }
	pickRolePromptPreset(e.m.ctx, promptDirForConfig(e.m.ctx.Config), name, pending.Prompt, func(presetKey, value string, ok bool) {
		if !ok {
			e.showRoleList(back, next, current, doneLabel)
			return
		}
		pending.Prompt = strings.TrimSpace(value)
		if presetKey != "" && len(pending.AllowedTools) == 0 {
			pending.AllowedTools = rolePresetSuggestedTools(presetKey)
		}
		if e.draft.Roles == nil {
			e.draft.Roles = make(map[string]config.OrchestratorRole)
		}
		e.draft.Roles[name] = pending
		e.showRoleList(back, next, "role:"+name, doneLabel)
	})
}

func rolesHubSummary(roles map[string]config.OrchestratorRole) string {
	names := sortedTemplateRoleNames(roles)
	if len(names) == 0 {
		return "0 roles — add from known roles on the Roles list"
	}
	return fmt.Sprintf("%d role(s): %s", len(names), strings.Join(names, ", "))
}
