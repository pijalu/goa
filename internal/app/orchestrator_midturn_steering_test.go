// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/core/orchestrator"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/multiagent"
)

var steeringProbeProviderSeq atomic.Uint64

type steeringProbeTurn struct {
	toolName   string
	toolCallID string
	argsJSON   string
	text       string
}

type steeringProbeRequest struct {
	modelID        string
	messages       []provider.Message
	promptCacheKey string
	cacheSeqID     string
}

// steeringProbeProvider is a real provider.ApiProvider (so agentic.Agent runs
// its full stream/tool loop through it) that records every incoming request's
// wire messages and cache identity options for prefix/tail assertions.
type steeringProbeProvider struct {
	api provider.Api

	mu      sync.Mutex
	scripts map[string][]steeringProbeTurn
	nextIdx map[string]int
	reqs    []steeringProbeRequest
}

func newSteeringProbeProvider() *steeringProbeProvider {
	return &steeringProbeProvider{
		api:     provider.Api(fmt.Sprintf("steer-probe-%d", steeringProbeProviderSeq.Add(1))),
		scripts: map[string][]steeringProbeTurn{},
		nextIdx: map[string]int{},
	}
}

func (p *steeringProbeProvider) API() provider.Api { return p.api }

func (p *steeringProbeProvider) model(id string) provider.Model {
	return provider.Model{
		ID:         id,
		Name:       id,
		Api:        p.api,
		Provider:   provider.ProviderCustom,
		InputTypes: []string{"text"},
		BaseURL:    "http://steer-probe.invalid/v1/chat/completions",
	}
}

func (p *steeringProbeProvider) script(modelID string, turns ...steeringProbeTurn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scripts[modelID] = append(p.scripts[modelID], turns...)
}

func (p *steeringProbeProvider) requests() []steeringProbeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]steeringProbeRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func (p *steeringProbeProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	turn := p.popTurnAndRecord(model.ID, ctx.Messages, opts)
	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		if turn.toolName != "" {
			block := provider.ContentBlock{
				Type:          provider.ContentBlockToolCall,
				ToolCallID:    turn.toolCallID,
				ToolName:      turn.toolName,
				ToolArguments: turn.argsJSON,
			}
			result.Push(provider.AssistantMessageEvent{Type: provider.EventToolCallStart, ContentIndex: 0, ToolCall: &block})
			result.Push(provider.AssistantMessageEvent{Type: provider.EventToolCallEnd, ContentIndex: 0, ToolCall: &block})
			result.End(&provider.AssistantMessage{Content: []provider.ContentBlock{block}, StopReason: provider.StopReasonToolCall})
			return
		}
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: turn.text})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0, Content: turn.text})
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: turn.text}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *steeringProbeProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.BuildSimpleOptions(model, opts))
}

func (p *steeringProbeProvider) popTurnAndRecord(modelID string, msgs []provider.Message, opts provider.StreamOptions) steeringProbeTurn {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, steeringProbeRequest{
		modelID:        modelID,
		messages:       cloneSteeringMessages(msgs),
		promptCacheKey: opts.PromptCacheKey,
		cacheSeqID:     opts.CacheSeqID,
	})
	turns := p.scripts[modelID]
	idx := p.nextIdx[modelID]
	p.nextIdx[modelID] = idx + 1
	if len(turns) == 0 {
		return steeringProbeTurn{text: "probe default done"}
	}
	if idx >= len(turns) {
		return turns[len(turns)-1]
	}
	return turns[idx]
}

func cloneSteeringMessages(in []provider.Message) []provider.Message {
	out := make([]provider.Message, len(in))
	for i, m := range in {
		cp := m
		cp.Content = append([]schema.ContentBlock(nil), m.Content...)
		out[i] = cp
	}
	return out
}

type steeringProbeTool struct {
	mu   sync.Mutex
	name string
	hook func()
}

func newSteeringProbeTool(name string) *steeringProbeTool {
	return &steeringProbeTool{name: name}
}

func (t *steeringProbeTool) Schema() agentic.ToolSchema {
	return agentic.ToolSchema{
		Name:        t.name,
		Description: "steering probe tool",
		Schema:      map[string]any{"type": "object", "properties": map[string]any{}},
	}
}

func (t *steeringProbeTool) setHook(fn func()) {
	t.mu.Lock()
	t.hook = fn
	t.mu.Unlock()
}

func (t *steeringProbeTool) Execute(string) (string, error) {
	t.mu.Lock()
	fn := t.hook
	t.mu.Unlock()
	if fn != nil {
		fn()
	}
	return "probe tool ok", nil
}

