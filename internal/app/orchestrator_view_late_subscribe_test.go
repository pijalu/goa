// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
)

// lateSubscribeCleanup releases/cancels the runtime and stops drainOrchView
// before engine.Stop and TempDir removal.
func lateSubscribeCleanup(app *App, drainDone chan struct{}, b *steerFilmRuntimeBuilder, rt *orchestrator.Runtime) {
	close(drainDone)
	b.release()
	rt.Cancel()
	select {
	case <-rt.Done():
	case <-time.After(3 * time.Second):
	}
	app.stopOrchSessionPersister()
}

func runLateSubscribeRuntime(rt *orchestrator.Runtime) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = rt.Run(ctx, "late subscribe objective")
}

// TestOrchestratorViewLateSubscriptionRestoresSteerViewAndPrompt reproduces the
// forwarder race where rt.Run fans out run_started and agent_started before the
// view forwarder subscribes, so drainOrchView subscribes after both events.
func TestOrchestratorViewLateSubscriptionRestoresSteerViewAndPrompt(t *testing.T) {
	t.Setenv("GOA_HOME", t.TempDir())
	sc, _ := newScenarioWithScriptedInput(t, 153, 45)
	subs := sc.app.subs
	subs.agentStreams = newAgentStreamRegistry()
	subs.cfg.ActiveProvider = "p1"
	subs.cfg.ActiveModel = "m1"
	subs.cfg.Providers = []config.ProviderConfig{{ID: "p1"}}
	subs.cfg.Models = []config.ModelConfig{{ID: "m1", ProviderID: "p1", Model: "wire-m1"}}

	modelID := "mock-model"
	b := newSteerFilmRuntimeBuilder()
	b.prov.script(b.prov.model(modelID).ID,
		steeringProbeTurn{toolName: steeringProbeToolName, toolCallID: "tc-late", argsJSON: "{}"},
		steeringProbeTurn{text: "late plan answer"},
	)
	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: modelID, Provider: "mock"},
			"executor":     {Model: modelID, Provider: "mock"},
		},
	}
	rt, err := b.NewRuntime(oCfg, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	holder := orchestrator.NewActiveRuntime()
	holder.Set(rt)
	subs.orchActive = holder

	// Start command loop only — never setupEventHandlers — so no background
	// runOrchestratorViewForwarder competes with this deterministic drain.
	sc.engine.RunLoops()
	drainDone := make(chan struct{})
	t.Cleanup(func() { lateSubscribeCleanup(sc.app, drainDone, b, rt) })

	go runLateSubscribeRuntime(rt)
	select {
	case <-b.toolStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("coordinator never entered mock_probe_tool before late subscribe")
	}

	// run_started and agent_started have now already fanned out on rt. Attach
	// the view and start the forwarder drain exactly like the late path.
	sc.app.attachOrchView(rt)
	go sc.app.drainOrchView(drainDone, rt)

	h := &steerFilmHarness{sc: sc}
	h.waitState(t, "late-subscribed view active with steer prompt", predSteerPromptLive)

	var targets []string
	var streamOpen bool
	sc.engine.ApplySync(func() {
		v := subs.agentView
		if v != nil {
			targets = v.SteerTargets()
		}
		if subs.agentStreams != nil && len(targets) >= 2 {
			streamOpen = subs.agentStreams.get(targets[1]) != nil
		}
	})
	if len(targets) != 2 || targets[0] != "all" {
		t.Fatalf("SteerTargets after late subscribe = %v, want [all <orchestrator-id>]", targets)
	}
	if !streamOpen {
		t.Fatalf("agentStreamRegistry has no open stream state for coordinator %s", targets[1])
	}
}
