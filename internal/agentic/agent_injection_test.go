// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// Regression coverage for goa-export-20261207-142848: a host-injected message
// (AgentManager.SetTools → InjectUserMessage, or any InjectSystemMessage
// caller) that lands while a tool call is executing was appended BETWEEN the
// assistant tool_calls message and its tool result. Strict OpenAI-compatible
// providers reject that shape with HTTP 400 "an assistant message with
// 'tool_calls' must be followed by tool messages responding to each
// 'tool_call_id'", and the persisted event order replayed the same wedge, so
// the session stayed broken across restart.

// gatingTool blocks inside Execute until released, so the test can inject
// host messages strictly inside the open tool round (after the assistant
// tool_calls message is in history, before the result is appended).
type gatingTool struct {
	name     string
	started  chan struct{}
	release  chan struct{}
	startedN int
	mu       sync.Mutex
}

func (g *gatingTool) Schema() ToolSchema {
	return ToolSchema{Name: g.name, Description: "gate", Schema: map[string]interface{}{"type": "object"}}
}

func (g *gatingTool) Execute(input string) (string, error) {
	g.mu.Lock()
	g.startedN++
	first := g.startedN == 1
	g.mu.Unlock()
	if first {
		close(g.started)
		<-g.release
	}
	return "gated result", nil
}

func (g *gatingTool) IsRetryable(err error) bool { return false }

// toolThenTextProvider streams one tool call on the first request and a
// text answer afterwards, recording every request's messages.
type toolThenTextProvider struct {
	api      provider.Api
	toolName string

	mu       sync.Mutex
	attempts int
	requests [][]schema.Message
}

func (p *toolThenTextProvider) API() provider.Api { return p.api }

func (p *toolThenTextProvider) Stream(model provider.Model, ctx provider.Context, opts provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.attempts++
	attempt := p.attempts
	req := make([]schema.Message, len(ctx.Messages))
	copy(req, ctx.Messages)
	p.requests = append(p.requests, req)
	p.mu.Unlock()

	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		if attempt == 1 {
			result.Push(provider.AssistantMessageEvent{
				Type:         provider.EventToolCallEnd,
				ContentIndex: 0,
				ToolCall: &provider.ContentBlock{
					Type:          provider.ContentBlockToolCall,
					ToolCallID:    "call_wedge",
					ToolName:      p.toolName,
					ToolArguments: `{}`,
				},
			})
		} else {
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextStart, ContentIndex: 0})
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, ContentIndex: 0, Delta: "done."})
			result.Push(provider.AssistantMessageEvent{Type: provider.EventTextEnd, ContentIndex: 0})
		}
		result.End(&provider.AssistantMessage{
			Content:    []provider.ContentBlock{{Type: provider.ContentBlockText, Text: "done"}},
			StopReason: provider.StopReasonEndTurn,
		})
	}()
	return result, nil
}

func (p *toolThenTextProvider) StreamSimple(model provider.Model, ctx provider.Context, opts provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(model, ctx, provider.StreamOptions{})
}

func newInjectionTestProvider(t *testing.T, name string) (*Agent, *toolThenTextProvider) {
	t.Helper()
	p := &toolThenTextProvider{api: provider.Api("test-injection-" + name + "-" + time.Now().Format("150405.000000000")), toolName: "mock_tool"}
	provider.RegisterApiProvider(p)
	agent := NewAgent(Config{
		Model:        testModel(p.API()),
		SystemPrompt: "You are a test assistant.",
		Logger:       NewLogger(Error),
	})
	go func() {
		for range agent.Output {
		}
	}()
	return agent, p
}

// assertNoForeignMessageBetweenCallAndResult fails when any non-tool message
// sits between an assistant tool_calls message and its tool results — the
// exact shape strict providers reject.
func assertNoForeignMessageBetweenCallAndResult(t *testing.T, msgs []provider.Message, where string) {
	t.Helper()
	if n := countWedgedPairs(msgs); n > 0 {
		t.Errorf("%s: %d assistant tool_calls message(s) have a foreign message before their results", where, n)
	}
}

// countWedgedPairs counts assistant tool_calls messages whose results are
// not the immediately following messages (a non-tool message intervenes or
// a result is missing).
func countWedgedPairs(msgs []provider.Message) int {
	wedged := 0
	for i, m := range msgs {
		if m.Role != schema.RoleAssistant || countToolCallBlocks(m.Content) == 0 {
			continue
		}
		if callResultsWedged(msgs[i+1:], countToolCallBlocks(m.Content)) {
			wedged++
		}
	}
	return wedged
}