func (t *steeringProbeTool) IsRetryable(error) bool { return false }

type steeringAdapterFixture struct {
	adapter *OrchestratorAdapter
	oCfg    config.OrchestratorConfig
	rt      *orchestrator.Runtime
	fac     *runtimeAgentFactory
	prov    *steeringProbeProvider
	tool    *steeringProbeTool
	modelID string
}

const steeringProbeToolName = "mock_probe_tool"

func newSteeringAdapterFixture(t *testing.T, prov *steeringProbeProvider, tool *steeringProbeTool) *steeringAdapterFixture {
	t.Helper()
	if _, exists := provider.GetApiProvider(prov.API()); !exists {
		provider.RegisterApiProvider(prov)
	}
	mdl := prov.model("mock-model")
	opts := provider.StreamOptions{
		RetryPolicy: &provider.RetryPolicy{Mode: provider.RetryModeNormal, MaxRetries: 1, Codes: []string{}},
	}
	pool := multiagent.NewAgentPool(mdl, opts, []agentic.Tool{tool})
	pool.ModelFactory = func(string) (provider.Model, error) { return mdl, nil }
	cfg := &config.Config{ActiveProvider: "mock", ActiveModel: "mock-model"}
	pool.SetGoaConfig(cfg)
	adapter := NewOrchestratorAdapter(pool, cfg, "")

	oCfg := config.OrchestratorConfig{
		Roles: map[string]config.OrchestratorRole{
			"orchestrator": {Model: "mock-model", AllowedTools: []string{tool.name}},
			"executor":     {Model: "mock-model", AllowedTools: []string{tool.name}},
		},
		Pool:     config.OrchestratorPoolConfig{MaxTotalAgents: 8},
		Defaults: config.OrchestratorDefaultsConfig{Topology: "hub"},
	}
	var rt *orchestrator.Runtime
	fac := newRuntimeAgentFactory(adapter, oCfg, &rt)
	bpool := orchestrator.NewBoundedAgentPool(oCfg, fac.build)
	var err error
	rt, err = orchestrator.NewRuntime(oCfg, bpool, nil, t.TempDir())
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() {
		for _, h := range rt.Pool().Live() {
			rt.Pool().Release(h)
		}
		rt.Stop()
	})
	return &steeringAdapterFixture{adapter: adapter, oCfg: oCfg, rt: rt, fac: fac, prov: prov, tool: tool, modelID: "mock-model"}
}

func (fx *steeringAdapterFixture) newObservedHandle(t *testing.T, role, id string) (*orchestrator.AgentHandle, *agentic.Agent) {
	t.Helper()
	maCfg := fx.fac.agentConfig(role, fx.modelID)
	agent, err := fx.fac.acquire(role, maCfg, role != fx.fac.coordinatorRole())
	if err != nil {
		t.Fatalf("acquire(%s): %v", role, err)
	}
	h := fx.fac.newHandle(role, fx.modelID, agent, maCfg)
	h.ID = id
	removeObs := agent.AddObserver(agentic.OutputObserverFunc(func(ev agentic.OutputEvent) {
		applyOutputEvent(h, fx.rt, ev)
	}))
	t.Cleanup(removeObs)
	return h, agent
}

func messageTextContent(m provider.Message) string {
	var b strings.Builder
	for _, c := range m.Content {
		if c.Type == provider.ContentBlockText {
			b.WriteString(c.Text)
		}
	}
	return b.String()
}

func countWireUserText(msgs []provider.Message, text string) int {
	n := 0
	for _, m := range msgs {
		if m.Role == provider.RoleUser && strings.Contains(messageTextContent(m), text) {
			n++
		}
	}
	return n
}

func assertStrictPrefixMessages(t *testing.T, earlier, later []provider.Message) {
	t.Helper()
	if len(later) < len(earlier) {
		t.Fatalf("later request has %d messages, earlier has %d — history shrank (rewrite)", len(later), len(earlier))
	}
	for i := range earlier {
		if !reflect.DeepEqual(earlier[i], later[i]) {
			t.Errorf("message[%d] rewritten between requests — append-only cache rule violated:\nearlier=%+v\nlater=%+v", i, earlier[i], later[i])
			return
		}
	}
}

func assertRequestTailHasSteering(t *testing.T, req steeringProbeRequest, wantText string) {
	t.Helper()
	msgs := req.messages
	if len(msgs) < 3 {
		t.Fatalf("round-2 request has %d messages, want >=3 (prompt, tool call/result, steering)", len(msgs))
	}
	last := msgs[len(msgs)-1]
	if last.Role != provider.RoleUser || messageTextContent(last) != wantText {
		t.Fatalf("round-2 messages tail role=%v text=%q, want user message with exact steering %q (messages: %+v)", last.Role, messageTextContent(last), wantText, msgs)
	}
	if prev := msgs[len(msgs)-2]; prev.Role != provider.RoleToolResult {
		t.Errorf("message before steering tail has role %v, want tool result (steering must land AFTER round-1 assistant/tool messages)", prev.Role)
	}
}

