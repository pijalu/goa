// SPDX-License-Identifier: GPL-3.0-or-later

package orchestrator

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
)

func TestCanonicalResolvedConfig_NormalizesRoleCase(t *testing.T) {
	in := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"Orchestrator": {Model: "orch-m"},
			"Executor":     {Model: "exec-m"},
		},
	}
	out := CanonicalResolvedConfig(in)
	if _, ok := out.Roles["orchestrator"]; !ok {
		t.Fatalf("expected lowercase 'orchestrator' key, got %v", out.Roles)
	}
	if _, ok := out.Roles["executor"]; !ok {
		t.Fatalf("expected lowercase 'executor' key, got %v", out.Roles)
	}
}

func TestBoundedAgentPool_AcquireCaseInsensitiveRole(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"Orchestrator": {Model: "orch-m"},
			"Executor":     {Model: "exec-m"},
		},
		Pool: config.OrchestratorPoolConfig{MaxTotalAgents: 4},
	}
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		return NewAgentHandle("", role, model), nil
	})
	for _, reqRole := range []string{"Executor", "executor", "EXECUTOR"} {
		h, err := pool.Acquire(context.Background(), reqRole, AcquireOptions{})
		if err != nil {
			t.Fatalf("Acquire(%q): %v", reqRole, err)
		}
		if h.Role != "executor" || h.Model != "exec-m" {
			t.Fatalf("Acquire(%q) handle role=%q model=%q", reqRole, h.Role, h.Model)
		}
		pool.Release(h)
	}
}

// TestRuntime_HubWithCapitalizedRolesRunsHubLoop reproduces the exact user
// config (`Orchestrator` and `Executor` keys in templates.normal): before the
// fix, runHub saw no exact "orchestrator" key, fell back to fanout, and ran
// BOTH Orchestrator and Executor as independent fanout workers.
func TestRuntime_HubWithCapitalizedRolesRunsHubLoop(t *testing.T) {
	h := &hubCapRolesHarness{}
	cfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"Orchestrator": {Model: "orch-m"},
			"Executor":     {Model: "exec-m"},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 4},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}

	pool := NewBoundedAgentPool(cfg, h.agentFactory(t))
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	h.rt = rt
	h.assertHubLoop(t, rt)
}

type hubCapRolesHarness struct {
	orchTurns atomic.Int32
	execTurns atomic.Int32
	rt        *Runtime
}

func (h *hubCapRolesHarness) agentFactory(t *testing.T) func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
	return func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		return h.buildAgent(t, role, model), nil
	}
}

func (h *hubCapRolesHarness) buildAgent(t *testing.T, role, model string) *AgentHandle {
	handle := NewAgentHandle("", role, model)
	switch role {
	case "orchestrator":
		handle.Run = h.orchestratorTurn
	case "executor":
		handle.Run = h.executorTurn(handle)
	default:
		t.Errorf("unexpected factory role %q", role)
	}
	return handle
}

func (h *hubCapRolesHarness) orchestratorTurn(_ context.Context, prompt string) error {
	h.orchTurns.Add(1)
	if strings.Contains(prompt, "Specialist outputs:") {
		return nil
	}
	h.rt.SetLastAction(actionDelegate)
	// Kick off async delegation directly like the delegate tool does.
	if _, err := h.rt.DelegateAsync(context.Background(), "executor", "do work", AcquireOptions{}); err != nil {
		return err
	}
	h.rt.SetLastAction(actionDelegate)
	return nil
}

func (h *hubCapRolesHarness) executorTurn(handle *AgentHandle) TurnFunc {
	return func(_ context.Context, _ string) error {
		h.execTurns.Add(1)
		h.rt.RecordAgentMessage(handle, "executor finished task")
		return nil
	}
}

func (h *hubCapRolesHarness) assertHubLoop(t *testing.T, rt *Runtime) {
	t.Helper()
	roles := rt.managedRoles()
	if len(roles) != 1 || roles[0] != "executor" {
		t.Fatalf("managedRoles = %v, want [executor]", roles)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Run(ctx, "build feature"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if h.orchTurns.Load() != 2 || h.execTurns.Load() != 1 {
		t.Fatalf("expected hub loop (2 orchestrator turns, 1 executor turn), got orch=%d exec=%d", h.orchTurns.Load(), h.execTurns.Load())
	}
}

func TestDelegateFailureRecordedForOrchestrator(t *testing.T) {
	cfg := config.OrchestratorConfig{
		Roles:    map[string]config.OrchestratorRole{"executor": {Model: "m"}},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 2},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	pool := NewBoundedAgentPool(cfg, func(role, model string, _ AcquireOptions) (*AgentHandle, error) {
		h := NewAgentHandle("", role, model)
		h.Run = func(_ context.Context, _ string) error {
			return context.DeadlineExceeded
		}
		return h, nil
	})
	rt, err := NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	_, _ = rt.Delegate(context.Background(), "executor", "task")
	if got := rt.MessageFor("executor"); !strings.Contains(got, "context deadline exceeded") {
		t.Fatalf("expected failed delegation reason recorded for orchestrator visibility, got %q", got)
	}
}
