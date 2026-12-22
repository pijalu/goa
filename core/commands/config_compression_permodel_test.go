// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

var perModelEditorFieldOrder = []string{
	"enabled",
	"strategy",
	"strategies.soft",
	"strategies.hard",
	"thresholds.soft_percent",
	"thresholds.trigger_percent",
	"thresholds.hard_percent",
	"max_tokens",
	"cache_gate",
	"preserve_recent_turns",
	"idle_summarize.trigger_percent",
	"idle_summarize.delay_seconds",
}

var perModelEditorLabels = map[string]string{
	"enabled":                        "Enabled",
	"strategy":                       "Legacy strategy (hard)",
	"strategies.soft":                "Soft strategy",
	"strategies.hard":                "Hard strategy",
	"thresholds.soft_percent":        "Soft threshold",
	"thresholds.trigger_percent":     "Trigger % (legacy)",
	"thresholds.hard_percent":        "Hard ceiling",
	"max_tokens":                     "Max tokens",
	"cache_gate":                     "Cache gate",
	"preserve_recent_turns":          "Preserve recent turns",
	"idle_summarize.trigger_percent": "Idle summarize: minimum context %",
	"idle_summarize.delay_seconds":   "Idle summarize: delay seconds",
}

func perModelTestIntPtr(v int) *int { return &v }

type wantRowHint struct {
	desc, compact string
	inherited     bool
}

func inheritedRowHint(value string) wantRowHint {
	return wantRowHint{desc: value + " (inherit)", compact: value, inherited: true}
}

func overrideRowHint(text string) wantRowHint {
	return wantRowHint{desc: text, compact: ""}
}

// expectedDefaultInheritedHints mirrors the R2 table from a zero override.
func expectedDefaultInheritedHints(eff config.EffectiveCompression) map[string]wantRowHint {
	enabled := "off"
	if eff.Enabled {
		enabled = "on"
	}
	return map[string]wantRowHint{
		"enabled":                        inheritedRowHint(enabled),
		"strategy":                       inheritedRowHint(eff.HardStrategy),
		"strategies.soft":                inheritedRowHint(eff.SoftStrategy),
		"strategies.hard":                inheritedRowHint(eff.HardStrategy),
		"thresholds.soft_percent":        inheritedRowHint(percentOrOff(eff.SoftPercent)),
		"thresholds.trigger_percent":     inheritedRowHint("off"),
		"thresholds.hard_percent":        inheritedRowHint(percentOrOff(eff.HardPercent)),
		"max_tokens":                     inheritedRowHint(maxTokensLabel(eff.MaxTokens)),
		"cache_gate":                     inheritedRowHint(eff.CacheGate),
		"preserve_recent_turns":          inheritedRowHint(strconv.Itoa(eff.PreserveRecentTurns)),
		"idle_summarize.trigger_percent": inheritedRowHint(fmt.Sprintf("%d%%", eff.IdleTriggerPercent)),
		"idle_summarize.delay_seconds":   inheritedRowHint(idleSummarizeDelayLabel(eff.IdleDelaySeconds)),
	}
}

func TestPerModelEditor_InheritedHintsMatchResolver(t *testing.T) {
	cases := perModelHintTestCases()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options, ov, eff := renderPerModelEditor(t, tc.cc, tc.ov)
			want := expectedDefaultInheritedHints(eff)
			if tc.want != nil {
				want = tc.want
			}
			applyPerModelExpectedOverrides(want, ov, eff)
			assertEditorRowsMatch(t, options, want)
		})
	}
}

type perModelHintCase struct {
	name string
	cc   config.ContextCompressionConfig
	ov   config.ModelCompressionOverride
	want map[string]wantRowHint
}

