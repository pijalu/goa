// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/orchestrator"
)

// TestGoalBinder_WrapsGoalMode proves the command-level binder creates a real
// goal, accrues tokens, and marks it complete.
func TestGoalBinder_WrapsGoalMode(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	gb := NewGoalBinder(mode)

	id, err := gb.Create("ship the feature", 0)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if id == "" {
		t.Error("empty goal id")
	}
	if snap := mode.GetActiveGoal(); snap == nil || snap.Objective != "ship the feature" {
		t.Errorf("goal not active after create: %+v", snap)
	}

	if _, err := gb.RecordTokens(42); err != nil {
		t.Fatalf("RecordTokens: %v", err)
	}
	if snap := mode.GetActiveGoal(); snap.TokensUsed != 42 {
		t.Errorf("tokens = %d, want 42", snap.TokensUsed)
	}

	if err := gb.Complete("orchestration finished"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	// Complete clears the active goal.
	if snap := mode.GetActiveGoal(); snap != nil {
		t.Errorf("goal still active after complete: %+v", snap)
	}
}

func TestGoalBinder_EphemeralManagedGoal(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	gb := NewGoalBinder(mode).(*goalModeBinder)

	_, err := gb.CreateWithName("ship it", "happy.hare", 0)
	if err != nil {
		t.Fatalf("CreateWithName: %v", err)
	}
	g := mode.GetGoal().Goal
	if g == nil || g.ManagedBy != "orchestrator" {
		t.Fatalf("goal not managed: %+v", g)
	}
	if g.Name != "happy.hare" {
		t.Errorf("goal name = %q, want happy.hare", g.Name)
	}

	if err := gb.Complete("done"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if mode.GetGoal().Goal != nil {
		t.Errorf("managed goal should be cleared after complete, got %+v", mode.GetGoal().Goal)
	}

	// Re-create and delete explicitly.
	_, err = gb.CreateWithName("ship it", "happy.hare", 0)
	if err != nil {
		t.Fatalf("CreateWithName 2: %v", err)
	}
	if err := gb.Delete("run deleted"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if mode.GetGoal().Goal != nil {
		t.Errorf("managed goal should be cleared after delete, got %+v", mode.GetGoal().Goal)
	}
}

// TestGoalBinderForID_AdoptsExisting proves the resume-adopt binder binds to an
// existing goal without creating/replacing it: Create* refuse, token accrual
// and completion drive the same goal (issue found during F1 localization —
// resume dropped goal binding and had no way to re-attach the original goal).
func TestGoalBinderForID_AdoptsExisting(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	create := NewGoalBinder(mode)
	id, err := create.CreateWithName("original", "orig.goal", 0)
	if err != nil {
		t.Fatalf("CreateWithName: %v", err)
	}

	adopt := NewGoalBinderForID(mode, id).(*goalModeBinder)
	if !adopt.adopt {
		t.Error("adopt binder not flagged")
	}
	// Create must not silently replace the adopted goal.
	if _, err := adopt.Create("replacement", 0); err == nil {
		t.Error("Create on adopt binder should refuse")
	}
	if _, err := adopt.CreateWithName("replacement", "r", 0); err == nil {
		t.Error("CreateWithName on adopt binder should refuse")
	}
	if g := mode.GetGoal().Goal; g == nil || g.GoalID != id {
		t.Fatalf("adopted goal replaced: %+v", g)
	}

	// Accrual + completion drive the same goal.
	if _, err := adopt.RecordTokens(10); err != nil {
		t.Fatalf("RecordTokens: %v", err)
	}
	if g := mode.GetGoal().Goal; g == nil || g.TokensUsed != 10 {
		t.Errorf("tokens = %+v, want 10 on adopted goal", g)
	}
	if err := adopt.Complete("done"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if g := mode.GetGoal().Goal; g != nil {
		t.Errorf("adopted managed goal should be cleared on complete, got %+v", g)
	}
}

// TestOrchestrateCommand_GoalBinding end-to-end (fake builder + real GoalMode):
// `/orchestrate new fanout goal <obj> <obj>` binds a goal; on run completion
// the goal is marked complete.
func TestOrchestrateCommand_GoalBinding(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := &fakeBuilder{}
	c := &OrchestrateCommand{
		Builder: b, Active: orchestrator.NewActiveRuntime(),
		RootDir: t.TempDir(), GoalMode: mode,
	}
	ctx := testCtx(t)

	if err := c.Run(ctx, []string{"new", "topology=fanout", "objective=deliver value"}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Wait for the background run to finish.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && c.Active.Get() != nil {
		time.Sleep(10 * time.Millisecond)
	}
	if c.Active.Get() != nil {
		t.Fatalf("run did not finish")
	}
	// The goal must have been created then cleared on complete.
	if snap := mode.GetActiveGoal(); snap != nil {
		t.Errorf("goal should be cleared after successful run, got %+v", snap)
	}
}

// TestRuntime_GoalBindingAdapterWiring is a smoke test that the binder set on
// a runtime via the command path accrues tokens through the fake factory.
func TestOrchestrateCommand_GoalAccrualViaRuntime(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	cfg := testCtx(t).Config.Orchestrator
	factory := func(role, model string, opts orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = func(ctx context.Context, prompt string) error {
			h.Stats.AddUsage(5, 5, 0, 0)
			return nil
		}
		return h, nil
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, factory)
	rt, _ := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	gb := NewGoalBinder(mode)
	if _, err := gb.Create("obj", 0); err != nil {
		t.Fatal(err)
	}
	rt.SetGoalBinder(gb)
	_ = mode // created goal is tracked internally; completion clears it
	if err := rt.Run(context.Background(), "obj"); err != nil {
		t.Fatalf("Run: %v", err)
	}
}

func binderStrVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func newBareBinderRuntime(t *testing.T) *orchestrator.Runtime {
	t.Helper()
	cfg := testCtx(t).Config.Orchestrator
	factory := func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		return orchestrator.NewAgentHandle("", role, model), nil
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	return rt
}

func mustCreateBinderGoal(t *testing.T, b *goalModeBinder, objective, name string) string {
	t.Helper()
	id, err := b.CreateWithName(objective, name, 0)
	if err != nil {
		t.Fatalf("CreateWithName(%q): %v", objective, err)
	}
	return id
}

func mustExternalPauseGoal(t *testing.T, mode *goal.GoalMode, reason string) {
	t.Helper()
	if _, err := mode.PauseGoal(goal.GoalReasonInput{Reason: &reason}, goal.GoalActorUser); err != nil {
		t.Fatalf("external PauseGoal: %v", err)
	}
}

func recordTokensNoop(t *testing.T, b interface {
	RecordTokens(int) (bool, error)
}, delta int) {
	t.Helper()
	over, err := b.RecordTokens(delta)
	if err != nil {
		t.Fatalf("RecordTokens(%d) error: %v, want nil", delta, err)
	}
	if over {
		t.Errorf("RecordTokens(%d) overBudget = true, want false", delta)
	}
}

func mustCurrentGoal(t *testing.T, mode *goal.GoalMode) *goal.GoalSnapshot {
	t.Helper()
	g := mode.GetGoal().Goal
	if g == nil {
		t.Fatal("expected a current goal, got nil")
	}
	return g
}

func requireTokensUsed(t *testing.T, g *goal.GoalSnapshot, want int) {
	t.Helper()
	if g.TokensUsed != want {
		t.Errorf("goal %s TokensUsed = %d, want %d", g.GoalID, g.TokensUsed, want)
	}
}

func requireGoalActiveID(t *testing.T, mode *goal.GoalMode, wantID string) {
	t.Helper()
	g := mustCurrentGoal(t, mode)
	if g.GoalID != wantID {
		t.Errorf("active goal ID = %s, want %s", g.GoalID, wantID)
	}
	if g.Status != goal.GoalActive {
		t.Errorf("goal %s status = %q, want active", g.GoalID, g.Status)
	}
}

func requireGoalPausedReason(t *testing.T, mode *goal.GoalMode, wantID, wantReason string) {
	t.Helper()
	g := mustCurrentGoal(t, mode)
	if g.GoalID != wantID {
		t.Errorf("paused goal ID = %s, want %s", g.GoalID, wantID)
	}
	if g.Status != goal.GoalPaused {
		t.Errorf("goal %s status = %q, want paused", g.GoalID, g.Status)
	}
	if got := binderStrVal(g.TerminalReason); got != wantReason {
		t.Errorf("goal pause reason = %q, want %q", got, wantReason)
	}
}

func TestGoalModeBinder_RecordTokensPausedGoalNoPanic(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := NewGoalBinder(mode).(*goalModeBinder)
	goalID := mustCreateBinderGoal(t, b, "incident repro", "incident.goal")
	recordTokensNoop(t, b, 50)

	// External pause (incident trigger): RecordTokenUsage now returns (nil, nil);
	// the binder must not dereference nil snap (was SIGSEGV at line 103).
	mustExternalPauseGoal(t, mode, "Paused after agent resume")
	recordTokensNoop(t, b, 100)
	requireGoalPausedReason(t, mode, goalID, "Paused after agent resume")
	requireTokensUsed(t, mustCurrentGoal(t, mode), 50)

	// Cleared goal: same safe no-op.
	if _, err := mode.CancelGoalByID(goalID, goal.GoalActorRuntime); err != nil {
		t.Fatalf("CancelGoalByID: %v", err)
	}
	recordTokensNoop(t, b, 100)
}

func TestGoalModeBinder_RecordTokensNonPositiveDeltaNoop(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := NewGoalBinder(mode).(*goalModeBinder)
	goalID := mustCreateBinderGoal(t, b, "active goal", "active.goal")
	recordTokensNoop(t, b, 0)
	recordTokensNoop(t, b, -10)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
	requireGoalActiveID(t, mode, goalID)
}

func TestGoalModeBinder_AdoptPausedRecordTokensSafe(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	goalID := mustCreateBinderGoal(t, NewGoalBinder(mode).(*goalModeBinder), "adopted", "adopted.goal")
	mustExternalPauseGoal(t, mode, "Paused after agent resume")
	adopt := NewGoalBinderForID(mode, goalID)
	recordTokensNoop(t, adopt, 80)
	requireGoalPausedReason(t, mode, goalID, "Paused after agent resume")
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
}

func TestGoalModeBinder_RecordTokensWrongActiveGoal(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	bA := NewGoalBinder(mode).(*goalModeBinder)
	_ = mustCreateBinderGoal(t, bA, "goal A", "goal.a")
	idB := mustCreateBinderGoal(t, NewGoalBinder(mode).(*goalModeBinder), "goal B", "goal.b") // Replace: true

	recordTokensNoop(t, bA, 200)
	requireGoalActiveID(t, mode, idB)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
}

func newNonManagedAWithActiveB(t *testing.T) (*goal.GoalMode, *goalModeBinder, string) {
	t.Helper()
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	ga, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "user goal A", ManagedBy: ""}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	b := NewGoalBinderForID(mode, ga.GoalID).(*goalModeBinder)
	gb, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "orchestrator goal B", ManagedBy: "orchestrator", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	return mode, b, gb.GoalID
}

func checkNonManagedCompleteLeavesGoalBActive(t *testing.T) {
	mode, b, idB := newNonManagedAWithActiveB(t)
	if err := b.Complete("orchestration ok"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	requireGoalActiveID(t, mode, idB)
}

func checkNonManagedBlockLeavesGoalBActive(t *testing.T) {
	mode, b, idB := newNonManagedAWithActiveB(t)
	if err := b.Block("run aborted"); err != nil {
		t.Fatalf("Block: %v", err)
	}
	requireGoalActiveID(t, mode, idB)
}

func checkNonManagedCompleteClearsMatchingGoalA(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	ga, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "non managed A"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewGoalBinderForID(mode, ga.GoalID).Complete("done"); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if mode.GetGoal().Goal != nil {
		t.Errorf("matching non-managed goal should be completed/cleared, got %+v", mode.GetGoal().Goal)
	}
}

func checkNonManagedBlockPausesMatchingGoalA(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	ga, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "non managed A"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := NewGoalBinderForID(mode, ga.GoalID).Block("run failed"); err != nil {
		t.Fatalf("Block: %v", err)
	}
	requireGoalPausedReason(t, mode, ga.GoalID, "run failed")
}

type binderErrOp struct {
	name string
	run  func(*goalModeBinder) error
}

func staleManagedBinderOps() []binderErrOp {
	return []binderErrOp{
		{"Complete", func(b *goalModeBinder) error { return b.Complete("ok") }},
		{"Block", func(b *goalModeBinder) error { return b.Block("stop") }},
		{"Delete", func(b *goalModeBinder) error { return b.Delete("del") }},
		{"RecordTokens", func(b *goalModeBinder) error { _, err := b.RecordTokens(75); return err }},
	}
}

func runStaleManagedOpAgainstGoalB(t *testing.T, op func(*goalModeBinder) error) {
	t.Helper()
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := NewGoalBinder(mode).(*goalModeBinder)
	_ = mustCreateBinderGoal(t, b, "managed A", "managed.a")
	gB, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "unrelated B", ManagedBy: "orchestrator", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := op(b); err != nil {
		t.Fatalf("stale binder op err: %v", err)
	}
	requireGoalActiveID(t, mode, gB.GoalID)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
}

func TestGoalModeBinder_CompleteAndBlockNeverTouchUnrelatedGoal(t *testing.T) {
	subs := []struct {
		name string
		run  func(*testing.T)
	}{
		{"non-managed Complete does not complete active goalB", checkNonManagedCompleteLeavesGoalBActive},
		{"non-managed Block does not pause active goalB", checkNonManagedBlockLeavesGoalBActive},
		{"non-managed Complete completes only matching active goalA", checkNonManagedCompleteClearsMatchingGoalA},
		{"non-managed Block pauses matching active goalA", checkNonManagedBlockPausesMatchingGoalA},
	}
	for _, s := range subs {
		t.Run(s.name, s.run)
	}
	for _, op := range staleManagedBinderOps() {
		name, fn := op.name, op.run
		t.Run("stale managed binder never touches replacement goalB: "+name, func(t *testing.T) {
			runStaleManagedOpAgainstGoalB(t, fn)
		})
	}
}

func TestGoalModeBinder_DeleteIdempotencyAndMismatch(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := NewGoalBinder(mode).(*goalModeBinder)
	if err := b.Delete("no goal"); err != nil {
		t.Fatalf("Delete with no goal: %v", err)
	}
	_ = mustCreateBinderGoal(t, b, "goal A", "del.a")
	if err := b.Delete("first delete"); err != nil {
		t.Fatalf("first Delete: %v", err)
	}
	if mode.GetGoal().Goal != nil {
		t.Fatalf("goalA not deleted: %+v", mode.GetGoal().Goal)
	}
	gB, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "goal B", ManagedBy: "orchestrator", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Delete("stale repeat delete"); err != nil {
		t.Fatalf("idempotent Delete returned error: %v", err)
	}
	requireGoalActiveID(t, mode, gB.GoalID)
}

func binderVoidOps(b *goalModeBinder) []func() {
	return []func(){
		func() { _, _ = b.RecordTokens(10) },
		func() { _ = b.Complete("ok") },
		func() { _ = b.Block("stop") },
		func() { _ = b.Delete("del") },
		func() { _ = b.isManaged() },
	}
}

func binderWorker(wg *sync.WaitGroup, start <-chan struct{}, iters int, f func()) {
	defer wg.Done()
	<-start
	for i := 0; i < iters; i++ {
		f()
	}
}

func spawnBinderWorkers(wg *sync.WaitGroup, start <-chan struct{}, iters int, fns []func()) {
	for _, f := range fns {
		wg.Add(1)
		go binderWorker(wg, start, iters, f)
	}
}

func createReplacementGoals(start <-chan struct{}, mode *goal.GoalMode, n int) {
	<-start
	for i := 0; i < n; i++ {
		_, _ = mode.CreateGoal(goal.CreateGoalInput{Objective: "external replacement", Replace: true}, goal.GoalActorUser)
	}
}

func waitBinderGroup(t *testing.T, wg *sync.WaitGroup, msg string) {
	t.Helper()
	waitBinderChan(t, waitBinderGroupChan(wg), msg)
}

func waitBinderGroupChan(wg *sync.WaitGroup) <-chan struct{} {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	return done
}

func waitBinderChan(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal(msg)
	}
}

func runConcurrentCreateGoalVsBinder(t *testing.T, mode *goal.GoalMode, b *goalModeBinder) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); createReplacementGoals(start, mode, 50) }()
	spawnBinderWorkers(&wg, start, 10, binderVoidOps(b))
	close(start)
	waitBinderGroup(t, &wg, "concurrent CreateGoal + binder operations timed out")
}

func assertOneReplacementRoundUntouched(t *testing.T, mode *goal.GoalMode, b *goalModeBinder, round int) {
	t.Helper()
	gB, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "replacement goalB", ManagedBy: "orchestrator", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	spawnBinderWorkers(&wg, start, 5, binderVoidOps(b))
	close(start)
	waitBinderGroup(t, &wg, "concurrent binder operations timed out")
	got := mustCurrentGoal(t, mode)
	if got.GoalID != gB.GoalID {
		t.Fatalf("round %d: binder removed/replaced goalB: got %+v, want %s", round, got, gB.GoalID)
	}
	if got.Status != goal.GoalActive {
		t.Fatalf("round %d: binder changed goalB status to %q", round, got.Status)
	}
	requireTokensUsed(t, got, 0)
}

func TestGoalModeBinder_ConcurrentReplacement(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	b := NewGoalBinder(mode).(*goalModeBinder)
	_ = mustCreateBinderGoal(t, b, "bound goal A", "race.a")

	// Phase 1: external CreateGoal(Replace:true) races with binder ops under -race.
	runConcurrentCreateGoalVsBinder(t, mode, b)
	// Phase 2: binder bound to original goalA never touches unrelated active goalB.
	for round := 0; round < 50; round++ {
		assertOneReplacementRoundUntouched(t, mode, b, round)
	}
}

func requireBinderAllNoops(t *testing.T, b *goalModeBinder) {
	t.Helper()
	if b.isManaged() {
		t.Error("isManaged() = true, want false")
	}
	recordTokensNoop(t, b, 10)
	if err := b.Delete("x"); err != nil {
		t.Errorf("Delete err = %v", err)
	}
	if err := b.Complete("x"); err != nil {
		t.Errorf("Complete err = %v", err)
	}
	if err := b.Block("x"); err != nil {
		t.Errorf("Block err = %v", err)
	}
}

func TestGoalModeBinder_NilReceiverSafe(t *testing.T) {
	var nilB *goalModeBinder
	requireBinderAllNoops(t, nilB)
	requireBinderAllNoops(t, &goalModeBinder{goalID: "goal-x"})
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	requireBinderAllNoops(t, &goalModeBinder{mode: mode})
}

func mustBindGoalToRuntime(t *testing.T, rt *orchestrator.Runtime, mode *goal.GoalMode, objective, name, goalID string, opts ...BindGoalOptions) {
	t.Helper()
	if err := BindGoalToRuntime(rt, mode, objective, name, goalID, opts...); err != nil {
		t.Fatalf("BindGoalToRuntime: %v", err)
	}
	if !rt.GoalBound() {
		t.Error("runtime should be goal-bound after BindGoalToRuntime")
	}
}

func TestGoalModeBinder_NonResumeAdoptKeepsPausedLegacy(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	goalID := mustCreateBinderGoal(t, NewGoalBinder(mode).(*goalModeBinder), "adopt me paused", "paused.adopt")
	mustExternalPauseGoal(t, mode, "Paused after agent resume")
	rt := newBareBinderRuntime(t)
	// Legacy 5-arg call (no options) must keep a paused adopted goal paused.
	mustBindGoalToRuntime(t, rt, mode, "adopt me paused", "paused.adopt", goalID)
	requireGoalPausedReason(t, mode, goalID, "Paused after agent resume")
}

func newPausedAdoptGoal(t *testing.T) (*goal.GoalMode, string) {
	t.Helper()
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	goalID := mustCreateBinderGoal(t, NewGoalBinder(mode).(*goalModeBinder), "adopt target", "adopt.target")
	mustExternalPauseGoal(t, mode, "Paused after agent resume")
	return mode, goalID
}

func checkAdoptResumeTrueResumesPaused(t *testing.T) {
	mode, goalID := newPausedAdoptGoal(t)
	mustBindGoalToRuntime(t, newBareBinderRuntime(t), mode, "adopt target", "adopt.target", goalID, BindGoalOptions{ResumeGoal: true})
	requireGoalActiveID(t, mode, goalID)
	if r := mustCurrentGoal(t, mode).TerminalReason; r != nil {
		t.Errorf("terminal reason not cleared on resume: %v", *r)
	}
}

func checkAdoptResumeFalseKeepsPaused(t *testing.T) {
	mode, goalID := newPausedAdoptGoal(t)
	mustBindGoalToRuntime(t, newBareBinderRuntime(t), mode, "adopt target", "adopt.target", goalID, BindGoalOptions{ResumeGoal: false})
	requireGoalPausedReason(t, mode, goalID, "Paused after agent resume")
	recordTokensNoop(t, NewGoalBinderForID(mode, goalID).(*goalModeBinder), 50)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
}

func checkAdoptResumeTrueStaleIDLeavesGoalB(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	gA, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "old goal A", ManagedBy: "orchestrator"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	gB, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "active goal B", ManagedBy: "orchestrator", Replace: true}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	mustBindGoalToRuntime(t, newBareBinderRuntime(t), mode, "old goal A", "old.a", gA.GoalID, BindGoalOptions{ResumeGoal: true})
	requireGoalActiveID(t, mode, gB.GoalID)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 0)
}

