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

// orchestrator_template_role_editor.go — draft role add/edit/remove pages.
// Every operation mutates only e.draft.Roles. Provider and model are always
// chosen together via selectModelPageFull; unknown models are never added to
// the model catalog and never saved into a partial role.

// --- add new role: name -> atomic model -> thinking ----------------------------

func (e *templateEditor) promptAddRoleName() {
	e.m.current = e.promptAddRoleName
	e.m.ctx.ShowInput("Role name:", "", func(value string, ok bool) {
		if !ok {
			e.popChild()
			return
		}
		if err := e.checkNewRoleName(value); err != nil {
			e.flashErr("Invalid role name", err)
			e.popChild()
			return
		}
		e.pickNewRoleModel(value)
	})
}

func (e *templateEditor) checkNewRoleName(name string) error {
	if err := config.ValidateOrchestratorRoleName(name); err != nil {
		return err
	}
	if _, exists := e.draft.Roles[name]; exists {
		return fmt.Errorf("role %q already exists in this template", name)
	}
	return nil
}

// pickNewRoleModel is called from the role-name input callback, where m.history
// has the hub closure at index e.baseLen. Calling selectModelPageFull directly
// here makes both cancel (m.back) and confirm (m.returnTo) return to that depth.
func (e *templateEditor) pickNewRoleModel(name string) {
	m := e.m
	m.selectModelPageFull("Role model ("+name+"):", "", func(modelID, providerID string) {
		role, ok := e.resolveConfiguredModel(modelID, providerID)
		if !ok {
			e.showHub()
			return
		}
		m.open(func() { e.pickNewRoleThinking(name, role) })
	})
}

func (e *templateEditor) pickNewRoleThinking(name string, pending config.OrchestratorRole) {
	e.m.current = func() { e.pickNewRoleThinking(name, pending) }
	items, cur := templateThinkingItems()
	e.m.ctx.SelectOption("Role thinking level ("+name+"):", items, cur, func(v string, ok bool) {
		if !ok || v == "" {
			e.popChild()
			return
		}
		pending.ThinkingLevel = normalizeThinkingSelection(v)
		if e.draft.Roles == nil {
			e.draft.Roles = make(map[string]config.OrchestratorRole)
		}
		e.draft.Roles[name] = pending
		e.popChild()
	})
}

// resolveConfiguredModel validates that a selected model actually exists in
// cfg.Models. It never calls upsertModelConfig and never mutates any role.
func (e *templateEditor) resolveConfiguredModel(modelID, providerID string) (config.OrchestratorRole, bool) {
	mod := e.m.ctx.Config.GetModelByID(modelID)
	if modelID == "" || mod == nil {
		e.m.flash(fmt.Sprintf("Model %q is not configured. Add it under /config → Models first; role was not changed.", modelID))
		return config.OrchestratorRole{}, false
	}
	pid := mod.ProviderID
	if pid == "" {
		pid = providerID
	}
	return config.OrchestratorRole{Model: mod.ID, Provider: pid}, true
}

// --- edit existing draft role -------------------------------------------------

func (e *templateEditor) showRoleEditor(name string) {
	role, exists := e.draft.Roles[name]
	if !exists {
		e.m.flash(fmt.Sprintf("Role %q not found in template draft.", name))
		e.backToHub()
		return
	}
	page := func() { e.showRoleEditor(name) }
	e.m.current = page
	items := []tui.SelectorItem{
		{Value: "model", Label: "Model & provider", Description: formatBindingLabel(role), PreserveOrder: true},
		{Value: "thinking", Label: "Thinking level", Description: thinkingLabel(role.ThinkingLevel), PreserveOrder: true},
		{Value: "prompt", Label: "Instructions / prompt", Description: promptSummary(role.Prompt), PreserveOrder: true},
		{Value: "tools", Label: "Allowed tools", Description: toolsSummary(role.AllowedTools), PreserveOrder: true},
		{Value: "context_window", Label: "Context window", Description: optionalIntLabel(role.ContextWindow), PreserveOrder: true},
		{Value: "max_tokens", Label: "Max tokens", Description: optionalIntLabel(role.MaxTokens), PreserveOrder: true},
		{Value: "remove", Label: "Remove role", Description: name, PreserveOrder: true},
		{Value: "back", Label: "Back to template draft", Description: "return without removing role from draft", PreserveOrder: true},
	}
	e.m.ctx.SelectOption("Role "+name+":", items, "", func(field string, ok bool) {
		e.onRoleEditorField(name, role, field, ok)
	})
}