func perModelHintTestCases() []perModelHintCase {
	enabledFalse := false
	globalOffWithCeiling := config.ContextCompressionConfig{
		Enabled:  boolPtr(false),
		PerModel: map[string]config.ModelCompressionOverride{"qwen": {Thresholds: config.CompressionThresholdsConfig{SoftPercent: 50}}},
	}
	fullOverride := config.ModelCompressionOverride{
		Enabled:             &enabledFalse,
		MaxTokens:           32768,
		Thresholds:          config.CompressionThresholdsConfig{SoftPercent: 40, TriggerPercent: 60, HardPercent: 80},
		Strategies:          config.CompressionLayerStrategiesConfig{Soft: "summarize"},
		Strategy:            "hybrid",
		CacheGate:           "off",
		PreserveRecentTurns: 6,
		IdleSummarize:       config.IdleSummarizeSettings{TriggerPercent: perModelTestIntPtr(0), DelaySeconds: perModelTestIntPtr(0)},
	}
	return []perModelHintCase{
		{
			name: "defaults inherit concrete SDK folds",
			want: map[string]wantRowHint{
				"enabled":                        inheritedRowHint("on"),
				"strategy":                       inheritedRowHint("summarize"),
				"strategies.soft":                inheritedRowHint("micro"),
				"strategies.hard":                inheritedRowHint("summarize"),
				"thresholds.soft_percent":        inheritedRowHint("off"),
				"thresholds.trigger_percent":     inheritedRowHint("off"),
				"thresholds.hard_percent":        inheritedRowHint("off"),
				"max_tokens":                     inheritedRowHint("auto"),
				"cache_gate":                     inheritedRowHint("on"),
				"preserve_recent_turns":          inheritedRowHint("2"),
				"idle_summarize.trigger_percent": inheritedRowHint("10%"),
				"idle_summarize.delay_seconds":   inheritedRowHint("240s"),
			},
		},
		{
			name: "non-trivial globals inherited",
			cc: config.ContextCompressionConfig{
				MaxTokens: 65536,
				Strategy:  "tool_elision",
				Thresholds: config.CompressionThresholdsConfig{
					SoftPercent: 60, TriggerPercent: 55, HardPercent: 95,
				},
				CacheGate:           "off",
				PreserveRecentTurns: 4,
				IdleSummarize:       config.IdleSummarizeSettings{TriggerPercent: perModelTestIntPtr(20), DelaySeconds: perModelTestIntPtr(300)},
			},
		},
		{
			name: "global strategy vs strategies.hard fallback",
			cc:   config.ContextCompressionConfig{Strategy: "fresh_window", ThresholdPercent: 45},
			ov:   config.ModelCompressionOverride{CacheGate: "on"},
		},
		{
			name: "global off ceiling opt-in note",
			cc:   globalOffWithCeiling,
			ov:   globalOffWithCeiling.PerModel["qwen"],
		},
		{
			name: "global off without ceiling opt-in",
			cc:   config.ContextCompressionConfig{Enabled: boolPtr(false)},
		},
		{
			name: "full explicit override never says inherit",
			ov:   fullOverride,
		},
		{
			name: "YAML legacy threshold_percent shown as override",
			cc: config.ContextCompressionConfig{
				ThresholdPercent: 50,
				Thresholds:       config.CompressionThresholdsConfig{TriggerPercent: 35},
			},
			ov: config.ModelCompressionOverride{ThresholdPercent: 55},
		},
		{
			name: "global legacy trigger alias inherited",
			cc:   config.ContextCompressionConfig{ThresholdPercent: 50},
		},
	}
}

func renderPerModelEditor(t *testing.T, cc config.ContextCompressionConfig, ov config.ModelCompressionOverride) ([]tui.SelectorItem, config.ModelCompressionOverride, config.EffectiveCompression) {
	t.Helper()
	cfg := cfgWithModel("qwen")
	cfg.ContextCompression = cc
	if cfg.ContextCompression.PerModel == nil {
		cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{}
	}
	cfg.ContextCompression.PerModel["qwen"] = ov
	ov = cfg.ContextCompression.PerModel["qwen"]
	eff := cfg.EffectiveCompressionForModel("qwen")

	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)
	menu.settingCompressionPerModelEdit("qwen")
	return sr.options, ov, eff
}

func assertEditorRowsMatch(t *testing.T, options []tui.SelectorItem, want map[string]wantRowHint) {
	t.Helper()
	if len(options) != len(perModelEditorFieldOrder)+1 {
		t.Fatalf("editor row count = %d, want %d (12 fields + __clear__)", len(options), len(perModelEditorFieldOrder)+1)
	}
	last := options[len(options)-1]
	if last.Value != "__clear__" || last.Label != "— clear all overrides —" {
		t.Errorf("last row = %+v, want __clear__ row", last)
	}
	for i, key := range perModelEditorFieldOrder {
		assertEditorRowHint(t, options[i], key, want[key])
	}
}

