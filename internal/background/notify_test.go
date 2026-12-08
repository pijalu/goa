// SPDX-License-Identifier: GPL-3.0-or-later

package background

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// exitRecorder collects OnExit callbacks.
type exitRecorder struct {
	mu    sync.Mutex
	tasks []*Task
	ch    chan *Task
}

func newExitRecorder() *exitRecorder {
	return &exitRecorder{ch: make(chan *Task, 16)}
}

func (r *exitRecorder) onExit(t *Task) {
	r.mu.Lock()
	r.tasks = append(r.tasks, t)
	r.mu.Unlock()
	r.ch <- t
}

func (r *exitRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.tasks)
}

// waitForExit blocks until the recorder saw one callback or the timeout
// elapses, returning the task (nil on timeout).
func (r *exitRecorder) waitForExit(timeout time.Duration) *Task {
	select {
	case t := <-r.ch:
		return t
	case <-time.After(timeout):
		return nil
	}
}

// assertNoExit fails if any callback arrives within the window.
func (r *exitRecorder) assertNoExit(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case got := <-r.ch:
		t.Fatalf("unexpected OnExit callback for %s (status %s)", got.ID, got.Status)
	case <-time.After(d):
	}
}

// A notify request is part of the durable task record.
func TestManager_NotifyFlagPersisted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.json")
	mgr, err := NewManager(path)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	task, err := mgr.StartWithNotify("sleep 30", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify: %v", err)
	}
	if !task.Notify {
		t.Fatalf("returned task Notify = false, want true")
	}
	if got := mgr.Get(task.ID); got == nil || !got.Notify {
		t.Fatalf("Get(%s).Notify = %+v, want Notify=true", task.ID, got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read tasks.json: %v", err)
	}
	var raw map[string]map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("decode tasks.json: %v", err)
	}
	if string(raw[task.ID]["notify"]) != "true" {
		t.Errorf("persisted record lacks notify:true: %s", data)
	}
	mgr.StopAll(100 * time.Millisecond)

	// Without the flag nothing changes for existing callers.
	plain, err := mgr.Start("sleep 30", "", nil)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if plain.Notify {
		t.Errorf("Start set Notify=true; only StartWithNotify may")
	}
	mgr.StopAll(100 * time.Millisecond)
}

// OnExit fires exactly once, after the final status is recorded, for a task
// started with notify that exits on its own.
func TestManager_OnExit_NaturalCompletion(t *testing.T) {
	mgr, _ := NewManager("")
	rec := newExitRecorder()
	mgr.SetOnExit(rec.onExit)

	task, err := mgr.StartWithNotify("exit 0", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify: %v", err)
	}
	got := rec.waitForExit(5 * time.Second)
	if got == nil {
		t.Fatalf("OnExit never fired for %s", task.ID)
	}
	if got.ID != task.ID || got.Status != StatusCompleted || got.ExitCode != 0 || !got.Notify {
		t.Errorf("OnExit task = %+v, want id=%s completed exit=0 notify=true", got, task.ID)
	}
	if got.EndTime == nil {
		t.Errorf("OnExit task has no EndTime; callback must run after the final status is recorded")
	}
	if cur := mgr.Get(task.ID); cur.Status != StatusCompleted {
		t.Errorf("manager status at callback time = %s, want completed (callback must follow the status update)", cur.Status)
	}
	rec.assertNoExit(t, 200*time.Millisecond)
	if n := rec.count(); n != 1 {
		t.Errorf("OnExit fired %d times, want exactly 1", n)
	}
}

// A non-zero exit is still a natural exit: the callback carries StatusError
// and the real exit code.
func TestManager_OnExit_NonZeroExit(t *testing.T) {
	mgr, _ := NewManager("")
	rec := newExitRecorder()
	mgr.SetOnExit(rec.onExit)

	task, err := mgr.StartWithNotify("exit 3", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify: %v", err)
	}
	got := rec.waitForExit(5 * time.Second)
	if got == nil {
		t.Fatalf("OnExit never fired for %s", task.ID)
	}
	if got.Status != StatusError || got.ExitCode != 3 {
		t.Errorf("OnExit task = status %s exit %d, want error exit 3", got.Status, got.ExitCode)
	}
}