func (e *templateEditor) onRoleEditorField(name string, role config.OrchestratorRole, field string, ok bool) {
	if !ok || field == "" || field == "back" {
		e.popChild()
		return
	}
	switch field {
	case "model":
		m := e.m
		m.open(func() {
			m.selectModelPageFull("Role model ("+name+"):", role.Model, func(modelID, providerID string) {
				e.applyExistingRoleModel(name, modelID, providerID)
			})
		})
	case "thinking":
		e.m.open(func() { e.pickExistingRoleThinking(name) })
	case "prompt":
		e.m.open(func() {
			e.promptRoleText(name, "Role instructions / prompt:", role.Prompt, func(r *config.OrchestratorRole, v string) { r.Prompt = v })
		})
	case "tools":
		e.m.open(func() {
			e.promptRoleText(name, "Allowed tools (comma-separated, empty = default):", strings.Join(role.AllowedTools, ", "), func(r *config.OrchestratorRole, v string) {
				r.AllowedTools = splitTrim(v, ",")
			})
		})
	case "context_window":
		e.m.open(func() {
			e.promptRoleIntDraft(name, "Context window (tokens, 0 = model default):", role.ContextWindow, func(r *config.OrchestratorRole, n int) { r.ContextWindow = n })
		})
	case "max_tokens":
		e.m.open(func() {
			e.promptRoleIntDraft(name, "Max tokens (0 = model default):", role.MaxTokens, func(r *config.OrchestratorRole, n int) { r.MaxTokens = n })
		})
	case "remove":
		e.m.open(func() { e.confirmRemoveDraftRole(name) })
	}
}

func (e *templateEditor) applyExistingRoleModel(name, modelID, providerID string) {
	resolved, ok := e.resolveConfiguredModel(modelID, providerID)
	if !ok {
		// Draft role's previous model/provider binding is left untouched.
		e.showRoleEditor(name)
		return
	}
	role := e.draft.Roles[name]
	role.Model = resolved.Model
	role.Provider = resolved.Provider
	e.draft.Roles[name] = role
	e.showRoleEditor(name)
}

func (e *templateEditor) pickExistingRoleThinking(name string) {
	e.m.current = func() { e.pickExistingRoleThinking(name) }
	role := e.draft.Roles[name]
	items, _ := templateThinkingItems()
	e.m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(role.ThinkingLevel), func(v string, ok bool) {
		if ok && v != "" {
			role.ThinkingLevel = normalizeThinkingSelection(v)
			e.draft.Roles[name] = role
		}
		e.popChild()
	})
}

func (e *templateEditor) promptRoleText(name, title, current string, set func(*config.OrchestratorRole, string)) {
	e.m.current = func() { e.promptRoleText(name, title, current, set) }
	e.m.ctx.ShowInput(title, current, func(value string, ok bool) {
		if ok {
			if r, exists := e.draft.Roles[name]; exists {
				set(&r, value)
				e.draft.Roles[name] = r
			}
		}
		e.popChild()
	})
}

func (e *templateEditor) promptRoleIntDraft(name, title string, current int, set func(*config.OrchestratorRole, int)) {
	e.m.current = func() { e.promptRoleIntDraft(name, title, current, set) }
	e.m.ctx.ShowInput(title, strconv.Itoa(current), func(value string, ok bool) {
		if ok {
			n, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil || n < 0 {
				e.m.flash("Invalid non-negative integer: " + value)
			} else if r, exists := e.draft.Roles[name]; exists {
				set(&r, n)
				e.draft.Roles[name] = r
			}
		}
		e.popChild()
	})
}

func (e *templateEditor) confirmRemoveDraftRole(name string) {
	e.m.current = func() { e.confirmRemoveDraftRole(name) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Yes, remove role", Description: name},
		{Value: "no", Label: "No, cancel", Description: "keep role in draft"},
	}
	e.m.ctx.SelectOption("Remove role "+name+" from draft?", items, "no", func(v string, ok bool) {
		if ok && v == "yes" {
			delete(e.draft.Roles, name)
			e.backToHub()
			return
		}
		e.popChild()
	})
}

func thinkingLabel(level string) string {
	if level == "" {
		return "(model default / inherit)"
	}
	return level
}

func promptSummary(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "(none)"
	}
	return truncStr(strings.ReplaceAll(p, "\n", " "), 80)
}

func toolsSummary(tools []string) string {
	if len(tools) == 0 {
		return "(default tools)"
	}
	return strings.Join(tools, ", ")
}

func optionalIntLabel(n int) string {
	if n <= 0 {
		return "0 (default)"
	}
	return strconv.Itoa(n)
}
