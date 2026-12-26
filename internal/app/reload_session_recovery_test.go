// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/skills"
	"github.com/pijalu/goa/tui"
)

func interactiveReloadSessionRig(t *testing.T, withActiveSession bool) *liveConfigTestRig {
	t.Helper()
	r := newLiveConfigTestRig(t)
	t.Cleanup(func() { _ = r.am.StopSession() })

	if err := r.am.StopSession(); err != nil {
		t.Fatalf("StopSession before reload test: %v", err)
	}
	if r.am.CurrentAgent() != nil {
		t.Fatal("agent session should be nil after StopSession")
	}

	term := &clarifyKeyTerminal{}
	term.w, term.h = 100, 30
	engine := tui.NewTUI(term)
	if err := engine.Start(); err != nil {
		t.Fatalf("engine Start: %v", err)
	}
	t.Cleanup(engine.Stop)
	engine.RunLoops()

	r.s.headless = false
	r.s.tuiEngine = engine
	r.s.chat = tui.NewChatViewport()
	r.s.footer = tui.NewFooter()
	r.s.statusMsg = tui.NewStatusMsg()
	r.s.skillRegistry = skills.NewSkillRegistry(nil)
	engine.AddChild(r.s.chat)

	if withActiveSession {
		mdl, err := r.pm.ResolveActiveModel()
		if err != nil {
			t.Fatalf("ResolveActiveModel for pre-existing session: %v", err)
		}
		if _, err := r.am.StartSession(mdl, r.pm.BuildStreamOptions(), "sys", nil, r.s.liveConfig()); err != nil {
			t.Fatalf("StartSession for pre-existing session: %v", err)
		}
	}
	return r
}

func TestReloadedConfigStartsInteractiveSessionWhenNoneActiveAndModelResolves(t *testing.T) {
	r := interactiveReloadSessionRig(t, false)
	diskCfg := liveConfigTestBase()
	diskCfg.ActiveProvider = "prov-b"
	diskCfg.ActiveModel = "m-b1"
	r.s.applyReloadedConfig(diskCfg)

	if r.s.agentMgr.CurrentAgent() == nil {
		t.Fatal("expected hot reload to start a main session once provider and model resolve, still nil")
	}
	joined := strings.Join(r.s.chat.Render(120), "\n")
	if !strings.Contains(joined, "Connected to") {
		t.Errorf("chat should show connected session banner, got tail: %s", joined[max(0, len(joined)-400):])
	}
}

func TestReloadedConfigDoesNotRestartExistingSessionOrStartWhenUnconfigured(t *testing.T) {
	t.Run("existing session survives reload untouched", func(t *testing.T) {
		r := interactiveReloadSessionRig(t, true)
		before := r.s.agentMgr.CurrentAgent()
		diskCfg := liveConfigTestBase()
		diskCfg.ActiveProvider = "prov-b"
		diskCfg.ActiveModel = "m-b1"
		r.s.applyReloadedConfig(diskCfg)
		if r.s.agentMgr.CurrentAgent() != before {
			t.Fatal("hot reload replaced an already-active session")
		}
	})

	t.Run("still missing provider and model stays unstarted without error spam", func(t *testing.T) {
		r := interactiveReloadSessionRig(t, false)
		emptyCfg := &config.Config{}
		r.s.applyReloadedConfig(emptyCfg)
		if r.s.agentMgr.CurrentAgent() != nil {
			t.Fatal("session must not start when no provider or model is configured")
		}
		joined := strings.Join(r.s.chat.Render(120), "\n")
		if strings.Contains(joined, "Error: no provider configured") {
			t.Errorf("unconfigured reload must not print provider error banner: %s", joined)
		}
	})

	t.Run("headless subsystem never auto-starts interactive session", func(t *testing.T) {
		r := interactiveReloadSessionRig(t, false)
		r.s.headless = true
		r.s.applyReloadedConfig(liveConfigTestBase())
		if r.s.agentMgr.CurrentAgent() != nil {
			t.Fatal("headless applyReloadedConfig must not start a session")
		}
	})
}
