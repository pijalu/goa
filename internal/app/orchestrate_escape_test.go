// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/tui"
)

type escapeProbeCompleter struct{}

func (escapeProbeCompleter) Complete(prefix string) []tui.Completion {
	return []tui.Completion{
		{Value: "/orchestrate", Display: "/orchestrate"},
		{Value: "/orchestrate:manage", Display: "/orchestrate:manage"},
	}
}

func startBlockingEscapeRun(t *testing.T, topology string) *orchestrator.Runtime {
	t.Helper()
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "m"},
			"executor":     {Model: "m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: topology},
	}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		h := orchestrator.NewAgentHandle("", role, model)
		h.Run = func(ctx context.Context, _ string) error {
			<-ctx.Done()
			return ctx.Err()
		}
		return h, nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	go func() { _ = rt.Run(context.Background(), "objective") }()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && len(rt.Snapshot()) == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	return rt
}

// TestOrchestrateEscapeStopsModels covers ESC and Cancel paths that stop
// orchestrator/swarm models across topologies and TUI states.
func TestOrchestrateEscapeStopsModels(t *testing.T) {
	t.Run("hub escape via TUI stops run", func(t *testing.T) {
		sc := newUIScenario(t, 100, 24)
		sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
		sc.editor.OnEscape = func() { sc.app.handleEscape() }
		rt := startBlockingEscapeRun(t, "hub")
		sc.app.subs.orchActive.Set(rt)

		sc.engine.SendKey("escape")
		select {
		case <-rt.Done():
		case <-time.After(1 * time.Second):
			t.Fatal("ESC via TUI did not stop hub run within 1s")
		}
	})

	t.Run("hub escape via TUI with completion popup open stops run", func(t *testing.T) {
		sc := newUIScenario(t, 100, 24)
		sc.app.subs.orchActive = orchestrator.NewActiveRuntime()
		sc.editor.OnEscape = func() { sc.app.handleEscape() }
		sc.editor.SetCompleter(escapeProbeCompleter{})
		sc.engine.SendKey("/")
		if !sc.editor.AutoCompActive() {
			t.Fatalf("setup: expected completion popup active after typing /")
		}
		rt := startBlockingEscapeRun(t, "hub")
		sc.app.subs.orchActive.Set(rt)

		sc.engine.SendKey("escape")
		select {
		case <-rt.Done():
		case <-time.After(1 * time.Second):
			t.Fatal("ESC with completion popup open did NOT stop hub run")
		}
		if sc.editor.AutoCompActive() {
			t.Fatal("completion popup should also close on ESC")
		}
	})

	t.Run("pipeline rt.Cancel stops in-flight agents", func(t *testing.T) {
		rt := startBlockingEscapeRun(t, "pipeline")
		rt.Cancel()
		select {
		case <-rt.Done():
		case <-time.After(500 * time.Millisecond):
			t.Fatal("rt.Cancel() did NOT stop pipeline in-flight run within 500ms")
		}
	})
}

// TestTranslateRunFinished_CancelledIsNotFailure pins cancelled run view state:
// finished without being marked failed.
func TestTranslateRunFinished_CancelledIsNotFailure(t *testing.T) {
	_, ok := translateRunFinished(orchestrator.Event{
		Type:    orchestrator.EventRunFinished,
		Payload: map[string]any{"ok": false, "cancelled": true},
	})
	if !ok {
		t.Fatal("translateRunFinished should handle EventRunFinished")
	}
	ne, _ := translateRunFinished(orchestrator.Event{
		Type:    orchestrator.EventRunFinished,
		Payload: map[string]any{"ok": false, "cancelled": true},
	})
	if ne.Status != "cancelled" {
		t.Fatalf("cancelled run status = %q, want cancelled", ne.Status)
	}
}
