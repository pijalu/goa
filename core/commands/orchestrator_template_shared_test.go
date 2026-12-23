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

	uiA := wizardUI{sr: hA.sr, ir: hA.ir}
	uiB := wizardUI{sr: psB.sr, ir: psB.ir}
	assertWizardEntryIDParity(t, uiA, uiB)
	driveBothWizardsToDraftHubParity(t, uiA, uiB)

	// Same known-role dropdown, model picker, thinking and prompt steps.
	driveBothWizardsAddCustomWorker(t, uiA, uiB)
	if hA.sr.title != roleListTitle("shared-check") || psB.sr.title != hA.sr.title {
		t.Fatalf("expected both wizards back on roles list, got %q vs %q", hA.sr.title, psB.sr.title)
	}
	hA.sr.onSel(":done", true)
	psB.sr.onSel(":done", true)

	// Identical validation on Save (hub template with worker IS valid; switch to fanout with 0 roles -> invalid on both).
	assertSharedWizardInvalidSaveParity(t, hA.sr, psB.sr, recA, recB)
}

func assertSameSelectorPage(t *testing.T, a, b *selectRecorder) {
	t.Helper()
	if a.title != b.title {
		t.Fatalf("selector titles differ: %q vs %q", a.title, b.title)
	}
	if !reflect.DeepEqual(a.options, b.options) {
		t.Fatalf("selector options differ on %q:\nA=%+v\nB=%+v", a.title, a.options, b.options)
	}
	if a.current != b.current {
		t.Fatalf("selector current differs on %q: %q vs %q", a.title, a.current, b.current)
	}
}

func assertSameInputPrompt(t *testing.T, a, b *inputRecorder) {
	t.Helper()
	if a.prompt != b.prompt {
		t.Fatalf("input prompts differ: %q vs %q", a.prompt, b.prompt)
	}
}

type wizardUI struct {
	sr *selectRecorder
	ir *inputRecorder
}

func assertWizardEntryIDParity(t *testing.T, a, b wizardUI) {
	t.Helper()
	if a.ir.prompt != "Template ID:" {
		t.Fatalf("wizard entry prompt = %q, want Template ID:", a.ir.prompt)
	}
	assertSameInputPrompt(t, a.ir, b.ir)
	a.ir.onSub("bad:id", true)
	b.ir.onSub("bad:id", true)
	assertSameInputPrompt(t, a.ir, b.ir)
	if a.ir.prompt != "Template ID:" {
		t.Fatal("invalid ID advanced past Template ID prompt")
	}
	a.ir.onSub("shared-check", true)
	b.ir.onSub("shared-check", true)
	assertSameSelectorPage(t, a.sr, b.sr)
	if a.sr.title != roleListTitle("shared-check") {
		t.Fatalf("expected roles list first, got %q", a.sr.title)
	}
}

func driveBothWizardsToDraftHubParity(t *testing.T, a, b wizardUI) {
	t.Helper()
	for _, val := range []string{":done", "hub"} {
		a.sr.onSel(val, true)
		b.sr.onSel(val, true)
		assertSameSelectorPage(t, a.sr, b.sr)
	}
	if a.sr.title != "New template shared-check:" {
		t.Fatalf("expected draft hub after roles Continue + topology, got %q", a.sr.title)
	}
}

func driveBothWizardsAddCustomWorker(t *testing.T, a, b wizardUI) {
	t.Helper()
	for _, val := range []string{"roles", "__add__", rolePromptValueCustom} {
		a.sr.onSel(val, true)
		b.sr.onSel(val, true)
		if val == rolePromptValueCustom {
			assertSameInputPrompt(t, a.ir, b.ir)
		} else {
			assertSameSelectorPage(t, a.sr, b.sr)
		}
	}
	if a.ir.prompt != "Role name:" {
		t.Fatalf("expected Role name prompt, got %q", a.ir.prompt)
	}
	addCustomWorkerRoleStepsParity(t, a, b)
}

func addCustomWorkerRoleStepsParity(t *testing.T, a, b wizardUI) {
	t.Helper()
	a.ir.onSub("worker", true)
	b.ir.onSub("worker", true)
	assertSameSelectorPage(t, a.sr, b.sr)
	for _, modelOrThink := range []string{"m2", "xhigh"} {
		a.sr.onSel(modelOrThink, true)
		b.sr.onSel(modelOrThink, true)
		assertSameSelectorPage(t, a.sr, b.sr)
	}
	if !strings.HasPrefix(a.sr.title, "Role prompt (") {
		t.Fatalf("expected role prompt picker, got %q", a.sr.title)
	}
	a.sr.onSel(rolePromptValueCustom, true)
	b.sr.onSel(rolePromptValueCustom, true)
	assertSameInputPrompt(t, a.ir, b.ir)
	a.ir.onSub("shared worker prompt", true)
	b.ir.onSub("shared worker prompt", true)
	assertSameSelectorPage(t, a.sr, b.sr)
}

func assertSharedWizardInvalidSaveParity(t *testing.T, a, b *selectRecorder, recA, recB *templateWriteRecorder) {
	t.Helper()
	for _, sr := range []*selectRecorder{a, b} {
		sr.onSel("topology", true)
		sr.onSel("fanout", true)
		sr.onSel("roles", true)
		sr.onSel("__delete__role:worker", true)
		if findSelectorOption(sr.options, "role:worker") != nil {
			t.Fatal("__delete__ did not remove worker from roles list")
		}
		sr.onSel(":done", true)
	}
	a.onSel("__save__", true)
	b.onSel("__save__", true)
	if a.title != b.title || !strings.Contains(a.title, "shared-check") {
		t.Fatalf("validation rejection destination differs: %q vs %q", a.title, b.title)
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
