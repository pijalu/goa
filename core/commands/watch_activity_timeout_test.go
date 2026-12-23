// SPDX-License-Identifier: GPL-3.0-or-later

package commands

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/orchestrator"
)

// runtimeSubCount reads the registered subscriber count under subsMu (race-free
// while watchActivity concurrently unsubscribes).
func runtimeSubCount(rt *orchestrator.Runtime) int {
	return rt.SubscriberCount()
}

func newWatchActivityRuntime(t *testing.T) *orchestrator.Runtime {
	t.Helper()
	cfg := config.OrchestratorConfig{Roles: map[string]config.OrchestratorRole{"coder": {Model: "m"}}}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		return orchestrator.NewAgentHandle("coder-1", role, model), nil
	})
	rt, err := orchestrator.NewRuntime(cfg, pool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(rt.Stop)
	return rt
}

func testWatchActivityUnsubscribesOnStallExit(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	ctx, cancel := runContextWithActivityTimeout(rt, 40*time.Millisecond, 5*time.Second)
	defer cancel()

	if got := runtimeSubCount(rt); got != 1 {
		t.Fatalf("initial runtime subscribers = %d, want 1 (activity watcher)", got)
	}
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("activity watcher did not cancel context on inactivity")
	}
	// watchActivity must unsubscribe BEFORE cancelling ctx (LIFO defer order) so
	// observing ctx.Done() implies the subscription is already removed.
	if got := runtimeSubCount(rt); got != 0 {
		t.Errorf("runtime subscribers after watchActivity exit = %d, want 0 (leaked subscription)", got)
	}
}

func testWatchActivityHonorsMaxTimeoutUnderFlood(t *testing.T) {
	rt := newWatchActivityRuntime(t)
	ctx, cancel := runContextWithActivityTimeout(rt, 5*time.Second, 50*time.Millisecond)
	defer cancel()

	floodDone := make(chan struct{})
	stopFlood := make(chan struct{})
	go func() {
		defer close(floodDone)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		h := &orchestrator.AgentHandle{ID: "coder-1", Role: "coder"}
		for {
			select {
			case <-stopFlood:
				return
			case <-tick.C:
				rt.RecordAgentToolCall(h, "bash", "{}", "c", true)
			}
		}
	}()
	defer func() {
		close(stopFlood)
		<-floodDone
	}()

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("absolute maxTimeout was not enforced during continuous activity")
	}
}

func TestRunContextWithActivityTimeout_SubscriptionCleanup(t *testing.T) {
	t.Run("unsubscribes_on_inactivity_exit", testWatchActivityUnsubscribesOnStallExit)
	t.Run("max_timeout_enforced_under_event_flood", testWatchActivityHonorsMaxTimeoutUnderFlood)
}

func testLaunchActivityWatcherUnsubscribesAfterCompletion(t *testing.T) {
	rt, _ := buildM12LaunchRuntime(t, func(context.Context, string) error { return nil })
	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	c := &OrchestrateCommand{Active: active, RootDir: t.TempDir()}

	c.launch(core.Context{}, rt, "objective")
	waitM12LaunchSignal(t, rt.Done(), "rt.Done() not closed")
	waitM12ActiveCleared(t, active, rt)

	waitNoSubscribers(t, rt)
}

func testLaunchActivityWatcherUnsubscribesAfterCancel(t *testing.T) {
	started := make(chan struct{})
	rt, _ := buildM12LaunchRuntime(t, func(ctx context.Context, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	active := orchestrator.NewActiveRuntime()
	active.Set(rt)
	cfg := &config.Config{Orchestrator: config.OrchestratorConfig{
		Defaults: config.OrchestratorDefaultsConfig{Topology: "fanout", ActivityTimeout: "60ms"},
	}}
	c := &OrchestrateCommand{Active: active, RootDir: t.TempDir()}

	c.launch(core.Context{Config: cfg}, rt, "objective")
	waitM12LaunchSignal(t, started, "agent did not start")
	waitM12LaunchSignal(t, rt.Done(), "activity timeout did not cancel and finish run")
	waitM12ActiveCleared(t, active, rt)
	waitNoSubscribers(t, rt)
}

func waitNoSubscribers(t *testing.T, rt *orchestrator.Runtime) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	timeout := time.NewTimer(500 * time.Millisecond)
	defer timeout.Stop()
	for runtimeSubCount(rt) != 0 {
		select {
		case <-tick.C:
		case <-timeout.C:
			t.Fatalf("runtime subscribers still %d after launch activity watcher exit, want 0 (unsubscribed)", runtimeSubCount(rt))
		}
	}
}

func TestLaunch_WatchActivityLifecycle(t *testing.T) {
	t.Run("unsubscribes_after_normal_completion", testLaunchActivityWatcherUnsubscribesAfterCompletion)
	t.Run("unsubscribes_after_activity_timeout_cancel", testLaunchActivityWatcherUnsubscribesAfterCancel)
}
