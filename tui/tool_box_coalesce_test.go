// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"
)

type countingToolRenderer struct {
	callCount   int
	resultCount int
}

func (r *countingToolRenderer) RenderCall(args map[string]any, ctx RenderContext) string {
	r.callCount++
	return "call-header"
}

func (r *countingToolRenderer) RenderResult(output string, ctx RenderContext) string {
	r.resultCount++
	if output == "" {
		return ""
	}
	return "body:" + output
}

func (r *countingToolRenderer) PreviewLines() int             { return 20 }
func (r *countingToolRenderer) HideResultWhenCollapsed() bool { return false }
func (r *countingToolRenderer) SummarizeResult(output string, ctx RenderContext) string {
	return "summary:" + strings.TrimSpace(output)
}

func TestToolWidgetCoalescesSetterBurstBeforeRender(t *testing.T) {
	tc := NewToolExecution("bash", "{}")
	cr := &countingToolRenderer{}
	tc.renderer = cr
	tc.SetToolViewPolicy(nil) // attach new renderer's box once, then measure burst below
	cr.callCount, cr.resultCount = 0, 0

	// Tracker-style replay burst for one tool call (progress + result + finalize).
	tc.SetArgsJSON(`{"command":"echo hi"}`)
	tc.SetArgsComplete()
	tc.SetStatus(ToolRunning)
	tc.SetOutput("partial 1\n")
	tc.SetPartial(true)
	tc.SetOutput("partial 2\n")
	tc.SetPartial(true)
	tc.SetStatus(ToolSuccess)
	tc.SetOutput("final output\n")
	tc.SetPartial(false)

	if cr.callCount != 0 || cr.resultCount != 0 {
		t.Fatalf("setters rendered box eagerly: RenderCall=%d RenderResult=%d, want 0 before paint/echo", cr.callCount, cr.resultCount)
	}

	lines := tc.Render(100)
	joined := strings.Join(lines, "\n")
	if cr.callCount != 1 || cr.resultCount != 1 {
		t.Fatalf("after one Render: RenderCall=%d RenderResult=%d, want exactly 1 each", cr.callCount, cr.resultCount)
	}
	if !strings.Contains(joined, "body:final output") || strings.Contains(joined, "partial 2") {
		t.Fatalf("rendered box did not reflect latest state: %q", joined)
	}

	// Echo and live strip read box fields after Render without rebuilding.
	echo := tc.CompletionEcho()
	live := tc.LiveStatusLine()
	if cr.callCount != 1 || cr.resultCount != 1 {
		t.Fatalf("CompletionEcho/LiveStatusLine rebuilt clean box: calls=%d results=%d", cr.callCount, cr.resultCount)
	}
	if !strings.Contains(echo, "call-header") || !strings.Contains(echo, "summary:final output") {
		t.Fatalf("unexpected CompletionEcho: %q", echo)
	}
	if !strings.Contains(live, "call-header") {
		t.Fatalf("unexpected LiveStatusLine: %q", live)
	}
}

func TestToolWidgetEchoFreshWithoutPriorRender(t *testing.T) {
	tc := NewToolExecution("bash", `{"command":"ls"}`)
	tc.SetStatus(ToolRunning)
	tc.SetOutput("live out")
	tc.SetStatus(ToolSuccess)
	tc.SetOutput("done out")

	// CompletionEcho is called by stats_stream right after OnResult, before Render.
	echo := tc.CompletionEcho()
	if strings.Contains(echo, "●") {
		t.Fatalf("CompletionEcho returned stale running header before Render: %q", echo)
	}
	if !strings.Contains(echo, "✓") {
		t.Fatalf("CompletionEcho missing success icon: %q", echo)
	}
}

func TestToolWidgetNoOpSettersSkipInvalidation(t *testing.T) {
	tc := NewToolExecution("bash", "{}")
	invalidations := 0
	tc.SetOnInvalidate(func() { invalidations++ })

	tc.SetStatus(ToolSuccess)
	tc.SetPartial(false)
	tc.SetDuration("2.5s")
	tc.SetAgentLabel("coder")
	base := invalidations
	if base == 0 {
		t.Fatal("expected initial setters to notify onInvalidate")
	}

	// Identical repeat calls must not invalidate viewport or rebuild body state.
	tc.SetStatus(ToolSuccess)
	tc.SetPartial(false)
	tc.SetDuration("2.5s")
	tc.SetAgentLabel("coder")
	tc.SetOutput(tc.output)
	if invalidations != base {
		t.Fatalf("no-op repeat setters triggered %d extra invalidations, want 0", invalidations-base)
	}

	// Real changes still notify and still clear running counter via onStatusChange.
	statusChanges := 0
	tc.onStatusChange = func(old, new ToolStatus) { statusChanges++ }
	tc.SetStatus(ToolRunning)
	if invalidations != base+1 || statusChanges != 1 {
		t.Fatalf("real status transition not notified: invalidations=%d statusChanges=%d", invalidations-base, statusChanges)
	}
}
