// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
)

func TestTeamDelegationOffBlocksDelegateToAndReEnableRestores(t *testing.T) {
	var workerRuns atomic.Int32
	setAppReviewMock(func(_ context.Context, _ agenticprovider.Model, _ []agenticprovider.Message) string {
		workerRuns.Add(1)
		return "worker done"
	})
	defer setAppReviewMock(nil)

	cfg := &config.Config{
		ActiveProvider: "p1", ActiveModel: "m-main",
		Models: []config.ModelConfig{
			{ID: "m-main", ProviderID: "p1", Model: "m-main"},
			{ID: "w-model", ProviderID: "p1", Model: "w-model"},
		},
	}
	mkTeam := func(deleg string) config.TeamDefinition {
		return config.TeamDefinition{
			Members: map[string]config.TeamMember{
				"lead":   {Model: "m-main", Role: config.TeamRoleMain},
				"helper": {Model: "w-model", Role: config.TeamRoleWorker},
			},
			Review:     config.TeamReviewAgent,
			Delegation: deleg,
		}
	}
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"off-team":   mkTeam(config.TeamDelegationOff),
		"agent-team": mkTeam(config.TeamDelegationAgent),
	}

	pool := newReviewPoolForAppTest()
	orch := multiagent.NewForegroundOrchestrator(pool)
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(32, 32, 32, 32), "")
	am.SetForegroundOrchestrator(orch)
	dt := &multiagent.DelegateTool{Pool: pool, Orchestrator: orch, Enabled: true}
	dt.SetRoleNamesFunc(func() []string { return []string{"helper"} })
	pool.SetConfig("helper", multiagent.AgentConfig{ModelName: "w-model"})
	rr := &multiagent.RequestReviewTool{Pool: pool, Orchestrator: orch, Enabled: true}
	tr := tools.NewToolRegistry()
	tr.Register(dt)
	tr.Register(rr)

	sess := &teamSessionController{cfg: cfg, am: am}
	tm := team.NewManager(cfg, sess, &teamPoolConfigurer{pool: pool}, &teamReviewController{am: am, orch: orch, pool: pool}, &teamMemberApplier{cfg: cfg}, nil)
	subs := &subsystems{
		cfg: cfg, agentMgr: am, agentPool: pool, delegateTool: dt, requestReviewTool: rr,
		toolRegistry: tr, teamManager: tm, foregroundOrch: orch,
	}
	if err := am.SetAgentDrivenEnabled(true); err != nil {
		t.Fatalf("SetAgentDrivenEnabled: %v", err)
	}
	am.SetTools([]agentic.Tool{dt, rr})
	wireTeamDelegationRuntime(subs)

	assertDelegation := func(wantAllowed bool, phase string) {
		t.Helper()
		avail := agentDrivenToolAvailabilityFn(subs)("delegate_to")
		if avail != wantAllowed {
			t.Fatalf("%s: availability(delegate_to) = %v, want %v", phase, avail, wantAllowed)
		}
		am.SetToolAvailabilityFunc(agentDrivenToolAvailabilityFn(subs))
		promptHasDT := strings.Contains(am.SystemPrompt(), "delegate_to")
		if promptHasDT != wantAllowed {
			t.Fatalf("%s: system prompt delegate_to presence = %v, want %v (prompt=%q)", phase, promptHasDT, wantAllowed, am.SystemPrompt())
		}
		out, err := dt.Execute(`{"agent":"helper","task":"build thing"}`)
		if wantAllowed {
			if err != nil {
				t.Fatalf("%s: expected delegate_to allowed, got err=%v out=%s", phase, err, out)
			}
		} else {
			if err == nil || !strings.Contains(err.Error(), "delegation is disabled by active team 'off-team' (delegation: off)") {
				t.Fatalf("%s: expected delegation disabled error naming team, got err=%v", phase, err)
			}
		}
	}

	beforeRuns := workerRuns.Load()
	assertDelegation(true, "no team")
	// Built-in target also blocked under delegation: off, but workers stay pool-registered.
	if err := tm.Activate("off-team"); err != nil {
		t.Fatalf("Activate off-team: %v", err)
	}
	assertDelegation(false, "off-team active")
	if !agentDrivenToolAvailabilityFn(subs)("request_review") {
		t.Fatal("request_review must remain available when delegation: off (only delegate_to is scoped)")
	}
	if _, err := dt.Execute(`{"agent":"coder","task":"x"}`); err == nil || !strings.Contains(err.Error(), "delegation is disabled by active team 'off-team' (delegation: off)") {
		t.Fatalf("built-in target delegation must also be blocked by team delegation: off, got err=%v", err)
	}
	// Workers remain pool-registered for orchestrator runs.
	if pool.RoleConfig("helper").ModelName == "" {
		t.Fatal("worker helper lost pool registration under delegation: off")
	}

	if err := tm.Activate("agent-team"); err != nil {
		t.Fatalf("Activate agent-team: %v", err)
	}
	assertDelegation(true, "agent-team active")
	if err := tm.Activate("off-team"); err != nil {
		t.Fatalf("re-Activate off-team: %v", err)
	}
	assertDelegation(false, "off-team re-active")
	if err := tm.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	assertDelegation(true, "after Deactivate")
	if workerRuns.Load() <= beforeRuns {
		t.Fatal("allowed delegation turns never executed on worker pool agent")
	}
}

func requireGoalTurnBudget(t *testing.T, snap goal.GoalSnapshot, want int) {
	t.Helper()
	if want == 0 {
		if snap.Budget.TurnBudget != nil {
			t.Fatalf("goal %q TurnBudget = %d, want nil", snap.Name, *snap.Budget.TurnBudget)
		}
		return
	}
	if snap.Budget.TurnBudget == nil || *snap.Budget.TurnBudget != want {
		got := -1
		if snap.Budget.TurnBudget != nil {
			got = *snap.Budget.TurnBudget
		}
		t.Fatalf("goal %q TurnBudget = %d, want %d", snap.Name, got, want)
	}
}