func assertEditorRowHint(t *testing.T, row tui.SelectorItem, key string, w wantRowHint) {
	t.Helper()
	if row.Value != key || row.Label != perModelEditorLabels[key] {
		t.Errorf("row = (%q, %q), want (%q, %q)", row.Value, row.Label, key, perModelEditorLabels[key])
	}
	assertHintPair(t, "row "+key+" hints", row.Description, row.CompactDescription, w.desc, w.compact)
	if w.inherited {
		if !strings.Contains(row.Description, "(inherit") {
			t.Errorf("inherited row %q must contain (inherit...): %+v", key, row)
		}
		return
	}
	if strings.Contains(row.Description, "inherit") || row.CompactDescription != "" {
		t.Errorf("explicit override row %q must not claim inherit: %+v", key, row)
	}
}

// Simple override fields expressed as rules so expected-map adjustment stays flat.
var perModelOverrideExpectRules = []struct {
	key   string
	isSet func(config.ModelCompressionOverride) bool
	text  func(config.ModelCompressionOverride) string
}{
	{"strategy", func(o config.ModelCompressionOverride) bool { return o.Strategy != "" }, func(o config.ModelCompressionOverride) string { return o.Strategy }},
	{"strategies.soft", func(o config.ModelCompressionOverride) bool { return o.Strategies.Soft != "" }, func(o config.ModelCompressionOverride) string { return o.Strategies.Soft }},
	{"strategies.hard", func(o config.ModelCompressionOverride) bool { return o.Strategies.Hard != "" }, func(o config.ModelCompressionOverride) string { return o.Strategies.Hard }},
	{"thresholds.soft_percent", func(o config.ModelCompressionOverride) bool { return o.Thresholds.SoftPercent != 0 }, func(o config.ModelCompressionOverride) string { return fmt.Sprintf("%d%%", o.Thresholds.SoftPercent) }},
	{"thresholds.hard_percent", func(o config.ModelCompressionOverride) bool { return o.Thresholds.HardPercent != 0 }, func(o config.ModelCompressionOverride) string { return fmt.Sprintf("%d%%", o.Thresholds.HardPercent) }},
	{"max_tokens", func(o config.ModelCompressionOverride) bool { return o.MaxTokens != 0 }, func(o config.ModelCompressionOverride) string { return strconv.Itoa(o.MaxTokens) }},
	{"cache_gate", func(o config.ModelCompressionOverride) bool { return o.CacheGate != "" }, func(o config.ModelCompressionOverride) string { return o.CacheGate }},
	{"preserve_recent_turns", func(o config.ModelCompressionOverride) bool { return o.PreserveRecentTurns != 0 }, func(o config.ModelCompressionOverride) string { return strconv.Itoa(o.PreserveRecentTurns) }},
	{"idle_summarize.trigger_percent", func(o config.ModelCompressionOverride) bool { return o.IdleSummarize.TriggerPercent != nil }, func(o config.ModelCompressionOverride) string {
		return fmt.Sprintf("%d%%", *o.IdleSummarize.TriggerPercent)
	}},
	{"idle_summarize.delay_seconds", func(o config.ModelCompressionOverride) bool { return o.IdleSummarize.DelaySeconds != nil }, func(o config.ModelCompressionOverride) string {
		return idleSummarizeDelayLabel(*o.IdleSummarize.DelaySeconds)
	}},
}

func applyPerModelExpectedOverrides(want map[string]wantRowHint, ov config.ModelCompressionOverride, eff config.EffectiveCompression) {
	for _, r := range perModelOverrideExpectRules {
		if r.isSet(ov) {
			want[r.key] = overrideRowHint(r.text(ov))
		}
	}
	applyEnabledExpectedOverride(want, ov, eff)
	applyTriggerExpectedOverride(want, ov, eff)
}

func applyEnabledExpectedOverride(want map[string]wantRowHint, ov config.ModelCompressionOverride, eff config.EffectiveCompression) {
	if ov.Enabled != nil {
		want["enabled"] = overrideRowHint(perModelEnabledLabel(ov))
		return
	}
	if eff.EnabledViaCeilingOptIn {
		want["enabled"] = wantRowHint{desc: "on (inherit, ceiling opt-in)", compact: "on", inherited: true}
	}
}

