// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
)

const appReviewMockAPI agenticprovider.Api = "team-gated-review-app-mock"

var (
	appReviewMockMu sync.Mutex
	appReviewMockFn func(ctx context.Context, model agenticprovider.Model, msgs []agenticprovider.Message) string
)

type appReviewMockProvider struct{}

func (appReviewMockProvider) API() agenticprovider.Api { return appReviewMockAPI }

func (appReviewMockProvider) Stream(m agenticprovider.Model, c agenticprovider.Context, _ agenticprovider.StreamOptions) (*agenticprovider.AssistantMessageEventStream, error) {
	out := agenticprovider.NewAssistantMessageEventStream(64)
	go func() {
		appReviewMockMu.Lock()
		fn := appReviewMockFn
		appReviewMockMu.Unlock()
		text := "ok\nVERDICT: APPROVE"
		if fn != nil {
			text = fn(c.GoContext(), m, c.Messages)
		}
		out.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextStart, ContentIndex: 0})
		out.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextDelta, ContentIndex: 0, Delta: text})
		out.Push(agenticprovider.AssistantMessageEvent{Type: agenticprovider.EventTextEnd, ContentIndex: 0})
		out.End(&agenticprovider.AssistantMessage{
			Content: []agenticprovider.ContentBlock{{Type: agenticprovider.ContentBlockText, Text: text}},
		})
	}()
	return out, nil
}

func (appReviewMockProvider) StreamSimple(m agenticprovider.Model, c agenticprovider.Context, o agenticprovider.SimpleStreamOptions) (*agenticprovider.AssistantMessageEventStream, error) {
	return appReviewMockProvider{}.Stream(m, c, agenticprovider.BuildSimpleOptions(m, o))
}

func init() {
	agenticprovider.RegisterApiProvider(appReviewMockProvider{})
}

func setAppReviewMock(fn func(context.Context, agenticprovider.Model, []agenticprovider.Message) string) {
	appReviewMockMu.Lock()
	appReviewMockFn = fn
	appReviewMockMu.Unlock()
}

func newReviewPoolForAppTest() *multiagent.AgentPool {
	m := agenticprovider.Model{ID: "def", Api: appReviewMockAPI, Provider: agenticprovider.ProviderCustom, InputTypes: []string{"text"}}
	pool := multiagent.NewAgentPool(m, agenticprovider.StreamOptions{}, nil)
	pool.ModelFactory = func(modelName string) (agenticprovider.Model, error) {
		return agenticprovider.Model{ID: modelName, Name: modelName, Api: appReviewMockAPI, Provider: agenticprovider.ProviderCustom, InputTypes: []string{"text"}}, nil
	}
	return pool
}

func reviewTeamDef(review string, reviewers map[string]string, triggers []string, quorum string) config.TeamDefinition {
	members := map[string]config.TeamMember{
		"lead": {Model: "m-main", Role: config.TeamRoleMain},
	}
	for name, model := range reviewers {
		members[name] = config.TeamMember{Model: model, Role: config.TeamRoleReviewer}
	}
	return config.TeamDefinition{
		Members:     members,
		Review:      review,
		ReviewGates: config.TeamReviewGates{Triggers: triggers, Quorum: quorum},
	}
}