// Stopping a task — by id or through StopAll — is not a completion: no
// callback, so a goa shutdown never floods the agent with "finished" notices
// for everything it just killed.
func TestManager_OnExit_NotOnStop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stop  func(m *Manager, id string)
		wants Status
	}{
		{"stop by id", func(m *Manager, id string) { _, _ = m.Stop(id, 100*time.Millisecond) }, StatusKilled},
		{"stop all", func(m *Manager, _ string) { m.StopAll(100 * time.Millisecond) }, StatusKilled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mgr, _ := NewManager("")
			rec := newExitRecorder()
			mgr.SetOnExit(rec.onExit)
			task, err := mgr.StartWithNotify("sleep 30", "", nil, true)
			if err != nil {
				t.Fatalf("StartWithNotify: %v", err)
			}
			tc.stop(mgr, task.ID)
			if cur := mgr.Get(task.ID); cur.Status != tc.wants {
				t.Fatalf("status after stop = %s, want %s", cur.Status, tc.wants)
			}
			rec.assertNoExit(t, 300*time.Millisecond)
		})
	}
}

// Tasks started without notify never call back, even on a natural exit.
func TestManager_OnExit_NotWithoutNotify(t *testing.T) {
	mgr, _ := NewManager("")
	rec := newExitRecorder()
	mgr.SetOnExit(rec.onExit)
	if _, err := mgr.Start("exit 0", "", nil); err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Wait for the exit to be recorded, then make sure no callback follows.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(mgr.List()) == 1 && mgr.List()[0].Status == StatusRunning {
		time.Sleep(5 * time.Millisecond)
	}
	rec.assertNoExit(t, 200*time.Millisecond)
}

// A notify request on a task that outlived the process cannot be honoured:
// after a restart the reattached record carries no notify flag, so no caller
// waits for a completion notice that will never come.
func TestManager_NotifyDroppedOnReattach(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.json")
	seed := map[string]Task{
		"proc-1": {ID: "proc-1", Command: "sleep 30", PID: 999999, Status: StatusRunning, Notify: true, StartTime: time.Now()},
	}
	data, _ := json.Marshal(seed)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("seed tasks.json: %v", err)
	}
	mgr, err := NewManager(path)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	got := mgr.Get("proc-1")
	if got == nil {
		t.Fatalf("task not loaded")
	}
	if got.Notify {
		t.Errorf("reattached task kept Notify=true; the request cannot be honoured after a restart")
	}
	// The dropped flag is persisted too, not just in memory.
	data, _ = os.ReadFile(path)
	var raw map[string]Task
	_ = json.Unmarshal(data, &raw)
	if raw["proc-1"].Notify {
		t.Errorf("persisted record still carries notify:true after reconcile")
	}
}

// The exit callback runs on the task's exit goroutine, where an unrecovered
// panic is fatal for the whole host process. A bg_exec task finishing must never
// take goa down, whatever its completion hook does: the panic is isolated and
// the manager keeps working (the next task notifies normally).
func TestBackgroundPanickingExitCallbackDoesNotKillHost(t *testing.T) {
	mgr, err := NewManager("")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	fired := make(chan struct{})
	var once sync.Once
	mgr.SetOnExit(func(*Task) {
		once.Do(func() { close(fired) })
		panic("completion hook exploded")
	})

	first, err := mgr.StartWithNotify("exit 0", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify: %v", err)
	}
	select {
	case <-fired:
	case <-time.After(5 * time.Second):
		t.Fatal("exit callback never ran")
	}
	if !waitStatus(mgr, first.ID, 5*time.Second) {
		t.Fatalf("task %s never completed", first.ID)
	}
	// The recovered panic must not have left the manager wedged: a second
	// notify task still runs to completion.
	second, err := mgr.StartWithNotify("exit 0", "", nil, true)
	if err != nil {
		t.Fatalf("StartWithNotify after panic: %v", err)
	}
	if !waitStatus(mgr, second.ID, 5*time.Second) {
		t.Fatalf("task %s never completed after a panicking callback", second.ID)
	}
	if task := mgr.Get(second.ID); task.Status != StatusCompleted || task.ExitCode != 0 {
		t.Errorf("second task = %s (exit %d), want completed (0)", task.Status, task.ExitCode)
	}
}