func applyTriggerExpectedOverride(want map[string]wantRowHint, ov config.ModelCompressionOverride, eff config.EffectiveCompression) {
	switch {
	case ov.Thresholds.TriggerPercent != 0:
		want["thresholds.trigger_percent"] = overrideRowHint(fmt.Sprintf("%d%%", ov.Thresholds.TriggerPercent))
	case ov.ThresholdPercent != 0:
		want["thresholds.trigger_percent"] = overrideRowHint(fmt.Sprintf("%d%% (legacy)", ov.ThresholdPercent))
	default:
		trig := eff.TriggerPercent
		if eff.LegacyThresholdPercent > 0 {
			trig = eff.LegacyThresholdPercent
		}
		if trig > 0 {
			want["thresholds.trigger_percent"] = inheritedRowHint(fmt.Sprintf("%d%%", trig))
		}
	}
}

func TestCountModelOverrideFields(t *testing.T) {
	// Unit: count of non-zero scalars/strings (incl. legacy threshold_percent and
	// strategies.trigger YAML fields), non-nil Enabled pointer (even *false), and
	// each non-nil IdleSummarize pointer (even pointing at 0). Total leaf slots = 14.
	allSet := config.ModelCompressionOverride{
		Enabled:             boolPtr(false),
		MaxTokens:           8192,
		ThresholdPercent:    55,
		Thresholds:          config.CompressionThresholdsConfig{SoftPercent: 40, TriggerPercent: 50, HardPercent: 80},
		Strategies:          config.CompressionLayerStrategiesConfig{Soft: "micro", Trigger: "hybrid", Hard: "summarize"},
		Strategy:            "selective",
		CacheGate:           "off",
		PreserveRecentTurns: 4,
		IdleSummarize:       config.IdleSummarizeSettings{TriggerPercent: perModelTestIntPtr(0), DelaySeconds: perModelTestIntPtr(0)},
	}
	if got := countModelOverrideFields(allSet); got != 14 {
		t.Errorf("fully set override count = %d, want 14", got)
	}
	if got := countModelOverrideFields(config.ModelCompressionOverride{}); got != 0 {
		t.Errorf("empty override count = %d, want 0", got)
	}

	singles := map[string]config.ModelCompressionOverride{
		"enabled false pointer":     {Enabled: boolPtr(false)},
		"max tokens":                {MaxTokens: 1024},
		"legacy threshold_percent":  {ThresholdPercent: 40},
		"soft_percent":              {Thresholds: config.CompressionThresholdsConfig{SoftPercent: 30}},
		"trigger_percent":           {Thresholds: config.CompressionThresholdsConfig{TriggerPercent: 30}},
		"hard_percent":              {Thresholds: config.CompressionThresholdsConfig{HardPercent: 30}},
		"strategies.soft":           {Strategies: config.CompressionLayerStrategiesConfig{Soft: "micro"}},
		"strategies.trigger legacy": {Strategies: config.CompressionLayerStrategiesConfig{Trigger: "micro"}},
		"strategies.hard":           {Strategies: config.CompressionLayerStrategiesConfig{Hard: "micro"}},
		"strategy":                  {Strategy: "micro"},
		"cache_gate":                {CacheGate: "off"},
		"preserve_recent_turns":     {PreserveRecentTurns: 3},
		"idle trigger zero pointer": {IdleSummarize: config.IdleSummarizeSettings{TriggerPercent: perModelTestIntPtr(0)}},
		"idle delay zero pointer":   {IdleSummarize: config.IdleSummarizeSettings{DelaySeconds: perModelTestIntPtr(0)}},
	}
	for name, ov := range singles {
		if got := countModelOverrideFields(ov); got != 1 {
			t.Errorf("single field %s count = %d, want 1", name, got)
		}
	}
}

func TestPerModelPickerOptionsAllApplyCleanly(t *testing.T) {
	selectorFields := []string{
		"enabled", "strategy", "strategies.soft", "strategies.hard",
		"thresholds.soft_percent", "thresholds.trigger_percent", "thresholds.hard_percent",
		"cache_gate", "idle_summarize.trigger_percent", "idle_summarize.delay_seconds",
	}
	for _, field := range selectorFields {
		t.Run(field, func(t *testing.T) {
			_, _, sr, _, menu := newPerModelMenuHarness(t)
			openFieldViaEditor(t, menu, sr, "qwen", field)
			items := append([]tui.SelectorItem(nil), sr.options...)
			assertPerModelPickerItemsShape(t, field, items, sr.current)

			for _, item := range items {
				if item.Value == "" {
					t.Errorf("%s item %+v has empty Value (empty is reserved for Escape)", field, item)
					continue
				}
				t.Run(item.Label+"/"+item.Value, func(t *testing.T) {
					assertPickedOptionApplies(t, field, item)
				})
			}
		})
	}
}

