// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

func TestTeamRemoveConfirmDeliversConfirmationToLiveChatAfterCommandReturns(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	bus := event.MakeBus(10, 10, 10, 10)
	ctx.EventBus = bus
	buf := &strings.Builder{}
	ctx.OutputBuffer = buf

	var onSelected func(string, bool)
	var defaultChoice string
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, cb func(string, bool)) {
		defaultChoice = current
		onSelected = cb
	}

	if err := teamRemove(ctx, teamManager(ctx), "alpha", false); err != nil {
		t.Fatalf("teamRemove returned error: %v", err)
	}
	if onSelected == nil {
		t.Fatal("expected confirmation selector to be registered")
	}
	if defaultChoice != "no" {
		t.Errorf("default confirmation choice = %q, want no", defaultChoice)
	}

	// Simulate the slash command returning: per-command OutputBuffer is echoed
	// once and then discarded before the user confirms in the selector.
	buf.Reset()
	onSelected("yes", true)

	if _, ok := cfg.Teams.Definitions["alpha"]; ok {
		t.Fatal("expected alpha team to be deleted after confirming removal")
	}
	if buf.Len() != 0 {
		t.Errorf("callback wrote %q to discarded per-command OutputBuffer", buf.String())
	}

	foundLive := false
	for {
		select {
		case ev := <-bus.Chat:
			if ev.InterAgent != nil && strings.Contains(ev.InterAgent.Content, "Team removed: alpha") {
				foundLive = true
			}
			if ev.SystemMessage != nil && strings.Contains(ev.SystemMessage.Text, "Team removed: alpha") {
				foundLive = true
			}
		default:
			goto drained
		}
	}
drained:
	if !foundLive {
		t.Error("expected 'Team removed: alpha' on live chat bus after confirm callback, got no matching chat event")
	}
}

func TestTeamRemoveCancelKeepsTeamWithoutConfirmationMessage(t *testing.T) {
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	bus := event.MakeBus(10, 10, 10, 10)
	ctx.EventBus = bus
	buf := &strings.Builder{}
	ctx.OutputBuffer = buf

	var onSelected func(string, bool)
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, cb func(string, bool)) {
		onSelected = cb
	}

	if err := teamRemove(ctx, teamManager(ctx), "alpha", false); err != nil {
		t.Fatalf("teamRemove returned error: %v", err)
	}
	buf.Reset()
	onSelected("no", true)

	if _, ok := cfg.Teams.Definitions["alpha"]; !ok {
		t.Fatal("alpha team must remain defined when removal is cancelled")
	}
	for {
		select {
		case ev := <-bus.Chat:
			if ev.InterAgent != nil && strings.Contains(ev.InterAgent.Content, "Team removed:") {
				t.Errorf("unexpected removal confirmation on cancel: %q", ev.InterAgent.Content)
			}
		default:
			return
		}
	}
}
