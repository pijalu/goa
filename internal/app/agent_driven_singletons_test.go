// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/multiagent"
)

func appReviewGateEnabled(r *multiagent.RequestReviewTool) bool {
	if r == nil {
		return false
	}
	if g, ok := any(r).(interface{ IsEnabled() bool }); ok {
		return g.IsEnabled()
	}
	return r.Enabled
}

func appDelegateGateEnabled(d *multiagent.DelegateTool) bool {
	if d == nil {
		return false
	}
	if g, ok := any(d).(interface{ IsEnabled() bool }); ok {
		return g.IsEnabled()
	}
	return d.Enabled
}

func bootAgentDrivenRig(t *testing.T, stateJSON string, mutate func(*config.Config)) *subsystems {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOA_HOME", home)

	dir, p := setupCaptureProject(t, stateJSON)
	cfg := directCfg(p)
	cfg.Providers[0].Provider = string(provider.ProviderCustom)
	cfg.Tools.Enabled.RequestReview = false
	cfg.Tools.Enabled.DelegateTo = false
	if mutate != nil {
		mutate(cfg)
	}
	loader := config.NewCascadeLoader(dir, "", nil)
	subs := InitSubsystems(cfg, loader, dir, RuntimeOptions{PromptArg: "probe", Plain: true, NoPlugins: true, NoMemory: true})
	if subs.agentMgr != nil && subs.agentMgr.CurrentAgent() == nil {
		mdl, err := subs.providerMgr.ResolveActiveModel()
		if err != nil {
			t.Fatalf("ResolveActiveModel: %v", err)
		}
		if _, err := subs.agentMgr.StartSession(mdl, subs.providerMgr.BuildStreamOptions(), "BASE-SYSTEM", subs.toolRegistry.All(), cfg); err != nil {
			t.Fatalf("StartSession: %v", err)
		}
	}
	return subs
}

func assertToolInRegistry(t *testing.T, subs *subsystems, name string, singleton agentic.Tool, wantPresent bool) {
	t.Helper()
	got, ok := subs.toolRegistry.Get(name)
	if ok != wantPresent {
		t.Errorf("registry presence of %q = %v, want %v", name, ok, wantPresent)
	}
	if wantPresent && got != singleton {
		t.Errorf("registry %q pointer %p differs from singleton %p", name, got, singleton)
	}
}

func TestAgentDrivenToolsShareOneInstanceAcrossStartupToggleAndFactory(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", nil)
	if subs.requestReviewTool == nil || subs.delegateTool == nil {
		t.Fatalf("singleton pointers nil at default flags: rr=%v dt=%v", subs.requestReviewTool != nil, subs.delegateTool != nil)
	}
	assertAgentDrivenPoolWiring(t, subs)
	assertToolInRegistry(t, subs, "request_review", subs.requestReviewTool, false)
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, false)

	if err := subs.agentMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatalf("SetAgentDrivenEnabled(true): %v", err)
	}
	assertToolInRegistry(t, subs, "request_review", subs.requestReviewTool, true)
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, true)
	assertAgentDrivenGatesAndPrompt(t, subs, true, true)

	if err := subs.agentMgr.SetAgentDrivenEnabled(false); err != nil {
		t.Fatalf("SetAgentDrivenEnabled(false): %v", err)
	}
	assertToolInRegistry(t, subs, "request_review", subs.requestReviewTool, false)
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, false)
	assertAgentDrivenGatesAndPrompt(t, subs, false, false)

	assertSingletonToolFactoryAndToggle(t, subs)
	assertExplicitOffDuringAgentDriven(t, subs)
	assertDelegateRoleNamesIncludeTeamMembers(t, subs)
}

