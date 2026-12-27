// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/webui/chat"
	orchpanel "github.com/pijalu/goa/tui/orchestrator"
	"github.com/stretchr/testify/require"
)

func steerTargetNames(targets []chat.AgentInfo) []string {
	names := make([]string, 0, len(targets))
	for _, tg := range targets {
		names = append(names, tg.Name)
	}
	return names
}

// steerTargetsTap builds a seeded chatTap over a real command loop so the
// steering-target seed and mirror ops are exercised end to end.
func steerTargetsTap(t *testing.T, sessionID string) (*App, *chat.Projector, *chatTap) {
	t.Helper()
	dir := t.TempDir()
	subs := testSubsystems()
	subs.projectDir = dir
	am, store, _ := newChatTestAgentManager(t, dir)
	subs.agentMgr = am
	subs.sessionStore = store
	store.StartSessionWithID(sessionID)
	subs.registry = core.NewCommandRegistry()

	app := &App{subs: subs}
	proj := chat.NewProjector(newChatFixedClock())
	tap := newChatTap(app, chatSyncRunner{}, proj, newChatFixedClock())
	t.Cleanup(tap.close)
	app.chatTap = tap
	seedNoTicker(t, tap)
	return app, proj, tap
}

// attachLiveOrchestration installs a running runtime plus an attached,
// unfinished agent view carrying an orchestrator and an executor agent.
func attachLiveOrchestration(t *testing.T, subs *subsystems) (*orchestrator.Runtime, *orchestrator.AgentHandle, *orchestrator.AgentHandle) {
	t.Helper()
	rt, pool := newSteerSubmitRuntime(t)
	orchH := mustAcquireSteerHandle(t, pool, "orchestrator")
	execH := mustAcquireSteerHandle(t, pool, "executor")
	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	subs.orchActive = active
	subs.agentView = newSteerViewWithAgents(orchH, execH)
	return rt, orchH, execH
}

// TestSteerTargetsSeedCarriesOrchestrationTargets asserts the chat seed lists
// "main" alone without a run, and the run's real orchestration targets while it
// is live, dropping them again once the run is no longer steerable.
func TestSteerTargetsSeedCarriesOrchestrationTargets(t *testing.T) {
	app, proj, tap := steerTargetsTap(t, "tap-steer-targets-s1")

	require.Equal(t, []string{"main"}, steerTargetNames(proj.Snapshot().SteerTargets),
		"no orchestration run: only the main target")

	rt, orchH, execH := attachLiveOrchestration(t, app.subs)
	want := []string{"main", "all", orchH.ID, execH.ID}
	require.True(t, orchRuntimeRunning(rt), "attached runtime must report running")

	// The live mirror op must reach the projector on the next flush.
	tap.flushOnLoop()
	require.Equal(t, want, steerTargetNames(proj.Snapshot().SteerTargets))

	// The rotation seed recomputes the same targets independently of the mirror.
	seed := tap.rotationSeedOnLoop()
	require.Equal(t, want, steerTargetNames(seed.SteerTargets))
	require.Equal(t, "orchestrator", seed.SteerTargets[2].Role)
	require.Equal(t, "executor", seed.SteerTargets[3].Role)

	// A finished run keeps its view attached but can no longer be steered.
	app.subs.orchActive = orchestrator.NewActiveRuntime()
	app.subs.orchActive.Set(newFinishedTestRuntime(t))
	tap.flushOnLoop()
	require.Equal(t, []string{"main"}, steerTargetNames(proj.Snapshot().SteerTargets))
}

// TestSteerTargetsSeedIgnoresFinishedView asserts a run whose view finished
// contributes no orchestration targets even while a runtime holder is set.
func TestSteerTargetsSeedIgnoresFinishedView(t *testing.T) {
	app, _, tap := steerTargetsTap(t, "tap-steer-targets-s2")
	attachLiveOrchestration(t, app.subs)
	app.subs.agentView.ApplyEvent(orchpanel.AgentViewEvent{Kind: orchpanel.EvSourceFinished, Status: "ok"})

	seed := tap.rotationSeedOnLoop()
	require.Equal(t, []string{"main"}, steerTargetNames(seed.SteerTargets))
}
