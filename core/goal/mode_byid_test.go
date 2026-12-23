// SPDX-License-Identifier: GPL-3.0-or-later

package goal

import (
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type byIDScenario string

const (
	byIDNoGoal        byIDScenario = "no_goal"
	byIDWrongActive   byIDScenario = "wrong_id_active"
	byIDWrongPaused   byIDScenario = "wrong_id_paused"
	byIDMatchActive   byIDScenario = "match_active"
	byIDMatchPaused   byIDScenario = "match_paused"
	byIDMatchBlocked  byIDScenario = "match_blocked"
	byIDMatchTerminal byIDScenario = "match_terminal_done"
	byIDMatchCleared  byIDScenario = "match_cleared"
)

func strp(s string) *string { return &s }

func strVal(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func requireNoErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

func createTestGoal(t *testing.T, m *GoalMode, objective string) string {
	t.Helper()
	g, err := m.CreateGoal(CreateGoalInput{Objective: objective}, GoalActorUser)
	requireNoErr(t, err)
	return g.GoalID
}

func pauseTestGoal(t *testing.T, m *GoalMode, reason, expectation string) {
	t.Helper()
	in := GoalReasonInput{Reason: strp(reason)}
	if expectation != "" {
		in.Expectation = strp(expectation)
	}
	_, err := m.PauseGoal(in, GoalActorUser)
	requireNoErr(t, err)
}

func isWrongByIDScenario(sc byIDScenario) bool {
	switch sc {
	case byIDWrongActive, byIDWrongPaused:
		return true
	}
	return false
}

func applyTargetScenario(t *testing.T, m *GoalMode, sc byIDScenario, id string) {
	t.Helper()
	switch sc {
	case byIDMatchActive:
		return
	case byIDMatchPaused:
		pauseTestGoal(t, m, "Paused after agent resume", "external expectation")
	case byIDMatchBlocked:
		_, err := m.MarkBlocked(GoalReasonInput{Reason: strp("blocked reason")}, GoalActorUser)
		requireNoErr(t, err)
	case byIDMatchTerminal:
		m.mu.Lock()
		m.state.status = GoalDone
		m.mu.Unlock()
	case byIDMatchCleared:
		_, err := m.CancelGoalByID(id, GoalActorUser)
		requireNoErr(t, err)
	}
}

// setupByIDState builds a GoalMode in the requested lifecycle shape and returns
// the goalID argument to pass to ByID methods plus the ID of the goal expected
// to remain stored afterwards ("" when none should be stored).
func setupByIDState(t *testing.T, sc byIDScenario, store EventStore) (m *GoalMode, target, storedID string) {
	t.Helper()
	m = NewGoalMode(store, nil, nil, nil)
	if sc == byIDNoGoal {
		return m, "goal-missing", ""
	}
	if isWrongByIDScenario(sc) {
		otherID := createTestGoal(t, m, "other goal")
		if sc == byIDWrongPaused {
			pauseTestGoal(t, m, "other paused", "")
		}
		return m, "goal-other-id", otherID
	}
	id := createTestGoal(t, m, "target goal")
	applyTargetScenario(t, m, sc, id)
	if sc == byIDMatchCleared {
		return m, id, ""
	}
	return m, id, id
}

func checkOptionalSnap(t *testing.T, snap *GoalSnapshot, wantPresent bool, wantID string, wantStatus GoalStatus, wantTokens int) {
	t.Helper()
	if snap == nil {
		if wantPresent {
			t.Fatalf("snap = nil, want non-nil for goal %s", wantID)
		}
		return
	}
	if !wantPresent {
		t.Fatalf("unexpected non-nil snap: %+v", snap)
	}
	if snap.GoalID != wantID {
		t.Errorf("snap.GoalID = %q, want %q", snap.GoalID, wantID)
	}
	if snap.Status != wantStatus {
		t.Errorf("snap.Status = %q, want %q", snap.Status, wantStatus)
	}
	if snap.TokensUsed != wantTokens {
		t.Errorf("snap.TokensUsed = %d, want %d", snap.TokensUsed, wantTokens)
	}
}

func checkStoredGoal(t *testing.T, m *GoalMode, wantID string, wantStatus GoalStatus, wantTokens int, wantReason string) {
	t.Helper()
	g := m.GetGoal().Goal
	if wantStatus == "" {
		if g != nil {
			t.Fatalf("expected no stored goal, got %+v", g)
		}
		return
	}
	if g == nil {
		t.Fatalf("expected stored goal %s, got nil", wantID)
	}
	if g.GoalID != wantID {
		t.Errorf("stored goal ID = %q, want %q", g.GoalID, wantID)
	}
	if g.Status != wantStatus {
		t.Errorf("stored goal status = %q, want %q", g.Status, wantStatus)
	}
	if g.TokensUsed != wantTokens {
		t.Errorf("stored goal tokens = %d, want %d", g.TokensUsed, wantTokens)
	}
	if strVal(g.TerminalReason) != wantReason {
		t.Errorf("stored goal reason = %q, want %q", strVal(g.TerminalReason), wantReason)
	}
}

type byIDCase struct {
	name             string
	sc               byIDScenario
	delta            int
	wantSnap         bool
	wantSnapStatus   GoalStatus
	wantSnapTokens   int
	wantStoredStatus GoalStatus
	wantStoredTokens int
	wantStoredReason string
}

func runByIDSubtests(t *testing.T, cases []byIDCase, run func(*testing.T, byIDCase)) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { run(t, tc) })
	}
}

