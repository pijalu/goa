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
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
)

type m12LaunchBinder struct {
	mu            sync.Mutex
	completeCalls int
	blockCalls    int
	completeFn    func(string) error
	blockFn       func(string) error
}

func (b *m12LaunchBinder) Create(string, int) (string, error) { return "g-launch", nil }
func (b *m12LaunchBinder) CreateWithName(string, string, int) (string, error) {
	return "g-launch", nil
}
func (b *m12LaunchBinder) RecordTokens(int) (bool, error) { return false, nil }

func (b *m12LaunchBinder) Complete(reason string) error {
	b.mu.Lock()
	b.completeCalls++
	b.mu.Unlock()
	if b.completeFn != nil {
		return b.completeFn(reason)
	}
	return nil
}

func (b *m12LaunchBinder) Block(reason string) error {
	b.mu.Lock()
	b.blockCalls++
	b.mu.Unlock()
	if b.blockFn != nil {
		return b.blockFn(reason)
	}
	return nil
}

func (b *m12LaunchBinder) Delete(string) error { return nil }

func (b *m12LaunchBinder) counts() (int, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.completeCalls, b.blockCalls
}

func buildM12LaunchRuntime(t *testing.T, run orchestrator.TurnFunc) (*orchestrator.Runtime, *orchestrator.BoundedAgentPool) {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"executor": {Model: "m"}},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 2},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = run
		return h, nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(rt.Stop)
	return rt, pool
}

func waitM12LaunchSignal(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal(msg)
	}
}

func waitM12ActiveCleared(t *testing.T, active *orchestrator.ActiveRuntime, rt *orchestrator.Runtime) {
	t.Helper()
	if active.Get() != rt {
		return
	}
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ticker.C:
			if active.Get() != rt {
				return
			}
		case <-timeout.C:
			t.Fatal("launch did not clear active runtime after run completion")
		}
	}
}

func TestOrchestrateCommand_LaunchPanicCleanup(t *testing.T) {
	t.Run("run_panic_closes_done_and_clears_active", testM12LaunchRunPanicClearsActive)
}

func testM12LaunchRunPanicClearsActive(t *testing.T) {
	// GoalBinder.Complete is called by finalizeGoal inside rt.Run AFTER topology
	// finishes and outside RunTurn — a panic here escapes rt.Run's body (not any
	// RunTurn recover), so launch's outer recover + Run's deferred closeDone are
	// both exercised for real.
	rt, pool := buildM12LaunchRuntime(t, func(context.Context, string) error { return nil })
	gb := &m12LaunchBinder{completeFn: func(string) error { panic("launch complete boom") }}
	rt.SetGoalBinder(gb)

	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	c := &OrchestrateCommand{Active: active, RootDir: t.TempDir()}
	ctx := core.Context{Config: &config.Config{Orchestrator: config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout"},
	}}}

	c.launch(ctx, rt, "objective")

	waitM12LaunchSignal(t, rt.Done(), "rt.Done() never closed after run panic (launch cleanup hung)")
	waitM12ActiveCleared(t, active, rt)
	if active.Get() != nil {
		t.Errorf("c.Active.Get() = %v after run panic, want nil", active.Get())
	}
	if comp, _ := gb.counts(); comp != 1 {
		t.Errorf("goal Complete calls = %d, want 1", comp)
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
}

func TestOrchestrateCommand_LaunchNormalAndReplacementSemantics(t *testing.T) {
	t.Run("normal_run_clears_active", testM12LaunchNormalClearsActive)
	t.Run("clear_does_not_wipe_replacement_runtime", testM12LaunchKeepsReplacement)
}

func testM12LaunchNormalClearsActive(t *testing.T) {
	rt, pool := buildM12LaunchRuntime(t, func(context.Context, string) error { return nil })
	gb := &m12LaunchBinder{}
	rt.SetGoalBinder(gb)

	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	c := &OrchestrateCommand{Active: active, RootDir: t.TempDir()}
	c.launch(core.Context{}, rt, "objective")

	waitM12LaunchSignal(t, rt.Done(), "rt.Done() not closed after normal run")
	waitM12ActiveCleared(t, active, rt)
	if active.Get() != nil {
		t.Errorf("c.Active.Get() = %v, want nil", active.Get())
	}
	if comp, _ := gb.counts(); comp != 1 {
		t.Errorf("goal Complete calls = %d, want 1", comp)
	}
	if total, _ := pool.Counts(); total != 0 {
		t.Errorf("pool total = %d, want 0", total)
	}
}

func testM12LaunchKeepsReplacement(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	rt, _ := buildM12LaunchRuntime(t, func(context.Context, string) error {
		close(started)
		<-release
		return nil
	})
	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	c := &OrchestrateCommand{Active: active, RootDir: t.TempDir()}
	c.launch(core.Context{}, rt, "objective")

	waitM12LaunchSignal(t, started, "agent did not start")
	replacement, _ := buildM12LaunchRuntime(t, func(context.Context, string) error { return nil })
	active.Set(replacement)
	close(release)

	waitM12LaunchSignal(t, rt.Done(), "rt.Done() not closed")
	if active.Get() != replacement {
		t.Errorf("Active.Clear(oldRt) wiped replacement runtime: got %v, want %v", active.Get(), replacement)
	}
}
