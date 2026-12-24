// SPDX-License-Identifier: GPL-3.0-or-later

package multiagent

import (
	"context"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	gorole "github.com/pijalu/goa/internal/role"
)

func TestReviewGateEvaluateSignalAndTriggerContext(t *testing.T) {
	var sawMain string
	g := &ReviewGate{
		Triggers:  []string{"turn_end"},
		Quorum:    "all",
		Reviewers: []string{"r1"},
		RunFn: func(ctx context.Context, role string) (string, error) {
			sig, ok := TriggerSignalFromContext(ctx)
			if !ok {
				t.Error("TriggerSignalFromContext missing in RunFn ctx")
			}
			sawMain = sig.MainOutput
			return "ok\nVERDICT: APPROVE", nil
		},
		Deliver: func(context.Context, ReviewRoundResult) {
			t.Error("EvaluateSignal must not invoke Deliver")
		},
	}
	res, ran := g.EvaluateSignal(context.Background(), TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 3, MainOutput: "main text"})
	if !ran || !res.Pass || sawMain != "main text" {
		t.Fatalf("EvaluateSignal = ran=%v pass=%v sawMain=%q", ran, res.Pass, sawMain)
	}
	// HandleSignal still delivers non-cancelled results.
	delivered := 0
	g.Deliver = func(context.Context, ReviewRoundResult) { delivered++ }
	if !g.HandleSignal(context.Background(), TriggerSignal{Kind: KindTurnBoundary, TurnIndex: 4, MainOutput: "more"}) || delivered != 1 {
		t.Fatalf("HandleSignal delivered=%d", delivered)
	}
}

func TestDeliverReviewFeedbackRespectsContextAndNeverRewritesHistory(t *testing.T) {
	orch := NewForegroundOrchestrator(NewAgentPool(testModel("m"), provider.StreamOptions{}, nil))
	bus := agentic.NewAgentBus()
	inbox, err := bus.Register(gorole.Main)
	if err != nil {
		t.Fatalf("register main: %v", err)
	}
	orch.SetAgentBus(bus)

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := orch.DeliverReviewFeedback(cctx, "should not arrive"); err == nil {
		t.Fatal("cancelled ctx must not deliver feedback")
	}
	select {
	case m := <-inbox:
		t.Fatalf("message delivered on cancelled ctx: %+v", m)
	default:
	}

	if err := orch.DeliverReviewFeedback(context.Background(), "fix the leak"); err != nil {
		t.Fatalf("DeliverReviewFeedback: %v", err)
	}
	m := <-inbox
	if m.From != gorole.Companion || m.To != gorole.Main || !strings.Contains(m.Content, "fix the leak") {
		t.Fatalf("unexpected bus feedback message: %+v", m)
	}
}
