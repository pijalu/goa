// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

// templateWriteRecorder records every persistence write call so tests can
// assert "save once on commit" and "zero writer calls on cancel/invalid".
type templateWriteRecorder struct {
	config.ConfigSaver // nil embedded interface: only overridden methods used
	homeFieldPaths     [][]string
	homeFieldValues    []any
	deleteHomePaths    [][]string
	otherWrites        int
	saveErr            error
}

func (r *templateWriteRecorder) SaveHomeFieldValue(path []string, value any) error {
	r.homeFieldPaths = append(r.homeFieldPaths, append([]string(nil), path...))
	r.homeFieldValues = append(r.homeFieldValues, value)
	return r.saveErr
}

func (r *templateWriteRecorder) DeleteHomeField(path []string) error {
	r.deleteHomePaths = append(r.deleteHomePaths, append([]string(nil), path...))
	return r.saveErr
}

func (r *templateWriteRecorder) Save(cfg *config.Config) error {
	r.otherWrites++
	return r.saveErr
}

func (r *templateWriteRecorder) totalWrites() int {
	return len(r.homeFieldPaths) + len(r.deleteHomePaths) + r.otherWrites
}

type templateMenuHarness struct {
	cfg   *config.Config
	ctx   *core.Context
	sr    *selectRecorder
	ir    *inputRecorder
	menu  *configMenu
	rec   *templateWriteRecorder
	buses *event.Bus
}

func newTemplateMenuHarness(t *testing.T, cfg *config.Config) *templateMenuHarness {
	t.Helper()
	return newTemplateMenuHarnessWithSaver(t, cfg, &templateWriteRecorder{})
}

func newTemplateMenuHarnessWithSaver(t *testing.T, cfg *config.Config, saver config.ConfigSaver) *templateMenuHarness {
	t.Helper()
	if cfg == nil {
		cfg = templateCatalogFixture()
	}
	bus := event.MakeBus(64, 64, 64, 64)
	sr := &selectRecorder{}
	ir := &inputRecorder{}
	ctx := &core.Context{
		Config:      cfg,
		ConfigSaver: saver,
		EventBus:    bus,
	}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		sr.title = title
		sr.options = options
		sr.current = current
		sr.onSel = onSelected
	}
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		ir.prompt = prompt
		ir.current = current
		ir.onSub = onSubmit
	}
	m := newConfigMenu(*ctx)
	h := &templateMenuHarness{cfg: cfg, ctx: ctx, sr: sr, ir: ir, menu: m, buses: bus, rec: &templateWriteRecorder{}}
	if rec, ok := saver.(*templateWriteRecorder); ok {
		h.rec = rec
	}
	return h
}

// openConfigTemplatesPath navigates the real /config history stack:
// Settings -> Orchestrator settings -> Orchestrator templates.
func (h *templateMenuHarness) openConfigTemplatesPath(t *testing.T) {
	t.Helper()
	if err := h.menu.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	h.sr.onSel("orchestrator", true)
	if h.sr.title != "Orchestrator settings:" {
		t.Fatalf("expected Orchestrator settings page, got %q", h.sr.title)
	}
	h.sr.onSel("templates", true)
	if h.sr.title != "Orchestrator templates:" {
		t.Fatalf("expected Orchestrator templates page, got %q", h.sr.title)
	}
}

func findSelectorOption(items []tui.SelectorItem, value string) *tui.SelectorItem {
	for i := range items {
		if items[i].Value == value {
			return &items[i]
		}
	}
	return nil
}

func selectorValues(items []tui.SelectorItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Value
	}
	return out
}

func flashesContain(flashes []string, substr string) bool {
	for _, f := range flashes {
		if strings.Contains(f, substr) {
			return true
		}
	}
	return false
}
