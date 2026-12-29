// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestRuntimeCancel_OutcomesReportCancelledNotCrashed verifies topology-wide
// cancellation semantics: runPipeline receives runCtx (so rt.Cancel() reaches
// pipeline stages), cancelled agents are not reported crashed, no
// DELEGATION FAILED message is recorded, and EventRunFinished carries cancelled.
func TestRuntimeCancel_OutcomesReportCancelledNotCrashed(t *testing.T) {
	topologies := []Topology{TopologyPipeline, TopologyFanout, TopologyHub}
	for _, topo := range topologies {
		t.Run(string(topo), cancelTopologyScenario{topo: topo}.run)
	}
}

// cancelTopologyScenario builds the cancellation harness for one topology and
// asserts the cancellation contract.
type cancelTopologyScenario struct {
	topo Topology
}

func (s cancelTopologyScenario) run(t *testing.T) {
	h := newCancelHarness(t, s.topo)
	h.runAndAssert(t)
}

// cancelEventLog records runtime events with a mutex so assertions can read
// them after the runtime has finished.
type cancelEventLog struct {
	mu     sync.Mutex
	events []Event
	done   chan struct{}
}

func (l *cancelEventLog) collect(rt *Runtime) {
	defer close(l.done)
	for ev := range rt.Events() {
		l.mu.Lock()
		l.events = append(l.events, ev)
		l.mu.Unlock()
	}
}

// cancelHarness bundles the runtime, its start signal and recorded events for
// one topology-wide cancellation scenario.
type cancelHarness struct {
	rt        *Runtime
	startedCh chan struct{}
	log       *cancelEventLog
	done      chan error
}

func newCancelHarness(t *testing.T, topo Topology) *cancelHarness {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
			"reviewer":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 8},
		Defaults: config.OrchestratorDefaultsConfig{Topology: string(topo)},
	}
	var startedOnce sync.Once
	startedCh := make(chan struct{})
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(ctx context.Context, _ string) error {
			startedOnce.Do(func() { close(startedCh) })
			<-ctx.Done()
			return ctx.Err()
		}
		return h, nil
	})
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	log := &cancelEventLog{done: make(chan struct{})}
	go log.collect(rt)
	return &cancelHarness{rt: rt, startedCh: startedCh, log: log, done: make(chan error, 1)}
}

func (h *cancelHarness) runAndAssert(t *testing.T) {
	h.runAndCancel(t)
	h.assertOutcomes(t)
}

func (h *cancelHarness) runAsync() {
	h.done <- h.rt.Run(context.Background(), "objective")
}

func (h *cancelHarness) runAndCancel(t *testing.T) {
	t.Helper()
	go h.runAsync()
	waitSignal(t, h.startedCh, "no agent started")
	time.Sleep(20 * time.Millisecond)
	h.rt.Cancel()
	assertRunReturnedPromptly(t, h.done)
	waitSignal(t, h.log.done, "event bus did not close after Run finished")
}

// waitSignal waits for ch, failing the test with msg after a 2s timeout.
func waitSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

// assertRunReturnedPromptly waits for Run to return and checks the result is a
// cancellation, never a crash.
func assertRunReturnedPromptly(t *testing.T, done chan error) {
	t.Helper()
	select {
	case runErr := <-done:
		if runErr != nil && !errors.Is(runErr, context.Canceled) {
			t.Fatalf("Run returned non-cancellation error on cancel: %v", runErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return promptly after Cancel()")
	}
}

func (h *cancelHarness) assertOutcomes(t *testing.T) {
	t.Helper()
	h.log.mu.Lock()
	defer h.log.mu.Unlock()
	sawRunCancelled, sawAgentCancelled := assertCancelEventOutcomes(t, h.log.events)
	if !sawRunCancelled {
		t.Fatal("EventRunFinished missing cancelled:true")
	}
	if !sawAgentCancelled {
		t.Fatal("no EventAgentFinished reported outcome=cancelled")
	}
	for _, role := range []string{"orchestrator", "executor", "reviewer"} {
		if msg := h.rt.MessageFor(role); strings.Contains(msg, "DELEGATION FAILED") {
			t.Errorf("role %s recorded DELEGATION FAILED on user cancellation: %q", role, msg)
		}
	}
}

// assertAgentFinishedEvent checks one agent finish event and reports whether it
// carried the cancelled outcome.
func assertAgentFinishedEvent(t *testing.T, payload map[string]any) bool {
	t.Helper()
	outcome, _ := payload["outcome"].(string)
	if outcome == "crashed" {
		t.Errorf("cancelled agent reported crashed outcome: %+v", payload)
	}
	return outcome == "cancelled"
}

// assertRunFinishedEvent checks one run finish event and reports whether it
// carried cancelled:true.
func assertRunFinishedEvent(t *testing.T, payload map[string]any) bool {
	t.Helper()
	if okFlag, _ := payload["ok"].(bool); okFlag {
		t.Error("EventRunFinished ok=true on cancelled run")
	}
	c, _ := payload["cancelled"].(bool)
	return c
}

func assertCancelEventOutcomes(t *testing.T, events []Event) (sawRunCancelled, sawAgentCancelled bool) {
	t.Helper()
	for _, ev := range events {
		switch ev.Type {
		case EventAgentFinished:
			if assertAgentFinishedEvent(t, ev.Payload) {
				sawAgentCancelled = true
			}
		case EventRunFinished:
			if assertRunFinishedEvent(t, ev.Payload) {
				sawRunCancelled = true
			}
		}
	}
	return sawRunCancelled, sawAgentCancelled
}

// TestRuntimeCancel_WhileHubWaitsForDelegationsUnblocksHub verifies the hub loop
// does not stay stuck in WaitForDelegations when a delegation ignores ctx and
// outlives run cancellation.
func TestRuntimeCancel_WhileHubWaitsForDelegationsUnblocksHub(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	stubbornStarted := make(chan struct{})
	stubbornRelease := make(chan struct{})
	defer close(stubbornRelease)

	var rt *Runtime
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = func(ctx context.Context, _ string) error {
				close(stubbornStarted)
				<-stubbornRelease // ignores ctx deliberately
				return ctx.Err()
			}
			return h, nil
		}
		calls := 0
		h.Run = func(ctx context.Context, _ string) error {
			calls++
			if calls == 1 {
				_, err := rt.DelegateAsync(ctx, "executor", "work", AcquireOptions{})
				return err
			}
			return nil
		}
		return h, nil
	})
	var err error
	rt, err = NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	_ = rt // used inside factory closure

	go func() { _ = rt.Run(context.Background(), "objective") }()
	select {
	case <-stubbornStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("stubborn delegation never started")
	}
	// Let hub loop reach WaitForDelegationsContext.
	time.Sleep(30 * time.Millisecond)
	rt.Cancel()
	select {
	case <-rt.Done():
	case <-time.After(1 * time.Second):
		t.Fatal("hub loop stayed blocked in WaitForDelegations after Cancel()")
	}
}
