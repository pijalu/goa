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
// chosen together via pickRoleModel; unknown models are never added to
// the model catalog and never saved into a partial role.

// --- add new role: name -> atomic model -> thinking -> prompt ----------------

func (e *templateEditor) promptAddRoleName() {
	e.m.current = e.promptAddRoleName
	e.m.ctx.ShowInput("Role name:", "", func(value string, ok bool) {
		if !ok {
			e.showHub()
			return
		}
		if err := e.checkNewRoleName(value); err != nil {
			e.flashErr("Invalid role name", err)
			e.showHub()
			return
		}
		e.pickNewRoleModel(strings.ToLower(value))
	})
}

func (e *templateEditor) checkNewRoleName(name string) error {
	if err := config.ValidateOrchestratorRoleName(name); err != nil {
		return err
	}
	canonical := config.CanonicalOrchestratorRoleName(name)
	for existing := range e.draft.Roles {
		if config.CanonicalOrchestratorRoleName(existing) == canonical {
			return fmt.Errorf("role %q already exists in this template (role names are case-insensitive)", existing)
		}
	}
	return nil
}

// pickNewRoleModel uses the callback-only model picker so confirming or
// cancelling never re-renders the hub selector before this callback runs.
func (e *templateEditor) pickNewRoleModel(name string) {
	e.m.current = func() { e.pickNewRoleModel(name) }
	e.m.pickRoleModelCallback("Role model ("+name+"):", config.ModelMain, func(modelID, providerID string, ok bool) {
		if !ok {
			e.showHub()
			return
		}
		role, valid := e.m.resolveCatalogRoleModel(modelID, providerID)
		if !valid {
			e.showHub()
			return
		}
		e.pickNewRoleThinking(name, role)
	})
}

func (e *templateEditor) pickNewRoleThinking(name string, pending config.OrchestratorRole) {
	e.m.current = func() { e.pickNewRoleThinking(name, pending) }
	items, cur := templateThinkingItems()
	e.m.ctx.SelectOption("Role thinking level ("+name+"):", items, cur, func(v string, ok bool) {
		if !ok || v == "" {
			e.showHub()
			return
		}
		pending.ThinkingLevel = normalizeThinkingSelection(v)
		e.promptNewRoleInstructions(name, pending)
	})
}

// promptNewRoleInstructions offers the prepopulated prompt presets for the role
// (a role = a prompt). Cancelling returns to the hub WITHOUT adding the role.
func (e *templateEditor) promptNewRoleInstructions(name string, pending config.OrchestratorRole) {
	e.m.current = func() { e.promptNewRoleInstructions(name, pending) }
	pickRolePromptPreset(e.m.ctx, promptDirForConfig(e.m.ctx.Config), name, pending.Prompt, func(presetKey, value string, ok bool) {
		if !ok {
			e.showHub()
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
		e.showHub()
	})
}

// --- edit existing draft role -------------------------------------------------

func (e *templateEditor) showRoleEditor(name string) {
	role, exists := e.draft.Roles[name]
	if !exists {
		e.m.flash(fmt.Sprintf("Role %q not found in template draft.", name))
		e.showHub()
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
		e.showHub()
		return
	}
	switch field {
	case "model":
		e.m.pickRoleModelCallback("Role model ("+name+"):", role.Model, func(modelID, providerID string, ok bool) {
			if ok {
				e.applyExistingRoleModel(name, modelID, providerID)
			}
			e.showRoleEditor(name)
		})
	case "thinking":
		e.pickExistingRoleThinking(name)
	case "prompt":
		e.pickDraftRolePrompt(name)
	case "tools":
		e.promptRoleText(name, "Allowed tools (comma-separated, empty = default):", strings.Join(role.AllowedTools, ", "), func(r *config.OrchestratorRole, v string) {
			r.AllowedTools = splitTrim(v, ",")
		})
	case "context_window":
		e.promptRoleIntDraft(name, "Context window (tokens, 0 = model default):", role.ContextWindow, func(r *config.OrchestratorRole, n int) { r.ContextWindow = n })
	case "max_tokens":
		e.promptRoleIntDraft(name, "Max tokens (0 = model default):", role.MaxTokens, func(r *config.OrchestratorRole, n int) { r.MaxTokens = n })
	case "remove":
		e.confirmRemoveDraftRole(name)
	}
}

// applyExistingRoleModel mutates only the draft role binding. Callers render
// the next screen exactly once after it returns.
func (e *templateEditor) applyExistingRoleModel(name, modelID, providerID string) {
	resolved, ok := e.m.resolveCatalogRoleModel(modelID, providerID)
	if !ok {
		// Draft role's previous model/provider binding is left untouched.
		return
	}
	role := e.draft.Roles[name]
	role.Model = resolved.Model
	role.Provider = resolved.Provider
	e.draft.Roles[name] = role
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
		e.showRoleEditor(name)
	})
}

func (e *templateEditor) pickDraftRolePrompt(name string) {
	e.m.current = func() { e.pickDraftRolePrompt(name) }
	role := e.draft.Roles[name]
	pickRolePromptPreset(e.m.ctx, promptDirForConfig(e.m.ctx.Config), name, role.Prompt, func(_ string, value string, ok bool) {
		if ok {
			if r, exists := e.draft.Roles[name]; exists {
				r.Prompt = strings.TrimSpace(value)
				e.draft.Roles[name] = r
			}
		}
		e.showRoleEditor(name)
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
		e.showRoleEditor(name)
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
		e.showRoleEditor(name)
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
			e.showHub()
			return
		}
		e.showRoleEditor(name)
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