// callResultsWedged reports whether the messages following a tool-call batch
// contain a non-tool message before all `want` results, or fewer results.
func callResultsWedged(rest []provider.Message, want int) bool {
	got := 0
	for _, m := range rest {
		if got == want {
			return false
		}
		if m.Role != schema.RoleToolResult {
			return true
		}
		got++
	}
	return got < want
}

func assertRoleSeq(t *testing.T, h []Message, want []Role, where string) {
	t.Helper()
	if len(h) < len(want) {
		t.Fatalf("%s: history has %d messages, need >= %d", where, len(h), len(want))
	}
	for i, r := range want {
		if got := h[len(h)-len(want)+i].Role; got != r {
			t.Errorf("%s: tail roles = %v, want suffix %v", where, roleList(h), want)
			return
		}
	}
}

func roleList(h []Message) []Role {
	roles := make([]Role, len(h))
	for i, m := range h {
		roles[i] = m.Role
	}
	return roles
}

// eventRecorder collects every emitted event.
type eventRecorder struct {
	mu     sync.Mutex
	events []OutputEvent
}

func (r *eventRecorder) OnEvent(ev OutputEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

// TestAgent_HostInjectionDeferredWhileToolRoundOpen covers both host-injection
// primitives: a message injected while the tool executes must NOT be appended
// between the assistant tool_calls message and the tool result. It is flushed
// right after the results, in history, on the wire, and in the persisted event
// order (EventsToHistory replay).
func TestAgent_HostInjectionDeferredWhileToolRoundOpen(t *testing.T) {
	cases := []struct {
		name   string
		inject func(*Agent, string)
		role   Role
	}{
		{"user", func(a *Agent, s string) { a.InjectUserMessage(s) }, User},
		{"system", func(a *Agent, s string) { a.InjectSystemMessage(s) }, System},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { runDeferredInjectionCase(t, tc.name, tc.inject, tc.role) })
	}
}

func runDeferredInjectionCase(t *testing.T, name string, inject func(*Agent, string), role Role) {
	t.Helper()
	tool := &gatingTool{name: "mock_tool", started: make(chan struct{}), release: make(chan struct{})}
	agent, p := newInjectionTestProvider(t, name)
	agent.SetTools([]Tool{tool})
	events := &eventRecorder{}
	agent.AddObserver(events)

	const notice = "[goa-tools] Toolset changed.\nEnabled: bg_exec"
	wait := injectDuringRound(t, agent, tool, inject, notice)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent.RunWithMetadata(ctx, "do the work", nil); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wait()

	// History: assistant(tool_calls) → tool(result) → injected → final answer.
	h := agent.GetHistory()
	assertRoleSeq(t, h, []Role{Assistant, ToolRole, role, Assistant}, "history tail")
	if injectedMsg := h[len(h)-2]; injectedMsg.Content != notice {
		t.Errorf("injected message content = %q, want %q", injectedMsg.Content, notice)
	}
	assertWireAndReplayClean(t, p, events, role)
}

// injectDuringRound starts a goroutine that injects `notice` while the gating
// tool is executing and asserting the history tail is still the tool_calls
// message — then releases the tool. The returned func must be called after
// the turn completed. inject may ignore notice and perform several
// injections itself.
func injectDuringRound(t *testing.T, agent *Agent, tool *gatingTool, inject func(*Agent, string), notice string) (wait func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-tool.started
		inject(agent, notice)
		// The injection must not have landed after the open tool call.
		h := agent.GetHistory()
		if tail := h[len(h)-1]; tail.Role != Assistant || len(tail.ToolCalls) == 0 {
			t.Errorf("history tail during open tool round = role %s, want the assistant tool_calls message (injection must be deferred)", tail.Role)
		}
		close(tool.release)
	}()
	return func() { <-done }
}

func assertWireAndReplayClean(t *testing.T, p *toolThenTextProvider, events *eventRecorder, role Role) {
	t.Helper()
	// Wire: the follow-up request carries the result directly after the
	// call, and still extends the first request (cache-safe).
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.requests) < 2 {
		t.Fatalf("expected >=2 provider requests, got %d", len(p.requests))
	}
	assertNoForeignMessageBetweenCallAndResult(t, p.requests[1], "round-2 request")
	assertPrefixExtension(t, p.requests[0], p.requests[1])

	// Persisted event order must replay to the same adjacency (system
	// messages are not replayed, so only the user case sees its message).
	replayed := EventsToHistory(events.events)
	assertNoForeignMessageBetweenCallAndResult(t, migrateMessages(replayed), "EventsToHistory replay")
	replayTail := []Role{Assistant, ToolRole, Assistant}
	if role == User {
		replayTail = []Role{Assistant, ToolRole, User, Assistant}
	}
	assertRoleSeq(t, replayed, replayTail, "replayed tail")
}

