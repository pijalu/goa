// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
)

// TestSharedTemplateWizardUsedByConfigAndOrchestrate proves /config's Create
// and /orchestrate's "+ New template" drive the identical wizard pages,
// validation, and persistence — differing only in where they land afterwards.
func TestSharedTemplateWizardUsedByConfigAndOrchestrate(t *testing.T) {
	// 1. /config entry point.
	cfgA := templateCatalogFixture()
	recA := &templateWriteRecorder{}
	hA := newTemplateMenuHarnessWithSaver(t, cfgA, recA)
	hA.openConfigTemplatesPath(t)
	hA.sr.onSel(orchTplActionNew, true)

	// 2. /orchestrate entry point.
	cfgB := cfgA.DeepCopy()
	b := &fakeBuilder{}
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: t.TempDir()}
	recB := &templateWriteRecorder{}
	psB := newPickerScript(cfgB)
	psB.ctx.ConfigSaver = recB
	if err := c.Run(*psB.ctx, []string{"new"}); err != nil {
		t.Fatalf("orchestrate Run: %v", err)
	}
	psB.sr.onSel(orchestratePickerNewValue, true)

	// Same first prompt.
	if hA.ir.prompt != "Template ID:" || psB.ir.prompt != "Template ID:" {
		t.Fatalf("wizard entry prompts differ: %q vs %q", hA.ir.prompt, psB.ir.prompt)
	}

	// Same ID validation behavior on invalid input.
	hA.ir.onSub("bad id", true)
	psB.ir.onSub("bad id", true)
	if hA.ir.prompt != psB.ir.prompt || hA.ir.prompt != "Template ID:" {
		t.Fatal("wizard ID validation differs between entry points")
	}

	// Same topology page after valid ID.
	hA.ir.onSub("shared-check", true)
	psB.ir.onSub("shared-check", true)
	if hA.sr.title != psB.sr.title || !reflect.DeepEqual(hA.sr.options, psB.sr.options) || hA.sr.current != psB.sr.current {
		t.Fatalf("topology step differs:\nA=%q %+v cur=%q\nB=%q %+v cur=%q", hA.sr.title, hA.sr.options, hA.sr.current, psB.sr.title, psB.sr.options, psB.sr.current)
	}

	hA.sr.onSel("hub", true)
	psB.sr.onSel("hub", true)
	if hA.sr.title != psB.sr.title || !reflect.DeepEqual(hA.sr.options, psB.sr.options) {
		t.Fatalf("editor hub differs between entry points:\nA=%q %+v\nB=%q %+v", hA.sr.title, hA.sr.options, psB.sr.title, psB.sr.options)
	}

	// Same model picker from selectModelPageFull and same thinking items.
	hA.sr.onSel("__add_role__", true)
	psB.sr.onSel("__add_role__", true)
	hA.ir.onSub("worker", true)
	psB.ir.onSub("worker", true)
	if hA.sr.title != psB.sr.title || !reflect.DeepEqual(hA.sr.options, psB.sr.options) {
		t.Fatalf("atomic model picker differs between entry points: %q vs %q", hA.sr.title, psB.sr.title)
	}
	hA.sr.onSel("m2", true)
	psB.sr.onSel("m2", true)
	if hA.sr.title != psB.sr.title || !reflect.DeepEqual(hA.sr.options, psB.sr.options) {
		t.Fatalf("thinking picker differs between entry points: %q vs %q", hA.sr.title, psB.sr.title)
	}
	hA.sr.onSel("xhigh", true)
	psB.sr.onSel("xhigh", true)
	if !strings.HasPrefix(hA.sr.title, "Role prompt (") || hA.sr.title != psB.sr.title || !reflect.DeepEqual(hA.sr.options, psB.sr.options) || hA.sr.current != psB.sr.current {
		t.Fatalf("role prompt preset step differs: %q vs %q", hA.sr.title, psB.sr.title)
	}
	hA.sr.onSel(rolePromptValueCustom, true)
	psB.sr.onSel(rolePromptValueCustom, true)
	if hA.ir.prompt != psB.ir.prompt || !strings.HasPrefix(hA.ir.prompt, "Custom role prompt (") {
		t.Fatalf("custom role prompt input differs: %q vs %q", hA.ir.prompt, psB.ir.prompt)
	}
	hA.ir.onSub("shared worker prompt", true)
	psB.ir.onSub("shared worker prompt", true)

	// Identical validation on Save (hub template with worker only IS valid; force fanout-with-only-orchestrator invalid on both instead).
	for _, tc := range []struct {
		sr *selectRecorder
	}{
		{hA.sr}, {psB.sr},
	} {
		tc.sr.onSel("topology", true)
		tc.sr.onSel("fanout", true)
		// Add orchestrator role so fanout failure specifically tests managed-role rule?
		// fanout with worker role is valid; remove worker draft via role editor remove -> fanout with 0 roles invalid.
		tc.sr.onSel("role:worker", true)
		tc.sr.onSel("remove", true)
		tc.sr.onSel("yes", true)
	}
	hA.sr.onSel("__save__", true)
	psB.sr.onSel("__save__", true)
	if hA.sr.title != psB.sr.title || !strings.Contains(hA.sr.title, "shared-check") {
		t.Fatalf("validation rejection destination differs: %q vs %q", hA.sr.title, psB.sr.title)
	}
	if recA.totalWrites() != 0 || recB.totalWrites() != 0 {
		t.Fatalf("failed validation wrote config: A=%d B=%d", recA.totalWrites(), recB.totalWrites())
	}
}