func TestRecordTokenUsageByID_Table(t *testing.T) {
	cases := []byIDCase{
		{name: "no goal", sc: byIDNoGoal, delta: 50},
		{name: "wrong id while active", sc: byIDWrongActive, delta: 50, wantStoredStatus: GoalActive},
		{name: "wrong id while paused", sc: byIDWrongPaused, delta: 50, wantStoredStatus: GoalPaused, wantStoredReason: "other paused"},
		{name: "matching active", sc: byIDMatchActive, delta: 50, wantSnap: true, wantSnapStatus: GoalActive, wantSnapTokens: 50, wantStoredStatus: GoalActive, wantStoredTokens: 50},
		{name: "matching active zero delta", sc: byIDMatchActive, delta: 0, wantStoredStatus: GoalActive},
		{name: "matching active negative delta", sc: byIDMatchActive, delta: -10, wantStoredStatus: GoalActive},
		{name: "matching paused", sc: byIDMatchPaused, delta: 50, wantStoredStatus: GoalPaused, wantStoredReason: "Paused after agent resume"},
		{name: "matching blocked", sc: byIDMatchBlocked, delta: 50, wantStoredStatus: GoalBlocked, wantStoredReason: "blocked reason"},
		{name: "matching terminal", sc: byIDMatchTerminal, delta: 50, wantStoredStatus: GoalDone},
		{name: "matching cleared", sc: byIDMatchCleared, delta: 50},
	}
	runByIDSubtests(t, cases, func(t *testing.T, tc byIDCase) {
		m, target, storedID := setupByIDState(t, tc.sc, nil)
		snap, err := m.RecordTokenUsageByID(target, tc.delta)
		requireNoErr(t, err) // never errors on inactive/mismatched goals
		checkOptionalSnap(t, snap, tc.wantSnap, target, tc.wantSnapStatus, tc.wantSnapTokens)
		checkStoredGoal(t, m, storedID, tc.wantStoredStatus, tc.wantStoredTokens, tc.wantStoredReason)
	})
}

func checkPausedIdempotencyArtifacts(t *testing.T, store *testStore, beforeRecords int, snap *GoalSnapshot) {
	t.Helper()
	if got := len(store.records); got != beforeRecords {
		t.Errorf("idempotent pause appended %d event records, want 0", got-beforeRecords)
	}
	if got := strVal(snap.TerminalExpectation); got != "external expectation" {
		t.Errorf("idempotent pause expectation = %q, want %q", got, "external expectation")
	}
}

