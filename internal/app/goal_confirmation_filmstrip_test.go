// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/webui"
)

// TestFilmstrip_GoalMutationConfirmPromptRenders renders the REAL interactive
// confirmation prompt (the same engine.ShowSelector path a live session uses)
// through the production TUI engine on a virtual terminal, and asserts what the
// user actually sees: the prompt names the exact goal ID and the requested
// mutation, and offers only Confirm / Cancel.
func TestFilmstrip_GoalMutationConfirmPromptRenders(t *testing.T) {
	const cols, rows = 100, 24
	vt := webui.NewVirtualTerminal(cols, rows)
	sc := newUIScenarioTerm(t, vt, cols, rows)

	req := goal.MutationRequest{
		Op:     goal.MutationCancelAll,
		GoalID: "goal-9f1c2d3e",
		Name:   "minty.otter",
		Detail: "objective: ship the tracker",
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- sc.app.goalMutationConfirmer(sc.engine)(ctx, req) }()

	rendered := waitForScreen(t, vt, sc.engine, "Confirm goal operation?")
	for _, want := range []string{"Confirm goal operation?", "goal-9f1c2d3e", "delete every queued goal", "Confirm", "Cancel"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("confirmation prompt missing %q; screen:\n%s", want, rendered)
		}
	}

	// Aborting the pending prompt (interrupted turn) must DENY the mutation.
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("an aborted confirmation must not authorize the mutation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("confirmation prompt did not return after context cancellation")
	}
}

// waitForScreen renders until want appears on the virtual terminal (or the
// deadline expires) and returns the final screen text.
func waitForScreen(t *testing.T, vt *webui.VirtualTerminal, engine renderer, want string) string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		engine.RenderNow()
		screen := vt.Grid().Text()
		if strings.Contains(screen, want) || time.Now().After(deadline) {
			return screen
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// renderer is the slice of the TUI engine the filmstrip needs.
type renderer interface{ RenderNow() []string }
