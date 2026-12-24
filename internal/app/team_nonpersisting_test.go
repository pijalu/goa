// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/team"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/provider"
)

type teamSessionRig struct {
	cfg     *config.Config
	pm      *provider.ProviderManager
	am      *core.AgentManager
	ss      *core.StateStore
	dir     string
	pool    *multiagent.AgentPool
	orch    *multiagent.ForegroundOrchestrator
	tm      *team.Manager
	turnEvs *atomic.Int32
}

func newTeamSessionRig(t *testing.T, userAD bool) *teamSessionRig {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		ActiveProvider: "prov-a",
		ActiveModel:    "model-a",
		Providers: []config.ProviderConfig{
			{ID: "prov-a", Name: "prov-a", Endpoint: "http://127.0.0.1:9/v1", API: "openai-completions"},
			{ID: "prov-b", Name: "prov-b", Endpoint: "http://127.0.0.1:9/v1", API: "openai-completions"},
		},
		Models: []config.ModelConfig{
			{ID: "model-a", ProviderID: "prov-a", Model: "model-a-api", ThinkingLevel: "low"},
			{ID: "model-b", ProviderID: "prov-b", Model: "model-b-api"},
			{ID: "model-rev", ProviderID: "prov-a", Model: "model-rev-api"},
		},
		Teams: config.TeamsConfig{
			Definitions: map[string]config.TeamDefinition{
				"rev-agent": {
					Main:      &config.TeamMember{Model: "model-b", ThinkingLevel: "high"},
					Companion: &config.TeamMember{Model: "model-rev"},
					Review:    "agent",
				},
				"rev-off": {
					Main:    &config.TeamMember{Model: "model-b"},
					Review:  "off",
					Members: nil,
				},
			},
		},
	}
	// Canonical members map requires single main; rev-off uses shorthand Main only (valid).
	pm := provider.NewProviderManager(cfg)
	am := core.NewAgentManager(cfg, nil, nil, core.NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(64, 64, 64, 64), "")
	ss := core.NewStateStore(dir)
	am.SetStateStore(ss)
	pool := multiagent.NewAgentPool(agenticprovider.Model{ID: "model-a-api", Provider: "prov-a", Api: agenticprovider.ApiOpenAICompletions}, agenticprovider.StreamOptions{}, nil)
	orch := multiagent.NewForegroundOrchestrator(pool)
	am.SetForegroundOrchestrator(orch)

	am.SetMode(internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomySolo})
	if err := am.SetThinkingLevel("low"); err != nil {
		t.Fatalf("seed SetThinkingLevel: %v", err)
	}
	if err := am.SetAgentDrivenEnabled(userAD); err != nil {
		t.Fatalf("seed SetAgentDrivenEnabled: %v", err)
	}
	mdl := agenticprovider.Model{ID: "model-a-api", Provider: "prov-a", Api: agenticprovider.ApiOpenAICompletions}
	if _, err := am.StartSession(mdl, agenticprovider.StreamOptions{}, "RIG BASE PROMPT", nil, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	agent := am.CurrentAgent()
	agent.SetHistory([]agentic.Message{
		{Type: agentic.Content, Role: agentic.System, Content: "RIG BASE PROMPT"},
		{Type: agentic.Content, Role: agentic.User, Content: "prior question"},
		{Type: agentic.Content, Role: agentic.Assistant, Content: "prior answer"},
	})
	var turnEvs atomic.Int32
	agent.AddObserver(agentic.OutputObserverFunc(func(ev agentic.OutputEvent) {
		if ev.Type == agentic.EventContent || ev.Type == agentic.EventToolCall {
			turnEvs.Add(1)
		}
	}))

	sess := &teamSessionController{cfg: cfg, pm: pm, am: am}
	tm := team.NewManager(cfg, sess, &teamPoolConfigurer{pool: pool}, &teamReviewController{am: am, orch: orch}, &teamMemberApplier{cfg: cfg, modeRegistry: nil}, nil)
	return &teamSessionRig{cfg: cfg, pm: pm, am: am, ss: ss, dir: dir, pool: pool, orch: orch, tm: tm, turnEvs: &turnEvs}
}