// TestAgent_HostInjectionImmediateWhenIdle: outside a tool round nothing is
// deferred — the message is appended synchronously, as before.
func TestAgent_HostInjectionImmediateWhenIdle(t *testing.T) {
	agent, _ := newInjectionTestProvider(t, "idle")
	agent.InjectUserMessage("notice-a")
	agent.InjectSystemMessage("notice-b")
	// No turn has run yet, so the system prompt is not in history.
	assertRoleSeq(t, agent.GetHistory(), []Role{User, System}, "idle history")
}

// TestAgent_PendingInjectionsPreserveArrivalOrder: several injections during
// one tool round flush in arrival order after the results.
func TestAgent_PendingInjectionsPreserveArrivalOrder(t *testing.T) {
	tool := &gatingTool{name: "mock_tool", started: make(chan struct{}), release: make(chan struct{})}
	agent, _ := newInjectionTestProvider(t, "order")
	agent.SetTools([]Tool{tool})
	wait := injectDuringRound(t, agent, tool, func(a *Agent, _ string) {
		a.InjectUserMessage("first")
		a.InjectSystemMessage("second")
		a.InjectUserMessage("third")
	}, "")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent.Run(ctx, "do the work"); err != nil {
		t.Fatalf("Run: %v", err)
	}
	wait()
	h := agent.GetHistory()
	assertRoleSeq(t, h, []Role{Assistant, ToolRole, User, System, User, Assistant}, "history tail")
	var contents []string
	for _, m := range h[len(h)-4 : len(h)-1] {
		contents = append(contents, m.Content)
	}
	if strings.Join(contents, ",") != "first,second,third" {
		t.Errorf("flush order = %v, want [first second third]", contents)
	}
}

// TestMigrateMessages_RepairsWedgedToolResults: a history that already carries
// the wedge (sessions persisted before the deferral existed) is repaired on
// the wire — results pulled adjacent to their call, foreign messages pushed
// after — while the existing orphan-drop and elision behaviour is preserved.
func TestMigrateMessages_RepairsWedgedToolResults(t *testing.T) {
	tests := []struct {
		name  string
		in    []Message
		want  []string // "A:<ids>" | "T:<id>" | "U:<text>"
		wedge bool
	}{
		{"adjacent is a no-op", []Message{userMsg("q"), callMsg("c1"), resultMsg("c1")},
			[]string{"U:q", "A:c1", "T:c1"}, false},
		{"single user message wedged (export 20261207 shape)", []Message{userMsg("q"), callMsg("c1"), userMsg("notice"), resultMsg("c1")},
			[]string{"U:q", "A:c1", "T:c1", "U:notice"}, true},
		{"several notices wedged", []Message{callMsg("c1"), userMsg("n1"), userMsg("n2"), userMsg("n3"), resultMsg("c1"), userMsg("after")},
			[]string{"A:c1", "T:c1", "U:n1", "U:n2", "U:n3", "U:after"}, true},
		{"multi-call with interleaved results keeps result order", []Message{callMsg("c1", "c2"), userMsg("n"), resultMsg("c2"), resultMsg("c1")},
			[]string{"A:c1,c2", "T:c2", "T:c1", "U:n"}, true},
		{"two wedged rounds in a row", []Message{callMsg("c1"), userMsg("n1"), resultMsg("c1"), callMsg("c2"), userMsg("n2"), resultMsg("c2")},
			[]string{"A:c1", "T:c1", "U:n1", "A:c2", "T:c2", "U:n2"}, true},
		{"elided call metadata still precedes, its result still dropped", []Message{callMsg("c1", "elided"), resultMsg("elided"), userMsg("n"), resultMsg("c1")},
			[]string{"U:[goa-system]", "A:c1", "T:c1", "U:n"}, true},
		{"orphan result without a live call is still dropped", []Message{callMsg("c1"), userMsg("n"), resultMsg("c1"), resultMsg("ghost")},
			[]string{"A:c1", "T:c1", "U:n"}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { assertRepairCase(t, tt.in, tt.want, tt.wedge) })
	}
}

func assertRepairCase(t *testing.T, in []Message, want []string, wedge bool) {
	t.Helper()
	got := describeProviderMessages(migrateMessages(in))
	if strings.Join(got, " | ") != strings.Join(want, " | ") {
		t.Errorf("migrateMessages order:\n got %v\nwant %v", got, want)
	}
	before := describeProviderMessages(rawProviderMessages(in))
	rewritten := strings.Join(before, " | ") != strings.Join(got, " | ")
	if wedge && !rewritten {
		t.Fatalf("fixture is not wedged before repair (no-op); the test proves nothing:\n %v", before)
	}
	if !wedge && rewritten {
		t.Errorf("adjacent fixture was rewritten:\n before %v\n after  %v", before, got)
	}
	if wedge {
		assertNoForeignMessageBetweenCallAndResult(t, migrateMessages(in), "post-repair")
	}
}