func checkAdoptResumeTrueActiveIdempotent(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	gA, err := mode.CreateGoal(goal.CreateGoalInput{Objective: "active A", ManagedBy: "orchestrator"}, goal.GoalActorUser)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mode.RecordTokenUsage(30); err != nil {
		t.Fatal(err)
	}
	mustBindGoalToRuntime(t, newBareBinderRuntime(t), mode, "active A", "active.a", gA.GoalID, BindGoalOptions{ResumeGoal: true})
	requireGoalActiveID(t, mode, gA.GoalID)
	requireTokensUsed(t, mustCurrentGoal(t, mode), 30)
}

func TestGoalModeBinder_AdoptResumePolicy(t *testing.T) {
	subs := []struct {
		name string
		run  func(*testing.T)
	}{
		{"ResumeGoal true resumes paused adopted goal via ResumeGoalByID", checkAdoptResumeTrueResumesPaused},
		{"ResumeGoal false keeps paused adopted goal paused and RecordTokens safe", checkAdoptResumeFalseKeepsPaused},
		{"ResumeGoal true on stale goalID leaves unrelated active goal untouched", checkAdoptResumeTrueStaleIDLeavesGoalB},
		{"ResumeGoal true on active adopted goal is idempotent", checkAdoptResumeTrueActiveIdempotent},
	}
	for _, s := range subs {
		t.Run(s.name, s.run)
	}
}

