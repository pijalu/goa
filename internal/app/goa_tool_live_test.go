// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/internal/agentic"
)

type goaHostProbeCmd struct{}

func (c *goaHostProbeCmd) Name() string      { return "goahostprobe" }
func (c *goaHostProbeCmd) Aliases() []string { return nil }
func (c *goaHostProbeCmd) ShortHelp() string { return "probe host goa context" }
func (c *goaHostProbeCmd) LongHelp() string  { return "probe host goa context" }
func (c *goaHostProbeCmd) Run(ctx core.Context, _ []string) error {
	summary := fmt.Sprintf("renderChat=%v;loop=%v;set=%v;get=%v;reload=%v;schema=%v;factory=%v;nonInteractive=%v",
		ctx.RenderChat != nil, ctx.RunOnCommandLoopFunc != nil, ctx.SetConfigKeyFunc != nil,
		ctx.GetConfigKeyFunc != nil, ctx.ReloadConfigFunc != nil, ctx.ListConfigKeysFunc != nil,
		ctx.ToolFactory != nil, ctx.NonInteractive)
	ctx.Writef("%s", summary)
	return nil
}

type goaUIExposeProbeCmd struct{}

func (c *goaUIExposeProbeCmd) Name() string      { return "goauiexposeprobe" }
func (c *goaUIExposeProbeCmd) Aliases() []string { return nil }
func (c *goaUIExposeProbeCmd) ShortHelp() string { return "probe ui guard" }
func (c *goaUIExposeProbeCmd) LongHelp() string  { return "probe ui guard" }
func (c *goaUIExposeProbeCmd) Run(ctx core.Context, _ []string) error {
	ctx.SelectOption("pick", nil, "", nil)
	ctx.ShowInput("prompt", "", nil)
	ctx.Writef("%s", "after ui calls")
	return nil
}

func newGoaToolLiveTestRig(t *testing.T) *liveConfigTestRig {
	t.Helper()
	r := newLiveConfigTestRig(t)
	cmdReg := core.NewCommandRegistry()
	if err := commands.RegisterAll(cmdReg); err != nil {
		t.Fatalf("RegisterAll: %v", err)
	}
	if err := cmdReg.Register(&goaHostProbeCmd{}); err != nil {
		t.Fatalf("register probe: %v", err)
	}
	if err := cmdReg.Register(&goaUIExposeProbeCmd{}); err != nil {
		t.Fatalf("register ui probe: %v", err)
	}
	router := core.NewCommandRouter(cmdReg, nil)
	r.s.goaTool = core.NewGoaCommandToolWithContextFn(router, func() core.Context { return core.Context{} })
	return r
}

func assertGoaProbeFields(t *testing.T, out string) {
	t.Helper()
	for _, want := range []string{
		"renderChat=true", "loop=true", "set=true", "get=true",
		"reload=true", "schema=true", "factory=true", "nonInteractive=true",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("probe context missing %s in %q", want, out)
		}
	}
}

func assertNoGoaSystemChatEvents(t *testing.T, r *liveConfigTestRig) {
	t.Helper()
	for {
		select {
		case ev := <-r.s.events.Chat:
			if ev.SystemMessage != nil || ev.Flash != nil {
				t.Errorf("goa tool set emitted interactive chat system/flash event: %+v", ev)
			}
			continue
		default:
			return
		}
	}
}

func TestGoaToolHostContextWiringWithAppAndGuards(t *testing.T) {
	r := newGoaToolLiveTestRig(t)
	_ = New(r.s)

	var loopCalls atomic.Int32
	r.s.setCommandLoopRunner(func(fn func() error) error {
		loopCalls.Add(1)
		return fn()
	})

	out, err := r.s.goaTool.Execute("/goahostprobe")
	if err != nil {
		t.Fatalf("probe Execute error: %v", err)
	}
	assertGoaProbeFields(t, out)

	beforeLoop := loopCalls.Load()
	out, err = r.s.goaTool.Execute("/config:set tools.agent.model m-a2")
	if err != nil || !strings.Contains(out, "m-a2") {
		t.Fatalf("config set via goa tool failed: out=%q err=%v", out, err)
	}
	if r.s.liveConfig().Tools.Agent.Model != "m-a2" {
		t.Errorf("liveConfig tools.agent.model = %q, want m-a2", r.s.liveConfig().Tools.Agent.Model)
	}
	if loopCalls.Load() <= beforeLoop {
		t.Errorf("config set callback did not marshal through host command loop runner")
	}
	assertNoGoaSystemChatEvents(t, r)

	out, err = r.s.goaTool.Execute("/goauiexposeprobe")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "interactive") {
		t.Fatalf("UI-opening command must return interactive error, got out=%q err=%v", out, err)
	}
	if strings.Contains(out, "completed successfully") || out != "" {
		t.Errorf("UI guard refusal returned misleading output: %q", out)
	}
	if r.s.tuiEngine != nil {
		t.Errorf("headless rig unexpectedly got tuiEngine (guards must never touch engine)")
	}
}

