// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tui"
)

// extractHandoverPathFromRef returns the handover file path carried by an
// offloaded handover reference (the line ending in .md).
func extractHandoverPathFromRef(t *testing.T, ref string) string {
	t.Helper()
	for _, line := range strings.Split(ref, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, ".md") && filepath.IsAbs(line) {
			return line
		}
	}
	t.Fatalf("handover reference %q does not carry an absolute .md file path on its own line", ref)
	return ""
}

func buildTestTerminalReason(t *testing.T, tailToken string) string {
	t.Helper()
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "line %02d %s\n", i, strings.Repeat(string(rune('a'+i%26)), 255))
	}
	sb.WriteString(tailToken + "\n")
	reason := sb.String()
	if len(reason) <= goal.MaxHandoverLength || len(reason) < 10000 || len(reason) > 12000 {
		t.Fatalf("test fixture reason length = %d, want ~10514 (> %d)", len(reason), goal.MaxHandoverLength)
	}
	return reason
}

func assertPromotedHandover(t *testing.T, g *goal.GoalSnapshot, wantDir, objective, reason string) string {
	t.Helper()
	if g == nil || g.Handoff == nil {
		t.Fatal("promoted goal or its handover missing")
	}
	if g.Objective != objective {
		t.Fatalf("active objective = %q, want %q", g.Objective, objective)
	}
	if n := utf8.RuneCountInString(*g.Handoff); n > goal.ExcerptFieldLen {
		t.Errorf("inline handover reference rune length = %d, want <= %d so reminder never truncates it", n, goal.ExcerptFieldLen)
	}
	path := extractHandoverPathFromRef(t, *g.Handoff)
	if !strings.HasPrefix(path, wantDir+string(os.PathSeparator)) {
		t.Errorf("handover file path = %q, want under %q", path, wantDir)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read handover file from disk: %v", err)
	}
	if string(data) != reason {
		t.Fatalf("handover file content length = %d, want byte-identical predecessor reason length %d", len(data), len(reason))
	}
	return path
}

func assertReadToolAndReminder(t *testing.T, g *goal.GoalSnapshot, path, tailToken string) {
	t.Helper()
	req, _ := json.Marshal(map[string]any{"path": path, "show_numbers": false})
	out, err := (&tools.ReadFileTool{}).Execute(string(req))
	if err != nil {
		t.Fatalf("read tool on handover file failed: %v", err)
	}
	if !strings.Contains(out, "line 00 ") || !strings.Contains(out, tailToken) {
		t.Fatalf("read tool output missing start or tail sentinel of full handover (len %d)", len(out))
	}
	if rem := goal.BuildStaticGoalReminder(*g); !strings.Contains(rem, path) {
		t.Error("static goal reminder must carry the complete handover file path unbroken")
	}
}

// Regression test for the silent queue stall observed in production:
// trim.heron completed with a 10,514-byte TerminalReason; bold.elk had no stored
// handover so promotion inherited the 10,514-byte reason, CreateGoal rejected it
// (>4096 cap), and promoteQueuedGoal silently restored bold.elk to the queue.
// Oversized completion evidence must instead be written to a handover file and
// referenced inline so auto-promotion succeeds and the model can read the file.
func TestHandleGoalUpdate_OversizedTerminalReasonPromotesQueuedGoalAndReadableFile(t *testing.T) {
	projectDir := filepath.Join(t.TempDir(), "proj")
	mgr := core.NewGoalManager(filepath.Join(projectDir, ".goa"))
	const objective = "Perform a complete e2e test (queued successor analog)"
	if _, err := mgr.Queue.AppendGoal(goal.UpcomingGoalInput{Objective: objective}); err != nil {
		t.Fatal(err)
	}

	const tailToken = "SENTINEL-TAIL-9f8e7d6c-EVIDENCE-COMPLETE"
	reason := buildTestTerminalReason(t, tailToken)
	a := &App{subs: &subsystems{chat: tui.NewChatViewport(), goalManager: mgr}}

	snap := &goal.GoalSnapshot{Objective: "completed predecessor", Status: goal.GoalDone, TerminalReason: &reason}
	// Mirror GoalMode.markCompleteLocked: completion update then clear (nil change).
	a.handleGoalUpdate(&event.GoalUpdate{Snapshot: snap, Change: &goal.GoalChange{Kind: goal.GoalChangeCompletion}})
	a.handleGoalUpdate(&event.GoalUpdate{Snapshot: nil})

	if q, err := mgr.Queue.Read(); err != nil || len(q) != 0 {
		t.Fatalf("queue after promotion = %v, %v; want empty (active goal must be promoted, not restored)", q, err)
	}
	wantDir := filepath.Join(projectDir, ".goa", "goals", "handoffs")
	path := assertPromotedHandover(t, mgr.Mode.GetGoal().Goal, wantDir, objective, reason)
	assertReadToolAndReminder(t, mgr.Mode.GetGoal().Goal, path, tailToken)
}

func chatContainsAll(chat *tui.ChatViewport, substrs ...string) bool {
	for _, m := range chat.Snapshot() {
		ok := true
		for _, s := range substrs {
			if !strings.Contains(m.Text, s) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// Even when promotion genuinely fails (e.g. an unoffloadable handover), the
// failure must never be swallowed silently: the item is restored to the queue
// and a chat system message reports the failure and reason.
func TestPromoteQueuedGoal_CreateFailureRestoresQueueAndReports(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	mgr := core.NewGoalManagerWithMode(t.TempDir(), mode)
	mode.SetHandoffStore(nil) // force inline cap rejection to exercise CreateGoal failure path
	queuePath := filepath.Join(t.TempDir(), "upcoming-goals.json")
	mgr.SetQueue(core.NewGoalQueueStore(queuePath))

	bigInline := strings.Repeat("h", goal.MaxHandoverLength+100)
	raw, err := json.Marshal(map[string]any{
		"version": 1,
		"goals": []any{map[string]any{
			"id": "qg-test-fail", "name": "bold.elk", "objective": "queued objective", "handover": bigInline,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(queuePath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	chat := tui.NewChatViewport()
	a := &App{subs: &subsystems{chat: chat, goalManager: mgr}}
	a.promoteNextQueuedGoal()

	if mode.GetGoal().Goal != nil {
		t.Fatal("goal unexpectedly active after failed CreateGoal")
	}
	q, err := mgr.Queue.Read()
	if err != nil || len(q) != 1 || q[0].ID != "qg-test-fail" {
		t.Fatalf("failed promotion must restore queued item at front, got %+v err=%v", q, err)
	}
	if !chatContainsAll(chat, "[goal]", "promot", "handover") {
		t.Fatalf("expected chat system message reporting promotion failure + cause, got %+v", chat.Snapshot())
	}
}

func TestPromoteQueuedGoal_CorruptQueueReadReports(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	mgr := core.NewGoalManagerWithMode(t.TempDir(), mode)
	queuePath := filepath.Join(t.TempDir(), "upcoming-goals.json")
	mgr.SetQueue(core.NewGoalQueueStore(queuePath))
	if err := os.WriteFile(queuePath, []byte("{corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}

	chat := tui.NewChatViewport()
	a := &App{subs: &subsystems{chat: chat, goalManager: mgr}}
	a.promoteNextQueuedGoal()

	if !chatContainsAll(chat, "[goal]", "queue") {
		t.Fatalf("expected chat system message reporting queue read failure, got %+v", chat.Snapshot())
	}
}
