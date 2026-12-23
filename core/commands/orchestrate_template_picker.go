// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"fmt"
	"sort"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

// Picker sentinel values contain ':' so they can never collide with a valid
// template ID (template IDs forbid ':').
const (
	orchestratePickerLegacyValue = ":legacy"
	orchestratePickerNewValue    = ":new"
)

// formatTemplateDetails renders topology and sorted role bindings for display.
func formatTemplateDetails(tmpl config.OrchestratorTemplate) string {
	names := make([]string, 0, len(tmpl.Roles))
	for name := range tmpl.Roles {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(tmpl.Topology)
	for _, name := range names {
		r := tmpl.Roles[name]
		binding := r.Model
		if r.Provider != "" {
			binding = r.Provider + "/" + r.Model
		}
		fmt.Fprintf(&b, "\n%s  %s  %s", name, binding, r.ThinkingLevel)
	}
	return b.String()
}

// templatePickerItems builds sorted template picker entries plus the legacy
// option and "+ New template" (always present, even with an empty catalog), and
// the initial highlight (the configured default when present).
func templatePickerItems(oCfg config.OrchestratorConfig) ([]tui.SelectorItem, string) {
	effective := config.EffectiveOrchestratorTemplates(oCfg)
	ids := sortedOrchestratorTemplateIDs(effective)
	items := make([]tui.SelectorItem, 0, len(ids)+2)
	for _, id := range ids {
		tmpl := effective[id]
		label := id
		if id == oCfg.DefaultTemplate {
			label += " (default)"
		}
		_, userOwned := oCfg.Templates[id]
		builtIn := id == config.BuiltinDefaultTemplateID && !userOwned
		if builtIn {
			label += " (built-in)"
		}
		details := formatTemplateDetails(tmpl)
		items = append(items, tui.SelectorItem{
			Value:              id,
			Label:              label,
			Description:        truncStr(strings.ReplaceAll(details, "\n", "; "), 160),
			CompactDescription: tmpl.Topology,
			SearchLabel:        id + " " + details,
			PreserveOrder:      true,
			NonDeletable:       builtIn,
		})
	}
	items = append(items,
		tui.SelectorItem{
			Value:         orchestratePickerLegacyValue,
			Label:         "Legacy roles / active model",
			Description:   "use orchestrator.roles (or active model role synthesis)",
			PreserveOrder: true,
			NonDeletable:  true,
		},
		tui.SelectorItem{
			Value:         orchestratePickerNewValue,
			Label:         "+ New template",
			Description:   "create a template and return here to select it",
			PreserveOrder: true,
			NonDeletable:  true,
		},
	)
	current := config.BuiltinDefaultTemplateID
	if oCfg.DefaultTemplate != "" {
		if _, ok := effective[oCfg.DefaultTemplate]; ok {
			current = oCfg.DefaultTemplate
		}
	}
	return items, current
}

// pickNewRunTemplate shows the template picker and invokes onChoose with the
// chosen template ID (or legacy=true for the legacy option). Cancelling calls
// neither onChoose nor any run constructor.
func (c *OrchestrateCommand) pickNewRunTemplate(ctx core.Context, in OrchestrateInput, onChoose func(core.Context, OrchestrateInput, string, bool)) {
	c.pickNewRunTemplatePreselect(ctx, in, "", onChoose)
}

func (c *OrchestrateCommand) pickNewRunTemplatePreselect(ctx core.Context, in OrchestrateInput, preselect string, onChoose func(core.Context, OrchestrateInput, string, bool)) {
	if ctx.Config == nil {
		return
	}
	items, current := templatePickerItems(ctx.Config.Orchestrator)
	if preselect != "" {
		if _, ok := config.EffectiveOrchestratorTemplates(ctx.Config.Orchestrator)[preselect]; ok {
			current = preselect
		}
	}
	ctx.SelectOption("Orchestration template:", items, current, func(selected string, ok bool) {
		c.onNewRunTemplatePicked(ctx, in, selected, ok, preselect, onChoose)
	})
}

func (c *OrchestrateCommand) onNewRunTemplatePicked(ctx core.Context, in OrchestrateInput, selected string, ok bool, preselect string, onChoose func(core.Context, OrchestrateInput, string, bool)) {
	if !ok || selected == "" {
		return
	}
	switch {
	case selected == orchestratePickerLegacyValue:
		onChoose(ctx, in, "", true)
	case selected == orchestratePickerNewValue || selected == "__add__":
		c.openNewTemplateFromPicker(ctx, in, preselect, onChoose)
	case strings.HasPrefix(selected, "__delete__"):
		c.confirmDeletePickerTemplate(ctx, in, strings.TrimPrefix(selected, "__delete__"), preselect, onChoose)
	default:
		effective := config.EffectiveOrchestratorTemplates(ctx.Config.Orchestrator)
		if _, exists := effective[selected]; !exists {
			flashStr(ctx, unknownOrchestrateTemplateError(selected, effective).Error())
			c.pickNewRunTemplatePreselect(ctx, in, preselect, onChoose)
			return
		}
		onChoose(ctx, in, selected, false)
	}
}

// openNewTemplateFromPicker opens the shared creation wizard on its own menu
// stack so cancelling never touches /config history and finishing returns to
// this picker (preselecting the saved template on success).
func (c *OrchestrateCommand) openNewTemplateFromPicker(ctx core.Context, in OrchestrateInput, preselect string, onChoose func(core.Context, OrchestrateInput, string, bool)) {
	m := newConfigMenu(ctx)
	launchTemplateEditor(m, nil, func(saved bool, id string) {
		nextPreselect := preselect
		if saved {
			nextPreselect = id
		}
		c.pickNewRunTemplatePreselect(ctx, in, nextPreselect, onChoose)
	})
}

// confirmDeletePickerTemplate asks before deleting a user template from the
// picker ("-" / Delete hotkey sentinel "__delete__<id>"). Declining reopens the
// picker with the same row highlighted; confirming deletes via the validated
// store helper and reopens the picker with a sensible highlight.
func (c *OrchestrateCommand) confirmDeletePickerTemplate(ctx core.Context, in OrchestrateInput, id, preselect string, onChoose func(core.Context, OrchestrateInput, string, bool)) {
	if id == "" || strings.HasPrefix(id, ":") || strings.HasPrefix(id, "__") {
		c.pickNewRunTemplatePreselect(ctx, in, preselect, onChoose)
		return
	}
	if _, userOwned := ctx.Config.Orchestrator.Templates[id]; id == config.BuiltinDefaultTemplateID && !userOwned {
		c.pickNewRunTemplatePreselect(ctx, in, preselect, onChoose)
		return
	}
	ctx.SelectOption("Delete template "+id+"?", confirmItems(), "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			c.pickNewRunTemplatePreselect(ctx, in, id, onChoose)
			return
		}
		overridden, err := deleteOrchestratorTemplateByID(ctx, id)
		if err != nil {
			flashStr(ctx, "Cannot delete template: "+err.Error())
			c.pickNewRunTemplatePreselect(ctx, in, preselect, onChoose)
			return
		}
		if overridden {
			flashStr(ctx, fmt.Sprintf("Template %q deleted from home config, but a higher-precedence project/local template still overrides it.", id))
		} else {
			flashStr(ctx, fmt.Sprintf("Template %q deleted.", id))
		}
		// Preselecting the removed id falls back to default_template (or first
		// row) inside pickNewRunTemplatePreselect; if a project/local override
		// kept it visible, its row stays highlighted.
		c.pickNewRunTemplatePreselect(ctx, in, id, onChoose)
	})
}
