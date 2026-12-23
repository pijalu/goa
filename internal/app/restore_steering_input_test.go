// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/tui"
)

func TestRestoreSteeringToInputDirect(t *testing.T) {
	t.Run("altE restores main queue and chrome bubbles and clears chrome", testDirectAltERestore)
	t.Run("esc restores main queue only and clears chrome unconditionally", testDirectEscRestore)
	t.Run("nil agent manager still clears chrome", testDirectRestoreNilAgentMgr)
}

func testDirectAltERestore(t *testing.T) {
	app, subs := testAppWithAgent(t)
	sq := core.NewSteeringQueue()
	sq.Append("main one")
	sq.Append("main two")
	subs.agentMgr.SetSteeringQueue(sq)
	subs.inputEditor = tui.NewEditor()
	sc := tui.NewSteeringChrome()
	sc.Add("main one")
	sc.Add("orch one")
	sc.Add("main two")
	sc.Add("orch two")
	subs.steeringChrome = sc
	chat := tui.NewChatViewport()

	app.restoreSteeringToInput(chat, true)

	want := "main one\n\nmain two\n\norch one\n\norch two"
	if got := subs.inputEditor.Text(); got != want {
		t.Errorf("Alt+E restore = %q, want %q", got, want)
	}
	if sq.Len() != 0 || sc.HasPending() {
		t.Errorf("queues/chrome not cleared: sq.Len=%d HasPending=%v", sq.Len(), sc.HasPending())
	}
}

func testDirectEscRestore(t *testing.T) {
	app, subs := testAppWithAgent(t)
	subs.agentMgr.SetSteeringQueue(core.NewSteeringQueue())
	subs.inputEditor = tui.NewEditor()
	subs.inputEditor.SetText("keep draft")
	sc := tui.NewSteeringChrome()
	sc.Add("orch bubble")
	subs.steeringChrome = sc
	chat := tui.NewChatViewport()

	app.restoreSteeringToInput(chat, false)

	if got := subs.inputEditor.Text(); got != "keep draft" {
		t.Errorf("Esc with empty main queue clobbered draft: %q", got)
	}
	if sc.HasPending() {
		t.Error("Esc must clear chrome unconditionally")
	}
}

func testDirectRestoreNilAgentMgr(t *testing.T) {
	app := &App{subs: &subsystems{inputEditor: tui.NewEditor()}}
	sc := tui.NewSteeringChrome()
	sc.Add("bubble without agentMgr")
	app.subs.steeringChrome = sc

	app.restoreSteeringToInput(tui.NewChatViewport(), true)

	if sc.HasPending() {
		t.Error("chrome not cleared when agentMgr nil")
	}
	if got := app.subs.inputEditor.Text(); got != "bubble without agentMgr" {
		t.Errorf("Alt+E with nil agentMgr should still restore chrome bubbles, got %q", got)
	}
}
