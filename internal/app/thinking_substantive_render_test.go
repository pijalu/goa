// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
)

// thinkingDeltas feeds live assistant thinking deltas to the stream handler.
func thinkingDeltas(app *App, texts ...string) {
	for _, txt := range texts {
		app.handleStreamContent(&agentic.OutputEvent{
			Type: agentic.EventContent, State: agentic.StateThinking, Role: agentic.Assistant,
			Text: txt, IsDelta: true,
		})
	}
}

// countThinkingHeaders counts rendered "thinking..." block headers.
func countThinkingHeaders(app *App) int {
	return strings.Count(strings.Join(app.subs.chat.Render(100), "\n"), "thinking...")
}

// A deepseek round with no reasoning before a tool call emits quote-only
// reasoning_content deltas (export goa-export-20270102-183712: thinking `" "`
// between consecutive tool calls). They must never open a thinking block.
func TestThinkingJunkOnlyRound_RendersNoThinkingBlock(t *testing.T) {
	app := New(testSubsystems())

	thinkingDeltas(app, `"`, ` "`)

	if got := countThinkingHeaders(app); got != 0 {
		t.Errorf("quote-only reasoning rendered %d thinking blocks:\n%s",
			got, strings.Join(app.subs.chat.Render(100), "\n"))
	}

	// The segment ends at the next tool call: the never-rendered junk is
	// dropped and the following real round starts clean.
	app.handleToolCall(&agentic.OutputEvent{
		Type: agentic.EventToolCall, State: agentic.StateToolCall,
		ToolName: "bash", ToolInput: `{"command":"find ."}`, ToolCallID: "call_1",
	})
	thinkingDeltas(app, "Real reasoning")
	if got := countThinkingHeaders(app); got != 1 {
		t.Errorf("real reasoning after junk round rendered %d thinking blocks, want 1:\n%s",
			got, strings.Join(app.subs.chat.Render(100), "\n"))
	}
}

// Whitespace-only reasoning is likewise junk.
func TestThinkingWhitespaceOnlyRound_RendersNoThinkingBlock(t *testing.T) {
	app := New(testSubsystems())

	thinkingDeltas(app, " ", "\t\n")

	if got := countThinkingHeaders(app); got != 0 {
		t.Errorf("whitespace-only reasoning rendered %d thinking blocks", got)
	}
}

// Junk deltas that precede substantive text in the SAME segment open exactly
// one block, whose text carries the full accumulated content.
func TestThinkingJunkThenSubstantive_RendersOneBlock(t *testing.T) {
	app := New(testSubsystems())

	thinkingDeltas(app, `"`, ` "`, " Check the schema first")

	if got := countThinkingHeaders(app); got != 1 {
		t.Fatalf("junk-then-substantive reasoning rendered %d thinking blocks, want 1:\n%s",
			got, strings.Join(app.subs.chat.Render(100), "\n"))
	}
	if !containsRendered(app.subs.chat, `" " Check the schema first`) {
		t.Errorf("block text missing the accumulated prefix:\n%s",
			strings.Join(app.subs.chat.Render(100), "\n"))
	}
}

// A junk opening inside a continuing thinking block (block already visible)
// appends without spawning a second block.
func TestThinkingJunkDeltaInsideOpenBlock_AppendsWithoutNewBlock(t *testing.T) {
	app := New(testSubsystems())

	thinkingDeltas(app, "Real thought")
	thinkingDeltas(app, `" "`)

	if got := countThinkingHeaders(app); got != 1 {
		t.Errorf("junk delta inside an open block produced %d thinking headers, want 1", got)
	}
}

// Replayed sessions share the rule: stored junk reasoning deltas must not
// resurrect as thinking blocks on restore.
func TestThinkingJunk_ReplaySuppressed(t *testing.T) {
	app := New(testSubsystems())
	app.replayBatch = true

	thinkingDeltas(app, `"`, ` "`)
	if got := countThinkingHeaders(app); got != 0 {
		t.Fatalf("replayed junk reasoning rendered %d thinking blocks", got)
	}

	thinkingDeltas(app, "Restored real reasoning")
	if got := countThinkingHeaders(app); got != 1 {
		t.Errorf("replayed real reasoning rendered %d thinking blocks, want 1", got)
	}
}

// Real reasoning keeps rendering exactly as before (regression guard).
func TestThinkingSubstantiveDelta_StillRenders(t *testing.T) {
	app := New(testSubsystems())

	thinkingDeltas(app, "Review the fixture list first")

	if got := countThinkingHeaders(app); got != 1 {
		t.Fatalf("substantive reasoning rendered %d thinking blocks, want 1", got)
	}
	if !containsRendered(app.subs.chat, "Review the fixture list first") {
		t.Error("substantive reasoning text missing from the block")
	}
}
