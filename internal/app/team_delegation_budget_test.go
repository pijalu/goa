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

func delegationTeamDef(deleg string) config.TeamDefinition {
	return config.TeamDefinition{
		Members: map[string]config.TeamMember{
			"lead":   {Model: "m-main", Role: config.TeamRoleMain},
			"helper": {Model: "w-model", Role: config.TeamRoleWorker},
		},
		Review:     config.TeamReviewAgent,
		Delegation: deleg,
	}
}

func assertTeamDelegationState(t *testing.T, subs *subsystems, am *core.AgentManager, dt *multiagent.DelegateTool, wantAllowed bool, phase string) {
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
		return
	}
	if err == nil || !strings.Contains(err.Error(), "delegation is disabled by active team 'off-team' (delegation: off)") {
		t.Fatalf("%s: expected delegation disabled error naming team, got err=%v", phase, err)
	}
}

func assertOffTeamDelegationScope(t *testing.T, tm *team.Manager, subs *subsystems, am *core.AgentManager, dt *multiagent.DelegateTool, pool *multiagent.AgentPool) {
	t.Helper()
	assertTeamDelegationState(t, subs, am, dt, true, "no team")
	if err := tm.Activate("off-team"); err != nil {
		t.Fatalf("Activate off-team: %v", err)
	}
	assertTeamDelegationState(t, subs, am, dt, false, "off-team active")
	if !agentDrivenToolAvailabilityFn(subs)("request_review") {
		t.Fatal("request_review must remain available when delegation: off (only delegate_to is scoped)")
	}
	if _, err := dt.Execute(`{"agent":"coder","task":"x"}`); err == nil || !strings.Contains(err.Error(), "delegation is disabled by active team 'off-team' (delegation: off)") {
		t.Fatalf("built-in target delegation must also be blocked by team delegation: off, got err=%v", err)
	}
	if pool.RoleConfig("helper").ModelName == "" {
		t.Fatal("worker helper lost pool registration under delegation: off")
	}
}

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
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"off-team":   delegationTeamDef(config.TeamDelegationOff),
		"agent-team": delegationTeamDef(config.TeamDelegationAgent),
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

	beforeRuns := workerRuns.Load()
	assertOffTeamDelegationScope(t, tm, subs, am, dt, pool)
	assertDelegationToggleAndRestore(t, tm, subs, am, dt)
	if workerRuns.Load() <= beforeRuns {
		t.Fatal("allowed delegation turns never executed on worker pool agent")
	}
}

func assertDelegationToggleAndRestore(t *testing.T, tm *team.Manager, subs *subsystems, am *core.AgentManager, dt *multiagent.DelegateTool) {
	t.Helper()
	if err := tm.Activate("agent-team"); err != nil {
		t.Fatalf("Activate agent-team: %v", err)
	}
	assertTeamDelegationState(t, subs, am, dt, true, "agent-team active")
	if err := tm.Activate("off-team"); err != nil {
		t.Fatalf("re-Activate off-team: %v", err)
	}
	assertTeamDelegationState(t, subs, am, dt, false, "off-team re-active")
	if err := tm.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	assertTeamDelegationState(t, subs, am, dt, true, "after Deactivate")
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

func budgetTeamDef(model string, budget int) config.TeamDefinition {
	return config.TeamDefinition{
		Members:  map[string]config.TeamMember{"lead": {Model: model, Role: config.TeamRoleMain}},
		Review:   config.TeamReviewOff,
		Defaults: config.TeamDefaults{TurnBudget: budget},
	}
}

func mustCreateGoalWithBudget(t *testing.T, mode *goal.GoalMode, in goal.CreateGoalInput, wantBudget int) {
	t.Helper()
	snap, err := mode.CreateGoal(in, goal.GoalActorUser)
	if err != nil {
		t.Fatalf("CreateGoal %q: %v", in.Objective, err)
	}
	requireGoalTurnBudget(t, snap, wantBudget)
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
	cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"budget-team":  budgetTeamDef("m-main", 12),
		"other-budget": budgetTeamDef("m-alt", 5),
		"inherit-team": budgetTeamDef("m-main", 0),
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

	assertActiveTeamSessionBudgets(t, mode, tm)
	assertExistingGoalBudgetKeptOnSwitch(t, mode, tm)
	assertInheritAndExplicitBudgetPrecedence(t, mode, tm)
	assertDeactivateRestoresSessionBudget(t, cfg, mode, tm)
}

func assertActiveTeamSessionBudgets(t *testing.T, mode *goal.GoalMode, tm *team.Manager) {
	t.Helper()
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
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "unbound on budget-team"}, 12)
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "bound budget-team", Team: "budget-team", Replace: true}, 12)
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "bound inherit-team", Team: "inherit-team", Replace: true}, 7)
}

func assertExistingGoalBudgetKeptOnSwitch(t *testing.T, mode *goal.GoalMode, tm *team.Manager) {
	t.Helper()
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "keep me", Replace: true}, 12)
	if err := tm.Activate("other-budget"); err != nil {
		t.Fatalf("Activate other-budget: %v", err)
	}
	cur := mode.GetActiveGoal()
	if cur == nil {
		t.Fatal("existing goal budget changed on team switch: goal missing")
	}
	requireGoalTurnBudget(t, *cur, 12)
}

func assertInheritAndExplicitBudgetPrecedence(t *testing.T, mode *goal.GoalMode, tm *team.Manager) {
	t.Helper()
	if err := tm.Activate("inherit-team"); err != nil {
		t.Fatalf("Activate inherit-team: %v", err)
	}
	if got := mode.SessionTurnBudget(); got != 0 {
		t.Fatalf("SessionTurnBudget on inherit-team = %d, want 0", got)
	}
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "unbound on inherit-team", Replace: true}, 7)

	n20 := 20
	if _, err := mode.SetBudgetLimits(goal.GoalBudgetLimits{TurnBudget: &n20}, goal.GoalActorUser); err != nil {
		t.Fatalf("SetBudgetLimits: %v", err)
	}
	if err := tm.Activate("budget-team"); err != nil {
		t.Fatalf("Activate budget-team for set_budget check: %v", err)
	}
	cur := mode.GetActiveGoal()
	if cur == nil {
		t.Fatal("explicit set_budget overridden by team switch: goal missing")
	}
	requireGoalTurnBudget(t, *cur, 20)
}

func assertDeactivateRestoresSessionBudget(t *testing.T, cfg *config.Config, mode *goal.GoalMode, tm *team.Manager) {
	t.Helper()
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
	mustCreateGoalWithBudget(t, mode, goal.CreateGoalInput{Objective: "after deactivate", Replace: true}, 7)
}
