// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/core/goal"
	promptgoal "github.com/pijalu/goa/prompts/goal"
)

// TestGoalInjector_GoalsEnabledPlanningGuidance covers the optional pre-goal
// planning reminder gate on GoalInjector: enabled injects GoalPlanningGuidance
// only when no goal exists, false/nil preserve legacy empty reminders, live
// closures apply immediately, and active-goal reminders are unchanged.
func TestGoalInjector_GoalsEnabledPlanningGuidance(t *testing.T) {
	t.Run("no goal with gate true returns planning guidance", testInjectorNoGoalGateEnabled)
	t.Run("no goal with gate false returns empty", testInjectorNoGoalGateDisabled)
	t.Run("no goal with nil gate preserves back-compat empty", testInjectorNoGoalGateNil)
	t.Run("live atomic toggle flips immediately", testInjectorLiveGateToggle)
	t.Run("active goal reminder unchanged by gate", testInjectorActiveGoalUnchangedByGate)
}

func requirePlanningGuidance(t *testing.T) string {
	t.Helper()
	g := promptgoal.GoalPlanningGuidance()
	if g == "" {
		t.Fatal("GoalPlanningGuidance returned empty string")
	}
	return g
}

func testInjectorNoGoalGateEnabled(t *testing.T) {
	guidance := requirePlanningGuidance(t)
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	inj := &GoalInjector{Mode: mode, GoalsEnabled: func() bool { return true }}
	rem := inj.ActiveGoalReminder()
	if rem == "" || rem != guidance {
		t.Errorf("ActiveGoalReminder = %q, want GoalPlanningGuidance (%d chars)", rem, len(guidance))
	}
	if again := inj.ActiveGoalReminder(); again != rem {
		t.Errorf("ActiveGoalReminder not byte-stable across repeated calls: %q vs %q", rem, again)
	}
	if prog := inj.ActiveGoalProgress(); prog != "" {
		t.Errorf("ActiveGoalProgress with no goal must be empty, got %q", prog)
	}
}

func testInjectorNoGoalGateDisabled(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	inj := &GoalInjector{Mode: mode, GoalsEnabled: func() bool { return false }}
	if rem := inj.ActiveGoalReminder(); rem != "" {
		t.Errorf("gate false: ActiveGoalReminder = %q, want empty", rem)
	}
	if prog := inj.ActiveGoalProgress(); prog != "" {
		t.Errorf("gate false: ActiveGoalProgress = %q, want empty", prog)
	}
}

func testInjectorNoGoalGateNil(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	inj := &GoalInjector{Mode: mode}
	if rem := inj.ActiveGoalReminder(); rem != "" {
		t.Errorf("nil gate: ActiveGoalReminder = %q, want empty (back-compat)", rem)
	}
	if prog := inj.ActiveGoalProgress(); prog != "" {
		t.Errorf("nil gate: ActiveGoalProgress = %q, want empty", prog)
	}
}

func testInjectorLiveGateToggle(t *testing.T) {
	guidance := requirePlanningGuidance(t)
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	var enabled atomic.Bool
	enabled.Store(true)
	inj := &GoalInjector{Mode: mode, GoalsEnabled: enabled.Load}

	if got := inj.ActiveGoalReminder(); got != guidance {
		t.Fatalf("initial enabled: reminder = %q, want planning guidance", got)
	}
	enabled.Store(false)
	if got := inj.ActiveGoalReminder(); got != "" {
		t.Errorf("after toggle off: reminder = %q, want empty", got)
	}
	enabled.Store(true)
	if got := inj.ActiveGoalReminder(); got != guidance {
		t.Errorf("after toggle back on: reminder = %q, want planning guidance", got)
	}
}

func testInjectorActiveGoalUnchangedByGate(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	mode.CreateGoal(goal.CreateGoalInput{Objective: "fix parser bug"}, goal.GoalActorUser)
	snap := mode.GetGoal().Goal
	if snap == nil {
		t.Fatal("expected active goal")
	}
	wantStatic := goal.BuildStaticGoalReminder(*snap)
	for _, gate := range []func() bool{nil, func() bool { return true }, func() bool { return false }} {
		inj := &GoalInjector{Mode: mode, GoalsEnabled: gate}
		if got := inj.ActiveGoalReminder(); got != wantStatic {
			t.Errorf("active goal static reminder changed by gate: got %q, want %q", got, wantStatic)
		}
	}
}
