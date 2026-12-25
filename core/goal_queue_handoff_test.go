// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/pijalu/goa/core/goal"
)

func queueHandoffRefPath(t *testing.T, ref string) string {
	t.Helper()
	for _, line := range strings.Split(ref, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, ".md") && filepath.IsAbs(line) {
			return line
		}
	}
	t.Fatalf("reference %q has no absolute .md path line", ref)
	return ""
}

func mustQueueRead(t *testing.T, store *GoalQueueStore) []goal.UpcomingGoal {
	t.Helper()
	items, err := store.Read()
	if err != nil {
		t.Fatalf("queue Read: %v", err)
	}
	return items
}

func findQueuedByObjective(items []goal.UpcomingGoal, obj string) *goal.UpcomingGoal {
	for i := range items {
		if items[i].Objective == obj {
			return &items[i]
		}
	}
	return nil
}

func assertQueuedHandoffFile(t *testing.T, item *goal.UpcomingGoal, wantContent, wantDir string) {
	t.Helper()
	if item == nil || item.Handoff == nil {
		t.Fatalf("queued goal missing handover: %+v", item)
		return
	}
	if n := utf8.RuneCountInString(*item.Handoff); n > goal.ExcerptFieldLen {
		t.Errorf("queued handover ref = %d runes, want <= %d", n, goal.ExcerptFieldLen)
	}
	p := queueHandoffRefPath(t, *item.Handoff)
	if !strings.HasPrefix(p, wantDir+string(os.PathSeparator)) {
		t.Errorf("handover file %q not under queue handoffs dir %q", p, wantDir)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read handover file: %v", err)
	}
	if string(data) != wantContent {
		t.Fatalf("handover file content mismatch: len=%d want=%d", len(data), len(wantContent))
	}
}

func TestGoalQueueStore_OffloadsOversizedHandoverEverywhere(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upcoming-goals.json")
	store := NewGoalQueueStore(path)
	handoffsDir := filepath.Join(dir, "handoffs")

	bigA := strings.Repeat("alpha handover content α\n", 300) + "END-A"
	bigB := strings.Repeat("beta handover content β\n", 320) + "END-B"
	bigC := strings.Repeat("investigation findings γ\n", 350) + "END-C"

	if _, err := store.AppendGoal(goal.UpcomingGoalInput{Objective: "A", Handoff: &bigA}); err != nil {
		t.Fatalf("AppendGoal oversized handover rejected: %v", err)
	}
	if _, err := store.PrependGoal(goal.UpcomingGoalInput{Objective: "B", Handoff: &bigB}); err != nil {
		t.Fatalf("PrependGoal oversized handover rejected: %v", err)
	}

	// Re-open from disk (restart durability): refs survive and files hold exact bytes.
	reopened := NewGoalQueueStore(path)
	items := mustQueueRead(t, reopened)
	if len(items) != 2 {
		t.Fatalf("reopened queue has %d items, want 2", len(items))
	}
	assertQueuedHandoffFile(t, findQueuedByObjective(items, "A"), bigA, handoffsDir)
	itemB := findQueuedByObjective(items, "B")
	assertQueuedHandoffFile(t, itemB, bigB, handoffsDir)

	// SetHandover with oversized investigation findings must also offload.
	if _, err := reopened.SetHandover(itemB.ID, &bigC); err != nil {
		t.Fatalf("SetHandover oversized note rejected: %v", err)
	}
	updatedB := findQueuedByObjective(mustQueueRead(t, reopened), "B")
	assertQueuedHandoffFile(t, updatedB, bigC, handoffsDir)

	// Unknown queued goal ID still reports not-found (never silently succeeds).
	if _, err := reopened.SetHandover("missing-id", &bigC); err == nil {
		t.Error("SetHandover on unknown ID must return not-found error")
	}
}

func TestGoalQueueStore_NilHandoffStoreKeepsInlineCap(t *testing.T) {
	store := NewGoalQueueStore(filepath.Join(t.TempDir(), "q.json"))
	store.SetHandoffStore(nil)
	big := strings.Repeat("z", goal.MaxHandoverLength+1)
	if _, err := store.AppendGoal(goal.UpcomingGoalInput{Objective: "too long", Handoff: &big}); err == nil {
		t.Fatal("nil handoff store must preserve legacy inline cap rejection on AppendGoal")
	}
	if _, err := store.PrependGoal(goal.UpcomingGoalInput{Objective: "too long", Handoff: &big}); err == nil {
		t.Fatal("nil handoff store must preserve legacy inline cap rejection on PrependGoal")
	}
	if _, err := store.AppendGoal(goal.UpcomingGoalInput{Objective: "small ok", Handoff: strPtr("ok")}); err != nil {
		t.Fatal(err)
	}
	id := mustQueueRead(t, store)[0].ID
	if _, err := store.SetHandover(id, &big); err == nil {
		t.Fatal("nil handoff store must preserve legacy inline cap rejection on SetHandover")
	}
}
