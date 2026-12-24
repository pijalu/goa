// SPDX-License-Identifier: GPL-3.0-or-later

package goal

import (
	"sync"
	"testing"
)

func TestGoalModeSessionAndTeamTurnBudgetPrecedence(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	m.SetDefaultTurnBudget(7)
	m.SetTeamBudgetFunc(func(teamName string) int {
		switch teamName {
		case "t12":
			return 12
		case "t0":
			return 0
		}
		return 0
	})

	assertBudget := func(snap GoalSnapshot, want int) {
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

	m.SetSessionTurnBudget(12)
	if got := m.SessionTurnBudget(); got != 12 {
		t.Fatalf("SessionTurnBudget = %d, want 12", got)
	}
	s1, err := m.CreateGoal(CreateGoalInput{Objective: "unbound session override"}, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal s1: %v", err)
	}
	assertBudget(s1, 12)

	// Explicit bound team budget wins over session override; 0 inherits default.
	s2, err := m.CreateGoal(CreateGoalInput{Objective: "bound t12", Team: "t12", Replace: true}, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal s2: %v", err)
	}
	assertBudget(s2, 12)

	s3, err := m.CreateGoal(CreateGoalInput{Objective: "bound t0 inherits default", Team: "t0", Replace: true}, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal s3: %v", err)
	}
	assertBudget(s3, 7)

	// Explicit set_budget always wins and is never rewritten by session budget changes.
	n33 := 33
	if _, err := m.SetBudgetLimits(GoalBudgetLimits{TurnBudget: &n33}, GoalActorUser); err != nil {
		t.Fatalf("SetBudgetLimits: %v", err)
	}
	m.SetSessionTurnBudget(9)
	if cur := m.GetActiveGoal(); cur == nil || cur.Budget.TurnBudget == nil || *cur.Budget.TurnBudget != 33 {
		t.Fatalf("set_budget overridden: %+v", cur)
	}

	// Negative session budget clamps to 0; 0 falls back to defaultTurnBudget.
	m.SetSessionTurnBudget(-4)
	if got := m.SessionTurnBudget(); got != 0 {
		t.Fatalf("negative session budget not clamped: %d", got)
	}
	s4, err := m.CreateGoal(CreateGoalInput{Objective: "fallback default", Replace: true}, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal s4: %v", err)
	}
	assertBudget(s4, 7)

	m.SetDefaultTurnBudget(0)
	s5, err := m.CreateGoal(CreateGoalInput{Objective: "no implicit budget", Replace: true}, GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal s5: %v", err)
	}
	assertBudget(s5, 0)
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