func assertDrainedHistorySteering(t *testing.T, history []agentic.Message, wantText string) {
	t.Helper()
	found := 0
	lastIdx := -1
	for i, m := range history {
		if m.Role == agentic.User && m.Content == wantText {
			found++
			lastIdx = i
		}
	}
	if found != 1 {
		t.Fatalf("agent history contains %d user messages with exact content %q, want 1", found, wantText)
	}
	m := history[lastIdx]
	if m.Metadata["steering_drained"] != "true" {
		t.Errorf("history message %q Metadata[steering_drained] = %q, want \"true\"", wantText, m.Metadata["steering_drained"])
	}
	if lastIdx == 0 || history[lastIdx-1].Role != agentic.ToolRole {
		role := agentic.Role("")
		if lastIdx > 0 {
			role = history[lastIdx-1].Role
		}
		t.Errorf("message before drained steering in history has role %v, want tool result (tail after tool round)", role)
	}
}

func drainSubscribedRuntimeEvents(ch <-chan orchestrator.Event) []orchestrator.Event {
	var out []orchestrator.Event
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}

func countRuntimeSteeringDrained(events []orchestrator.Event) int {
	n := 0
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentSteeringDrained {
			n++
		}
	}
	return n
}

func TestOrchestratorAdapter_MidTurnSteeringWovenIntoProviderRequest(t *testing.T) {
	t.Run("coordinator_role", testMidTurnSteeringCoordinatorRole)
	t.Run("specialist_role", testMidTurnSteeringSpecialistRole)
}

func testMidTurnSteeringCoordinatorRole(t *testing.T) {
	runMidTurnSteeringRoleCase(t, "orchestrator")
}

func testMidTurnSteeringSpecialistRole(t *testing.T) {
	runMidTurnSteeringRoleCase(t, "executor")
}

func runMidTurnSteeringRoleCase(t *testing.T, role string) {
	prov := newSteeringProbeProvider()
	tool := newSteeringProbeTool(steeringProbeToolName)
	fx := newSteeringAdapterFixture(t, prov, tool)

	prov.script(fx.modelID,
		steeringProbeTurn{toolName: tool.name, toolCallID: "call-r1", argsJSON: "{}"},
		steeringProbeTurn{text: "round two answer"},
	)
	h, agent := fx.newObservedHandle(t, role, role+"-1")
	sub := fx.rt.Subscribe()

	// Pre-turn steering must still go through RunTurn's prompt prefix path and
	// be disjoint from the mid-turn SteeringSource drain during agent.Run.
	h.Steer("pre-turn note")
	tool.setHook(func() { h.Steer("focus on github") })
	keyBefore := agent.CacheKey()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.RunTurn(ctx, "base task for "+role); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if keyAfter := agent.CacheKey(); keyAfter != keyBefore {
		t.Errorf("agent CacheKey rotated across mid-turn append (%q -> %q) — cache identity should stay stable on append", keyBefore, keyAfter)
	}

	reqs := prov.requests()
	if len(reqs) != 2 {
		t.Fatalf("provider requests = %d, want 2 (tool round + answer round)", len(reqs))
	}
	assertStrictPrefixMessages(t, reqs[0].messages, reqs[1].messages)
	assertRequestTailHasSteering(t, reqs[1], "focus on github")

	if n := countWireUserText(reqs[0].messages, "pre-turn note"); n != 1 {
		t.Errorf("round-1 prompt user messages containing pre-turn note = %d, want 1", n)
	}
	if n := countWireUserText(reqs[1].messages, "pre-turn note"); n != 1 {
		t.Errorf("round-2 messages containing pre-turn note = %d, want 1 (pre-turn prompt prefix must not duplicate)", n)
	}
	assertCacheIdentityAppendOnly(t, reqs[0], reqs[1])
	assertDrainedHistorySteering(t, agent.GetHistory(), "focus on github")
	assertFreshAgentCacheKeyDistinct(t, fx, role, agent.CacheKey(), reqs[1].cacheSeqID)
	assertLiveDrainedEventEmittedOnce(t, sub, h, "focus on github")
}