// Fixture builders.
func callMsg(ids ...string) Message {
	m := Message{Type: Content, Role: Assistant}
	for _, id := range ids {
		args := "{}"
		if id == "elided" {
			args = elidedToolCallArguments
		}
		m.ToolCalls = append(m.ToolCalls, ToolCallInfo{ID: id, Type: "function", Name: "x", Arguments: args})
	}
	return m
}

func resultMsg(id string) Message {
	return Message{Type: Content, Role: ToolRole, ToolCallID: id, ToolName: "x", Content: "r:" + id}
}

func userMsg(s string) Message { return Message{Type: Content, Role: User, Content: s} }

// rawProviderMessages converts without the repair pass so a fixture can be
// shown to be wedged.
func rawProviderMessages(msgs []Message) []provider.Message {
	out := make([]provider.Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, migrateMessage(m))
	}
	return out
}

// describeProviderMessages renders a provider message list compactly for
// order assertions: "A:<call ids>" | "T:<call id>" | "U:<text>" | "S:".
func describeProviderMessages(msgs []provider.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		switch m.Role {
		case provider.RoleAssistant:
			out = append(out, "A:"+strings.Join(toolCallIDsOf(m.Content), ","))
		case provider.RoleToolResult:
			out = append(out, "T:"+toolResultIDOf(m.Content))
		case provider.RoleUser:
			out = append(out, describeUserMessage(textOf(m.Content)))
		case provider.RoleSystem:
			out = append(out, "S:")
		}
	}
	return out
}

func describeUserMessage(text string) string {
	if strings.HasPrefix(text, "[goa-system]") {
		return "U:[goa-system]"
	}
	return "U:" + text
}

func toolCallIDsOf(blocks []provider.ContentBlock) []string {
	var ids []string
	for _, b := range blocks {
		if b.Type == provider.ContentBlockToolCall {
			ids = append(ids, b.ToolCallID)
		}
	}
	return ids
}

func toolResultIDOf(blocks []provider.ContentBlock) string {
	for _, b := range blocks {
		if b.Type == provider.ContentBlockToolResult {
			return b.ToolCallID
		}
	}
	return ""
}

func textOf(blocks []provider.ContentBlock) string {
	var sb strings.Builder
	for _, b := range blocks {
		if b.Type == provider.ContentBlockText {
			sb.WriteString(b.Text)
		}
	}
	return sb.String()
}

// TestRepair_RealExportReplay replays the raw event log of the real failing
// session (goa-export-20261207-142848, kimi "bash:157" rejection) through the
// same path a session restore + provider request takes, and asserts no
// message sits between an assistant tool_calls message and its results.
// Skipped when the export is not unpacked on this machine (GOA_WEDGE_EVENTS).
func TestRepair_RealExportReplay(t *testing.T) {
	events := loadExportEvents(t)
	replayed := EventsToHistory(events)
	if wedged := countWedgedPairs(rawProviderMessages(replayed)); wedged == 0 {
		t.Fatalf("the real export replay carries no wedge; the repair is not exercised")
	} else {
		t.Logf("replayed %d events; BEFORE repair: %d wedged call/result pair(s)", len(events), wedged)
	}

	msgs := migrateMessages(replayed)
	assertNoForeignMessageBetweenCallAndResult(t, msgs, "real export replay AFTER repair")
	assertEveryCallAnsweredOnce(t, msgs)
}

func loadExportEvents(t *testing.T) []OutputEvent {
	t.Helper()
	path := os.Getenv("GOA_WEDGE_EVENTS")
	if path == "" {
		t.Skip("GOA_WEDGE_EVENTS not set")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("open %s: %v", path, err)
	}
	defer f.Close()

	var events []OutputEvent
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var ev OutputEvent
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("decode event %d: %v", len(events), err)
		}
		events = append(events, ev)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return events
}

// assertEveryCallAnsweredOnce checks the wire-level pairing invariant: each
// live tool call has exactly one result message.
func assertEveryCallAnsweredOnce(t *testing.T, msgs []provider.Message) {
	t.Helper()
	live, results := map[string]int{}, map[string]int{}
	for _, m := range msgs {
		for _, b := range m.Content {
			switch b.Type {
			case provider.ContentBlockToolCall:
				live[b.ToolCallID]++
			case provider.ContentBlockToolResult:
				results[b.ToolCallID]++
			}
		}
	}
	for id := range live {
		if results[id] != 1 {
			t.Errorf("tool call %s: %d result(s) on the wire, want 1", id, results[id])
		}
	}
	t.Logf("wire: %d messages, %d live calls, %d results", len(msgs), len(live), len(results))
}
