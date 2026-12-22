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

// config_orchestrator_templates.go — /config → Orchestrator → Templates CRUD.
// Creation and editing delegate to the shared templateEditor (the same draft
// type, validation, editor wizard, and persistence helpers used by
// /orchestrate's "+ New template"). Direct actions (set/clear default, delete)
// also go through the shared candidate writer so every write validates a
// deep-copied candidate and saves once.

const (
	orchTplActionNew     = "__new__"
	orchTplActionDefault = "__default__"
	orchTplActionEdit    = "__edit__"
	orchTplActionDelete  = "__delete__"
	orchTplClearDefault  = ":clear"
)

func (m *configMenu) openOrchestratorTemplates() {
	m.current = m.openOrchestratorTemplates
	oCfg := m.ctx.Config.Orchestrator
	items := make([]tui.SelectorItem, 0, len(oCfg.Templates)+2)
	for _, id := range sortedOrchestratorTemplateIDs(oCfg.Templates) {
		tmpl := oCfg.Templates[id]
		label := id
		if id == oCfg.DefaultTemplate {
			label += " (default)"
		}
		items = append(items, tui.SelectorItem{
			Value:         id,
			Label:         label,
			Description:   fmt.Sprintf("%s · %d role(s)", tmpl.Topology, len(tmpl.Roles)),
			SearchLabel:   id + " " + tmpl.Topology,
			PreserveOrder: true,
		})
	}
	defDesc := oCfg.DefaultTemplate
	if defDesc == "" {
		defDesc = "(none)"
	}
	items = append(items,
		tui.SelectorItem{Value: orchTplActionNew, Label: "+ New template", Description: "create an orchestration template", PreserveOrder: true, NonDeletable: true},
		tui.SelectorItem{Value: orchTplActionDefault, Label: "Default template", Description: defDesc, PreserveOrder: true, NonDeletable: true},
	)
	m.ctx.SelectOption("Orchestrator templates:", items, "", func(v string, ok bool) {
		m.onOrchestratorTemplatesSelected(v, ok)
	})
}

func (m *configMenu) onOrchestratorTemplatesSelected(v string, ok bool) {
	if !ok || v == "" {
		m.back()
		return
	}
	switch {
	case v == orchTplActionNew || v == "__add__":
		launchTemplateEditor(m, nil, nil)
	case v == orchTplActionDefault:
		m.open(m.openOrchestratorDefaultTemplate)
	default:
		if id, isDelete := strings.CutPrefix(v, "__delete__"); isDelete {
			m.confirmDeleteTemplateFromList(id)
			return
		}
		if _, exists := m.ctx.Config.Orchestrator.Templates[v]; !exists {
			m.flash(fmt.Sprintf("Template %q not found.", v))
			m.openOrchestratorTemplates()
			return
		}
		m.open(func() { m.openOrchestratorTemplateDetail(v) })
	}
}

func (m *configMenu) openOrchestratorDefaultTemplate() {
	m.current = m.openOrchestratorDefaultTemplate
	oCfg := m.ctx.Config.Orchestrator
	ids := sortedOrchestratorTemplateIDs(oCfg.Templates)
	items := make([]tui.SelectorItem, 0, len(ids)+1)
	for _, id := range ids {
		items = append(items, tui.SelectorItem{
			Value:         id,
			Label:         id,
			Description:   fmt.Sprintf("use %s as default for noninteractive new runs", id),
			PreserveOrder: true,
			NonDeletable:  true,
		})
	}
	items = append(items, tui.SelectorItem{
		Value:         orchTplClearDefault,
		Label:         "(none)",
		Description:   "clear default_template",
		PreserveOrder: true,
		NonDeletable:  true,
	})
	current := oCfg.DefaultTemplate
	if _, ok := oCfg.Templates[current]; current == "" || !ok {
		current = orchTplClearDefault
	}
	m.ctx.SelectOption("Default template:", items, current, m.onOrchestratorDefaultTemplateSelected)
}

