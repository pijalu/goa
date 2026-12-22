// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

// perModelFieldKind groups per-model override fields that share option lists,
// prompt shape, and value formatting. perModelFieldSpecs is the single ordered
// table driving BOTH the editor rows and the field pickers/prompts (OCP): a new
// field cannot appear in one surface and be missing from the other.
type perModelFieldKind int

const (
	perModelKindEnabled perModelFieldKind = iota
	perModelKindStrategy
	perModelKindLayerStrategy
	perModelKindPercent
	perModelKindMaxTokens
	perModelKindCacheGate
	perModelKindPreserveTurns
	perModelKindIdleTrigger
	perModelKindIdleDelay
)

type perModelFieldSpec struct {
	key   string
	label string
	kind  perModelFieldKind
}

const perModelClearAllKey = "__clear__"

// perModelFieldSpecs lists the 12 settable per-model override fields in display
// order. Relabels match what each key actually edits at runtime:
//   - "strategy" maps onto hard strategy only when strategies.hard is empty
//     (Legacy strategy (hard)); config key stays "strategy".
//   - "thresholds.trigger_percent" is the legacy trigger knob, folded into hard
//     only when hard ceiling and threshold_percent are 0 (Trigger % (legacy)).
//
// Note: ModelCompressionOverride.Strategies.Trigger (strategies.trigger) is
// legacy/unconsumed — MergeForModel copies it for struct fidelity, but runtime
// agenticLayerStrategies only maps Soft and Hard into agentic strategies and
// nothing reads Strategies.Trigger downstream. It deliberately gets NO menu row.
var perModelFieldSpecs = []perModelFieldSpec{
	{key: "enabled", label: "Enabled", kind: perModelKindEnabled},
	{key: "strategy", label: "Legacy strategy (hard)", kind: perModelKindStrategy},
	{key: "strategies.soft", label: "Soft strategy", kind: perModelKindLayerStrategy},
	{key: "strategies.hard", label: "Hard strategy", kind: perModelKindLayerStrategy},
	{key: "thresholds.soft_percent", label: "Soft threshold", kind: perModelKindPercent},
	{key: "thresholds.trigger_percent", label: "Trigger % (legacy)", kind: perModelKindPercent},
	{key: "thresholds.hard_percent", label: "Hard ceiling", kind: perModelKindPercent},
	{key: "max_tokens", label: "Max tokens", kind: perModelKindMaxTokens},
	{key: "cache_gate", label: "Cache gate", kind: perModelKindCacheGate},
	{key: "preserve_recent_turns", label: "Preserve recent turns", kind: perModelKindPreserveTurns},
	{key: "idle_summarize.trigger_percent", label: "Idle summarize: minimum context %", kind: perModelKindIdleTrigger},
	{key: "idle_summarize.delay_seconds", label: "Idle summarize: delay seconds", kind: perModelKindIdleDelay},
}

func findPerModelFieldSpec(key string) (perModelFieldSpec, bool) {
	for _, spec := range perModelFieldSpecs {
		if spec.key == key {
			return spec, true
		}
	}
	return perModelFieldSpec{}, false
}

// perModelCompressionLabel summarizes how many models carry a compression
// override for the Compression menu row.
func perModelCompressionLabel(cfg *config.Config) string {
	n := len(cfg.ContextCompression.PerModel)
	if n == 0 {
		return "none (global only)"
	}
	return fmt.Sprintf("%d model(s) overridden", n)
}

// settingCompressionPerModel lists configured models with inherit/override
// summaries and opens the override editor for the chosen one. Only configured
// models are offered because validation rejects an override for an unknown ID.
func (m *configMenu) settingCompressionPerModel() {
	m.current = m.settingCompressionPerModel
	cfg := m.ctx.Config
	globalEff := cfg.EffectiveCompressionForModel("")
	items := make([]tui.SelectorItem, 0, len(cfg.Models))
	for _, mod := range cfg.Models {
		if mod.Ephemeral {
			continue
		}
		desc, compact := perModelSummaryLabel(cfg.ContextCompression.PerModel[mod.ID], globalEff)
		items = append(items, tui.SelectorItem{
			Value:              mod.ID,
			Label:              mod.ID,
			Description:        desc,
			CompactDescription: compact,
			Color:              localModelColor(cfg, mod.ProviderID),
			SearchLabel:        modelSearchLabel(cfg, mod.ID, mod.ProviderID, mod.Model),
		})
	}
	if len(items) == 0 {
		items = append(items, tui.SelectorItem{
			Value:       "",
			Label:       "(no models configured)",
			Description: "add a model under /config models first",
		})
	}
	m.ctx.SelectOption("Per-model compression overrides — pick a model:", items, "", func(modelID string, ok bool) {
		if !ok || modelID == "" {
			m.back()
			return
		}
		m.open(func() { m.settingCompressionPerModelEdit(modelID) })
	})
}

