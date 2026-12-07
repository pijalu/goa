// SPDX-License-Identifier: GPL-3.0-or-later

package core

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/event"
)

// Notify delivers a host-originated notice (background-process completion)
// to the agent. Two delivery shapes, one per agent state:
//   - busy: queued as tagged steering, woven into the running turn at the
//     next round boundary — the agent keeps working and is told in-flight;
//   - idle: a system-originated turn starts, without the guardrail resets a
//     genuine user turn performs.
// In both shapes the notice reaches history tagged "category:
// system-notification" so the UI shows a system line, never a user bubble.

// blockingStreamProvider holds its first stream open until released so the
// test can act while the agent is processing; later streams answer at once.
type blockingStreamProvider struct {
	api     provider.Api
	release chan struct{}
	once    sync.Once
}

func (p *blockingStreamProvider) API() provider.Api { return p.api }

func (p *blockingStreamProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		if p.release != nil {
			p.once.Do(func() { <-p.release })
		}
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "done."})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "done"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *blockingStreamProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

// notifyAgent builds a real agent on the given provider and drains its
// output channel so Run never blocks on emission.
func notifyAgent(t *testing.T, p provider.ApiProvider) *agentic.Agent {
	t.Helper()
	provider.RegisterApiProvider(p)
	agent := agentic.NewAgent(agentic.Config{
		Model:        provider.Model{ID: "m", Name: "m", Api: p.API(), Provider: provider.ProviderCustom, InputTypes: []string{"text"}},
		SystemPrompt: "sys",
		Logger:       agentic.NewLogger(agentic.Error),
	})
	go func() {
		for range agent.Output {
		}
	}()
	return agent
}

// waitIdle polls until the manager is no longer running a turn.
func waitIdle(t *testing.T, am *AgentManager, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !am.IsRunning() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("agent manager still running a turn")
}

// lastUserMessage returns the last user-role history message.
func lastUserMessage(h []agentic.Message) (agentic.Message, bool) {
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == agentic.User {
			return h[i], true
		}
	}
	return agentic.Message{}, false
}

// newNotifyManager binds an agent to a fresh manager the way StartSession
// does for the surfaces Notify relies on (steering queue + source).
func newNotifyManager(t *testing.T, agent *agentic.Agent) *AgentManager {
	t.Helper()
	am := NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(10, 10, 10, 10), "")
	am.SetActiveAgentForTest(agent)
	am.SetSteeringQueue(NewSteeringQueue())
	agent.SetSteeringSource(steeringSourceAdapter{am.steering})
	return am
}

// runAgentAsync runs a turn in the background and returns its result channel.
func runAgentAsync(agent *agentic.Agent, input string) <-chan error {
	runErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		runErr <- agent.Run(ctx, input)
	}()
	return runErr
}

// waitProcessing blocks until the agent reports a turn in flight.
func waitProcessing(t *testing.T, agent *agentic.Agent) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !agent.IsProcessing() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !agent.IsProcessing() {
		t.Fatal("agent never started processing")
	}
}

// assertQueuedNotice checks the steering queue holds exactly the notice,
// tagged as a system notification, and leaves it queued.
func assertQueuedNotice(t *testing.T, am *AgentManager, notice string) {
	t.Helper()
	if err := am.Notify(notice); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if got := am.SteeringQueue().Len(); got != 1 {
		t.Fatalf("steering queue Len() = %d, want 1", got)
	}
	entries := am.SteeringQueue().FlushEntries()
	if len(entries) != 1 || entries[0].Text != notice || entries[0].Metadata["category"] != "system-notification" {
		t.Fatalf("queued entry = %+v, want %q tagged as a system notification", entries, notice)
	}
	am.SteeringQueue().AppendTagged(entries[0].Text, entries[0].Metadata)
}

// assertTaggedNotice checks a history message is the notice, still tagged.
func assertTaggedNotice(t *testing.T, msg agentic.Message, notice, where string) {
	t.Helper()
	if msg.Content != notice {
		t.Fatalf("%s: message = %q, want the notice %q", where, msg.Content, notice)
	}
	if msg.Metadata["category"] != "system-notification" {
		t.Errorf("%s: notice lost its system-notification tag: %v", where, msg.Metadata)
	}
}

func TestAgentManager_Notify_BusyQueuesTaggedSteering(t *testing.T) {
	const notice = "[bg_exec] proc-1 finished"

	t.Run("woven at the next round boundary", func(t *testing.T) {
		gate := &gatingProbeTool{name: "alpha", started: make(chan struct{}), release: make(chan struct{})}
		p := &toolCallProvider{api: provider.Api("test-notify-woven-" + time.Now().Format("150405.000000000")), toolName: "alpha"}
		agent := notifyAgentWithTools(t, p, gate)
		am := newNotifyManager(t, agent)

		runErr := runAgentAsync(agent, "keep working")
		<-gate.started // the tool call is executing: the round is open
		assertQueuedNotice(t, am, notice)
		close(gate.release)
		if err := <-runErr; err != nil {
			t.Fatalf("Run: %v", err)
		}

		// Woven after the tool result, never between the call and it, and the
		// agent kept working: the final answer follows in the same turn.
		h := agent.GetHistory()
		want := []agentic.Role{agentic.Assistant, agentic.ToolRole, agentic.User, agentic.Assistant}
		if len(h) < len(want) {
			t.Fatalf("history too short: %+v", h)
		}
		tail := h[len(h)-len(want):]
		for i, r := range want {
			if tail[i].Role != r {
				t.Fatalf("history tail roles = %v, want %v", roleListAgentic(h), want)
			}
		}
		assertTaggedNotice(t, tail[2], notice, "woven notice")
	})

	t.Run("leftover after an externally driven turn is dispatched as a notice turn", func(t *testing.T) {
		p := &blockingStreamProvider{api: provider.Api("test-notify-leftover"), release: make(chan struct{})}
		agent := notifyAgent(t, p)
		am := newNotifyManager(t, agent)

		runErr := runAgentAsync(agent, "keep working")
		waitProcessing(t, agent)
		assertQueuedNotice(t, am, notice)

		close(p.release)
		if err := <-runErr; err != nil {
			t.Fatalf("Run: %v", err)
		}
		// Final round had no tool call, so nothing wove the notice. An
		// externally driven turn (goal driver) hands leftovers to the manager.
		am.DispatchPendingSteering()
		waitIdle(t, am, 5*time.Second)

		last, ok := lastUserMessage(agent.GetHistory())
		if !ok {
			t.Fatal("no user message in history")
		}
		assertTaggedNotice(t, last, notice, "notice turn")
	})
}

