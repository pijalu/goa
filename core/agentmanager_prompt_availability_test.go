// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	agenticprovider "github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
)

func installPromptAvailabilityFn(am *AgentManager, fn func(string) bool) bool {
	if setter, ok := any(am).(interface{ SetToolAvailabilityFunc(func(string) bool) }); ok {
		setter.SetToolAvailabilityFunc(fn)
		return true
	}
	return false
}

func newPromptAvailabilityManager(t *testing.T, fn func(string) bool) *AgentManager {
	t.Helper()
	cfg := &config.Config{}
	am := NewAgentManager(cfg, nil, nil, NewSessionState(internal.ModeState{Major: internal.MajorCoder}), event.MakeBus(10, 10, 10, 10), "")
	mdl := agenticprovider.Model{ID: "test-model", Api: agenticprovider.ApiOpenAICompletions}
	base := "BASE-SYSTEM-PROMPT"
	if fn != nil {
		installPromptAvailabilityFn(am, fn)
	}
	if _, err := am.StartSession(mdl, agenticprovider.StreamOptions{}, base, nil, cfg); err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	return am
}

type promptAvailabilityCase struct {
	name          string
	reviewSet     bool
	reviewOn      bool
	agentDriven   bool
	availRR       bool
	availDT       bool
	wantRR        bool
	wantDT        bool
	wantCompBlock bool
}

func promptAvailabilityCases() []promptAvailabilityCase {
	return []promptAvailabilityCase{
		{"review enabled but tool unavailable omits review prompt", true, true, false, false, false, false, false, false},
		{"review disabled block also names request_review so omitted when unavailable", true, false, false, false, false, false, false, false},
		{"agent driven with neither tool omits all directives", false, false, true, false, false, false, false, false},
		{"agent driven with only request_review mentions only request_review", false, false, true, true, false, true, false, false},
		{"agent driven with only delegate_to mentions only delegate_to", false, false, true, false, true, false, true, false},
		{"agent driven with both tools mentions both", false, false, true, true, true, true, true, false},
		{"companion review block present when request_review available and enabled", true, true, false, true, false, true, false, true},
		{"agent driven block omitted when agent driven off even with tools available", false, false, false, true, true, false, false, false},
	}
}

func TestReviewAndAgentDrivenPromptsNeverReferenceUnavailableTools(t *testing.T) {
	for _, tc := range promptAvailabilityCases() {
		t.Run(tc.name, func(t *testing.T) { runPromptAvailabilityCase(t, tc) })
	}
}

func runPromptAvailabilityCase(t *testing.T, tc promptAvailabilityCase) {
	t.Helper()
	avail := map[string]bool{"request_review": tc.availRR, "delegate_to": tc.availDT}
	fn := func(name string) bool { return avail[name] }
	am := newPromptAvailabilityManager(t, fn)
	if tc.agentDriven {
		if err := am.modeMgr.SetAgentDrivenEnabled(true); err != nil {
			t.Fatalf("SetAgentDrivenEnabled: %v", err)
		}
	}
	if tc.reviewSet {
		if err := am.InjectCompanionReview(tc.reviewOn); err != nil {
			t.Fatalf("InjectCompanionReview: %v", err)
		}
	}
	// Refresh prompt after setting mode/companion state via availability setter.
	installPromptAvailabilityFn(am, fn)
	p := am.SystemPrompt()
	assertPromptToolMentions(t, p, "request_review", tc.wantRR)
	assertPromptToolMentions(t, p, "delegate_to", tc.wantDT)
	if tc.wantCompBlock && !strings.Contains(p, "Companion review is enabled") {
		t.Errorf("expected companion review enabled block when request_review available; prompt:\n%s", p)
	}
	if !tc.availRR && strings.Contains(p, "Companion review is ") {
		t.Errorf("companion review block emitted although request_review unavailable:\n%s", p)
	}
}

func TestReviewPromptLegacyBehaviorWithoutAvailabilityCallback(t *testing.T) {
	am := newPromptAvailabilityManager(t, nil)
	if err := am.InjectCompanionReview(true); err != nil {
		t.Fatalf("InjectCompanionReview: %v", err)
	}
	if err := am.modeMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatalf("SetAgentDrivenEnabled: %v", err)
	}
	// Legacy path recomputes via InjectCompanionReview (non-availability path).
	if err := am.InjectCompanionReview(true); err != nil {
		t.Fatalf("InjectCompanionReview 2: %v", err)
	}
	p := am.SystemPrompt()
	assertPromptToolMentions(t, p, "request_review", true)
	assertPromptToolMentions(t, p, "delegate_to", true)
}

func TestToolAvailabilityChangeRefreshesBaseSystemPrompt(t *testing.T) {
	avail := map[string]bool{"request_review": false, "delegate_to": false}
	fn := func(name string) bool { return avail[name] }
	am := newPromptAvailabilityManager(t, fn)
	if err := am.modeMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatalf("SetAgentDrivenEnabled: %v", err)
	}
	installPromptAvailabilityFn(am, fn)
	if strings.Contains(am.SystemPrompt(), "request_review") {
		t.Fatalf("prompt unexpectedly references request_review before availability flip")
	}
	avail["request_review"] = true
	avail["delegate_to"] = true
	if !installPromptAvailabilityFn(am, fn) {
		t.Fatal("AgentManager lacks SetToolAvailabilityFunc setter")
	}
	if !strings.Contains(am.SystemPrompt(), "request_review") || !strings.Contains(am.SystemPrompt(), "delegate_to") {
		t.Errorf("SetToolAvailabilityFunc did not refresh SystemPrompt: %s", am.SystemPrompt())
	}
}

func assertPromptToolMentions(t *testing.T, prompt, tool string, want bool) {
	t.Helper()
	got := strings.Contains(prompt, tool)
	if got != want {
		t.Errorf("prompt contains %q = %v, want %v; prompt:\n%s", tool, got, want, prompt)
	}
}