// settingCompressionPerModelEdit is the per-model override editor built from
// perModelFieldSpecs. Unset rows show the concrete inherited value (<value>
// (inherit) / <value> compact), explicit overrides show their own label. Valid
// edits route through applySet with context_compression.per_model.<id>.<field>
// so persistence and live runtime refresh match the global settings.
func (m *configMenu) settingCompressionPerModelEdit(modelID string) {
	m.current = func() { m.settingCompressionPerModelEdit(modelID) }
	cfg := m.ctx.Config
	ov := cfg.ContextCompression.PerModel[modelID]
	eff := cfg.EffectiveCompressionForModel(modelID)
	keyPrefix := "context_compression.per_model." + modelID + "."

	items := make([]tui.SelectorItem, 0, len(perModelFieldSpecs)+1)
	for _, spec := range perModelFieldSpecs {
		items = append(items, perModelEditorItem(spec, ov, eff))
	}
	items = append(items, tui.SelectorItem{
		Value:       perModelClearAllKey,
		Label:       "— clear all overrides —",
		Description: "remove every per-model override for " + modelID,
	})

	m.ctx.SelectOption("Compression overrides for "+modelID+":", items, "", func(field string, ok bool) {
		if !ok || field == "" {
			m.back()
			return
		}
		if field == perModelClearAllKey {
			m.clearPerModelCompression(modelID)
			return
		}
		if _, found := findPerModelFieldSpec(field); !found {
			return // unknown row: never navigate silently
		}
		// Push the field selector so its apply/cancel (m.back) returns HERE, to
		// the editor — matching the global compression openers.
		m.open(func() { m.openPerModelCompressionField(modelID, keyPrefix, field) })
	})
}

// openPerModelCompressionField opens the selector or free-text prompt for one
// override field, driven by perModelFieldSpecs so rows and pickers never drift.
func (m *configMenu) openPerModelCompressionField(modelID, keyPrefix, field string) {
	m.current = func() { m.openPerModelCompressionField(modelID, keyPrefix, field) }
	spec, ok := findPerModelFieldSpec(field)
	if !ok {
		return
	}
	cfg := m.ctx.Config
	ov := cfg.ContextCompression.PerModel[modelID]
	key := keyPrefix + field
	ovCleared, effCleared := perModelClearPreview(cfg, modelID, key)
	title := perModelFieldPickerTitle(spec, modelID, effCleared)

	if spec.kind == perModelKindMaxTokens || spec.kind == perModelKindPreserveTurns {
		m.promptPerModelInput(title, key)
		return
	}
	_, _, inheritedValue, _ := perModelFieldHintValues(spec, ovCleared, effCleared)
	if inheritedValue == "" {
		// Only reachable when a different key still overrides the same hint
		// row (YAML-only threshold_percent alias on trigger_percent): fall back
		// to the pure global inherit value so the row never reads "inherit: ".
		_, _, inheritedValue, _ = perModelFieldHintValues(spec, config.ModelCompressionOverride{}, cfg.EffectiveCompressionForModel(""))
	}
	items := perModelFieldPickerItems(spec, inheritedValue)
	m.selectPerModelValue(title, key, items, perModelFieldCurrent(spec, ov))
}

// perModelClearPreview computes the per-model override and effective settings
// after clearing one field via the exact production setter on a DeepCopy, with
// every other per-model override on the model left intact. Inherit-clear and
// empty-prompt hints must preview this post-clear state rather than the merged
// state that still contains the override being cleared.
func perModelClearPreview(cfg *config.Config, modelID, key string) (config.ModelCompressionOverride, config.EffectiveCompression) {
	candidate := cfg.DeepCopy()
	if err := setConfigField(candidate, strings.Split(key, "."), ""); err == nil {
		return candidate.ContextCompression.PerModel[modelID], candidate.EffectiveCompressionForModel(modelID)
	}
	return config.ModelCompressionOverride{}, cfg.EffectiveCompressionForModel("")
}

