// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime/pprof"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/prompts"
)

// teamReloadSwitchDoc mirrors the PTY seed: crew has no reviewers (review off,
// agent-driven stays false at startup) and qa-pair sets review: agent (flips
// session agent-driven false -> true during Activate).
func teamReloadSwitchDoc() map[string]any {
	return map[string]any{
		"active_provider": "prov-a",
		"active_model":    "m-a1",
		"providers": []any{
			map[string]any{"id": "prov-a", "endpoint": "https://example.com/a"},
			map[string]any{"id": "prov-b", "endpoint": "https://example.com/b"},
		},
		"models": []any{
			map[string]any{"id": "m-a1", "provider_id": "prov-a", "model": "wire-a1"},
			map[string]any{"id": "m-a2", "provider_id": "prov-a", "model": "wire-a2"},
			map[string]any{"id": "m-b1", "provider_id": "prov-b", "model": "wire-b1"},
		},
		"teams": map[string]any{
			"active": "crew",
			"definitions": map[string]any{
				"crew": map[string]any{
					"members": map[string]any{
						"lead": map[string]any{"model": "m-a1", "role": "main"},
						"dev":  map[string]any{"model": "m-a1", "role": "worker", "thinking_level": "low"},
					},
				},
				"qa-pair": map[string]any{
					"review":    "agent",
					"main":      map[string]any{"model": "m-b1", "provider": "prov-b", "thinking_level": "medium", "role": "main"},
					"companion": map[string]any{"model": "m-a1", "provider": "prov-a", "thinking_level": "low", "role": "reviewer"},
				},
			},
		},
	}
}

// wireReloadSwitchProductionTeamRuntime installs the production agent-driven
// reconciler, singleton delegate_to/request_review tools, mode registry, and
// team change callback that assembleSubsystems wires in the real TUI app.
func wireReloadSwitchProductionTeamRuntime(t *testing.T, r *liveConfigTestRig) {
	t.Helper()
	modeReg := core.NewModeRegistry(prompts.NewRegistry(prompts.EmbeddedFS()))
	r.s.modeRegistry = modeReg
	r.am.SetModeRegistry(modeReg)
	ensureAgentDrivenSingletons(r.s)
	if r.s.agentDrivenRec == nil || r.s.delegateTool == nil || r.s.requestReviewTool == nil {
		t.Fatalf("agent-driven singletons not initialized")
	}
	installAgentDrivenReconciler(r.s, r.s.agentDrivenRec)
	r.am.SetAgentDrivenChangeCallback(r.s.agentDrivenRec.onAgentDrivenChanged)
	r.s.teamManager = newTeamManager(r.s.liveConfig(), r.pm, r.am, r.pool, r.pool.Orchestrator(), modeReg, nil,
		func(_ *teamSessionController, rc *teamReviewController) {
			rc.requestReviewTool = r.s.requestReviewTool
			rc.teamDefFn = func() (config.TeamDefinition, bool) {
				return r.s.teamManager.EffectiveDefinition()
			}
		})
	r.s.teamManager.SetChangeCallback(func(_, _ string) {
		refreshAgentDrivenToolSurfaces(r.s)
	})
	r.s.wireLiveConfigProviders()
}

func seedTeamReloadSwitchHome(t *testing.T, r *liveConfigTestRig) {
	t.Helper()
	writeLiveTestYAML(t, filepath.Join(r.homeDir, ".goa", "config.yaml"), teamReloadSwitchDoc())
	fresh, rep, err := r.cl.LoadWithReport()
	if err != nil {
		t.Fatalf("LoadWithReport initial: %v", err)
	}
	if rep.FallbackErr != nil || rep.UsedDefaults || len(rep.Dropped) > 0 {
		t.Fatalf("initial cascade not clean: fallback=%v dropped=%v usedDefaults=%v", rep.FallbackErr, rep.Dropped, rep.UsedDefaults)
	}
	r.s.publishConfigSnapshot(fresh.DeepCopy())
	if err := r.s.runOnCommandLoop(func() error {
		r.s.applyStartupTeam()
		return nil
	}); err != nil {
		t.Fatalf("startup team on loop: %v", err)
	}
	if got := r.s.teamManager.Active(); got != "crew" {
		t.Fatalf("startup active team = %q, want crew", got)
	}
}

func dumpTeamHangStacks(t *testing.T, name string) {
	t.Helper()
	var buf bytes.Buffer
	if p := pprof.Lookup("goroutine"); p != nil {
		_ = p.WriteTo(&buf, 2)
	}
	out := filepath.Join(os.TempDir(), "mg6_team_hang_pprof_"+name+".txt")
	if err := os.WriteFile(out, buf.Bytes(), 0o644); err != nil {
		t.Logf("write stack dump failed: %v", err)
		return
	}
	t.Logf("goroutine stacks written to %s", out)
}

func runTeamSwitchOffLoopAndWait(t *testing.T, mode string, run func() error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("%s switch failed: %v", mode, err)
		}
	case <-time.After(3 * time.Second):
		dumpTeamHangStacks(t, mode)
		t.Fatalf("%s hung switching teams.active crew -> qa-pair (stacks dumped)", mode)
	}
}

func runTeamReloadSwitchCase(t *testing.T, mode string) {
	t.Helper()
	r := newLiveConfigTestRig(t)
	startRigTUICommandLoop(t, r.s)
	wireReloadSwitchProductionTeamRuntime(t, r)
	seedTeamReloadSwitchHome(t, r)

	localPath := filepath.Join(r.projDir, ".goa", "config.local.yaml")
	if err := atomicWriteYAMLDoc(localPath, map[string]any{"teams": map[string]any{"active": "qa-pair"}}); err != nil {
		t.Fatalf("write local teams.active: %v", err)
	}
	if mode == "watcher" {
		fresh, _, err := r.cl.LoadWithReport()
		if err != nil {
			t.Fatalf("fresh load failed: %v", err)
		}
		runTeamSwitchOffLoopAndWait(t, mode, func() error {
			return r.s.applyLiveConfigSnapshot(fresh, keepSessionSelection())
		})
	} else {
		runTeamSwitchOffLoopAndWait(t, mode, r.s.reloadConfigFromDisk)
	}
	if got := r.s.teamManager.Active(); got != "qa-pair" {
		t.Fatalf("active team after %s = %q, want qa-pair", mode, got)
	}
	loopDone := make(chan error, 1)
	go func() { loopDone <- r.s.runOnCommandLoop(func() error { return nil }) }()
	select {
	case err := <-loopDone:
		if err != nil {
			t.Fatalf("command loop unresponsive after switch: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("command loop still blocked after switch")
	}
}

func TestTeamActiveSwitchOnReloadDoesNotHang(t *testing.T) {
	for _, mode := range []string{"watcher", "reload_func"} {
		t.Run(mode, func(t *testing.T) { runTeamReloadSwitchCase(t, mode) })
	}
}
