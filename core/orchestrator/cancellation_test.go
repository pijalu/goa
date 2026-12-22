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
		t.Run(string(topo), func(t *testing.T) {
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

			var mu sync.Mutex
			var events []Event
			eventsDone := make(chan struct{})
			go func() {
				defer close(eventsDone)
				for ev := range rt.Events() {
					mu.Lock()
					events = append(events, ev)
					mu.Unlock()
				}
			}()

			done := make(chan error, 1)
			go func() { done <- rt.Run(context.Background(), "objective") }()

			select {
			case <-startedCh:
			case <-time.After(2 * time.Second):
				t.Fatal("no agent started")
			}
			time.Sleep(20 * time.Millisecond)
			rt.Cancel()

			select {
			case runErr := <-done:
				if runErr != nil && !errors.Is(runErr, context.Canceled) {
					t.Fatalf("Run returned non-cancellation error on cancel: %v", runErr)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("Run did not return promptly after Cancel()")
			}
			select {
			case <-eventsDone:
			case <-time.After(2 * time.Second):
				t.Fatal("event bus did not close after Run finished")
			}

			mu.Lock()
			defer mu.Unlock()
			sawRunCancelled := false
			sawAgentCancelled := false
			for _, ev := range events {
				switch ev.Type {
				case EventAgentFinished:
					outcome, _ := ev.Payload["outcome"].(string)
					if outcome == "crashed" {
						t.Errorf("cancelled agent reported crashed outcome: %+v", ev.Payload)
					}
					if outcome == "cancelled" {
						sawAgentCancelled = true
					}
				case EventRunFinished:
					if okFlag, _ := ev.Payload["ok"].(bool); okFlag {
						t.Error("EventRunFinished ok=true on cancelled run")
					}
					if c, _ := ev.Payload["cancelled"].(bool); c {
						sawRunCancelled = true
					}
				}
			}
			if !sawRunCancelled {
				t.Fatal("EventRunFinished missing cancelled:true")
			}
			if !sawAgentCancelled {
				t.Fatal("no EventAgentFinished reported outcome=cancelled")
			}
			for _, role := range []string{"orchestrator", "executor", "reviewer"} {
				if msg := rt.MessageFor(role); strings.Contains(msg, "DELEGATION FAILED") {
					t.Errorf("role %s recorded DELEGATION FAILED on user cancellation: %q", role, msg)
				}
			}
		})
	}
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
