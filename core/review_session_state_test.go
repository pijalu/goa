// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/prompts"
)

func startReviewSessionManager(t *testing.T, ss *StateStore) (*AgentManager, []byte) {
	t.Helper()
	cfg := &config.Config{}
	sessionState := NewSessionState(internal.ModeState{Major: internal.MajorCoder})
	am := NewAgentManager(cfg, nil, nil, sessionState, event.MakeBus(32, 32, 32, 32), "")
	if ss != nil {
		am.SetStateStore(ss)
	}
	mdl := agenticprovider.Model{ID: "test-model", Api: agenticprovider.ApiOpenAICompletions}
	if _, err := am.StartSession(mdl, agenticprovider.StreamOptions{}, "BASE-SYSTEM-PROMPT", nil, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	return am, nil
}

func cloneAgentMessages(msgs []agentic.Message) []agentic.Message {
	out := make([]agentic.Message, len(msgs))
	copy(out, msgs)
	return out
}

func TestInjectCompanionReviewLeavesHistoryAppendOnlyAndPromptSingle(t *testing.T) {
	am, _ := startReviewSessionManager(t, nil)
	agent := am.CurrentAgent()
	seed := []agentic.Message{
		{Type: agentic.Content, Role: agentic.System, Content: "BASE-SYSTEM-PROMPT"},
		{Type: agentic.Content, Role: agentic.User, Content: "implement feature"},
		{Type: agentic.Content, Role: agentic.Assistant, Content: "working on it"},
		{Type: agentic.Content, Role: agentic.ToolRole, ToolCallID: "call-1", ToolName: "read", Content: "package foo"},
		// Pre-existing legacy review marker from an older session: prior
		// messages must never be removed, reordered, or replaced by toggles.
		{Type: agentic.Content, Role: agentic.System, Content: "Companion review is enabled. (legacy marker)"},
	}
	agent.SetHistory(seed)
	before := cloneAgentMessages(agent.GetHistory())
	cacheKeyBefore := agent.CacheKey()

	enabledPrompt, disabledPrompt := loadReviewPromptsForTest(t)
	for step, enabled := range []bool{true, true, false, false, true} {
		if err := am.InjectCompanionReview(enabled); err != nil {
			t.Fatalf("step %d InjectCompanionReview(%v): %v", step, enabled, err)
		}
		assertReviewInjectionStep(t, am, agent, step, enabled, before, cacheKeyBefore, enabledPrompt, disabledPrompt)
	}
}

func loadReviewPromptsForTest(t *testing.T) (string, string) {
	t.Helper()
	enabledPrompt, err := prompts.LoadCompanionReviewEnabledPrompt()
	if err != nil {
		t.Fatalf("LoadCompanionReviewEnabledPrompt: %v", err)
	}
	disabledPrompt, err := prompts.LoadCompanionReviewDisabledPrompt()
	if err != nil {
		t.Fatalf("LoadCompanionReviewDisabledPrompt: %v", err)
	}
	return strings.TrimSpace(enabledPrompt), strings.TrimSpace(disabledPrompt)
}

type reviewAgentInspector interface {
	GetHistory() []agentic.Message
	CacheKey() string
}

func assertReviewInjectionStep(t *testing.T, am *AgentManager, agent reviewAgentInspector, step int, enabled bool, before []agentic.Message, cacheKeyBefore, enabledPrompt, disabledPrompt string) {
	t.Helper()
	after := agent.GetHistory()
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("step %d InjectCompanionReview(%v) mutated history:\nbefore=%+v\nafter=%+v", step, enabled, before, after)
	}
	if got := agent.CacheKey(); got != cacheKeyBefore {
		t.Fatalf("step %d cache key changed: %q -> %q", step, cacheKeyBefore, got)
	}
	sp := am.SystemPrompt()
	agentPrompt := sp
	if spGetter, ok := any(agent).(interface{ SystemPrompt() string }); ok {
		agentPrompt = spGetter.SystemPrompt()
	}
	if agentPrompt != sp {
		t.Fatalf("step %d active agent system prompt diverged from AgentManager prompt", step)
	}
	assertReviewPromptCountAndPresence(t, step, enabled, sp, enabledPrompt, disabledPrompt)
}

func assertReviewPromptCountAndPresence(t *testing.T, step int, enabled bool, sp, enabledPrompt, disabledPrompt string) {
	t.Helper()
	if enabled {
		if strings.TrimSpace(enabledPrompt) != "" && strings.Count(sp, enabledPrompt) != 1 {
			t.Fatalf("step %d enabled review prompt count in system prompt = %d, want 1:\n%s", step, strings.Count(sp, enabledPrompt), sp)
		}
		if strings.TrimSpace(disabledPrompt) != "" && strings.Contains(sp, disabledPrompt) {
			t.Fatalf("step %d disabled review prompt still present while enabled:\n%s", step, sp)
		}
		return
	}
	if strings.Contains(sp, enabledPrompt) {
		t.Fatalf("step %d enabled review prompt still present while disabled:\n%s", step, sp)
	}
	if strings.TrimSpace(disabledPrompt) != "" && strings.Count(sp, disabledPrompt) != 1 {
		t.Fatalf("step %d disabled review prompt count = %d, want 1:\n%s", step, strings.Count(sp, disabledPrompt), sp)
	}
}

type sessionAgentDrivenApplier interface {
	SetSessionAgentDrivenEnabled(enabled bool) error
}

type sessionModeApplier interface {
	SetSessionMode(ms internal.ModeState) internal.ModeState
}

type sessionThinkingApplier interface {
	SetSessionThinkingLevel(level string) error
}

