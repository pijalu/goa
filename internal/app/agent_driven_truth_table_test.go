// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"fmt"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/multiagent"
	"github.com/pijalu/goa/tools"
)

func TestAgentDrivenToolWantEnabledTruthTable(t *testing.T) {
	rows := []struct {
		cfgOn      bool
		sessionOn  bool
		explicitOff bool
		want       bool
	}{
		{false, false, false, false},
		{false, false, true, false},
		{false, true, false, true},
		{false, true, true, false},
		{true, false, false, true},
		{true, false, true, true},
		{true, true, false, true},
		{true, true, true, true},
	}
	for _, r := range rows {
		name := fmt.Sprintf("cfg=%v_session=%v_explicitOff=%v", r.cfgOn, r.sessionOn, r.explicitOff)
		t.Run(name, func(t *testing.T) {
			if got := agentDrivenToolWantEnabled(r.cfgOn, r.sessionOn, r.explicitOff); got != r.want {
				t.Errorf("agentDrivenToolWantEnabled(%v, %v, %v) = %v, want %v", r.cfgOn, r.sessionOn, r.explicitOff, got, r.want)
			}
		})
	}
}

func TestAgentDrivenReconcileExplicitOffStateMachine(t *testing.T) {
	rr := &multiagent.RequestReviewTool{}
	dt := &multiagent.DelegateTool{}
	reg := tools.NewToolRegistry()
	cfg := &config.Config{}
	var sessionOn bool

	rec := &agentDrivenToolReconciler{
		registry:    reg,
		rr:          rr,
		dt:          dt,
		explicitOff: map[string]bool{},
		cfg:         func() *config.Config { return cfg },
		sessionOn:   func() bool { return sessionOn },
	}

	rec.reconcile()
	assertAgentDrivenPairState(t, rec, false, false, false, false)

	sessionOn = true
	rec.onAgentDrivenChanged(true)
	assertAgentDrivenPairState(t, rec, true, true, true, true)

	// Explicit off for delegate_to while session agent-driven stays active.
	cfg.Tools.Enabled.DelegateTo = false
	rec.explicitToggle("delegate_to", false)
	assertAgentDrivenPairState(t, rec, true, true, false, false)

	// Non-transition onAgentDrivenChanged must not be relied on; real gate only
	// fires on change. Simulate off → on cycle: explicitOff cleared on reactivation.
	sessionOn = false
	rec.onAgentDrivenChanged(false)
	assertAgentDrivenPairState(t, rec, false, false, false, false)
	sessionOn = true
	rec.onAgentDrivenChanged(true)
	assertAgentDrivenPairState(t, rec, true, true, true, true)

	// Persistent cfg flag on keeps tool enabled even after agent-driven turns off.
	cfg.Tools.Enabled.RequestReview = true
	rec.explicitToggle("request_review", true)
	sessionOn = false
	rec.onAgentDrivenChanged(false)
	assertAgentDrivenPairState(t, rec, true, true, false, false)
}

func assertAgentDrivenPairState(t *testing.T, rec *agentDrivenToolReconciler, rrPresent, rrOn, dtPresent, dtOn bool) {
	t.Helper()
	assertToolInRegistry(t, &subsystems{toolRegistry: rec.registry}, "request_review", rec.rr, rrPresent)
	assertToolInRegistry(t, &subsystems{toolRegistry: rec.registry}, "delegate_to", rec.dt, dtPresent)
	if got := rec.rr.IsEnabled(); got != rrOn {
		t.Errorf("request_review IsEnabled = %v, want %v", got, rrOn)
	}
	if got := rec.dt.IsEnabled(); got != dtOn {
		t.Errorf("delegate_to IsEnabled = %v, want %v", got, dtOn)
	}
}