func (r *teamSessionRig) persistedState(t *testing.T) (core.SessionStateSnapshot, []byte) {
	t.Helper()
	snap, err := r.ss.Load()
	if err != nil {
		t.Fatalf("ss.Load: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(r.dir, ".goa", "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	return snap, data
}

func cloneRigHistory(msgs []agentic.Message) []agentic.Message {
	out := make([]agentic.Message, len(msgs))
	copy(out, msgs)
	return out
}

func assertRigPersistedUnchanged(t *testing.T, r *teamSessionRig, snap core.SessionStateSnapshot, raw []byte) {
	t.Helper()
	gotSnap, gotRaw := r.persistedState(t)
	if !reflect.DeepEqual(gotSnap, snap) || !bytes.Equal(gotRaw, raw) {
		t.Fatalf("stateStore persisted state changed:\nbefore=%+v\nafter=%+v", snap, gotSnap)
	}
}

func TestTeamReviewPoliciesDoNotPersistAgentDrivenFlagOrRewriteHistory(t *testing.T) {
	policies := []struct {
		policy   string
		wantMode multiagent.WorkflowMode
		wantADOn bool
	}{
		{team.ReviewApplyAgent, multiagent.WorkflowAgentDriven, true},
		{team.ReviewApplyFramework, multiagent.WorkflowCompanionMinor, false},
		{team.ReviewApplyGated, multiagent.WorkflowCompanionGated, false},
		{team.ReviewApplyOff, multiagent.WorkflowInactive, false},
	}
	users := []struct {
		name string
		ad   bool
	}{{"user AD false", false}, {"user AD true", true}}

	for _, u := range users {
		for _, p := range policies {
			name := u.name + " / policy " + p.policy
			t.Run(name, func(t *testing.T) { runReviewPolicyCase(t, u.ad, p.policy, p.wantMode, p.wantADOn) })
		}
	}
}

func runReviewPolicyCase(t *testing.T, userAD bool, policy string, wantMode multiagent.WorkflowMode, wantADOn bool) {
	r := applyReviewAndAssertSessionOnly(t, userAD, policy, wantMode, wantADOn)
	checkReviewPolicyFreshRigRestore(t, userAD)
	checkReviewPolicySnapshotRestoreAfterApply(t, r, userAD)
}

func applyReviewAndAssertSessionOnly(t *testing.T, userAD bool, policy string, wantMode multiagent.WorkflowMode, wantADOn bool) *teamSessionRig {
	t.Helper()
	r := newTeamSessionRig(t, userAD)
	beforeSnap, beforeRaw := r.persistedState(t)
	beforeHist := cloneRigHistory(r.am.CurrentAgent().GetHistory())

	rc := &teamReviewController{am: r.am, orch: r.orch}
	if err := rc.ApplyReview(policy, []string{"turn_end"}); err != nil {
		t.Fatalf("ApplyReview(%s): %v", policy, err)
	}
	assertRigPersistedUnchanged(t, r, beforeSnap, beforeRaw)
	if got := r.am.CurrentAgent().GetHistory(); !reflect.DeepEqual(got, beforeHist) {
		t.Fatalf("ApplyReview(%s) rewrote history: before=%+v after=%+v", policy, beforeHist, got)
	}
	if got := r.orch.Mode(); got != wantMode {
		t.Errorf("ApplyReview(%s) orch mode = %v, want %v", policy, got, wantMode)
	}
	if got := r.am.AgentDrivenEnabled(); got != wantADOn {
		t.Errorf("ApplyReview(%s) runtime AgentDriven = %v, want %v", policy, got, wantADOn)
	}
	gotCur, gotTriggers := rc.CurrentReview()
	if policy == team.ReviewApplyOff {
		if gotCur != "" {
			t.Errorf("CurrentReview() after off = %q, want empty", gotCur)
		}
	} else if gotCur != policy {
		t.Errorf("CurrentReview() after %s = %q, want %q (triggers=%v)", policy, gotCur, policy, gotTriggers)
	}
	return r
}

func checkReviewPolicyFreshRigRestore(t *testing.T, userAD bool) {
	t.Helper()
	// Fresh rig: Activate→Deactivate with no prior policy call restores the user's original AD.
	fresh := newTeamSessionRig(t, userAD)
	freshSnap, freshRaw := fresh.persistedState(t)
	if err := fresh.tm.Activate("rev-agent"); err != nil {
		t.Fatalf("fresh Activate(rev-agent): %v", err)
	}
	if got := fresh.am.AgentDrivenEnabled(); !got {
		t.Errorf("fresh Activate(rev-agent) runtime AD = false, want true for review: agent team")
	}
	if err := fresh.tm.Deactivate(); err != nil {
		t.Fatalf("fresh Deactivate: %v", err)
	}
	if got := fresh.am.AgentDrivenEnabled(); got != userAD {
		t.Errorf("fresh Activate->Deactivate AgentDriven = %v, want original user %v", got, userAD)
	}
	assertRigPersistedUnchanged(t, fresh, freshSnap, freshRaw)
}

func checkReviewPolicySnapshotRestoreAfterApply(t *testing.T, r *teamSessionRig, userAD bool) {
	t.Helper()
	beforeSnap, beforeRaw := r.persistedState(t)
	beforeHist := cloneRigHistory(r.am.CurrentAgent().GetHistory())
	// After an earlier ApplyReview already changed runtime AD, TeamManager snapshot
	// captures and restores the exact pre-Activate state (and disk stays untouched).
	preActivateAD := r.am.AgentDrivenEnabled()
	if err := r.tm.Activate("rev-agent"); err != nil {
		t.Fatalf("Activate(rev-agent): %v", err)
	}
	if got := r.am.AgentDrivenEnabled(); !got {
		t.Errorf("Activate(rev-agent) runtime AD = false, want true")
	}
	if err := r.tm.Deactivate(); err != nil {
		t.Fatalf("Deactivate: %v", err)
	}
	if got := r.am.AgentDrivenEnabled(); got != preActivateAD {
		t.Errorf("after TeamManager Activate->Deactivate AgentDriven = %v, want pre-Activate %v", got, preActivateAD)
	}
	assertRigPersistedUnchanged(t, r, beforeSnap, beforeRaw)
	if got := r.am.CurrentAgent().GetHistory(); !reflect.DeepEqual(got, beforeHist) {
		t.Errorf("TeamManager Activate->Deactivate changed history")
	}
}

func TestTeamActivationStartsNoModelTurnAndAppendsNoMessages(t *testing.T) {
	r := newTeamSessionRig(t, false)
	beforeSnap, beforeRaw := r.persistedState(t)
	beforeHist := cloneRigHistory(r.am.CurrentAgent().GetHistory())
	beforeTurns := r.turnEvs.Load()

	if err := r.tm.Activate("rev-agent"); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	if r.am.IsRunning() {
		t.Fatal("team activation started a running model turn")
	}
	if got := r.turnEvs.Load(); got != beforeTurns {
		t.Fatalf("team activation emitted model output events: got %d new events, want 0", got-beforeTurns)
	}
	afterHist := r.am.CurrentAgent().GetHistory()
	if !reflect.DeepEqual(afterHist, beforeHist) {
		t.Fatalf("team activation appended/modified history messages:\nbefore=%+v\nafter=%+v", beforeHist, afterHist)
	}
	assertRigPersistedUnchanged(t, r, beforeSnap, beforeRaw)
}