// notifyAgentWithTools is notifyAgent with a tool registry, for round-based
// weaving tests.
func notifyAgentWithTools(t *testing.T, p provider.ApiProvider, tools ...agentic.Tool) *agentic.Agent {
	t.Helper()
	provider.RegisterApiProvider(p)
	agent := agentic.NewAgent(agentic.Config{
		Model:        provider.Model{ID: "m", Name: "m", Api: p.API(), Provider: provider.ProviderCustom, InputTypes: []string{"text"}},
		SystemPrompt: "sys",
		Logger:       agentic.NewLogger(agentic.Error),
		Tools:        tools,
	})
	go func() {
		for range agent.Output {
		}
	}()
	return agent
}

func roleListAgentic(h []agentic.Message) []agentic.Role {
	roles := make([]agentic.Role, len(h))
	for i, m := range h {
		roles[i] = m.Role
	}
	return roles
}

func TestAgentManager_Notify_IdleStartsNotifyTurn(t *testing.T) {
	p := &blockingStreamProvider{api: provider.Api("test-notify-idle")}
	agent := notifyAgent(t, p)
	am := NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(10, 10, 10, 10), "")
	am.SetActiveAgentForTest(agent)
	am.mu.Lock()
	am.loopResumeCount = 2
	am.mu.Unlock()

	const notice = "[bg_exec] proc-2 finished"
	if err := am.Notify(notice); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	waitIdle(t, am, 5*time.Second)

	last, ok := lastUserMessage(agent.GetHistory())
	if !ok || last.Content != notice {
		t.Fatalf("history tail = %+v, want the notice as a user-role turn", agent.GetHistory())
	}
	if last.Metadata["category"] != "system-notification" {
		t.Errorf("notice turn lacks system-notification tag: %v", last.Metadata)
	}
	am.mu.Lock()
	count := am.loopResumeCount
	am.mu.Unlock()
	if count != 2 {
		t.Errorf("loopResumeCount = %d, want 2 (a machine event must not reset the loop auto-resume budget)", count)
	}
	if am.SteeringQueue().Len() != 0 {
		t.Errorf("steering queue not empty after idle Notify: %d", am.SteeringQueue().Len())
	}
}

func TestAgentManager_Notify_NoActiveSession(t *testing.T) {
	am := NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(10, 10, 10, 10), "")
	if err := am.Notify("x"); err == nil {
		t.Fatal("Notify without an active session should fail")
	}
}

// noticeOriginRunner records the optional runner hooks runAgentTurn consults.
type noticeOriginRunner struct {
	metaRunner
	resetCalls int
	meta       []map[string]string
}

type metaRunner struct{}

func (metaRunner) Run(ctx context.Context, input string) error { return nil }
func (metaRunner) RunWithImages(ctx context.Context, input string, images []string) error {
	return nil
}
func (r *noticeOriginRunner) RunWithMetadata(ctx context.Context, input string, meta map[string]string) error {
	r.meta = append(r.meta, meta)
	return nil
}
func (r *noticeOriginRunner) ResetLoopStop() { r.resetCalls++ }

// A notify-origin turn carries the notice metadata and skips the runaway-loop
// reset a genuine user turn performs; a user turn behaves as before.
func TestRunAgentTurn_NotifyOrigin_SkipsLoopReset(t *testing.T) {
	am := NewAgentManager(&config.Config{}, nil, nil, nil, event.MakeBus(10, 10, 10, 10), "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	notifyRunner := &noticeOriginRunner{}
	am.runAgentTurnOrigin(ctx, cancel, 1, notifyRunner, "[bg_exec] done", nil, turnOriginNotify,
		map[string]string{"category": "system-notification"})
	if notifyRunner.resetCalls != 0 {
		t.Errorf("notify turn called ResetLoopStop %d times, want 0", notifyRunner.resetCalls)
	}
	if len(notifyRunner.meta) != 1 || notifyRunner.meta[0]["category"] != "system-notification" {
		t.Errorf("notify turn metadata = %v, want the system-notification tag", notifyRunner.meta)
	}

	userRunner := &noticeOriginRunner{}
	am.runAgentTurn(ctx, cancel, 2, userRunner, "hello", nil)
	if userRunner.resetCalls != 1 {
		t.Errorf("user turn called ResetLoopStop %d times, want 1", userRunner.resetCalls)
	}
	if len(userRunner.meta) != 0 {
		t.Errorf("user turn went through RunWithMetadata with %v; only notify turns carry metadata", userRunner.meta)
	}
}
