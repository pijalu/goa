// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/tools"
	goaltools "github.com/pijalu/goa/tools/goal"
	"github.com/pijalu/goa/tui"
)

// attachGoalMutator injects the interactive user-authorization hook into the
// registered goal tool. Called from App.Run once both the App and the tool
// registry exist (mirrors attachClarifyTool / attachEscalationApprover).
//
// Without it the goal tool fails closed: every dangerous mutation (cancel,
// replace, verify disable/re-scope) is refused instead of being applied
// unreviewed. That is the correct default for headless runs, where there is no
// user at the input line to confirm anything.
func attachGoalMutator(reg *tools.ToolRegistry, confirm goaltools.MutationConfirmer) {
	if confirm == nil || reg == nil {
		return
	}
	if t, ok := reg.Get("goal"); ok {
		if gt, ok := t.(*goaltools.GoalTool); ok {
			gt.Confirm = confirm
		}
	}
}

// goalMutationConfirmer renders the user-authorization prompt for one
// dangerous goal mutation and reports whether the user approved THAT exact
// operation.
//
// The prompt names the operation, the goal ID, the goal alias, and what will be
// lost, and it offers exactly two answers — no "always allow": an authorization
// is scoped to one operation on one goal, never a standing permission.
func (a *App) goalMutationConfirmer(engine *tui.TUI) goaltools.MutationConfirmer {
	return func(ctx context.Context, req goal.MutationRequest) error {
		if a.prompter != nil {
			return a.goalMutationConfirmViaPrompter(ctx, a.prompter, req)
		}
		if engine == nil {
			return fmt.Errorf("no interactive user is available to confirm this operation")
		}
		ch := engine.ShowSelector(goalMutationDialogTitle, goalMutationDialogItems(req), "")
		select {
		case choice, ok := <-ch:
			if !ok || strings.TrimSpace(choice) != goalMutationConfirmValue {
				return fmt.Errorf("the user cancelled the confirmation")
			}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (a *App) goalMutationConfirmViaPrompter(ctx context.Context, p Prompter, req goal.MutationRequest) error {
	opts := ConfirmOptions{
		Title:       goalMutationDialogTitle,
		Body:        req.Describe(),
		BodyFormat:  "plain",
		Items:       goalMutationDialogItems(req),
		DefaultID:   goalMutationCancelValue,
		AllowCancel: true,
		Variant:     "goal_mutation",
	}
	choice, err := askPrompterChoice(ctx, p, opts)
	if err != nil {
		return err
	}
	if strings.TrimSpace(choice) != goalMutationConfirmValue {
		return fmt.Errorf("the user cancelled the confirmation")
	}
	return nil
}

const (
	goalMutationDialogTitle  = "Confirm goal operation?"
	goalMutationConfirmValue = "confirm"
	goalMutationCancelValue  = "cancel"
)

// goalMutationDialogItems builds the two-answer prompt. There is deliberately no
// "always allow": an authorization is scoped to this operation on this goal and
// is never remembered (bugs.md: "be scoped only to that operation").
func goalMutationDialogItems(req goal.MutationRequest) []tui.SelectorItem {
	return []tui.SelectorItem{
		{Value: goalMutationConfirmValue, Label: "Confirm", Description: req.Describe()},
		{Value: goalMutationCancelValue, Label: "Cancel", Description: "Leave the goal unchanged"},
	}
}