func (m *configMenu) onOrchestratorDefaultTemplateSelected(v string, ok bool) {
	if !ok || v == "" {
		m.back()
		return
	}
	target := v
	if v == orchTplClearDefault {
		target = ""
	}
	overridden, err := setDefaultOrchestratorTemplateByID(m.ctx, target)
	if err != nil {
		m.flash("Cannot update default template: " + err.Error())
		m.openOrchestratorDefaultTemplate()
		return
	}
	if overridden {
		m.flash("Default template written to home config, but a higher-precedence project/local default_template still overrides it.")
		m.openOrchestratorDefaultTemplate()
		return
	}
	if target == "" {
		m.flash("Default template cleared.")
	} else {
		m.flash(fmt.Sprintf("Default template set to %q.", target))
	}
	m.back()
}

func (m *configMenu) openOrchestratorTemplateDetail(id string) {
	m.current = func() { m.openOrchestratorTemplateDetail(id) }
	tmpl, ok := m.ctx.Config.Orchestrator.Templates[id]
	if !ok {
		m.flash(fmt.Sprintf("Template %q not found.", id))
		m.openOrchestratorTemplates()
		return
	}
	oCfg := m.ctx.Config.Orchestrator
	defLabel, defDesc := "Set as default template", "make "+id+" the default template"
	if oCfg.DefaultTemplate == id {
		defLabel, defDesc = "Clear default template", "currently default; clear default_template"
	}
	items := []tui.SelectorItem{
		{Value: orchTplActionEdit, Label: "Edit template", Description: "edit topology, roles, models, thinking, prompts, tools", PreserveOrder: true, NonDeletable: true},
		{Value: orchTplActionDefault, Label: defLabel, Description: defDesc, PreserveOrder: true, NonDeletable: true},
		{Value: orchTplActionDelete, Label: "Delete template", Description: id, PreserveOrder: true, NonDeletable: true},
		{Value: ":topology", Label: "Topology", Description: tmpl.Topology, PreserveOrder: true, NonDeletable: true},
	}
	for _, name := range sortedTemplateRoleNames(tmpl.Roles) {
		role := tmpl.Roles[name]
		items = append(items, tui.SelectorItem{
			Value:              ":role:" + name,
			Label:              "Role: " + name,
			Description:        formatRoleSummary(role),
			CompactDescription: formatBindingLabel(role),
			SearchLabel:        name + " " + formatBindingLabel(role) + " " + role.ThinkingLevel,
			PreserveOrder:      true,
			NonDeletable:       true,
		})
	}
	m.ctx.SelectOption("Template "+id+":", items, "", func(v string, selected bool) {
		m.onOrchestratorTemplateDetailAction(id, tmpl, v, selected)
	})
}

func (m *configMenu) onOrchestratorTemplateDetailAction(id string, tmpl config.OrchestratorTemplate, v string, ok bool) {
	if !ok || v == "" {
		m.back()
		return
	}
	switch {
	case v == orchTplActionEdit:
		launchTemplateEditor(m, templateDraftFromExisting(id, tmpl), nil)
	case v == orchTplActionDefault:
		m.toggleTemplateDefaultFromDetail(id)
	case v == orchTplActionDelete:
		m.open(func() { m.confirmDeleteOrchestratorTemplate(id) })
	case v == ":topology":
		m.editOrchestratorTemplateTopologyFromDetail(id, tmpl)
	case strings.HasPrefix(v, ":role:"):
		name := strings.TrimPrefix(v, ":role:")
		if role, exists := tmpl.Roles[name]; exists {
			m.flash(formatFullRoleDetails(name, role))
		}
		m.openOrchestratorTemplateDetail(id)
	default:
		m.openOrchestratorTemplateDetail(id)
	}
}

