// SPDX-License-Identifier: GPL-3.0-or-later

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/commands"
)

func assertPairMatchesLiveFlags(t *testing.T, subs *subsystems, wantRR, wantDT bool) {
	t.Helper()
	if subs.liveConfig().Tools.Enabled.RequestReview != wantRR {
		t.Errorf("liveConfig request_review flag = %v, want %v", subs.liveConfig().Tools.Enabled.RequestReview, wantRR)
	}
	if subs.liveConfig().Tools.Enabled.DelegateTo != wantDT {
		t.Errorf("liveConfig delegate_to flag = %v, want %v", subs.liveConfig().Tools.Enabled.DelegateTo, wantDT)
	}
	assertToolInRegistry(t, subs, "request_review", subs.requestReviewTool, wantRR)
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, wantDT)
	if got := appReviewGateEnabled(subs.requestReviewTool); got != wantRR {
		t.Errorf("request_review gate = %v, want %v", got, wantRR)
	}
	if got := appDelegateGateEnabled(subs.delegateTool); got != wantDT {
		t.Errorf("delegate_to gate = %v, want %v", got, wantDT)
	}
}

func strictSetOnLiveCtx(t *testing.T, subs *subsystems, key, value string) error {
	t.Helper()
	ctx := coreContextForCommand(subs, nil)
	return commands.ApplyConfigSetStrict(ctx, key, value)
}

func fixAgentDrivenTestAPIs(c *config.Config) {
	for i := range c.Providers {
		c.Providers[i].API = "openai-completions"
	}
	for i := range c.Models {
		c.Models[i].API = "openai-completions"
	}
}

func TestAgentDrivenStrictSetReadsPublishedLiveConfigSnapshot(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", fixAgentDrivenTestAPIs)
	ctx := coreContextForCommand(subs, nil)
	if err := commands.ApplyConfigSetStrict(ctx, "tools.enabled.agent", "true"); err != nil {
		t.Fatalf("initial unrelated strict set failed: %v", err)
	}
	if subs.cfgStore.Load() == nil {
		t.Fatal("expected first strict set to populate cfgStore immutable snapshot")
	}
	assertPairMatchesLiveFlags(t, subs, false, false)

	if err := strictSetOnLiveCtx(t, subs, "tools.enabled.delegate_to", "true"); err != nil {
		t.Fatalf("set tools.enabled.delegate_to true after snapshot publish failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, false, true)

	if err := strictSetOnLiveCtx(t, subs, "tools.enabled.request_review", "true"); err != nil {
		t.Fatalf("set tools.enabled.request_review true after snapshot publish failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, true, true)

	if err := strictSetOnLiveCtx(t, subs, "tools.enabled.delegate_to", "false"); err != nil {
		t.Fatalf("set tools.enabled.delegate_to false after snapshot publish failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, true, false)

	if err := strictSetOnLiveCtx(t, subs, "tools.enabled.request_review", "false"); err != nil {
		t.Fatalf("set tools.enabled.request_review false after snapshot publish failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, false, false)
}

func TestAgentDrivenExternalSnapshotApplyAndMenuToggleUseLiveConfig(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", fixAgentDrivenTestAPIs)
	if err := strictSetOnLiveCtx(t, subs, "tools.enabled.agent", "true"); err != nil {
		t.Fatalf("initial strict set failed: %v", err)
	}

	// External reload / ConfigWatcher path: candidate snapshot with delegate_to on.
	cand := subs.liveConfig().DeepCopy()
	cand.Tools.Enabled.DelegateTo = true
	cand.Tools.Enabled.RequestReview = true
	if err := subs.applyLiveConfigSnapshot(cand); err != nil {
		t.Fatalf("applyLiveConfigSnapshot enabling agent-driven tools failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, true, true)

	cand2 := subs.liveConfig().DeepCopy()
	cand2.Tools.Enabled.DelegateTo = false
	cand2.Tools.Enabled.RequestReview = false
	if err := subs.applyLiveConfigSnapshot(cand2); err != nil {
		t.Fatalf("applyLiveConfigSnapshot disabling agent-driven tools failed: %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, false, false)

	// ApplyToolToggle (/config Tools menu and /tools surface) against non-empty cfgStore.
	for _, name := range []string{"delegate_to", "request_review"} {
		toggleCtx := coreContextForCommand(subs, nil)
		out, err := commands.ApplyToolToggle(toggleCtx, name, true)
		if err != nil || out != commands.ToolToggleApplied {
			t.Fatalf("ApplyToolToggle(%s, true) outcome=%v err=%v, want ToolToggleApplied", name, out, err)
		}
		wantRR := name == "request_review"
		assertPairMatchesLiveFlags(t, subs, wantRR, !wantRR)

		toggleCtx2 := coreContextForCommand(subs, nil)
		out2, err2 := commands.ApplyToolToggle(toggleCtx2, name, false)
		if err2 != nil || out2 != commands.ToolToggleApplied {
			t.Fatalf("ApplyToolToggle(%s, false) outcome=%v err=%v, want ToolToggleApplied", name, out2, err2)
		}
		assertPairMatchesLiveFlags(t, subs, false, false)
	}
}

func TestAgentDrivenExplicitOffDuringSessionUsesLiveConfigFlag(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", fixAgentDrivenTestAPIs)
	// Turn both on via a published immutable snapshot without touching boot cfg pointer,
	// then reconcile from the published snapshot alone (no explicit cfg override).
	cand := subs.liveConfig().DeepCopy()
	cand.Tools.Enabled.DelegateTo = true
	cand.Tools.Enabled.RequestReview = true
	subs.publishConfigSnapshot(cand)
	reconcileAgentDrivenTools(subs, nil)
	assertPairMatchesLiveFlags(t, subs, true, true)

	// Session agent-driven turns on: cfgOn=true keeps want=true.
	if err := subs.agentMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatalf("SetAgentDrivenEnabled(true): %v", err)
	}
	assertPairMatchesLiveFlags(t, subs, true, true)

	// Explicit toggle off sets cfgOn=false and explicitOff=true: truth table want=false.
	if _, err := commands.ApplyToolToggle(coreContextForCommand(subs, nil), "delegate_to", false); err != nil {
		t.Fatalf("ApplyToolToggle explicit off during agent-driven: %v", err)
	}
	if subs.liveConfig().Tools.Enabled.DelegateTo {
		t.Errorf("explicit off during agent-driven left cfg delegate_to flag true")
	}
	if subs.delegateTool.IsEnabled() {
		t.Errorf("delegate_to still enabled after explicit off with cfg flag false")
	}
	if _, ok := subs.toolRegistry.Get("delegate_to"); ok {
		t.Errorf("delegate_to still in registry after explicit off with cfg flag false")
	}
	// request_review flag is still true -> truth table cfgOn=true keeps want=true.
	if !subs.requestReviewTool.IsEnabled() {
		t.Errorf("request_review disabled although cfg request_review=true and session agent-driven on")
	}
}
