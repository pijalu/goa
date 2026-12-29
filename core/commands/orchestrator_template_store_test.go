// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
)

func validStoreTestDraft() *templateDraft {
	return &templateDraft{
		ID:       "build-review",
		IsNew:    true,
		Topology: config.OrchestratorTopologyHub,
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Provider: "p1", Model: "m1", ThinkingLevel: "xhigh", Prompt: "coordinate"},
			"worker":       {Provider: "p2", Model: "m2", ThinkingLevel: "high", AllowedTools: []string{"read", "edit"}},
		},
	}
}

func TestTemplateDraftDeepCopyAndCandidateIsolation(t *testing.T) {
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()

	d := templateDraftFromExisting("review", cfg.Orchestrator.Templates["review"])
	r := d.Roles["worker"]
	r.AllowedTools[0] = "mutated"
	r.Prompt = "mutated"
	d.Roles["worker"] = r
	d.Topology = "fanout"

	if !reflect.DeepEqual(*cfg, *before) {
		t.Fatal("templateDraftFromExisting aliased source template")
	}

	// Candidate builder must not mutate base config even on success.
	d2 := validStoreTestDraft()
	d2.DefaultMode = templateDefaultSet
	cand, err := buildTemplateDraftCandidate(cfg, d2)
	if err != nil {
		t.Fatalf("buildTemplateDraftCandidate: %v", err)
	}
	if !reflect.DeepEqual(cfg.Orchestrator, before.Orchestrator) {
		t.Fatal("buildTemplateDraftCandidate mutated base config")
	}
	if _, ok := cand.Orchestrator.Templates["build-review"]; !ok {
		t.Fatal("candidate missing new template")
	}
	if cand.Orchestrator.DefaultTemplate != "build-review" {
		t.Errorf("candidate default = %q", cand.Orchestrator.DefaultTemplate)
	}
	// Mutating candidate roles must not alias draft or base.
	crt := cand.Orchestrator.Templates["build-review"]
	cr := crt.Roles["worker"]
	cr.AllowedTools[0] = "changed"
	if d2.Roles["worker"].AllowedTools[0] != "read" {
		t.Error("candidate template aliased draft role tool slice")
	}

	// applyDraftToOrchestrator on zero OrchestratorConfig (nil map) initializes map.
	var bare config.OrchestratorConfig
	applyDraftToOrchestrator(&bare, d2)
	if bare.Templates["build-review"].Topology != "hub" || bare.DefaultTemplate != "build-review" {
		t.Errorf("applyDraftToOrchestrator on zero struct failed: %+v", bare)
	}

	// defaultModeClear clears default; defaultModeKeep preserves it.
	keep := *d2
	keep.DefaultMode = templateDefaultKeep
	b := config.OrchestratorConfig{DefaultTemplate: "other"}
	applyDraftToOrchestrator(&b, &keep)
	if b.DefaultTemplate != "other" {
		t.Errorf("defaultModeKeep changed default to %q", b.DefaultTemplate)
	}
	clr := *d2
	clr.DefaultMode = templateDefaultClear
	applyDraftToOrchestrator(&b, &clr)
	if b.DefaultTemplate != "" {
		t.Errorf("defaultModeClear left default %q", b.DefaultTemplate)
	}
}

// templateStoreHarness bundles the live config, write recorder and command
// context shared by the save/delete/default template store subtests.
type templateStoreHarness struct {
	cfg *config.Config
	rec *templateWriteRecorder
	ctx core.Context
}

func newTemplateStoreHarness(saveErr error) *templateStoreHarness {
	cfg := templateCatalogFixture()
	rec := &templateWriteRecorder{saveErr: saveErr}
	return &templateStoreHarness{cfg: cfg, rec: rec, ctx: core.Context{Config: cfg, ConfigSaver: rec}}
}

func TestSaveOrchestratorTemplateDraftSingleWriteAndValidation(t *testing.T) {
	t.Run("valid create saves once and updates live state only after write", subtestSaveValidCreate)
	t.Run("invalid drafts rejected with zero writes and zero live mutation", subtestSaveInvalidDrafts)
	t.Run("invalid pre-existing candidate default blocks write atomically", subtestSaveInvalidPreexistingDefault)
	t.Run("writer failure leaves prior live state intact", subtestSaveWriterFailure)
	t.Run("nil saver refuses without mutating live state", subtestSaveNilSaver)
}