func assertCacheIdentityAppendOnly(t *testing.T, r1, r2 steeringProbeRequest) {
	t.Helper()
	if r1.cacheSeqID == "" || r2.cacheSeqID != r1.cacheSeqID {
		t.Errorf("CacheSeqID changed across append-only turn (%q -> %q), want non-empty stable sequence id", r1.cacheSeqID, r2.cacheSeqID)
	}
	if r1.promptCacheKey == "" || r2.promptCacheKey != r1.promptCacheKey {
		t.Errorf("PromptCacheKey changed across append-only turn (%q -> %q), want stable key", r1.promptCacheKey, r2.promptCacheKey)
	}
}

func assertFreshAgentCacheKeyDistinct(t *testing.T, fx *steeringAdapterFixture, role, firstKey, firstSeqID string) {
	t.Helper()
	// A different agent context (diverging history) must never reuse the first
	// agent's cache identity on the wire (Hard Rule 7).
	fx.prov.script(fx.modelID, steeringProbeTurn{text: "other reply"})
	h2, agent2 := fx.newObservedHandle(t, role, role+"-other")
	if agent2.CacheKey() == firstKey {
		t.Errorf("distinct agent contexts share CacheKey %q (Hard Rule 7 violation)", firstKey)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h2.RunTurn(ctx, "independent task"); err != nil {
		t.Fatalf("other handle RunTurn: %v", err)
	}
	all := fx.prov.requests()
	last := all[len(all)-1]
	if last.cacheSeqID == "" || last.cacheSeqID == firstSeqID {
		t.Errorf("fresh agent wire CacheSeqID = %q, want non-empty and distinct from %q", last.cacheSeqID, firstSeqID)
	}
}

func assertLiveDrainedEventEmittedOnce(t *testing.T, sub <-chan orchestrator.Event, h *orchestrator.AgentHandle, wantText string) {
	t.Helper()
	events := drainSubscribedRuntimeEvents(sub)
	var found []orchestrator.Event
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentSteeringDrained {
			found = append(found, ev)
		}
		if ev.Type == orchestrator.EventAgentMessage && strings.Contains(orchStr(ev.Payload, "text"), wantText) {
			t.Errorf("steering text %q also emitted as assistant EventAgentMessage (assistant duplication)", wantText)
		}
	}
	if len(found) != 1 {
		t.Fatalf("live EventAgentSteeringDrained events = %d, want exactly 1 (events: %d total)", len(found), len(events))
	}
	if found[0].AgentID != h.ID || found[0].Role != h.Role || orchStr(found[0].Payload, "text") != wantText {
		t.Errorf("EventAgentSteeringDrained = id:%q role:%q text:%q, want id:%q role:%q text:%q",
			found[0].AgentID, found[0].Role, orchStr(found[0].Payload, "text"), h.ID, h.Role, wantText)
	}
}

func TestOrchestratorAdapter_ForwardsSteeringDrainedUserContent(t *testing.T) {
	t.Run("user_steering_drained_forwarded_once_before_assistant_filter", testApplyOutputEventForwardsSteeringDrained)
	t.Run("other_user_and_assistant_events_unchanged", testApplyOutputEventUserFilterControls)
}

func testApplyOutputEventForwardsSteeringDrained(t *testing.T) {
	rt, store, sub := newFileBackedAdapterRuntime(t)
	h := orchestrator.NewAgentHandle("o-1", "orchestrator", "m")

	applyOutputEvent(h, rt, agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateContent, Role: agentic.User,
		Text: "focus on github", Metadata: map[string]string{"steering_drained": "true"},
	})
	applyOutputEvent(h, rt, agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateContent, Role: agentic.Assistant, Text: "assistant answer",
	})
	rt.Stop()

	live := drainSubscribedRuntimeEvents(sub)
	if n := countRuntimeSteeringDrained(live); n != 1 {
		t.Errorf("live EventAgentSteeringDrained count = %d, want 1 (drained user EventContent dropped or duplicated; events: %v)", n, liveTypes(live))
	} else {
		ev := firstSteeringDrainedEvent(live)
		if ev.AgentID != "o-1" || ev.Role != "orchestrator" || orchStr(ev.Payload, "text") != "focus on github" {
			t.Errorf("live drained event fields = %+v, want AgentID o-1 Role orchestrator text 'focus on github'", ev)
		}
	}
	assertAssistantOnlyMessageEvents(t, live, h, "assistant answer")

	persisted, err := store.Replay()
	if err != nil {
		t.Fatalf("store.Replay: %v", err)
	}
	if n := countRuntimeSteeringDrained(persisted); n != 0 {
		t.Errorf("durable store contains %d EventAgentSteeringDrained records, want 0 (must be live-only)", n)
	}
	assertRawEventLogLacksDrainedType(t, store.Path())
	assertSnapshotHasNoDrainedArtifacts(t, store)
}

