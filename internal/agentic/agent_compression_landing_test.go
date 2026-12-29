// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// The summarize contract (2026-12-18 got export):
//
// a summarize replaces the COMPLETE history with a FRESH context built from the
// summary. The session/UI transcript keeps the whole conversation (it is
// event-driven); the model context and every size check see only the fresh
// context — a single framed checkpoint user message user(preamble +
// <compacted-summary> summary) — and the summary is complete, never a truncation note.
//
// What the export did instead: an automatic compaction landed the pair PLUS the
// current turn's continuation tail, and the tail was "from the last user message
// to the end". That session had ONE user request followed by 388 tool rounds; the
// first compaction landed its pair in front of that request, so the request then
// sat at history index 2 and every later summarize shadowed 2 messages
// (shadowed_end=2 in 47 of 48 transactions) while re-landing the same 791-message
// / 195,933-token tail. The landed context never dropped below the 200,000
// ceiling that fired the compaction: the summary budget computed to 0, a
// 5,555-token model summary became a 47-char note, the reactive hard fallback
// dropped 4 messages / 252 tokens (20% -> 19%), and the next round compacted
// again — 48 summarize calls over the whole history.

// landingTestAgent builds an agent whose summarize replies are the given texts,
// in order, and which records every provider context it is handed.
func landingTestAgent(t *testing.T, replies ...string) (*Agent, *scriptedSummarizeProvider) {
	t.Helper()
	p := &scriptedSummarizeProvider{
		api:     provider.Api(fmt.Sprintf("landing-probe-%d", testProviderCounter.Add(1))),
		replies: replies,
	}
	provider.RegisterApiProvider(p)
	agent := NewAgent(Config{
		Model:        testModel(p.API()),
		SystemPrompt: "You are helpful",
		Logger:       NewLogger(Error),
	})
	return agent, p
}

// midTurnHistory is the shape history has when a per-round compaction fires:
// the current user request, the assistant's tool calls, and the results the
// model has not yet acted on.
func midTurnHistory() []Message {
	return []Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "old request"},
		{Type: Content, Role: Assistant, Content: "old answer"},
		{Type: Content, Role: User, Content: "write the fix plan"},
		{Type: Content, Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{
			{ID: "c1", Name: "read_file", Arguments: `{"path":"bugs.md"}`},
			{ID: "c2", Name: "search", Arguments: `{"pattern":"daemon"}`},
		}},
		{Type: Content, Role: ToolRole, ToolCallID: "c1", Content: "plan body"},
		{Type: Content, Role: ToolRole, ToolCallID: "c2", Content: "9 matches"},
	}
}

// toolHeavyTurnHistory builds the export shape: ONE user request followed by
// many tool rounds, each carrying real payload in the assistant's prose and
// tool-call arguments (edit diffs / write payloads), not in elidable results.
func toolHeavyTurnHistory(rounds int) []Message {
	hist := []Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "restructure the docs site and fix the release gate"},
	}
	marker := microFallbackConfig(MicroCompactionConfig{}).TruncatedMarker
	for i := 0; i < rounds; i++ {
		hist = append(hist,
			Message{Type: Content, Role: Assistant,
				Content:  strings.Repeat("reasoning ", 40),
				Thinking: strings.Repeat("thinking ", 60),
				ToolCalls: []ToolCallInfo{{
					ID: fmt.Sprintf("c%d", i), Name: "edit",
					Arguments: `{"new_string":"` + strings.Repeat("edit diff body ", 120) + `"}`,
				}}},
			Message{Type: Content, Role: ToolRole, ToolCallID: fmt.Sprintf("c%d", i), Content: marker})
	}
	return hist
}

// landedHistory snapshots history for assertions without racing compaction's
// lock.
func landedHistory(a *Agent) []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Message(nil), a.history...)
}

// assertCheckpointLanded checks the single framed checkpoint user message every
// summarize lands (no assistant summary stub, summary text carried once).
func assertCheckpointLanded(t *testing.T, landed []Message, want string) {
	t.Helper()
	if len(landed) != 1 {
		t.Fatalf("landed history = %d messages, want the single checkpoint message alone (the fresh context)", len(landed))
	}
	if landed[0].Role != User || !strings.HasPrefix(landed[0].Content, compactSummaryPreamble) {
		t.Fatalf("landed[0] must be the framed checkpoint user message, got role=%v", landed[0].Role)
	}
	if !strings.Contains(landed[0].Content, want) || strings.Count(landed[0].Content, want) != 1 {
		t.Fatalf("landed[0] must carry summary %q once, got %q", want, landed[0].Content)
	}
}

