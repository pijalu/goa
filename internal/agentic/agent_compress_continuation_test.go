// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// The 2026-12-05 got export: a hard-layer compaction fired mid-turn (round>0,
// five tool results pending), the summarize path landed only the checkpoint
// pair, the post-compaction request therefore carried [system, checkpoint,
// assistant-echo] and the model re-emitted the 13,172-char checkpoint verbatim
// as its final answer (finish_reason=stop, no tool calls) — the turn ended and
// the user had to type "Resume work" to restart it.
//
// These tests pin the fix: an IN-FLIGHT (automatic) compaction keeps the
// current turn's continuation tail, so the post-compaction request always ends
// on a message that demands action, while a manual /compress keeps the bare
// pair (its continuation point is the user's next message).

// continuationTestAgent builds an agent whose summarize replies are the given
// texts, in order, and which records every provider context it is handed.
func continuationTestAgent(t *testing.T, replies ...string) (*Agent, *scriptedSummarizeProvider) {
	t.Helper()
	p := &scriptedSummarizeProvider{
		api:     provider.Api(fmt.Sprintf("continuation-probe-%d", testProviderCounter.Add(1))),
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

// landedHistory snapshots history for assertions without racing compaction's
// lock.
func landedHistory(a *Agent) []Message {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Message(nil), a.history...)
}

// assertCheckpointPair checks the two messages every compaction lands first: the
// framed checkpoint request and the model's echo of want.
func assertCheckpointPair(t *testing.T, landed []Message, want string) {
	t.Helper()
	if len(landed) < 2 {
		t.Fatalf("landed history = %d messages, want at least the checkpoint pair", len(landed))
	}
	if landed[0].Role != User || !strings.HasPrefix(landed[0].Content, compactSummaryPreamble) {
		t.Fatalf("landed[0] must be the framed checkpoint request, got role=%v", landed[0].Role)
	}
	if landed[1].Role != Assistant || !strings.Contains(landed[1].Content, want) {
		t.Fatalf("landed[1] must be the checkpoint echo, got role=%v content=%q", landed[1].Role, landed[1].Content)
	}
}

// assertRequestEndsWithPendingWork checks the request the model actually
// receives does not end on the checkpoint echo — ending there is what made the
// model restate the checkpoint as its answer and stop the turn.
func assertRequestEndsWithPendingWork(t *testing.T, a *Agent) {
	t.Helper()
	pCtx := a.buildProviderContext(context.Background())
	if n := len(pCtx.Messages); n == 0 {
		t.Fatal("post-compaction provider context is empty")
	} else if last := pCtx.Messages[n-1]; last.Role == provider.RoleAssistant {
		t.Fatalf("post-compaction request ends on an assistant message (%v): the model can only restate the checkpoint", last.Role)
	}
}

// TestCompact_AutomaticPreservesContinuationTail is the core regression: an
// in-flight compaction must land the checkpoint pair AND the current turn, so
// the next request ends on the pending tool results instead of the checkpoint
// echo.
func TestCompact_AutomaticPreservesContinuationTail(t *testing.T) {
	agent, _ := continuationTestAgent(t, "CHECKPOINT body")
	agent.history = midTurnHistory()

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{resume: true}); err != nil {
		t.Fatalf("automatic compaction: %v", err)
	}

	landed := landedHistory(agent)
	if len(landed) < 3 {
		t.Fatalf("landed history = %d messages, want the checkpoint pair plus the current turn", len(landed))
	}
	assertCheckpointPair(t, landed, "CHECKPOINT body")
	if last := landed[len(landed)-1]; last.Role != ToolRole {
		t.Fatalf("last landed message role = %v, want tool (the pending results the model must act on)", last.Role)
	}

	// The resume point must be the current turn only: the superseded turn is
	// what the checkpoint condensed.
	tail := landed[2:]
	for _, m := range tail {
		if m.Content == "old request" || m.Content == "old answer" {
			t.Error("continuation tail must start at the current turn, not the shadowed one")
		}
	}
	if tail[0].Content != "write the fix plan" {
		t.Errorf("tail must open with the current user request, got %q", tail[0].Content)
	}

	// And the request the model actually receives must not end on the
	// checkpoint echo — that is what made the model restate it as an answer.
	assertRequestEndsWithPendingWork(t, agent)
}

// TestCompact_PreTurnAutomaticPreservesUserRequest pins the other automatic
// caller (prepareTurn): the user's request was just appended and is followed by
// nothing else, so the checkpoint pair alone would swallow it and ask the model
// to answer a checkpoint.
func TestCompact_PreTurnAutomaticPreservesUserRequest(t *testing.T) {
	agent, _ := continuationTestAgent(t, "CHECKPOINT body")
	agent.history = []Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "earlier question"},
		{Type: Content, Role: Assistant, Content: "earlier answer"},
		{Type: Content, Role: User, Content: "implement the goal manager"},
	}

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{resume: true}); err != nil {
		t.Fatalf("automatic compaction: %v", err)
	}

	agent.mu.Lock()
	landed := append([]Message(nil), agent.history...)
	agent.mu.Unlock()

	if len(landed) != 3 {
		t.Fatalf("landed history = %d messages, want checkpoint pair + the user request", len(landed))
	}
	if landed[2].Role != User || landed[2].Content != "implement the goal manager" {
		t.Fatalf("the in-flight user request must survive compaction, got role=%v content=%q", landed[2].Role, landed[2].Content)
	}
}