func TestPauseGoalByID_Table(t *testing.T) {
	cases := []byIDCase{
		{name: "no goal", sc: byIDNoGoal},
		{name: "wrong id while active", sc: byIDWrongActive, wantStoredStatus: GoalActive},
		{name: "wrong id while paused", sc: byIDWrongPaused, wantStoredStatus: GoalPaused, wantStoredReason: "other paused"},
		{name: "matching active pauses with input reason", sc: byIDMatchActive, wantSnap: true, wantSnapStatus: GoalPaused, wantStoredStatus: GoalPaused, wantStoredReason: "run cancel reason"},
		// Idempotent on already-paused: returns snapshot, preserves original reason.
		{name: "matching already paused preserves reason", sc: byIDMatchPaused, wantSnap: true, wantSnapStatus: GoalPaused, wantStoredStatus: GoalPaused, wantStoredReason: "Paused after agent resume"},
		{name: "matching blocked is no-op", sc: byIDMatchBlocked, wantStoredStatus: GoalBlocked, wantStoredReason: "blocked reason"},
		{name: "matching terminal is no-op", sc: byIDMatchTerminal, wantStoredStatus: GoalDone},
		{name: "matching cleared is no-op", sc: byIDMatchCleared},
	}
	runByIDSubtests(t, cases, func(t *testing.T, tc byIDCase) {
		store := &testStore{}
		m, target, storedID := setupByIDState(t, tc.sc, store)
		beforeRecords := len(store.records)
		in := GoalReasonInput{Reason: strp("run cancel reason"), Expectation: strp("run expectation")}
		snap, err := m.PauseGoalByID(target, in, GoalActorRuntime)
		requireNoErr(t, err)
		checkOptionalSnap(t, snap, tc.wantSnap, target, tc.wantSnapStatus, tc.wantSnapTokens)
		if tc.sc == byIDMatchPaused {
			checkPausedIdempotencyArtifacts(t, store, beforeRecords, snap)
		}
		checkStoredGoal(t, m, storedID, tc.wantStoredStatus, tc.wantStoredTokens, tc.wantStoredReason)
	})
}

func TestMarkCompleteByID_Table(t *testing.T) {
	cases := []byIDCase{
		{name: "no goal", sc: byIDNoGoal},
		{name: "wrong id while active", sc: byIDWrongActive, wantStoredStatus: GoalActive},
		{name: "wrong id while paused", sc: byIDWrongPaused, wantStoredStatus: GoalPaused, wantStoredReason: "other paused"},
		{name: "matching active completes and clears", sc: byIDMatchActive, wantSnap: true, wantSnapStatus: GoalDone},
		{name: "matching paused is no-op", sc: byIDMatchPaused, wantStoredStatus: GoalPaused, wantStoredReason: "Paused after agent resume"},
		{name: "matching blocked is no-op", sc: byIDMatchBlocked, wantStoredStatus: GoalBlocked, wantStoredReason: "blocked reason"},
		{name: "matching terminal is no-op", sc: byIDMatchTerminal, wantStoredStatus: GoalDone},
		{name: "matching cleared is no-op", sc: byIDMatchCleared},
	}
	runByIDSubtests(t, cases, func(t *testing.T, tc byIDCase) {
		m, target, storedID := setupByIDState(t, tc.sc, nil)
		snap, err := m.MarkCompleteByID(target, GoalReasonInput{Reason: strp("done")}, GoalActorRuntime)
		requireNoErr(t, err)
		checkOptionalSnap(t, snap, tc.wantSnap, target, tc.wantSnapStatus, tc.wantSnapTokens)
		checkStoredGoal(t, m, storedID, tc.wantStoredStatus, tc.wantStoredTokens, tc.wantStoredReason)
	})
}