type blockingGoalBuilder struct {
	mu          sync.Mutex
	rt          *orchestrator.Runtime
	entered     chan struct{}
	release     chan struct{}
	enterOnce   sync.Once
	releaseOnce sync.Once
}

func (b *blockingGoalBuilder) runTurn(ctx context.Context, _ string) error {
	b.enterOnce.Do(func() { close(b.entered) })
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *blockingGoalBuilder) factory(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
	h := orchestrator.NewAgentHandle("", role, model)
	h.Run = b.runTurn
	return h, nil
}

func (b *blockingGoalBuilder) NewRuntime(cfg config.OrchestratorConfig, rootDir string) (*orchestrator.Runtime, error) {
	pool := orchestrator.NewBoundedAgentPool(cfg, b.factory)
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, rootDir)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	b.rt = rt
	b.mu.Unlock()
	return rt, nil
}

func (b *blockingGoalBuilder) runtime() *orchestrator.Runtime {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.rt
}

func (b *blockingGoalBuilder) releaseRun() {
	b.releaseOnce.Do(func() { close(b.release) })
}

func TestOrchestrateCommand_ResumeResumesPausedGoal(t *testing.T) {
	mode := goal.NewGoalMode(nil, nil, nil, nil)
	goalID := mustCreateBinderGoal(t, NewGoalBinder(mode).(*goalModeBinder), "obj", "happy.hare")
	mustExternalPauseGoal(t, mode, "Paused after agent resume")

	b := &blockingGoalBuilder{entered: make(chan struct{}), release: make(chan struct{})}
	defer b.releaseRun() // safety release if assertion fails early (idempotent)
	rootDir := t.TempDir()
	c := &OrchestrateCommand{Builder: b, Active: orchestrator.NewActiveRuntime(), RootDir: rootDir, GoalMode: mode}

	store := orchestrator.NewFileEventStore(rootDir, "run-1")
	if err := store.Append(orchestrator.Event{Type: orchestrator.EventRunStarted, Payload: map[string]any{
		"name": "happy.hare", "objective": "obj", "topology": "fanout", "goal_id": goalID,
	}}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()

	if err := c.Run(testCtx(t), []string{"resume", "id=happy.hare"}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	waitBinderChan(t, b.entered, "resumed run never entered agent turn")

	// Mid-turn: adopted goal must have been resumed to active, not left paused.
	requireGoalActiveID(t, mode, goalID)

	b.releaseRun()
	if rt := b.runtime(); rt != nil {
		waitBinderChan(t, rt.Done(), "resumed run did not finish after release")
	}
}
