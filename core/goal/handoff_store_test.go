// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package goal

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func handoffTestRefPath(t *testing.T, ref string) string {
	t.Helper()
	for _, line := range strings.Split(ref, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasSuffix(line, ".md") && filepath.IsAbs(line) {
			return line
		}
	}
	t.Fatalf("reference %q carries no absolute .md path line", ref)
	return ""
}

type failingHandoffStore struct{}

func (failingHandoffStore) SaveHandoff(string) (string, error) {
	return "", errors.New("disk full")
}

func assertOffloadedRef(t *testing.T, ref *string, dir, full string) {
	t.Helper()
	if ref == nil {
		t.Fatal("offloaded handover reference is nil")
		return
	}
	if n := utf8.RuneCountInString(*ref); n > ExcerptFieldLen {
		t.Errorf("reference = %d runes, want <= ExcerptFieldLen (%d)", n, ExcerptFieldLen)
	}
	path := handoffTestRefPath(t, *ref)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(path, absDir+string(os.PathSeparator)) {
		t.Errorf("handover file %q not under store dir %q", path, absDir)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("handover file must exist on disk: %v", err)
	}
	if string(data) != full {
		t.Fatalf("handover file content not byte-identical: got %d bytes, want %d", len(data), len(full))
	}
	if !strings.Contains(strings.ToLower(*ref), "read") {
		t.Errorf("reference must tell the model to read the handover file: %q", *ref)
	}
	rem := BuildStaticGoalReminder(GoalSnapshot{Objective: "next goal", Handoff: ref})
	if !strings.Contains(rem, "\n"+path+"\n") {
		t.Errorf("reminder must include complete unbroken handover path line, got:\n%s", rem)
	}
}

type handoffEdgeCase struct {
	name    string
	input   *string
	wantNil bool
	wantStr string
}

func assertHandoffEdge(t *testing.T, store HandoffStore, tc handoffEdgeCase) {
	t.Helper()
	v, err := NormalizeHandoffWithStore(tc.input, store)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tc.wantNil {
		if v != nil {
			t.Fatalf("expected nil handover, got %q", *v)
		}
		return
	}
	if v == nil || *v != tc.wantStr {
		t.Fatalf("handover = %v, want %q", v, tc.wantStr)
	}
}

func TestNormalizeHandoffWithStore_OffloadsOversizedVerbatim(t *testing.T) {
	dir := t.TempDir()
	store := NewFileHandoffStore(dir)
	full := "Handover <raw> & \"quoted\" 🦆 — début\n" + strings.Repeat("preuve intégrale ligne 🦆 0123456789 abcdefghijklmnopqrstuvwxyz\n", 240) + "\nTAIL-UNIQUE-MARKER-42\n"

	ref, err := NormalizeHandoffWithStore(&full, store)
	if err != nil {
		t.Fatalf("oversized handover must not be rejected: %v", err)
	}
	assertOffloadedRef(t, ref, dir, full)

	// Re-normalizing an already-compact reference must NOT offload it again (demote/promote/postpone).
	ref2, err := NormalizeHandoffWithStore(ref, store)
	if err != nil || ref2 == nil || *ref2 != *ref {
		t.Fatalf("reference must pass through unchanged on re-normalize: ref2=%v err=%v", ref2, err)
	}

	small, blank := "State: done. Next: verify.", "  \n\t "
	cases := []handoffEdgeCase{
		{name: "small inline", input: &small, wantStr: small},
		{name: "blank nil", input: &blank, wantNil: true},
		{name: "nil input", input: nil, wantNil: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { assertHandoffEdge(t, store, tc) })
	}

	// At exact cap stays inline (checked separately: string copy compare).
	atCap := strings.Repeat("a", MaxHandoverLength)
	if v, err := NormalizeHandoffWithStore(&atCap, store); err != nil || v == nil || *v != atCap {
		t.Errorf("handover at exact cap must stay inline: err=%v", err)
	}
	// Nil store falls back to pure legacy inline cap; store write errors propagate (never silent loss).
	if _, err := NormalizeHandoffWithStore(&full, nil); err == nil {
		t.Error("nil store with oversized handover must return legacy inline cap error")
	}
	if _, err := NormalizeHandoffWithStore(&full, failingHandoffStore{}); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("handoff store write error must propagate, got: %v", err)
	}
}

func assertCreatedOffloadRecord(t *testing.T, evStore *memoryEventStore, snap GoalSnapshot, full string) string {
	t.Helper()
	if snap.Handoff == nil || utf8.RuneCountInString(*snap.Handoff) > ExcerptFieldLen {
		t.Fatalf("CreateGoal snapshot handover must be compact reference, got %+v", snap.Handoff)
	}
	path := handoffTestRefPath(t, *snap.Handoff)
	if data, err := os.ReadFile(path); err != nil || string(data) != full {
		t.Fatalf("CreateGoal handover file mismatch (len=%d err=%v want=%d)", len(data), err, len(full))
	}
	if len(evStore.records) == 0 || evStore.records[0].Handoff == nil || *evStore.records[0].Handoff != *snap.Handoff {
		t.Fatal("goal.create event record must persist compact handover reference")
	}
	return *snap.Handoff
}

func TestGoalModeCreateGoalWiredHandoffStoreOffloadsAndReplays(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "handoffs")
	evStore := &memoryEventStore{}
	mode := NewGoalMode(evStore, nil, nil, nil)
	mode.SetHandoffStore(NewFileHandoffStore(dir))

	full := strings.Repeat("évidence de complétion 🦆 ligne complète\n", 260) + "FIN"
	snap, err := mode.CreateGoal(CreateGoalInput{Objective: "follow up", Handoff: &full}, GoalActorModel)
	if err != nil {
		t.Fatalf("CreateGoal with oversized handover failed: %v", err)
	}
	wantRef := assertCreatedOffloadRecord(t, evStore, snap, full)

	replayed := NewGoalMode(evStore, nil, nil, nil)
	if err := replayed.Replay(); err != nil {
		t.Fatal(err)
	}
	got := replayed.GetGoal().Goal
	if got == nil || got.Handoff == nil || *got.Handoff != wantRef {
		t.Fatal("replay must restore offloaded handover reference")
	}

	bare := NewGoalMode(nil, nil, nil, nil)
	if _, err := bare.CreateGoal(CreateGoalInput{Objective: "bare", Handoff: &full}, GoalActorModel); err == nil {
		t.Fatal("unwired GoalMode must keep legacy inline cap behavior")
	}
}

func TestBuildStaticGoalReminderGuidesReadingHandoverFile(t *testing.T) {
	h := "short note"
	rem := BuildStaticGoalReminder(GoalSnapshot{Objective: "obj", Handoff: &h})
	if !strings.Contains(rem, "handover file") || !strings.Contains(rem, "read tool") {
		t.Errorf("reminder with handover must explain how to read a referenced handover file with the read tool, got:\n%s", rem)
	}
}
