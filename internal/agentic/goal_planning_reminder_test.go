// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider"
	promptgoal "github.com/pijalu/goa/prompts/goal"
)

// planningReminderGate adapts GoalPlanningGuidance to GoalStateProvider with a
// live gate and no goal, mirroring core.GoalInjector's pre-goal branch without
// importing core into package agentic (which would cycle).
type planningReminderGate struct {
	guidance string
	enabled  bool
}

func (g *planningReminderGate) ActiveGoalReminder() string {
	if !g.enabled {
		return ""
	}
	return g.guidance
}

func (g *planningReminderGate) ActiveGoalProgress() string { return "" }

func TestGoalPlanningReminder_AppendOnlyUserDelivery(t *testing.T) {
	t.Run("enabled gate delivers once and turn 2 is prefix preserving", testPlanningReminderEnabledDelivery)
	t.Run("disabled gate injects nothing", testPlanningReminderDisabledDelivery)
}

func testPlanningReminderEnabledDelivery(t *testing.T) {
	guidance := promptgoal.GoalPlanningGuidance()
	if guidance == "" {
		t.Fatal("GoalPlanningGuidance returned empty string")
	}
	cap := registerCapturingProvider("goal-planning-enabled")
	agent := NewAgent(Config{
		Model:             testModel(cap.api),
		SystemPrompt:      "base system prompt",
		Logger:            NewLogger(Error),
		GoalStateProvider: &planningReminderGate{guidance: guidance, enabled: true},
	})

	ctx := context.Background()
	if err := agent.Run(ctx, "Plan a 3-part refactor of auth"); err != nil {
		t.Fatalf("Run turn 1: %v", err)
	}
	pctx1 := cap.Captured()
	assertPlanningReminderCleanSystem(t, pctx1, guidance)
	if n := countSlotContaining(pctx1.Messages, guidance); n != 1 {
		t.Fatalf("turn 1 planning guidance count = %d, want 1; messages: %+v", n, pctx1.Messages)
	}
	if idx := indexOfSlotContaining(pctx1.Messages, "[goal]\n"+guidance); idx < 0 {
		t.Fatalf("turn 1 missing [goal] user message carrying planning guidance")
	}
	if n := countSlotContaining(pctx1.Messages, "[goal progress]"); n != 0 {
		t.Errorf("no-goal pre-goal turn must not append [goal progress] messages, got %d", n)
	}

	if err := agent.Run(ctx, "also add tests"); err != nil {
		t.Fatalf("Run turn 2: %v", err)
	}
	pctx2 := cap.Captured()
	assertPlanningReminderCleanSystem(t, pctx2, guidance)
	assertProviderMessagesPrefix(t, pctx1.Messages, pctx2.Messages)
	if n := countSlotContaining(pctx2.Messages, guidance); n != 1 {
		t.Errorf("turn 2 planning guidance count = %d, want 1 (no duplicate static reminder)", n)
	}
}

func testPlanningReminderDisabledDelivery(t *testing.T) {
	guidance := promptgoal.GoalPlanningGuidance()
	if guidance == "" {
		t.Fatal("GoalPlanningGuidance returned empty string")
	}
	cap := registerCapturingProvider("goal-planning-disabled")
	agent := NewAgent(Config{
		Model:             testModel(cap.api),
		SystemPrompt:      "base system prompt",
		Logger:            NewLogger(Error),
		GoalStateProvider: &planningReminderGate{guidance: guidance, enabled: false},
	})

	if err := agent.Run(context.Background(), "Plan a 3-part refactor"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	pctx := cap.Captured()
	assertPlanningReminderCleanSystem(t, pctx, guidance)
	if n := countSlotContaining(pctx.Messages, guidance); n != 0 {
		t.Errorf("disabled gate appended planning guidance %d times, want 0", n)
	}
	if n := countSlotContaining(pctx.Messages, "[goal]"); n != 0 {
		t.Errorf("disabled gate appended [goal] messages %d times, want 0", n)
	}
}

func assertPlanningReminderCleanSystem(t *testing.T, pctx provider.Context, guidance string) {
	t.Helper()
	assertGoalSystemClean(t, pctx)
	if pctx.SystemPrompt != "base system prompt" || strings.Contains(pctx.SystemPrompt, guidance) {
		t.Errorf("SystemPrompt must stay clean of planning guidance, got %q", pctx.SystemPrompt)
	}
	for i, m := range pctx.Messages {
		if m.Role != provider.RoleSystem {
			continue
		}
		for _, b := range m.Content {
			if strings.Contains(b.Text, guidance) || strings.Contains(b.Text, "[goal]") {
				t.Errorf("RoleSystem message %d contains goal guidance: %q", i, b.Text)
			}
		}
	}
}

func assertProviderMessagesPrefix(t *testing.T, want, got []provider.Message) {
	t.Helper()
	if len(got) <= len(want) {
		t.Fatalf("turn 2 messages (%d) must strictly grow beyond turn 1 (%d)", len(got), len(want))
	}
	for i := range want {
		if !messagesEqual(got[i], want[i]) {
			t.Fatalf("turn 2 message %d rewrote turn 1 history (append-only violated):\nwant %+v\ngot  %+v", i, want[i], got[i])
		}
	}
}
