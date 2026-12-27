// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"encoding/json"
	"strings"
	"testing"
)

type fullResultTestTool struct {
	output string
}

func (m *fullResultTestTool) Schema() ToolSchema {
	return ToolSchema{Name: "mock_tool", Description: "test"}
}
func (m *fullResultTestTool) Execute(input string) (string, error) { return m.output, nil }
func (m *fullResultTestTool) IsRetryable(err error) bool            { return false }

// TestAgentFullToolResultPreservedAlongsideBudgetedModelContent verifies that
// when context-budget truncation shortens a large tool result for the model,
// EventToolResult still carries the complete raw tool output in FullToolResult
// (with json:"-" so session .jsonl persistence never bloats) while model history
// keeps only the budgeted content (Hard Rule 7).
func TestAgentFullToolResultPreservedAlongsideBudgetedModelContent(t *testing.T) {
	p := registerUniqueArgToolProvider(1)
	fullOut := "HEAD-MARKER-123\n" +
		strings.Repeat("L01234_middlefillerline\n", 2000) +
		"\nUNIQUE-ELIDED-MIDDLE-NEEDLE\n" +
		strings.Repeat("L98765_tailfillerline\n", 2000) +
		"\nTAIL-MARKER-END"
	agent := NewAgent(Config{
		Model:              testModel(p.API()),
		SystemPrompt:       "test",
		Logger:             NewLogger(Error),
		Tools:              []Tool{&fullResultTestTool{output: fullOut}},
		ContextCompression: ContextCompressionConfig{MaxTokens: 40000}, // tool limit = 10000
	})
	obs := runAgentCollectingEvents(t, agent, "call tools")

	var found *OutputEvent
	for i, e := range obs.Events() {
		if e.Type == EventToolResult {
			ev := e
			found = &ev
			_ = i
			break
		}
	}
	if found == nil {
		t.Fatal("no EventToolResult emitted")
	}
	assertToolResultEventFields(t, found, fullOut)
	assertNoFullToolResultJSONPersistence(t, found)
	assertToolHistoryBudgeted(t, agent)
}

func assertToolResultEventFields(t *testing.T, found *OutputEvent, fullOut string) {
	t.Helper()
	if len(found.Text) >= len(fullOut) || strings.Contains(found.Text, "UNIQUE-ELIDED-MIDDLE-NEEDLE") {
		t.Fatalf("expected model-facing Text to be budget-truncated (len=%d of %d)", len(found.Text), len(fullOut))
	}
	if found.FullToolResult != fullOut {
		t.Fatalf("FullToolResult len=%d, want full untruncated output len=%d", len(found.FullToolResult), len(fullOut))
	}
}

func assertNoFullToolResultJSONPersistence(t *testing.T, found *OutputEvent) {
	t.Helper()
	rawJSON, err := json.Marshal(found)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), "UNIQUE-ELIDED-MIDDLE-NEEDLE") || strings.Contains(string(rawJSON), "FullToolResult") {
		t.Fatal("FullToolResult must have json:\"-\" so session .jsonl marshaling never persists it")
	}
}

func assertToolHistoryBudgeted(t *testing.T, agent *Agent) {
	t.Helper()
	for _, m := range copyAgentHistory(agent) {
		if m.Role == ToolRole && strings.Contains(m.Content, "UNIQUE-ELIDED-MIDDLE-NEEDLE") {
			t.Fatal("full tool output leaked into model tool message history")
		}
	}
}