func assertPerModelPickerItemsShape(t *testing.T, field string, items []tui.SelectorItem, current string) {
	t.Helper()
	if current != inheritClearValue {
		t.Errorf("%s unset current = %q, want inheritClearValue %q", field, current, inheritClearValue)
	}
	if len(items) == 0 || items[0].Value != inheritClearValue {
		t.Fatalf("%s first item = %+v, want inherit (clear) first", field, items)
	}
	if items[0].Label != "inherit (clear)" || !strings.HasPrefix(items[0].Description, "inherit: ") || len(items[0].Description) <= len("inherit: ") {
		t.Errorf("%s inherit row hints = %+v, want Label 'inherit (clear)' and Description 'inherit: <value>'", field, items[0])
	}
	if strings.HasPrefix(field, "thresholds.") {
		if len(items) != 21 || findOption(items, "0") != nil {
			t.Errorf("%s per-model percent picker must be inherit + 5..100 (21 items, no '0'), got %d items (0=%v)",
				field, len(items), findOption(items, "0"))
		}
	}
}

func assertPickedOptionApplies(t *testing.T, field string, item tui.SelectorItem) {
	t.Helper()
	icfg, ictx, isr, _, imenu := newPerModelMenuHarness(t)
	openFieldViaEditor(t, imenu, isr, "qwen", field)
	depthAtPicker := len(imenu.history)
	drainFlashes(t, ictx)

	isr.onSel(item.Value, true)

	if flashes := drainFlashes(t, ictx); len(flashes) > 0 {
		t.Fatalf("option %q (%s) caused rejection flash: %v", item.Value, item.Label, flashes)
	}
	if isr.title != "Compression overrides for qwen:" || len(imenu.history) != depthAtPicker-1 || imenu.current == nil {
		t.Fatalf("after picking %q navigation did not pop back once to editor: title=%q histLen=%d (at picker %d)",
			item.Value, isr.title, len(imenu.history), depthAtPicker)
	}
	ov := icfg.ContextCompression.PerModel["qwen"]
	got := perModelFieldCanonicalGetters()[field](ov)
	wantVal := item.Value
	if item.Value == inheritClearValue {
		wantVal = ""
	}
	if got != wantVal {
		t.Errorf("field %s after picking %q (%s) canonical value = %q, want %q (ov=%+v)",
			field, item.Value, item.Label, got, wantVal, ov)
	}
}

type menuCallCounts struct {
	selectCalls int
	inputCalls  int
}

func TestPerModelInvalidInputStaysInPickerAndFlashes(t *testing.T) {
	for _, tc := range perModelInvalidCases() {
		t.Run(tc.name, func(t *testing.T) {
			runPerModelInvalidCase(t, tc)
		})
	}
}

type perModelInvalidCase struct {
	name      string
	field     string
	input     bool
	setup     func(*config.Config)
	value     string
	errSubstr string
}

func perModelInvalidCases() []perModelInvalidCase {
	return []perModelInvalidCase{
		{"max_tokens abc", "max_tokens", true, nil, "abc", "abc"},
		{"max_tokens negative", "max_tokens", true, nil, "-5", "max_tokens"},
		{"preserve_recent_turns 101", "preserve_recent_turns", true, nil, "101", "preserve_recent_turns"},
		{
			name:  "per-model soft above per-model hard",
			field: "thresholds.soft_percent",
			setup: func(c *config.Config) {
				c.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
					"qwen": {Thresholds: config.CompressionThresholdsConfig{SoftPercent: 50, HardPercent: 70}},
				}
			},
			value:     "80",
			errSubstr: "soft_percent",
		},
		{"trigger not 5% step 63", "thresholds.trigger_percent", false, nil, "63", "63"},
		{"hard below min 2", "thresholds.hard_percent", false, nil, "2", "2"},
	}
}

