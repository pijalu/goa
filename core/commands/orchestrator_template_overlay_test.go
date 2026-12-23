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

// overlayStackUI emulates the production TUI input routing that plain
// function-callback mocks miss:
//   - Every ctx.SelectOption opens a capturing selector overlay on a stack and
//     does NOT pop earlier overlays.
//   - Confirming or cancelling a selector removes ONLY that selector's overlay
//     before delivering its result (matching Selector.emit -> s.done()).
//   - ShowInput sets the main editor's pending input WITHOUT closing selector
//     overlays (matching requestMainInputWithCancel). Keystrokes go to the top
//     capturing overlay first; only when no overlay is open do they reach the
//     main editor prompt.
type overlayStackUI struct {
	t         *testing.T
	overlays  []*overlayStackEntry
	pendingIn *overlayStackInput
}

type overlayStackEntry struct {
	title string
	cb    func(string, bool)
}

type overlayStackInput struct {
	prompt  string
	current string
	cb      func(string, bool)
}

func newOverlayStackMenu(t *testing.T, cfg *config.Config, saver config.ConfigSaver) (*configMenu, *overlayStackUI) {
	t.Helper()
	ui := &overlayStackUI{t: t}
	bus := event.MakeBus(64, 64, 64, 64)
	ctx := &core.Context{Config: cfg, ConfigSaver: saver, EventBus: bus}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, onSelected func(string, bool)) {
		ui.overlays = append(ui.overlays, &overlayStackEntry{title: title, cb: onSelected})
	}
	ctx.ShowInputFunc = func(prompt, current string, onSubmit func(string, bool)) {
		ui.pendingIn = &overlayStackInput{prompt: prompt, current: current, cb: onSubmit}
	}
	return newConfigMenu(*ctx), ui
}

// chooseTop confirms value on the TOP selector overlay, like pressing Enter on
// a narrowed selector row. Removes that overlay before invoking the callback.
func (u *overlayStackUI) chooseTop(value string) {
	u.t.Helper()
	if len(u.overlays) == 0 {
		u.t.Fatalf("chooseTop(%q): no selector overlay open (pendingInput=%+v)", value, u.pendingIn)
	}
	top := u.overlays[len(u.overlays)-1]
	u.overlays = u.overlays[:len(u.overlays)-1]
	top.cb(value, true)
}

// escapeTop presses Escape on whichever surface receives input.
func (u *overlayStackUI) escapeTop() {
	u.t.Helper()
	if len(u.overlays) > 0 {
		top := u.overlays[len(u.overlays)-1]
		u.overlays = u.overlays[:len(u.overlays)-1]
		top.cb("", false)
		return
	}
	if u.pendingIn != nil {
		in := u.pendingIn
		u.pendingIn = nil
		in.cb("", false)
	}
}

// typeSubmit simulates typing text and pressing Enter on the focused input
// surface. Returns where the keystrokes went: "overlay" or "input".
// A selector receiving unmatched filter text (no matches) ignores Enter and
// keeps focus — the exact behavior seen in real PTY runs when a stale hub
// overlay remained stacked over a Role name input.
func (u *overlayStackUI) typeSubmit(text string) string {
	u.t.Helper()
	if len(u.overlays) > 0 {
		return "overlay"
	}
	if u.pendingIn != nil {
		in := u.pendingIn
		u.pendingIn = nil
		in.cb(text, true)
		return "input"
	}
	u.t.Fatalf("typeSubmit(%q): no input target (overlays=%d)", text, len(u.overlays))
	return ""
}

func (u *overlayStackUI) topTitle() string {
	u.t.Helper()
	if len(u.overlays) == 0 {
		return "<no overlay>"
	}
	return u.overlays[len(u.overlays)-1].title
}

