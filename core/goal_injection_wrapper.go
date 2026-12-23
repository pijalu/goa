// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/core/swarm"
	promptgoal "github.com/pijalu/goa/prompts/goal"
)

// GoalInjector implements agentic.GoalStateProvider.
type GoalInjector struct {
	Mode *goal.GoalMode
	// GoalsEnabled optionally reports whether goal creation is enabled.
	// When nil, no-goal reminders stay empty (legacy behavior).
	GoalsEnabled func() bool
}

// ActiveGoalReminder returns the static goal context text for the current
// goal status. With no goal it returns GoalPlanningGuidance when GoalsEnabled
// is non-nil and reports true; otherwise "" (legacy behavior for nil).
// Delivery is via persistGoalReminder as an append-only user message.
func (g *GoalInjector) ActiveGoalReminder() string {
	result := g.Mode.GetGoal()
	if result.Goal == nil {
		if g.GoalsEnabled != nil && g.GoalsEnabled() {
			return promptgoal.GoalPlanningGuidance()
		}
		return ""
	}
	switch result.Goal.Status {
	case goal.GoalActive:
		return goal.BuildStaticGoalReminder(*result.Goal)
	case goal.GoalBlocked:
		return goal.BuildBlockedNote(*result.Goal)
	case goal.GoalPaused:
		return goal.BuildPausedNote(*result.Goal)
	default:
		return ""
	}
}

// ActiveGoalProgress returns the dynamic per-turn progress text for an
// active goal, or empty string when there is no active goal.
func (g *GoalInjector) ActiveGoalProgress() string {
	result := g.Mode.GetGoal()
	if result.Goal == nil {
		return ""
	}
	if result.Goal.Status != goal.GoalActive {
		return ""
	}
	return goal.BuildDynamicGoalProgress(*result.Goal)
}

// ReminderProvider chains multiple goal-state-style reminder sources into a
// single agentic.GoalStateProvider. The static reminder is prepended to the
// system prompt; the dynamic progress is appended as a user message each turn.
type ReminderProvider struct {
	Sources []GoalReminderSource
}

// GoalReminderSource is anything that can contribute a per-turn reminder
// string in the same shape as agentic.GoalStateProvider.
type GoalReminderSource interface {
	ActiveGoalReminder() string
	ActiveGoalProgress() string
}

// ActiveGoalReminder joins every non-empty static reminder from all sources
// with a blank line.
func (r *ReminderProvider) ActiveGoalReminder() string {
	var parts []string
	for _, s := range r.Sources {
		if s == nil {
			continue
		}
		if text := s.ActiveGoalReminder(); text != "" {
			parts = append(parts, text)
		}
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n\n"
		}
		out += p
	}
	return out
}

// ActiveGoalProgress joins every non-empty dynamic progress from all sources
// with a blank line.
func (r *ReminderProvider) ActiveGoalProgress() string {
	var parts []string
	for _, s := range r.Sources {
		if s == nil {
			continue
		}
		if text := s.ActiveGoalProgress(); text != "" {
			parts = append(parts, text)
		}
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n\n"
		}
		out += p
	}
	return out
}

// SwarmReminder exposes the swarm enter reminder as a goal-state-style
// provider so ReminderProvider can chain it. The reminder is emitted only
// while swarm mode is active under a manual or task trigger (the tool trigger
// omits it, matching kimi-code).
type SwarmReminder struct {
	State *swarm.State
}

// ActiveGoalReminder returns the swarm enter reminder, or "" when inactive.
func (s SwarmReminder) ActiveGoalReminder() string {
	if s.State == nil {
		return ""
	}
	if !s.State.IsActive() {
		return ""
	}
	if t := s.State.Trigger(); t == swarm.ToolTrigger {
		return ""
	}
	return swarm.EnterReminder()
}

// ActiveGoalProgress returns "" for swarm reminders; they carry no dynamic
// progress.
func (s SwarmReminder) ActiveGoalProgress() string { return "" }
