// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/tools"
)

func newLiveToggleNoPersistContext(t *testing.T, cfg *config.Config, initialNames ...string) (core.Context, *countingLiveConfigSaver, *tools.ToolRegistry) {
	t.Helper()
	am, reg := newSyncLiveAgentManager(t, cfg, probeToolsByName(initialNames...))
	saver := &countingLiveConfigSaver{}
	ctx := core.Context{
		Config:       cfg,
		AgentManager: am,
		ToolRegistry: reg,
		ConfigSaver:  saver,
		ToolFactory:  syncProbeToolFactory(),
	}
	return ctx, saver, reg
}

func probeToolsByName(names ...string) []agentic.Tool {
	out := make([]agentic.Tool, 0, len(names))
	for _, n := range names {
		out = append(out, &probeTool{name: n})
	}
	return out
}

func TestApplyToolToggleLiveDoesNotPersist(t *testing.T) {
	t.Run("enable and disable update live registry and agent without ConfigSaver writes", testApplyLiveToggleNeverPersists)
	t.Run("ApplyToolToggle still persists once via SaveProjectField then delegates live", testApplyToolTogglePersistsOnceThenLive)
	t.Run("request_review and delegate_to route through reconcile hook without persisting", testApplyLiveAgentDrivenHookNoPersist)
}

func testApplyLiveToggleNeverPersists(t *testing.T) {
	cfg := &config.Config{}
	ctx, saver, reg := newLiveToggleNoPersistContext(t, cfg)

	outcome, err := ApplyToolToggleLive(ctx, "verify", true)
	if err != nil {
		t.Fatalf("ApplyToolToggleLive(verify, true) error: %v", err)
	}
	if outcome != ToolToggleApplied {
		t.Errorf("enable outcome = %v, want ToolToggleApplied", outcome)
	}
	if !cfg.Tools.Enabled.Verify {
		t.Error("in-memory config flag not updated to true")
	}
	assertSyncToolState(t, reg, ctx.AgentManager, "verify", true)

	outcome, err = ApplyToolToggleLive(ctx, "verify", false)
	if err != nil {
		t.Fatalf("ApplyToolToggleLive(verify, false) error: %v", err)
	}
	if outcome != ToolToggleApplied {
		t.Errorf("disable outcome = %v, want ToolToggleApplied", outcome)
	}
	if cfg.Tools.Enabled.Verify {
		t.Error("in-memory config flag not updated to false")
	}
	assertSyncToolState(t, reg, ctx.AgentManager, "verify", false)

	if n := len(saver.snapshot()); n != 0 {
		t.Errorf("ApplyToolToggleLive wrote to ConfigSaver %d times: %+v (must never persist)", n, saver.snapshot())
	}
}

func testApplyToolTogglePersistsOnceThenLive(t *testing.T) {
	cfg := &config.Config{}
	ctx, saver, reg := newLiveToggleNoPersistContext(t, cfg)

	if _, err := ApplyToolToggle(ctx, "verify", true); err != nil {
		t.Fatalf("ApplyToolToggle(verify, true) error: %v", err)
	}
	assertSyncToolState(t, reg, ctx.AgentManager, "verify", true)
	assertSingleWriteSince(t, saver, 0, "SaveProjectField", []string{"tools", "enabled", "verify"}, true)
}

func testApplyLiveAgentDrivenHookNoPersist(t *testing.T) {
	cfg := &config.Config{}
	ctx, saver, _ := newLiveToggleNoPersistContext(t, cfg)
	var got []string
	ctx.ReconcileAgentDrivenToolsFunc = func(name string, enabled bool) {
		got = append(got, name)
		if _, ok := tools.FamilyMembers(name); !ok {
			t.Errorf("hook received unexpected name %q", name)
		}
	}
	if _, err := ApplyToolToggleLive(ctx, "request_review", true); err != nil {
		t.Fatalf("ApplyToolToggleLive(request_review, true) error: %v", err)
	}
	if len(got) != 1 || got[0] != "request_review" {
		t.Errorf("reconcile hook calls = %v, want [request_review]", got)
	}
	if n := len(saver.snapshot()); n != 0 {
		t.Errorf("ApplyToolToggleLive wrote to ConfigSaver %d times via reconcile path", n)
	}
}
