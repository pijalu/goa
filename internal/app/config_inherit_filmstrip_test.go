// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"github.com/pijalu/goa/internal/testenv"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tui"
)

// inhScreen is a point-in-time selector snapshot taken on the commandLoop.
type inhScreen struct {
	frame    tui.AgentFrame
	items    []tui.SelectorItem
	selected string
	selOpen  bool
}

func snapshotInhScreenLocked(sc *uiScenario) inhScreen {
	st := inhScreen{frame: sc.engine.AgentFrame()}
	if sel := sc.engine.ActiveSelector(); sel != nil {
		st.selOpen = true
		st.items = sel.Items()
		st.selected = sel.SelectedValue()
	}
	return st
}

// inhSendKey routes a key through SendKey on the commandLoop. When RunLoops is
// active, handleKey must run on the sole owner goroutine (commandLoop); SendKey's
// nested RenderNow -> ApplySync runs inline on that same goroutine.
func inhSendKey(sc *uiScenario, key string) {
	sc.engine.ApplySync(func() { sc.engine.SendKey(key) })
}

func inhTypeFilter(sc *uiScenario, filter string) {
	for _, r := range filter {
		inhSendKey(sc, string(r))
	}
}

// inhWaitScreen polls on the commandLoop until cond returns true. cond itself
// runs inside ApplySync so it may read both st.frame/st.items and live config
// fields mutated by menu callbacks (which also run via commandLoop Apply).
func inhWaitScreen(t *testing.T, sc *uiScenario, what string, cond func(inhScreen) bool) inhScreen {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var st inhScreen
	for time.Now().Before(deadline) {
		var ok bool
		sc.engine.ApplySync(func() {
			st = snapshotInhScreenLocked(sc)
			ok = cond(st)
		})
		if ok {
			return st
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s\n%s", what, st.frame.Dump())
	return st
}

func inhTitleVisible(st inhScreen, title string) bool {
	return st.selOpen && frameContains(st.frame, title)
}

func inhItemByLabel(items []tui.SelectorItem, label string) (tui.SelectorItem, bool) {
	for _, it := range items {
		if it.Label == label {
			return it, true
		}
	}
	return tui.SelectorItem{}, false
}

func inhItemByValue(items []tui.SelectorItem, value string) (tui.SelectorItem, bool) {
	for _, it := range items {
		if it.Value == value {
			return it, true
		}
	}
	return tui.SelectorItem{}, false
}

func inhHighlightedLine(frame tui.AgentFrame) string {
	for _, line := range frame.Visible {
		if strings.Contains(line, "› ") {
			return line
		}
	}
	return ""
}

func startConfigCommandOnLoop(t *testing.T, sc *uiScenario, ctx core.Context) {
	t.Helper()
	if ctx.SkillRegistry == nil {
		ctx.SkillRegistry = skills.NewSkillRegistry(nil)
	}
	sc.engine.ApplySync(func() {
		if sc.engine.ActiveSelector() != nil {
			sc.engine.SendKey(tui.KeyEscape)
		}
	})
	var runErr error
	sc.engine.ApplySync(func() { runErr = (&commands.ConfigCommand{}).Run(ctx, nil) })
	if runErr != nil {
		t.Fatalf("ConfigCommand.Run: %v", runErr)
	}
}

func inhLineWithLine(lines []string, substr string) string {
	for _, line := range lines {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

// inhStepToLabel steps KeyDown until the highlighted ("› ") row renders label
// followed by a space boundary. Matches display text (not Value), so it works
// both with non-empty sentinel values and with a regressed Value "" on (inherit).
func inhStepToLabel(sc *uiScenario, label string, maxSteps int) (inhScreen, bool) {
	st := snapshotInhScreenViaSync(sc)
	needle := label + " "
	for i := 0; i <= maxSteps; i++ {
		if strings.Contains(inhHighlightedLine(st.frame), needle) {
			return st, true
		}
		inhSendKey(sc, tui.KeyDown)
		st = snapshotInhScreenViaSync(sc)
	}
	return st, false
}

func snapshotInhScreenViaSync(sc *uiScenario) inhScreen {
	var st inhScreen
	sc.engine.ApplySync(func() { st = snapshotInhScreenLocked(sc) })
	return st
}

func inhClearFilter(sc *uiScenario, filter string) {
	for range []rune(filter) {
		inhSendKey(sc, tui.KeyBackspace)
	}
}

// inhFocusRow highlights the row with the given visible Label using a search
// filter (falling back to unfiltered navigation if the filter did not match).
// Never invokes callbacks directly — only SendKey on the engine.
func inhFocusRow(t *testing.T, sc *uiScenario, label, filter string) inhScreen {
	t.Helper()
	if filter != "" {
		inhTypeFilter(sc, filter)
	}
	st := snapshotInhScreenViaSync(sc)
	maxSteps := len(st.items) + 2
	if st2, ok := inhStepToLabel(sc, label, maxSteps); ok {
		return st2
	}
	inhClearFilter(sc, filter)
	if st2, ok := inhStepToLabel(sc, label, maxSteps); ok {
		return st2
	}
	t.Fatalf("could not highlight row %q (filter %q)\n%s", label, filter, st.frame.Dump())
	return st
}

// inhPickRow highlights label, optionally captures the pre-Enter picker frame to
// film and runs extra frame/item assertions, then presses Enter through the real
// selector channel (production delivery decides ok=true vs ok=false).
func inhPickRow(t *testing.T, sc *uiScenario, film *tui.Filmstrip, filmLabel, label, filter string, check func(inhScreen)) inhScreen {
	t.Helper()
	st := inhFocusRow(t, sc, label, filter)
	if film != nil && filmLabel != "" {
		film.Capture(filmLabel, st.frame, "")
	}
	if check != nil {
		check(st)
	}
	inhSendKey(sc, tui.KeyEnter)
	return st
}

// inhRevealValue moves the highlight on an unfiltered editor so the item with
// the given Value is inside the rendered viewport, returning its visible line.
func inhRevealValue(t *testing.T, sc *uiScenario, value, label string) (tui.AgentFrame, string) {
	t.Helper()
	maxSteps := 0
	sc.engine.ApplySync(func() {
		if sel := sc.engine.ActiveSelector(); sel != nil {
			maxSteps = len(sel.Items()) + 2
		}
	})
	for i := 0; i <= maxSteps; i++ {
		st := snapshotInhScreenViaSync(sc)
		if st.selected == value {
			line := inhLineWithLine(st.frame.Visible, label)
			if line != "" {
				return st.frame, line
			}
		}
		inhSendKey(sc, tui.KeyDown)
	}
	t.Fatalf("item value %q (label %q) not visible on selector\n%s", value, label, snapshotInhScreenViaSync(sc).frame.Dump())
	return tui.AgentFrame{}, ""
}

func inhAssertLineWidth(t *testing.T, frame tui.AgentFrame, w int) {
	t.Helper()
	for _, line := range frame.Visible {
		if got := ansi.Width(line); got > w {
			t.Errorf("visible line width %d exceeds terminal width %d: %q", got, w, line)
		}
	}
}

// --- Per-model compression inherit hints + clear/persist/reload (widths 80..140) ---

func TestConfigCompressionPerModelInheritHints_Filmstrip(t *testing.T) {
	for _, w := range []int{80, 100, 120, 140} {
		t.Run(fmt.Sprintf("width-%d", w), func(t *testing.T) {
			runCompressionInheritFilmstripAtWidth(t, w)
		})
	}
}

func setupCompressionInheritSeed(t *testing.T, sc *uiScenario) *config.Config {
	t.Helper()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("GOA_HOME", homeDir)
	testenv.Home(t, homeDir)

	loader := config.NewCascadeLoader(projectDir, "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("initial loader.Load: %v", err)
	}

	// Non-trivial globals: strategy ("selective") deliberately distinct from
	// strategies.hard ("hybrid") so fallback-order mistakes are caught.
	cfg.ContextCompression.Thresholds.SoftPercent = 60
	cfg.ContextCompression.Thresholds.HardPercent = 95
	cfg.ContextCompression.Strategy = "selective"
	cfg.ContextCompression.Strategies.Hard = "hybrid"
	cfg.ContextCompression.Strategies.Soft = "micro"
	cfg.ContextCompression.MaxTokens = 65536
	cfg.ContextCompression.CacheGate = "on"
	cfg.ContextCompression.PerModel = map[string]config.ModelCompressionOverride{
		"qwen": {CacheGate: "off"},
	}
	cfg.Models = append(cfg.Models,
		config.ModelConfig{ID: "qwen", ProviderID: "local", Model: "qwen-wire"},
		config.ModelConfig{ID: "qwen-plain", ProviderID: "local", Model: "qwen-plain-wire"},
	)
	if err := cfg.Validate(); err != nil {
		t.Fatalf("seed config invalid: %v", err)
	}
	if err := loader.Save(cfg); err != nil {
		t.Fatalf("persist seed config to home: %v", err)
	}

	// Reload through the full cascade so the session edits exactly what boots.
	freshLoader := config.NewCascadeLoader(projectDir, "", nil)
	freshLoader.SetDiagnosticSink(func(config.Diagnostic) {})
	reloaded, err := freshLoader.Load()
	if err != nil {
		t.Fatalf("reload seeded config: %v", err)
	}
	if reloaded.ContextCompression.Thresholds.SoftPercent != 60 || reloaded.ContextCompression.PerModel["qwen"].CacheGate != "off" {
		t.Fatalf("seeded globals/override did not survive home persist+reload: soft=%d cache_gate=%q",
			reloaded.ContextCompression.Thresholds.SoftPercent, reloaded.ContextCompression.PerModel["qwen"].CacheGate)
	}
	sc.app.subs.cfg = reloaded
	sc.app.subs.loader = freshLoader
	sc.app.subs.projectDir = projectDir
	return reloaded
}

func runCompressionInheritFilmstripAtWidth(t *testing.T, w int) {
	sc := newUIScenario(t, w, 40)
	cfg := setupCompressionInheritSeed(t, sc)
	// Production Actor loops so the REAL deliverSelectorEmits goroutine delivers
	// callbacks via app.apply on commandLoop (never inline on a test goroutine).
	sc.engine.RunLoops()

	ctx := coreContextForCommand(sc.app.subs, sc.app)
	startConfigCommandOnLoop(t, sc, ctx)

	film := sc.filmstrip()
	st := inhWaitScreen(t, sc, "Settings:", func(s inhScreen) bool { return inhTitleVisible(s, "Settings:") })
	film.Capture(fmt.Sprintf("w%d/01-settings", w), st.frame, "")

	// Direct path: Settings: -> Compression -> Per-model overrides (NO Advanced).
	inhPickRow(t, sc, film, "", "Compression", "Compression", nil)
	st = inhWaitScreen(t, sc, "Compression:", func(s inhScreen) bool { return inhTitleVisible(s, "Compression:") })
	film.Capture(fmt.Sprintf("w%d/02-compression-menu", w), st.frame, "")

	inhPickRow(t, sc, film, "", "Per-model overrides", "Per-model overrides", nil)
	st = inhWaitScreen(t, sc, "model picker", func(s inhScreen) bool {
		return inhTitleVisible(s, "Per-model compression overrides")
	})
	assertPerModelSummaryRows(t, st)
	film.Capture(fmt.Sprintf("w%d/03-model-picker", w), st.frame, "")

	inhPickRow(t, sc, film, "", "qwen", "qwen", nil)
	st = inhWaitScreen(t, sc, "Compression overrides for qwen:", func(s inhScreen) bool {
		return inhTitleVisible(s, "Compression overrides for qwen:")
	})
	assertPerModelEditorHintsAtWidth(t, sc, w, cfg, st)
	film.Capture(fmt.Sprintf("w%d/04-per-model-editor-inherit", w), st.frame, "")

	runPerModelSoftClearCycle(t, sc, w, cfg, film)
	runPerModelCacheGateClearCycle(t, sc, w, cfg, film)

	st = inhWaitScreen(t, sc, "final editor state", func(s inhScreen) bool {
		return inhTitleVisible(s, "Compression overrides for qwen:")
	})
	inhAssertLineWidth(t, st.frame, w)
	t.Logf("final AgentFrame.Dump() (width %d):\n%s", w, st.frame.Dump())
	t.Logf("\nfilmstrip (width %d):\n%s", w, film.Render())
}

type perModelExpectedRow struct {
	value   string
	label   string
	hintVal string // "" for explicit overrides (use wantDesc instead)
	wantDsc string
}

func perModelExpectedEditorRows(cfg *config.Config) []perModelExpectedRow {
	eff := cfg.EffectiveCompressionForModel("qwen")
	trig := eff.TriggerPercent
	if eff.LegacyThresholdPercent > 0 {
		trig = eff.LegacyThresholdPercent
	}
	trigText := "off"
	if trig > 0 {
		trigText = fmt.Sprintf("%d%%", trig)
	}
	delayText := "off"
	if eff.IdleDelaySeconds != 0 {
		delayText = fmt.Sprintf("%ds", eff.IdleDelaySeconds)
	}
	return []perModelExpectedRow{
		{value: "enabled", label: "Enabled", hintVal: "on"},
		{value: "strategy", label: "Legacy strategy (hard)", hintVal: "hybrid"},
		{value: "strategies.soft", label: "Soft strategy", hintVal: "micro"},
		{value: "strategies.hard", label: "Hard strategy", hintVal: "hybrid"},
		{value: "thresholds.soft_percent", label: "Soft threshold", hintVal: "60%"},
		{value: "thresholds.trigger_percent", label: "Trigger % (legacy)", hintVal: trigText},
		{value: "thresholds.hard_percent", label: "Hard ceiling", hintVal: "95%"},
		{value: "max_tokens", label: "Max tokens", hintVal: "65536"},
		{value: "cache_gate", label: "Cache gate", wantDsc: "off"}, // explicit override only
		{value: "preserve_recent_turns", label: "Preserve recent turns", hintVal: fmt.Sprintf("%d", eff.PreserveRecentTurns)},
		{value: "idle_summarize.trigger_percent", label: "Idle summarize: minimum context %", hintVal: fmt.Sprintf("%d%%", eff.IdleTriggerPercent)},
		{value: "idle_summarize.delay_seconds", label: "Idle summarize: delay seconds", hintVal: delayText},
	}
}

func assertPerModelSummaryRows(t *testing.T, st inhScreen) {
	t.Helper()
	qwen, ok := inhItemByValue(st.items, "qwen")
	if !ok {
		t.Fatalf("model picker missing qwen: %+v", st.items)
	}
	if strings.Contains(qwen.Description, "inherits global") {
		t.Errorf("overridden qwen summary must not say inherits global: %q", qwen.Description)
	}
	if !strings.Contains(qwen.Description, "override") {
		t.Errorf("overridden qwen summary must report override count: %q", qwen.Description)
	}
	plain, ok := inhItemByValue(st.items, "qwen-plain")
	if !ok {
		t.Fatalf("model picker missing qwen-plain: %+v", st.items)
	}
	if !strings.Contains(plain.Description, "inherits global") {
		t.Errorf("unoverridden model summary = %q, want inherits global", plain.Description)
	}
}

func assertPerModelEditorHintsAtWidth(t *testing.T, sc *uiScenario, w int, cfg *config.Config, st inhScreen) {
	t.Helper()
	for _, want := range perModelExpectedEditorRows(cfg) {
		it, ok := inhItemByValue(st.items, want.value)
		if !ok {
			t.Fatalf("editor missing row value %q", want.value)
		}
		assertOnePerModelEditorRow(t, sc, w, it, want)
	}
}

func assertOnePerModelEditorRow(t *testing.T, sc *uiScenario, w int, it tui.SelectorItem, want perModelExpectedRow) {
	t.Helper()
	wantDesc, wantCompact := want.wantDsc, ""
	if want.hintVal != "" {
		wantDesc, wantCompact = want.hintVal+" (inherit)", want.hintVal
	}
	if it.Description != wantDesc || it.CompactDescription != wantCompact {
		t.Errorf("width %d %s item hints = (%q, %q), want (%q, %q)", w, want.value, it.Description, it.CompactDescription, wantDesc, wantCompact)
	}
	// Verify on the real rendered frame by revealing the row in the viewport.
	frame, line := inhRevealValue(t, sc, want.value, want.label)
	inhAssertLineWidth(t, frame, w)
	if !strings.Contains(line, want.label) {
		t.Errorf("width %d label %q mangled/truncated in line %q", w, want.label, line)
	}
	if want.hintVal != "" && !strings.Contains(line, wantDesc) {
		t.Errorf("width %d rendered line for %s = %q, want full %q visible", w, want.value, line, wantDesc)
	}
	if want.hintVal == "" && strings.Contains(line, "inherit") {
		t.Errorf("width %d explicit cache_gate override line must not contain inherit: %q", w, line)
	}
}

func assertSoftPickerState(t *testing.T, st inhScreen, wantInheritDesc string, wantCheckOnInherit bool, film *tui.Filmstrip, filmLabel string) {
	t.Helper()
	if len(st.items) == 0 || st.items[0].Label != "inherit (clear)" {
		t.Fatalf("soft picker first item = %+v, want inherit (clear) first", st.items)
	}
	inv := st.items[0]
	if inv.Value == "" {
		t.Errorf("inherit (clear) Value is empty — production deliverSelectorEmits would treat it as cancel")
	}
	if inv.Description != wantInheritDesc || inv.CompactDescription != wantInheritDesc {
		t.Errorf("inherit (clear) hints = (%q, %q), want both %q", inv.Description, inv.CompactDescription, wantInheritDesc)
	}
	if _, bad := inhItemByLabel(st.items, "0% (disabled)"); bad {
		t.Errorf("per-model percent picker must not offer bogus '0%% (disabled)' that sets inherit: %+v", st.items)
	}
	assertSoftPickerCheckmarks(t, st, wantCheckOnInherit)
	if film != nil {
		film.Capture(filmLabel, st.frame, "")
	}
}

func assertSoftPickerCheckmarks(t *testing.T, st inhScreen, wantOnInherit bool) {
	t.Helper()
	hl := inhHighlightedLine(st.frame)
	if wantOnInherit {
		if !strings.Contains(hl, "inherit (clear)") || !strings.Contains(hl, "✓") {
			t.Errorf("unset field must highlight inherit (clear) with ✓; highlighted=%q\n%s", hl, st.frame.Dump())
		}
		return
	}
	// Overridden at 45%: selector centers on current=45 so 45% is highlighted with ✓
	// and inherit (clear) may be scrolled above the 8-row window.
	if !strings.Contains(hl, "45%") || !strings.Contains(hl, "✓") {
		t.Errorf("overridden soft picker must highlight 45%% with ✓; highlighted=%q\n%s", hl, st.frame.Dump())
	}
	if invLine := inhLineWithLine(st.frame.Visible, "inherit (clear)"); strings.Contains(invLine, "✓") {
		t.Errorf("inherit (clear) must not carry ✓ while 45%% override active: %q", invLine)
	}
}

func runPerModelSoftClearCycle(t *testing.T, sc *uiScenario, w int, cfg *config.Config, film *tui.Filmstrip) {
	// 1. Initially soft_percent is inherited: open picker, verify inherit: 60% + ✓.
	inhPickRow(t, sc, nil, "", "Soft threshold", "Soft threshold", nil)
	st := inhWaitScreen(t, sc, "Soft threshold picker", func(s inhScreen) bool {
		return inhTitleVisible(s, "Soft threshold for qwen:")
	})
	assertSoftPickerState(t, st, "inherit: 60%", true, film, fmt.Sprintf("w%d/05-soft-picker-inherited", w))

	// 2. Pick 45% through real ShowSelector + deliverSelectorEmits.
	inhPickRow(t, sc, film, fmt.Sprintf("w%d/06-soft-45-focused", w), "45%", "45%", nil)
	st = inhWaitScreen(t, sc, "editor after setting 45", func(s inhScreen) bool {
		ov := cfg.ContextCompression.PerModel["qwen"]
		return inhTitleVisible(s, "Compression overrides for qwen:") && ov.Thresholds.SoftPercent == 45
	})
	assertSoftEditorOverrideRow(t, st, "45%")

	reloaded := reloadCompressionFilmstripConfig(t)
	if got := reloaded.ContextCompression.PerModel["qwen"].Thresholds.SoftPercent; got != 45 {
		t.Fatalf("persisted reloaded soft_percent = %d, want 45", got)
	}
	if got := reloaded.ContextCompression.PerModel["qwen"].CacheGate; got != "off" {
		t.Fatalf("persisted cache_gate clobbered by soft_percent set: %q, want off", got)
	}
	film.Capture(fmt.Sprintf("w%d/07-soft-overridden-45-editor", w), st.frame, "")

	// 3. Re-open overridden picker: inherit (clear) must still name 60% (global),
	// NOT echo 45%, and carry no ✓.
	inhPickRow(t, sc, nil, "", "Soft threshold", "Soft threshold", nil)
	st = inhWaitScreen(t, sc, "reopened Soft threshold picker", func(s inhScreen) bool {
		return inhTitleVisible(s, "Soft threshold for qwen:")
	})
	assertSoftPickerState(t, st, "inherit: 60%", false, film, fmt.Sprintf("w%d/08-soft-picker-overridden-inherit60", w))

	// 4. Pick inherit (clear) through real selector -> clears in memory + home file.
	inhPickRow(t, sc, nil, "", "inherit (clear)", "inherit (clear)", nil)
	st = inhWaitScreen(t, sc, "editor after soft inherit clear", func(s inhScreen) bool {
		ov := cfg.ContextCompression.PerModel["qwen"]
		return inhTitleVisible(s, "Compression overrides for qwen:") && ov.Thresholds.SoftPercent == 0
	})
	assertSoftEditorOverrideRow(t, st, "60% (inherit)")

	reloaded = reloadCompressionFilmstripConfig(t)
	if got := reloaded.ContextCompression.PerModel["qwen"].Thresholds.SoftPercent; got != 0 {
		t.Fatalf("reloaded soft_percent after clear = %d, want 0 (inherit)", got)
	}
	if got := reloaded.EffectiveCompressionForModel("qwen").SoftPercent; got != 60 {
		t.Fatalf("reloaded effective soft_percent after clear = %d, want inherited 60", got)
	}
	if got := reloaded.ContextCompression.PerModel["qwen"].CacheGate; got != "off" {
		t.Fatalf("clearing soft_percent clobbered cache_gate override on disk: %q", got)
	}
	film.Capture(fmt.Sprintf("w%d/09-soft-cleared-back-to-60", w), st.frame, "")
}

func assertSoftEditorOverrideRow(t *testing.T, st inhScreen, wantDesc string) {
	t.Helper()
	it, ok := inhItemByValue(st.items, "thresholds.soft_percent")
	if !ok {
		t.Fatalf("editor missing soft threshold row")
	}
	if it.Description != wantDesc || strings.Contains(it.Description, "inherit") != strings.Contains(wantDesc, "inherit") {
		t.Errorf("Soft threshold row Description = %q, want %q", it.Description, wantDesc)
	}
}

func runPerModelCacheGateClearCycle(t *testing.T, sc *uiScenario, w int, cfg *config.Config, film *tui.Filmstrip) {
	// Open Cache gate picker while override is "off" (global is "on"):
	// inherit (clear) must advertise global "on", not the current "off" override.
	inhPickRow(t, sc, nil, "", "Cache gate", "Cache gate", nil)
	st := inhWaitScreen(t, sc, "Cache gate picker", func(s inhScreen) bool {
		return inhTitleVisible(s, "Cache gate for qwen:")
	})
	if len(st.items) == 0 || st.items[0].Label != "inherit (clear)" {
		t.Fatalf("cache gate picker missing inherit (clear) first row: %+v", st.items)
	}
	if got := st.items[0].Description; got != "inherit: on" {
		t.Errorf("overridden cache_gate inherit (clear) Description = %q, want %q (global on, not override off)", got, "inherit: on")
	}
	inheritLine := inhLineWithLine(st.frame.Visible, "inherit (clear)")
	if strings.Contains(inheritLine, "✓") {
		t.Errorf("inherit (clear) must not have ✓ while cache_gate=off override is active: %q", inheritLine)
	}
	film.Capture(fmt.Sprintf("w%d/10-cache-gate-picker-inherit-on", w), st.frame, "")

	inhPickRow(t, sc, film, fmt.Sprintf("w%d/11-cache-gate-inherit-focused", w), "inherit (clear)", "inherit (clear)", nil)
	st = inhWaitScreen(t, sc, "editor after cache_gate inherit clear", func(s inhScreen) bool {
		ov := cfg.ContextCompression.PerModel["qwen"]
		return inhTitleVisible(s, "Compression overrides for qwen:") && ov.CacheGate == ""
	})
	cg, _ := inhItemByValue(st.items, "cache_gate")
	if cg.Description != "on (inherit)" {
		t.Errorf("Cache gate row after clear Description = %q, want %q", cg.Description, "on (inherit)")
	}
	reloaded := reloadCompressionFilmstripConfig(t)
	if got := reloaded.ContextCompression.PerModel["qwen"].CacheGate; got != "" {
		t.Fatalf("reloaded cache_gate after clear = %q, want cleared (inherit)", got)
	}
	if got := reloaded.EffectiveCompressionForModel("qwen").CacheGate; got != "on" {
		t.Fatalf("reloaded effective cache_gate after clear = %q, want inherited on", got)
	}
	// Confirm full editor shows both cleared rows inheriting and fits width.
	_, cgLine := inhRevealValue(t, sc, "cache_gate", "Cache gate")
	if !strings.Contains(cgLine, "on (inherit)") {
		t.Errorf("rendered Cache gate line after clear = %q, want on (inherit)", cgLine)
	}
	st = snapshotInhScreenViaSync(sc)
	_, softLine := inhRevealValue(t, sc, "thresholds.soft_percent", "Soft threshold")
	if !strings.Contains(softLine, "60% (inherit)") {
		t.Errorf("rendered Soft threshold line after clear = %q, want 60%% (inherit)", softLine)
	}
	film.Capture(fmt.Sprintf("w%d/12-both-overrides-cleared-editor", w), st.frame, "")
}

// --- Teams member (inherit) clear via real ShowSelector + deliverSelectorEmits ---

func TestTeamMemberInheritClear_Filmstrip(t *testing.T) {
	t.Run("production-deliverSelectorEmits", func(t *testing.T) {
		runTeamMemberInheritClearProduction(t)
	})
	t.Run("selector-pump-semantics", func(t *testing.T) {
		runTeamMemberInheritClearPump(t)
	})
}

type teamInheritEnv struct {
	sc        *uiScenario
	cfg       *config.Config
	ctx       core.Context
	wantThink string // pool ThinkingLevel inherited value once override cleared
}

func seedTeamInheritEnv(t *testing.T, sc *uiScenario, production bool) *teamInheritEnv {
	t.Helper()
	homeDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("GOA_HOME", homeDir)
	testenv.Home(t, homeDir)

	loader := config.NewCascadeLoader(projectDir, "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	cfg, err := loader.Load()
	if err != nil {
		t.Fatalf("loader.Load: %v", err)
	}
	cfg.ThinkingLevels.Companion = "low"
	cfg.ThinkingLevels.Default = "high"
	cfg.Models = append(cfg.Models,
		config.ModelConfig{ID: "qwen-local", ProviderID: "local", Model: "qwen-local-wire"},
		config.ModelConfig{ID: "gemma-local", ProviderID: "local", Model: "gemma-local-wire"},
	)
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"qa-pair": {
			Main:      &config.TeamMember{Model: "qwen-local", ThinkingLevel: "medium"},
			Companion: &config.TeamMember{Model: "gemma-local", Mode: "code", ThinkingLevel: "minimal"},
		},
	}
	if err := loader.SaveHomeFieldValue([]string{"teams"}, cfg.Teams); err != nil {
		t.Fatalf("persist initial teams seed: %v", err)
	}
	if err := loader.SaveHomeProvidersAndModels(cfg); err != nil {
		t.Fatalf("persist initial models seed: %v", err)
	}

	sc.app.subs.cfg = cfg
	sc.app.subs.loader = loader
	sc.app.subs.projectDir = projectDir

	var ctx core.Context
	if production {
		// Keep wireInteractiveCallbacks' REAL SelectOptionFunc (ShowSelector +
		// deliverSelectorEmits -> app.apply on commandLoop); start Actor loops
		// so callbacks never execute inline on the delivery goroutine.
		sc.engine.RunLoops()
		ctx = coreContextForCommand(sc.app.subs, sc.app)
	} else {
		// Deterministic single-goroutine pump matching deliverSelectorEmits'
		// onSelected(selected, selected != "") production semantics (bugs.md).
		ctx = coreContextForCommand(sc.app.subs, nil)
	}

	def := cfg.Teams.Definitions["qa-pair"]
	rms, err := def.ResolvedMembers()
	if err != nil || len(rms) < 2 {
		t.Fatalf("ResolvedMembers: %v (%d)", err, len(rms))
	}
	var compRM config.ResolvedMember
	for _, rm := range rms {
		if rm.Name == "companion" {
			compRM = rm
		}
	}
	compRM.Member.ThinkingLevel = ""
	wantThink := cfg.TeamMemberEffectiveThinking(def, compRM)
	if wantThink == "" || wantThink == "minimal" {
		t.Fatalf("test seed must have non-empty inherited thinking distinct from minimal override, got %q", wantThink)
	}
	return &teamInheritEnv{sc: sc, cfg: cfg, ctx: ctx, wantThink: wantThink}
}

func (e *teamInheritEnv) reloadCompanion(t *testing.T) config.TeamMember {
	t.Helper()
	loader := config.NewCascadeLoader(t.TempDir(), "", nil)
	loader.SetDiagnosticSink(func(config.Diagnostic) {})
	reloaded, err := loader.Load()
	if err != nil {
		t.Fatalf("reload persisted team config: %v", err)
	}
	def, ok := reloaded.Teams.Definitions["qa-pair"]
	if !ok || def.Companion == nil {
		t.Fatalf("reloaded config missing qa-pair.companion: %+v", reloaded.Teams.Definitions)
	}
	return *def.Companion
}

func runTeamMemberInheritClearProduction(t *testing.T) {
	sc := newUIScenario(t, 100, 40)
	env := seedTeamInheritEnv(t, sc, true)
	startConfigCommandOnLoop(t, sc, env.ctx)
	film := sc.filmstrip()

	openCompanionDetailFromRoot(t, sc, film)
	captureCompanionState(t, sc, env, film, 0, "teams/02-member-detail-overridden")
	runTeamModeClearLegProduction(t, sc, env, film)
	runTeamThinkingClearLegProduction(t, sc, env, film)

	st := snapshotInhScreenViaSync(sc)
	t.Logf("teams final AgentFrame.Dump():\n%s", st.frame.Dump())
	t.Logf("\nteams production deliverSelectorEmits filmstrip:\n%s", film.Render())
}

func runTeamModeClearLegProduction(t *testing.T, sc *uiScenario, env *teamInheritEnv, film *tui.Filmstrip) {
	// Mode picker: (inherit) non-empty sentinel + real inherited hint; no ✓ yet.
	openMemberFieldPicker(t, sc, film, "Mode", "Member mode:", "teams/03-mode-picker-override-active")
	assertMemberInheritOption(t, snapshotInhScreenViaSync(sc), "inherit: all pool tools", false)

	// Escape delivers ok=false via deliverSelectorEmits and preserves Mode.
	// MG1 fix: Member mode: was opened from member detail via m.open, so one Esc
	// must land on its exact opener (Edit qa-pair.companion:), never skipping
	// member detail straight to Edit team qa-pair: via a stale history entry.
	expectModePickerEscapeToMemberDetail(t, sc, env, "mode picker before clear", "code")
	escapeMemberDetailToTeamDetail(t, sc, "mode picker before clear")

	// Re-open member detail -> Mode -> (inherit) via Enter (SendKey).
	openMemberFieldPickerFromTeamDetail(t, sc, film)
	openMemberFieldPicker(t, sc, film, "Mode", "Member mode:", "teams/05-mode-picker-before-clear")
	pickMemberInheritRow(t, sc, film, "teams/06-mode-inherit-focused")

	inhWaitScreen(t, sc, "member detail after Mode clear", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:") && memberCompanionMode(env.cfg) == ""
	})
	captureCompanionState(t, sc, env, film, 1, "teams/07-member-detail-mode-inherited")
	if got := env.reloadCompanion(t); got.Mode != "" || got.ThinkingLevel != "minimal" {
		t.Fatalf("reloaded companion after Mode clear = %+v, want Mode='' ThinkingLevel='minimal'", got)
	}

	// Reopen Mode picker while inherited: (inherit) must now render ✓.
	openMemberFieldPicker(t, sc, film, "Mode", "Member mode:", "teams/08-mode-picker-check-on-inherit")
	assertMemberInheritOption(t, snapshotInhScreenViaSync(sc), "inherit: all pool tools", true)
	expectModePickerEscapeToMemberDetail(t, sc, env, "mode picker after clear", "")
	escapeMemberDetailToTeamDetail(t, sc, "mode picker after clear")
	openMemberFieldPickerFromTeamDetail(t, sc, film)
}

func expectModePickerEscapeToMemberDetail(t *testing.T, sc *uiScenario, env *teamInheritEnv, what, wantMode string) {
	t.Helper()
	inhSendKey(sc, tui.KeyEscape)
	inhWaitScreen(t, sc, what+": back on member detail after Escape", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:") && memberCompanionMode(env.cfg) == wantMode
	})
	if got := env.reloadCompanion(t).Mode; got != wantMode {
		t.Fatalf("%s: Escape changed persisted companion Mode to %q, want %q", what, got, wantMode)
	}
}

func escapeMemberDetailToTeamDetail(t *testing.T, sc *uiScenario, what string) {
	t.Helper()
	// Member detail's exact parent is the members list (pushed by m.open in MG1),
	// and the members list's parent is team detail — one page per Escape.
	inhSendKey(sc, tui.KeyEscape)
	inhWaitScreen(t, sc, what+": back on members list after member-detail Escape", func(s inhScreen) bool {
		return inhTitleVisible(s, "Members of qa-pair:")
	})
	inhSendKey(sc, tui.KeyEscape)
	inhWaitScreen(t, sc, what+": back on team detail after members-list Escape", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit team qa-pair:")
	})
}

func runTeamThinkingClearLegProduction(t *testing.T, sc *uiScenario, env *teamInheritEnv, film *tui.Filmstrip) {
	openMemberFieldPicker(t, sc, film, "Thinking level", "Member thinking level:", "teams/09-thinking-picker-override-active")
	assertMemberInheritOption(t, snapshotInhScreenViaSync(sc), "inherit: "+env.wantThink, false)
	pickMemberInheritRow(t, sc, film, "teams/10-thinking-inherit-focused")

	inhWaitScreen(t, sc, "member detail after Thinking clear", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:") && memberCompanionThinking(env.cfg) == ""
	})
	st := captureCompanionState(t, sc, env, film, 2, "teams/11-member-detail-both-inherited")

	reloaded := env.reloadCompanion(t)
	if reloaded.Mode != "" || reloaded.ThinkingLevel != "" {
		t.Fatalf("reloaded companion overrides after both clears = %+v, want both empty", reloaded)
	}
	if reloaded.Model != "gemma-local" {
		t.Fatalf("Model clobbered by clears: %q, want gemma-local", reloaded.Model)
	}
	assertMemberDetailRowHint(t, st, "Model", "gemma-local", "")
}