// hardCeilingTokens is the hard ceiling the configured thresholds resolve to for
// the agent's window.
func hardCeilingTokens(a *Agent) int {
	return a.effectiveMaxTokens() * a.cfg.ContextCompression.resolveThresholds().effectiveHard() / 100
}

// TestLandCheckpoint_ReplacesHistoryWithFreshContext is the core contract: a
// summarize — automatic or manual — replaces the complete history with the
// checkpoint pair. Nothing of the shadowed conversation stays in the model
// context.
func TestLandCheckpoint_ReplacesHistoryWithFreshContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		run  func(*Agent) error
	}{
		{"automatic in-flight", func(a *Agent) error {
			return a.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{})
		}},
		{"manual /compress", func(a *Agent) error { return a.Compact(context.Background()) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent, _ := landingTestAgent(t, "CHECKPOINT body")
			agent.history = midTurnHistory()
			before := landedHistory(agent)

			if err := tc.run(agent); err != nil {
				t.Fatalf("compaction: %v", err)
			}

			landed := landedHistory(agent)
			assertCheckpointLanded(t, landed, "CHECKPOINT body")
			for _, m := range landed {
				if strings.Contains(m.Content, "write the fix plan") || strings.Contains(m.Content, "plan body") {
					t.Errorf("shadowed conversation leaked into the fresh model context: %q", m.Content)
				}
			}
			if len(landed) >= len(before) {
				t.Errorf("landed %d messages from %d — the summarize did not shadow the history", len(landed), len(before))
			}
		})
	}
}

// TestCompact_AutomaticToolHeavyTurnLandsUnderCeiling is the export regression
// end-to-end: one user request followed by many tool rounds, a hard ceiling the
// history exceeds. After the summarize the landed context is the pair alone, far
// under that ceiling, the summary is the model's own text (no truncation note),
// and the reactive hard fallback is NOT needed — so the 20% → 19% loop cannot
// start.
func TestCompact_AutomaticToolHeavyTurnLandsUnderCeiling(t *testing.T) {
	agent, _ := landingTestAgent(t, "CHECKPOINT body with the pending job")
	agent.cfg.ContextCompression.Thresholds.HardPercent = 20
	agent.cfg.Model.ContextWindow = 100000
	agent.SetContextWindow(100000)
	agent.history = toolHeavyTurnHistory(40)

	before := estimateTokensFromHistory(landedHistory(agent))
	ceiling := hardCeilingTokens(agent)
	if before <= ceiling {
		t.Fatalf("fixture does not reproduce the export: history %d tokens, ceiling %d", before, ceiling)
	}

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{}); err != nil {
		t.Fatalf("automatic compaction: %v", err)
	}

	landed := landedHistory(agent)
	assertCheckpointLanded(t, landed, "CHECKPOINT body with the pending job")
	if strings.Contains(landed[0].Content, "summary truncated") {
		t.Errorf("the summary was truncated instead of landed whole: %q", landed[0].Content)
	}
	total := estimateTokensFromHistory(landed) + agent.fixedCostTokens()
	if total > ceiling {
		t.Errorf("landed context = %d tokens, over the hard ceiling %d — the compaction that fired cannot fit what it landed", total, ceiling)
	}
	if total > before/10 {
		t.Errorf("landed context = %d tokens vs %d before — the summarize did not replace the history with a fresh context", total, before)
	}
	// The reactive fallback must find nothing to do: it is what produced the
	// export's "hard fallback: 20% → 19% · 4 messages dropped" banner.
	if _, _, cut := agent.enforceContextCeilingLocked(); cut {
		t.Error("hard-ceiling fallback fired right after a summarize landed — the landing left the context over the ceiling")
	}
}

