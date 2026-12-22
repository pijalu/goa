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

func TestSaveOrchestratorTemplateDraftSingleWriteAndValidation(t *testing.T) {
	t.Run("valid create saves once and updates live state only after write", func(t *testing.T) {
		cfg := templateCatalogFixture()
		rec := &templateWriteRecorder{}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		d := validStoreTestDraft()
		overridden, err := saveOrchestratorTemplateDraft(ctx, d)
		if err != nil || overridden {
			t.Fatalf("save draft failed: overridden=%v err=%v", overridden, err)
		}
		if rec.totalWrites() != 1 {
			t.Fatalf("writer calls = %d, want exactly 1", rec.totalWrites())
		}
		if !reflect.DeepEqual(rec.homeFieldPaths[0], []string{"orchestrator"}) {
			t.Errorf("saved path = %v, want [orchestrator]", rec.homeFieldPaths[0])
		}
		savedSection, ok := rec.homeFieldValues[0].(config.OrchestratorConfig)
		if !ok {
			t.Fatalf("saved value type = %T, want config.OrchestratorConfig", rec.homeFieldValues[0])
		}
		if savedSection.Templates["build-review"].Roles["worker"].Model != "m2" {
			t.Errorf("saved section missing draft template: %+v", savedSection.Templates["build-review"])
		}
		if cfg.Orchestrator.Templates["build-review"].Roles["orchestrator"].ThinkingLevel != "xhigh" {
			t.Error("live config not updated after successful save")
		}
		if cfg.ActiveModel != "session-m" || cfg.Orchestrator.Roles["legacy-coder"].Model != "m1" {
			t.Error("save mutated session active model or legacy roles")
		}
	})

	t.Run("invalid drafts rejected with zero writes and zero live mutation", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(d *templateDraft)
			want   string
		}{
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
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cfg := templateCatalogFixture()
				before := cfg.DeepCopy()
				rec := &templateWriteRecorder{}
				ctx := core.Context{Config: cfg, ConfigSaver: rec}
				d := validStoreTestDraft()
				tc.mutate(d)
				_, err := saveOrchestratorTemplateDraft(ctx, d)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("expected error containing %q, got %v", tc.want, err)
				}
				if rec.totalWrites() != 0 {
					t.Errorf("invalid draft triggered %d writes, want 0", rec.totalWrites())
				}
				if !reflect.DeepEqual(cfg, before) {
					t.Error("invalid draft mutated live config")
				}
			})
		}
	})

	t.Run("invalid pre-existing candidate default blocks write atomically", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = "missing-default"
		before := cfg.DeepCopy()
		rec := &templateWriteRecorder{}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		_, err := saveOrchestratorTemplateDraft(ctx, validStoreTestDraft())
		if err == nil || !strings.Contains(err.Error(), "default_template") {
			t.Fatalf("expected default_template validation error, got %v", err)
		}
		if rec.totalWrites() != 0 || !reflect.DeepEqual(cfg, before) {
			t.Error("invalid candidate was written or mutated live state")
		}
	})

	t.Run("writer failure leaves prior live state intact", func(t *testing.T) {
		cfg := templateCatalogFixture()
		before := cfg.DeepCopy()
		rec := &templateWriteRecorder{saveErr: errors.New("disk full")}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		_, err := saveOrchestratorTemplateDraft(ctx, validStoreTestDraft())
		if err == nil || !strings.Contains(err.Error(), "disk full") {
			t.Fatalf("expected wrapped writer error, got %v", err)
		}
		if rec.totalWrites() != 1 {
			t.Errorf("writer calls = %d, want 1 attempted save", rec.totalWrites())
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Error("live config updated despite failed persistence")
		}
	})

	t.Run("nil saver refuses without mutating live state", func(t *testing.T) {
		cfg := templateCatalogFixture()
		before := cfg.DeepCopy()
		_, err := saveOrchestratorTemplateDraft(core.Context{Config: cfg}, validStoreTestDraft())
		if err == nil {
			t.Fatal("expected error when ConfigSaver is nil")
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Error("nil saver path mutated live config")
		}
	})
}