// TestCompact_ManualKeepsCheckpointPairOnly pins the manual contract: /compress
// runs at a turn boundary, where the user's next message is the continuation
// point, so no tail is preserved.
func TestCompact_ManualKeepsCheckpointPairOnly(t *testing.T) {
	agent, _ := continuationTestAgent(t, "CHECKPOINT body")
	agent.history = midTurnHistory()

	if err := agent.Compact(context.Background()); err != nil {
		t.Fatalf("manual compaction: %v", err)
	}

	agent.mu.Lock()
	n := len(agent.history)
	agent.mu.Unlock()
	if n != 2 {
		t.Fatalf("manual compaction landed %d messages, want the bare 2-message pair", n)
	}
}

// TestCompact_AutomaticTailEndingOnAssistantDropsTail pins the boundary case: a
// tail whose span ends on a completed assistant answer has no pending work to
// resume, so the bare pair is landed (no echo-ending request).
func TestCompact_AutomaticTailEndingOnAssistantDropsTail(t *testing.T) {
	agent, _ := continuationTestAgent(t, "CHECKPOINT body")
	agent.history = []Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "question"},
		{Type: Content, Role: Assistant, Content: "complete answer."},
	}

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{resume: true}); err != nil {
		t.Fatalf("automatic compaction: %v", err)
	}

	agent.mu.Lock()
	n := len(agent.history)
	agent.mu.Unlock()
	if n != 2 {
		t.Fatalf("landed %d messages, want the bare pair when nothing is in flight", n)
	}
}

// TestContinuationTail_ElidesOversizedToolResults pins the budget: a tail that
// exceeds its share of the window keeps every message but replaces the oldest
// tool-result bodies with the micro-compaction marker, so the round the model is
// resuming survives while the tail still fits.
func TestContinuationTail_ElidesOversizedToolResults(t *testing.T) {
	agent, _ := continuationTestAgent(t, "CHECKPOINT body")
	// Window sized so the tail budget holds exactly one big result: the older
	// results must be elided, the newest must survive.
	agent.cfg.Model.ContextWindow = 4000
	agent.SetContextWindow(4000)

	big := strings.Repeat("r", 4000) // ~1000+ tokens per result
	agent.history = []Message{
		{Type: Content, Role: System, Content: "You are helpful"},
		{Type: Content, Role: User, Content: "go"},
		{Type: Content, Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{
			{ID: "c1", Name: "read_file", Arguments: "{}"},
			{ID: "c2", Name: "read_file", Arguments: "{}"},
			{ID: "c3", Name: "read_file", Arguments: "{}"},
		}},
		{Type: Content, Role: ToolRole, ToolCallID: "c1", Content: big},
		{Type: Content, Role: ToolRole, ToolCallID: "c2", Content: big},
		{Type: Content, Role: ToolRole, ToolCallID: "c3", Content: big},
	}

	boundary, tail := agent.continuationTail(agent.history)
	if boundary != 1 {
		t.Fatalf("tail boundary = %d, want 1 (the last user message)", boundary)
	}
	if len(tail) != 5 {
		t.Fatalf("tail = %d messages, want the whole current turn preserved (5)", len(tail))
	}
	marker := microFallbackConfig(agent.cfg.ContextCompression.MicroCompaction).TruncatedMarker
	if tail[0].Content != "go" {
		t.Errorf("tail must open with the user request, got %q", tail[0].Content)
	}
	elided := 0
	for _, m := range tail {
		if m.Role == ToolRole && m.Content == marker {
			elided++
		}
	}
	if elided == 0 {
		t.Error("oversized tail tool results must be elided to fit the budget")
	}
	// Newest results are the ones the model is about to act on: at least the
	// last one must keep its body.
	if tail[len(tail)-1].Content != big {
		t.Error("the newest tool result must survive unelided")
	}
	if budget := agent.continuationTailBudget(); budget > 0 && continuationTailTokens(tail) > budget {
		t.Errorf("bounded tail = %d tokens, over its budget %d", continuationTailTokens(tail), budget)
	}
}

// TestCompactSummaryInstruction_HasRestartDirective pins the checkpoint contract
// addition: automatic compaction must hand the resuming model an imperative
// restart order carrying the current focus, so the summary itself tells the
// model to continue the work instead of re-reading or restarting it.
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

// TestAgent_AutomaticCompactionMidTurnKeepsWorking proves the end-to-end loop
// consequence: after a mid-turn compaction the model is handed its pending tool
// results and can keep calling tools, instead of answering with the checkpoint.
func TestAgent_AutomaticCompactionMidTurnKeepsWorking(t *testing.T) {
	agent, p := continuationTestAgent(t, "CHECKPOINT body")
	agent.history = midTurnHistory()

	if err := agent.compressHistoryWith(context.Background(), CompressionSummarize, compressIntent{resume: true}); err != nil {
		t.Fatalf("automatic compaction: %v", err)
	}

	ctxs := p.recorded()
	if len(ctxs) != 1 {
		t.Fatalf("expected 1 provider call (the summarize), got %d", len(ctxs))
	}
	post := agent.buildProviderContext(context.Background())
	texts := payloadTexts(post.Messages)
	for _, want := range []string{"write the fix plan", "plan body", "9 matches"} {
		if !strings.Contains(texts, want) {
			t.Errorf("post-compaction request must still carry %q (the live work)", want)
		}
	}
}
