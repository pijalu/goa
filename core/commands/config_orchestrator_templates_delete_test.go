// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"errors"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
)

func assertTemplateListRowsDeletable(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	for _, it := range h.sr.options {
		if it.Value == config.BuiltinDefaultTemplateID {
			if !it.NonDeletable || !strings.Contains(it.Label, "built-in") {
				t.Errorf("built-in default row should be NonDeletable and marked built-in: %+v", it)
			}
			continue
		}
		switch it.Value {
		case orchTplActionNew, orchTplActionDefault:
			if !it.NonDeletable {
				t.Errorf("list action row %q should be NonDeletable", it.Value)
			}
		default:
			if it.NonDeletable {
				t.Errorf("user template row %q should be deletable on list page", it.Value)
			}
		}
	}
}

func assertBuiltInDefaultDeleteIgnored(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	if _, userOwned := h.cfg.Orchestrator.Templates[config.BuiltinDefaultTemplateID]; userOwned {
		return
	}
	writesBefore := h.rec.totalWrites()
	h.sr.onSel("__delete__default", true)
	if h.sr.title != "Orchestrator templates:" || h.rec.totalWrites() != writesBefore {
		t.Errorf("deleting built-in default must be ignored and reopen list, got title=%q writes=%d", h.sr.title, h.rec.totalWrites())
	}
}

func TestConfigMenu_TemplatesListNonDeletableAndHotkeySentinels(t *testing.T) {
	cfg := templateCatalogFixture()
	cfg.Orchestrator.DefaultTemplate = "review"
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)

	assertTemplateListRowsDeletable(t, h)
	assertBuiltInDefaultDeleteIgnored(t, h)

	// __add__ opens the new template wizard; cancelling returns to the list.
	h.sr.onSel("__add__", true)
	if h.ir.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt after __add__, got %q", h.ir.prompt)
	}
	h.ir.onSub("", false)
	if h.sr.title != "Orchestrator templates:" || h.rec.totalWrites() != 0 {
		t.Fatalf("cancelled __add__ did not return to templates list: %q writes=%d", h.sr.title, h.rec.totalWrites())
	}

	assertTemplateListDeclineAndEscPaths(t, h)
	assertTemplateListGuardedAndSaveFailure(t, h, cfg)
	assertTemplateListConfirmDeleteSavesOnce(t, h, cfg)
}

func assertTemplateListDeclineAndEscPaths(t *testing.T, h *templateMenuHarness) {
	t.Helper()
	// Decline delete from list -> stays on list and Esc still goes to parent
	// (Orchestrator settings), proving history stack was not corrupted.
	h.sr.onSel("__delete__alpha", true)
	if h.sr.title != "Delete template alpha?" || h.sr.current != "no" {
		t.Fatalf("list __delete__ confirm wrong: title=%q current=%q", h.sr.title, h.sr.current)
	}
	h.sr.onSel("no", true)
	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("declining list delete did not return to list: %q", h.sr.title)
	}
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator settings:" {
		t.Fatalf("Esc after declining list delete landed on %q, want Orchestrator settings:", h.sr.title)
	}

	// Escape on confirm and reopen list.
	h.sr.onSel("templates", true)
	h.sr.onSel("__delete__alpha", true)
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("Esc on list delete confirm should reopen list, got %q", h.sr.title)
	}
}

func assertTemplateListGuardedAndSaveFailure(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()
	// Guarded ids never open confirm dialog or write.
	for _, bad := range []string{"__delete__", "__delete__:clear", "__delete____add__"} {
		h.sr.onSel(bad, true)
		if h.sr.title != "Orchestrator templates:" {
			t.Fatalf("guarded %q navigated to %q", bad, h.sr.title)
		}
	}
	if h.rec.totalWrites() != 0 {
		t.Fatalf("non-destructive paths caused %d writes", h.rec.totalWrites())
	}

	// Failed save flashes error and keeps template.
	h.rec.saveErr = errors.New("disk full")
	h.sr.onSel("__delete__zeta", true)
	drainFlashes(t, h.ctx)
	h.sr.onSel("yes", true)
	if _, ok := cfg.Orchestrator.Templates["zeta"]; !ok {
		t.Error("failed list delete removed zeta from config")
	}
	if !flashesContain(drainFlashes(t, h.ctx), "Cannot delete template") {
		t.Error("failed list delete did not flash error")
	}
	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("failed list delete did not reopen list: %q", h.sr.title)
	}
	h.rec.saveErr = nil
}

func assertTemplateListConfirmDeleteSavesOnce(t *testing.T, h *templateMenuHarness, cfg *config.Config) {
	t.Helper()

	// Confirm delete via "yes" removes template, refreshes list, saves once,
	// and preserves clean Esc back to Orchestrator settings.
	writesBefore := h.rec.totalWrites()
	h.sr.onSel("__delete__alpha", true)
	h.sr.onSel("yes", true)
	if _, ok := cfg.Orchestrator.Templates["alpha"]; ok {
		t.Error("confirmed list delete left alpha in config")
	}
	if findSelectorOption(h.sr.options, "alpha") != nil {
		t.Error("confirmed list delete left alpha in rendered options")
	}
	if h.sr.title != "Orchestrator templates:" || h.rec.totalWrites() != writesBefore+1 {
		t.Fatalf("confirmed list delete state: title=%q writes delta=%d, want 1", h.sr.title, h.rec.totalWrites()-writesBefore)
	}
	if !flashesContain(drainFlashes(t, h.ctx), `Template "alpha" deleted.`) {
		t.Error("confirmed list delete missing confirmation flash")
	}
	h.sr.onSel("", false)
	if h.sr.title != "Orchestrator settings:" {
		t.Fatalf("Esc after confirmed list delete landed on %q", h.sr.title)
	}
}

func TestConfigMenu_TemplateDetailAndDefaultRowsNonDeletable(t *testing.T) {
	cfg := templateCatalogFixture()
	h := newTemplateMenuHarness(t, cfg)
	h.openConfigTemplatesPath(t)

	// Detail page: all rows non-deletable, but Enter on orchTplActionDelete
	// still opens the delete confirmation (exact match preserved).
	h.sr.onSel("review", true)
	if len(h.sr.options) == 0 {
		t.Fatal("detail page has no options")
	}
	for _, it := range h.sr.options {
		if !it.NonDeletable {
			t.Errorf("detail page row %q must be NonDeletable so '-' cannot emit bogus __delete__ values", it.Value)
		}
	}
	h.sr.onSel(orchTplActionDelete, true)
	if h.sr.title != "Delete template review?" {
		t.Fatalf("detail action Delete template row broken: %q", h.sr.title)
	}
	h.sr.onSel("", false)
	if h.sr.title != "Template review:" {
		t.Fatalf("cancel detail delete did not return to detail: %q", h.sr.title)
	}
	h.sr.onSel("", false)

	// Default template picker rows are all NonDeletable too.
	h.sr.onSel(orchTplActionDefault, true)
	if h.sr.title != "Default template:" {
		t.Fatalf("expected default template picker, got %q", h.sr.title)
	}
	for _, it := range h.sr.options {
		if !it.NonDeletable {
			t.Errorf("default template picker row %q should be NonDeletable", it.Value)
		}
	}
}