func (u *overlayStackUI) assertSingleHubOrInput(t *testing.T, stage string) {
	t.Helper()
	if len(u.overlays) > 1 {
		t.Fatalf("%s: %d selector overlays stacked (top=%q); want at most 1", stage, len(u.overlays), u.topTitle())
	}
	if u.pendingIn != nil && len(u.overlays) > 0 {
		t.Fatalf("%s: input prompt %q open while %d selector overlay(s) still capture input (top=%q)",
			stage, u.pendingIn.prompt, len(u.overlays), u.topTitle())
	}
}

func TestTemplateEditor_SequentialRoleAddKeepsSingleOverlay(t *testing.T) {
	rec := &templateWriteRecorder{}
	m, ui := newOverlayStackMenu(t, templateCatalogFixture(), rec)

	if err := m.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	ui.chooseTop("orchestrator")
	ui.chooseTop("templates")
	ui.chooseTop(orchTplActionNew)
	if ui.pendingIn == nil || ui.pendingIn.prompt != "Template ID:" {
		t.Fatalf("expected Template ID prompt, got %+v (overlays=%d)", ui.pendingIn, len(ui.overlays))
	}
	ui.assertSingleHubOrInput(t, "id prompt")
	ui.typeSubmit("gamma-new")
	ui.assertSingleHubOrInput(t, "initial create roles list")
	if ui.topTitle() != roleListTitle("gamma-new") {
		t.Fatalf("expected roles list before topology, got %q", ui.topTitle())
	}

	addRoleWithRealInputRouting(t, ui, "orchestrator", "m1", "xhigh")
	ui.assertSingleHubOrInput(t, "after first role")
	addRoleWithRealInputRouting(t, ui, "worker", "m2", "medium")
	ui.assertSingleHubOrInput(t, "after second role")

	ui.chooseTop(":done")
	ui.assertSingleHubOrInput(t, "topology after roles list")
	if ui.topTitle() != "Template topology:" {
		t.Fatalf("expected topology picker after roles list Done, got %q", ui.topTitle())
	}
	ui.chooseTop("hub")
	ui.assertSingleHubOrInput(t, "initial hub")

	ui.chooseTop("__save__")
	ui.assertSingleHubOrInput(t, "after save")
	if rec.totalWrites() != 1 {
		t.Fatalf("expected exactly 1 persistence write, got %d", rec.totalWrites())
	}
	if ui.topTitle() != "Orchestrator templates:" {
		t.Fatalf("expected return to templates list after save, got %q", ui.topTitle())
	}
}

func addRoleWithRealInputRouting(t *testing.T, ui *overlayStackUI, name, modelID, thinking string) {
	t.Helper()
	openKnownRoleDropdownForAdd(t, ui)
	pickKnownOrCustomRoleName(t, ui, name)
	pickRoleModelAndThinkingWithRouting(t, ui, name, modelID, thinking)
	pickCustomRolePromptAndAssertList(t, ui, name)
}

func openKnownRoleDropdownForAdd(t *testing.T, ui *overlayStackUI) {
	t.Helper()
	ui.chooseTop("__add__")
	ui.assertSingleHubOrInput(t, "known role dropdown")
	if !strings.HasPrefix(ui.topTitle(), "Add role (") {
		t.Fatalf("expected Add role (...) dropdown, got %q", ui.topTitle())
	}
}

func submitViaMainInputWithRouting(t *testing.T, ui *overlayStackUI, wantPrompt, text string) {
	t.Helper()
	ui.assertSingleHubOrInput(t, "input prompt "+wantPrompt)
	if ui.pendingIn == nil || ui.pendingIn.prompt != wantPrompt {
		t.Fatalf("expected prompt %q, got %+v", wantPrompt, ui.pendingIn)
	}
	if where := ui.typeSubmit(text); where != "input" {
		t.Fatalf("%q went to %s instead of main editor (overlays=%d, top=%q, pending=%+v)",
			text, where, len(ui.overlays), ui.topTitle(), ui.pendingIn)
	}
}

func pickKnownOrCustomRoleName(t *testing.T, ui *overlayStackUI, name string) {
	t.Helper()
	if name == rolePresetOrchestrator || name == rolePresetReviewer || name == rolePresetExecutor {
		ui.chooseTop(name)
		return
	}
	ui.chooseTop(rolePromptValueCustom)
	submitViaMainInputWithRouting(t, ui, "Role name:", name)
}

