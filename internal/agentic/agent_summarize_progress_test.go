// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

func summarizeProgressEvents(events []OutputEvent) []OutputEvent {
	var progress []OutputEvent
	for _, ev := range events {
		if ev.Type == EventCompactionProgress {
			progress = append(progress, ev)
		}
	}
	return progress
}

func TestSummarizeHistory_EmitsLiveTokenProgress(t *testing.T) {
	p := &scriptedStreamProvider{
		api: provider.Api(fmt.Sprintf("summarize-progress-%d", testProviderCounter.Add(1))),
		steps: []scriptedStreamStep{{
			events: []provider.AssistantMessageEvent{
				{Type: provider.EventTextDelta, Delta: "condensed "},
				{Type: provider.EventTextDelta, Delta: "conversation summary"},
			},
		}},
	}
	provider.RegisterApiProvider(p)
	agent := summarizeRetryAgent(t, p, 0)
	obs := &mockEventObserver{}
	agent.AddObserver(obs)

	summary, _, err := agent.summarizeHistory(context.Background())
	if err != nil {
		t.Fatalf("summarizeHistory: %v", err)
	}

	progress := summarizeProgressEvents(obs.Events())
	if len(progress) == 0 {
		t.Fatal("summarize emitted no live progress events")
	}
	last := progress[len(progress)-1]
	if last.Timings == nil {
		t.Fatal("summarize progress has no token timings")
	}
	if got, want := last.Timings.PredictedN, estimateTokens(summary); got != want {
		t.Errorf("generated tokens = %d, want estimate %d for completed summary", got, want)
	}
	if last.Timings.PredictedMs < 0 {
		t.Errorf("elapsed ms = %f, want non-negative", last.Timings.PredictedMs)
	}
	for _, ev := range obs.Events() {
		if ev.Type == EventContent {
			t.Errorf("summarize checkpoint leaked into ordinary content: %#v", ev)
		}
		if ev.Type == EventTokenStats {
			t.Errorf("live summarize progress must not alter turn token stats: %#v", ev)
		}
	}
}

// TestSummarizeHistory_ProgressTextCarriesSummarySnapshot pins the live preview
// contract: EventCompactionProgress.Text carries the current attempt's
// accumulated summary snapshot so bottom-chrome consumers can render the text
// stream directly without stitching deltas (and without ever emitting it as
// ordinary chat content).
func TestSummarizeHistory_ProgressTextCarriesSummarySnapshot(t *testing.T) {
	p := &scriptedStreamProvider{
		api: provider.Api(fmt.Sprintf("summarize-text-snapshot-%d", testProviderCounter.Add(1))),
		steps: []scriptedStreamStep{{
			events: []provider.AssistantMessageEvent{
				{Type: provider.EventTextDelta, Delta: "## Current Work\n"},
				{Type: provider.EventTextDelta, Delta: "streaming summary body"},
			},
		}},
	}
	provider.RegisterApiProvider(p)
	agent := summarizeRetryAgent(t, p, 0)
	obs := &mockEventObserver{}
	agent.AddObserver(obs)

	summary, _, err := agent.summarizeHistory(context.Background())
	if err != nil {
		t.Fatalf("summarizeHistory: %v", err)
	}
	const wantSummary = "## Current Work\nstreaming summary body"
	if summary != wantSummary {
		t.Fatalf("summary = %q, want %q", summary, wantSummary)
	}

	progress := summarizeProgressEvents(obs.Events())
	if len(progress) < 2 {
		t.Fatalf("progress events = %d, want start + final snapshots", len(progress))
	}
	if progress[0].Text != "" {
		t.Errorf("stream-start progress Text = %q, want empty snapshot", progress[0].Text)
	}
	if got := progress[len(progress)-1].Text; got != wantSummary {
		t.Errorf("final progress Text = %q, want full summary snapshot %q", got, wantSummary)
	}
	for i, ev := range progress {
		if !strings.HasPrefix(wantSummary, ev.Text) {
			t.Errorf("progress[%d].Text = %q is not a prefix of final summary (must be cumulative snapshot)", i, ev.Text)
		}
	}
}

func TestConsumeSummarizeStream_CancelWhileIdle(t *testing.T) {
	agent := NewAgent(Config{})
	stream := provider.NewAssistantMessageEventStream(1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := agent.consumeSummarizeStream(ctx, stream)
		done <- err
	}()

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("consumeSummarizeStream error = %v, want context.Canceled", err)
		}
	case <-time.After(250 * time.Millisecond):
		stream.Cancel()
		t.Fatal("idle summarize stream did not return after context cancellation")
	}
}

func TestSummarizeHistory_RetryProgressResetsFailedAttempt(t *testing.T) {
	p := &scriptedStreamProvider{
		api: provider.Api(fmt.Sprintf("summarize-progress-retry-%d", testProviderCounter.Add(1))),
		steps: []scriptedStreamStep{
			{events: []provider.AssistantMessageEvent{
				{Type: provider.EventTextDelta, Delta: "a much longer partial answer from the failed attempt"},
				{Type: provider.EventError, Error: rateLimitErrWithRetry(1)},
			}},
			{events: []provider.AssistantMessageEvent{
				{Type: provider.EventTextDelta, Delta: "fresh"},
			}},
		},
	}
	provider.RegisterApiProvider(p)
	agent := summarizeRetryAgent(t, p, 1)
	obs := &mockEventObserver{}
	agent.AddObserver(obs)

	summary, _, err := agent.summarizeHistory(context.Background())
	if err != nil {
		t.Fatalf("summarizeHistory: %v", err)
	}
	progress := summarizeProgressEvents(obs.Events())
	if len(progress) < 2 {
		t.Fatalf("progress events = %d, want failed and retried attempts", len(progress))
	}
	last := progress[len(progress)-1]
	if last.Timings == nil {
		t.Fatal("last summarize progress has no token timings")
	}
	if got, want := last.Timings.PredictedN, estimateTokens(summary); got != want {
		t.Errorf("retry generated tokens = %d, want fresh-attempt estimate %d (failed attempt must not accumulate)", got, want)
	}
	if last.Text != summary || summary != "fresh" {
		t.Errorf("retry final Text = %q (summary %q), want fresh attempt summary only", last.Text, summary)
	}
	retryIdx := -1
	for i, ev := range progress {
		if ev.Text == "fresh" {
			retryIdx = i
			break
		}
	}
	if retryIdx < 0 {
		t.Fatalf("no progress snapshot carried the retried text %q; texts=%q", "fresh", progressTexts(progress))
	}
	for i := retryIdx; i < len(progress); i++ {
		if strings.Contains(progress[i].Text, "failed attempt") {
			t.Errorf("progress[%d] after retry mixed failed-attempt text into new attempt: %q", i, progress[i].Text)
		}
	}
}

func progressTexts(events []OutputEvent) []string {
	out := make([]string, len(events))
	for i, ev := range events {
		out[i] = ev.Text
	}
	return out
}