func TestResumeGoalByID_Table(t *testing.T) {
	cases := []byIDCase{
		{name: "no goal", sc: byIDNoGoal},
		{name: "wrong id while active", sc: byIDWrongActive, wantStoredStatus: GoalActive},
		{name: "wrong id while paused", sc: byIDWrongPaused, wantStoredStatus: GoalPaused, wantStoredReason: "other paused"},
		{name: "matching active is idempotent", sc: byIDMatchActive, wantSnap: true, wantSnapStatus: GoalActive, wantStoredStatus: GoalActive},
		{name: "matching paused resumes to active", sc: byIDMatchPaused, wantSnap: true, wantSnapStatus: GoalActive, wantStoredStatus: GoalActive},
		{name: "matching blocked is no-op for ByID", sc: byIDMatchBlocked, wantStoredStatus: GoalBlocked, wantStoredReason: "blocked reason"},
		{name: "matching terminal is no-op", sc: byIDMatchTerminal, wantStoredStatus: GoalDone},
		{name: "matching cleared is no-op", sc: byIDMatchCleared},
	}
	runByIDSubtests(t, cases, func(t *testing.T, tc byIDCase) {
		m, target, storedID := setupByIDState(t, tc.sc, nil)
		snap, err := m.ResumeGoalByID(target, GoalReasonInput{Reason: strp("Resumed with orchestration")}, GoalActorRuntime)
		requireNoErr(t, err)
		checkOptionalSnap(t, snap, tc.wantSnap, target, tc.wantSnapStatus, tc.wantSnapTokens)
		if tc.sc == byIDMatchPaused && m.GetActiveGoal() == nil {
			t.Error("resumed goal not returned by GetActiveGoal")
		}
		checkStoredGoal(t, m, storedID, tc.wantStoredStatus, tc.wantStoredTokens, tc.wantStoredReason)
	})
}

func TestGoalSentinels_RequireStateErrNoGoal(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	_, err := m.PauseGoal(GoalReasonInput{Reason: strp("x")}, GoalActorUser)
	if !errors.Is(err, ErrNoGoal) || err.Error() != "no active goal" {
		t.Fatalf("PauseGoal err = %v, want ErrNoGoal with exact text %q", err, "no active goal")
	}
	_, rerr := m.ResumeGoal(GoalReasonInput{}, GoalActorUser)
	if !errors.Is(rerr, ErrNoGoal) {
		t.Fatalf("ResumeGoal err = %v, want ErrNoGoal", rerr)
	}
	_, cerr := m.CancelGoal(GoalActorUser)
	if !errors.Is(cerr, ErrNoGoal) {
		t.Fatalf("CancelGoal err = %v, want ErrNoGoal", cerr)
	}
	if errors.Is(fmt.Errorf("wrapped: %w", err), ErrGoalIDMismatch) {
		t.Fatal("ErrNoGoal must not match ErrGoalIDMismatch")
	}
}

func TestGoalSentinels_CancelGoalByIDNoGoal(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	_, err := m.CancelGoalByID("goal-1", GoalActorRuntime)
	if !errors.Is(err, ErrNoGoal) {
		t.Fatalf("CancelGoalByID err = %v, want errors.Is ErrNoGoal", err)
	}
	if err == nil || err.Error() != "no active goal" {
		t.Fatalf("CancelGoalByID err text = %v, want exact %q", err, "no active goal")
	}
}

func TestGoalSentinels_CancelGoalByIDMismatch(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	id := createTestGoal(t, m, "keep me")
	_, err := m.CancelGoalByID("different-id", GoalActorRuntime)
	if !errors.Is(err, ErrGoalIDMismatch) {
		t.Fatalf("CancelGoalByID err = %v, want errors.Is ErrGoalIDMismatch", err)
	}
	if errors.Is(err, ErrNoGoal) {
		t.Fatal("mismatch error must not match ErrNoGoal")
	}
	if err == nil || err.Error() != "active goal ID mismatch" {
		t.Fatalf("mismatch err text = %v, want exact %q", err, "active goal ID mismatch")
	}
	g := m.GetGoal().Goal
	if g == nil || g.GoalID != id {
		t.Fatalf("mismatched cancel removed goal: %+v", g)
	}
}

