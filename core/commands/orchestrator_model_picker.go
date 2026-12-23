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

// orchestrator_model_picker.go — shared atomic provider+model picker and
// catalog validation for orchestration roles. Both template drafts and global
// orchestrator.roles use these so a model is never chosen without its provider
// and unknown catalog models never slip into a role binding.

// pickRoleModelCallback offers "main" (active session model, same as default)
// plus configured catalog models and "— other model —". It never mutates
// m.history and calls onResult exactly once.
func (m *configMenu) pickRoleModelCallback(title, current string, onResult func(modelID, providerID string, ok bool)) {
	items := []tui.SelectorItem{{
		Value: config.ModelMain, Label: "main (same as default — active session model)",
		Description: "use the active session model at run start", PreserveOrder: true, NonDeletable: true,
	}}
	for _, it := range configuredModelPickerItems(m.ctx.Config) {
		it.PreserveOrder = true
		it.NonDeletable = true
		items = append(items, it)
	}
	if current == "" {
		current = config.ModelMain
	}
	m.ctx.SelectOption(title, items, current, func(selected string, ok bool) {
		if !ok || selected == "" {
			onResult("", "", false)
			return
		}
		if selected == "__other__" {
			m.pickOtherModelCallback(onResult, "")
			return
		}
		if selected == config.ModelMain {
			onResult(config.ModelMain, "", true)
			return
		}
		onResult(selected, providerIDForModel(m.ctx.Config, selected), true)
	})
}

// resolveCatalogRoleModel validates that modelID exists in cfg.Models (or is
// the main sentinel) and returns a role binding with matching provider. Never
// upserts models into the catalog and never mutates roles.
func (m *configMenu) resolveCatalogRoleModel(modelID, providerID string) (config.OrchestratorRole, bool) {
	if modelID == config.ModelMain {
		return config.OrchestratorRole{Model: config.ModelMain, Provider: strings.TrimSpace(providerID)}, true
	}
	mod := m.ctx.Config.GetModelByID(modelID)
	if modelID == "" || mod == nil {
		m.flash(fmt.Sprintf("Model %q is not configured. Add it under /config → Models first; role was not changed.", modelID))
		return config.OrchestratorRole{}, false
	}
	pid := mod.ProviderID
	if pid == "" {
		pid = providerID
	}
	return config.OrchestratorRole{Model: mod.ID, Provider: pid}, true
}
