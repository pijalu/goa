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
	"github.com/pijalu/goa/internal/event"
	"github.com/stretchr/testify/require"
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

func requireNoChatOrAgentBusEvents(t *testing.T, bus *event.Bus) {
	t.Helper()
	select {
	case ev := <-bus.Chat:
		t.Errorf("unexpected chat bus event during state-only restore: %+v", ev)
	default:
	}
	select {
	case ev := <-bus.Agent:
		t.Errorf("unexpected agent bus event during state-only restore: %+v", ev)
	default:
	}
}

func joinedHistoryContent(h []agentic.Message) string {
	var b strings.Builder
	for _, m := range h {
		b.WriteString(m.Content)
		b.WriteByte('\n')
	}
	return b.String()
}

func restoreModelSeedEvents() []agentic.OutputEvent {
	return []agentic.OutputEvent{
		core.ModelSelectedMarker(core.ModelMarkerSourceStart, "p1", "m1"),
		{Type: agentic.EventContent, Role: agentic.User, Text: "earlier question"},
		{Type: agentic.EventContent, Role: agentic.Assistant, Text: "earlier answer"},
		{Type: agentic.EventEnd},
	}
}

func TestRestoreSessionState_RestoresIdentityAndHistory(t *testing.T) {
	f := newRestoreFixture(t, restoreModelSeedEvents())
	agent := f.am.CurrentAgent()
	require.NotNil(t, agent)
	cacheBefore := agent.CacheKey()
	freshSessionID := f.ss.SessionID()
	require.NotEqual(t, restoreModelSessionName, freshSessionID)

	res, err := RestoreSessionState(f.ctx, f.ss, f.am, restoreModelSessionName, RestoreOptions{MaxInputHistory: 20})
	require.NoError(t, err)
	require.Equal(t, restoreModelSessionName, res.Name)
	require.Equal(t, len(restoreModelSeedEvents()), res.EventCount)
	require.Len(t, res.Events, len(restoreModelSeedEvents()))

	require.Equal(t, restoreModelSessionName, f.ss.SessionID())
	require.Equal(t, restoreModelSessionName+".jsonl", filepath.Base(f.ss.CurrentSessionPath()))
	require.Equal(t, restoreModelSessionName, agent.StreamOptions().SessionID)
	require.NotEqual(t, cacheBefore, agent.CacheKey(), "Hard Rule 7: history replacement must rotate cache generation")

	hist := agent.GetHistory()
	require.NotEmpty(t, hist)
	require.Equal(t, agentic.System, hist[0].Role)
	joined := joinedHistoryContent(hist)
	require.Contains(t, joined, "earlier question")
	require.Contains(t, joined, "earlier answer")

	// State-only restore posts neither ClearChat nor replayed agent events on UI buses.
	requireNoChatOrAgentBusEvents(t, f.bus)
}

func TestRestoreSessionState_RestoresInputHistoryAndRecordedModel(t *testing.T) {
	f := newRestoreFixture(t, restoreModelSeedEvents())
	seedInputs := core.NewSessionStore(f.dir)
	require.NoError(t, seedInputs.RecordInput(restoreModelSessionName, "first input"))
	require.NoError(t, seedInputs.RecordInput(restoreModelSessionName, "earlier question"))

	res, err := RestoreSessionState(f.ctx, f.ss, f.am, restoreModelSessionName, RestoreOptions{MaxInputHistory: 20})
	require.NoError(t, err)
	require.Equal(t, "m1 @ p1", res.AdoptedModel)

	pending := f.am.GetAndClearPendingInputHistory()
	require.Contains(t, strings.Join(pending, "|"), "earlier question")

	pCfg, _ := f.pm.Active()
	require.NotNil(t, pCfg)
	require.Equal(t, "p1", pCfg.ID)
	require.Equal(t, "m1", f.cfg.ActiveModel)
	require.Equal(t, restoreModelSessionName, f.am.CurrentAgent().StreamOptions().SessionID)
	require.Contains(t, f.am.CurrentAgent().Model().BaseURL, "https://p1.example")
}

func TestRestoreSessionState_MinimalSinkStillRestoresHistoryAndID(t *testing.T) {
	f := newRestoreFixture(t, restoreModelSeedEvents())
	sink := &nonReplaySink{}
	_, err := RestoreSessionState(sink, f.ss, f.am, restoreModelSessionName, RestoreOptions{KeepCurrentModel: true})
	require.NoError(t, err)
	require.Zero(t, sink.clearCalls)
	require.Equal(t, restoreModelSessionName, f.ss.SessionID())
	require.Equal(t, restoreModelSessionName, f.am.CurrentAgent().StreamOptions().SessionID)
	require.Contains(t, joinedHistoryContent(f.am.CurrentAgent().GetHistory()), "earlier question")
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
			f := newRestoreFixture(t, restoreModelSeedEvents())
			agent := f.am.CurrentAgent()
			res, err := RestoreSessionState(f.ctx, f.ss, f.am, restoreModelSessionName, RestoreOptions{
				MaxInputHistory:  10,
				KeepCurrentModel: tc.keepCurrent,
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantAdopted, res.AdoptedModel)
			pCfg, _ := f.pm.Active()
			require.NotNil(t, pCfg)
			require.Equal(t, tc.wantProvider, pCfg.ID)
			require.Equal(t, tc.wantCfgModel, f.cfg.ActiveModel)
			if tc.wantBaseURLPart != "" {
				require.Contains(t, agent.Model().BaseURL, tc.wantBaseURLPart)
			}
			require.Equal(t, restoreModelSessionName, f.ss.SessionID())
			require.Equal(t, restoreModelSessionName, agent.StreamOptions().SessionID)
			require.Contains(t, joinedHistoryContent(agent.GetHistory()), "earlier question")
		})
	}
}

func TestRestoreSessionState_LoadErrorLeavesStateUntouched(t *testing.T) {
	f := newRestoreFixture(t, restoreModelSeedEvents())
	agent := f.am.CurrentAgent()
	beforeStoreID := f.ss.SessionID()
	beforeCache := agent.CacheKey()
	beforeHistLen := len(agent.GetHistory())

	res, err := RestoreSessionState(f.ctx, f.ss, f.am, "missing-session-file", RestoreOptions{})
	require.Error(t, err)
	require.Zero(t, res.EventCount)
	require.Equal(t, beforeStoreID, f.ss.SessionID())
	require.Equal(t, beforeStoreID, agent.StreamOptions().SessionID)
	require.Equal(t, beforeCache, agent.CacheKey())
	require.Len(t, agent.GetHistory(), beforeHistLen)

	_, err = RestoreSessionState(f.ctx, nil, f.am, restoreModelSessionName, RestoreOptions{})
	require.ErrorIs(t, err, ErrNoSessionStore)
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
	require.NoError(t, err)
	require.Equal(t, len(events), res.EventCount)
	require.Equal(t, restoreModelSessionName, res.Name)
	require.True(t, sink.ClearCalled())
	require.True(t, waitReplay(sink, len(events)))
	require.Equal(t, restoreModelSessionName, f.ss.SessionID())
}
