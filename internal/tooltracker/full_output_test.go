// SPDX-License-Identifier: GPL-3.0-or-later

package tooltracker

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tui"
)

// TestTrackerResultCarriesFullToolOutput verifies a result with FullToolResult
// stores it on the widget for native-chat full-output paging while leaving
// terminal display output as ev.Text, and clears it on later SetOutput.
func TestTrackerResultCarriesFullToolOutput(t *testing.T) {
	tr := New(func(name, input string) *tui.ToolExecutionComponent {
		return tui.NewToolExecution(name, input)
	})
	tr.OnCall(&agentic.OutputEvent{Type: agentic.EventToolCall, ToolName: "bash", ToolCallID: "c1", ToolInput: `{"command":"seq 1 1000"}`})
	full := strings.Repeat("line-of-full-output\n", 5000)
	tc := tr.OnResult(&agentic.OutputEvent{
		Type:           agentic.EventToolResult,
		ToolName:       "bash",
		ToolCallID:     "c1",
		Text:           "short model preview",
		FullToolResult: full,
	})
	if tc == nil {
		t.Fatal("OnResult did not return widget")
	}
	snap := tc.Snapshot()
	if snap.Output != "short model preview" {
		t.Fatalf("snapshot Output = %q, want model-facing text", snap.Output)
	}
	if snap.FullOutput != full {
		t.Fatalf("snapshot FullOutput len = %d, want %d", len(snap.FullOutput), len(full))
	}
	// A subsequent SetOutput (e.g. replay/progress overwrite) resets full output.
	tc.SetOutput("other")
	if got := tc.Snapshot().FullOutput; got != "" {
		t.Fatalf("SetOutput did not clear FullOutput, got len=%d", len(got))
	}
}
