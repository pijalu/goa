// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// lateCompletionProbe drives a steer-woken plain-answer coordinator turn 2 that
// is held open until the in-flight specialist has fully completed and untracked.
// Synchronization is purely channel/WaitForDelegations based (no sleeps).
type lateCompletionProbe struct {
	rt          *Runtime
	specH       *AgentHandle
	specStarted chan struct{}
	specRelease chan struct{}
	turn2Start  chan struct{}
	finishTurn2 chan struct{}
	prompts     chan string
	turns       atomic.Int32
	releaseOnce sync.Once
	finishOnce  sync.Once
}

func newLateCompletionProbe() *lateCompletionProbe {
	return &lateCompletionProbe{
		specStarted: make(chan struct{}),
		specRelease: make(chan struct{}),
		turn2Start:  make(chan struct{}),
		finishTurn2: make(chan struct{}),
		prompts:     make(chan string, 8),
	}
}

func (p *lateCompletionProbe) releaseSpec() {
	p.releaseOnce.Do(func() { close(p.specRelease) })
}

func (p *lateCompletionProbe) allowTurn2Finish() {
	p.finishOnce.Do(func() { close(p.finishTurn2) })
}

func (p *lateCompletionProbe) factory(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	h := NewAgentHandle("", role, model)
	if role == "executor" {
		p.specH = h
		h.Run = p.execRun
	} else {
		h.Run = p.coordRun
	}
	return h, nil
}

func (p *lateCompletionProbe) coordRun(ctx context.Context, prompt string) error {
	n := p.turns.Add(1)
	p.prompts <- prompt
	switch n {
	case 1:
		_, err := p.rt.DelegateAsync(ctx, "executor", "long task", AcquireOptions{})
		return err
	case 2:
		close(p.turn2Start)
		select {
		case <-p.finishTurn2:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (p *lateCompletionProbe) execRun(ctx context.Context, _ string) error {
	close(p.specStarted)
	select {
	case <-p.specRelease:
	case <-ctx.Done():
		return ctx.Err()
	}
	p.rt.RecordAgentMessage(p.specH, "specialist late report")
	return nil
}

func waitProbeClosed(t *testing.T, ch <-chan struct{}, timeout time.Duration, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func awaitTurn3Prompt(t *testing.T, p *lateCompletionProbe, runDone <-chan error) string {
	t.Helper()
	select {
	case prompt := <-p.prompts:
		return prompt
	case err := <-runDone:
		t.Fatalf("rt.Run exited without a synthesis turn for the specialist report that completed during turn 2 (err=%v)", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for synthesis turn after specialist completed during turn 2")
	}
	return ""
}

func runPlainAnswerCompletionDuringTurn(t *testing.T, steerText string, steerFn func(*Runtime, string) bool) {
	t.Helper()
	cfg := hubSteerTestConfig(map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	})
	p := newLateCompletionProbe()
	rt := newSteerTestRuntime(t, cfg, p.factory)
	p.rt = rt

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(p.releaseSpec)
	t.Cleanup(p.allowTurn2Finish)
	runDone := make(chan error, 1)
	go func() { runDone <- rt.Run(ctx, "ship feature") }()

	waitProbeClosed(t, p.specStarted, 2*time.Second, "specialist start")
	recvSteerPrompt(t, p.prompts, 2*time.Second) // turn 1 kickoff prompt
	if !steerFn(rt, steerText) {
		t.Fatalf("steer (%q) not accepted", steerText)
	}
	// turn2Start closes inside turn 2's Run callback, after RunTurn already
	// drained h.Steering and after the prompt was built.
	waitProbeClosed(t, p.turn2Start, 2*time.Second, "coordinator turn 2 start")
	p2 := recvSteerPrompt(t, p.prompts, 2*time.Second)
	if !strings.Contains(p2, steerText) || strings.Contains(p2, "specialist late report") {
		t.Fatalf("unexpected turn 2 prompt: %q", p2)
	}

	// Complete and untrack the specialist while coordinator turn 2 is still
	// running: by the time turn 2 ends, no delegation is pending and steering
	// has already been consumed by turn 2.
	p.releaseSpec()
	waitCtx, cancelWait := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelWait()
	if err := rt.WaitForDelegationsContext(waitCtx); err != nil {
		t.Fatalf("specialist did not finish while turn 2 held: %v", err)
	}
	p.allowTurn2Finish()

	p3 := awaitTurn3Prompt(t, p, runDone)
	if !strings.Contains(p3, "specialist late report") {
		t.Errorf("synthesis prompt missing late specialist report: %q", p3)
	}
	assertRunDoneWithin(t, runDone, 2*time.Second, "rt.Run did not finish after late-report synthesis turn")
}

func testPlainCompletionAfterOrchestratorSteer(t *testing.T) {
	runPlainAnswerCompletionDuringTurn(t, "re-plan now", steerOrchReturnsTrue)
}

func testPlainCompletionAfterSteerAll(t *testing.T) {
	runPlainAnswerCompletionDuringTurn(t, "re-plan broadcast", steerAllReturnsTrue)
}

func TestRuntime_PlainAnswerDeliversCompletionFinishedDuringTurn(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"orchestrator_steer_completion_during_turn", testPlainCompletionAfterOrchestratorSteer},
		{"steer_all_completion_during_turn", testPlainCompletionAfterSteerAll},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}
