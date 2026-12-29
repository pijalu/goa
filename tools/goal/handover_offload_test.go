// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pijalu/goa/core"
	coregoal "github.com/pijalu/goa/core/goal"
	goaltools "github.com/pijalu/goa/tools/goal"
)

func extractOffloadPath(t *testing.T, ref string) string {
	t.Helper()
	for _, line := range strings.Split(ref, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, ".md") && filepath.IsAbs(line) {
			return line
		}
	}
	t.Fatalf("reference %q lacks an absolute .md path line", ref)
	return ""
}

func mustOffloadFileContent(t *testing.T, ref string) string {
	t.Helper()
	data, err := os.ReadFile(extractOffloadPath(t, ref))
	if err != nil {
		t.Fatalf("read offloaded handover file: %v", err)
	}
	return string(data)
}

func runGoalTool(t *testing.T, tool *goaltools.GoalTool, payload map[string]any) {
	t.Helper()
	in, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tool.Execute(string(in)); err != nil {
		t.Fatalf("goal tool %v failed: %v", payload["action"], err)
	}
}

func assertHandoverReads(t *testing.T, h *string, wantContent string) string {
	t.Helper()
	if h == nil {
		t.Fatal("handover is nil")
	}
	if n := utf8.RuneCountInString(*h); n > coregoal.ExcerptFieldLen {
		t.Errorf("handover ref = %d runes, want <= %d", n, coregoal.ExcerptFieldLen)
	}
	if got := mustOffloadFileContent(t, *h); got != wantContent {
		t.Fatalf("handover file content mismatch: len=%d want=%d", len(got), len(wantContent))
	}
	return *h
}

func findQueuedHandover(items []coregoal.UpcomingGoal, objective string) *string {
	for i := range items {
		if items[i].Objective == objective {
			return items[i].Handoff
		}
	}
	return nil
}

func TestGoalTool_OversizedHandoversOffloadedAcrossLifecycle(t *testing.T) {
	mgr := core.NewGoalManager(filepath.Join(t.TempDir(), ".goa"))
	tool := &goaltools.GoalTool{
		Mode:          mgr.Mode,
		Queue:         mgr.Queue,
		CreateAllowed: func() bool { return true },
	}

	big1 := "HANDOFF-ONE-START\n" + strings.Repeat("preuves de session une — étape ✓\n", 220) + "HANDOFF-ONE-END"
	big2 := "HANDOFF-TWO-START\n" + strings.Repeat("second handover payload bytes 🦆\n", 260) + "HANDOFF-TWO-END"

	// 1. Active create with oversized handover.
	runGoalTool(t, tool, map[string]any{
		"action": "create", "objective": "first goal", "handover": big1, "freshContext": false,
	})
	g1 := mgr.Mode.GetGoal().Goal
	if g1 == nil {
		t.Fatal("goal 1 not active")
	}
	g1Ref := assertHandoverReads(t, g1.Handoff, big1)

	// 2. Queue a successor at front with its own oversized handover.
	runGoalTool(t, tool, map[string]any{
		"action": "create", "objective": "second goal", "handover": big2, "priority": "front",
	})
	q, err := mgr.Queue.Read()
	if err != nil || len(q) != 1 {
		t.Fatalf("queue after second create = %d items, err=%v (want 1)", len(q), err)
	}
	q2 := q[0]
	assertHandoverReads(t, q2.Handoff, big2)

	// 3. Postpone goal 1: reference must carry inline without being re-offloaded.
	runGoalTool(t, tool, map[string]any{"action": "postpone"})
	q, err = mgr.Queue.Read()
	if err != nil || len(q) != 2 {
		t.Fatalf("queue after postpone = %d items, err=%v (want 2)", len(q), err)
	}
	if demotedRef := findQueuedHandover(q, "first goal"); demotedRef == nil || *demotedRef != g1Ref {
		t.Errorf("postponed goal 1 must keep identical handover reference (no re-offload), got %v", demotedRef)
	}

	// 4. Promote goal 2 from queue: stored reference rides into active snapshot.
	runGoalTool(t, tool, map[string]any{"action": "promote", "goalId": q2.ID})
	gp := mgr.Mode.GetGoal().Goal
	if gp == nil {
		t.Fatal("promoted goal 2 not active")
	}
	assertHandoverReads(t, gp.Handoff, big2)
}
