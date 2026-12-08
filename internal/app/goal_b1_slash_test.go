// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core"
	"github.com/pijalu/goa/core/commands"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/tui"
)

// TestHandleSlashCommand_B1_GoalObjectiveWithTrailingQuestionMark is the
// rendered-output regression for bugs.md B1: a queued goal whose objective
// ends in '?' must be created, not turned into a short-help request.
//
// Before the fix the router stripped the trailing '?' from the WHOLE line, so
// `/goal:next:last Investigate a race ?` became a `/goal?` doc request: Run
// never saw the objective and the chat rendered the command's ShortHelp, the
// "Manage autonomous goals" panel from the report.
func TestHandleSlashCommand_B1_GoalObjectiveWithTrailingQuestionMark(t *testing.T) {
	const line = "/goal:next:last Investigate possible crash on bg_exec end of execution that could crash goa - possible race ?"
	const objective = "Investigate possible crash on bg_exec end of execution that could crash goa - possible race ?"

	mode := goal.NewGoalMode(nil, nil, nil, nil)
	queue := core.NewGoalQueueStore(filepath.Join(t.TempDir(), "q.json"))
	registry := core.NewCommandRegistry()
	if err := registry.Register(&commands.GoalCommand{Mode: mode, Queue: queue}); err != nil {
		t.Fatalf("register goal command: %v", err)
	}

	chat := tui.NewChatViewport()
	a := &App{
		subs: &subsystems{
			cfg:       &config.Config{},
			chat:      chat,
			cmdRouter: core.NewCommandRouter(registry, core.NewDocEngine(registry)),
			footer:    tui.NewFooter(),
			statusMsg: tui.NewStatusMsg(),
			tuiEngine: tui.NewTUI(&testTerminal{w: 100, h: 30}),
		},
	}

	a.handleSlashCommand(line)

	rendered := strings.Join(chat.Render(120), "\n")
	if strings.Contains(rendered, "Manage autonomous goals") {
		t.Fatalf("short-help panel rendered instead of creating the goal:\n%s", rendered)
	}

	queued, err := queue.Read()
	if err != nil {
		t.Fatalf("read queue: %v", err)
	}
	if len(queued) != 1 {
		t.Fatalf("queue = %+v, want exactly 1 goal (rendered output:\n%s)", queued, rendered)
	}
	if queued[0].Objective != objective {
		t.Errorf("objective = %q, want %q", queued[0].Objective, objective)
	}
	if !strings.Contains(rendered, "Investigate possible crash") {
		t.Errorf("confirmation does not mention the goal (rendered output:\n%s)", rendered)
	}
}
