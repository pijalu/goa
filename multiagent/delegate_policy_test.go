// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func TestDelegateToolDelegationAllowedFuncBlocksBeforePoolLockAndRun(t *testing.T) {
	var calls atomic.Int32
	setRoleReviewMock(func(context.Context, provider.Model, []provider.Message) string {
		calls.Add(1)
		return "worker result"
	})
	defer setRoleReviewMock(nil)

	pool := NewAgentPool(testModel("m"), provider.StreamOptions{}, nil)
	pool.ModelFactory = func(name string) (provider.Model, error) {
		m := testModel(name)
		m.Api = roleReviewMockAPI
		return m, nil
	}
	pool.SetConfig("helper", AgentConfig{ModelName: "m"})
	orch := NewForegroundOrchestrator(pool)
	dt := &DelegateTool{Pool: pool, Orchestrator: orch, Enabled: true}
	dt.SetRoleNamesFunc(func() []string { return []string{"helper"} })

	dt.SetDelegationAllowedFunc(func(role string) (bool, string) {
		return false, "delegation is disabled by active team 't1' (delegation: off)"
	})
	if _, err := dt.Execute(`{"agent":"helper","task":"do x"}`); err == nil || !strings.Contains(err.Error(), "delegation is disabled by active team 't1' (delegation: off)") {
		t.Fatalf("expected policy denial error, got %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("denied delegation executed worker model %d times", calls.Load())
	}

	// Clearing hook restores default allow behavior.
	dt.SetDelegationAllowedFunc(nil)
	if _, err := dt.Execute(`{"agent":"helper","task":"do x"}`); err != nil {
		t.Fatalf("Execute after clearing policy hook: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("allowed delegation ran worker %d times, want 1", calls.Load())
	}
}