func TestConfigMenu_DetailTopologyDirectEditValidationAndCancel(t *testing.T) {
	cfg := templateCatalogFixture()
	// Add a hub template with ONLY orchestrator role: switching it to fanout must fail managed-role validation.
	cfg.Orchestrator.Templates["solo-hub"] = config.OrchestratorTemplate{
		Topology: "hub",
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Provider: "p1", Model: "m1", ThinkingLevel: "high"},
		},
	}
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)
	h.sr.onSel("solo-hub", true)

	// Cancel topology edit -> no write, stays on detail.
	h.sr.onSel(":topology", true)
	if h.sr.title != "Template topology (solo-hub):" {
		t.Fatalf("expected topology selector, got %q", h.sr.title)
	}
	h.sr.onSel("", false)
	if h.sr.title != "Template solo-hub:" || h.rec.totalWrites() != 0 {
		t.Fatal("cancelled topology edit wrote or navigated wrong")
	}

	// Invalid topology change (fanout without managed role) -> rejected, 0 writes.
	drainFlashes(t, h.ctx)
	h.sr.onSel(":topology", true)
	h.sr.onSel("fanout", true)
	if !flashesContain(drainFlashes(t, h.ctx), "Cannot update template topology") {
		t.Error("invalid topology switch did not flash validation error")
	}
	if cfg.Orchestrator.Templates["solo-hub"].Topology != "hub" || h.rec.totalWrites() != 0 {
		t.Error("invalid topology switch persisted or mutated live template")
	}

	// Valid topology change -> pipeline? also needs managed role; use fanout after adding worker via editor, or switch review fanout->pipeline.
	h.sr.onSel("role:orchestrator", true) // view role info row (flashes details, reopens detail)
	h.sr.onSel(orchTplActionEdit, true)
	driveAddRole(t, h, "worker", "m2", "medium")
	h.sr.onSel("__save__", true)
	beforeWrites := h.rec.totalWrites()

	h.sr.onSel(":topology", true)
	h.sr.onSel("fanout", true)
	if cfg.Orchestrator.Templates["solo-hub"].Topology != "fanout" || h.rec.totalWrites() != beforeWrites+1 {
		t.Errorf("valid topology switch not saved in one write: topo=%q writes=%d",
			cfg.Orchestrator.Templates["solo-hub"].Topology, h.rec.totalWrites())
	}
	if h.sr.title != "Template solo-hub:" || findSelectorOption(h.sr.options, ":topology").Description != "fanout" {
		t.Errorf("detail page not refreshed after topology switch: %q", h.sr.title)
	}
}
