// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package team

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// WorkflowRunInfo describes the currently tracked team workflow run
// (surfaced by /team:status and concurrency-refusal messages).
type WorkflowRunInfo struct {
	TeamName  string
	StartedAt time.Time
}

// workflowRunState holds one in-flight workflow's cancellation handle and
// completion channel. done is closed once by FinishWorkflowRun.
type workflowRunState struct {
	info   WorkflowRunInfo
	cancel context.CancelFunc
	done   chan struct{}
}

// workflowRunTracker tracks at most one team workflow run per TeamManager so
// concurrent /team:run invocations cannot overlap and Esc/session stop can
// cancel the pipeline. It owns its own mutex and never acquires Manager.mu
// (and Manager never calls tracker methods while holding Manager.mu), so
// lock ordering cannot cycle.
type workflowRunTracker struct {
	mu       sync.Mutex
	current  *workflowRunState
	onFinish func(teamName string, err error)
}

// closedDone is a shared pre-closed channel returned by WorkflowRunDone when
// no workflow is running (receivers proceed immediately without blocking).
var closedDone = func() <-chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

// StartWorkflowRun registers a new workflow run for teamName and returns a
// child context derived from parent plus its cancel func. Refuses when a run
// is already active with an error naming the running team and Esc hint.
func (m *Manager) StartWorkflowRun(teamName string, parent context.Context) (context.Context, context.CancelFunc, error) {
	return m.runs.start(teamName, parent)
}

// FinishWorkflowRun clears the active run for teamName, closes its done
// channel exactly once, and fires the finish callback (panic-safe) outside
// the tracker lock. Stale/duplicate finishes are safe no-ops.
func (m *Manager) FinishWorkflowRun(teamName string, err error) {
	m.runs.finish(teamName, err)
}

// ActiveWorkflowRun returns the currently running workflow info and true, or
// zero value and false when idle.
func (m *Manager) ActiveWorkflowRun() (WorkflowRunInfo, bool) {
	return m.runs.active()
}

// CancelWorkflowRun requests cancellation of the running workflow (non-blocking).
// Returns true if a run was active (or already cancelling but not finished),
// false when idle. The run clears itself via FinishWorkflowRun when its
// goroutine exits, so status never shows stale "running" after completion.
func (m *Manager) CancelWorkflowRun() bool {
	return m.runs.cancelRun()
}

// WorkflowRunDone returns the current run's completion channel (closed on
// FinishWorkflowRun) or a pre-closed channel when no run is active.
func (m *Manager) WorkflowRunDone() <-chan struct{} {
	return m.runs.doneChan()
}

// SetWorkflowRunFinishedCallback installs a hook invoked after each workflow
// run finishes (MG5 run_complete review trigger uses this seam). Pass nil to
// clear. Replaces any previous hook.
func (m *Manager) SetWorkflowRunFinishedCallback(fn func(teamName string, err error)) {
	m.runs.mu.Lock()
	m.runs.onFinish = fn
	m.runs.mu.Unlock()
}

func (t *workflowRunTracker) start(teamName string, parent context.Context) (context.Context, context.CancelFunc, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current != nil {
		return nil, nil, fmt.Errorf("workflow for team %s is already running (Esc to stop)", t.current.info.TeamName)
	}
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	t.current = &workflowRunState{
		info:   WorkflowRunInfo{TeamName: teamName, StartedAt: time.Now()},
		cancel: cancel,
		done:   make(chan struct{}),
	}
	return ctx, cancel, nil
}

func (t *workflowRunTracker) finish(teamName string, err error) {
	t.mu.Lock()
	cur := t.current
	if cur == nil || cur.info.TeamName != teamName {
		t.mu.Unlock()
		return
	}
	t.current = nil
	cb := t.onFinish
	close(cur.done)
	t.mu.Unlock()

	if cb != nil {
		func() {
			defer func() { _ = recover() }()
			cb(teamName, err)
		}()
	}
}

func (t *workflowRunTracker) active() (WorkflowRunInfo, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == nil {
		return WorkflowRunInfo{}, false
	}
	return t.current.info, true
}

func (t *workflowRunTracker) cancelRun() bool {
	t.mu.Lock()
	cur := t.current
	t.mu.Unlock()
	if cur == nil {
		return false
	}
	cur.cancel()
	return true
}

func (t *workflowRunTracker) doneChan() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == nil {
		return closedDone
	}
	return t.current.done
}