func TestGoalSentinels_CancelGoalByIDMatching(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	id := createTestGoal(t, m, "cancel me")
	snap, err := m.CancelGoalByID(id, GoalActorRuntime)
	requireNoErr(t, err)
	if snap.GoalID != id || m.GetGoal().Goal != nil {
		t.Fatalf("matching CancelGoalByID failed: snap=%+v stored=%+v", snap, m.GetGoal().Goal)
	}
	_, err = m.CancelGoalByID(id, GoalActorRuntime)
	if !errors.Is(err, ErrNoGoal) {
		t.Fatalf("second CancelGoalByID err = %v, want ErrNoGoal", err)
	}
}

func TestExistingGoalMethods_RecordAndPauseSemantics(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	snap, err := m.RecordTokenUsage(-5)
	if err != nil || snap != nil {
		t.Fatalf("RecordTokenUsage with no goal = (%+v, %v), want (nil, nil)", snap, err)
	}
	_, err = m.CreateGoal(CreateGoalInput{Objective: "unchanged"}, GoalActorUser)
	requireNoErr(t, err)
	snap, err = m.RecordTokenUsage(-5)
	if err != nil || snap == nil || snap.TokensUsed != 0 {
		t.Fatalf("RecordTokenUsage(-5) active = (%+v, %v), want non-nil snap tokens 0", snap, err)
	}
	_, err = m.MarkBlocked(GoalReasonInput{Reason: strp("b")}, GoalActorUser)
	requireNoErr(t, err)
	_, err = m.PauseGoal(GoalReasonInput{Reason: strp("p")}, GoalActorUser)
	if err == nil || err.Error() != `cannot pause a goal in status "blocked"` {
		t.Fatalf("PauseGoal on blocked err = %v", err)
	}
}

func TestExistingGoalMethods_ResumeAndIdempotentPause(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	_, err := m.CreateGoal(CreateGoalInput{Objective: "blocked then paused"}, GoalActorUser)
	requireNoErr(t, err)
	_, err = m.MarkBlocked(GoalReasonInput{Reason: strp("b")}, GoalActorUser)
	requireNoErr(t, err)

	// Plain ResumeGoal still resumes GoalBlocked (only ResumeGoalByID is paused-only).
	rSnap, err := m.ResumeGoal(GoalReasonInput{}, GoalActorUser)
	if err != nil || rSnap.Status != GoalActive {
		t.Fatalf("ResumeGoal on blocked = (%+v, %v)", rSnap, err)
	}
	_, err = m.PauseGoal(GoalReasonInput{Reason: strp("first")}, GoalActorUser)
	requireNoErr(t, err)
	pSnap, err := m.PauseGoal(GoalReasonInput{Reason: strp("second")}, GoalActorUser)
	if err != nil || strVal(pSnap.TerminalReason) != "first" {
		t.Fatalf("PauseGoal idempotent = (%+v, %v)", pSnap, err)
	}
	aSnap, err := m.PauseActiveGoal(GoalReasonInput{Reason: strp("third")}, GoalActorUser)
	if aSnap != nil || err != nil {
		t.Fatalf("PauseActiveGoal on paused = (%+v, %v), want (nil, nil)", aSnap, err)
	}
}

