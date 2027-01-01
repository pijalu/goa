// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

type syncGoalPub struct {
	mu    sync.Mutex
	items []*event.GoalUpdate
}

func (p *syncGoalPub) Publish(snap *goal.GoalSnapshot, change *goal.GoalChange) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.items = append(p.items, &event.GoalUpdate{Snapshot: snap, Change: change})
}

func (p *syncGoalPub) drain() []*event.GoalUpdate {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := p.items
	p.items = nil
	return out
}

type busyNeverRunsRunner struct{}

func (busyNeverRunsRunner) Run(_ context.Context, _ string) error { return core.ErrAgentBusy }

func replayPublishedGoalEvents(a *App, pub *syncGoalPub) {
	// Mirrors runAgentEventReader: each GoalUpdate published to the Agent bus is
	// delivered to handleGoalUpdate via apply (synchronous when loops not running).
	for _, u := range pub.drain() {
		a.handleGoalUpdate(u)
	}
}

// TestGoalReplaceWithNonEmptyQueueDoesNotEmitSpuriousPromotionFailure checks
// that replacing the current goal (goal create replace=true, /goal:replace, and
// goal promote, all of which call Mode.CreateGoal with Replace:true) while the
// queue is non-empty leaves the replacement goal active and the queued goals
// parked in order without touching the queue store or emitting chat messages.
func TestGoalReplaceWithNonEmptyQueueDoesNotEmitSpuriousPromotionFailure(t *testing.T) {
	pub := &syncGoalPub{}
	dir := t.TempDir()
	mgr := core.NewGoalManager(dir, core.GoalDependencies{Publisher: pub})
	mode := mgr.Mode
	driver := &core.GoalDriver{Mode: mode, Agent: busyNeverRunsRunner{}}
	chat := tui.NewChatViewport()
	a := &App{subs: &subsystems{chat: chat, goalManager: mgr, goalDriver: driver}}

	var queueWrites atomic.Int32
	mgr.Queue.SetOnChange(func() {
		queueWrites.Add(1)
		mode.NotifyGoalChanged()
	})

	if _, err := mgr.Queue.AppendGoal(goal.UpcomingGoalInput{Objective: "QUEUED_STAYS_PARKED"}); err != nil {
		t.Fatalf("AppendGoal: %v", err)
	}
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "ORIGINAL_GOAL"}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal original: %v", err)
	}
	replayPublishedGoalEvents(a, pub)
	queueWrites.Store(0)
	chatBefore := len(chat.Snapshot())

	// Replace the active goal via the same Replace:true CreateGoal path used by
	// goal promote, goal create replace=true, and /goal:replace.
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "REPLACEMENT_GOAL", Replace: true}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal replace: %v", err)
	}
	replayPublishedGoalEvents(a, pub)

	assertReplacementLeftQueueParked(t, mode, mgr.Queue, &queueWrites, chat, chatBefore)
}

func assertReplacementLeftQueueParked(t *testing.T, mode *goal.GoalMode, qStore *core.GoalQueueStore, queueWrites *atomic.Int32, chat *tui.ChatViewport, chatBefore int) {
	t.Helper()
	cur := mode.GetGoal().Goal
	if cur == nil || cur.Objective != "REPLACEMENT_GOAL" {
		t.Fatalf("active goal after replace = %+v, want REPLACEMENT_GOAL", cur)
	}
	q, err := qStore.Read()
	if err != nil {
		t.Fatalf("Queue.Read: %v", err)
	}
	if len(q) != 1 || q[0].Objective != "QUEUED_STAYS_PARKED" {
		t.Fatalf("queued goals after replace = %+v, want exactly [QUEUED_STAYS_PARKED]", q)
	}
	if n := queueWrites.Load(); n != 0 {
		t.Fatalf("queue store mutated %d times during goal replace, want 0", n)
	}
	snap := chat.Snapshot()
	for _, m := range snap[min(chatBefore, len(snap)):] {
		if strings.Contains(m.Text, "promotion of queued goal") || strings.Contains(m.Text, "auto-promoted queued goal") {
			t.Fatalf("unexpected spurious promotion chat message after goal replace: %q (all=%+v)", m.Text, snap)
		}
	}
}

// TestGoalCompleteAutoPromotesQueuedGoalThroughModeEvents is the positive
// control: real GoalMode.MarkComplete emits completion + clear events that, once
// delivered through handleGoalUpdate, still auto-promote the queued successor.
func TestGoalCompleteAutoPromotesQueuedGoalThroughModeEvents(t *testing.T) {
	pub := &syncGoalPub{}
	dir := t.TempDir()
	mgr := core.NewGoalManager(dir, core.GoalDependencies{Publisher: pub})
	mode := mgr.Mode

	gate := make(chan struct{})
	runner := &promoteRecordingRunner{mode: mode, hold: gate}
	driver := &core.GoalDriver{Mode: mode, Agent: runner}
	// Deferred in this order so close(gate) unblocks the promoted goal's turn
	// first and Wait joins the drive loop before TempDir cleanup removes the
	// goals dir the turn still writes to (MarkComplete appends goal events).
	defer driver.Wait()
	defer close(gate)
	chat := tui.NewChatViewport()
	a := &App{subs: &subsystems{chat: chat, goalManager: mgr, goalDriver: driver}}

	if _, err := mgr.Queue.AppendGoal(goal.UpcomingGoalInput{Objective: "NEXT_AFTER_COMPLETE"}); err != nil {
		t.Fatalf("AppendGoal: %v", err)
	}
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "TO_COMPLETE"}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	replayPublishedGoalEvents(a, pub)

	if _, err := mode.MarkComplete(goal.GoalReasonInput{}, goal.GoalActorModel); err != nil {
		t.Fatalf("MarkComplete: %v", err)
	}
	replayPublishedGoalEvents(a, pub)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := mode.GetGoal().Goal
		if cur != nil && cur.Objective == "NEXT_AFTER_COMPLETE" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("queued goal was not auto-promoted after real MarkComplete events; current=%+v", mode.GetGoal().Goal)
}
