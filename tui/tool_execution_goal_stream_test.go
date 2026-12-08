// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// TestToolExecution_GoalStreaming_BodyShowsPartialObjectives verifies that the
// goal tool, like other streaming tools, shows progress while its arguments
// are still streaming: the body previews the objective(s) received so far.
func TestToolExecution_GoalStreaming_BodyShowsPartialObjectives(t *testing.T) {
	tc := NewToolExecution("goal", "")
	tc.SetArgsPartial(`{"action":"create","objective":"Fix the flaky tests`)

	stripped := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(stripped, "Fix the flaky tests") {
		t.Errorf("expected streamed objective in goal body, got:\n%s", stripped)
	}
}

// TestToolExecution_GoalStreaming_BatchObjectivesStream verifies a batch
// create (objectives array) shows progress mid-stream: the still-open array
// surfaces as a numbered first item via the partial-args scanner.
func TestToolExecution_GoalStreaming_BatchObjectivesStream(t *testing.T) {
	tc := NewToolExecution("goal", "")
	tc.SetArgsPartial(`{"action":"create","objectives":["Fix tests","Run sui`)

	stripped := ansi.Strip(strings.Join(tc.Render(80), "\n"))
	if !strings.Contains(stripped, "1. Fix tests") {
		t.Errorf("expected numbered first objective while streaming, got:\n%s", stripped)
	}
}