func TestRecordTokenUsageByID_ConcurrentSum(t *testing.T) {
	m := NewGoalMode(nil, nil, nil, nil)
	g, err := m.CreateGoal(CreateGoalInput{Objective: "concurrent sum"}, GoalActorUser)
	requireNoErr(t, err)
	const workers, iters, delta = 20, 100, 5
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go concurrentAccrualWorker(&wg, start, m, g.GoalID, iters, delta, t)
	}
	close(start)
	waitDoneWithTimeout(t, wgDoneChan(&wg), "concurrent accrual timed out")
	got := m.GetGoal().Goal
	if got == nil || got.TokensUsed != workers*iters*delta {
		t.Fatalf("tokens = %+v, want %d (no lost updates)", got, workers*iters*delta)
	}
}

func concurrentAccrualWorker(wg *sync.WaitGroup, start <-chan struct{}, m *GoalMode, goalID string, iters, delta int, t *testing.T) {
	defer wg.Done()
	<-start
	for j := 0; j < iters; j++ {
		s, err := m.RecordTokenUsageByID(goalID, delta)
		if err != nil || s == nil {
			t.Errorf("RecordTokenUsageByID on active goal = (%v, %v)", s, err)
			return
		}
	}
}

func wgDoneChan(wg *sync.WaitGroup) <-chan struct{} {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	return done
}

func waitDoneWithTimeout(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal(msg)
	}
}

type byIDConcurrencyCtx struct {
	m         *GoalMode
	id1       string
	g2ID      atomic.Pointer[string]
	g2Created chan struct{}
	start     chan struct{}
	g1Tokens  chan int
	g2Tokens  chan int
	errCh     chan string
}

func (s *byIDConcurrencyCtx) report(format string, args ...any) {
	select {
	case s.errCh <- fmt.Sprintf(format, args...):
	default:
	}
}

func (s *byIDConcurrencyCtx) afterReplaceStep() {
	gid2 := *s.g2ID.Load()
	stale, err := s.m.RecordTokenUsageByID(s.id1, 1)
	if err != nil || stale != nil {
		s.report("stale id1 RecordTokenUsageByID after replace = (%+v, %v)", stale, err)
	}
	s2, err := s.m.RecordTokenUsageByID(gid2, 1)
	if err != nil {
		s.report("g2 RecordTokenUsageByID err: %v", err)
		return
	}
	if s2 != nil {
		if s2.GoalID != gid2 {
			s.report("g2 snap has wrong goal id %s", s2.GoalID)
		}
		s.g2Tokens <- s2.TokensUsed
	}
}

func (s *byIDConcurrencyCtx) beforeReplaceStep() {
	snap, err := s.m.RecordTokenUsageByID(s.id1, 1)
	if err != nil {
		s.report("id1 RecordTokenUsageByID err: %v", err)
		return
	}
	if snap != nil {
		if snap.GoalID != s.id1 {
			s.report("id1 accrual returned goal %s", snap.GoalID)
		}
		s.g1Tokens <- snap.TokensUsed
	}
}

func (s *byIDConcurrencyCtx) worker(wg *sync.WaitGroup, iters int) {
	defer wg.Done()
	<-s.start
	for i := 0; i < iters; i++ {
		select {
		case <-s.g2Created:
			s.afterReplaceStep()
		default:
			s.beforeReplaceStep()
		}
	}
}

func (s *byIDConcurrencyCtx) pauseResumeCycles(n int) {
	for i := 0; i < n; i++ {
		if _, err := s.m.PauseGoalByID(s.id1, GoalReasonInput{Reason: strp("external pause")}, GoalActorUser); err != nil {
			s.report("PauseGoalByID err: %v", err)
		}
		if _, err := s.m.ResumeGoalByID(s.id1, GoalReasonInput{}, GoalActorUser); err != nil {
			s.report("ResumeGoalByID err: %v", err)
		}
	}
}