func memberCompanionMode(cfg *config.Config) string {
	return cfg.Teams.Definitions["qa-pair"].Companion.Mode
}

func memberCompanionThinking(cfg *config.Config) string {
	return cfg.Teams.Definitions["qa-pair"].Companion.ThinkingLevel
}

func openCompanionDetailFromRoot(t *testing.T, sc *uiScenario, film *tui.Filmstrip) {
	inhWaitScreen(t, sc, "Settings:", func(s inhScreen) bool { return inhTitleVisible(s, "Settings:") })
	inhPickRow(t, sc, film, "", "Teams", "Teams", nil)
	inhWaitScreen(t, sc, "Teams:", func(s inhScreen) bool { return inhTitleVisible(s, "Teams:") })
	inhPickRow(t, sc, film, "", "qa-pair", "qa-pair", nil)
	inhWaitScreen(t, sc, "Edit team qa-pair:", func(s inhScreen) bool { return inhTitleVisible(s, "Edit team qa-pair:") })
	openMemberFieldPickerFromTeamDetail(t, sc, film)
}

// openMemberFieldPickerFromTeamDetail navigates Edit team qa-pair: -> Members -> companion.
func openMemberFieldPickerFromTeamDetail(t *testing.T, sc *uiScenario, film *tui.Filmstrip) {
	inhWaitScreen(t, sc, "Edit team qa-pair:", func(s inhScreen) bool { return inhTitleVisible(s, "Edit team qa-pair:") })
	inhPickRow(t, sc, film, "", "Members", "Members", nil)
	inhWaitScreen(t, sc, "Members of qa-pair:", func(s inhScreen) bool { return inhTitleVisible(s, "Members of qa-pair:") })
	inhPickRow(t, sc, film, "", "companion", "companion", nil)
	inhWaitScreen(t, sc, "Edit qa-pair.companion:", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:")
	})
}