func subtestSaveValidCreate(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	overridden, err := saveOrchestratorTemplateDraft(h.ctx, validStoreTestDraft())
	if err != nil || overridden {
		t.Fatalf("save draft failed: overridden=%v err=%v", overridden, err)
	}
	if h.rec.totalWrites() != 1 {
		t.Fatalf("writer calls = %d, want exactly 1", h.rec.totalWrites())
	}
	if !reflect.DeepEqual(h.rec.homeFieldPaths[0], []string{"orchestrator"}) {
		t.Errorf("saved path = %v, want [orchestrator]", h.rec.homeFieldPaths[0])
	}
	savedSection, ok := h.rec.homeFieldValues[0].(config.OrchestratorConfig)
	if !ok {
		t.Fatalf("saved value type = %T, want config.OrchestratorConfig", h.rec.homeFieldValues[0])
	}
	if savedSection.Templates["build-review"].Roles["worker"].Model != "m2" {
		t.Errorf("saved section missing draft template: %+v", savedSection.Templates["build-review"])
	}
	if h.cfg.Orchestrator.Templates["build-review"].Roles["orchestrator"].ThinkingLevel != "xhigh" {
		t.Error("live config not updated after successful save")
	}
	if h.cfg.ActiveModel != "session-m" || h.cfg.Orchestrator.Roles["legacy-coder"].Model != "m1" {
		t.Error("save mutated session active model or legacy roles")
	}
}

// invalidDraftCase drives one rejected template draft through the save path.
type invalidDraftCase struct {
	name   string
	mutate func(d *templateDraft)
	want   string
}

func (c invalidDraftCase) run(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	before := h.cfg.DeepCopy()
	d := validStoreTestDraft()
	c.mutate(d)
	if _, err := saveOrchestratorTemplateDraft(h.ctx, d); err == nil || !strings.Contains(err.Error(), c.want) {
		t.Fatalf("expected error containing %q, got %v", c.want, err)
	}
	if h.rec.totalWrites() != 0 {
		t.Errorf("invalid draft triggered %d writes, want 0", h.rec.totalWrites())
	}
	if !reflect.DeepEqual(h.cfg, before) {
		t.Error("invalid draft mutated live config")
	}
}

func invalidDraftCases() []invalidDraftCase {
	return append(invalidDraftFieldCases(), invalidDraftRoleCases()...)
}

func invalidDraftFieldCases() []invalidDraftCase {
	return []invalidDraftCase{
		{"empty id", func(d *templateDraft) { d.ID = "" }, "template ID"},
		{"colon id", func(d *templateDraft) { d.ID = "a:b" }, "template ID"},
		{"bad topology", func(d *templateDraft) { d.Topology = "star" }, "topology"},
		{"no roles", func(d *templateDraft) { d.Roles = nil }, "roles"},
		{"empty model", func(d *templateDraft) { d.Roles["worker"] = config.OrchestratorRole{Provider: "p2"} }, "model"},
		{"unknown model", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.Model = "not-in-catalog"
			d.Roles["worker"] = r
		}, "model"},
		{"missing provider", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.Provider = ""
			d.Roles["worker"] = r
		}, "provider"},
	}
}

func invalidDraftRoleCases() []invalidDraftCase {
	return []invalidDraftCase{
		{"unknown provider", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.Provider = "nope"
			d.Roles["worker"] = r
		}, "provider"},
		{"provider mismatch", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.Provider = "p1"
			d.Roles["worker"] = r
		}, "provider"},
		{"bad thinking", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.ThinkingLevel = "ultra"
			d.Roles["worker"] = r
		}, "thinking"},
		{"negative context window", func(d *templateDraft) {
			r := d.Roles["worker"]
			r.ContextWindow = -1
			d.Roles["worker"] = r
		}, "context_window"},
		{"whitespace role name", func(d *templateDraft) {
			d.Roles["bad role"] = config.OrchestratorRole{Provider: "p1", Model: "m1"}
		}, "role name"},
		{"fanout needs managed role", func(d *templateDraft) {
			d.Topology = config.OrchestratorTopologyFanout
			d.Roles = map[string]config.OrchestratorRole{"orchestrator": {Provider: "p1", Model: "m1"}}
		}, "managed role"},
		{"pipeline needs managed role", func(d *templateDraft) {
			d.Topology = config.OrchestratorTopologyPipeline
			d.Roles = map[string]config.OrchestratorRole{"orchestrator": {Provider: "p1", Model: "m1"}}
		}, "managed role"},
	}
}

func subtestSaveInvalidDrafts(t *testing.T) {
	for _, tc := range invalidDraftCases() {
		t.Run(tc.name, tc.run)
	}
}

func subtestSaveInvalidPreexistingDefault(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	h.cfg.Orchestrator.DefaultTemplate = "missing-default"
	before := h.cfg.DeepCopy()
	_, err := saveOrchestratorTemplateDraft(h.ctx, validStoreTestDraft())
	if err == nil || !strings.Contains(err.Error(), "default_template") {
		t.Fatalf("expected default_template validation error, got %v", err)
	}
	if h.rec.totalWrites() != 0 || !reflect.DeepEqual(h.cfg, before) {
		t.Error("invalid candidate was written or mutated live state")
	}
}

func subtestSaveWriterFailure(t *testing.T) {
	h := newTemplateStoreHarness(errors.New("disk full"))
	before := h.cfg.DeepCopy()
	_, err := saveOrchestratorTemplateDraft(h.ctx, validStoreTestDraft())
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected wrapped writer error, got %v", err)
	}
	if h.rec.totalWrites() != 1 {
		t.Errorf("writer calls = %d, want 1 attempted save", h.rec.totalWrites())
	}
	if !reflect.DeepEqual(h.cfg, before) {
		t.Error("live config updated despite failed persistence")
	}
}