func TestTeamTurnBudgetAppliesToGoalsAndRestoresOnDeactivate(t *testing.T) {
	cfg := &config.Config{
		ActiveProvider: "p1", ActiveModel: "m-main",
		Models: []config.ModelConfig{
			{ID: "m-main", ProviderID: "p1", Model: "m-main"},
			{ID: "m-alt", ProviderID: "p1", Model: "m-alt"},
		},
	}
	cfg.Goals.DefaultTurnBudget = 7
	mkTeam := func(model string, budget int) config.TeamDefinition {
		return config.TeamDefinition{
			Members:  map[string]config.TeamMember{"lead": {Model: model, Role: config.TeamRoleMain}},
			Review:   config.TeamReviewOff,
			Defaults: config.TeamDefaults{TurnBudget: budget},
		}
	}
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"budget-team":  mkTeam("m-main", 12),
		"other-budget": mkTeam("m-alt", 5),
		"inherit-team": mkTeam("m-main", 0),
	}

	mode := goal.NewGoalMode(nil, nil, nil, nil)
	mode.SetDefaultTurnBudget(cfg.Goals.DefaultTurnBudget)
	pool := newReviewPoolForAppTest()
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(32, 32, 32, 32), "")
	sess := &teamSessionController{cfg: cfg, am: am, goalMode: mode}
	tm := team.NewManager(cfg, sess, &teamPoolConfigurer{pool: pool}, &teamReviewController{am: am, pool: pool}, &teamMemberApplier{cfg: cfg}, nil)
	subs := &subsystems{
		cfg: cfg, agentMgr: am, goalManager: &core.GoalManager{Mode: mode}, teamManager: tm,
	}
	wireTeamTurnBudgetRuntime(subs)

	// EffectiveTurnBudget reports the active team's positive override, else goals.default_turn_budget.
	if got := tm.EffectiveTurnBudget(); got != 7 {
		t.Fatalf("no team EffectiveTurnBudget = %d, want 7", got)
	}
	if err := tm.Activate("budget-team"); err != nil {
		t.Fatalf("Activate budget-team: %v", err)
	}
	if got := tm.EffectiveTurnBudget(); got != 12 {
		t.Fatalf("budget-team EffectiveTurnBudget = %d, want 12", got)
	}
	if got := mode.SessionTurnBudget(); got != 12 {
		t.Fatalf("SessionTurnBudget under budget-team = %d, want 12", got)
	}

	s1, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "unbound on budget-team"}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal unbound: %v", err)
	}
	requireGoalTurnBudget(t, s1, 12)

	s2, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "bound budget-team", Team: "budget-team", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal bound budget-team: %v", err)
	}
	requireGoalTurnBudget(t, s2, 12)

	// turn_budget: 0 on a team means inherit goals.default_turn_budget (7).
	s3, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "bound inherit-team", Team: "inherit-team", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal bound inherit-team: %v", err)
	}
	requireGoalTurnBudget(t, s3, 7)

	// Existing goals never have their budget rewritten on team switch.
	keep, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "keep me", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal keep: %v", err)
	}
	requireGoalTurnBudget(t, keep, 12)
	if err := tm.Activate("other-budget"); err != nil {
		t.Fatalf("Activate other-budget: %v", err)
	}
	if cur := mode.GetActiveGoal(); cur == nil || cur.Budget.TurnBudget == nil || *cur.Budget.TurnBudget != 12 {
		t.Fatalf("existing goal budget changed on team switch: %+v", cur)
	}

	// Switching to turn_budget: 0 clears the session override so unbound goals fall back to 7.
	if err := tm.Activate("inherit-team"); err != nil {
		t.Fatalf("Activate inherit-team: %v", err)
	}
	if got := mode.SessionTurnBudget(); got != 0 {
		t.Fatalf("SessionTurnBudget on inherit-team = %d, want 0", got)
	}
	s4, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "unbound on inherit-team", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal inherit unbound: %v", err)
	}
	requireGoalTurnBudget(t, s4, 7)

	// Explicit set_budget wins over team session budget and survives team switches.
	n20 := 20
	if _, err := mode.SetBudgetLimits(goal.GoalBudgetLimits{TurnBudget: &n20}, goal.GoalActorUser); err != nil {
		t.Fatalf("SetBudgetLimits: %v", err)
	}
	if err := tm.Activate("budget-team"); err != nil {
		t.Fatalf("Activate budget-team for set_budget check: %v", err)
	}
	if cur := mode.GetActiveGoal(); cur == nil || cur.Budget.TurnBudget == nil || *cur.Budget.TurnBudget != 20 {
		t.Fatalf("explicit set_budget overridden by team switch: %+v", cur)
	}

	// Deactivate restores pre-team session budget; global config is never mutated.
	if err := tm.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	if got := mode.SessionTurnBudget(); got != 0 {
		t.Fatalf("SessionTurnBudget after Deactivate = %d, want 0", got)
	}
	if got := tm.EffectiveTurnBudget(); got != 7 {
		t.Fatalf("EffectiveTurnBudget after Deactivate = %d, want 7", got)
	}
	if cfg.Goals.DefaultTurnBudget != 7 {
		t.Fatalf("cfg.Goals.DefaultTurnBudget mutated to %d, want 7", cfg.Goals.DefaultTurnBudget)
	}
	s5, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "after deactivate", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal after deactivate: %v", err)
	}
	requireGoalTurnBudget(t, s5, 7)
}
