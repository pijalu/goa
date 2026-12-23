// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/pijalu/goa/config"
)

func m12OrchSteerLen(r *Runtime) int {
	r.orchSteerMu.Lock()
	defer r.orchSteerMu.Unlock()
	return len(r.orchSteer)
}

func TestAgentHandle_ClearSteering(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"clears_pending_and_queue_remains_usable", testM12HandleClearSteering},
		{"nil_safe", testM12HandleClearSteeringNil},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func testM12HandleClearSteering(t *testing.T) {
	h := NewAgentHandle("coder-1", "coder", "m")
	h.Steer("one")
	h.Steer("two")
	h.ClearSteering()
	if got := h.Steering.Len(); got != 0 {
		t.Errorf("Steering.Len() after ClearSteering = %d, want 0", got)
	}
	if got := h.DrainSteering(); len(got) != 0 {
		t.Errorf("DrainSteering after ClearSteering = %v, want empty", got)
	}
	h.Steer("after")
	if got := h.DrainSteering(); len(got) != 1 || got[0] != "after" {
		t.Errorf("queue unusable after ClearSteering: %v", got)
	}
}

func testM12HandleClearSteeringNil(t *testing.T) {
	var nilH *AgentHandle
	nilH.ClearSteering()
	h := &AgentHandle{}
	h.ClearSteering()
}

func TestRuntime_ClearSteering(t *testing.T) {
	tests := []struct {
		name string
		fn   func(*testing.T)
	}{
		{"clears_live_handles_and_orch_steer", testM12RuntimeClearSteering},
		{"concurrent_steer_and_clear_race_clean", testM12RuntimeClearSteeringConcurrent},
	}
	for _, tc := range tests {
		t.Run(tc.name, tc.fn)
	}
}

func buildM12SteerRT(t *testing.T) (*Runtime, []*AgentHandle) {
	t.Helper()
	cfgRoles := map[string]config.OrchestratorRole{
		"orchestrator": {Model: "m"},
		"executor":     {Model: "m"},
	}
	cfg := config.OrchestratorConfig{
		Roles:    cfgRoles,
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		return NewAgentHandle("", role, model), nil
	})
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	ctx := context.Background()
	orch, err := pool.Acquire(ctx, "orchestrator", AcquireOptions{})
	if err != nil {
		t.Fatalf("Acquire orchestrator: %v", err)
	}
	exec, err := pool.Acquire(ctx, "executor", AcquireOptions{})
	if err != nil {
		pool.Release(orch)
		t.Fatalf("Acquire executor: %v", err)
	}
	handles := []*AgentHandle{orch, exec}
	t.Cleanup(func() {
		for _, h := range handles {
			pool.Release(h)
		}
	})
	return rt, handles
}

func assertM12SteeringEmpty(t *testing.T, rt *Runtime, handles []*AgentHandle) {
	t.Helper()
	if got := m12OrchSteerLen(rt); got != 0 {
		t.Errorf("len(r.orchSteer) = %d, want 0", got)
	}
	for _, h := range handles {
		if got := h.Steering.Len(); got != 0 {
			t.Errorf("handle %s Steering.Len() = %d, want 0", h.ID, got)
		}
	}
}

func testM12RuntimeClearSteering(t *testing.T) {
	rt, handles := buildM12SteerRT(t)
	rt.SteerOrchestrator("orch bubble 1")
	rt.SteerOrchestrator("orch bubble 2")
	rt.SteerAll("broadcast")
	handles[1].Steer("direct executor steer")

	if m12OrchSteerLen(rt) == 0 || handles[1].Steering.Len() == 0 {
		t.Fatal("precondition: steering queues should be non-empty before ClearSteering")
	}
	rt.ClearSteering()
	assertM12SteeringEmpty(t, rt, handles)

	// Clearing is non-destructive to subsequent steering.
	rt.SteerOrchestrator("fresh steer")
	if m12OrchSteerLen(rt) != 1 {
		t.Errorf("SteerOrchestrator after ClearSteering left len(orchSteer) = %d, want 1", m12OrchSteerLen(rt))
	}
	rt.ClearSteering()
	assertM12SteeringEmpty(t, rt, handles)
}

func testM12RuntimeClearSteeringConcurrent(t *testing.T) {
	rt, handles := buildM12SteerRT(t)
	stop := make(chan struct{})
	var writers sync.WaitGroup
	for w := 0; w < 6; w++ {
		id := w
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := 0; i < 50; i++ {
				rt.SteerOrchestrator(fmt.Sprintf("steer-%d-%d", id, i))
				handles[id%len(handles)].Steer(fmt.Sprintf("h-%d-%d", id, i))
				select {
				case <-stop:
					return
				default:
				}
			}
		}()
	}

	var clearers sync.WaitGroup
	for c := 0; c < 3; c++ {
		clearers.Add(1)
		go func() {
			defer clearers.Done()
			for i := 0; i < 20; i++ {
				rt.ClearSteering()
			}
		}()
	}
	clearers.Wait()
	close(stop)
	writers.Wait()

	// All producers stopped: a final ClearSteering must leave every queue empty.
	rt.ClearSteering()
	assertM12SteeringEmpty(t, rt, handles)
}