// TestCompact_RepeatedSummarizeStaysSmall pins the ratchet the export hit: after
// a compaction lands, the next turn's work must not drag the whole shadowed
// conversation back into the model context, so a second summarize re-condenses
// the pair plus the new work — never the original 40 rounds.
func TestCompact_RepeatedSummarizeStaysSmall(t *testing.T) {
	agent, _ := landingTestAgent(t, "FIRST checkpoint", "SECOND checkpoint")
	agent.cfg.ContextCompression.Thresholds.HardPercent = 20
	agent.cfg.Model.ContextWindow = 100000
	agent.SetContextWindow(100000)
	agent.history = toolHeavyTurnHistory(40)

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{}); err != nil {
		t.Fatalf("first compaction: %v", err)
	}
	// One more round of work lands after the checkpoint.
	agent.mu.Lock()
	agent.history = append(agent.history,
		Message{Type: Content, Role: User, Content: "keep going"},
		Message{Type: Content, Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{
			{ID: "n1", Name: "read_file", Arguments: `{"path":"docs/index.md"}`},
		}},
		Message{Type: Content, Role: ToolRole, ToolCallID: "n1", Content: "index body"})
	agent.mu.Unlock()

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{}); err != nil {
		t.Fatalf("second compaction: %v", err)
	}
	landed := landedHistory(agent)
	assertCheckpointLanded(t, landed, "SECOND checkpoint")
	if total := estimateTokensFromHistory(landed) + agent.fixedCostTokens(); total > hardCeilingTokens(agent) {
		t.Errorf("second landing = %d tokens, over the ceiling %d", total, hardCeilingTokens(agent))
	}
}

// TestEventsToHistory_SummarizeReplayUsesPersistedTail pins replay parity: the
// restored transcript is the checkpoint pair plus the tail the landing persisted
// on the compaction_summary event — so a restored session continues on exactly
// the context the live one continued from (the export restored at 1,710 tokens
// while the live context was at 200,207).
func TestEventsToHistory_SummarizeReplayUsesPersistedTail(t *testing.T) {
	tail := []Message{
		{Type: Content, Role: User, Content: "write the fix plan"},
		{Type: Content, Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{
			{ID: "c1", Name: "read_file", Arguments: `{"path":"bugs.md"}`},
		}},
		{Type: Content, Role: ToolRole, ToolCallID: "c1", Content: "plan body"},
	}
	events := summarizeTxEvents("cx-tail", "u1", "a1", "the summary", 2)
	events[4].CompactionTx.Tail = tail

	got := EventsToHistory(events)
	want := []Message{
		{Type: Content, Role: User, Content: frameCompactedSummary("the summary")},
	}
	want = append(want, tail...)
	if len(got) != len(want) {
		t.Fatalf("replayed %d messages, want %d (checkpoint message + persisted tail)", len(got), len(want))
	}
	for i := range want {
		if got[i].Role != want[i].Role || got[i].Content != want[i].Content {
			t.Errorf("replayed[%d] = %v %q, want %v %q", i, got[i].Role, got[i].Content, want[i].Role, want[i].Content)
		}
	}
}

// TestCompactSummaryInstruction_HasRestartDirective pins the checkpoint contract
// that makes the pair-only landing resumable: the summary itself must carry an
// imperative restart order (## Current Work / ## Next Step / ## Restart
// Directive) telling the model what to do next, since no verbatim copy of the
// turn follows the checkpoint any more.
func TestCompactSummaryInstruction_HasRestartDirective(t *testing.T) {
	instruction := compactSummaryInstruction
	idx := strings.Index(instruction, "## Restart Directive")
	if idx < 0 {
		t.Fatal("instruction must carry a ## Restart Directive section")
	}
	if next := strings.Index(instruction, "## Next Step"); next < 0 || next > idx {
		t.Error("## Restart Directive must follow ## Next Step (the resume order builds on the next action)")
	}
	if crit := strings.Index(instruction, "## Critical Context"); crit >= 0 && crit < idx {
		t.Error("## Restart Directive must precede ## Critical Context")
	}
	if !strings.Contains(instruction, "second person") || !strings.Contains(instruction, "focus") {
		t.Error("the restart rules must demand an imperative order that names the focus to preserve")
	}
}

// TestCompactSummaryPreamble_PointsAtTheCheckpoint pins the framing wording: the
// pair IS the post-compaction context, so the preamble must point the model at
// the checkpoint's own Next Step / Restart Directive rather than at "the
// messages that follow" (there are none).
func TestCompactSummaryPreamble_PointsAtTheCheckpoint(t *testing.T) {
	if strings.Contains(compactSummaryPreamble, "messages that follow") {
		t.Error("preamble must not point at messages that follow: the checkpoint pair is the entire post-compaction context")
	}
	for _, want := range []string{"Next Step", "Restart Directive"} {
		if !strings.Contains(compactSummaryPreamble, want) {
			t.Errorf("preamble must point the model at the checkpoint's %q", want)
		}
	}
}
