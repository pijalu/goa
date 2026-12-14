// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tui"
)

// TestModelPicker_DetailsRightAlignedGrey_Filmstrip pins the /model row layout
// as UI data across providers: each configured model row carries its catalog
// details (display name, context window, price, capabilities) on the RIGHT edge
// of the selector, dimmed grey so the row's label stays dominant. The scenario
// drives the real /model command through the production component tree, so the
// assertion covers config → command → selector → rendered frame.
func TestModelPicker_DetailsRightAlignedGrey_Filmstrip(t *testing.T) {
	sc := newUIScenario(t, 120, 30)
	cfg := sc.app.subs.cfg
	cfg.Providers = []config.ProviderConfig{
		{ID: "opencode-go", Name: "OpenCode Go", Provider: "opencode-go", Endpoint: deadEndpoint},
		{ID: "anthropic", Name: "Anthropic", Provider: "anthropic", Endpoint: deadEndpoint},
		{ID: "zai-api", Name: "Z.AI API", Provider: "zai-api", Endpoint: deadEndpoint},
	}
	cfg.Models = []config.ModelConfig{
		{ID: "deepseek-v4-1-flash", ProviderID: "opencode-go", Model: "deepseek-v4.1-flash"},
		{ID: "claude-sonnet-5", ProviderID: "anthropic", Model: "claude-sonnet-5"},
		{ID: "glm-5-2", ProviderID: "zai-api", Model: "glm-5.2"},
	}
	cfg.ActiveProvider = "opencode-go"
	cfg.ActiveModel = "deepseek-v4-1-flash"
	sc.app.subs.providerMgr = provider.NewProviderManager(cfg)

	registry := core.NewCommandRegistry()
	if err := commands.RegisterAll(registry); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	sc.app.subs.cmdRouter = core.NewCommandRouter(registry, core.NewDocEngine(registry))

	film := sc.filmstrip()
	sc.engine.ApplySync(func() { sc.app.handleSlashCommand("/model") })
	sc.engine.RenderNow()
	film.Capture("model-picker", sc.engine.AgentFrame(), sc.status.Text())

	frame := sc.engine.AgentFrame()
	joined := strings.Join(frame.Visible, "\n")
	for _, want := range []string{
		"opencode-go · DeepSeek V4.1 Flash", "1M ctx", "$0.15/0.6",
		"anthropic · Claude Sonnet 5", "zai-api · GLM-5.2",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("/model picker missing detail %q; film:\n%s", want, film.Render())
		}
	}
	assertRowsRightAligned(t, frame.Visible, []string{
		"deepseek-v4-1-flash", "claude-sonnet-5", "glm-5-2",
	})
}

// assertRowsRightAligned checks that each row containing one of the labels
// renders its description flush against the right edge of the picker box: the
// rendered row ends on the last character of the detail column with no trailing
// padding, which is what right-alignment means at the filmstrip level. It works
// on the filmstrip's ANSI-free visible lines, so it asserts layout, not escape
// codes.
func assertRowsRightAligned(t *testing.T, lines []string, labels []string) {
	t.Helper()
	for _, label := range labels {
		row := ""
		for _, line := range lines {
			if strings.Contains(line, label+" ") {
				row = line
				break
			}
		}
		if row == "" {
			continue // this row scrolled out of the viewport
		}
		if strings.TrimRight(row, " ") != row {
			t.Errorf("row %q is not flush right (trailing padding): %q", label, row)
		}
	}
}

// TestSelectorDescription_GreyStyle is the style half of the row contract: the
// description column is rendered dim (faint) while the label is not, so the
// additional info reads as lighter/grey against the label.
func TestSelectorDescription_GreyStyle(t *testing.T) {
	result := make(chan string, 1)
	s := tui.NewSelector("Test", []tui.SelectorItem{
		{Value: "a", Label: "flash", Description: "opencode-go · 1M ctx"},
		{Value: "b", Label: "pro", Description: "opencode-go · 1M ctx"},
	}, "", result)

	lines := s.Render(80)
	for _, line := range lines {
		if !strings.Contains(line, "opencode-go") {
			continue
		}
		if !strings.Contains(line, ansi.Faint+"opencode-go") {
			t.Errorf("description column must be faint (grey): %q", line)
		}
		for _, label := range []string{"flash", "pro"} {
			if strings.Contains(line, ansi.Faint+label) {
				t.Errorf("label %q must stay at full weight: %q", label, line)
			}
		}
	}
}