func subtestSaveNilSaver(t *testing.T) {
	cfg := templateCatalogFixture()
	before := cfg.DeepCopy()
	_, err := saveOrchestratorTemplateDraft(core.Context{Config: cfg}, validStoreTestDraft())
	if err == nil {
		t.Fatal("expected error when ConfigSaver is nil")
	}
	if !reflect.DeepEqual(cfg, before) {
		t.Error("nil saver path mutated live config")
	}
}

func TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves(t *testing.T) {
	t.Run("delete default template clears default in same single save", subtestDeleteDefaultTemplate)
	t.Run("delete non-default keeps other default and reports missing id", subtestDeleteNonDefaultTemplate)
	t.Run("set and clear default single validated write", subtestSetAndClearDefaultTemplate)
	t.Run("delete failing writer leaves template and default intact", subtestDeleteFailingWriter)
}

func subtestDeleteDefaultTemplate(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	h.cfg.Orchestrator.DefaultTemplate = "review"
	overridden, err := deleteOrchestratorTemplateByID(h.ctx, "review")
	if err != nil || overridden {
		t.Fatalf("delete failed: %v overridden=%v", err, overridden)
	}
	if h.rec.totalWrites() != 1 {
		t.Fatalf("delete performed %d writes, want 1 atomic section write", h.rec.totalWrites())
	}
	saved := h.rec.homeFieldValues[0].(config.OrchestratorConfig)
	if _, ok := saved.Templates["review"]; ok {
		t.Error("saved candidate still contains deleted template")
	}
	if saved.DefaultTemplate != "" {
		t.Errorf("saved candidate still has default_template %q", saved.DefaultTemplate)
	}
	if h.cfg.Orchestrator.DefaultTemplate != "" {
		t.Errorf("live DefaultTemplate not cleared: %q", h.cfg.Orchestrator.DefaultTemplate)
	}
}

func subtestDeleteNonDefaultTemplate(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	h.cfg.Orchestrator.DefaultTemplate = "review"
	if _, err := deleteOrchestratorTemplateByID(h.ctx, "alpha"); err != nil {
		t.Fatalf("delete alpha: %v", err)
	}
	if h.cfg.Orchestrator.DefaultTemplate != "review" {
		t.Errorf("unrelated default changed to %q", h.cfg.Orchestrator.DefaultTemplate)
	}
	if _, err := deleteOrchestratorTemplateByID(h.ctx, "alpha"); err == nil {
		t.Fatal("expected error deleting missing template")
	}
	if h.rec.totalWrites() != 1 {
		t.Errorf("missing delete caused write: total=%d", h.rec.totalWrites())
	}
}

// assertSetDefaultApplied applies a set-default call that must succeed.
func assertSetDefaultApplied(t *testing.T, h *templateStoreHarness, id, wantDefault string, wantWrites int, label string) {
	t.Helper()
	if _, err := setDefaultOrchestratorTemplateByID(h.ctx, id); err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	if h.cfg.Orchestrator.DefaultTemplate != wantDefault || h.rec.totalWrites() != wantWrites {
		t.Errorf("%s failed: default=%q writes=%d", label, h.cfg.Orchestrator.DefaultTemplate, h.rec.totalWrites())
	}
}

// assertSetDefaultRejected applies a set-default call that must be rejected.
func assertSetDefaultRejected(t *testing.T, h *templateStoreHarness, id, wantDefault string, wantWrites int) {
	t.Helper()
	if _, err := setDefaultOrchestratorTemplateByID(h.ctx, id); err == nil {
		t.Fatal("expected error setting unknown default template")
	}
	if h.cfg.Orchestrator.DefaultTemplate != wantDefault || h.rec.totalWrites() != wantWrites {
		t.Error("invalid set-default changed state or wrote")
	}
}

func subtestSetAndClearDefaultTemplate(t *testing.T) {
	h := newTemplateStoreHarness(nil)
	assertSetDefaultApplied(t, h, "zeta", "zeta", 1, "set default")
	assertSetDefaultRejected(t, h, "ghost", "zeta", 1)
	assertSetDefaultApplied(t, h, "", "", 2, "clear default")
}

func subtestDeleteFailingWriter(t *testing.T) {
	h := newTemplateStoreHarness(errors.New("readonly"))
	h.cfg.Orchestrator.DefaultTemplate = "review"
	before := h.cfg.DeepCopy()
	_, err := deleteOrchestratorTemplateByID(h.ctx, "review")
	if err == nil || !strings.Contains(err.Error(), "readonly") {
		t.Fatalf("expected writer error, got %v", err)
	}
	if !reflect.DeepEqual(h.cfg, before) {
		t.Error("failed delete mutated live config")
	}
}
