// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/background"
	bgpanel "github.com/pijalu/goa/tui/background"
)

func TestTaskSnapshotsFromManager(t *testing.T) {
	mgr, err := background.NewManager("")
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	task, err := mgr.Start("true", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitForTaskExit(t, mgr, task.ID, 2*time.Second)

	snapshots := taskSnapshotsFromManager(mgr)
	if len(snapshots) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snapshots))
	}
	if snapshots[0].ID != task.ID {
		t.Errorf("ID mismatch: got %q, want %q", snapshots[0].ID, task.ID)
	}
	if snapshots[0].Command != "true" {
		t.Errorf("Command mismatch: got %q, want %q", snapshots[0].Command, "true")
	}
}

func TestBackgroundPanel_SnapshotFromManager(t *testing.T) {
	mgr, err := background.NewManager("")
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	task, err := mgr.Start("true", "", nil)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	waitForTaskExit(t, mgr, task.ID, 2*time.Second)

	panel := bgpanel.NewPanel(func() []bgpanel.Task {
		return taskSnapshotsFromManager(mgr)
	})
	if lines := panel.Render(80); lines != nil {
		t.Fatalf("completed task should not render in panel: %q", ansi.Strip(strings.Join(lines, "\n")))
	}
}

func waitForTaskExit(t *testing.T, mgr *background.Manager, id string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		task := mgr.Get(id)
		if task != nil && task.Status != background.StatusRunning {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %q did not exit within %v", id, timeout)
}

// TestBackgroundPanel_RowsFollowStartOrder is the end-to-end stability check:
// the Manager lists from a map, so the panel would reshuffle every frame unless
// both the manager's order and the panel's own sort agree. Live `sleep` tasks
// keep the rows on screen for the duration of the assertions.
func TestBackgroundPanel_RowsFollowStartOrder(t *testing.T) {
	mgr, err := background.NewManager("")
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	defer mgr.StopAll(time.Second)

	var started []string
	for _, cmd := range []string{"sleep 30", "sleep 31", "sleep 32"} {
		task, err := mgr.Start(cmd, "", nil)
		if err != nil {
			t.Fatalf("start %q: %v", cmd, err)
		}
		started = append(started, task.ID)
		time.Sleep(5 * time.Millisecond) // distinct StartTime per task
	}

	panel := bgpanel.NewPanel(func() []bgpanel.Task {
		return taskSnapshotsFromManager(mgr)
	})
	first := ansi.Strip(strings.Join(panel.Render(100), "\n"))
	positions := make([]int, len(started))
	for i, id := range started {
		positions[i] = strings.Index(first, id)
		if positions[i] < 0 {
			t.Fatalf("task %q missing from panel:\n%s", id, first)
		}
		if i > 0 && positions[i] < positions[i-1] {
			t.Fatalf("rows out of start order (want %v):\n%s", started, first)
		}
	}
	for i := 0; i < 5; i++ {
		if got := ansi.Strip(strings.Join(panel.Render(100), "\n")); got != first {
			t.Fatalf("frame %d differs from the first frame:\n%s\n---\n%s", i, first, got)
		}
	}
}
