// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

// Terminal-output validation (bugs.md guideline 5) for the two spinner/thinking
// fixes: the full production component tree renders on a fake terminal, events
// flow through handleAgentOutputEvent, and every assertion reads the real
// AgentFrame the engine paints.

// Tool-wait auto-summarize on a live turn: while the summarize spinner owns
// the status line, compaction_end must hand the line back to the turn — the
// final frame keeps a spinning status row instead of going dark.
func TestFilmstrip_ToolWaitSummarizeEndRestoresSpinnerRow(t *testing.T) {
	sc := newUIScenario(t, 110, 34)
	sc.app.markSessionActive()

	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventToolCall, State: agentic.StateToolCall,
		ToolName: "ask_user_question", ToolInput: `{"question":"continue?"}`, ToolCallID: "call_1",
	})
	sc.apply(summarizeProgressEventWith("Checkpoint summary body", 64, 22, 2900))
	if sc.statusText() == "" || !strings.Contains(sc.statusText(), "Summarizing context") {
		t.Fatalf("precondition: summarize spinner not owning status line: %q", sc.statusText())
	}

	endSnap := sc.apply(&agentic.OutputEvent{
		Type:         agentic.EventCompactionEnd,
		CompactionTx: &agentic.CompactionTx{ID: "cx-film-toolwait"},
	})

	if sc.statusText() == "" {
		t.Fatal("spinner row went dark after mid-turn compaction end")
	}
	// The tool batch is still buffered, so the restored label is the tool
	// progress one; either way the visible frame must carry a live status row.
	if !strings.Contains(sc.statusText(), "Tool calling") && !strings.Contains(sc.statusText(), "Answering") {
		t.Errorf("restored status = %q, want a live in-turn label", sc.statusText())
	}
	if renderedContainsLine(endSnap.Frame.Visible, sc.statusText()) < 0 {
		t.Errorf("restored spinner text not painted on the terminal frame:\n%s",
			strings.Join(endSnap.Frame.Visible, "\n"))
	}
	if strings.Contains(strings.Join(endSnap.Frame.Visible, "\n"), "Summary stream") {
		t.Error("summarize panel still painted after compaction end")
	}
}

// deepseek quote-only reasoning between tool calls: no thinking block may be
// painted, before or after the tool call boundary.
func TestFilmstrip_QuoteOnlyThinkingNeverPaints(t *testing.T) {
	sc := newUIScenario(t, 110, 34)

	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
		Text: `"`, IsDelta: true,
	})
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
		Text: ` "`, IsDelta: true,
	})
	junkSnap := sc.filmstrip().Last()
	if renderedContainsLine(junkSnap.Frame.Visible, "thinking...") >= 0 {
		t.Errorf("quote-only reasoning painted a thinking block:\n%s",
			strings.Join(junkSnap.Frame.Visible, "\n"))
	}

	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventToolCall, State: agentic.StateToolCall,
		ToolName: "bash", ToolInput: `{"command":"ls"}`, ToolCallID: "call_1",
	})
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventToolResult, State: agentic.StateToolResult, ToolName: "bash",
		Text: "file1\nfile2", ToolCallID: "call_1",
	})
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
		Text: `"`, IsDelta: true,
	})
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
		Text: ` "`, IsDelta: true,
	})
	final := sc.filmstrip().Last()
	frame := strings.Join(final.Frame.Visible, "\n")
	if strings.Count(frame, "thinking...") != 0 {
		t.Errorf("deepseek junk rounds painted %d thinking blocks:\n%s",
			strings.Count(frame, "thinking..."), frame)
	}

	// Substantive reasoning right after still renders normally.
	sc.apply(&agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
		Text: "Comparing the two pragma lists now", IsDelta: true,
	})
	real := sc.filmstrip().Last()
	if !containsRendered(sc.chat, "Comparing the two pragma lists now") {
		t.Errorf("substantive reasoning not rendered:\n%s", strings.Join(real.Frame.Visible, "\n"))
	}
}