// editOrchestratorTemplateTopologyFromDetail edits topology directly from the
// detail page through the same draft validation and single-write helper.
func (m *configMenu) editOrchestratorTemplateTopologyFromDetail(id string, tmpl config.OrchestratorTemplate) {
	m.ctx.SelectOption("Template topology ("+id+"):", templateTopologyItems(), tmpl.Topology, func(v string, ok bool) {
		if !ok || v == "" || v == tmpl.Topology {
			m.openOrchestratorTemplateDetail(id)
			return
		}
		d := templateDraftFromExisting(id, tmpl)
		d.Topology = v
		overridden, err := saveOrchestratorTemplateDraft(m.ctx, d)
		if err != nil {
			m.flash("Cannot update template topology: " + err.Error())
		} else if overridden {
			m.flash("Template topology written to home config, but a higher-precedence project/local layer overrides the effective template.")
		} else {
			m.flash(fmt.Sprintf("Template %q topology updated to %s.", id, v))
		}
		m.openOrchestratorTemplateDetail(id)
	})
}

func (m *configMenu) toggleTemplateDefaultFromDetail(id string) {
	target := id
	if m.ctx.Config.Orchestrator.DefaultTemplate == id {
		target = ""
	}
	overridden, err := setDefaultOrchestratorTemplateByID(m.ctx, target)
	if err != nil {
		m.flash("Cannot update default template: " + err.Error())
		m.openOrchestratorTemplateDetail(id)
		return
	}
	if overridden {
		m.flash("Default template written to home config, but a higher-precedence project/local default_template still overrides it.")
	} else if target == "" {
		m.flash("Default template cleared.")
	} else {
		m.flash(fmt.Sprintf("Default template set to %q.", target))
	}
	m.openOrchestratorTemplateDetail(id)
}

func (m *configMenu) confirmDeleteOrchestratorTemplate(id string) {
	m.current = func() { m.confirmDeleteOrchestratorTemplate(id) }
	m.ctx.SelectOption("Delete template "+id+"?", confirmItems(), "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.back()
			return
		}
		overridden, err := deleteOrchestratorTemplateByID(m.ctx, id)
		if err != nil {
			m.flash("Cannot delete template: " + err.Error())
			m.back()
			return
		}
		if overridden {
			m.flash(fmt.Sprintf("Template %q deleted from home config, but a higher-precedence project/local template still overrides it.", id))
		} else {
			m.flash(fmt.Sprintf("Template %q deleted.", id))
		}
		m.returnAfterTemplateDelete()
	})
}

// confirmDeleteTemplateFromList handles the "-"/Delete hotkey ("__delete__<id>")
// on the templates list page. Unlike confirmDeleteOrchestratorTemplate (reached
// via m.open from a detail page), this flow keeps m.history untouched and
// returns to openOrchestratorTemplates directly on both cancel and delete, so
// Esc afterwards still backs up to the templates list's parent page.
func (m *configMenu) confirmDeleteTemplateFromList(id string) {
	if id == "" || strings.HasPrefix(id, ":") || strings.HasPrefix(id, "__") {
		m.openOrchestratorTemplates()
		return
	}
	m.ctx.SelectOption("Delete template "+id+"?", confirmItems(), "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.openOrchestratorTemplates()
			return
		}
		overridden, err := deleteOrchestratorTemplateByID(m.ctx, id)
		if err != nil {
			m.flash("Cannot delete template: " + err.Error())
			m.openOrchestratorTemplates()
			return
		}
		if overridden {
			m.flash(fmt.Sprintf("Template %q deleted from home config, but a higher-precedence project/local template still overrides it.", id))
		} else {
			m.flash(fmt.Sprintf("Template %q deleted.", id))
		}
		m.openOrchestratorTemplates()
	})
}

// returnAfterTemplateDelete drops the deleted template's detail page (and
// confirm page) from history and lands on the templates list.
func (m *configMenu) returnAfterTemplateDelete() {
	if len(m.history) > 0 {
		m.history = m.history[:len(m.history)-1]
	}
	if len(m.history) == 0 {
		m.openOrchestratorTemplates()
		return
	}
	m.back()
}

func formatFullRoleDetails(name string, r config.OrchestratorRole) string {
	return fmt.Sprintf("Role %s: model=%s provider=%s thinking=%s tools=[%s] context_window=%d max_tokens=%d prompt=%q",
		name, r.Model, r.Provider, thinkingLabel(r.ThinkingLevel), strings.Join(r.AllowedTools, ", "), r.ContextWindow, r.MaxTokens, r.Prompt)
}
