// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/plugins"
	"github.com/pijalu/goa/tui"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
)

func newPerChunkFooterApp(t *testing.T, quotaCalls *atomic.Int64) (*App, *subsystems) {
	t.Helper()
	subs := testSubsystems()
	subs.inputEditor = tui.NewEditor()
	ui := plugins.NewUIBridge()
	ui.RegisterProviderStatus("quota", func(pid string) (string, bool) {
		quotaCalls.Add(1)
		return "[" + pid + "-quota]", true
	})
	subs.setPluginRT(&pluginRuntime{ui: ui})
	return &App{subs: subs}, subs
}

func TestOrchForwarder_ChunkEventsDoNotRebuildFooterPerChunk(t *testing.T) {
	t.Run("thinking_chunks_throttled_stats_lifecycle_immediate", testOrchFooterChunkThrottle)
}

func testOrchFooterChunkThrottle(t *testing.T) {
	var quotaCalls atomic.Int64
	a, subs := newPerChunkFooterApp(t, &quotaCalls)
	a.attachOrchView(newFakeOrchSource())
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{"objective": "perf"}})
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "c-1", Role: "coder", Model: "m", Payload: map[string]any{"provider": "prov-a"}})

	rows0 := subs.footer.Data().OrchestrationRows
	if len(rows0) != 1 {
		t.Fatalf("setup: footer rows = %d, want 1", len(rows0))
	}
	baseCalls := quotaCalls.Load()

	for i := 0; i < 500; i++ {
		a.applyOrchViewSourceEvent(orchestrator.Event{
			Type: orchestrator.EventAgentThinking, AgentID: "c-1", Role: "coder",
			Payload: map[string]any{"text": fmt.Sprintf("c%d", i)},
		})
	}
	afterChunks := quotaCalls.Load() - baseCalls
	if afterChunks > 5 {
		t.Errorf("footer quota renders during 500 thinking chunks = %d, want O(1) (<= 5)", afterChunks)
	}

	// Lifecycle event updates footer immediately even within throttle window.
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentStarted, AgentID: "e-1", Role: "executor", Model: "m2", Payload: map[string]any{"provider": "prov-b"}})
	rowsAfterStart := subs.footer.Data().OrchestrationRows
	if len(rowsAfterStart) != 2 {
		t.Errorf("footer rows after second agent_started = %d, want 2 immediately", len(rowsAfterStart))
	}

	// Stats event updates footer immediately (token stats already throttled upstream).
	beforeStatsFooter := rowsAfterStart[0].Stats
	a.applyOrchViewSourceEvent(orchestrator.Event{Type: orchestrator.EventAgentStats, AgentID: "c-1", Role: "coder",
		Payload: map[string]any{"tokens_in": 4321, "tokens_out": 123, "status": "running"}})
	rowsAfterStats := subs.footer.Data().OrchestrationRows
	if rowsAfterStats[0].Stats == beforeStatsFooter {
		t.Errorf("footer stats row unchanged after EvAgentStats: %q -> %q", beforeStatsFooter, rowsAfterStats[0].Stats)
	}
}

// countingDoneOrchSource counts every Done() evaluation via a buffered channel
// so tests can synchronize on drainOrchView loop iterations without sleeps.
type countingDoneOrchSource struct {
	sub   chan orchestrator.Event
	done  chan struct{}
	calls chan struct{}
}

func (s *countingDoneOrchSource) Subscribe() <-chan orchestrator.Event { return s.sub }
func (s *countingDoneOrchSource) Done() <-chan struct{} {
	select {
	case s.calls <- struct{}{}:
	default:
	}
	return s.done
}

func TestDrainOrchView_ClosedSubChannelNoPrematureDetach(t *testing.T) {
	t.Run("closed_sub_waits_for_source_done_then_cleans_up", testDrainOrchViewClosedSubWaitsForDone)
}