func runPerModelInvalidCase(t *testing.T, tc perModelInvalidCase) {
	t.Helper()
	cfg := cfgWithModel("qwen")
	if tc.setup != nil {
		tc.setup(cfg)
	}
	before := cfg.DeepCopy()
	menu, sr, ir, counts := newCountingPerModelMenu(t, cfg)

	menu.settingCompressionPerModelEdit("qwen")
	sr.onSel("enabled", true)
	if sr.current != inheritClearValue {
		t.Errorf("unset enabled current = %q, want inheritClearValue", sr.current)
	}
	sr.onSel("", false)

	openFieldViaEditor(t, menu, sr, "qwen", tc.field)
	selAtOpen, inpAtOpen, titleAtOpen := counts.selectCalls, counts.inputCalls, sr.title
	drainFlashes(t, menuCtx(menu))

	submitPerModelValue(sr, ir, tc.input, tc.value, true)
	assertRejectedInPlace(t, menu, sr, counts, tc, selAtOpen, inpAtOpen, titleAtOpen, before)

	submitPerModelValue(sr, ir, tc.input, "", false)
	if sr.title != "Compression overrides for qwen:" || len(menu.history) != 0 {
		t.Errorf("Escape after rejection did not return to editor: title=%q hist=%d", sr.title, len(menu.history))
	}
}

func assertRejectedInPlace(t *testing.T, menu *configMenu, sr *selectRecorder, counts *menuCallCounts, tc perModelInvalidCase, selAtOpen, inpAtOpen int, titleAtOpen string, before *config.Config) {
	t.Helper()
	flashes := drainFlashes(t, menuCtx(menu))
	joined := strings.Join(flashes, "\n")
	if len(flashes) == 0 || !strings.Contains(joined, tc.errSubstr) {
		t.Errorf("invalid %s=%q flashes = %q, want error containing %q", tc.field, tc.value, joined, tc.errSubstr)
	}
	if counts.selectCalls != selAtOpen || counts.inputCalls != inpAtOpen {
		t.Errorf("m.back() was called on invalid input: selectCalls %d->%d inputCalls %d->%d",
			selAtOpen, counts.selectCalls, inpAtOpen, counts.inputCalls)
	}
	if sr.title != titleAtOpen || len(menu.history) != 1 || menu.current == nil {
		t.Errorf("not still on same screen after invalid input: title=%q (want %q) hist=%d",
			sr.title, titleAtOpen, len(menu.history))
	}
	if !reflect.DeepEqual(menu.ctx.Config.ContextCompression.PerModel, before.ContextCompression.PerModel) {
		t.Errorf("cfg mutated on invalid input: got %+v, want %+v",
			menu.ctx.Config.ContextCompression.PerModel, before.ContextCompression.PerModel)
	}
}

func menuCtx(m *configMenu) *core.Context { return &m.ctx }

func submitPerModelValue(sr *selectRecorder, ir *inputRecorder, isInput bool, value string, ok bool) {
	if isInput {
		ir.onSub(value, ok)
		return
	}
	sr.onSel(value, ok)
}

func newCountingPerModelMenu(t *testing.T, cfg *config.Config) (*configMenu, *selectRecorder, *inputRecorder, *menuCallCounts) {
	t.Helper()
	ctx, sr, ir, _ := newMenuTestContext(t, cfg)
	counts := &menuCallCounts{}
	origSelect, origInput := ctx.SelectOptionFunc, ctx.ShowInputFunc
	ctx.SelectOptionFunc = func(title string, opts []tui.SelectorItem, cur string, cb func(string, bool)) {
		counts.selectCalls++
		origSelect(title, opts, cur, cb)
	}
	ctx.ShowInputFunc = func(prompt, cur string, cb func(string, bool)) {
		counts.inputCalls++
		origInput(prompt, cur, cb)
	}
	return newConfigMenu(*ctx), sr, ir, counts
}

