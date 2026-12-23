// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func coalesceTestRuntime(t *testing.T, store EventStore) (*Runtime, *AgentHandle) {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}, "coder": {Model: "m"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	fac := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		return NewAgentHandle("coder-1", role, model), nil
	}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, fac), store, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rt.SetIDGenerator(func() string { return "run-coalesce" })
	t.Cleanup(rt.Stop)
	return rt, NewAgentHandle("coder-1", "coder", "m")
}

func drainBufferedNow(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func textPayload(ev Event) string {
	s, _ := ev.Payload["text"].(string)
	return s
}

func concatTextOfType(events []Event, typ EventType) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Type == typ {
			b.WriteString(textPayload(ev))
		}
	}
	return b.String()
}

func typeIndices(events []Event, typ EventType) []int {
	var idx []int
	for i, ev := range events {
		if ev.Type == typ {
			idx = append(idx, i)
		}
	}
	return idx
}

func testThinkingBurstCoalescedBeforeToolAndFinish(t *testing.T) {
	store := NewFileEventStore(t.TempDir(), "run-coalesce")
	rt, h := coalesceTestRuntime(t, store)
	sub := rt.Subscribe()

	var want strings.Builder
	for i := 0; i < 500; i++ {
		s := fmt.Sprintf("c%d|", i)
		want.WriteString(s)
		rt.RecordAgentThinking(h, s)
	}
	rt.RecordAgentToolCall(h, "bash", `{"cmd":"ls"}`, "call-1", false)
	rt.emit(Event{Type: EventAgentFinished, AgentID: h.ID, Role: h.Role, Payload: map[string]any{"outcome": "ok"}})

	// Total post-fix events to sub must be well below sub's 64-slot buffer so
	// non-blocking fanout drops nothing after coalescing.
	got := drainBufferedNow(sub)
	thinkingIdx := typeIndices(got, EventAgentThinking)
	toolIdx := typeIndices(got, EventAgentToolCall)
	finIdx := typeIndices(got, EventAgentFinished)

	if len(thinkingIdx) == 0 || len(thinkingIdx) >= 20 {
		t.Errorf("thinking events delivered to subscriber = %d for 500 chunks, want >0 and < 20", len(thinkingIdx))
	}
	if total := len(got); total >= 64 {
		t.Errorf("total delivered events = %d (>= sub buffer cap 64 suggests uncoalesced fanout overflow)", total)
	}
	if gotText := concatTextOfType(got, EventAgentThinking); gotText != want.String() {
		t.Errorf("coalesced thinking text mismatch: got %d chars want %d chars (prefix ok=%v)", len(gotText), want.Len(), strings.HasPrefix(want.String(), gotText))
	}
	if len(toolIdx) != 1 || len(finIdx) != 1 {
		t.Fatalf("expected exactly 1 tool call and 1 agent_finished, got %d and %d", len(toolIdx), len(finIdx))
	}
	if len(thinkingIdx) > 0 && thinkingIdx[len(thinkingIdx)-1] > toolIdx[0] {
		t.Errorf("coalesced thinking emitted AFTER tool call: last thinking idx %d > tool idx %d", thinkingIdx[len(thinkingIdx)-1], toolIdx[0])
	}
	if len(thinkingIdx) > 0 && thinkingIdx[len(thinkingIdx)-1] > finIdx[0] {
		t.Errorf("coalesced thinking emitted AFTER agent_finished: last thinking idx %d > finished idx %d", thinkingIdx[len(thinkingIdx)-1], finIdx[0])
	}
}

type typeTextPair struct {
	typ  EventType
	text string
}

func testCrossTypeOrderPreserved(t *testing.T) {
	rt, h := coalesceTestRuntime(t, nil)
	sub := rt.Subscribe()

	rt.RecordAgentThinking(h, "th-one")
	rt.RecordAgentMessage(h, "msg-one")
	rt.RecordAgentThinking(h, "th-two")
	rt.RecordAgentMessage(h, "msg-two")
	rt.RecordAgentToolResult(h, "tc-1", "tool done", true)

	got := drainBufferedNow(sub)
	var pairs []typeTextPair
	for _, ev := range got {
		if ev.Type == EventAgentThinking || ev.Type == EventAgentMessage {
			pairs = append(pairs, typeTextPair{typ: ev.Type, text: textPayload(ev)})
		}
	}
	want := []typeTextPair{
		{typ: EventAgentThinking, text: "th-one"},
		{typ: EventAgentMessage, text: "msg-one"},
		{typ: EventAgentThinking, text: "th-two"},
		{typ: EventAgentMessage, text: "msg-two"},
	}
	if len(pairs) != len(want) {
		t.Fatalf("thinking/message segments = %+v, want %+v (adjacent-same-type FIFO order must hold)", pairs, want)
	}
	for i := range want {
		if pairs[i] != want[i] {
			t.Fatalf("segment %d = %+v, want %+v (full: %+v)", i, pairs[i], want[i], pairs)
		}
	}
}

