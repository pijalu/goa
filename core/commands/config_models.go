// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tui"
)

func (m *configMenu) selectModelPage(title, current string, onSelected func(string)) {
	m.selectModelPageForProvider(title, current, onSelected, "")
}

// selectModelPageFull is selectModelPage with a provider-aware callback: the
// provider bound to the chosen model is reported alongside, so callers can
// persist provider+model atomically (Bug B: companion selection must
// behave like /model — a model cannot be selected without its provider).
func (m *configMenu) selectModelPageFull(title, current string, onSelected func(modelID, providerID string)) {
	m.selectModelPageForProviderFull(title, current, onSelected, "")
}

// selectModelPageForProvider is like selectModelPage but when providerID is
// non-empty, the "— other model —" flow skips the provider selection step
// (the caller already chose one).
func (m *configMenu) selectModelPageForProvider(title, current string, onSelected func(string), providerID string) {
	m.selectModelPageForProviderFull(title, current, func(modelID, _ string) { onSelected(modelID) }, providerID)
}

func configuredModelPickerItems(cfg *config.Config) []tui.SelectorItem {
	items := configuredModelItemsFiltered(cfg, "", false)
	if len(items) == 0 {
		items = append(items, tui.SelectorItem{
			Value:       "",
			Label:       "(no models configured)",
			Description: "choose — other model —",
		})
	}
	items = append(items, tui.SelectorItem{
		Value:       "__other__",
		Label:       "— other model —",
		Description: "type or fetch from provider",
	})
	return items
}

func (m *configMenu) selectModelPageForProviderFull(title, current string, onSelected func(modelID, providerID string), providerID string) {
	baseLen := len(m.history)
	m.current = func() { m.selectModelPageForProviderFull(title, current, onSelected, providerID) }
	items := configuredModelPickerItems(m.ctx.Config)
	m.ctx.SelectOption(title, items, current, func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if selected != "__other__" {
			m.returnTo(baseLen)
			onSelected(selected, providerIDForModel(m.ctx.Config, selected))
			return
		}
		m.open(func() { m.promptOtherModelFull(onSelected, baseLen, providerID) })
	})
}

// selectModelPageFullCallback is the callback-only form of selectModelPageFull
// for multi-step wizards (such as the template editor) that render their own
// next screen in onResult. It never calls m.returnTo or m.back() and never
// mutates m.history, so the parent screen is not rendered a second time before
// onResult runs (which would stack two capturing overlays). It invokes onResult
// exactly once: (modelID, providerID, true) on a choice, ("", "", false) on
// cancel (including cancelling any sub-step).
func (m *configMenu) selectModelPageFullCallback(title, current string, onResult func(modelID, providerID string, ok bool)) {
	m.ctx.SelectOption(title, configuredModelPickerItems(m.ctx.Config), current, func(selected string, ok bool) {
		if !ok || selected == "" {
			onResult("", "", false)
			return
		}
		if selected == "__other__" {
			m.pickOtherModelCallback(onResult, "")
			return
		}
		onResult(selected, providerIDForModel(m.ctx.Config, selected), true)
	})
}

func (m *configMenu) pickOtherModelCallback(onResult func(string, string, bool), knownProviderID string) {
	if knownProviderID != "" {
		m.pickProviderModelCallback(knownProviderID, "", onResult)
		return
	}
	providers := configuredProviderItems(m.ctx.Config)
	if len(providers) == 0 || providers[0].Value == "" {
		m.flash("No providers configured. Add a provider first.")
		onResult("", "", false)
		return
	}
	if len(providers) == 1 {
		m.pickProviderModelCallback(providers[0].Value, "", onResult)
		return
	}
	m.ctx.SelectOption("Select provider:", providers, "", func(providerID string, ok bool) {
		if !ok || providerID == "" {
			onResult("", "", false)
			return
		}
		m.pickProviderModelCallback(providerID, "", onResult)
	})
}

func (m *configMenu) pickProviderModelCallback(providerID, modelName string, onResult func(string, string, bool)) {
	models := modelListForProvider(m.ctx, providerID)
	if len(models) == 0 {
		if modelName != "" {
			onResult(modelName, providerID, true)
			return
		}
		m.promptCustomModelCallback(providerID, onResult)
		return
	}
	items := providerModelChoiceItems(m.ctx.Config, models, providerID)
	m.ctx.SelectOption("Select model:", items, modelName, func(selected string, ok bool) {
		if !ok || selected == "" {
			onResult("", "", false)
			return
		}
		if selected == "__custom__" {
			m.promptCustomModelCallback(providerID, onResult)
			return
		}
		onResult(selected, providerID, true)
	})
}

func (m *configMenu) promptCustomModelCallback(providerID string, onResult func(string, string, bool)) {
	m.ctx.ShowInput("Model string:", "", func(value string, ok bool) {
		if !ok {
			onResult("", "", false)
			return
		}
		onResult(value, providerID, true)
	})
}