func openMemberFieldPicker(t *testing.T, sc *uiScenario, film *tui.Filmstrip, label, title, filmLabel string) {
	inhWaitScreen(t, sc, "Edit qa-pair.companion:", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:")
	})
	inhPickRow(t, sc, nil, "", label, label, nil)
	st := inhWaitScreen(t, sc, title, func(s inhScreen) bool { return inhTitleVisible(s, title) })
	film.Capture(filmLabel, st.frame, "")
}

func pickMemberInheritRow(t *testing.T, sc *uiScenario, film *tui.Filmstrip, filmLabel string) {
	st := inhFocusRow(t, sc, "(inherit)", "(inherit)")
	film.Capture(filmLabel, st.frame, "")
	inhSendKey(sc, tui.KeyEnter)
}

func assertMemberInheritOption(t *testing.T, st inhScreen, wantDesc string, wantCheck bool) {
	t.Helper()
	if len(st.items) == 0 {
		t.Fatalf("empty selector items\n%s", st.frame.Dump())
	}
	inv, ok := inhItemByLabel(st.items, "(inherit)")
	if !ok {
		t.Fatalf("missing (inherit) item in %+v", st.items)
	}
	if inv.Value == "" {
		t.Errorf("D1 regression: (inherit) Value is empty — production deliverSelectorEmits maps empty to ok=false (Escape)")
	}
	if inv.Description != wantDesc {
		t.Errorf("(inherit) Description = %q, want %q", inv.Description, wantDesc)
	}
	invLine := inhLineWithLine(st.frame.Visible, "(inherit)")
	if gotCheck := strings.Contains(invLine, "✓"); gotCheck != wantCheck {
		t.Errorf("(inherit) visible ✓ = %v, want %v; line=%q\n%s", gotCheck, wantCheck, invLine, st.frame.Dump())
	}
}

