// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/tools"
	goaltools "github.com/pijalu/goa/tools/goal"
	"github.com/pijalu/goa/tui"
)

// goalToolForTest registers the startup goal tool and returns it.
func goalToolForTest(t *testing.T) (*tools.ToolRegistry, *goaltools.GoalTool) {
	t.Helper()
	reg := tools.NewToolRegistry()
	gm := core.NewGoalManager(t.TempDir(), core.GoalDependencies{})
	registerGoalTools(reg, gm, func() bool { return true }, nil, nil, nil, nil)
	tool, ok := reg.Get("goal")
	if !ok {
		t.Fatal("goal tool not registered")
	}
	gt, ok := tool.(*goaltools.GoalTool)
	if !ok {
		t.Fatalf("registered goal tool has type %T", tool)
	}
	return reg, gt
}

// TestAttachGoalMutator_WiresUserConfirmation: the host hook reaches the
// registered tool, which is what turns the fail-closed default into an
// interactive confirmation.
func TestAttachGoalMutator_WiresUserConfirmation(t *testing.T) {
	reg, gt := goalToolForTest(t)
	if gt.Confirm != nil {
		t.Fatal("startup registration must leave the goal tool fail-closed")
	}

	calls := 0
	attachGoalMutator(reg, func(_ context.Context, _ goal.MutationRequest) error {
		calls++
		return nil
	})
	if gt.Confirm == nil {
		t.Fatal("attachGoalMutator must install the confirmer")
	}
	if err := gt.Confirm(context.Background(), goal.MutationRequest{Op: goal.MutationCancel}); err != nil {
		t.Fatalf("confirmer: %v", err)
	}
	if calls != 1 {
		t.Fatalf("confirmer calls = %d, want 1", calls)
	}
}

// TestAttachGoalMutator_NilStaysFailClosed: headless runs never get a hook, so
// the tool must keep refusing dangerous mutations.
func TestAttachGoalMutator_NilStaysFailClosed(t *testing.T) {
	reg, gt := goalToolForTest(t)
	attachGoalMutator(reg, nil)
	if gt.Confirm != nil {
		t.Fatal("nil confirmer must not be installed")
	}
	attachGoalMutator(nil, func(context.Context, goal.MutationRequest) error { return nil }) // must not panic
}

// TestGoalMutationDialogItems pins the prompt: two answers (confirm/cancel), no
// "always allow", and a description naming the exact goal ID and mutation.
func TestGoalMutationDialogItems(t *testing.T) {
	req := goal.MutationRequest{
		Op:     goal.MutationCancelAll,
		GoalID: "goal-abc123",
		Name:   "minty.otter",
		Detail: "objective: ship the tracker",
	}
	items := goalMutationDialogItems(req)
	if len(items) != 2 {
		t.Fatalf("items = %d, want exactly 2 (confirm/cancel)", len(items))
	}
	if items[0].Value != goalMutationConfirmValue || items[1].Value != goalMutationCancelValue {
		t.Fatalf("items = %+v, want confirm then cancel", items)
	}
	desc := items[0].Description
	for _, want := range []string{"goal-abc123", "delete every queued goal", "ship the tracker"} {
		if !strings.Contains(desc, want) {
			t.Errorf("confirm description = %q, want substring %q", desc, want)
		}
	}
	for _, banned := range []string{"always", "remember"} {
		if strings.Contains(strings.ToLower(desc), banned) {
			t.Errorf("confirmation must not offer a standing permission: %q", desc)
		}
	}
}

// TestGoalMutationConfirmer_NoEngineFailsClosed: without a TUI there is no user
// to ask, so the confirmer must refuse instead of approving silently.
func TestGoalMutationConfirmer_NoEngineFailsClosed(t *testing.T) {
	confirm := (&App{}).goalMutationConfirmer(nil)
	if err := confirm(context.Background(), goal.MutationRequest{Op: goal.MutationCancel}); err == nil {
		t.Fatal("no engine must refuse the mutation")
	}
}

// TestGoalMutationConfirmer_CancelledContextRefuses: an aborted turn cancels
// the pending prompt; that must never read as an approval.
func TestGoalMutationConfirmer_CancelledContextRefuses(t *testing.T) {
	term := &testTerminal{w: 80, h: 24}
	engine := tui.NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start failed: %v", err)
	}
	t.Cleanup(engine.Stop)

	confirm := (&App{}).goalMutationConfirmer(engine)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := confirm(ctx, goal.MutationRequest{Op: goal.MutationCancel}); err == nil {
		t.Fatal("cancelled prompt must refuse the mutation")
	}
}
