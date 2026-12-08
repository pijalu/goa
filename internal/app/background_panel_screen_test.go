// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/background"
	bgpanel "github.com/pijalu/goa/tui/background"
)

// Screen validation for the background panel (bugs.md "Background task panel:
// no navigation, no collapse…"). The panel under test is the production one,
// wired to a REAL background manager through the same snapshot function
// finalizeTUI uses, and every assertion reads the ANSI-free visible frame — the
// escape-sequence-free screen a user actually sees (tui-test skill rule).

// newBackgroundScreenScenario builds the production component tree plus the live
// background panel fed by mgr.
func newBackgroundScreenScenario(t *testing.T, mgr *background.Manager) (*uiScenario, *bgpanel.Panel) {
	t.Helper()
	sc := newUIScenario(t, 100, 24)
	panel := bgpanel.NewPanel(func() []bgpanel.Task {
		return taskSnapshotsFromManager(mgr)
	})
	sc.engine.ApplySync(func() { sc.engine.AddChild(panel) })
	return sc, panel
}

// screenText returns the visible screen as plain text, top to bottom.
func screenText(sc *uiScenario) string {
	return strings.Join(sc.engine.AgentFrame().Visible, "\n")
}

// startSleepTasks launches n long-running processes and waits until the manager
// reports all of them, so the panel has a stable list to render.
func startSleepTasks(t *testing.T, mgr *background.Manager, n int) []string {
	t.Helper()
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		task, err := mgr.Start("sleep 30", "", nil)
		if err != nil {
			t.Fatalf("start task %d: %v", i, err)
		}
		ids = append(ids, task.ID)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		running := 0
		for _, task := range mgr.List() {
			if task.Status == "running" {
				running++
			}
		}
		if running == n {
			return ids
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tasks did not reach running state: %+v", mgr.List())
	return nil
}

// TestBackgroundPanelScreen_NavigateCollapseAndVanish is the end-to-end screen
// proof, split into the phases a user sees: the box with its count and rows, the
// window following the selection, the count-only collapse, and the box leaving
// the screen once nothing runs.
func TestBackgroundPanelScreen_NavigateCollapseAndVanish(t *testing.T) {
	sc, panel, mgr := backgroundScreenScenario(t, 4)
	defer mgr.StopAll(2 * time.Second)

	screenHasCountAndFirstRows(t, screenText(sc))

	sc.engine.SendKey("shift+down")
	sc.engine.SendKey("shift+down")
	sc.engine.SendKey("shift+down")
	screenFollowsSelectionToLastTask(t, screenText(sc))

	sc.engine.SendKey("shift+left")
	if !panel.Collapsed() {
		t.Fatal("Shift+Left did not collapse the panel")
	}
	screenShowsCountOnly(t, screenText(sc))

	sc.engine.SendKey("shift+left")
	if panel.Collapsed() {
		t.Fatal("Shift+Left did not expand the panel again")
	}
	screenFollowsSelectionToLastTask(t, screenText(sc))

	screenVanishesWhenIdle(t, sc, panel, mgr)
}

// backgroundScreenScenario wires the production tree to a live manager with n
// running sleep tasks.
func backgroundScreenScenario(t *testing.T, n int) (*uiScenario, *bgpanel.Panel, *background.Manager) {
	t.Helper()
	mgr, err := background.NewManager("")
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	t.Cleanup(func() { mgr.StopAll(2 * time.Second) })
	startSleepTasks(t, mgr, n)
	sc, panel := newBackgroundScreenScenario(t, mgr)
	return sc, panel, mgr
}

// screenHasCountAndFirstRows: the box counts ACTIVE tasks and shows the head of
// the list, reporting the rows it hides.
func screenHasCountAndFirstRows(t *testing.T, text string) {
	t.Helper()
	if !strings.Contains(text, "Background (4)") {
		t.Fatalf("box must count the running tasks:\n%s", text)
	}
	if !strings.Contains(text, "proc-1") {
		t.Fatalf("first row missing:\n%s", text)
	}
	if strings.Contains(text, "proc-4") || !strings.Contains(text, "and 1 more") {
		t.Fatalf("window must hide the fourth task and say so:\n%s", text)
	}
}

// screenFollowsSelectionToLastTask: navigation reaches the row the window hid.
func screenFollowsSelectionToLastTask(t *testing.T, text string) {
	t.Helper()
	if !strings.Contains(text, "proc-4") {
		t.Fatalf("selection did not reach the last task:\n%s", text)
	}
	if strings.Contains(text, "proc-1") || !strings.Contains(text, "and 1 above") {
		t.Fatalf("window did not follow the selection:\n%s", text)
	}
}

// screenShowsCountOnly: collapsing leaves the count without a shortcut hint or
// any task rows.
func screenShowsCountOnly(t *testing.T, text string) {
	t.Helper()
	if !strings.Contains(text, "Background (4)") {
		t.Fatalf("collapsed box must keep its count:\n%s", text)
	}
	if strings.Contains(text, "alt+c") {
		t.Fatalf("collapsed box must not advertise alt+c:\n%s", text)
	}
	if strings.Contains(text, "sleep 30") || strings.Contains(text, "proc-1") {
		t.Fatalf("collapsed box still shows rows:\n%s", text)
	}
}

// screenVanishesWhenIdle: with no active task the box is gone — expanded and
// collapsed — because the counter only ever counts running tasks.
func screenVanishesWhenIdle(t *testing.T, sc *uiScenario, panel *bgpanel.Panel, mgr *background.Manager) {
	t.Helper()
	mgr.StopAll(2 * time.Second)
	waitNoRunning(t, mgr)
	sc.engine.SendKey("shift+down") // renders a frame with no tasks at all
	if text := screenText(sc); strings.Contains(text, "Background") {
		t.Fatalf("box must vanish when the last task exits:\n%s", text)
	}

	startSleepTasks(t, mgr, 1)
	sc.engine.SendKey("shift+left")
	if !panel.Collapsed() {
		t.Fatal("panel should collapse while a task runs")
	}
	mgr.StopAll(2 * time.Second)
	waitNoRunning(t, mgr)
	sc.engine.SendKey("shift+left") // Shared key must not recreate an idle panel.
	if text := screenText(sc); strings.Contains(text, "Background") {
		t.Fatalf("collapsed box must vanish with no active task:\n%s", text)
	}
}

// waitNoRunning blocks until the manager reports no running task.
func waitNoRunning(t *testing.T, mgr *background.Manager) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		running := 0
		for _, task := range mgr.List() {
			if task.Status == "running" {
				running++
			}
		}
		if running == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("tasks still running: %+v", mgr.List())
}