// selectPerModelValue shows a value picker and applies the choice. Invalid
// choices are previewed non-committing via previewConfigSet FIRST: on error it
// flashes the reason and returns WITHOUT m.back() so the user stays in the
// picker (no silent rejection, no bounce). inheritClearValue maps to "" (clear).
func (m *configMenu) selectPerModelValue(title, key string, items []tui.SelectorItem, current string) {
	m.ctx.SelectOption(title, items, current, func(v string, ok bool) {
		if !ok {
			m.back()
			return
		}
		if v == inheritClearValue {
			v = ""
		}
		if _, err := previewConfigSet(m.ctx.Config, key, v); err != nil {
			m.flash(err.Error())
			return
		}
		m.applySet(key, v)
		m.back()
	})
}

// promptPerModelInput shows a free-text input for numeric override fields.
// Empty submit clears to inherit (prefill stays ""); invalid input flashes and
// stays on the input instead of bouncing back unchanged.
func (m *configMenu) promptPerModelInput(prompt, key string) {
	m.ctx.ShowInput(prompt, "", func(value string, ok bool) {
		if !ok {
			m.back()
			return
		}
		v := strings.TrimSpace(value)
		if _, err := previewConfigSet(m.ctx.Config, key, v); err != nil {
			m.flash(err.Error())
			return
		}
		m.applySet(key, v)
		m.back()
	})
}

// clearPerModelCompression removes every override field for a model, both from
// the live config and from the persisted home config, then refreshes the agent.
func (m *configMenu) clearPerModelCompression(modelID string) {
	cc := &m.ctx.Config.ContextCompression
	if cc.PerModel == nil {
		m.back()
		return
	}
	delete(cc.PerModel, modelID)
	if m.ctx.ConfigSaver != nil {
		if err := m.ctx.ConfigSaver.DeleteHomeField([]string{"context_compression", "per_model", modelID}); err != nil {
			m.flash("cleared in memory, but failed to persist: " + err.Error())
		}
	}
	if m.ctx.AgentManager != nil {
		m.ctx.AgentManager.RefreshContextCompression()
	}
	m.back()
}

// --- editor row hints ---------------------------------------------------------

func perModelEditorItem(spec perModelFieldSpec, ov config.ModelCompressionOverride, eff config.EffectiveCompression) tui.SelectorItem {
	overridden, overrideText, inheritedValue, note := perModelFieldHintValues(spec, ov, eff)
	desc, compact := valueHintRow(overridden, overrideText, inheritedValue, note)
	return tui.SelectorItem{
		Value:              spec.key,
		Label:              spec.label,
		Description:        desc,
		CompactDescription: compact,
	}
}

// perModelFieldHintValues returns (overridden, overrideText, inheritedValue,
// note) for valueHintRow. Unset detection follows runtime merge rules (!= 0,
// != "", != nil). Inherited values come from the shared EffectiveCompression
// resolver and global setting folds documented in the R2 table.
func perModelFieldHintValues(spec perModelFieldSpec, ov config.ModelCompressionOverride, eff config.EffectiveCompression) (bool, string, string, string) {
	switch spec.kind {
	case perModelKindEnabled:
		return ov.Enabled != nil, perModelEnabledLabel(ov), compressionOnOff(eff.Enabled), enabledInheritNote(eff)
	case perModelKindStrategy:
		return ov.Strategy != "", ov.Strategy, eff.HardStrategy, ""
	case perModelKindLayerStrategy:
		return perModelLayerStrategyHintValues(spec.key, ov, eff)
	case perModelKindPercent:
		return perModelPercentHintValues(spec.key, ov, eff)
	case perModelKindMaxTokens:
		return ov.MaxTokens != 0, strconv.Itoa(ov.MaxTokens), maxTokensLabel(eff.MaxTokens), ""
	case perModelKindCacheGate:
		return ov.CacheGate != "", ov.CacheGate, eff.CacheGate, ""
	case perModelKindPreserveTurns:
		return ov.PreserveRecentTurns != 0, strconv.Itoa(ov.PreserveRecentTurns), strconv.Itoa(eff.PreserveRecentTurns), ""
	case perModelKindIdleTrigger:
		return ov.IdleSummarize.TriggerPercent != nil, intPtrPctText(ov.IdleSummarize.TriggerPercent), fmt.Sprintf("%d%%", eff.IdleTriggerPercent), ""
	case perModelKindIdleDelay:
		return ov.IdleSummarize.DelaySeconds != nil, idleDelayPtrText(ov.IdleSummarize.DelaySeconds), idleSummarizeDelayLabel(eff.IdleDelaySeconds), ""
	}
	return false, "", "", ""
}