func testDrainOrchViewClosedSubWaitsForDone(t *testing.T) {
	subs := testSubsystems()
	subs.inputEditor = tui.NewEditor()
	a := &App{subs: subs}
	src := &countingDoneOrchSource{
		sub:   make(chan orchestrator.Event, 16),
		done:  make(chan struct{}),
		calls: make(chan struct{}, 64),
	}
	a.attachOrchView(src)
	a.subs.statusMsg.Show("orchestrator still working")
	// Drain any Done() evaluations from setup (attach does not call Done, be safe).
	for drained := false; !drained; {
		select {
		case <-src.calls:
		default:
			drained = true
		}
	}

	appDone := make(chan struct{})
	defer close(appDone)
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		a.drainOrchView(appDone, src)
	}()

	close(src.sub)

	// First Done() call: entered select after close. On buggy code the loop then
	// exits immediately; on fixed code it re-enters select (second Done() call).
	waitCountingCall(t, src.calls, drainDone, "drainOrchView never selected after close")
	select {
	case <-drainDone:
		t.Fatal("drainOrchView returned prematurely on closed sub before src.Done() closed")
	case <-src.calls:
	}
	select {
	case <-drainDone:
		t.Fatal("drainOrchView exited on second select after closed sub (still running source)")
	default:
	}
	if a.subs.agentStreams.isRunFinished() {
		t.Error("agentStreams marked run finished prematurely on closed sub channel")
	}

	close(src.done)
	select {
	case <-drainDone:
	case <-time.After(2 * time.Second):
		t.Fatal("drainOrchView did not exit cleanly after src.Done() closed")
	}
	if !a.subs.agentStreams.isRunFinished() {
		t.Error("cleanup did not mark stream registry run finished after src.Done()")
	}
	if a.subs.statusMsg.IsVisible() {
		t.Errorf("status still visible after final cleanup: %q", a.subs.statusMsg.Text())
	}
}

func waitCountingCall(t *testing.T, calls <-chan struct{}, exited <-chan struct{}, msg string) {
	t.Helper()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-exited:
		t.Fatalf("%s: drainOrchView exited early", msg)
	case <-calls:
	case <-timer.C:
		t.Fatalf("timeout: %s", msg)
	}
}

func TestOrchSessionPersistence_AggregatesThinkingAndPersistsFinalTextOnce(t *testing.T) {
	t.Run("jsonl_valid_thinking_aggregated_final_text_once", testOrchSessionAggregateJSONL)
}

func testOrchSessionAggregateJSONL(t *testing.T) {
	dir := t.TempDir()
	store := core.NewSessionStore(dir)
	store.StartSession()
	subs := testSubsystems()
	subs.sessionStore = store
	subs.agentView = orchpanel.NewMultiAgentView("orchestration")
	a := &App{subs: subs}

	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceStarted, Meta: map[string]string{"objective": "persist me"}})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "coder-1", Role: "coder", Model: "m", Provider: "p"})

	thinkingChunks := make([]string, 500)
	wantThinking := strings.Builder{}
	for i := 0; i < 500; i++ {
		chunk := fmt.Sprintf("thought-%03d ", i)
		thinkingChunks[i] = chunk
		wantThinking.WriteString(chunk)
		a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "coder-1", Role: "coder", Text: chunk})
	}

	contentChunks := []string{"Hello ", "orchestrated ", "world!"}
	fullContent := strings.Join(contentChunks, "")
	for _, c := range contentChunks {
		a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "coder-1", Role: "coder", Text: c})
	}
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "coder-1", Role: "coder", Tool: "bash", ToolInput: `{"command":"ls"}`, CallID: "t1"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolResult, AgentID: "coder-1", Role: "coder", Tool: "bash", CallID: "t1", Text: "ok", OK: true})
	// Second segment after tool: verify final text appears once without loss/dup.
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentMessage, AgentID: "coder-1", Role: "coder", Text: " tail"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "coder-1", Role: "coder", Status: "ok", Text: fullContent + " tail"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})

	sessionID := store.SessionID()
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}

	events := readSessionJSONLStrict(t, dir, sessionID)
	thinkingCount := 0
	gotThinking := strings.Builder{}
	for _, ev := range events {
		if idx := strings.Index(ev.Text, "(thinking) "); idx >= 0 {
			thinkingCount++
			gotThinking.WriteString(ev.Text[idx+len("(thinking) "):])
		}
	}
	if thinkingCount == 0 || thinkingCount > 5 {
		t.Errorf("persisted (thinking) lines = %d, want aggregated O(1) blocks (1..5), not 500 per-token fragments", thinkingCount)
	}
	if gotThinking.String() != wantThinking.String() {
		t.Errorf("persisted thinking text mismatch: got %d bytes, want %d bytes (thinking must never be dropped)", gotThinking.Len(), wantThinking.Len())
	}

	assertFinalAssistantTextOnce(t, events, fullContent, fullContent+" tail")
	for _, h := range agentic.EventsToHistory(events) {
		if strings.Contains(h.Content, "orchestrated") {
			t.Fatalf("sub-agent output leaked into main agent EventsToHistory: %+v", h)
		}
	}
}

