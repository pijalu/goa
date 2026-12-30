// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
)

// nonReplaySink is a core.EventSink that deliberately lacks ReplayAgentEvent and
// ReplaySessionTranscript — like headless/non-TUI hosts. State restoration must
// still work on it.
type nonReplaySink struct {
	flashes    []string
	clearCalls int
}

func (s *nonReplaySink) Flash(text string)                { s.flashes = append(s.flashes, text) }
func (s *nonReplaySink) FooterRefresh()                   {}
func (s *nonReplaySink) StopRequest()                     {}
func (s *nonReplaySink) ClearChat()                       { s.clearCalls++ }
func (s *nonReplaySink) NewSession()                      {}
func (s *nonReplaySink) InterruptAgent()                  {}
func (s *nonReplaySink) InterAgent(from, to, text string) {}

func historyContainsText(h []agentic.Message, want string) bool {
	for _, m := range h {
		if strings.Contains(m.Content, want) {
			return true
		}
	}
	return false
}

func TestRestoreSessionState_RestoresAgentStoreAndModelWithoutReplay(t *testing.T) {
	events := []agentic.OutputEvent{
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "p1", "m1"),
		{Type: agentic.EventContent, Role: agentic.User, Text: "earlier question"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "earlier answer"},
		{Type: agentic.EventEnd},
	}
	f := newRestoreFixture(t, events)
	seedInputs := core.NewSessionStore(f.dir)
	if err := seedInputs.RecordInput(restoreModelSessionName, "first input"); err != nil {
		t.Fatal(err)
	}
	if err := seedInputs.RecordInput(restoreModelSessionName, "earlier question"); err != nil {
		t.Fatal(err)
	}

	agent := f.am.CurrentAgent()
	if agent == nil {
		t.Fatal("fixture agent is nil")
	}
	cacheBefore := agent.CacheKey()
	freshSessionID := f.ss.SessionID()
	if freshSessionID == restoreModelSessionName {
		t.Fatal("fixture fresh session ID unexpectedly equals saved session name")
	}

	res, err := RestoreSessionState(f.ctx, f.ss, f.am, restoreModelSessionName, RestoreOptions{MaxInputHistory: 20})
	if err != nil {
		t.Fatalf("RestoreSessionState: %v", err)
	}

	if res.Name != restoreModelSessionName || res.EventCount != len(events) || len(res.Events) != len(events) {
		t.Errorf("RestoreResult = name=%q events=%d len=%d, want %d", res.Name, res.EventCount, len(res.Events), len(events))
	}
	if got := f.ss.SessionID(); got != restoreModelSessionName {
		t.Errorf("store SessionID = %q, want %q", got, restoreModelSessionName)
	}
	if base := filepath.Base(f.ss.CurrentSessionPath()); base != restoreModelSessionName+".jsonl" {
		t.Errorf("CurrentSessionPath base = %q, want %s.jsonl", base, restoreModelSessionName)
	}
	if got := agent.StreamOptions().SessionID; got != restoreModelSessionName {
		t.Errorf("agent StreamOptions SessionID = %q, want %q", got, restoreModelSessionName)
	}
	if agent.CacheKey() == cacheBefore {
		t.Errorf("agent CacheKey did not rotate on history restore (Hard Rule 7)")
	}
	hist := agent.GetHistory()
	if !historyContainsText(hist, "earlier question") || !historyContainsText(hist, "earlier answer") {
		t.Errorf("restored agent history missing saved turn: %+v", hist)
	}
	if len(hist) == 0 || hist[0].Role != agentic.System {
		t.Errorf("restored agent history should start with system prompt, got %+v", hist)
	}
	// State-only restore must not post ClearChat or replayed agent events onto the UI buses.
	select {
	case ev := <-f.bus.Chat:
		t.Errorf("unexpected chat bus event during state-only restore: %+v", ev)
	default:
	}
	select {
	case ev := <-f.bus.Agent:
		t.Errorf("unexpected agent bus replay event during state-only restore: %+v", ev)
	default:
	}

	pending := f.am.GetAndClearPendingInputHistory()
	joined := strings.Join(pending, "|")
	if !strings.Contains(joined, "earlier question") {
		t.Errorf("pending input history = %q, want session inputs", joined)
	}

	// Recorded model p1/m1 adopted onto PM + live agent without losing SessionID.
	if res.AdoptedModel != "m1 @ p1" {
		t.Errorf("AdoptedModel = %q, want %q", res.AdoptedModel, "m1 @ p1")
	}
	pCfg, _ := f.pm.Active()
	if pCfg == nil || pCfg.ID != "p1" || f.cfg.ActiveModel != "m1" {
		t.Errorf("active selection = (%+v, %q), want p1/m1", pCfg, f.cfg.ActiveModel)
	}
	if !strings.HasPrefix(agent.Model().BaseURL, "https://p1.example") {
		t.Errorf("agent BaseURL = %q, want p1 endpoint", agent.Model().BaseURL)
	}
	if got := agent.StreamOptions().SessionID; got != restoreModelSessionName {
		t.Errorf("SessionID after model adoption = %q, want %q", got, restoreModelSessionName)
	}
}