func perModelLayerStrategyHintValues(key string, ov config.ModelCompressionOverride, eff config.EffectiveCompression) (bool, string, string, string) {
	if key == "strategies.soft" {
		return ov.Strategies.Soft != "", ov.Strategies.Soft, eff.SoftStrategy, ""
	}
	return ov.Strategies.Hard != "", ov.Strategies.Hard, eff.HardStrategy, ""
}

func perModelPercentHintValues(key string, ov config.ModelCompressionOverride, eff config.EffectiveCompression) (bool, string, string, string) {
	switch key {
	case "thresholds.soft_percent":
		return ov.Thresholds.SoftPercent != 0, percentOrOff(ov.Thresholds.SoftPercent), percentOrOff(eff.SoftPercent), ""
	case "thresholds.hard_percent":
		return ov.Thresholds.HardPercent != 0, percentOrOff(ov.Thresholds.HardPercent), percentOrOff(eff.HardPercent), ""
	default: // thresholds.trigger_percent
		return perModelTriggerHintValues(ov, eff)
	}
}

// perModelTriggerHintValues handles thresholds.trigger_percent and its YAML-only
// sibling alias ov.ThresholdPercent (threshold_percent). An explicit per-model
// ThresholdPercent is an override (never labelled inherit); otherwise inherit
// the global trigger knob (legacy ThresholdPercent alias or TriggerPercent, off
// when 0).
func perModelTriggerHintValues(ov config.ModelCompressionOverride, eff config.EffectiveCompression) (bool, string, string, string) {
	if ov.Thresholds.TriggerPercent != 0 {
		return true, percentOrOff(ov.Thresholds.TriggerPercent), "", ""
	}
	if ov.ThresholdPercent != 0 {
		return true, fmt.Sprintf("%d%% (legacy)", ov.ThresholdPercent), "", ""
	}
	trig := eff.TriggerPercent
	if eff.LegacyThresholdPercent > 0 {
		trig = eff.LegacyThresholdPercent
	}
	return false, "", percentOrOff(trig), ""
}

// perModelEnabledLabel renders an explicitly set per-model enable value (only
// called for override display when ov.Enabled != nil; nil returns "inherit").
func perModelEnabledLabel(ov config.ModelCompressionOverride) string {
	if ov.Enabled == nil {
		return "inherit"
	}
	if *ov.Enabled {
		return "on (forced)"
	}
	return "off (forced)"
}

func enabledInheritNote(eff config.EffectiveCompression) string {
	if eff.EnabledViaCeilingOptIn {
		return "ceiling opt-in"
	}
	return ""
}

func compressionOnOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func percentOrOff(v int) string {
	if v <= 0 {
		return "off"
	}
	return fmt.Sprintf("%d%%", v)
}

func intPtrPctText(p *int) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%d%%", *p)
}

func idleDelayPtrText(p *int) string {
	if p == nil {
		return ""
	}
	return idleSummarizeDelayLabel(*p)
}

// --- field pickers and prompts ------------------------------------------------

func perModelFieldPickerTitle(spec perModelFieldSpec, modelID string, eff config.EffectiveCompression) string {
	switch spec.kind {
	case perModelKindEnabled:
		return "Compression for " + modelID + ":"
	case perModelKindIdleTrigger:
		return "Idle summarize minimum context occupancy for " + modelID + ":"
	case perModelKindIdleDelay:
		return "Idle summarize delay for " + modelID + " (seconds; 0 = disabled):"
	case perModelKindMaxTokens:
		return fmt.Sprintf("Max tokens for %s (empty = inherit %s):", modelID, maxTokensLabel(eff.MaxTokens))
	case perModelKindPreserveTurns:
		return fmt.Sprintf("Preserve recent turns for %s (empty = inherit %d):", modelID, eff.PreserveRecentTurns)
	default:
		return spec.label + " for " + modelID + ":"
	}
}