func TestDeleteAndDefaultOrchestratorTemplatesAtomicSaves(t *testing.T) {
	t.Run("delete default template clears default in same single save", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = "review"
		rec := &templateWriteRecorder{}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		overridden, err := deleteOrchestratorTemplateByID(ctx, "review")
		if err != nil || overridden {
			t.Fatalf("delete failed: %v overridden=%v", err, overridden)
		}
		if rec.totalWrites() != 1 {
			t.Fatalf("delete performed %d writes, want 1 atomic section write", rec.totalWrites())
		}
		saved := rec.homeFieldValues[0].(config.OrchestratorConfig)
		if _, ok := saved.Templates["review"]; ok {
			t.Error("saved candidate still contains deleted template")
		}
		if saved.DefaultTemplate != "" {
			t.Errorf("saved candidate still has default_template %q", saved.DefaultTemplate)
		}
		if cfg.Orchestrator.DefaultTemplate != "" {
			t.Errorf("live DefaultTemplate not cleared: %q", cfg.Orchestrator.DefaultTemplate)
		}
	})

	t.Run("delete non-default keeps other default and reports missing id", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = "review"
		rec := &templateWriteRecorder{}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		if _, err := deleteOrchestratorTemplateByID(ctx, "alpha"); err != nil {
			t.Fatalf("delete alpha: %v", err)
		}
		if cfg.Orchestrator.DefaultTemplate != "review" {
			t.Errorf("unrelated default changed to %q", cfg.Orchestrator.DefaultTemplate)
		}
		if _, err := deleteOrchestratorTemplateByID(ctx, "alpha"); err == nil {
			t.Fatal("expected error deleting missing template")
		}
		if rec.totalWrites() != 1 {
			t.Errorf("missing delete caused write: total=%d", rec.totalWrites())
		}
	})

	t.Run("set and clear default single validated write", func(t *testing.T) {
		cfg := templateCatalogFixture()
		rec := &templateWriteRecorder{}
		ctx := core.Context{Config: cfg, ConfigSaver: rec}
		if _, err := setDefaultOrchestratorTemplateByID(ctx, "zeta"); err != nil {
			t.Fatalf("set default zeta: %v", err)
		}
		if cfg.Orchestrator.DefaultTemplate != "zeta" || rec.totalWrites() != 1 {
			t.Errorf("set default failed: default=%q writes=%d", cfg.Orchestrator.DefaultTemplate, rec.totalWrites())
		}
		if _, err := setDefaultOrchestratorTemplateByID(ctx, "ghost"); err == nil {
			t.Fatal("expected error setting unknown default template")
		}
		if cfg.Orchestrator.DefaultTemplate != "zeta" || rec.totalWrites() != 1 {
			t.Error("invalid set-default changed state or wrote")
		}
		if _, err := setDefaultOrchestratorTemplateByID(ctx, ""); err != nil {
			t.Fatalf("clear default: %v", err)
		}
		if cfg.Orchestrator.DefaultTemplate != "" || rec.totalWrites() != 2 {
			t.Errorf("clear default failed: default=%q writes=%d", cfg.Orchestrator.DefaultTemplate, rec.totalWrites())
		}
	})

	t.Run("delete failing writer leaves template and default intact", func(t *testing.T) {
		cfg := templateCatalogFixture()
		cfg.Orchestrator.DefaultTemplate = "review"
		before := cfg.DeepCopy()
		rec := &templateWriteRecorder{saveErr: errors.New("readonly")}
		_, err := deleteOrchestratorTemplateByID(core.Context{Config: cfg, ConfigSaver: rec}, "review")
		if err == nil || !strings.Contains(err.Error(), "readonly") {
			t.Fatalf("expected writer error, got %v", err)
		}
		if !reflect.DeepEqual(cfg, before) {
			t.Error("failed delete mutated live config")
		}
	})
}