func TestRestoreSessionState_MinimalSinkStillRestoresHistoryAndID(t *testing.T) {
	f := newRestoreFixture(t, []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "minimal sink question"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "minimal sink answer"},
	})
	sink := &nonReplaySink{}
	_, err := RestoreSessionState(sink, f.ss, f.am, restoreModelSessionName, RestoreOptions{KeepCurrentModel: true})
	if err != nil {
		t.Fatalf("RestoreSessionState: %v", err)
	}
	if sink.clearCalls != 0 {
		t.Errorf("state-only restore called ClearChat %d times", sink.clearCalls)
	}
	if f.ss.SessionID() != restoreModelSessionName || f.am.CurrentAgent().StreamOptions().SessionID != restoreModelSessionName {
		t.Errorf("session ID not restored: store=%q stream=%q", f.ss.SessionID(), f.am.CurrentAgent().StreamOptions().SessionID)
	}
	if !historyContainsText(f.am.CurrentAgent().GetHistory(), "minimal sink question") {
		t.Errorf("agent history not restored on minimal sink")
	}
}

func TestRestoreSessionState_KeepCurrentModelTable(t *testing.T) {
	cases := []struct {
		name            string
		keepCurrent     bool
		wantProvider    string
		wantCfgModel    string
		wantAdopted     string
		wantBaseURLPart string
	}{
		{name: "keep current model override", keepCurrent: true, wantProvider: "p2", wantCfgModel: "m2", wantAdopted: ""},
		{name: "adopt recorded model", keepCurrent: false, wantProvider: "p1", wantCfgModel: "m1", wantAdopted: "m1 @ p1", wantBaseURLPart: "https://p1.example"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := []agentic.OutputEvent{
				core.ModelSelectedMarker(core.ModelMarkerSourceStart, "p1", "m1"),
				{Type: agentic.EventContent, Role: agentic.User, Text: "keep model question"},
				{Type: agentic.EventContent, Role: agentic.Assistant, Text: "keep model answer"},
				{Type: agentic.EventEnd},
			}
			f := newRestoreFixture(t, events)
			agent := f.am.CurrentAgent()

			res, err := RestoreSessionState(f.ctx, f.ss, f.am, restoreModelSessionName, RestoreOptions{
				MaxInputHistory:  10,
				KeepCurrentModel: tc.keepCurrent,
			})
			if err != nil {
				t.Fatalf("RestoreSessionState: %v", err)
			}
			if res.AdoptedModel != tc.wantAdopted {
				t.Errorf("AdoptedModel = %q, want %q", res.AdoptedModel, tc.wantAdopted)
			}
			pCfg, _ := f.pm.Active()
			if pCfg == nil || pCfg.ID != tc.wantProvider || f.cfg.ActiveModel != tc.wantCfgModel {
				t.Errorf("active selection = (%+v, %q), want %s/%s", pCfg, f.cfg.ActiveModel, tc.wantProvider, tc.wantCfgModel)
			}
			if tc.wantBaseURLPart != "" && !strings.HasPrefix(agent.Model().BaseURL, tc.wantBaseURLPart) {
				t.Errorf("agent BaseURL = %q, want prefix %q", agent.Model().BaseURL, tc.wantBaseURLPart)
			}
			if f.ss.SessionID() != restoreModelSessionName || agent.StreamOptions().SessionID != restoreModelSessionName {
				t.Errorf("session identity not restored: store=%q stream=%q", f.ss.SessionID(), agent.StreamOptions().SessionID)
			}
			if !historyContainsText(agent.GetHistory(), "keep model question") {
				t.Errorf("history was not restored")
			}
		})
	}
}

func TestRestoreSessionState_LoadErrorLeavesStateUntouched(t *testing.T) {
	f := newRestoreFixture(t, []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "seed"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "seed reply"},
	})
	agent := f.am.CurrentAgent()
	beforeStoreID := f.ss.SessionID()
	beforeCache := agent.CacheKey()
	beforeHistLen := len(agent.GetHistory())

	res, err := RestoreSessionState(f.ctx, f.ss, f.am, "missing-session-file", RestoreOptions{})
	if err == nil {
		t.Fatal("RestoreSessionState for missing file returned nil error")
	}
	if res.EventCount != 0 {
		t.Errorf("error result EventCount = %d, want 0", res.EventCount)
	}
	if f.ss.SessionID() != beforeStoreID || agent.StreamOptions().SessionID != beforeStoreID {
		t.Errorf("store/session ID mutated on load error: store=%q stream=%q", f.ss.SessionID(), agent.StreamOptions().SessionID)
	}
	if agent.CacheKey() != beforeCache || len(agent.GetHistory()) != beforeHistLen {
		t.Errorf("agent history/cache mutated on load error")
	}

	if _, err := RestoreSessionState(f.ctx, nil, f.am, restoreModelSessionName, RestoreOptions{}); err == nil {
		t.Fatal("RestoreSessionState with nil store returned nil error")
	}
}

func TestRestoreSession_ReplaysTranscriptAndReturnsResult(t *testing.T) {
	events := []agentic.OutputEvent{
		{Type: agentic.EventContent, Role: agentic.User, Text: "ui user"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "ui assistant"},
		{Type: agentic.EventEnd},
	}
	f := newRestoreFixture(t, events)
	sink := &fakeEventSink{}

	res, err := RestoreSession(sink, f.ss, f.am, restoreModelSessionName, RestoreOptions{})
	if err != nil {
		t.Fatalf("RestoreSession: %v", err)
	}
	if res.EventCount != len(events) || res.Name != restoreModelSessionName {
		t.Errorf("RestoreResult = %+v", res)
	}
	if !sink.ClearCalled() {
		t.Error("RestoreSession did not clear UI chat before fallback replay")
	}
	if !waitReplay(sink, len(events)) {
		t.Errorf("RestoreSession replayed %d events, want %d", len(sink.Replayed()), len(events))
	}
	if f.ss.SessionID() != restoreModelSessionName {
		t.Errorf("store SessionID = %q, want %q", f.ss.SessionID(), restoreModelSessionName)
	}
}