func TestPerModelPrompts_ResolvedInheritValues(t *testing.T) {
	cases := []struct {
		name       string
		field      string
		global     func(*config.ContextCompressionConfig)
		wantPrompt string
		setVal     string
	}{
		{
			name: "max_tokens auto", field: "max_tokens",
			wantPrompt: "Max tokens for qwen (empty = inherit auto):", setVal: "16384",
		},
		{
			name: "max_tokens 65536", field: "max_tokens",
			global:     func(cc *config.ContextCompressionConfig) { cc.MaxTokens = 65536 },
			wantPrompt: "Max tokens for qwen (empty = inherit 65536):", setVal: "32768",
		},
		{
			name: "preserve default 2", field: "preserve_recent_turns",
			wantPrompt: "Preserve recent turns for qwen (empty = inherit 2):", setVal: "6",
		},
		{
			name: "preserve global 4", field: "preserve_recent_turns",
			global:     func(cc *config.ContextCompressionConfig) { cc.PreserveRecentTurns = 4 },
			wantPrompt: "Preserve recent turns for qwen (empty = inherit 4):", setVal: "8",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertPromptInheritValueAndClear(t, tc.field, tc.global, tc.wantPrompt, tc.setVal)
		})
	}
}

func assertPromptInheritValueAndClear(t *testing.T, field string, global func(*config.ContextCompressionConfig), wantPrompt, setVal string) {
	t.Helper()
	cfg, _, sr, ir, menu := newPerModelMenuHarness(t)
	if global != nil {
		global(&cfg.ContextCompression)
	}
	openFieldViaEditor(t, menu, sr, "qwen", field)
	if ir.prompt != wantPrompt || ir.current != "" {
		t.Fatalf("prompt = (%q, prefill %q), want (%q, prefill '')", ir.prompt, ir.current, wantPrompt)
	}
	get := perModelFieldCanonicalGetters()[field]

	ir.onSub(setVal, true)
	if got := get(cfg.ContextCompression.PerModel["qwen"]); got != setVal {
		t.Errorf("after submitting %q canonical field = %q, want %q", setVal, got, setVal)
	}
	if sr.title != "Compression overrides for qwen:" {
		t.Errorf("after valid input title = %q, want editor", sr.title)
	}

	sr.onSel(field, true)
	ir.onSub("", true)
	if got := get(cfg.ContextCompression.PerModel["qwen"]); got != "" {
		t.Errorf("after empty clear canonical field = %q, want '' (inherit)", got)
	}
}

func TestSettingCompressionPerModel_Summaries(t *testing.T) {
	cfg := &config.Config{
		Models: []config.ModelConfig{
			{ID: "alpha", ProviderID: "local", Model: "alpha"},
			{ID: "beta", ProviderID: "local", Model: "beta"},
			{ID: "gamma", ProviderID: "local", Model: "gamma"},
			{ID: "delta", ProviderID: "local", Model: "delta"},
			{ID: "ephemeral", ProviderID: "local", Model: "eph", Ephemeral: true},
		},
		ContextCompression: config.ContextCompressionConfig{
			Thresholds: config.CompressionThresholdsConfig{HardPercent: 95},
			PerModel: map[string]config.ModelCompressionOverride{
				"beta": {},
				"gamma": {
					Strategies: config.CompressionLayerStrategiesConfig{Soft: "hybrid"},
					CacheGate:  "off",
				},
				"delta": {
					Enabled:    boolPtr(true),
					MaxTokens:  8192,
					Thresholds: config.CompressionThresholdsConfig{SoftPercent: 40},
					CacheGate:  "off",
					Strategy:   "hybrid",
				},
			},
		},
	}
	ctx, sr, _, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)
	menu.settingCompressionPerModel()

	wantRows := map[string][2]string{
		"alpha": {"inherits global (hard 95%, soft micro)", "inherits global"},
		"beta":  {"inherits global (hard 95%, soft micro)", "inherits global"},
		"gamma": {"2 override(s): soft=hybrid, cache_gate=off", "2 override(s)"},
		"delta": {"5 override(s): enabled=on, strategy=hybrid, soft_pct=40% +2 more", "5 override(s)"},
	}
	if len(sr.options) != 4 {
		t.Fatalf("model picker options = %d, want 4 (ephemeral skipped)", len(sr.options))
	}
	for id, want := range wantRows {
		assertOptionHints(t, sr.options, id, want[0], want[1])
	}
}

