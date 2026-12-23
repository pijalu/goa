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

// orchestrator_template_role_editor.go — draft role validation and per-role
// edit/remove pages. Every operation mutates only e.draft.Roles. Provider and
// model are always chosen together via pickRoleModelCallback; unknown models are
// never added to the model catalog and never saved into a partial role.
// Navigation is closure-driven (back / reopen) so pages render exactly once and
// per-role Back returns to the roles list (or hub for direct callers).

func (e *templateEditor) checkNewRoleName(name string) error {
	if err := config.ValidateOrchestratorRoleName(name); err != nil {
		return err
	}
	canonical := config.CanonicalOrchestratorRoleName(name)
	if e.draftHasCanonicalRole(canonical) {
		for existing := range e.draft.Roles {
			if config.CanonicalOrchestratorRoleName(existing) == canonical {
				return fmt.Errorf("role %q already exists in this template (role names are case-insensitive)", existing)
			}
		}
	}
	return nil
}

// --- edit existing draft role -------------------------------------------------

func (e *templateEditor) showRoleEditorWithBack(name string, back func(), backLabel string) {
	if back == nil {
		back = e.showHub
	}
	role, exists := e.draft.Roles[name]
	if !exists {
		e.m.flash(fmt.Sprintf("Role %q not found in template draft.", name))
		back()
		return
	}
	if backLabel == "" {
		backLabel = "Back to template draft"
	}
	reopen := func() { e.showRoleEditorWithBack(name, back, backLabel) }
	e.m.current = reopen
	items := []tui.SelectorItem{
		{Value: "model", Label: "Model & provider", Description: formatBindingLabel(role), PreserveOrder: true, NonDeletable: true},
		{Value: "thinking", Label: "Thinking level", Description: thinkingLabel(role.ThinkingLevel), PreserveOrder: true, NonDeletable: true},
		{Value: "prompt", Label: "Instructions / prompt", Description: promptSummary(role.Prompt), PreserveOrder: true, NonDeletable: true},
		{Value: "tools", Label: "Allowed tools", Description: toolsSummary(role.AllowedTools), PreserveOrder: true, NonDeletable: true},
		{Value: "context_window", Label: "Context window", Description: optionalIntLabel(role.ContextWindow), PreserveOrder: true, NonDeletable: true},
		{Value: "max_tokens", Label: "Max tokens", Description: optionalIntLabel(role.MaxTokens), PreserveOrder: true, NonDeletable: true},
		{Value: "remove", Label: "Remove role", Description: name, PreserveOrder: true, NonDeletable: true},
		{Value: "back", Label: backLabel, Description: "return without removing role from draft", PreserveOrder: true, NonDeletable: true},
	}
	e.m.ctx.SelectOption("Role "+name+":", items, "", func(field string, ok bool) {
		e.onRoleEditorField(name, role, field, ok, back, reopen)
	})
}

func (e *templateEditor) onRoleEditorField(name string, role config.OrchestratorRole, field string, ok bool, back, reopen func()) {
	if !ok || field == "" || field == "back" {
		back()
		return
	}
	switch field {
	case "model":
		e.m.pickRoleModelCallback("Role model ("+name+"):", role.Model, func(modelID, providerID string, ok bool) {
			if ok {
				e.applyExistingRoleModel(name, modelID, providerID)
			}
			reopen()
		})
	case "thinking":
		e.pickExistingRoleThinking(name, reopen)
	case "prompt":
		e.pickDraftRolePrompt(name, reopen)
	case "tools":
		e.promptRoleText(name, "Allowed tools (comma-separated, empty = default):", strings.Join(role.AllowedTools, ", "), func(r *config.OrchestratorRole, v string) {
			r.AllowedTools = splitTrim(v, ",")
		}, reopen)
	case "context_window":
		e.promptRoleIntDraft(name, "Context window (tokens, 0 = model default):", role.ContextWindow, func(r *config.OrchestratorRole, n int) { r.ContextWindow = n }, reopen)
	case "max_tokens":
		e.promptRoleIntDraft(name, "Max tokens (0 = model default):", role.MaxTokens, func(r *config.OrchestratorRole, n int) { r.MaxTokens = n }, reopen)
	case "remove":
		e.confirmRemoveDraftRole(name, back, reopen)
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

func (e *templateEditor) pickExistingRoleThinking(name string, reopen func()) {
	e.m.current = func() { e.pickExistingRoleThinking(name, reopen) }
	role := e.draft.Roles[name]
	items, _ := templateThinkingItems()
	e.m.ctx.SelectOption("Role thinking level ("+name+"):", items, thinkingPickerCurrent(role.ThinkingLevel), func(v string, ok bool) {
		if ok && v != "" {
			role.ThinkingLevel = normalizeThinkingSelection(v)
			e.draft.Roles[name] = role
		}
		reopen()
	})
}

func (e *templateEditor) pickDraftRolePrompt(name string, reopen func()) {
	e.m.current = func() { e.pickDraftRolePrompt(name, reopen) }
	role := e.draft.Roles[name]
	pickRolePromptPreset(e.m.ctx, promptDirForConfig(e.m.ctx.Config), name, role.Prompt, func(_ string, value string, ok bool) {
		if ok {
			if r, exists := e.draft.Roles[name]; exists {
				r.Prompt = strings.TrimSpace(value)
				e.draft.Roles[name] = r
			}
		}
		reopen()
	})
}

func (e *templateEditor) promptRoleText(name, title, current string, set func(*config.OrchestratorRole, string), reopen func()) {
	e.m.current = func() { e.promptRoleText(name, title, current, set, reopen) }
	e.m.ctx.ShowInput(title, current, func(value string, ok bool) {
		if ok {
			if r, exists := e.draft.Roles[name]; exists {
				set(&r, value)
				e.draft.Roles[name] = r
			}
		}
		reopen()
	})
}

func (e *templateEditor) promptRoleIntDraft(name, title string, current int, set func(*config.OrchestratorRole, int), reopen func()) {
	e.m.current = func() { e.promptRoleIntDraft(name, title, current, set, reopen) }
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
		reopen()
	})
}

func (e *templateEditor) confirmRemoveDraftRole(name string, back, reopen func()) {
	e.m.current = func() { e.confirmRemoveDraftRole(name, back, reopen) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Yes, remove role", Description: name, NonDeletable: true},
		{Value: "no", Label: "No, cancel", Description: "keep role in draft", NonDeletable: true},
	}
	e.m.ctx.SelectOption("Remove role "+name+" from draft?", items, "no", func(v string, ok bool) {
		if ok && v == "yes" {
			e.removeDraftRole(name)
			back()
			return
		}
		reopen()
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