func (s *byIDConcurrencyCtx) staleLifecycleChecks() {
	if snap, err := s.m.PauseGoalByID(s.id1, GoalReasonInput{Reason: strp("stale pause")}, GoalActorRuntime); err != nil || snap != nil {
		s.report("stale PauseGoalByID after CreateGoal = (%+v, %v)", snap, err)
	}
	if snap, err := s.m.ResumeGoalByID(s.id1, GoalReasonInput{}, GoalActorRuntime); err != nil || snap != nil {
		s.report("stale ResumeGoalByID after CreateGoal = (%+v, %v)", snap, err)
	}
	if snap, err := s.m.MarkCompleteByID(s.id1, GoalReasonInput{}, GoalActorRuntime); err != nil || snap != nil {
		s.report("stale MarkCompleteByID after CreateGoal = (%+v, %v)", snap, err)
	}
}

func (s *byIDConcurrencyCtx) controller() {
	<-s.start
	s.pauseResumeCycles(25)
	s2, err := s.m.CreateGoal(CreateGoalInput{Objective: "second goal", Replace: true}, GoalActorUser)
	if err != nil {
		s.report("CreateGoal g2 err: %v", err)
	}
	gid2 := "goal-creation-failed"
	if err == nil {
		gid2 = s2.GoalID
	}
	s.g2ID.Store(&gid2)
	close(s.g2Created)
	if err == nil {
		s.staleLifecycleChecks()
	}
}

func collectSortedInts(ch <-chan int) []int {
	vals := make([]int, 0, len(ch))
	for v := range ch {
		vals = append(vals, v)
	}
	sort.Ints(vals)
	return vals
}

func assertExactIncrementSequence(t *testing.T, vals []int, label string) {
	t.Helper()
	for i, v := range vals {
		if v != i+1 {
			t.Fatalf("%s token progression mismatch at index %d: got %d, want %d (K=%d)", label, i, v, i+1, len(vals))
		}
	}
}

func TestGoalByID_ConcurrentRecordPauseAndCreate(t *testing.T) {
	const workers, iters = 20, 200
	ctx := &byIDConcurrencyCtx{
		m:         NewGoalMode(nil, nil, nil, nil),
		g2Created: make(chan struct{}),
		start:     make(chan struct{}),
		g1Tokens:  make(chan int, workers*iters),
		g2Tokens:  make(chan int, workers*iters),
		errCh:     make(chan string, 64),
	}
	g1, err := ctx.m.CreateGoal(CreateGoalInput{Objective: "first goal"}, GoalActorUser)
	requireNoErr(t, err)
	ctx.id1 = g1.GoalID

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go ctx.worker(&wg, iters)
	}
	ctlDone := make(chan struct{})
	go func() { defer close(ctlDone); ctx.controller() }()

	close(ctx.start)
	doneAll := make(chan struct{})
	go func() { wg.Wait(); <-ctlDone; close(doneAll) }()
	waitDoneWithTimeout(t, doneAll, "concurrent ByID + CreateGoal timed out")
	close(ctx.g1Tokens)
	close(ctx.g2Tokens)
	close(ctx.errCh)

	for msg := range ctx.errCh {
		t.Error(msg)
	}

	// Each non-nil g1 response incremented g1's counter by 1 from 0 with no reset
	// before g2 replaced it: values must be exactly {1..K} (no dup = no lost
	// updates, no gap = exact accrual, never negative, never billed to g2).
	g1Vals := collectSortedInts(ctx.g1Tokens)
	assertExactIncrementSequence(t, g1Vals, "g1")
	g2Vals := collectSortedInts(ctx.g2Tokens)
	assertExactIncrementSequence(t, g2Vals, "g2")

	final := ctx.m.GetGoal().Goal
	if final == nil || final.GoalID != *ctx.g2ID.Load() || final.Status != GoalActive {
		t.Fatalf("final current goal = %+v, want active g2 (stale ByID calls must not touch it)", final)
	}
	if final.TokensUsed != len(g2Vals) {
		t.Fatalf("final g2 tokens = %d, want exact accrued count %d (g1 accrued %d)", final.TokensUsed, len(g2Vals), len(g1Vals))
	}
}