func (m *configMenu) configuredModelItems() []tui.SelectorItem {
	var items []tui.SelectorItem
	for _, mod := range m.ctx.Config.Models {
		if mod.Ephemeral {
			continue
		}
		items = append(items, tui.SelectorItem{
			Value:       mod.ID,
			Label:       mod.ID,
			Description: mod.Model,
			Color:       localModelColor(m.ctx.Config, mod.ProviderID),
			SearchLabel: modelSearchLabel(m.ctx.Config, mod.ID, mod.ProviderID, mod.Model),
		})
	}
	if len(items) == 0 {
		items = append(items, tui.SelectorItem{
			Value:       "",
			Label:       "(no models configured)",
			Description: "choose — other model —",
		})
	}
	return items
}

func (m *configMenu) promptOtherModelFull(onSelected func(string, string), baseLen int, knownProviderID string) {
	// If the caller already selected a provider (knownProviderID), skip the
	// provider selection step and go straight to model resolution.
	if knownProviderID != "" {
		m.open(func() { m.resolveModelFull(knownProviderID, "", onSelected, baseLen) })
		return
	}
	providers := configuredProviderItems(m.ctx.Config)
	if len(providers) == 0 || providers[0].Value == "" {
		m.flash("No providers configured. Add a provider first.")
		m.back()
		return
	}
	if len(providers) == 1 {
		m.open(func() { m.resolveModelFull(providers[0].Value, "", onSelected, baseLen) })
		return
	}
	m.ctx.SelectOption("Select provider:", providers, "", func(providerID string, ok bool) {
		if !ok || providerID == "" {
			m.back()
			return
		}
		m.open(func() { m.resolveModelFull(providerID, "", onSelected, baseLen) })
	})
}

const modelCacheTTL = 5 * time.Minute

func (m *configMenu) resolveModelFull(providerID, modelName string, onSelected func(string, string), baseLen int) {
	models := modelListForProvider(m.ctx, providerID)
	if len(models) == 0 {
		if modelName != "" {
			m.returnTo(baseLen)
			onSelected(modelName, providerID)
			return
		}
		m.open(func() { m.promptCustomModelFull(onSelected, baseLen, providerID) })
		return
	}
	items := providerModelChoiceItems(m.ctx.Config, models, providerID)
	m.ctx.SelectOption("Select model:", items, modelName, func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if selected == "__custom__" {
			m.open(func() { m.promptCustomModelFull(onSelected, baseLen, providerID) })
			return
		}
		m.returnTo(baseLen)
		onSelected(selected, providerID)
	})
}

func providerModelChoiceItems(cfg *config.Config, models []provider.ModelInfo, providerID string) []tui.SelectorItem {
	items := make([]tui.SelectorItem, 0, len(models)+1)
	for _, mod := range models {
		desc := modelRowDescription(cfg, providerID, mod.ID, mod.ID)
		if findModelIndex(cfg.Models, mod.ID) >= 0 {
			desc += " ✓ configured"
		}
		items = append(items, tui.SelectorItem{
			Value:       mod.ID,
			Label:       mod.ID,
			Description: desc,
			SearchLabel: modelSearchLabel(cfg, mod.ID, providerID, mod.ID),
		})
	}
	items = append(items, tui.SelectorItem{
		Value:       "__custom__",
		Label:       "— custom model —",
		Description: "type a model string",
	})
	return items
}

// promptCustomModelFull reports the provider chosen upstream in the flow so
// even a free-typed model string keeps its provider binding (Bug B).
func (m *configMenu) promptCustomModelFull(onSelected func(string, string), baseLen int, providerID string) {
	m.ctx.ShowInput("Model string:", "", func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		m.returnTo(baseLen)
		onSelected(value, providerID)
	})
}

func upsertModelConfig(cfg *config.Config, modelID, providerID string) {
	for i := range cfg.Models {
		if cfg.Models[i].ID == modelID {
			cfg.Models[i].ProviderID = providerID
			cfg.Models[i].Model = modelID
			return
		}
	}
	cfg.Models = append(cfg.Models, config.ModelConfig{
		ID:         modelID,
		ProviderID: providerID,
		Model:      modelID,
	})
}

func (m *configMenu) settingModels() {
	m.current = m.settingModels
	items := modelManagerItems(m.ctx.Config)
	m.ctx.SelectOption("Model manager:", items, "", func(selected string, ok bool) {
		if !ok || selected == "" {
			m.back()
			return
		}
		switch {
		case selected == "__add__":
			m.open(m.runAddModel)
		case selected == "__set_active__":
			m.open(m.runSetActiveModel)
		case strings.HasPrefix(selected, "__edit__"):
			m.open(func() { m.runEditModel(strings.TrimPrefix(selected, "__edit__")) })
		case strings.HasPrefix(selected, "__remove__"):
			m.open(func() { m.runRemoveModel(strings.TrimPrefix(selected, "__remove__")) })
		default:
			m.back()
		}
	})
}

