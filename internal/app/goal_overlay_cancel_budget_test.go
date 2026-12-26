// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/team"
)

type pauseOnRunAgent struct{}

func (pauseOnRunAgent) Run(_ context.Context, _ string) error {
	return errors.New("pause after first turn")
}

// TestBoundGoalOverlayTeardownRestoresSessionTeamAndDefaultBudget reproduces
// the exact e2e failure chain with the real TeamManager and session controller:
// session team budget-team (turn_budget 2), bound goal to gated-team (budget 5)
// applies overlay 5, goal pauses, goal is cancelled -> overlay must be removed,
// manual team switch to pair-simple must succeed, and the next unbound goal must
// inherit goals.default_turn_budget (8), not the leaked overlay's 5.
func TestBoundGoalOverlayTeardownRestoresSessionTeamAndDefaultBudget(t *testing.T) {
	r := newTeamSessionRig(t, true)
	r.cfg.Teams.Definitions["budget-team"] = config.TeamDefinition{
		Main:     &config.TeamMember{Model: "model-b"},
		Review:   "off",
		Defaults: config.TeamDefaults{TurnBudget: 2},
	}
	r.cfg.Teams.Definitions["gated-team"] = config.TeamDefinition{
		Main:     &config.TeamMember{Model: "model-b"},
		Review:   "off",
		Defaults: config.TeamDefaults{TurnBudget: 5},
	}
	r.cfg.Teams.Definitions["pair-simple"] = config.TeamDefinition{
		Main:   &config.TeamMember{Model: "model-a"},
		Review: "off",
	}

	mode := goal.NewGoalMode(nil, nil, nil, nil)
	mode.SetDefaultTurnBudget(8)
	sess := &teamSessionController{cfg: r.cfg, pm: r.pm, am: r.am, goalMode: mode}
	tm := team.NewManager(r.cfg, sess, &teamPoolConfigurer{pool: r.pool},
		&teamReviewController{am: r.am, orch: r.orch}, &teamMemberApplier{cfg: r.cfg, modeRegistry: nil}, nil)
	wireTeamTurnBudgetRuntime(&subsystems{teamManager: tm, goalManager: &core.GoalManager{Mode: mode}})

	driver := &core.GoalDriver{
		Mode:        mode,
		Agent:       pauseOnRunAgent{},
		TeamOverlay: tm,
	}

	activateTeamAndCheckBudget(t, tm, mode, "budget-team", 2)
	mustCreateBoundGoal(t, mode, "bound to gated", "gated-team", 5)

	_ = driver.Drive(context.Background())
	assertTeamAndBudget(t, tm, mode, "gated-team", 5)
	assertGoalPaused(t, mode)

	// The goal is paused (Drive has already exited); cancelling it via the same
	// Mode.CancelGoal path /goal:cancel uses must remove the overlay immediately.
	if _, err := mode.CancelGoal(goal.GoalActorUser); err != nil {
		t.Fatalf("CancelGoal: %v", err)
	}
	assertSessionTeamRestoredAfterOverlay(t, tm, mode)
	activateTeamAndCheckBudget(t, tm, mode, "pair-simple", 0)

	mustCreateBoundGoal(t, mode, "unbound default budget", "", 8)
}

func activateTeamAndCheckBudget(t *testing.T, tm *team.Manager, mode *goal.GoalMode, name string, wantBudget int) {
	t.Helper()
	if err := tm.Activate(name); err != nil {
		t.Fatalf("Activate %s: %v", name, err)
	}
	if got := mode.SessionTurnBudget(); got != wantBudget {
		t.Fatalf("session turn budget after %s = %d, want %d", name, got, wantBudget)
	}
}

func mustCreateBoundGoal(t *testing.T, mode *goal.GoalMode, objective, boundTeam string, wantBudget int) {
	t.Helper()
	snap, err := mode.CreateGoal(goal.CreateGoalInput{Objective: objective, Team: boundTeam, Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal %s: %v", boundTeam, err)
	}
	if snap.Budget.TurnBudget == nil || *snap.Budget.TurnBudget != wantBudget {
		t.Fatalf("goal %q turn budget = %+v, want %d", objective, snap.Budget.TurnBudget, wantBudget)
	}
}

func assertTeamAndBudget(t *testing.T, tm *team.Manager, mode *goal.GoalMode, wantTeam string, wantBudget int) {
	t.Helper()
	if got := tm.OverlayTeam(); got != wantTeam {
		t.Fatalf("overlay team = %q, want %q", got, wantTeam)
	}
	if got := mode.SessionTurnBudget(); got != wantBudget {
		t.Fatalf("session turn budget with overlay %q = %d, want %d", wantTeam, got, wantBudget)
	}
}

func assertSessionTeamRestoredAfterOverlay(t *testing.T, tm *team.Manager, mode *goal.GoalMode) {
	t.Helper()
	assertTeamAndBudget(t, tm, mode, "", 2)
	if got := tm.Active(); got != "budget-team" {
		t.Fatalf("session team after overlay removal = %q, want budget-team", got)
	}
}

func assertGoalPaused(t *testing.T, mode *goal.GoalMode) {
	t.Helper()
	if g := mode.GetGoal().Goal; g == nil || g.Status != goal.GoalPaused {
		t.Fatalf("expected goal paused after driver turn error, got %+v", g)
	}
}