func pickRoleModelAndThinkingWithRouting(t *testing.T, ui *overlayStackUI, name, modelID, thinking string) {
	t.Helper()
	if ui.topTitle() != "Role model ("+name+"):" {
		t.Fatalf("expected Role model (%s) selector, got %q", name, ui.topTitle())
	}
	ui.assertSingleHubOrInput(t, "model picker for "+name)
	ui.chooseTop(modelID)
	ui.assertSingleHubOrInput(t, "thinking picker for "+name)
	wantThink := "Role thinking level (" + name + "):"
	if ui.topTitle() != wantThink {
		t.Fatalf("expected %q after model selection, got %q", wantThink, ui.topTitle())
	}
	ui.chooseTop(thinking)
}

func pickCustomRolePromptAndAssertList(t *testing.T, ui *overlayStackUI, name string) {
	t.Helper()
	ui.assertSingleHubOrInput(t, "prompt preset selector for "+name)
	if ui.topTitle() != "Role prompt ("+name+"):" {
		t.Fatalf("expected role prompt preset selector after thinking for %s, got %q", name, ui.topTitle())
	}
	ui.chooseTop(rolePromptValueCustom)
	submitViaMainInputWithRouting(t, ui, "Custom role prompt ("+name+"):", "Prompt for "+name)
	ui.assertSingleHubOrInput(t, "roles list after role prompt for "+name)
	if !strings.HasPrefix(ui.topTitle(), "Template roles (") {
		t.Fatalf("expected roles list after role prompt for %s, got %q", name, ui.topTitle())
	}
}

func TestTemplateEditor_ExistingRoleModelEditKeepsSingleOverlay(t *testing.T) {
	rec := &templateWriteRecorder{}
	cfg := templateCatalogFixture()
	cfg.Orchestrator.Templates["edit-me"] = cfg.Orchestrator.Templates["review"]
	m, ui := newOverlayStackMenu(t, cfg, rec)

	if err := m.showRoot(); err != nil {
		t.Fatalf("showRoot: %v", err)
	}
	ui.chooseTop("orchestrator")
	ui.chooseTop("templates")
	ui.chooseTop("edit-me")
	ui.chooseTop(orchTplActionEdit)
	ui.assertSingleHubOrInput(t, "edit hub")

	ui.chooseTop("roles")
	ui.assertSingleHubOrInput(t, "roles list")
	ui.chooseTop("role:worker")
	ui.assertSingleHubOrInput(t, "role editor")
	ui.chooseTop("model")
	ui.assertSingleHubOrInput(t, "role model picker")
	ui.chooseTop("m1")
	ui.assertSingleHubOrInput(t, "role editor after model change")

	// Role edit must have updated draft (m1), and prompt edit must reach input.
	if len(ui.overlays) != 1 || ui.topTitle() != "Role worker:" {
		t.Fatalf("expected Role worker: selector on top, got %q (overlays=%d)", ui.topTitle(), len(ui.overlays))
	}
	ui.chooseTop("thinking")
	ui.chooseTop("medium")
	ui.assertSingleHubOrInput(t, "role editor after thinking")
	ui.chooseTop("back")
	ui.assertSingleHubOrInput(t, "back to roles list")
	ui.chooseTop(":done")
	ui.assertSingleHubOrInput(t, "back to hub")

	// Cancel editing hub must land on detail with one selector and write nothing.
	ui.escapeTop()
	ui.assertSingleHubOrInput(t, "after hub cancel")
	if strings.TrimSpace(ui.topTitle()) != "Template edit-me:" {
		t.Fatalf("expected detail page after cancelling edit, got %q", ui.topTitle())
	}
	if rec.totalWrites() != 0 {
		t.Fatalf("cancelled edit must write 0 times, got %d", rec.totalWrites())
	}
}