func TestSettingCompressionPerModel_NoModelsPlaceholderBack(t *testing.T) {
	for _, okFlag := range []bool{false, true} {
		cfg := &config.Config{Models: []config.ModelConfig{{ID: "eph", Ephemeral: true}}}
		ctx, sr, _, _ := newMenuTestContext(t, cfg)
		menu := newConfigMenu(*ctx)
		menu.settingCompression()
		sr.onSel("per_model", true)
		if sr.title != "Per-model compression overrides — pick a model:" || len(sr.options) != 1 || sr.options[0].Label != "(no models configured)" {
			t.Fatalf("placeholder screen = %q %+v", sr.title, sr.options)
		}
		sr.onSel("", okFlag)
		if sr.title != "Compression:" {
			t.Errorf("after placeholder select/Esc (ok=%v) title = %q, want Compression:", okFlag, sr.title)
		}
	}
}

func TestApplyConfigSet_PerModelThresholdBoundariesAllFields(t *testing.T) {
	for _, field := range []string{"thresholds.soft_percent", "thresholds.trigger_percent", "thresholds.hard_percent"} {
		for _, val := range []string{"5", "100"} {
			cfg := cfgWithModel("qwen")
			ctx, _, _, _ := newMenuTestContext(t, cfg)
			key := "context_compression.per_model.qwen." + field
			if err := applyConfigSet(*ctx, key, val); err != nil {
				t.Fatalf("applyConfigSet(%s, %s) err = %v", key, val, err)
			}
			ov, ok := cfg.ContextCompression.PerModel["qwen"]
			if !ok || perModelFieldCanonicalGetters()[field](ov) != val {
				t.Errorf("applyConfigSet(%s, %s) => ov=%+v (ok=%v), want field %s", field, val, ov, ok, val)
			}
		}
	}
}

// newPerModelMenuHarness builds a fresh model + menu context with default globals.
func newPerModelMenuHarness(t *testing.T) (*config.Config, *core.Context, *selectRecorder, *inputRecorder, *configMenu) {
	t.Helper()
	cfg := cfgWithModel("qwen")
	ctx, sr, ir, _ := newMenuTestContext(t, cfg)
	menu := newConfigMenu(*ctx)
	return cfg, ctx, sr, ir, menu
}

// openFieldViaEditor navigates editor -> field picker/input through the real
// editor callback so m.open / m.history / m.back behave exactly as in production.
func openFieldViaEditor(t *testing.T, menu *configMenu, sr *selectRecorder, modelID, field string) {
	t.Helper()
	menu.settingCompressionPerModelEdit(modelID)
	before := len(menu.history)
	sr.onSel(field, true)
	if len(menu.history) != before+1 || menu.current == nil {
		t.Fatalf("opening field %s did not push history (len=%d, want %d)", field, len(menu.history), before+1)
	}
}

// canonical getter map: "" means unset (cleared/inherit), otherwise the stored value.
func perModelFieldCanonicalGetters() map[string]func(config.ModelCompressionOverride) string {
	return map[string]func(config.ModelCompressionOverride) string{
		"enabled": func(ov config.ModelCompressionOverride) string {
			if ov.Enabled == nil {
				return ""
			}
			return strconv.FormatBool(*ov.Enabled)
		},
		"strategy":        func(ov config.ModelCompressionOverride) string { return ov.Strategy },
		"strategies.soft": func(ov config.ModelCompressionOverride) string { return ov.Strategies.Soft },
		"strategies.hard": func(ov config.ModelCompressionOverride) string { return ov.Strategies.Hard },
		"thresholds.soft_percent": func(ov config.ModelCompressionOverride) string {
			return nonZeroIntText(ov.Thresholds.SoftPercent)
		},
		"thresholds.trigger_percent": func(ov config.ModelCompressionOverride) string {
			return nonZeroIntText(ov.Thresholds.TriggerPercent)
		},
		"thresholds.hard_percent": func(ov config.ModelCompressionOverride) string {
			return nonZeroIntText(ov.Thresholds.HardPercent)
		},
		"max_tokens":            func(ov config.ModelCompressionOverride) string { return nonZeroIntText(ov.MaxTokens) },
		"cache_gate":            func(ov config.ModelCompressionOverride) string { return ov.CacheGate },
		"preserve_recent_turns": func(ov config.ModelCompressionOverride) string { return nonZeroIntText(ov.PreserveRecentTurns) },
		"idle_summarize.trigger_percent": func(ov config.ModelCompressionOverride) string {
			return optIntText(ov.IdleSummarize.TriggerPercent)
		},
		"idle_summarize.delay_seconds": func(ov config.ModelCompressionOverride) string {
			return optIntText(ov.IdleSummarize.DelaySeconds)
		},
	}
}
