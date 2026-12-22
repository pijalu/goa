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
	ids := sortedOrchestratorTemplateIDs(oCfg.Templates)
	items := make([]tui.SelectorItem, 0, len(ids)+2)
	for _, id := range ids {
		tmpl := oCfg.Templates[id]
		label := id
		if id == oCfg.DefaultTemplate {
			label += " (default)"
		}
		details := formatTemplateDetails(tmpl)
		items = append(items, tui.SelectorItem{
			Value:              id,
			Label:              label,
			Description:        truncStr(strings.ReplaceAll(details, "\n", "; "), 160),
			CompactDescription: tmpl.Topology,
			SearchLabel:        id + " " + details,
			PreserveOrder:      true,
		})
	}
	items = append(items,
		tui.SelectorItem{
			Value:         orchestratePickerLegacyValue,
			Label:         "Legacy roles / active model",
			Description:   "use orchestrator.roles (or active model role synthesis)",
			PreserveOrder: true,
		},
		tui.SelectorItem{
			Value:         orchestratePickerNewValue,
			Label:         "+ New template",
			Description:   "create a template and return here to select it",
			PreserveOrder: true,
		},
	)
	current := ""
	if oCfg.DefaultTemplate != "" {
		if _, ok := oCfg.Templates[oCfg.DefaultTemplate]; ok {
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
		if _, ok := ctx.Config.Orchestrator.Templates[preselect]; ok {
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
	switch selected {
	case orchestratePickerLegacyValue:
		onChoose(ctx, in, "", true)
	case orchestratePickerNewValue:
		// Open the shared creation wizard on its own menu stack so cancelling
		// never touches /config history and finishing returns to this picker.
		m := newConfigMenu(ctx)
		launchTemplateEditor(m, nil, func(saved bool, id string) {
			nextPreselect := preselect
			if saved {
				nextPreselect = id
			}
			c.pickNewRunTemplatePreselect(ctx, in, nextPreselect, onChoose)
		})
	default:
		if _, exists := ctx.Config.Orchestrator.Templates[selected]; !exists {
			flashStr(ctx, unknownOrchestrateTemplateError(selected, ctx.Config.Orchestrator.Templates).Error())
			c.pickNewRunTemplatePreselect(ctx, in, preselect, onChoose)
			return
		}
		onChoose(ctx, in, selected, false)
	}
}
