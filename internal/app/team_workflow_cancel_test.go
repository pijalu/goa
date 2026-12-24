// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/core/team"
)

func TestCancelActiveOrchestrationsCancelsTeamWorkflowRun(t *testing.T) {
	tm := team.NewManager(nil, nil, nil, nil, nil, nil)
	ctx, cancel, err := tm.StartWorkflowRun("qa-pair", context.Background())
	if err != nil {
		t.Fatalf("StartWorkflowRun: %v", err)
	}
	defer cancel()

	a := &App{subs: &subsystems{teamManager: tm}}
	a.cancelActiveOrchestrations()

	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("cancelActiveOrchestrations did not cancel tracked team workflow run")
	}
}