// perModelFieldPickerItems builds base options for selector fields and prepends
// the concrete inherited value row. Returns nil for free-text prompt kinds.
func perModelFieldPickerItems(spec perModelFieldSpec, inheritedValue string) []tui.SelectorItem {
	var base []tui.SelectorItem
	switch spec.kind {
	case perModelKindEnabled:
		base = perModelEnabledItems()
	case perModelKindStrategy:
		base = compressionStrategyItems()
	case perModelKindLayerStrategy:
		base = layerStrategyItems()
	case perModelKindPercent:
		base = ceilingPercentItems(true)
	case perModelKindCacheGate:
		base = cacheGateItems()
	case perModelKindIdleTrigger:
		base = idleSummarizeTriggerItems()
	case perModelKindIdleDelay:
		base = idleSummarizeDelayItems()
	default:
		return nil
	}
	return prependPerModelInheritItem(base, inheritedValue)
}

// layerStrategyItems returns per-layer strategy options: every method is
// offered on every layer (all-methods soft rework, no dead soft parameter).
func layerStrategyItems() []tui.SelectorItem {
	return compressionStrategyItems()
}

// perModelEnabledItems is the base per-model enable picker (force on / force
// off); the inherit row is prepended by perModelFieldPickerItems.
func perModelEnabledItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "true", Label: "on", Description: "compression on for this model even if globally disabled", PreserveOrder: true},
		{Value: "false", Label: "off", Description: "compression off for this model even if globally enabled", PreserveOrder: true},
	}
}

// cacheGateItems returns the base cache-gate options (on/off); inherit is added
// by perModelFieldPickerItems.
func cacheGateItems() []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: "on", Label: "on", Description: "defer compression while the cache is hot", PreserveOrder: true},
		{Value: "off", Label: "off", Description: "compress at the threshold regardless of cache", PreserveOrder: true},
	}
}

// perModelFieldCurrent returns the SelectOption current value: inheritClearValue
// when the field is unset so "inherit (clear)" renders ✓ and is highlighted, or
// its explicit item Value when set ("" only when no item matches).
func perModelFieldCurrent(spec perModelFieldSpec, ov config.ModelCompressionOverride) string {
	raw := perModelFieldRawValue(spec, ov)
	if raw == "" {
		return inheritClearValue
	}
	return raw
}

func perModelFieldRawValue(spec perModelFieldSpec, ov config.ModelCompressionOverride) string {
	switch spec.kind {
	case perModelKindEnabled:
		if ov.Enabled == nil {
			return ""
		}
		return strconv.FormatBool(*ov.Enabled)
	case perModelKindStrategy:
		return ov.Strategy
	case perModelKindLayerStrategy:
		if spec.key == "strategies.soft" {
			return ov.Strategies.Soft
		}
		return ov.Strategies.Hard
	case perModelKindPercent:
		return nonZeroIntText(percentFieldValue(spec.key, ov))
	case perModelKindCacheGate:
		return ov.CacheGate
	case perModelKindIdleTrigger:
		return optIntText(ov.IdleSummarize.TriggerPercent)
	case perModelKindIdleDelay:
		return optIntText(ov.IdleSummarize.DelaySeconds)
	default:
		return ""
	}
}

func percentFieldValue(key string, ov config.ModelCompressionOverride) int {
	switch key {
	case "thresholds.soft_percent":
		return ov.Thresholds.SoftPercent
	case "thresholds.trigger_percent":
		return ov.Thresholds.TriggerPercent
	default:
		return ov.Thresholds.HardPercent
	}
}

func nonZeroIntText(v int) string {
	if v == 0 {
		return ""
	}
	return strconv.Itoa(v)
}

func optIntText(p *int) string {
	if p == nil {
		return ""
	}
	return strconv.Itoa(*p)
}

// --- model-picker summaries (step 6) ------------------------------------------

// countModelOverrideFields counts how many override leaf fields are set on ov:
// each non-zero int (max_tokens, preserve_recent_turns, 3 thresholds, legacy
// threshold_percent), each non-empty string (strategy, cache_gate, 3 layer
// strategies incl. YAML-present unconsumed strategies.trigger), and each non-nil
// pointer (Enabled even when *false, IdleSummarize TriggerPercent/DelaySeconds
// even when pointing at 0). A fully populated override counts 14.
func countModelOverrideFields(ov config.ModelCompressionOverride) int {
	return len(modelOverrideSummaryTokens(ov))
}