func assertMemberDetailRowHint(t *testing.T, st inhScreen, label, wantDesc, wantCompact string) {
	t.Helper()
	it, ok := inhItemByLabel(st.items, label)
	if !ok {
		t.Fatalf("member detail missing %s row: %+v", label, st.items)
	}
	if it.Description != wantDesc {
		t.Errorf("member detail %s Description = %q, want %q", label, it.Description, wantDesc)
	}
	if it.CompactDescription != wantCompact {
		t.Errorf("member detail %s CompactDescription = %q, want %q", label, it.CompactDescription, wantCompact)
	}
}

// captureCompanionState asserts member detail rows for state 0 (both overrides
// active), 1 (Mode inherited only, Thinking still minimal), or 2 (both inherited).
func captureCompanionState(t *testing.T, sc *uiScenario, env *teamInheritEnv, film *tui.Filmstrip, state int, label string) inhScreen {
	t.Helper()
	st := inhWaitScreen(t, sc, "Edit qa-pair.companion:", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:")
	})
	switch state {
	case 0:
		assertMemberDetailRowHint(t, st, "Mode", "code", "")
		assertMemberDetailRowHint(t, st, "Thinking level", "minimal", "")
	case 1:
		assertMemberDetailRowHint(t, st, "Mode", "all pool tools (inherit)", "all pool tools")
		assertMemberDetailRowHint(t, st, "Thinking level", "minimal", "")
	default:
		assertMemberDetailRowHint(t, st, "Mode", "all pool tools (inherit)", "all pool tools")
		assertMemberDetailRowHint(t, st, "Thinking level", env.wantThink+" (inherit)", env.wantThink)
	}
	film.Capture(label, st.frame, "")
	return st
}

