// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

// TestToolItemPrefersFullToolOutputOverModelPreview verifies native-chat
// full-output paging stores the complete unbudgeted tool output (not the
// model-context semantic-budget preview) into toolFullOutputs and caps inline
// Tool.Output at ToolInlineOutputBytes with exact OutputTotalBytes.
func TestToolItemPrefersFullToolOutputOverModelPreview(t *testing.T) {
	full := "TAIL-MARKER-" + strings.Repeat("abcdef123456\n", 12000) + "-END"
	tap := &chatTap{
		toolFullOutputs: map[string]string{},
		firstSeenMS:     map[int]int64{},
	}
	pctx := &projectionCtx{tap: tap, nowMS: 1000}
	es := tui.EntrySnapshot{
		Data: tui.MessageData{ID: 7},
		RawSummary: tui.ToolSnapshot{
			ToolCallID: "call-big",
			Name:       "bash",
			Status:     "success",
			Output:     "short semantic preview (3516 bytes worth of summary)",
			FullOutput: full,
		},
	}
	it, ok := pctx.toolItem("42", es)
	if !ok || it.Tool == nil {
		t.Fatal("toolItem did not produce tool item")
	}
	if tap.toolFullOutputs["42"] != full {
		t.Fatalf("toolFullOutputs[42] len=%d, want full len=%d", len(tap.toolFullOutputs["42"]), len(full))
	}
	if !it.Tool.OutputTruncated || it.Tool.OutputTotalBytes != len(full) {
		t.Fatalf("OutputTruncated=%v OutputTotalBytes=%d, want true and %d", it.Tool.OutputTruncated, it.Tool.OutputTotalBytes, len(full))
	}
	if len(it.Tool.Output) != chat.ToolInlineOutputBytes {
		t.Fatalf("inline Output len=%d, want %d", len(it.Tool.Output), chat.ToolInlineOutputBytes)
	}
	if !strings.HasPrefix(full, it.Tool.Output) {
		t.Fatal("inline Output must be exact prefix of full tool output")
	}
}