func (m *configMenu) runAddModel() {
	m.current = m.runAddModel
	providers := configuredProviderItems(m.ctx.Config)
	if len(providers) == 0 || providers[0].Value == "" {
		m.flash("No providers configured. Add a provider first.")
		m.back()
		return
	}
	m.ctx.SelectOption("Select provider for new model:", providers, "", func(providerID string, ok bool) {
		if !ok || providerID == "" {
			m.back()
			return
		}
		m.selectModelPageForProvider("Select model:", "", func(modelID string) {
			if modelID == "" {
				return
			}
			m.addModel(providerID, deriveModelID(modelID), modelID)
		}, providerID)
	})
}

func (m *configMenu) addModel(providerID, modelID, modelName string) {
	cfg := m.ctx.Config
	cfg.Models = append(cfg.Models, config.ModelConfig{
		ID:         modelID,
		Name:       modelName,
		ProviderID: providerID,
		Model:      modelName,
		// Seed an editable thinking-level remap for custom (non-registry)
		// models; see addAndShowModel for rationale. Behavior-neutral until
		// edited; nil for registry-known models.
		ThinkingLevelNativeMap: provider.CustomModelThinkingSeed(cfg, providerID, modelName),
	})
	m.saveProvidersAndModels()
	m.flash(fmt.Sprintf("Model %q added.", modelID))
	m.settingModels()
}

func (m *configMenu) runSetActiveModel() {
	m.current = m.runSetActiveModel
	items := m.configuredModelItems()
	if len(items) == 0 || items[0].Value == "" {
		m.flash("No models configured.")
		m.back()
		return
	}
	m.ctx.SelectOption("Set active model:", items, m.ctx.Config.ActiveModel, func(selected string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if selected != "" {
			m.applySet("active_model", selected)
		}
		m.settingModels()
	})
}

func (m *configMenu) runEditModel(id string) {
	m.current = func() { m.runEditModel(id) }
	cfg := m.ctx.Config
	idx := findModelIndex(cfg.Models, id)
	if idx < 0 {
		m.flash(fmt.Sprintf("Model %q not found.", id))
		m.back()
		return
	}
	m.promptTemperatureEdit(idx)
}

func (m *configMenu) promptTemperatureEdit(idx int) {
	cfg := m.ctx.Config
	mod := cfg.Models[idx]
	m.ctx.ShowInput("Temperature:", fmt.Sprintf("%f", mod.Temperature), func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if value != "" {
			m.applyTemperature(idx, value)
		}
		m.settingModels()
	})
}

func (m *configMenu) applyTemperature(idx int, value string) {
	cfg := m.ctx.Config
	temp, err := strconv.ParseFloat(value, 64)
	if err != nil {
		m.flash(fmt.Sprintf("Invalid temperature %q.", value))
		return
	}
	cfg.Models[idx].Temperature = temp
	m.saveProvidersAndModels()
	m.flash(fmt.Sprintf("Model %q updated.", cfg.Models[idx].ID))
}

func findModelIndex(models []config.ModelConfig, id string) int {
	for i, mod := range models {
		if mod.ID == id {
			return i
		}
	}
	return -1
}

func (m *configMenu) runRemoveModel(id string) {
	m.confirmRemoveModel(id)
}

// confirmRemoveModel shows a confirmation dialog before removing a model.
func (m *configMenu) confirmRemoveModel(id string) {
	m.current = func() { m.confirmRemoveModel(id) }
	items := []tui.SelectorItem{
		{Value: "yes", Label: "Yes, remove model", Description: id},
		{Value: "no", Label: "No, cancel", Description: ""},
	}
	m.ctx.SelectOption("Remove model "+id+"?", items, "no", func(v string, ok bool) {
		if !ok || v != "yes" {
			m.back()
			return
		}
		m.doRemoveModel(id)
	})
}

// doRemoveModel actually removes a model from the configuration.
func (m *configMenu) doRemoveModel(id string) {
	cfg := m.ctx.Config
	for i, mod := range cfg.Models {
		if mod.ID != id {
			continue
		}
		cfg.Models = append(cfg.Models[:i], cfg.Models[i+1:]...)
		// Clear every reference to the removed model (team member models,
		// orchestrator role models / pool caps, per-model compression
		// overrides, active_model) so no dangling reference survives to
		// hard-fail the next startup validation (B-CfgStaleModel).
		cfg.ClearModelReferences(id)
		m.saveProvidersAndModels()
		m.flash(fmt.Sprintf("Model %q removed.", id))
		m.settingModels()
		return
	}
	m.flash(fmt.Sprintf("Model %q not found.", id))
	m.settingModels()
}
