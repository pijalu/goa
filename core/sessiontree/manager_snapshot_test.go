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
	assertInitialSnapshot(t, m)
	c1 := mustFork(t, m, m.RootID(), "msg1", "child1")
	c2 := mustFork(t, m, m.RootID(), "msg2", "child2")
	c3 := mustFork(t, m, c1.ID, "msg3", "child3")
	pinSnapshotTimes(t, m, c1, c2, c3)
	snap := requireSnapshotOrder(t, m, c1, c2, c3)
	assertSnapshotValueCopies(t, m, snap)
}

func assertInitialSnapshot(t *testing.T, m *Manager) {
	t.Helper()
	if m.RootID() != "node-1" {
		t.Fatalf("RootID = %q, want node-1", m.RootID())
	}
	rootNodes := m.SnapshotNodes()
	if len(rootNodes) != 1 || rootNodes[0].ID != m.RootID() {
		t.Fatalf("initial SnapshotNodes = %+v", rootNodes)
	}
}

func mustFork(t *testing.T, m *Manager, parent, msg, summary string) *Node {
	t.Helper()
	n, err := m.Fork(parent, msg, summary)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// pinSnapshotTimes pins deterministic CreatedAt times including an exact tie on
// c2/c3 to test the ID tie-break.
func pinSnapshotTimes(t *testing.T, m *Manager, c1, c2, c3 *Node) {
	t.Helper()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	rootID := m.RootID()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tree.nodes[rootID].CreatedAt = t0
	m.tree.nodes[c3.ID].CreatedAt = t0.Add(time.Hour) // later than root, ties with c2
	m.tree.nodes[c2.ID].CreatedAt = t0.Add(time.Hour)
	m.tree.nodes[c1.ID].CreatedAt = t0.Add(2 * time.Hour)
}

func requireSnapshotOrder(t *testing.T, m *Manager, c1, c2, c3 *Node) []Node {
	t.Helper()
	snap := m.SnapshotNodes()
	if len(snap) != 4 {
		t.Fatalf("len = %d, want 4", len(snap))
	}
	// Ties at t0+1h: c2.ID ("node-3") vs c3.ID ("node-4") -> node-3 before node-4.
	// Verify expected tie order by string ID comparison (robust regardless of nextID values).
	rootID := m.RootID()
	wantIDs := []string{rootID, c2.ID, c3.ID, c1.ID}
	if c2.ID > c3.ID {
		wantIDs = []string{rootID, c3.ID, c2.ID, c1.ID}
	}
	for i, want := range wantIDs {
		if snap[i].ID != want {
			t.Fatalf("sorted order[%d] = %q, want %q (full: %+v)", i, snap[i].ID, want, snap)
		}
	}
	return snap
}

func assertSnapshotValueCopies(t *testing.T, m *Manager, snap []Node) {
	t.Helper()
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
	assertNilManagerSnapshot(t)
	assertEmptyManagerSnapshot(t)
	assertConcurrentSnapshotGrowth(t, NewManager(nil))
}

func assertNilManagerSnapshot(t *testing.T) {
	t.Helper()
	var nilM *Manager
	if got := nilM.RootID(); got != "" {
		t.Fatalf("nil manager RootID = %q, want empty", got)
	}
	if got := nilM.SnapshotNodes(); got == nil || len(got) != 0 {
		t.Fatalf("nil manager SnapshotNodes = %#v, want non-nil empty", got)
	}
}

func assertEmptyManagerSnapshot(t *testing.T) {
	t.Helper()
	m := &Manager{}
	if got := m.RootID(); got != "" {
		t.Fatalf("empty manager RootID = %q, want empty", got)
	}
	if got := m.SnapshotNodes(); got == nil || len(got) != 0 {
		t.Fatalf("empty tree SnapshotNodes = %#v, want non-nil empty", got)
	}
}

// runForkWorker appends 50 forks from one goroutine.
func runForkWorker(wg *sync.WaitGroup, m *Manager, id int) {
	defer wg.Done()
	for i := 0; i < 50; i++ {
		_, _ = m.Fork(m.RootID(), fmt.Sprintf("m-%d-%d", id, i), "s")
	}
}

// runSnapshotReader asserts the snapshot never shrinks below the root.
func runSnapshotReader(wg *sync.WaitGroup, m *Manager, t *testing.T) {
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
}

func assertConcurrentSnapshotGrowth(t *testing.T, m *Manager) {
	t.Helper()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go runForkWorker(&wg, m, g)
	}
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go runSnapshotReader(&wg, m, t)
	}
	wg.Wait()
	if got := len(m.SnapshotNodes()); got != 1+4*50 {
		t.Fatalf("final node count = %d, want %d", got, 1+4*50)
	}
}
