// SPDX-License-Identifier: GPL-3.0-or-later

package goal

import (
	"sync"
	"testing"
)

func turnBudgetTestTeamBudget(teamName string) int {
	switch teamName {
	case "t12":
		return 12
	case "t0":
		return 0
	}
	return 0
}

func requireSnapshotTurnBudget(t *testing.T, snap GoalSnapshot, want int) {
	t.Helper()
	if want == 0 {
		if snap.Budget.TurnBudget != nil {
			t.Fatalf("TurnBudget = %d, want nil", *snap.Budget.TurnBudget)
		}
		return
	}
	if snap.Budget.TurnBudget == nil || *snap.Budget.TurnBudget != want {
		t.Fatalf("TurnBudget = %v, want %d", snap.Budget.TurnBudget, want)
	}
}

func mustGoalSnapshot(t *testing.T, m *GoalMode, in CreateGoalInput) GoalSnapshot {
	t.Helper()
	snap, err := m.CreateGoal(in, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal %q: %v", in.Objective, err)
	}
	return snap
}

func TestGoalModeSessionAndTeamTurnBudgetPrecedence(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDefaultTurnBudget(7)
	m.SetTeamBudgetFunc(turnBudgetTestTeamBudget)

	m.SetSessionTurnBudget(12)
	if got := m.SessionTurnBudget(); got != 12 {
		t.Fatalf("SessionTurnBudget = %d, want 12", got)
	}
	requireSnapshotTurnBudget(t, mustGoalSnapshot(t, m, CreateGoalInput{Objective: "unbound session override"}), 12)
	requireSnapshotTurnBudget(t, mustGoalSnapshot(t, m, CreateGoalInput{Objective: "bound t12", Team: "t12", Replace: true}), 12)
	requireSnapshotTurnBudget(t, mustGoalSnapshot(t, m, CreateGoalInput{Objective: "bound t0 inherits default", Team: "t0", Replace: true}), 7)

	assertExplicitBudgetNotOverwrittenBySession(t, m)

	m.SetSessionTurnBudget(-4)
	if got := m.SessionTurnBudget(); got != 0 {
		t.Fatalf("negative session budget not clamped: %d", got)
	}
	requireSnapshotTurnBudget(t, mustGoalSnapshot(t, m, CreateGoalInput{Objective: "fallback default", Replace: true}), 7)

	m.SetDefaultTurnBudget(0)
	requireSnapshotTurnBudget(t, mustGoalSnapshot(t, m, CreateGoalInput{Objective: "no implicit budget", Replace: true}), 0)
}

func assertExplicitBudgetNotOverwrittenBySession(t *testing.T, m *GoalMode) {
	t.Helper()
	n33 := 33
	if _, err := m.SetBudgetLimits(GoalBudgetLimits{TurnBudget: &n33}, GoalActorUser); err != nil {
		t.Fatalf("SetBudgetLimits: %v", err)
	}
	m.SetSessionTurnBudget(9)
	if cur := m.GetActiveGoal(); cur == nil || cur.Budget.TurnBudget == nil || *cur.Budget.TurnBudget != 33 {
		t.Fatalf("set_budget overridden: %+v", cur)
	}
}

func TestGoalModeTurnBudgetSettersAreConcurrencySafe(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDefaultTurnBudget(7)
	m.SetTeamBudgetFunc(func(string) int { return 11 })

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				switch i % 4 {
				case 0:
					m.SetDefaultTurnBudget(7)
				case 1:
					m.SetSessionTurnBudget(13)
					_ = m.SessionTurnBudget()
				case 2:
					m.SetTeamBudgetFunc(func(string) int { return 11 })
				case 3:
					_, _ = m.CreateGoal(CreateGoalInput{Objective: "race", Replace: true}, GoalActorUser)
				}
			}
		}(i)
	}
	wg.Wait()
}
