// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package orchestrator

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

// TestRuntimeHubCancelDrainsDelegateFinish pins that cancelling a hub run
// with an in-flight async DelegateAsync specialist drains its terminal
// agent_stats + agent_finished(outcome:"cancelled") BEFORE run_finished and
// before bus/sink close — on both the live bus and the durable events.jsonl.
func TestRuntimeHubCancelDrainsDelegateFinish(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	started := make(chan struct{})
	var rt *Runtime
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = func(ctx context.Context, _ string) error {
				h.Stats.AddUsage(60, 15, 0, 0)
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}
			return h, nil
		}
		calls := 0
		h.Run = func(ctx context.Context, _ string) error {
			calls++
			if calls == 1 {
				_, err := rt.DelegateAsync(ctx, "executor", "review docs", AcquireOptions{})
				return err
			}
			<-ctx.Done()
			return ctx.Err()
		}
		return h, nil
	})
	root := t.TempDir()
	store := NewFileEventStore(root, "run-cancel-drain")
	var err error
	rt, err = NewRuntime(cfg, pool, store, root)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { rt.Cancel(); rt.Stop() })

	sub := rt.Subscribe()
	go func() { _ = rt.Run(context.Background(), "review docs") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("executor never started")
	}
	rt.Cancel()
	select {
	case <-rt.Done():
	case <-time.After(time.Second):
		t.Fatal("rt.Done() did not close within 1s after Cancel")
	}

	live := drainBufferedEvents(sub)
	persisted, err := store.Replay()
	if err != nil {
		t.Fatalf("store.Replay: %v", err)
	}
	assertExecCancelledBeforeRunFinished(t, "live bus", live)
	assertExecCancelledBeforeRunFinished(t, "durable events.jsonl", persisted)

	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool still holds %d handles after cancel drain, want 0", total)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := rt.WaitForDelegationsContext(ctx); err != nil {
		t.Errorf("pending delegations not untracked after cancel drain: %v", err)
	}
}

func drainBufferedEvents(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

type cancelOrderScan struct {
	execFinIdx       int
	runFinIdx        int
	execNonZeroStats bool
}

func (s *cancelOrderScan) addEvent(i int, ev Event) {
	if ev.Type == EventAgentStats && ev.Role == "executor" {
		s.addExecTokens(ev)
	}
	if s.execFinIdx < 0 && cancelDrainExecCancelled(ev) {
		s.execFinIdx = i
	}
	if s.runFinIdx < 0 && cancelDrainRunCancelled(ev) {
		s.runFinIdx = i
	}
}

func (s *cancelOrderScan) addExecTokens(ev Event) {
	inTok := eventPayloadInt(ev.Payload["tokens_in"])
	outTok := eventPayloadInt(ev.Payload["tokens_out"])
	if inTok+outTok > 0 {
		s.execNonZeroStats = true
	}
}

func cancelDrainExecCancelled(ev Event) bool {
	if ev.Type != EventAgentFinished || ev.Role != "executor" {
		return false
	}
	outcome, _ := ev.Payload["outcome"].(string)
	return outcome == "cancelled"
}

func cancelDrainRunCancelled(ev Event) bool {
	if ev.Type != EventRunFinished {
		return false
	}
	c, _ := ev.Payload["cancelled"].(bool)
	return c
}

func assertExecCancelledBeforeRunFinished(t *testing.T, label string, evs []Event) {
	t.Helper()
	s := cancelOrderScan{execFinIdx: -1, runFinIdx: -1}
	for i, ev := range evs {
		s.addEvent(i, ev)
	}
	if s.execFinIdx < 0 || s.runFinIdx < 0 || s.execFinIdx > s.runFinIdx {
		t.Errorf("%s: executor cancelled agent_finished idx=%d run_finished idx=%d (want both present, executor before run_finished)", label, s.execFinIdx, s.runFinIdx)
	}
	if !s.execNonZeroStats {
		t.Errorf("%s: missing non-zero executor agent_stats before finish", label)
	}
}

func eventPayloadInt(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case float64:
		return int(n)
	default:
		return 0
	}
}

// TestRuntimeHubCancelDrainBoundedOnStubborn pins that a specialist which
// ignores ctx cannot keep Esc / rt.Done() blocked past the drain grace bound.
func TestRuntimeHubCancelDrainBoundedOnStubborn(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var rt *Runtime
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		if role == "executor" {
			h.Run = func(ctx context.Context, _ string) error {
				close(started)
				<-release // deliberately ignores ctx
				return ctx.Err()
			}
			return h, nil
		}
		h.Run = func(ctx context.Context, _ string) error {
			_, err := rt.DelegateAsync(ctx, "executor", "stubborn", AcquireOptions{})
			return err
		}
		return h, nil
	})
	var err error
	rt, err = NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { close(release); rt.Cancel(); rt.Stop() })

	go func() { _ = rt.Run(context.Background(), "objective") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("stubborn executor never started")
	}
	start := time.Now()
	rt.Cancel()
	select {
	case <-rt.Done():
	case <-time.After(time.Second):
		t.Fatal("stubborn specialist kept rt.Done() blocked >1s after Cancel")
	}
	if elapsed := time.Since(start); elapsed >= time.Second {
		t.Fatalf("rt.Done() took %v (>=1s) with stubborn specialist", elapsed)
	}
}
