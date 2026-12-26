// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package sessiontree

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestSnapshotNodesAndRootID(t *testing.T) {
	m := NewManager(nil)
	if m.RootID() != "node-1" {
		t.Fatalf("RootID = %q, want node-1", m.RootID())
	}
	rootNodes := m.SnapshotNodes()
	if len(rootNodes) != 1 || rootNodes[0].ID != m.RootID() {
		t.Fatalf("initial SnapshotNodes = %+v", rootNodes)
	}

	c1, err := m.Fork(m.RootID(), "msg1", "child1")
	if err != nil {
		t.Fatal(err)
	}
	c2, err := m.Fork(m.RootID(), "msg2", "child2")
	if err != nil {
		t.Fatal(err)
	}
	c3, err := m.Fork(c1.ID, "msg3", "child3")
	if err != nil {
		t.Fatal(err)
	}

	// Pin deterministic CreatedAt times including an exact tie on c2/c3 to test ID tie-break.
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rootID := m.RootID()
	m.mu.Lock()
	m.tree.nodes[rootID].CreatedAt = t0
	m.tree.nodes[c3.ID].CreatedAt = t0.Add(time.Hour) // later than root, ties with c2
	m.tree.nodes[c2.ID].CreatedAt = t0.Add(time.Hour)
	m.tree.nodes[c1.ID].CreatedAt = t0.Add(2 * time.Hour)
	m.mu.Unlock()

	snap := m.SnapshotNodes()
	if len(snap) != 4 {
		t.Fatalf("len = %d, want 4", len(snap))
	}
	// Ties at t0+1h: c2.ID ("node-3") vs c3.ID ("node-4") -> node-3 before node-4.
	// Verify expected tie order by string ID comparison (robust regardless of nextID values).
	wantIDs := []string{rootID, c2.ID, c3.ID, c1.ID}
	if c2.ID > c3.ID {
		wantIDs = []string{rootID, c3.ID, c2.ID, c1.ID}
	}
	for i, want := range wantIDs {
		if snap[i].ID != want {
			t.Fatalf("sorted order[%d] = %q, want %q (full: %+v)", i, snap[i].ID, want, snap)
		}
	}

	// Value copies: mutating returned struct fields must not affect manager state.
	snap[0].Summary = "MUTATED"
	snap[0].Message = "MUTATED"
	again := m.SnapshotNodes()
	if again[0].Summary == "MUTATED" || again[0].Message == "MUTATED" {
		t.Fatal("SnapshotNodes returned values aliasing tree nodes")
	}
	if m.RootID() != "node-1" {
		t.Fatalf("RootID changed after mutation attempt: %q", m.RootID())
	}
}

func TestSnapshotNodesNilAndConcurrency(t *testing.T) {
	var nilM *Manager
	if got := nilM.RootID(); got != "" {
		t.Fatalf("nil manager RootID = %q, want empty", got)
	}
	if got := nilM.SnapshotNodes(); got == nil || len(got) != 0 {
		t.Fatalf("nil manager SnapshotNodes = %#v, want non-nil empty", got)
	}

	m := &Manager{}
	if got := m.RootID(); got != "" {
		t.Fatalf("empty manager RootID = %q, want empty", got)
	}
	if got := m.SnapshotNodes(); got == nil || len(got) != 0 {
		t.Fatalf("empty tree SnapshotNodes = %#v, want non-nil empty", got)
	}

	m = NewManager(nil)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				_, _ = m.Fork(m.RootID(), fmt.Sprintf("m-%d-%d", id, i), "s")
			}
		}(g)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				nodes := m.SnapshotNodes()
				if len(nodes) < 1 {
					t.Errorf("SnapshotNodes shrank below root count: %d", len(nodes))
					return
				}
				if m.RootID() == "" {
					t.Error("RootID empty during concurrent Fork")
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := len(m.SnapshotNodes()); got != 1+4*50 {
		t.Fatalf("final node count = %d, want %d", got, 1+4*50)
	}
}