// perModelSummaryLabel builds (Description, CompactDescription) for a model row
// in settingCompressionPerModel from countModelOverrideFields + summaries.
func perModelSummaryLabel(ov config.ModelCompressionOverride, globalEff config.EffectiveCompression) (string, string) {
	n := countModelOverrideFields(ov)
	if n == 0 {
		shortGlobal := fmt.Sprintf("hard %s, soft %s", percentOrOff(globalEff.HardPercent), globalEff.SoftStrategy)
		return "inherits global (" + shortGlobal + ")", "inherits global"
	}
	tokens := modelOverrideSummaryTokens(ov)
	shown := tokens
	if len(tokens) > 3 {
		shown = tokens[:3]
	}
	summary := strings.Join(shown, ", ")
	if n > 3 {
		summary += fmt.Sprintf(" +%d more", n-3)
	}
	return fmt.Sprintf("%d override(s): %s", n, summary), fmt.Sprintf("%d override(s)", n)
}

// modelOverrideSummaryTokens returns one compact token per set override field
// in fixed deterministic order (never map iteration), matching
// countModelOverrideFields' count. Split into small groups for complexity budget.
func modelOverrideSummaryTokens(ov config.ModelCompressionOverride) []string {
	out := make([]string, 0, 14)
	out = append(out, modelOverridePrimaryTokens(ov)...)
	out = append(out, modelOverrideThresholdTokens(ov)...)
	out = append(out, modelOverrideLimitTokens(ov)...)
	out = append(out, modelOverrideIdleAndLegacyTokens(ov)...)
	return out
}

func modelOverridePrimaryTokens(ov config.ModelCompressionOverride) []string {
	var out []string
	if ov.Enabled != nil {
		out = append(out, "enabled="+compressionOnOff(*ov.Enabled))
	}
	if ov.Strategy != "" {
		out = append(out, "strategy="+ov.Strategy)
	}
	if ov.Strategies.Soft != "" {
		out = append(out, "soft="+ov.Strategies.Soft)
	}
	if ov.Strategies.Hard != "" {
		out = append(out, "hard="+ov.Strategies.Hard)
	}
	return out
}

func modelOverrideThresholdTokens(ov config.ModelCompressionOverride) []string {
	var out []string
	if ov.Thresholds.SoftPercent != 0 {
		out = append(out, "soft_pct="+percentOrOff(ov.Thresholds.SoftPercent))
	}
	if ov.Thresholds.TriggerPercent != 0 {
		out = append(out, "trigger_pct="+percentOrOff(ov.Thresholds.TriggerPercent))
	}
	if ov.Thresholds.HardPercent != 0 {
		out = append(out, "hard_pct="+percentOrOff(ov.Thresholds.HardPercent))
	}
	return out
}

func modelOverrideLimitTokens(ov config.ModelCompressionOverride) []string {
	var out []string
	if ov.MaxTokens != 0 {
		out = append(out, "max_tokens="+strconv.Itoa(ov.MaxTokens))
	}
	if ov.CacheGate != "" {
		out = append(out, "cache_gate="+ov.CacheGate)
	}
	if ov.PreserveRecentTurns != 0 {
		out = append(out, "preserve_turns="+strconv.Itoa(ov.PreserveRecentTurns))
	}
	return out
}

func modelOverrideIdleAndLegacyTokens(ov config.ModelCompressionOverride) []string {
	var out []string
	if ov.IdleSummarize.TriggerPercent != nil {
		out = append(out, "idle_pct="+intPtrPctText(ov.IdleSummarize.TriggerPercent))
	}
	if ov.IdleSummarize.DelaySeconds != nil {
		out = append(out, "idle_delay="+idleSummarizeDelayLabel(*ov.IdleSummarize.DelaySeconds))
	}
	if ov.ThresholdPercent != 0 {
		out = append(out, "threshold_pct="+percentOrOff(ov.ThresholdPercent))
	}
	if ov.Strategies.Trigger != "" {
		out = append(out, "legacy_trigger_strategy="+ov.Strategies.Trigger)
	}
	return out
}
