// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package core

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
)

// gatedCountingProvider holds its first stream open until released and counts
// every Stream call, so a test can tell one turn from several.
type gatedCountingProvider struct {
	api     provider.Api
	release chan struct{}
	once    sync.Once
	calls   atomic.Int32
}

func (p *gatedCountingProvider) API() provider.Api { return p.api }

func (p *gatedCountingProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.calls.Add(1)
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		p.once.Do(func() { <-p.release })
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "ok"})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "ok"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *gatedCountingProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

// waitStreamInFlight waits until the claimed turn is inside its first stream,
// which is what makes the assertions below race-free and deterministic.
func waitStreamInFlight(t *testing.T, p *gatedCountingProvider) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for p.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the claimed turn never reached the provider")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// claimedTurns is the number of manager-owned turns: claimTurn is the only
// place that bumps cancelGen.
func claimedTurns(am *AgentManager) int {
	am.mu.Lock()
	defer am.mu.Unlock()
	return am.cancelGen
}

// A bg_exec completion notice arrives on the process's exit goroutine, so when
// several background processes finish at the same moment those Notify calls land
// concurrently. The idle test and the turn claim must be ONE atomic step: with
// the two in separate critical sections every caller saw an idle agent, started
// its own turn, and the resulting concurrent agent.Run calls raced one history —
// a bg_exec completion that crashes goa. Exactly one turn may be claimed; the
// rest queue as tagged steering and are woven into it.
func TestAgentManager_ConcurrentCompletionsClaimOneTurn(t *testing.T) {
	const completions = 6
	p := &gatedCountingProvider{api: provider.Api("test-notify-concurrent-" + time.Now().Format("150405.000000000")), release: make(chan struct{})}
	agent := notifyAgent(t, p)
	am := newNotifyManager(t, agent)

	var wg sync.WaitGroup
	for i := 0; i < completions; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := am.Notify(fmt.Sprintf("[bg_exec] proc-%d finished", i)); err != nil {
				t.Errorf("Notify %d: %v", i, err)
			}
		}(i)
	}
	wg.Wait()
	waitStreamInFlight(t, p)

	if got := claimedTurns(am); got != 1 {
		t.Errorf("simultaneous completions claimed %d turns, want 1", got)
	}
	if got := am.SteeringQueue().Len(); got != completions-1 {
		t.Errorf("steering holds %d notices, want %d queued instead of extra turns", got, completions-1)
	}

	close(p.release)
	waitIdle(t, am, 5*time.Second)

	// Nothing lost, nothing duplicated: every completion was delivered exactly
	// once, whether woven into the running turn or dispatched as a notice turn.
	want := make(map[string]int, completions)
	for i := 0; i < completions; i++ {
		want[fmt.Sprintf("[bg_exec] proc-%d finished", i)] = 1
	}
	waitOccurrences(t, agent, want)
}

// A completion notice racing a typed message must not start two turns either:
// the loser queues, whichever it is. Before the atomic claim both entries tested
// "idle" independently and both started a turn.
func TestAgentManager_NoticeRacingUserInputClaimsOneTurn(t *testing.T) {
	const rounds = 8
	p := &gatedCountingProvider{api: provider.Api("test-notify-vs-user-" + time.Now().Format("150405.000000000")), release: make(chan struct{})}
	agent := notifyAgent(t, p)
	am := newNotifyManager(t, agent)

	var wg sync.WaitGroup
	for i := 0; i < rounds; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := am.Notify("[bg_exec] proc-1 finished"); err != nil {
				t.Errorf("Notify: %v", err)
			}
		}()
		go func(i int) {
			defer wg.Done()
			if err := am.SendUserInput(fmt.Sprintf("typed %d while it exited", i)); err != nil {
				t.Errorf("SendUserInput: %v", err)
			}
		}(i)
	}
	wg.Wait()
	waitStreamInFlight(t, p)

	if got := claimedTurns(am); got != 1 {
		t.Errorf("a completion notice racing typed input claimed %d turns, want 1", got)
	}
	if got := am.SteeringQueue().Len(); got != 2*rounds-1 {
		t.Errorf("steering holds %d entries, want %d (nothing dropped)", got, 2*rounds-1)
	}

	close(p.release)
	waitIdle(t, am, 10*time.Second)

	// Typed input keeps its precedence, and nothing is lost or duplicated: each
	// unique text below was submitted once, so it must appear exactly once in
	// history — woven mid-turn, or joined into the leftover steering dispatch.
	want := map[string]int{"[bg_exec] proc-1 finished": rounds}
	for i := 0; i < rounds; i++ {
		want[fmt.Sprintf("typed %d while it exited", i)] = 1
	}
	waitOccurrences(t, agent, want)
}

// waitOccurrences polls history until every text occurs the expected number of
// times. Delivery of leftover steering happens on a turn goroutine after
// am.running clears, so the count is eventually-consistent rather than
// immediate.
func waitOccurrences(t *testing.T, agent *agentic.Agent, want map[string]int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var last string
	for {
		text := allHistoryText(agent)
		last = text
		ok := true
		for wantText, n := range want {
			if got := strings.Count(text, wantText); got != n {
				ok = false
				break
			}
		}
		if ok {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for wantText, n := range want {
		if got := strings.Count(last, wantText); got != n {
			t.Errorf("%q appears %d times in history, want %d", wantText, got, n)
		}
	}
}

// allHistoryText joins the history for coarse presence checks.
func allHistoryText(agent *agentic.Agent) string {
	var b strings.Builder
	for _, m := range agent.GetHistory() {
		b.WriteString(m.Content)
		b.WriteString("\n")
	}
	return b.String()
}
