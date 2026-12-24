// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package team

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func assertChanClosesWithin(t *testing.T, ch <-chan struct{}, timeout time.Duration, failMsg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatal(failMsg)
	}
}

func assertChanOpen(t *testing.T, ch <-chan struct{}, failMsg string) {
	t.Helper()
	select {
	case <-ch:
		t.Fatal(failMsg)
	default:
	}
}

func assertChanReady(t *testing.T, ch <-chan struct{}, failMsg string) {
	t.Helper()
	select {
	case <-ch:
	default:
		t.Fatal(failMsg)
	}
}

func TestWorkflowRunTrackerLifecycleAndCancellation(t *testing.T) {
	m := NewManager(nil, nil, nil, nil, nil, nil)
	if _, ok := m.ActiveWorkflowRun(); ok {
		t.Fatal("new manager reports an active workflow run")
	}
	assertChanReady(t, m.WorkflowRunDone(), "idle WorkflowRunDone channel should be immediately ready")

	ctx, cancel := startAndCancelTrackedRun(t, m)
	finishFirstTrackedRun(t, m, ctx, cancel)
	restartTrackedRunAfterFinish(t, m)
}

func startAndCancelTrackedRun(t *testing.T, m *Manager) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel, err := m.StartWorkflowRun("qa-pair", context.Background())
	if err != nil {
		t.Fatalf("StartWorkflowRun: %v", err)
	}
	if cancel == nil {
		t.Fatal("StartWorkflowRun returned nil cancel func")
	}
	info, ok := m.ActiveWorkflowRun()
	if !ok || info.TeamName != "qa-pair" || info.StartedAt.IsZero() {
		t.Fatalf("ActiveWorkflowRun = %+v, %v", info, ok)
	}

	// Concurrent start refused with exact helpful message naming running team.
	_, _, err2 := m.StartWorkflowRun("other", context.Background())
	if err2 == nil || !strings.Contains(err2.Error(), "workflow for team qa-pair is already running (Esc to stop)") {
		t.Fatalf("concurrent StartWorkflowRun error = %v, want already running qa-pair refusal", err2)
	}

	// CancelWorkflowRun cancels run context without closing done until Finish.
	if !m.CancelWorkflowRun() {
		t.Fatal("CancelWorkflowRun returned false for running workflow")
	}
	assertChanClosesWithin(t, ctx.Done(), 2*time.Second, "run ctx not cancelled after CancelWorkflowRun")
	assertChanOpen(t, m.WorkflowRunDone(), "done closed before FinishWorkflowRun")
	if !m.CancelWorkflowRun() {
		// Still active until Finish — idempotent cancel remains safe/true.
		t.Fatal("CancelWorkflowRun on still-running entry returned false")
	}
	return ctx, cancel
}

func finishFirstTrackedRun(t *testing.T, m *Manager, ctx context.Context, cancel context.CancelFunc) {
	t.Helper()
	done := m.WorkflowRunDone()
	assertChanClosesWithin(t, ctx.Done(), 2*time.Second, "run ctx no longer cancelled")
	var cbTeam string
	var cbErr error
	m.SetWorkflowRunFinishedCallback(func(teamName string, err error) {
		cbTeam, cbErr = teamName, err
	})
	m.FinishWorkflowRun("qa-pair", context.Canceled)
	assertChanClosesWithin(t, done, 2*time.Second, "FinishWorkflowRun did not close done")
	if _, ok := m.ActiveWorkflowRun(); ok {
		t.Fatal("ActiveWorkflowRun still true after Finish")
	}
	if cbTeam != "qa-pair" || !errors.Is(cbErr, context.Canceled) {
		t.Fatalf("finish callback = (%q, %v), want (qa-pair, context.Canceled)", cbTeam, cbErr)
	}
	// Second finish for same/stale team is a safe no-op.
	m.FinishWorkflowRun("qa-pair", nil)
	cancel()
}

func restartTrackedRunAfterFinish(t *testing.T, m *Manager) {
	t.Helper()
	// A brand-new run gets a fresh, open done channel and can run to completion.
	_, _, err := m.StartWorkflowRun("qa-pair", nil)
	if err != nil {
		t.Fatalf("restart after finish: %v", err)
	}
	done2 := m.WorkflowRunDone()
	assertChanOpen(t, done2, "new run done channel already closed")
	m.FinishWorkflowRun("qa-pair", nil)
	assertChanClosesWithin(t, done2, 2*time.Second, "second run done not closed")
	if m.CancelWorkflowRun() {
		// Idle CancelWorkflowRun must report false (nothing cancelled).
		t.Fatal("idle CancelWorkflowRun should return false")
	}
}

func TestWorkflowRunCallbackPanicDoesNotBreakTracker(t *testing.T) {
	m := NewManager(nil, nil, nil, nil, nil, nil)
	var calls atomic.Int32
	m.SetWorkflowRunFinishedCallback(func(string, error) {
		calls.Add(1)
		panic("boom")
	})
	_, _, err := m.StartWorkflowRun("t1", context.Background())
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	m.FinishWorkflowRun("t1", nil)
	if calls.Load() != 1 {
		t.Fatalf("callback calls = %d, want 1", calls.Load())
	}
	if _, ok := m.ActiveWorkflowRun(); ok {
		t.Fatal("tracker left running after callback panic")
	}
}
