// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/goal"
	goaltools "github.com/pijalu/goa/tools/goal"
	"github.com/pijalu/goa/tui"
)

type postponeTestEnv struct {
	mode   *goal.GoalMode
	mgr    *core.GoalManager
	tool   *goaltools.GoalTool
	pub    *syncGoalPub
	runner *promoteRecordingRunner
	app    *App
}

func newPostponeTestEnv(t *testing.T) *postponeTestEnv {
	t.Helper()
	pub := &syncGoalPub{}
	mgr := core.NewGoalManager(t.TempDir(), core.GoalDependencies{Publisher: pub})
	mode := mgr.Mode
	hold := make(chan struct{})
	runner := &promoteRecordingRunner{mode: mode, hold: hold}
	driver := &core.GoalDriver{Mode: mode, Agent: runner}
	var once sync.Once
	t.Cleanup(func() {
		once.Do(func() { close(hold) })
		driver.Stop()
		// Join the drive loop instead of a sleep guesswork: the turn the loop
		// runs writes goal events into the TempDir, and cleanup must not race
		// those writes.
		driver.Wait()
	})
	app := &App{subs: &subsystems{chat: tui.NewChatViewport(), goalManager: mgr, goalDriver: driver}}
	tool := &goaltools.GoalTool{
		Mode:          mode,
		Queue:         mgr.Queue,
		CreateAllowed: func() bool { return true },
	}
	env := &postponeTestEnv{mode: mode, mgr: mgr, tool: tool, pub: pub, runner: runner, app: app}
	if _, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "PARK_ONLY_POSTPONED_GOAL", FreshContext: false}, goal.GoalActorUser); err != nil {
		t.Fatalf("CreateGoal: %v", err)
	}
	replayPublishedGoalEvents(app, pub)
	env.pub.drain()
	return env
}

func runPostponeTool(t *testing.T, env *postponeTestEnv) string {
	t.Helper()
	res, err := env.tool.ExecuteWithResult(`{"action":"postpone"}`)
	if err != nil {
		t.Fatalf("postpone tool error: %v", err)
	}
	if !res.StopTurn {
		t.Fatalf("postpone must set StopTurn, got false (output=%s)", res.Output)
	}
	replayPublishedGoalEvents(env.app, env.pub)
	return res.Output
}

func TestGoalToolPostponeWithEmptyQueueParksGoalWithoutRestarting(t *testing.T) {
	env := newPostponeTestEnv(t)
	out := runPostponeTool(t, env)
	// Give any mistakenly kicked driver goroutine time to call AgentRunner.Run.
	time.Sleep(150 * time.Millisecond)
	replayPublishedGoalEvents(env.app, env.pub)
	assertPostponeParkedState(t, env, out)
}

func assertPostponeParkedState(t *testing.T, env *postponeTestEnv, out string) {
	t.Helper()
	cur := env.mode.GetGoal().Goal
	q, err := env.mgr.Queue.Read()
	if err != nil {
		t.Fatalf("Queue.Read: %v", err)
	}
	if cur != nil {
		t.Fatalf("postpone with empty queue resurrected active goal %+v; want no active goal", cur)
	}
	if len(q) != 1 || q[0].Objective != "PARK_ONLY_POSTPONED_GOAL" {
		t.Fatalf("queue after empty-queue postpone = %+v, want exactly [PARK_ONLY_POSTPONED_GOAL]", q)
	}
	if runs := env.runner.runs(); len(runs) != 0 {
		t.Fatalf("empty-queue postpone launched %d driver turns (%v), want 0", len(runs), runs)
	}
	if !strings.Contains(strings.ToLower(out), "parked") {
		t.Fatalf("postpone empty-queue tool output must report parked goal, got %q", out)
	}
}

func TestGoalToolPostponeWithNonEmptyQueueStartsNextGoal(t *testing.T) {
	env := newPostponeTestEnv(t)
	if _, err := env.mgr.Queue.AppendGoal(goal.UpcomingGoalInput{Objective: "QUEUED_NEXT_FOR_POSTPONE"}); err != nil {
		t.Fatalf("AppendGoal: %v", err)
	}
	// Drain refresh events from the manual enqueue so assertions replay only
	// events emitted by the postpone transition itself.
	env.pub.drain()

	out := runPostponeTool(t, env)
	deadline := time.Now().Add(2 * time.Second)
	for len(env.runner.runs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	assertPostponeStartedNextState(t, env, out)
}

func assertPostponeStartedNextState(t *testing.T, env *postponeTestEnv, out string) {
	t.Helper()
	runs := env.runner.runs()
	cur := env.mode.GetGoal().Goal
	q, err := env.mgr.Queue.Read()
	if err != nil {
		t.Fatalf("Queue.Read: %v", err)
	}
	if cur == nil || cur.Objective != "QUEUED_NEXT_FOR_POSTPONE" {
		t.Fatalf("active goal after non-empty postpone = %+v, want QUEUED_NEXT_FOR_POSTPONE (runs=%v)", cur, runs)
	}
	if len(q) != 1 || q[0].Objective != "PARK_ONLY_POSTPONED_GOAL" {
		t.Fatalf("queue after non-empty postpone = %+v, want [PARK_ONLY_POSTPONED_GOAL]", q)
	}
	if len(runs) == 0 || runs[0] != "QUEUED_NEXT_FOR_POSTPONE" {
		t.Fatalf("driver turns after non-empty postpone = %v, want first run for QUEUED_NEXT_FOR_POSTPONE", runs)
	}
	if !strings.Contains(strings.ToLower(out), "next queued goal starts now") {
		t.Fatalf("non-empty postpone output must keep start-next message, got %q", out)
	}
}
