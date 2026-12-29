// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func TestIsGuardrailResult(t *testing.T) {
	tests := []struct {
		name string
		text string
		want bool
	}{
		{"budget exceeded", "[goa-system] Tool call budget exceeded", true},
		{"duplicate hint", "[goa-system] This exact tool call (same tool with same arguments) was already executed this turn", true},
		{"loop guardrail", "[goa-system] Loop guardrail: repeated too many times", true},
		{"real tool result", "written", false},
		{"error result", "Error: file not found", false},
		{"whitespace budget", "  [goa-system] Tool call budget exceeded  ", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsGuardrailResult(tt.text); got != tt.want {
				t.Errorf("IsGuardrailResult(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

// TestSynthesizeAssistantBuffer_PreservesThinkingWithoutContent verifies that
// a thinking-only round (DeepSeek reasoning_content with empty content — the
// normal shape before a tool call) keeps thinking in Thinking and leaves
// Content empty. Promoting reasoning into Content sends it back to DeepSeek
// as visible answer text with an empty reasoning_content, which inverts the
// model's channels (" " in thinking, reasoning in content, DSML calls inside
// reasoning_content — export goa-export-20261229-203834).
func TestSynthesizeAssistantBuffer_PreservesThinkingWithoutContent(t *testing.T) {
	agent := NewAgent(Config{
		SystemPrompt: "test",
		Logger:       NewLogger(Error),
	})

	// Simulate a thinking-only round (DeepSeek reasoning_content, no content).
	agent.thinkingBuf.WriteString("I need to check the test file.")
	// contentBuf stays empty.

	msg := agent.synthesizeAssistantBuffer()

	if msg.Content != "" {
		t.Errorf("expected empty content (thinking must never be promoted), got %q", msg.Content)
	}
	if msg.Thinking != "I need to check the test file." {
		t.Errorf("expected thinking preserved verbatim, got %q", msg.Thinking)
	}

	// migrateMessage must produce a thinking block carrying the reasoning and
	// no non-empty text block duplicating or replacing it.
	pm := migrateMessage(msg)
	var textBlocks, thinkingBlocks int
	for _, b := range pm.Content {
		switch b.Type {
		case provider.ContentBlockText:
			if b.Text != "" {
				textBlocks++
			}
		case provider.ContentBlockThinking:
			thinkingBlocks++
			if b.Thinking != "I need to check the test file." {
				t.Errorf("unexpected thinking block text: %q", b.Thinking)
			}
		}
	}
	if textBlocks != 0 {
		t.Errorf("expected 0 non-empty text blocks, got %d", textBlocks)
	}
	if thinkingBlocks != 1 {
		t.Errorf("expected exactly 1 thinking block, got %d", thinkingBlocks)
	}
}

// TestSynthesizeAssistantBuffer_KeepsThinkingWhenContentExists verifies that
// when both content and thinking are present, each stays in its own field and
// maps to its own block type.
func TestSynthesizeAssistantBuffer_KeepsThinkingWhenContentExists(t *testing.T) {
	agent := NewAgent(Config{
		SystemPrompt: "test",
		Logger:       NewLogger(Error),
	})

	agent.contentBuf.WriteString("Here is the answer.")
	agent.thinkingBuf.WriteString("Let me think about this.")

	msg := agent.synthesizeAssistantBuffer()

	if msg.Content != "Here is the answer." {
		t.Errorf("expected original content, got %q", msg.Content)
	}
	if msg.Thinking != "Let me think about this." {
		t.Errorf("expected thinking preserved, got %q", msg.Thinking)
	}

	pm := migrateMessage(msg)
	var texts, thinkings []string
	for _, b := range pm.Content {
		switch b.Type {
		case provider.ContentBlockText:
			if b.Text != "" {
				texts = append(texts, b.Text)
			}
		case provider.ContentBlockThinking:
			thinkings = append(thinkings, b.Thinking)
		}
	}
	if len(texts) != 1 || texts[0] != "Here is the answer." {
		t.Errorf("expected one text block with answer only, got %v", texts)
	}
	if len(thinkings) != 1 || thinkings[0] != "Let me think about this." {
		t.Errorf("expected one thinking block with thinking only, got %v", thinkings)
	}
}