func assertAgentDrivenPoolWiring(t *testing.T, subs *subsystems) {
	t.Helper()
	if subs.requestReviewTool.Pool == nil || subs.delegateTool.Pool == nil {
		t.Errorf("singleton Pool nil (rr=%v dt=%v)", subs.requestReviewTool.Pool != nil, subs.delegateTool.Pool != nil)
	}
	if subs.delegateTool.Orchestrator == nil || subs.requestReviewTool.Orchestrator == nil {
		t.Errorf("singleton Orchestrator nil (rr=%v dt=%v)", subs.requestReviewTool.Orchestrator != nil, subs.delegateTool.Orchestrator != nil)
	}
}

func assertAgentDrivenGatesAndPrompt(t *testing.T, subs *subsystems, wantGate, wantPrompt bool) {
	t.Helper()
	if got := appReviewGateEnabled(subs.requestReviewTool); got != wantGate {
		t.Errorf("request_review effective enabled = %v, want %v", got, wantGate)
	}
	if got := appDelegateGateEnabled(subs.delegateTool); got != wantGate {
		t.Errorf("delegate_to effective enabled = %v, want %v", got, wantGate)
	}
	p := subs.agentMgr.SystemPrompt()
	if strings.Contains(p, "request_review") != wantPrompt {
		t.Errorf("system prompt request_review presence = %v, want %v", strings.Contains(p, "request_review"), wantPrompt)
	}
	if strings.Contains(p, "delegate_to") != wantPrompt {
		t.Errorf("system prompt delegate_to presence = %v, want %v", strings.Contains(p, "delegate_to"), wantPrompt)
	}
	rrReg, rrEn, dtReg, dtEn := subs.ProbeAgentDrivenToolState()
	if rrReg != wantGate || dtReg != wantGate || rrEn != wantGate || dtEn != wantGate {
		t.Errorf("ProbeAgentDrivenToolState = (%v,%v,%v,%v), want all %v", rrReg, rrEn, dtReg, dtEn, wantGate)
	}
}

func assertSingletonToolFactoryAndToggle(t *testing.T, subs *subsystems) {
	t.Helper()
	ctx := coreContextForCommand(subs, nil)
	outcome, err := commands.ApplyToolToggle(ctx, "delegate_to", true)
	if err != nil {
		t.Fatalf("ApplyToolToggle(delegate_to, true): %v", err)
	}
	if outcome != commands.ToolToggleApplied {
		t.Errorf("ApplyToolToggle outcome = %v, want ToolToggleApplied", outcome)
	}
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, true)
	if !appDelegateGateEnabled(subs.delegateTool) || subs.delegateTool.Pool == nil {
		t.Error("delegate_to not enabled with non-nil pool after ApplyToolToggle")
	}
	fTool, ok := makeAgentDrivenTool(subs, "delegate_to")
	if !ok || fTool != subs.delegateTool {
		t.Errorf("makeAgentDrivenTool returned %p (ok=%v), want singleton %p", fTool, ok, subs.delegateTool)
	}
	if _, err := commands.ApplyToolToggle(ctx, "delegate_to", false); err != nil {
		t.Fatalf("ApplyToolToggle(delegate_to, false): %v", err)
	}
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, false)
}

func assertExplicitOffDuringAgentDriven(t *testing.T, subs *subsystems) {
	t.Helper()
	ctx := coreContextForCommand(subs, nil)
	if err := subs.agentMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatal(err)
	}
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, true)

	// cfg flag currently false, agent-driven true: disable via ApplyToolToggle.
	if _, err := commands.ApplyToolToggle(ctx, "delegate_to", false); err != nil {
		t.Fatalf("explicit off during agent-driven: %v", err)
	}
	if appDelegateGateEnabled(subs.delegateTool) {
		t.Error("explicit user off during agent-driven left delegate_to enabled")
	}
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, false)

	// Re-enabling clears the explicit session disable.
	if _, err := commands.ApplyToolToggle(ctx, "delegate_to", true); err != nil {
		t.Fatalf("explicit on during agent-driven: %v", err)
	}
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, true)
	if !appDelegateGateEnabled(subs.delegateTool) {
		t.Error("explicit on after explicit off did not enable delegate_to")
	}
	if err := subs.agentMgr.SetAgentDrivenEnabled(false); err != nil {
		t.Fatal(err)
	}
}

