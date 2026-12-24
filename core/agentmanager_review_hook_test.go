// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/goal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/event"
)

func TestTurnReviewHookSignalsTurnFactsGoalTurnFlagAndSkipsCancel(t *testing.T) {
	am := NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(16, 16, 16, 16), "")
	type hookCall struct {
		ev     TurnReviewEvent
		ctxErr error
	}
	ch := make(chan hookCall, 8)
	staleCalls := make(chan struct{}, 8)
	am.SetTurnReviewHook(func(context.Context, TurnReviewEvent) {
		staleCalls <- struct{}{}
	})
	am.SetTurnReviewHook(func(ctx context.Context, ev TurnReviewEvent) {
		ch <- hookCall{ev: ev, ctxErr: ctx.Err()}
	})

	emitTool := func(id, name, result string) {
		am.OnEvent(agentic.OutputEvent{Type: agentic.EventToolCall, ToolName: name, ToolCallID: id, ToolInput: `{"path":"a.go"}`})
		am.OnEvent(agentic.OutputEvent{Type: agentic.EventToolResult, ToolName: name, ToolCallID: id, ToolResult: result})
	}

	// Interactive turn with successful write -> GoalTurn=false, FileEdited=true.
	rel := am.TrackTurnRunContext(context.Background())
	emitTool("c1", "write", "File written")
	am.OnEvent(agentic.OutputEvent{Type: agentic.EventContent, Role: agentic.Assistant, Text: "implemented feature"})
	am.OnEvent(agentic.OutputEvent{Type: agentic.EventEnd})
	rel()

	var got hookCall
	select {
	case got = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("turn review hook did not fire")
	}
	if got.ctxErr != nil {
		t.Fatalf("review hook ctx already cancelled at turn end: %v", got.ctxErr)
	}
	if got.ev.GoalTurn || !got.ev.FileEdited || got.ev.TurnIndex == 0 || got.ev.MainOutput != "implemented feature" {
		t.Fatalf("unexpected interactive TurnReviewEvent: %+v", got.ev)
	}

	// Goal continuation turn with failed edit -> GoalTurn=true, FileEdited=false.
	rel = am.TrackTurnRunContext(WithGoalTurnContext(context.Background()))
	emitTool("c2", "edit", "Error: permission denied")
	am.OnEvent(agentic.OutputEvent{Type: agentic.EventEnd})
	rel()
	select {
	case got = <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("goal turn review hook did not fire")
	}
	if !got.ev.GoalTurn || got.ev.FileEdited {
		t.Fatalf("unexpected goal TurnReviewEvent: %+v", got.ev)
	}

	// Cancelled turn context never triggers a review.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	rel = am.TrackTurnRunContext(cctx)
	am.OnEvent(agentic.OutputEvent{Type: agentic.EventEnd})
	rel()
	select {
	case got = <-ch:
		t.Fatalf("cancelled turn triggered review: %+v", got.ev)
	case <-time.After(40 * time.Millisecond):
	}
	select {
	case <-staleCalls:
		t.Fatal("SetTurnReviewHook stacked instead of replacing old hook")
	default:
	}
}

type goalTurnCtxRunner struct{ sawGoalTurn bool }

func (r *goalTurnCtxRunner) Run(ctx context.Context, _ string) error {
	r.sawGoalTurn = IsGoalTurnContext(ctx)
	return nil
}

func TestGoalDriverRunTurnMarksGoalTurnContext(t *testing.T) {
	r := &goalTurnCtxRunner{}
	d := &GoalDriver{Agent: r}
	if err := d.runTurn(context.Background(), &goal.GoalSnapshot{GoalID: "g1", Objective: "obj"}); err != nil {
		t.Fatalf("runTurn: %v", err)
	}
	if !r.sawGoalTurn {
		t.Fatal("GoalDriver continuation turn context was not marked as goal turn")
	}
}