func testTimeWindowFlushWithoutNonChunk(t *testing.T) {
	rt, h := coalesceTestRuntime(t, nil)
	sub := rt.Subscribe()

	parts := []string{"α", "β", "γ", "δ", "ε"}
	want := strings.Join(parts, "")
	for _, p := range parts {
		rt.RecordAgentThinking(h, p)
	}

	// Collect from the channel (no sleeps) until all text has arrived or timeout.
	// Emit NO non-chunk event so only the coalescer's time window can flush the rest.
	var got []Event
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	for concatTextOfType(got, EventAgentThinking) != want {
		select {
		case ev := <-sub:
			got = append(got, ev)
		case <-timer.C:
			t.Fatalf("timed out waiting for time-window flush; thinking text so far %q, want %q", concatTextOfType(got, EventAgentThinking), want)
		}
	}
	thinkingCount := countType(got, EventAgentThinking)
	if thinkingCount >= len(parts) {
		t.Errorf("received %d thinking events for 5 rapid chunks via time window, want < 5 (uncoalesced fanout)", thinkingCount)
	}
	if gotText := concatTextOfType(got, EventAgentThinking); gotText != want {
		t.Errorf("time-window concatenated text = %q, want %q", gotText, want)
	}
}

func testLiveOnlyNonChunkFlushOrdering(t *testing.T) {
	rt, _ := coalesceTestRuntime(t, nil)
	sub := rt.Subscribe()
	h1 := NewAgentHandle("coder-1", "coder", "m")
	h2 := NewAgentHandle("coder-2", "coder", "m")

	var h1Before, h2Before strings.Builder
	for i := 0; i < 40; i++ {
		s1 := fmt.Sprintf("a%d.", i)
		s2 := fmt.Sprintf("b%d.", i)
		h1Before.WriteString(s1)
		h2Before.WriteString(s2)
		rt.RecordAgentThinking(h1, s1)
		rt.RecordAgentThinking(h2, s2)
	}
	// Live-only non-chunk events (tool input delta via emitLive, steering drained via emitLive).
	rt.RecordAgentToolCall(h1, "delegate", `{"role":"co`, "call-live-1", true)
	rt.RecordAgentSteeringDrained(h2, "steer now")

	// Chunks emitted after those non-chunk events must appear after them per handle.
	rt.RecordAgentThinking(h1, "|after-tool|")
	rt.RecordAgentThinking(h2, "|after-steer|")
	rt.emit(Event{Type: EventAgentFinished, AgentID: h1.ID, Role: h1.Role, Payload: map[string]any{"outcome": "ok"}})
	rt.RecordAgentThinking(h1, "|late-chunk-after-finish|")

	got := drainBufferedNow(sub)
	toolIdx := firstEventIndex(got, EventAgentToolCall, "")
	finIdx := firstEventIndex(got, EventAgentFinished, h1.ID)
	steerIdx := firstEventIndex(got, EventAgentSteeringDrained, h2.ID)
	if toolIdx < 0 || steerIdx < 0 || finIdx < 0 {
		t.Fatalf("expected tool delta, steering drained and agent_finished on subscriber; indices tool=%d steer=%d fin=%d types=%v", toolIdx, steerIdx, finIdx, eventTypesFor(got))
	}
	if !(toolIdx < steerIdx && steerIdx < finIdx) {
		t.Errorf("non-chunk lifecycle order not preserved on subscriber: tool=%d steer=%d fin=%d", toolIdx, steerIdx, finIdx)
	}

	preTool := sumThinkingBetween(got, -1, toolIdx, h1.ID)
	between := sumThinkingBetween(got, toolIdx, finIdx, h1.ID)
	postFin := sumThinkingBetween(got, finIdx, len(got), h1.ID)
	if preTool != h1Before.String() {
		t.Errorf("h1 thinking before live-only tool delta mismatch: got %d chars want %d chars", len(preTool), h1Before.Len())
	}
	if between != "|after-tool|" {
		t.Errorf("h1 thinking between tool delta and agent_finished = %q, want %q", between, "|after-tool|")
	}
	if postFin != "|late-chunk-after-finish|" {
		t.Errorf("h1 thinking after agent_finished = %q, want %q", postFin, "|late-chunk-after-finish|")
	}

	// Coalescing must reduce h1's 40-chunk burst before the tool delta to few events.
	burstCount := countAgentThinkingBetween(got, -1, toolIdx, h1.ID)
	if burstCount >= 20 {
		t.Errorf("h1 pre-tool thinking events = %d for 40 rapid chunks, want < 20 coalesced", burstCount)
	}

	h2PreSteer := sumThinkingBetween(got, -1, steerIdx, h2.ID)
	if h2PreSteer != h2Before.String() {
		t.Errorf("h2 thinking before steering drained = %d chars, want %d chars (live-only non-chunk must flush handle thinking first)", len(h2PreSteer), h2Before.Len())
	}
}

