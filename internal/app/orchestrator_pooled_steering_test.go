// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/multiagent"
)

func TestOrchestratorAdapter_PooledAgentSteeringSourceScopedPerTurn(t *testing.T) {
	t.Run("reused_pool_agent_binds_only_current_handle_and_unbinds_after_run", testPooledAgentRebindingFlow)
	t.Run("steering_source_unbound_on_run_error", testPooledAgentUnbindOnRunError)
}

func testPooledAgentRebindingFlow(t *testing.T) {
	prov := newSteeringProbeProvider()
	tool := newSteeringProbeTool(steeringProbeToolName)
	fx := newSteeringAdapterFixture(t, prov, tool)

	// Acquire executor1 through the factory's idle pool and run a first turn.
	maCfg := fx.fac.agentConfig("executor", fx.modelID)
	agent1 := mustAcquirePooledAgent(t, fx.fac, "executor", maCfg)
	h1 := fx.fac.newHandle("executor", fx.modelID, agent1, maCfg)
	h1.ID = "exec-pool-1"
	prov.script(fx.modelID, steeringProbeTurn{text: "h1 reply"})
	mustRunHandleTurn(t, h1, "h1 first task")

	// Steering pushed AFTER h1's turn sits in h1's own queue (late window).
	h1.Steer("h1 orphan queue text")

	// Return agent1 to the factory idle pool and acquire it again for h2.
	fx.fac.release("executor", agent1, maCfg)
	agent2 := mustAcquirePooledAgent(t, fx.fac, "executor", maCfg)
	if agent2 != agent1 {
		t.Fatalf("expected executor agent to be reused from pool (agent2=%p agent1=%p)", agent2, agent1)
	}
	h2 := fx.fac.newHandle("executor", fx.modelID, agent2, maCfg)
	h2.ID = "exec-pool-2"

	prov.script(fx.modelID,
		steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "call_h2_1", argsJSON: "{}"},
		steeringProbeTurn{text: "h2 reply"},
	)
	tool.setHook(func() { h2.Steer("h2 mid-turn steer") })
	mustRunHandleTurn(t, h2, "h2 second task")
	tool.setHook(nil)

	reqs := prov.requests()
	if len(reqs) != 3 {
		t.Fatalf("provider request count = %d, want 3 (h1 round, h2 round 1, h2 round 2)", len(reqs))
	}
	assertStrictPrefixMessages(t, reqs[0].messages, reqs[1].messages)
	assertStrictPrefixMessages(t, reqs[1].messages, reqs[2].messages)
	assertRequestTailHasSteering(t, reqs[2], "h2 mid-turn steer")
	assertDrainedHistorySteering(t, agent2.GetHistory(), "h2 mid-turn steer")
	assertCacheIdentityAppendOnly(t, reqs[1], reqs[2])

	// h1's leftover queue must never bleed into h2's turn, nor be drained by it.
	assertNoWireUserText(t, reqs, "h1 orphan queue text")
	if got := h1.DrainSteering(); !reflect.DeepEqual(got, []string{"h1 orphan queue text"}) {
		t.Errorf("h1 leftover steering = %v, want [h1 orphan queue text] (h2 must not touch h1 queue)", got)
	}

	// After h2.RunTurn returns, the source must be unbound: direct agent.Run
	// bypassing h2 must NOT drain h2's handle queue.
	h2.Steer("late after h2 run")
	prov.script(fx.modelID,
		steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "call_direct_1", argsJSON: "{}"},
		steeringProbeTurn{text: "direct run reply"},
	)
	mustRunAgentDirect(t, agent2, "direct agent run outside handle")

	reqs = prov.requests()
	if len(reqs) != 5 {
		t.Fatalf("provider request count after direct run = %d, want 5", len(reqs))
	}
	assertNoWireUserText(t, reqs[3:], "late after h2 run")
	for _, m := range agent2.GetHistory() {
		if m.Role == agentic.User && m.Content == "late after h2 run" {
			t.Fatalf("unbound handle steering %q leaked into direct agent.Run history", m.Content)
		}
	}
	if got := h2.DrainSteering(); !reflect.DeepEqual(got, []string{"late after h2 run"}) {
		t.Errorf("h2 steering after direct agent.Run = %v, want [late after h2 run] (source not unbound after Run)", got)
	}
}

func testPooledAgentUnbindOnRunError(t *testing.T) {
	prov := newSteeringProbeProvider()
	tool := newSteeringProbeTool(steeringProbeToolName)
	fx := newSteeringAdapterFixture(t, prov, tool)
	h, agent := fx.newObservedHandle(t, "executor", "exec-err")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prov.script(fx.modelID, steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "call_err_1", argsJSON: "{}"})
	tool.setHook(func() { cancel() })
	err := h.Run(ctx, "error turn")
	tool.setHook(nil)
	if err == nil {
		t.Fatal("h.Run with cancelled context returned nil error, want non-nil")
	}

	// Steering arriving after the failed Run must NOT be consumed by a later
	// direct agent.Run on the same pooled agent instance.
	h.Steer("post-error steer")
	prov.script(fx.modelID,
		steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "call_err_2", argsJSON: "{}"},
		steeringProbeTurn{text: "after error reply"},
	)
	mustRunAgentDirect(t, agent, "after error")

	reqs := prov.requests()
	if len(reqs) != 3 {
		t.Fatalf("provider request count = %d, want 3 (1 before cancel + 2 after)", len(reqs))
	}
	assertNoWireUserText(t, reqs, "post-error steer")
	for _, m := range agent.GetHistory() {
		if m.Role == agentic.User && m.Content == "post-error steer" {
			t.Fatalf("post-error steering %q leaked into agent history after failed Run", m.Content)
		}
	}
	if got := h.DrainSteering(); !reflect.DeepEqual(got, []string{"post-error steer"}) {
		t.Errorf("h steering after failed Run + direct run = %v, want [post-error steer]", got)
	}
}

func mustAcquirePooledAgent(t *testing.T, fac *runtimeAgentFactory, role string, maCfg multiagent.AgentConfig) *agentic.Agent {
	t.Helper()
	agent, err := fac.acquire(role, maCfg, false)
	if err != nil {
		t.Fatalf("acquire(%s): %v", role, err)
	}
	return agent
}

func mustRunHandleTurn(t *testing.T, h *orchestrator.AgentHandle, prompt string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.RunTurn(ctx, prompt); err != nil {
		t.Fatalf("RunTurn(%q): %v", prompt, err)
	}
}

func mustRunAgentDirect(t *testing.T, agent *agentic.Agent, prompt string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent.Run(ctx, prompt); err != nil {
		t.Fatalf("agent.Run(%q): %v", prompt, err)
	}
}

func assertNoWireUserText(t *testing.T, reqs []steeringProbeRequest, text string) {
	t.Helper()
	for i, r := range reqs {
		if n := countWireUserText(r.messages, text); n != 0 {
			t.Errorf("request[%d] contains %q in %d user message(s), want 0", i, text, n)
		}
	}
}