func TestGoaToolHostNextCallSeesUpdatedValueAndReload(t *testing.T) {
	r := newGoaToolLiveTestRig(t)
	_ = New(r.s)
	tool := r.s.goaTool

	if _, err := tool.Execute("/config:set tools.agent.model m-a1"); err != nil {
		t.Fatalf("initial set: %v", err)
	}
	out, err := tool.Execute("/config:get tools.agent.model")
	if err != nil || strings.TrimSpace(out) != "m-a1" {
		t.Fatalf("initial get: out=%q err=%v, want m-a1", out, err)
	}

	// External runtime snapshot change must be visible on the very next Execute.
	next := r.s.liveConfig().DeepCopy()
	next.Tools.Agent.Model = "m-a2"
	r.s.publishConfigSnapshot(next)
	out, err = tool.Execute("/config:get tools.agent.model")
	if err != nil || strings.TrimSpace(out) != "m-a2" {
		t.Fatalf("get after external publish: out=%q err=%v, want m-a2 (fresh context per Execute)", out, err)
	}

	// External disk edit on home layer + /config:reload via goa tool. Seed the
	// pre-reload snapshot from the current cascade first (as startup does) so
	// reload diffs external disk edits rather than fixture-vs-embedded defaults.
	cascadeBase, _, err := r.cl.LoadWithReport()
	if err != nil || cascadeBase == nil {
		t.Fatalf("load cascade baseline: err=%v", err)
	}
	r.s.publishConfigSnapshot(cascadeBase.DeepCopy())
	assertGoaReloadSeesDiskEdit(t, r, tool)
}

func assertGoaReloadSeesDiskEdit(t *testing.T, r *liveConfigTestRig, tool agentic.Tool) {
	t.Helper()
	writeLiveTestYAML(t, r.cl.HomeConfigPath(), map[string]any{
		"tools": map[string]any{"agent": map[string]any{"model": "m-b1"}},
	})
	out, err := tool.Execute("/config:reload")
	if err != nil || !strings.Contains(strings.ToLower(out), "reload") {
		t.Fatalf("config:reload via goa tool: out=%q err=%v", out, err)
	}
	out, err = tool.Execute("/config:get tools.agent.model")
	if err != nil || strings.TrimSpace(out) != "m-b1" {
		t.Fatalf("get after reload: out=%q err=%v, want m-b1", out, err)
	}
	out, err = tool.Execute("/config:schema")
	if err != nil || !strings.Contains(out, "tools.agent.model") {
		t.Fatalf("config:schema via goa tool: len=%d err=%v", len(out), err)
	}
}

func TestGoaToolSelfEnableViaConfigSetRegistersInToolRegistry(t *testing.T) {
	r := newGoaToolLiveTestRig(t)
	if r.s.liveConfig().Tools.Enabled.Goa {
		t.Fatal("precondition: tools.enabled.goa should be false in test rig")
	}
	if _, ok := r.reg.Get("goa"); ok {
		t.Fatal("precondition: goa tool should not be registered in tool registry")
	}
	_ = New(r.s)

	out, err := r.s.goaTool.Execute(`{"command_string":"/config:set tools.enabled.goa true"}`)
	if err != nil || !strings.Contains(out, "tools.enabled.goa") || !strings.Contains(out, "true") {
		t.Fatalf("self-enable failed: out=%q err=%v", out, err)
	}
	regTool := assertGoaToolEnabledRegistered(t, r)
	gotOut, err := regTool.Execute("/config:get tools.enabled.goa")
	if err != nil || strings.TrimSpace(gotOut) != "true" {
		t.Errorf("registered goa tool next Execute: out=%q err=%v, want true", gotOut, err)
	}
	helpOut, err := regTool.Execute("/help")
	if err != nil || !strings.Contains(helpOut, "Commands:") {
		t.Errorf("registered goa tool /help: err=%v out=%q", err, helpOut)
	}

	assertGoaToolDisabledAfterSet(t, r, regTool)
}

func assertGoaToolDisabledAfterSet(t *testing.T, r *liveConfigTestRig, regTool agentic.Tool) {
	t.Helper()
	if _, err := regTool.Execute("/config:set tools.enabled.goa false"); err != nil {
		t.Fatalf("disable via registered goa tool: %v", err)
	}
	if _, ok := r.reg.Get("goa"); ok {
		t.Error("goa tool should be unregistered after tools.enabled.goa false")
	}
	if r.s.liveConfig().Tools.Enabled.Goa {
		t.Error("liveConfig().Tools.Enabled.Goa should be false after disable")
	}
}

func assertGoaToolEnabledRegistered(t *testing.T, r *liveConfigTestRig) agentic.Tool {
	t.Helper()
	regTool, ok := r.reg.Get("goa")
	if !ok || regTool == nil {
		t.Fatalf("goa tool not registered in tool registry immediately after config set")
	}
	if regTool != r.s.goaTool {
		t.Errorf("registered goa tool is %T (%p), want singleton subs.goaTool %p", regTool, regTool, r.s.goaTool)
	}
	if !r.s.liveConfig().Tools.Enabled.Goa {
		t.Error("liveConfig().Tools.Enabled.Goa should be true")
	}
	if r.pool.GoaConfig() != r.s.liveConfig() {
		t.Error("pool.GoaConfig() should match liveConfig() snapshot after toggle")
	}
	projData, err := os.ReadFile(filepath.Join(r.projDir, ".goa", "config.yaml"))
	if err != nil || !strings.Contains(string(projData), "goa: true") {
		t.Errorf("project config.yaml should persist goa: true, err=%v content=%q", err, string(projData))
	}
	return regTool
}