func assertDelegateRoleNamesIncludeTeamMembers(t *testing.T, subs *subsystems) {
	t.Helper()
	subs.cfg.Teams.Definitions = map[string]config.TeamDefinition{
		"crew": {Members: map[string]config.TeamMember{"team-worker-x": {Model: "test-model"}}},
	}
	allowed := subs.delegateTool.AllowedAgentNames()
	for _, want := range []string{"coder", "companion", "planner", "team-worker-x"} {
		if !containsStringSlice(allowed, want) {
			t.Errorf("delegate_to AllowedAgentNames %v missing %q", allowed, want)
		}
	}
}

func containsStringSlice(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func TestToolsEnabledYAMLFlagAloneRegistersCallableTool(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", func(c *config.Config) {
		c.Tools.Enabled.RequestReview = true
		c.Tools.Enabled.DelegateTo = true
	})
	assertToolInRegistry(t, subs, "request_review", subs.requestReviewTool, true)
	assertToolInRegistry(t, subs, "delegate_to", subs.delegateTool, true)
	if !appReviewGateEnabled(subs.requestReviewTool) {
		t.Error("request_review Enabled gate false although tools.enabled.request_review=true")
	}
	if !appDelegateGateEnabled(subs.delegateTool) {
		t.Error("delegate_to Enabled gate false although tools.enabled.delegate_to=true")
	}
	if subs.agentMgr.AgentDrivenEnabled() {
		t.Fatal("precondition: agent-driven should be off in this scenario")
	}

	out, err := subs.requestReviewTool.Execute(`{"content":"review the diff"}`)
	if err != nil {
		t.Errorf("request_review YAML-only execute returned error (must pass Enabled gate): %v (out=%q)", err, out)
	}
	out, err = subs.delegateTool.Execute(`{"agent":"coder","task":"inspect"}`)
	if err != nil {
		t.Errorf("delegate_to YAML-only execute returned error (must pass Enabled gate): %v (out=%q)", err, out)
	}
}

func TestReviewAndAgentDrivenPromptsNeverReferenceUnavailableTools(t *testing.T) {
	subs := bootAgentDrivenRig(t, "", nil)
	if err := subs.agentMgr.SetAgentDrivenEnabled(true); err != nil {
		t.Fatal(err)
	}
	if err := subs.agentMgr.InjectCompanionReview(true); err != nil {
		t.Fatal(err)
	}
	assertAppPromptMentionsPair(t, subs, true, true)

	ctx := coreContextForCommand(subs, nil)
	// Enable then disable request_review so config flag flips cleanly via ApplyToolToggle.
	applyAppToolToggleForTest(t, ctx, "request_review", true)
	applyAppToolToggleForTest(t, ctx, "request_review", false)
	assertAppPromptMentionsPair(t, subs, false, true)

	applyAppToolToggleForTest(t, ctx, "delegate_to", true)
	applyAppToolToggleForTest(t, ctx, "delegate_to", false)
	assertAppPromptMentionsPair(t, subs, false, false)
}

func applyAppToolToggleForTest(t *testing.T, ctx core.Context, name string, enabled bool) {
	t.Helper()
	if _, err := commands.ApplyToolToggle(ctx, name, enabled); err != nil {
		t.Fatalf("ApplyToolToggle(%s, %v): %v", name, enabled, err)
	}
}

func assertAppPromptMentionsPair(t *testing.T, subs *subsystems, wantRR, wantDT bool) {
	t.Helper()
	p := subs.agentMgr.SystemPrompt()
	if got := strings.Contains(p, "request_review"); got != wantRR {
		t.Errorf("prompt request_review mention = %v, want %v; prompt:\n%s", got, wantRR, p)
	}
	if got := strings.Contains(p, "delegate_to"); got != wantDT {
		t.Errorf("prompt delegate_to mention = %v, want %v; prompt:\n%s", got, wantDT, p)
	}
}