func firstEventIndex(got []Event, typ EventType, agentID string) int {
	for i, ev := range got {
		if ev.Type == typ && (agentID == "" || ev.AgentID == agentID) {
			return i
		}
	}
	return -1
}

func sumThinkingBetween(got []Event, lo, hi int, agentID string) string {
	var b strings.Builder
	if hi > len(got) {
		hi = len(got)
	}
	for i := lo + 1; i < hi; i++ {
		if got[i].Type == EventAgentThinking && got[i].AgentID == agentID {
			b.WriteString(textPayload(got[i]))
		}
	}
	return b.String()
}

func countAgentThinkingBetween(got []Event, lo, hi int, agentID string) int {
	n := 0
	for i := lo + 1; i < hi && i < len(got); i++ {
		if got[i].Type == EventAgentThinking && got[i].AgentID == agentID {
			n++
		}
	}
	return n
}
func TestRuntimeFanoutCoalescing_BehaviorContracts(t *testing.T) {
	t.Run("thinking_burst_before_tool_and_finish", testThinkingBurstCoalescedBeforeToolAndFinish)
	t.Run("cross_type_order_preserved", testCrossTypeOrderPreserved)
	t.Run("time_window_flush_without_nonchunk", testTimeWindowFlushWithoutNonChunk)
	t.Run("live_only_nonchunk_flush_and_isolation", testLiveOnlyNonChunkFlushOrdering)
}

type coalescedRunResult struct {
	store   *FileEventStore
	chunks  []string
	wantMsg string
	turns   int
	live    []Event
	subDone bool
}

