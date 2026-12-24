// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/tui"
)

func TestConfirmMultiFuncHeadlessDeliversCancelledWithoutBlocking(t *testing.T) {
	subs := &subsystems{cfg: &config.Config{}, tuiEngine: nil}
	app := &App{subs: subs}
	ctx := coreContextForCommand(subs, app)

	done := make(chan tui.MultiConfirmResult, 1)
	ctx.ConfirmMulti("Pick triggers", "choose", []tui.ConfirmOption{
		{ID: "turn_end", Label: "turn_end", Toggle: true},
	}, "", true, func(res tui.MultiConfirmResult) {
		done <- res
	})

	select {
	case res := <-done:
		if !res.Cancelled {
			t.Fatalf("expected cancelled result for nil tuiEngine, got %+v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ConfirmMultiFunc blocked or leaked goroutine with nil tuiEngine")
	}
}