type pumpSelReq struct {
	ch <-chan string
	cb func(string, bool)
}

type pumpSelectorHarness struct {
	t     *testing.T
	sc    *uiScenario
	queue []pumpSelReq
}

func (h *pumpSelectorHarness) drain() {
	for len(h.queue) > 0 && h.drainOne() {
	}
}

func (h *pumpSelectorHarness) drainOne() bool {
	select {
	case v, ok := <-h.queue[0].ch:
		req := h.queue[0]
		h.queue = h.queue[1:]
		req.cb(v, ok && v != "")
		return true
	default:
		return false
	}
}

func (h *pumpSelectorHarness) pick(label, filter string) {
	inhFocusRow(h.t, h.sc, label, filter)
	inhSendKey(h.sc, tui.KeyEnter)
	h.drain()
	h.sc.engine.RenderNow()
}

// runTeamMemberInheritClearPump drives the same D1 clear path with the
// deterministic single-goroutine pump specified in bugs.md
// (req.cb(v, ok && v != "")), matching deliverSelectorEmits semantics.
func runTeamMemberInheritClearPump(t *testing.T) {
	sc := newUIScenario(t, 100, 40)
	env := seedTeamInheritEnv(t, sc, false)
	ctx := env.ctx
	ctx.SkillRegistry = skills.NewSkillRegistry(nil)

	ph := &pumpSelectorHarness{t: t, sc: sc}
	ctx.SelectOptionFunc = func(title string, opts []tui.SelectorItem, current string, cb func(string, bool)) {
		ph.queue = append(ph.queue, pumpSelReq{ch: sc.engine.ShowSelector(title, opts, current), cb: cb})
	}

	sc.engine.ApplySync(func() {
		if sc.engine.ActiveSelector() != nil {
			sc.engine.SendKey(tui.KeyEscape)
		}
	})
	if err := (&commands.ConfigCommand{}).Run(ctx, nil); err != nil {
		t.Fatalf("ConfigCommand.Run: %v", err)
	}
	ph.drain()

	ph.pick("Teams", "Teams")
	ph.pick("qa-pair", "qa-pair")
	ph.pick("Members", "Members")
	ph.pick("companion", "companion")
	film := sc.filmstrip()
	captureCompanionState(t, sc, env, film, 0, "teams/pump-01-detail-overridden")

	// Mode clear through real ShowSelector + SendKey + deliverSelectorEmits pump.
	ph.pick("Mode", "Mode")
	assertMemberInheritOption(t, snapshotInhScreenViaSync(sc), "inherit: all pool tools", false)
	ph.pick("(inherit)", "(inherit)")
	if got := memberCompanionMode(env.cfg); got != "" {
		t.Fatalf("pump: companion Mode = %q after (inherit) selection, want '' (Value '' treated as cancel)", got)
	}
	captureCompanionState(t, sc, env, film, 1, "teams/pump-02-mode-inherited")
	if got := env.reloadCompanion(t); got.Mode != "" || got.ThinkingLevel != "minimal" {
		t.Fatalf("pump: persisted companion after Mode clear = %+v, want Mode='' Thinking='minimal'", got)
	}

	// Thinking clear through same real path.
	ph.pick("Thinking level", "Thinking level")
	assertMemberInheritOption(t, snapshotInhScreenViaSync(sc), "inherit: "+env.wantThink, false)
	ph.pick("(inherit)", "(inherit)")
	inhWaitScreen(t, sc, "member detail after Thinking clear", func(s inhScreen) bool {
		return inhTitleVisible(s, "Edit qa-pair.companion:") && memberCompanionThinking(env.cfg) == ""
	})
	captureCompanionState(t, sc, env, film, 2, "teams/pump-03-both-inherited")

	if got := env.reloadCompanion(t); got.Mode != "" || got.ThinkingLevel != "" {
		t.Fatalf("pump: persisted companion overrides after clears = %+v, want both empty", got)
	}
	t.Logf("\nteams selector-pump filmstrip:\n%s", film.Render())
}