func runCoalescedDurableScenario(t *testing.T) *coalescedRunResult {
	t.Helper()
	dir := t.TempDir()
	store := NewFileEventStore(dir, "run-coal-dur")
	chunks := make([]string, 200)
	for i := range chunks {
		chunks[i] = fmt.Sprintf("w%d ", i%13)
	}
	wantMsg := strings.Join(chunks, "")

	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"coder": {Model: "m"}},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	var rptr *Runtime
	fac := func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("coder-1", role, model)
		h.Run = func(_ context.Context, _ string) error {
			for _, c := range chunks {
				rptr.RecordAgentMessage(h, c)
			}
			for i := 0; i < 120; i++ {
				rptr.RecordAgentThinking(h, fmt.Sprintf("think-%d|", i))
			}
			h.Stats.AddUsage(50, 30, 0, 0)
			return nil
		}
		return h, nil
	}
	rt, err := NewRuntime(cfg, NewBoundedAgentPool(cfg, fac), store, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	rptr = rt
	rt.SetIDGenerator(func() string { return "run-coal-dur" })
	sub := rt.Subscribe()
	if err := rt.Run(context.Background(), "coalesced durable objective"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	live, closed := drainUntilClosed(sub, 200*time.Millisecond)
	res := &coalescedRunResult{store: store, chunks: chunks, wantMsg: wantMsg, live: live, subDone: closed}
	if snap := mustReplaySnapshot(t, store); snap.Agents["coder-1"] != nil {
		res.turns = snap.Agents["coder-1"].Turns
	}
	return res
}

func assertSnapshotAgentBasics(t *testing.T, snap *RunSnapshot, wantMsg string) {
	t.Helper()
	a := snap.Agents["coder-1"]
	if a == nil {
		t.Fatal("replayed snapshot missing coder-1")
	}
	if gotMsg := strings.Join(a.Messages, ""); gotMsg != wantMsg {
		t.Errorf("replayed assistant text mismatch: got %d chars, want %d chars (equal=%v)", len(gotMsg), len(wantMsg), gotMsg == wantMsg)
	}
	if a.Status != AgentFinished || snap.Finished != true || snap.Objective != "coalesced durable objective" {
		t.Errorf("snapshot state mismatch: status=%v finished=%v objective=%q", a.Status, snap.Finished, snap.Objective)
	}
	if a.TokensIn != 50 || a.TokensOut != 30 {
		t.Errorf("replayed token stats = %d/%d, want 50/30", a.TokensIn, a.TokensOut)
	}
}

func referenceUncoalescedAgent(t *testing.T, chunks []string, turns int) *RunSnapshot {
	t.Helper()
	ref := &memReplayStore{}
	_ = ref.Append(Event{Type: EventRunStarted, RunID: "run-coal-dur", Timestamp: time.Unix(1700000100, 0), Payload: map[string]any{"objective": "coalesced durable objective", "topology": "fanout"}})
	_ = ref.Append(Event{Type: EventAgentStarted, RunID: "run-coal-dur", AgentID: "coder-1", Role: "coder", Timestamp: time.Unix(1700000101, 0)})
	for _, c := range chunks {
		_ = ref.Append(Event{Type: EventAgentMessage, RunID: "run-coal-dur", AgentID: "coder-1", Role: "coder", Timestamp: time.Unix(1700000102, 0), Payload: map[string]any{"text": c}})
	}
	_ = ref.Append(Event{Type: EventAgentStats, RunID: "run-coal-dur", AgentID: "coder-1", Timestamp: time.Unix(1700000103, 0), Payload: map[string]any{"turns": turns, "tokens_in": 50, "tokens_out": 30}})
	_ = ref.Append(Event{Type: EventAgentFinished, RunID: "run-coal-dur", AgentID: "coder-1", Timestamp: time.Unix(1700000104, 0), Payload: map[string]any{"outcome": "ok"}})
	_ = ref.Append(Event{Type: EventRunFinished, RunID: "run-coal-dur", Timestamp: time.Unix(1700000105, 0), Payload: map[string]any{"ok": true}})
	return mustReplaySnapshot(t, ref)
}

func (r *coalescedRunResult) checkSnapshotTextAndState(t *testing.T) {
	t.Helper()
	snap := mustReplaySnapshot(t, r.store)
	assertSnapshotAgentBasics(t, snap, r.wantMsg)

	// Reference snapshot from uncoalesced per-chunk message events must produce
	// identical concatenated text and equivalent state.
	ra := referenceUncoalescedAgent(t, r.chunks, r.turns).Agents["coder-1"]
	a := snap.Agents["coder-1"]
	if strings.Join(a.Messages, "") != strings.Join(ra.Messages, "") || a.Status != ra.Status || a.Turns != ra.Turns || a.TokensIn != ra.TokensIn || a.TokensOut != ra.TokensOut {
		t.Errorf("coalesced durable snapshot text/state differs from uncoalesced reference")
	}
}

func (r *coalescedRunResult) checkCoalescedEventCounts(t *testing.T) {
	t.Helper()
	durable, err := r.store.Replay()
	if err != nil {
		t.Fatalf("store.Replay: %v", err)
	}
	if n := countType(durable, EventAgentMessage); n == 0 || n >= 20 {
		t.Errorf("durable agent_message records = %d for 200 chunks, want >0 and < 20 (batched fanout through r.emit)", n)
	}
	if !r.subDone {
		t.Errorf("sub channel not closed by Run teardown")
	}
	thinkingIdx := typeIndices(r.live, EventAgentThinking)
	if len(thinkingIdx) == 0 || len(thinkingIdx) >= 20 {
		t.Errorf("live thinking events = %d for 120 thinking chunks, want < 20", len(thinkingIdx))
	}
	finIdx := firstEventIndex(r.live, EventAgentFinished, "coder-1")
	if finIdx >= 0 && len(thinkingIdx) > 0 && thinkingIdx[len(thinkingIdx)-1] > finIdx {
		t.Errorf("live thinking emitted after agent_finished")
	}
}

func TestRuntimeFanoutCoalescing_DurableReplaySnapshotMatches(t *testing.T) {
	res := runCoalescedDurableScenario(t)
	t.Run("identical_replayed_text_and_state", res.checkSnapshotTextAndState)
	t.Run("coalesced_durable_and_live_counts", res.checkCoalescedEventCounts)
}