func assertFinalAssistantTextOnce(t *testing.T, events []agentic.OutputEvent, seg1, fullTurn string) {
	t.Helper()
	// Segment 1 must appear intact in exactly one persisted line, not split into fragments.
	seg1Count := 0
	fullTurnCount := 0
	for _, ev := range events {
		seg1Count += strings.Count(ev.Text, seg1)
		fullTurnCount += strings.Count(ev.Text, fullTurn)
	}
	if seg1Count != 1 {
		t.Errorf("assistant segment %q found %d times across JSONL events, want exactly 1 (aggregated, never per-token fragments or dupes)", seg1, seg1Count)
	}
	if fullTurnCount > 1 {
		t.Errorf("full turn text %q found %d times, want at most 1 (no final-text duplication)", fullTurn, fullTurnCount)
	}
}

func TestAgentStreams_ActiveSetStatusNoAlternatingThrash(t *testing.T) {
	t.Run("interleaved_labels_stable_and_finish_clears", testActiveSetStatusStableAndFinishClears)
	t.Run("tool_status_and_m13_run_finish_guard", testActiveSetToolStatusAndRunFinishGuard)
}

func testActiveSetStatusStableAndFinishClears(t *testing.T) {
	subs := testSubsystems()
	subs.statusMsg.Reset()
	subs.statusMsg.Clear()
	a := &App{subs: subs}
	frames := 0
	subs.statusMsg.SetOnFrameChange(func() { frames++ })

	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "c1", Role: "coder"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "c2", Role: "coder"})
	baseFrames := frames

	seenTexts := map[string]bool{}
	for i := 0; i < 200; i++ {
		id := "c1"
		if i%2 == 1 {
			id = "c2"
		}
		a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: id, Role: "coder", Text: fmt.Sprintf("t%d ", i)})
		seenTexts[subs.statusMsg.Text()] = true
	}
	if len(seenTexts) != 1 {
		t.Errorf("distinct status texts during 200 interleaved thinking chunks = %d (%v), want 1 (no per-chunk alternating label thrash)", len(seenTexts), seenTexts)
	}
	if delta := frames - baseFrames; delta > 2 {
		t.Errorf("onFrameChange calls during 200 interleaved chunks = %d, want <= 2", delta)
	}

	// Finishing first agent keeps remaining active agent's status (not stale c1 label).
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "c1", Role: "coder", Status: "ok"})
	if !strings.Contains(subs.statusMsg.Text(), "coder·2") && subs.statusMsg.IsVisible() {
		t.Errorf("status not maintained for remaining active agent: %q", subs.statusMsg.Text())
	}
	// Finishing last active agent clears status (M1.3 finish-clears-status).
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentFinished, AgentID: "c2", Role: "coder", Status: "ok"})
	if subs.statusMsg.IsVisible() || strings.Contains(subs.statusMsg.Text(), "thinking...") {
		t.Errorf("status after last active agent finished = %q visible=%v, want cleared", subs.statusMsg.Text(), subs.statusMsg.IsVisible())
	}
}

func testActiveSetToolStatusAndRunFinishGuard(t *testing.T) {
	subs := testSubsystems()
	subs.statusMsg.Reset()
	subs.statusMsg.Clear()
	a := &App{subs: subs}

	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentStarted, AgentID: "e1", Role: "executor"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentToolCall, AgentID: "e1", Role: "executor", Tool: "bash", ToolInput: `{"command":"sleep 30"}`, CallID: "c1"})
	if !strings.Contains(subs.statusMsg.Text(), "executor tool calling: bash") {
		t.Errorf("tool status = %q, want substring 'executor tool calling: bash'", subs.statusMsg.Text())
	}
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "cancelled"})
	a.handleOrchViewEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvAgentThinking, AgentID: "e1", Role: "executor", Text: "late"})
	if subs.statusMsg.IsVisible() {
		t.Errorf("late chunk resurrected status after source finished: %q", subs.statusMsg.Text())
	}
}

func readSessionJSONLStrict(t *testing.T, dir, sessionID string) []agentic.OutputEvent {
	t.Helper()
	path := filepath.Join(dir, "sessions", sessionID+".jsonl")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	lines := strings.Split(string(raw), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	out := make([]agentic.OutputEvent, 0, len(lines))
	for i, line := range lines {
		if strings.TrimSpace(line) == "" {
			t.Fatalf("JSONL line %d is blank/incomplete", i+1)
		}
		var ev agentic.OutputEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("JSONL line %d invalid JSON: %v (line=%.80q)", i+1, err, line)
		}
		out = append(out, ev)
	}
	return out
}