func testApplyOutputEventUserFilterControls(t *testing.T) {
	rt, _, sub := newFileBackedAdapterRuntime(t)
	h := orchestrator.NewAgentHandle("o-2", "executor", "m")

	applyOutputEvent(h, rt, agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateContent, Role: agentic.User, Text: "ordinary user content",
	})
	applyOutputEvent(h, rt, agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateContent, Role: agentic.User,
		Text: "flag false", Metadata: map[string]string{"steering_drained": "false"},
	})
	applyOutputEvent(h, rt, agentic.OutputEvent{
		Type: agentic.EventContent, State: agentic.StateContent, Role: agentic.User,
		Text: "", Metadata: map[string]string{"steering_drained": "true"},
	})
	rt.Stop()

	live := drainSubscribedRuntimeEvents(sub)
	if n := countRuntimeSteeringDrained(live); n != 0 {
		t.Errorf("unexpected EventAgentSteeringDrained events for untagged/false/empty user content: %d", n)
	}
	if h.Message() != "" {
		t.Errorf("h.Message() = %q, want empty for non-assistant content", h.Message())
	}
	assertAssistantOnlyMessageEvents(t, live, h, "")
}

func assertAssistantOnlyMessageEvents(t *testing.T, events []orchestrator.Event, h *orchestrator.AgentHandle, wantMsg string) {
	t.Helper()
	var msgs []string
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentMessage {
			msgs = append(msgs, orchStr(ev.Payload, "text"))
		}
	}
	if wantMsg == "" {
		if len(msgs) != 0 {
			t.Errorf("EventAgentMessage emitted for non-assistant content: %v", msgs)
		}
		return
	}
	if len(msgs) != 1 || msgs[0] != wantMsg {
		t.Errorf("EventAgentMessage texts = %v, want exactly [%q]", msgs, wantMsg)
	}
	if got := h.Message(); got != wantMsg {
		t.Errorf("h.Message() = %q, want %q (steering must not contaminate assistant accumulator)", got, wantMsg)
	}
}

func newFileBackedAdapterRuntime(t *testing.T) (*orchestrator.Runtime, *orchestrator.FileEventStore, <-chan orchestrator.Event) {
	t.Helper()
	dir := t.TempDir()
	cfg := config.OrchestratorConfig{Roles: map[string]config.OrchestratorRole{"orchestrator": {Model: "m"}, "executor": {Model: "m"}}}
	pool := orchestrator.NewBoundedAgentPool(cfg, func(role, model string, _ orchestrator.AcquireOptions) (*orchestrator.AgentHandle, error) {
		return orchestrator.NewAgentHandle("", role, model), nil
	})
	store := orchestrator.NewFileEventStore(dir, "run-live-drain")
	rt, err := orchestrator.NewRuntime(cfg, pool, store, dir)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	t.Cleanup(func() { rt.Stop(); _ = store.Close() })
	sub := rt.Subscribe()
	return rt, store, sub
}

func liveTypes(events []orchestrator.Event) []orchestrator.EventType {
	out := make([]orchestrator.EventType, len(events))
	for i, ev := range events {
		out[i] = ev.Type
	}
	return out
}

func firstSteeringDrainedEvent(events []orchestrator.Event) orchestrator.Event {
	for _, ev := range events {
		if ev.Type == orchestrator.EventAgentSteeringDrained {
			return ev
		}
	}
	return orchestrator.Event{}
}

func assertRawEventLogLacksDrainedType(t *testing.T, path string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read events.jsonl: %v", err)
	}
	if strings.Contains(string(raw), string(orchestrator.EventAgentSteeringDrained)) {
		t.Errorf("events.jsonl contains %q — drained-steering notification leaked into durable event log", orchestrator.EventAgentSteeringDrained)
	}
}

func assertSnapshotHasNoDrainedArtifacts(t *testing.T, store orchestrator.EventStore) {
	t.Helper()
	snap, err := orchestrator.ReplaySnapshot(store)
	if err != nil {
		t.Fatalf("ReplaySnapshot: %v", err)
	}
	for id, a := range snap.Agents {
		if len(a.PendingSteering) != 0 {
			t.Errorf("replayed agent %s PendingSteering = %v, want empty", id, a.PendingSteering)
		}
		for _, m := range a.Messages {
			if strings.Contains(m, "focus on github") {
				t.Errorf("replayed agent %s Messages contains drained steering text: %q", id, m)
			}
		}
	}
}