func requireSessionStateAppliers(t *testing.T, am *AgentManager) (sessionAgentDrivenApplier, sessionModeApplier, sessionThinkingApplier) {
	t.Helper()
	ad, okAD := any(am).(sessionAgentDrivenApplier)
	if !okAD {
		t.Fatal("AgentManager lacks non-persisting SetSessionAgentDrivenEnabled")
	}
	sm, okSM := any(am).(sessionModeApplier)
	if !okSM {
		t.Fatal("AgentManager lacks non-persisting SetSessionMode")
	}
	st, okST := any(am).(sessionThinkingApplier)
	if !okST {
		t.Fatal("AgentManager lacks non-persisting SetSessionThinkingLevel")
	}
	return ad, sm, st
}

func readStateFileBytes(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".goa", "state.json"))
	if err != nil {
		t.Fatalf("read state.json: %v", err)
	}
	return data
}

func assertPersistedStateUnchanged(t *testing.T, ss *StateStore, dir string, beforeSnap SessionStateSnapshot, beforeBytes []byte) {
	t.Helper()
	afterSnap, err := ss.Load()
	if err != nil {
		t.Fatalf("stateStore.Load: %v", err)
	}
	if !reflect.DeepEqual(afterSnap, beforeSnap) {
		t.Fatalf("persisted state snapshot changed by session apply:\nbefore=%+v\nafter=%+v", beforeSnap, afterSnap)
	}
	afterBytes := readStateFileBytes(t, dir)
	if !bytes.Equal(afterBytes, beforeBytes) {
		t.Fatalf("state.json bytes changed on disk by session apply:\nbefore=%s\nafter=%s", beforeBytes, afterBytes)
	}
}

func runSessionAgentDrivenCase(t *testing.T, userInitialAD bool, sessionTargetAD bool, label string) {
	dir := t.TempDir()
	ss := NewStateStore(dir)
	am, _ := startReviewSessionManager(t, ss)
	userMode := internal.ModeState{Major: internal.MajorCoder, Autonomy: internal.AutonomySolo}
	am.SetMode(userMode)
	if err := am.SetThinkingLevel("low"); err != nil {
		t.Fatalf("user SetThinkingLevel: %v", err)
	}
	if err := am.SetAgentDrivenEnabled(userInitialAD); err != nil {
		t.Fatalf("user SetAgentDrivenEnabled(%v): %v", userInitialAD, err)
	}
	// Ensure initial persisted values reflect the user's choice.
	beforeSnap, err := ss.Load()
	if err != nil {
		t.Fatalf("initial stateStore.Load: %v", err)
	}
	if beforeSnap.AgentDrivenEnabled != userInitialAD {
		t.Fatalf("seed persisted AgentDrivenEnabled = %v, want %v", beforeSnap.AgentDrivenEnabled, userInitialAD)
	}
	beforeBytes := readStateFileBytes(t, dir)

	adSetter, modeSetter, thinkSetter := requireSessionStateAppliers(t, am)
	if err := adSetter.SetSessionAgentDrivenEnabled(sessionTargetAD); err != nil {
		t.Fatalf("%s SetSessionAgentDrivenEnabled: %v", label, err)
	}
	teamMode := internal.ModeState{Major: internal.MajorPlanner, Autonomy: internal.AutonomyYolo}
	modeSetter.SetSessionMode(teamMode)
	if err := thinkSetter.SetSessionThinkingLevel("high"); err != nil {
		t.Fatalf("%s SetSessionThinkingLevel: %v", label, err)
	}

	if got := am.AgentDrivenEnabled(); got != sessionTargetAD {
		t.Errorf("%s runtime AgentDrivenEnabled = %v, want %v", label, got, sessionTargetAD)
	}
	if got := am.CurrentMode(); got.Major != teamMode.Major || got.Autonomy != teamMode.Autonomy {
		t.Errorf("%s runtime mode = %+v, want %+v", label, got, teamMode)
	}
	if got := am.GetThinkingLevel(); got != "high" {
		t.Errorf("%s runtime thinking = %q, want high", label, got)
	}
	assertPersistedStateUnchanged(t, ss, dir, beforeSnap, beforeBytes)
	restoreSessionAgentDrivenUserState(t, adSetter, modeSetter, thinkSetter, userMode, userInitialAD, label)
	assertPersistedStateUnchanged(t, ss, dir, beforeSnap, beforeBytes)
}

func restoreSessionAgentDrivenUserState(t *testing.T, adSetter sessionAgentDrivenApplier, modeSetter sessionModeApplier, thinkSetter sessionThinkingApplier, userMode internal.ModeState, userInitialAD bool, label string) {
	t.Helper()
	// Restore user mode through session setter as well (team Deactivate path):
	// still must not touch persisted state.
	modeSetter.SetSessionMode(userMode)
	if err := adSetter.SetSessionAgentDrivenEnabled(userInitialAD); err != nil {
		t.Fatalf("%s session restore SetSessionAgentDrivenEnabled: %v", label, err)
	}
	if err := thinkSetter.SetSessionThinkingLevel("low"); err != nil {
		t.Fatalf("%s session restore SetSessionThinkingLevel: %v", label, err)
	}
}

func TestSessionAgentDrivenApplyDoesNotPersistUserState(t *testing.T) {
	cases := []struct {
		name          string
		userInitialAD bool
		sessionTarget bool
	}{
		{"user true session false", true, false},
		{"user false session true", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runSessionAgentDrivenCase(t, tc.userInitialAD, tc.sessionTarget, tc.name)
		})
	}
}
