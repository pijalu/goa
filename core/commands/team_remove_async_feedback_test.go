// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package commands

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/internal/event"
	"github.com/pijalu/goa/tui"
)

type teamRemoveSelectorCapture struct {
	ctx           core.Context
	buf           *strings.Builder
	onSelected    func(string, bool)
	defaultChoice string
}

func setupTeamRemoveSelectorCapture(t *testing.T) (*teamRemoveSelectorCapture, *event.Bus, map[string]config.TeamDefinition) {
	t.Helper()
	cfg := teamCmdConfig()
	ctx := teamCmdContext(t, cfg)
	bus := event.MakeBus(10, 10, 10, 10)
	ctx.EventBus = bus
	buf := &strings.Builder{}
	ctx.OutputBuffer = buf

	c := &teamRemoveSelectorCapture{ctx: ctx, buf: buf}
	ctx.SelectOptionFunc = func(title string, options []tui.SelectorItem, current string, cb func(string, bool)) {
		c.defaultChoice = current
		c.onSelected = cb
	}

	if err := teamRemove(ctx, teamManager(ctx), "alpha", false); err != nil {
		t.Fatalf("teamRemove returned error: %v", err)
	}
	return c, bus, cfg.Teams.Definitions
}

func drainChatBusText(bus *event.Bus) string {
	var b strings.Builder
	for {
		select {
		case ev := <-bus.Chat:
			if ev.InterAgent != nil {
				b.WriteString(ev.InterAgent.Content)
			}
			if ev.SystemMessage != nil {
				b.WriteString(ev.SystemMessage.Text)
			}
		default:
			return b.String()
		}
	}
}

func TestTeamRemoveConfirmDeliversConfirmationToLiveChatAfterCommandReturns(t *testing.T) {
	c, bus, defs := setupTeamRemoveSelectorCapture(t)
	if c.onSelected == nil {
		t.Fatal("expected confirmation selector to be registered")
	}
	if c.defaultChoice != "no" {
		t.Errorf("default confirmation choice = %q, want no", c.defaultChoice)
	}

	// Simulate the slash command returning: per-command OutputBuffer is echoed
	// once and then discarded before the user confirms in the selector.
	c.buf.Reset()
	c.onSelected("yes", true)

	if _, ok := defs["alpha"]; ok {
		t.Fatal("expected alpha team to be deleted after confirming removal")
	}
	if c.buf.Len() != 0 {
		t.Errorf("callback wrote %q to discarded per-command OutputBuffer", c.buf.String())
	}
	if got := drainChatBusText(bus); !strings.Contains(got, "Team removed: alpha") {
		t.Errorf("expected 'Team removed: alpha' on live chat bus after confirm callback, got %q", got)
	}
}

func TestTeamRemoveCancelKeepsTeamWithoutConfirmationMessage(t *testing.T) {
	c, bus, defs := setupTeamRemoveSelectorCapture(t)
	c.buf.Reset()
	c.onSelected("no", true)

	if _, ok := defs["alpha"]; !ok {
		t.Fatal("alpha team must remain defined when removal is cancelled")
	}
	if got := drainChatBusText(bus); strings.Contains(got, "Team removed:") {
		t.Errorf("unexpected removal confirmation on cancel: %q", got)
	}
}