func TestTeamGatedReviewWiredToTeamTriggersAndReviewers(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	setAppReviewMock(func(_ context.Context, m agenticprovider.Model, _ []agenticprovider.Message) string {
		mu.Lock()
		calls[m.ID]++
		mu.Unlock()
		return "clean\nVERDICT: APPROVE"
	})
	defer setAppReviewMock(nil)

	cfg := &config.Config{ActiveProvider: "p1", ActiveModel: "m-main"}
	pool := newReviewPoolForAppTest()
	orch := multiagent.NewForegroundOrchestrator(pool)
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(32, 32, 32, 32), "")
	am.SetForegroundOrchestrator(orch)
	rc := &teamReviewController{am: am, orch: orch, pool: pool}
	tm := team.NewManager(cfg, &teamSessionController{cfg: cfg, am: am}, &teamPoolConfigurer{pool: pool}, rc, &teamMemberApplier{cfg: cfg}, nil)

	defA := reviewTeamDef("gated", map[string]string{"rev-one": "rev-one", "rev-two": "rev-two"}, []string{"turn_end", "run_complete"}, "all")
	defB := reviewTeamDef("gated", map[string]string{"rev-three": "rev-three"}, []string{"goal_turn"}, "any")
	cfg.Teams.Definitions = map[string]config.TeamDefinition{"team-a": defA, "team-b": defB}

	// Switch 10 times between teams: hook/gate reads live active gate, never stacks.
	for i := 0; i < 5; i++ {
		if err := tm.Activate("team-a"); err != nil {
			t.Fatalf("Activate team-a: %v", err)
		}
		if err := tm.Activate("team-b"); err != nil {
			t.Fatalf("Activate team-b: %v", err)
		}
	}
	if err := tm.Activate("team-a"); err != nil {
		t.Fatalf("final Activate team-a: %v", err)
	}
	if orch.Mode() != multiagent.WorkflowCompanionGated {
		t.Fatalf("orch mode = %v, want WorkflowCompanionGated", orch.Mode())
	}
	gate := orch.ReviewGate()
	if gate == nil {
		t.Fatal("gated review did not attach ReviewGate to orchestrator")
	}
	if gate.Quorum != "all" || len(gate.Reviewers) != 2 {
		t.Fatalf("gate quorum/reviewers = %q/%v, want all across 2 reviewers", gate.Quorum, gate.Reviewers)
	}
	rrTool := &multiagent.RequestReviewTool{Pool: pool, Enabled: false}
	if rrTool.IsEnabled() {
		t.Fatal("precondition: request_review disabled")
	}

	done := make(chan multiagent.ReviewRoundResult, 1)
	origDeliver := gate.Deliver
	gate.Deliver = func(ctx context.Context, res multiagent.ReviewRoundResult) {
		if origDeliver != nil {
			origDeliver(ctx, res)
		}
		done <- res
	}
	if !gate.HandleSignal(context.Background(), multiagent.TriggerSignal{Kind: multiagent.KindTurnBoundary, TurnIndex: 100, MainOutput: "work done"}) {
		t.Fatal("turn boundary signal did not trigger review")
	}
	select {
	case res := <-done:
		if !res.Pass || len(res.Results) != 2 {
			t.Fatalf("round result = %+v", res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("review round did not complete")
	}
	mu.Lock()
	gotCalls := map[string]int{}
	for k, v := range calls {
		gotCalls[k] = v
	}
	mu.Unlock()
	// team-b's reviewer must not have run; team-a's two reviewers each ran once.
	if gotCalls["rev-three"] != 0 || gotCalls["rev-one"] != 1 || gotCalls["rev-two"] != 1 {
		t.Fatalf("reviewer model calls = %v", gotCalls)
	}

	// Switch to goal_turn-only team: interactive turn signal ignored, goal turn fires once.
	if err := tm.Activate("team-b"); err != nil {
		t.Fatalf("Activate team-b again: %v", err)
	}
	gateB := orch.ReviewGate()
	if gateB == gate {
		t.Fatal("team switch did not rebuild ReviewGate for new triggers")
	}
	if gateB.HandleSignal(context.Background(), multiagent.TriggerSignal{Kind: multiagent.KindTurnBoundary, TurnIndex: 101, GoalTurn: false}) {
		t.Fatal("goal_turn trigger fired on non-goal turn")
	}
}

func TestGatedReviewDeliversConsolidatedFeedbackAppendOnly(t *testing.T) {
	setAppReviewMock(func(_ context.Context, m agenticprovider.Model, _ []agenticprovider.Message) string {
		if strings.Contains(m.ID, "beta-reviewer") {
			return "Minor style nit\nVERDICT: APPROVE"
		}
		return "Race on cache map\nVERDICT: REQUEST_CHANGES"
	})
	defer setAppReviewMock(nil)

	cfg := &config.Config{ActiveProvider: "p1", ActiveModel: "m-main"}
	pool := newReviewPoolForAppTest()
	orch := multiagent.NewForegroundOrchestrator(pool)
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(32, 32, 32, 32), "")
	am.SetForegroundOrchestrator(orch)
	orch.SetAgentBus(am.AgentBus())
	pool.SetAgentBus(am.AgentBus())
	mainMdl := agenticprovider.Model{ID: "m-main", Api: appReviewMockAPI, Provider: agenticprovider.ProviderCustom, InputTypes: []string{"text"}}
	if _, err := am.StartSession(mainMdl, agenticprovider.StreamOptions{}, "BASE", nil, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	defer am.StopSession()
	mainAgent := am.CurrentAgent()
	mainAgent.SetHistory([]agentic.Message{
		{Type: agentic.Content, Role: agentic.System, Content: "BASE"},
		{Type: agentic.Content, Role: agentic.User, Content: "prior question"},
		{Type: agentic.Content, Role: agentic.Assistant, Content: "prior answer"},
	})
	before := append([]agentic.Message(nil), mainAgent.GetHistory()...)

	rc := &teamReviewController{am: am, orch: orch, pool: pool}
	def := reviewTeamDef("gated", map[string]string{"alpha-reviewer": "alpha-reviewer", "beta-reviewer": "beta-reviewer"}, []string{"run_complete"}, "all")
	if err := rc.ApplyReviewDefinition(def); err != nil {
		t.Fatalf("ApplyReviewDefinition: %v", err)
	}
	gate := orch.ReviewGate()

	// Failing round delivers consolidated feedback via bus -> main agent append-only.
	turnDone := make(chan struct{}, 4)
	removeObs := mainAgent.AddObserver(agentic.OutputObserverFunc(func(ev agentic.OutputEvent) {
		if ev.Type == agentic.EventEnd {
			select {
			case turnDone <- struct{}{}:
			default:
			}
		}
	}))
	defer removeObs()

	if !gate.HandleSignal(context.Background(), multiagent.TriggerSignal{Kind: multiagent.KindRunComplete, RunID: "r1", MainOutput: "main output"}) {
		t.Fatal("expected failing review round to run")
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("main agent never received/digested review feedback turn")
	}
	got := mainAgent.GetHistory()
	if len(got) <= len(before) || !reflect.DeepEqual(got[:len(before)], before) {
		t.Fatalf("history prefix rewritten: before len=%d after len=%d", len(before), len(got))
	}
	foundFeedback := false
	for _, m := range got[len(before):] {
		if strings.Contains(m.Content, "Race on cache map") || strings.Contains(m.Content, "alpha-reviewer") {
			foundFeedback = true
		}
	}
	if !foundFeedback {
		t.Fatalf("consolidated feedback text not appended to main history: %+v", got[len(before):])
	}

	// Pass round is silent; cancelled round delivers nothing.
	passBefore := mainAgent.GetHistory()
	setAppReviewMock(func(context.Context, agenticprovider.Model, []agenticprovider.Message) string {
		return "all good\nVERDICT: APPROVE"
	})
	if !gate.HandleSignal(context.Background(), multiagent.TriggerSignal{Kind: multiagent.KindRunComplete, RunID: "r2", MainOutput: "more"}) {
		t.Fatal("expected pass round to run")
	}
	if after := mainAgent.GetHistory(); !reflect.DeepEqual(after, passBefore) {
		t.Fatal("passing review round must not inject a main-agent message")
	}
	rc.deliverGatedResult(context.Background(), multiagent.ReviewRoundResult{Pass: true, Feedback: ""})
	if after := mainAgent.GetHistory(); !reflect.DeepEqual(after, passBefore) {
		t.Fatal("pass result delivered feedback")
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rc.deliverGatedResult(cctx, multiagent.ReviewRoundResult{Pass: false, Feedback: "cancelled round feedback"})
	if after := mainAgent.GetHistory(); !reflect.DeepEqual(after, passBefore) {
		t.Fatal("cancelled review delivered feedback")
	}
}

func TestMultiReviewerTeamReviewUsesAllReviewersAndQuorum(t *testing.T) {
	setAppReviewMock(func(_ context.Context, m agenticprovider.Model, _ []agenticprovider.Message) string {
		if strings.Contains(m.ID, "rev-a") {
			return "Needs guard clause\nVERDICT: REQUEST_CHANGES"
		}
		return "Looks fine\nVERDICT: APPROVE"
	})
	defer setAppReviewMock(nil)

	pool := newReviewPoolForAppTest()
	pool.SetConfig("rev-a", multiagent.AgentConfig{ModelName: "rev-a"})
	pool.SetConfig("rev-b", multiagent.AgentConfig{ModelName: "rev-b"})
	pool.SetConfig("companion", multiagent.AgentConfig{ModelName: "companion-m"})
	orch := multiagent.NewForegroundOrchestrator(pool)
	bus := agentic.NewAgentBus()
	mainInbox, err := bus.Register("main")
	if err != nil {
		t.Fatalf("register main: %v", err)
	}
	pool.SetAgentBus(bus)
	orch.SetAgentBus(bus)
	rr := &multiagent.RequestReviewTool{Pool: pool, Orchestrator: orch, Enabled: true}
	rc := &teamReviewController{am: nil, orch: orch, pool: pool, requestReviewTool: rr}

	def := reviewTeamDef("agent", map[string]string{"rev-a": "rev-a", "rev-b": "rev-b"}, nil, "all")
	if err := rc.ApplyReviewDefinition(def); err != nil {
		t.Fatalf("ApplyReviewDefinition agent: %v", err)
	}
	out, err := rr.Execute(`{"content":"review my patch"}`)
	if err != nil {
		t.Fatalf("request_review under team agent policy err: %v", err)
	}
	if !strings.Contains(out, "Needs guard clause") || !strings.Contains(out, "rev-a") {
		t.Fatalf("expected consolidated change-request tool result, got %q", out)
	}
	select {
	case m := <-mainInbox:
		t.Fatalf("team request_review must not double-send via sendToMain: %+v", m)
	default:
	}

	// Quorum any passes because rev-b approves.
	defAny := reviewTeamDef("agent", map[string]string{"rev-a": "rev-a", "rev-b": "rev-b"}, nil, "any")
	if err := rc.ApplyReviewDefinition(defAny); err != nil {
		t.Fatalf("ApplyReviewDefinition any: %v", err)
	}
	out, err = rr.Execute(`{"content":"review my patch"}`)
	if err != nil {
		t.Fatalf("any request_review err: %v", err)
	}
	if strings.Contains(out, "Needs guard clause") || strings.TrimSpace(out) == "" {
		t.Fatalf("any quorum should pass and return brief approval tool result, got %q", out)
	}
	// Non-companion reviewer output must carry verdict markers? No — tool result is aggregated summary.

	// Deactivate -> non-team request_review reverts to single-companion sendToMain behavior.
	if err := rc.ApplyReview("off", nil); err != nil {
		t.Fatalf("ApplyReview off: %v", err)
	}
	setAppReviewMock(func(context.Context, agenticprovider.Model, []agenticprovider.Message) string {
		return "companion review"
	})
	out, err = rr.Execute(`{"content":"review my patch"}`)
	if err != nil {
		t.Fatalf("non-team request_review err: %v", err)
	}
	var ack map[string]string
	if err := json.Unmarshal([]byte(out), &ack); err != nil || ack["status"] != "review_complete" {
		t.Fatalf("non-team request_review should return legacy ack JSON, got %q (err=%v)", out, err)
	}
	select {
	case <-mainInbox:
	case <-time.After(2 * time.Second):
		t.Fatal("non-team request_review did not send companion message to main bus")
	}
}

func TestTeamReviewLifecycleHooksSingleSubscriptionAndBoundaries(t *testing.T) {
	var revCalls atomic.Int32
	var passReview atomic.Bool
	callCh := make(chan struct{}, 16)
	setAppReviewMock(func(_ context.Context, m agenticprovider.Model, _ []agenticprovider.Message) string {
		if m.ID == "rev-one" {
			revCalls.Add(1)
			select {
			case callCh <- struct{}{}:
			default:
			}
			if !passReview.Load() {
				return "Parser still drops errors\nVERDICT: REQUEST_CHANGES"
			}
		}
		return "ok\nVERDICT: APPROVE"
	})
	defer setAppReviewMock(nil)

	cfg := &config.Config{
		ActiveProvider: "p1", ActiveModel: "m-main",
		Models: []config.ModelConfig{
			{ID: "m-main", ProviderID: "p1", Model: "m-main"},
			{ID: "rev-one", ProviderID: "p1", Model: "rev-one"},
		},
	}
	pool := newReviewPoolForAppTest()
	orch := multiagent.NewForegroundOrchestrator(pool)
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(32, 32, 32, 32), "")
	am.SetForegroundOrchestrator(orch)
	gm := &core.GoalManager{Mode: goal.NewGoalMode(nil, nil, nil, nil)}
	gm.Mode.SetDoneGate(goal.DoneGateVerify)

	rc := &teamReviewController{am: am, orch: orch, pool: pool}
	tm := team.NewManager(cfg, &teamSessionController{cfg: cfg, am: am}, &teamPoolConfigurer{pool: pool}, rc, &teamMemberApplier{cfg: cfg}, nil)
	defGC := reviewTeamDef("gated", map[string]string{"rev-one": "rev-one"}, []string{"goal_complete"}, "all")
	defRC := reviewTeamDef("gated", map[string]string{"rev-one": "rev-one"}, []string{"run_complete"}, "all")
	cfg.Teams.Definitions = map[string]config.TeamDefinition{"gc-team": defGC, "rc-team": defRC}

	subs := &subsystems{
		cfg: cfg, agentMgr: am, foregroundOrch: orch, goalManager: gm,
		teamManager: tm, agentPool: pool, projectDir: t.TempDir(),
	}
	wireTeamReviewRuntime(subs)
	for i := 0; i < 10; i++ {
		if err := tm.Activate("gc-team"); err != nil {
			t.Fatalf("Activate gc-team: %v", err)
		}
	}

	crit := "parser tests green"
	if _, err := gm.Mode.CreateGoal(goal.CreateGoalInput{Objective: "fix parser", CompletionCriterion: &crit}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	ev := "finished parser"
	res, err := gm.Mode.RequestComplete(context.Background(), goal.GoalReasonInput{Reason: &ev}, goal.GoalActorModel)
	if err != nil || res.Outcome != goal.CompleteVerifyFailed || res.Failure == nil {
		t.Fatalf("expected goal_complete rejection, got %+v err=%v", res, err)
	}
	if !strings.Contains(res.Failure.Detail, "Parser still drops errors") || gm.Mode.GetActiveGoal() == nil {
		t.Fatalf("goal_complete rejection detail/state wrong: %+v", res.Failure)
	}
	if got := revCalls.Load(); got != 1 {
		t.Fatalf("rev-one called %d times for one RequestComplete after 10 team switches (stacked subscriptions?)", got)
	}

	// Pass -> done-gate challenge issues AFTER review (not pre-consumed by rejected attempt).
	passReview.Store(true)
	res, err = gm.Mode.RequestComplete(context.Background(), goal.GoalReasonInput{Reason: &ev}, goal.GoalActorModel)
	if err != nil || res.Outcome != goal.CompleteChallenged {
		t.Fatalf("expected challenge after review pass, got %+v err=%v", res, err)
	}
	if gm.Mode.GetActiveGoal() == nil {
		t.Fatal("goal unexpectedly closed on challenge")
	}

	// Team without goal_complete trigger: model complete runs NO review.
	if _, err := gm.Mode.RequestComplete(context.Background(), goal.GoalReasonInput{Reason: &ev}, goal.GoalActorUser); err != nil {
		t.Fatalf("user close goal: %v", err)
	}
	if err := tm.Activate("rc-team"); err != nil {
		t.Fatalf("Activate rc-team: %v", err)
	}
	if _, err := gm.Mode.CreateGoal(goal.CreateGoalInput{Objective: "second", CompletionCriterion: &crit}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal 2: %v", err)
	}
	beforeCalls := revCalls.Load()
	passReview.Store(false)
	if res, err := gm.Mode.RequestComplete(context.Background(), goal.GoalReasonInput{Reason: &ev}, goal.GoalActorModel); err != nil || res.Outcome != goal.CompleteChallenged {
		t.Fatalf("unexpected outcome on team without goal_complete: %+v err=%v", res, err)
	}
	if revCalls.Load() != beforeCalls {
		t.Fatal("goal_complete ran on team whose triggers omit goal_complete")
	}

	// run_complete via real workflow-run finish callback (async, err==nil only, deduped).
	if emitTeamRunCompleteSignal(subs, "rc-team", "err-run", context.Canceled) {
		t.Fatal("failed run must not emit run_complete review signal")
	}
	_, cancel, startErr := tm.StartWorkflowRun("rc-team", context.Background())
	if startErr != nil {
		t.Fatalf("StartWorkflowRun: %v", startErr)
	}
	defer cancel()
	for {
		select {
		case <-callCh:
		default:
			goto drained
		}
	}

drained:
	tm.FinishWorkflowRun("rc-team", nil)
	select {
	case <-callCh:
	case <-time.After(3 * time.Second):
		t.Fatal("workflow run finish did not trigger run_complete review round")
	}
}

func TestDefaultGitHEADInTempRepoAndNonRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	if got := defaultGitHEAD(context.Background(), dir); got != "" {
		t.Fatalf("non-git dir HEAD = %q, want empty", got)
	}
	for _, args := range [][]string{
		{"init"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "commit", "--allow-empty", "-m", "one"},
	} {
		cmd := exec.Command("git", append([]string{"-C", filepath.Clean(dir)}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	h1 := defaultGitHEAD(context.Background(), dir)
	if len(h1) != 40 {
		t.Fatalf("HEAD = %q", h1)
	}
}
