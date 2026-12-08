// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package agentic

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider"
	"github.com/pijalu/goa/internal/hooks"
)

// The `tool` proxy (bugs.md B57) must be transparent at the agent boundary: the
// model calls one always-declared function and a DIFFERENT tool runs. Everything
// that fires per executed tool — plugin seams, shell hooks, guard/solo policy,
// confirmation, loop hints, event projection — must therefore fire once, for the
// INNER tool, while history keeps the EMITTED outer call. The doubles below model
// that shape in-package: proxyProbeTool mirrors tools.ToolMetaTool (arguments
// channel names the inner tool, depth rides the context), nestedProbeTool mirrors
// run_code (dispatches sub-calls through the dispatcher carried by its context).

// proxyProbeTool is the `tool` primitive stand-in: operation "exec" displaces the
// tool named in its arguments through the nested dispatcher.
type proxyProbeTool struct {
	BaseTool
	maxDepth int
}

func (p *proxyProbeTool) Schema() ToolSchema {
	return ToolSchema{Name: "tool", Description: "proxy probe"}
}

func (p *proxyProbeTool) ProxyTarget(_, input string) (string, string, bool) {
	name, args := probeExecTarget(input)
	if name == "" || name == "tool" {
		return "", "", false
	}
	return name, args, true
}

func (p *proxyProbeTool) Execute(input string) (string, error) {
	return "", fmt.Errorf("proxy probe needs a dispatch context")
}

func (p *proxyProbeTool) ExecuteContextWithResult(ctx context.Context, input string) (ToolResult, error) {
	name, args := probeExecTarget(input)
	if name == "" {
		return ToolResult{Output: "search: catalog"}, nil
	}
	if err := CheckToolDepth(ctx, p.maxDepth); err != nil {
		return ToolResult{}, err
	}
	dispatcher, ok := ToolDispatcherFrom(ctx)
	if !ok {
		return ToolResult{}, fmt.Errorf("proxy probe: no dispatch context")
	}
	depth := ToolDepthFrom(ctx)
	res, err := dispatcher(WithToolDepth(ctx, depth+1), name, args, "tool:1")
	res.Output = wrapProbeOutput(name, res.Output)
	return res, err
}

func wrapProbeOutput(name, out string) string {
	if out == "" {
		return name + ":"
	}
	return name + ":\n" + out
}

// probeExecTarget extracts (name, args) from a proxy input, mirroring the proxy's
// own argument contract closely enough for boundary tests.
func probeExecTarget(input string) (string, string) {
	var params struct {
		Operation string `json:"operation"`
		Name      string `json:"name"`
		Args      any    `json:"args"`
	}
	if err := json.Unmarshal([]byte(input), &params); err != nil || params.Operation != "exec" {
		return "", ""
	}
	args := "{}"
	if params.Args != nil {
		if b, err := json.Marshal(params.Args); err == nil {
			args = string(b)
		}
	}
	return params.Name, args
}

// innerProbeTool is the tool a proxy dispatch actually runs. It records every
// execution and can declare a one-shot loop hint.
type innerProbeTool struct {
	BaseTool
	name     string
	oneShot  bool
	mu       sync.Mutex
	executed int
	inputs   []string
}

func (t *innerProbeTool) Schema() ToolSchema {
	return ToolSchema{Name: t.name, Description: "inner probe " + t.name}
}

func (t *innerProbeTool) Execute(input string) (string, error) {
	t.mu.Lock()
	t.executed++
	t.inputs = append(t.inputs, input)
	t.mu.Unlock()
	return "inner-ok", nil
}

func (t *innerProbeTool) LoopHints() ToolLoopHints {
	if !t.oneShot {
		return ToolLoopHints{}
	}
	return ToolLoopHints{OneShot: true}
}

func (t *innerProbeTool) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.executed
}

// nestedProbeTool mirrors run_code: it re-enters the guarded pipeline for a
// sub-call through the dispatcher carried by its execution context.
type nestedProbeTool struct {
	BaseTool
	name     string
	subName  string
	subInput string
	err      error
}

func (t *nestedProbeTool) Schema() ToolSchema {
	return ToolSchema{Name: t.name, Description: "nested probe " + t.name}
}

func (t *nestedProbeTool) Execute(input string) (string, error) {
	return "", fmt.Errorf("nested probe needs a dispatch context")
}

func (t *nestedProbeTool) ExecuteContextWithResult(ctx context.Context, input string) (ToolResult, error) {
	dispatcher, ok := ToolDispatcherFrom(ctx)
	if !ok {
		t.err = fmt.Errorf("nested probe: no dispatch context")
		return ToolResult{}, t.err
	}
	_, t.err = dispatcher(ctx, t.subName, t.subInput, "sub:1")
	return ToolResult{Output: "nested-done"}, t.err
}

// newProxyProbeAgent builds an agent whose registry holds the proxy plus the
// given inner tools.
func newProxyProbeAgent(tools []Tool, configure func(*Config)) *Agent {
	cfg := Config{
		Model:              testModel(provider.ApiOpenAICompletions),
		SystemPrompt:       "test",
		Tools:              tools,
		ContextCompression: ContextCompressionConfig{MaxTokens: 0},
	}
	if configure != nil {
		configure(&cfg)
	}
	return NewAgent(cfg)
}

// --- transparency: hooks fire once, on the inner name ----------------------

// The emitted `tool` call is not itself hooked: tool-call:pre/post fire exactly
// once, for the inner tool. Before the transparency fix the outer hop also fired
// them, so every proxy dispatch was audited twice — once under a name
// ("tool") that no operator policy targets.
func TestProxyExecFiresHooksOnceOnInnerName(t *testing.T) {
	engine := hooks.NewEngine(&hooks.Config{Hooks: []hooks.Hook{
		{Event: hooks.EventBeforeTool, Command: "sh", Args: []string{"-c", "cat >/dev/null"}},
		{Event: hooks.EventAfterTool, Command: "sh", Args: []string{"-c", "cat >/dev/null"}},
	}}, nil)
	inner := &innerProbeTool{name: "inner"}
	agent := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 4}, inner}, func(cfg *Config) {
		cfg.HookEngine = engine
	})

	res, err := agent.executeToolWithResult(context.Background(), "tool",
		`{"operation":"exec","name":"inner","args":{"text":"x"}}`, "call-1")
	if err != nil {
		t.Fatalf("proxy exec: %v", err)
	}
	if inner.count() != 1 {
		t.Fatalf("inner executed %d times, want 1", inner.count())
	}
	if !strings.Contains(res.Output, "inner-ok") {
		t.Errorf("proxy output = %q, want the inner result", res.Output)
	}

	entries := engine.Store().Entries()
	var before, after int
	for _, e := range entries {
		if strings.Contains(e.Payload, `"tool_name":"tool"`) {
			t.Errorf("%s hook fired for the proxy hop itself: %s", e.Event, e.Payload)
		}
		if !strings.Contains(e.Payload, `"tool_name":"inner"`) {
			t.Errorf("%s hook payload does not name the inner tool: %s", e.Event, e.Payload)
		}
		switch e.Event {
		case hooks.EventBeforeTool:
			before++
		case hooks.EventAfterTool:
			after++
		}
	}
	if before != 1 || after != 1 {
		t.Errorf("hooks fired before=%d after=%d, want exactly 1 each (entries=%d)", before, after, len(entries))
	}
}

// --- transparency: confirmation resolves the inner name --------------------

// Confirmation is the operator's decision about the tool that RUNS. A proxy hop
// must not prompt for "tool" (a name nobody can reason about) and must not prompt
// twice: exactly one confirmation, for the inner tool.
func TestProxyExecConfirmsInnerNameOnce(t *testing.T) {
	inner := &innerProbeTool{name: "bash"}
	var mu sync.Mutex
	var confirmations []string
	agent := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 4}, inner}, func(cfg *Config) {
		cfg.ProjectDir = t.TempDir()
		cfg.GetAutonomy = func() internal.AutonomyLevel { return internal.AutonomyConfirm }
		cfg.ConfirmTool = func(ctx context.Context, toolName, input string) (bool, error) {
			mu.Lock()
			confirmations = append(confirmations, toolName+"|"+input)
			mu.Unlock()
			return true, nil
		}
	})

	if _, err := agent.executeToolWithResult(context.Background(), "tool",
		`{"operation":"exec","name":"bash","args":{"command":"ls"}}`, "call-1"); err != nil {
		t.Fatalf("proxy exec: %v", err)
	}
	mu.Lock()
	got := append([]string(nil), confirmations...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("confirmation fired %d times (%v), want exactly 1", len(got), got)
	}
	if !strings.HasPrefix(got[0], "bash|") {
		t.Errorf("confirmation resolved %q, want the inner tool name bash", got[0])
	}
}

// --- history keeps the emitted outer call ---------------------------------

// proxyCallCapture is one proxy dispatch observed end to end: the events it
// emitted, the projected call event, and the execution result.
type proxyCallCapture struct {
	args   string
	events []OutputEvent
	call   *OutputEvent
	result ToolResult
}

// captureProxyCall runs `tool exec inner` through the emitting pipeline and
// records every event it produced (call event, execution, result event).
func captureProxyCall(t *testing.T) proxyCallCapture {
	t.Helper()
	inner := &innerProbeTool{name: "inner"}
	agent := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 4}, inner}, nil)

	var mu sync.Mutex
	var events []OutputEvent
	remove := agent.AddObserver(OutputObserverFunc(func(ev OutputEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}))
	defer remove()

	args := `{"operation":"exec","name":"inner","args":{"text":"x"}}`
	agent.emitToolCallEvent(Message{Type: ToolCall, ToolName: "tool", ToolInput: args, ToolCallID: "call-7"})
	res, err := agent.executeToolWithResult(context.Background(), "tool", args, "call-7")
	if err != nil {
		t.Fatalf("proxy exec: %v", err)
	}
	agent.emitToolResult(Message{
		Type: Content, Role: ToolRole, Content: res.Output, ToolCallID: "call-7", ToolName: "tool",
	})

	mu.Lock()
	captured := append([]OutputEvent(nil), events...)
	mu.Unlock()

	cap := proxyCallCapture{args: args, events: captured, result: res}
	for i := range captured {
		if captured[i].Type == EventToolCall {
			cap.call = &captured[i]
		}
	}
	return cap
}

// lastHistoryEntry returns the final history message with a tool call and the
// final tool-role message, which is the pair a transcript must keep consistent.
func lastHistoryEntry(history []Message) (call, result *Message) {
	for i := range history {
		if len(history[i].ToolCalls) > 0 {
			call = &history[i]
		}
		if history[i].Role == ToolRole {
			result = &history[i]
		}
	}
	return call, result
}

// assertProjectedEvent checks the event observers see: the inner call, under the
// outer id, with the emitted call preserved.
func assertProjectedEvent(t *testing.T, c proxyCallCapture) {
	t.Helper()
	if c.call == nil {
		t.Fatal("no EventToolCall was emitted")
	}
	if c.call.ToolName != "inner" || c.call.ToolInput != `{"text":"x"}` {
		t.Errorf("EventToolCall surfaced %s%s, want the inner call inner{\"text\":\"x\"}",
			c.call.ToolName, c.call.ToolInput)
	}
	if c.call.ToolCallID != "call-7" {
		t.Errorf("EventToolCall id = %q, want the outer id call-7", c.call.ToolCallID)
	}
	if c.call.EmittedToolName != "tool" || c.call.EmittedToolInput != c.args {
		t.Errorf("emitted call not preserved: %q / %q", c.call.EmittedToolName, c.call.EmittedToolInput)
	}
}

// assertHistoryKeepsEmittedCall checks the transcript: the EMITTED outer call and
// a result paired to it.
func assertHistoryKeepsEmittedCall(t *testing.T, c proxyCallCapture) {
	t.Helper()
	call, result := lastHistoryEntry(EventsToHistory(c.events))
	if call == nil {
		t.Fatal("history has no assistant tool call")
	}
	if got := call.ToolCalls[0].Name; got != "tool" {
		t.Errorf("history recorded tool call %q, want the emitted outer call tool", got)
	}
	if got := call.ToolCalls[0].Arguments; got != c.args {
		t.Errorf("history recorded arguments %q, want the emitted %q", got, c.args)
	}
	if result == nil {
		t.Fatal("history has no tool result")
	}
	if result.ToolCallID != call.ToolCalls[0].ID {
		t.Errorf("result id %q does not match the emitted call id %q",
			result.ToolCallID, call.ToolCalls[0].ID)
	}
	if result.ToolCallID != "call-7" {
		t.Errorf("result id = %q, want the outer id call-7", result.ToolCallID)
	}
}

// EventToolCall surfaces the tool that runs (inner name + inner args, so the TUI
// row reads correctly) while the ToolCallID stays the outer one, and the
// transcript keeps the EMITTED call. The result pairs with the outer id, which is
// what keeps the conversation append-only and provider-valid.
func TestProxyProjectsEventButKeepsEmittedCallInHistory(t *testing.T) {
	cap := captureProxyCall(t)
	assertProjectedEvent(t, cap)
	assertHistoryKeepsEmittedCall(t, cap)
}

// --- loop hints resolve on the inner name ---------------------------------

// A one-shot tool reached through the proxy must keep its one-shot semantics: the
// controller resolves hints on the inner name, so the second dispatch of that tool
// in the same response is suppressed. Without the projection the hint is looked up
// for "tool" and the one-shot tool runs again.
func TestProxyOneShotHintAppliesToInnerTool(t *testing.T) {
	inner := &innerProbeTool{name: "inner", oneShot: true}
	agent := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 4}, inner}, nil)

	args := `{"operation":"exec","name":"inner","args":{"text":"x"}}`
	hints := agent.reg.LoopHints()
	if !hints["inner"].OneShot {
		t.Fatalf("precondition: the inner tool must declare a one-shot hint, hints=%v", hints)
	}
	controller := NewToolLoopController(agent.reg.Schemas(), hints, true, agent.proxyTarget)

	first := controller.PrepareCall("tool", args, "call-1")
	if first.Action != ActionExecute {
		t.Fatalf("first proxy dispatch = %v, want execute", first.Action)
	}
	if first.EffectiveName != "inner" {
		t.Errorf("decision resolved to %q, want the inner tool inner", first.EffectiveName)
	}
	if first.ToolName != "tool" {
		t.Errorf("decision name = %q, want the emitted call tool", first.ToolName)
	}
	if got := first.StatusText; !strings.Contains(got, "inner") {
		t.Errorf("status line %q does not name the inner tool", got)
	}
	controller.RecordResult(first, "inner-ok", false)

	second := controller.PrepareCall("tool", args, "call-2")
	if second.Action == ActionExecute {
		t.Error("second dispatch executed: the inner tool's one-shot hint was lost through the proxy")
	}

	// Counterfactual: without the projector the hint is read for "tool" only, so
	// the one-shot tool would run a second time. Distinct args keep the duplicate
	// guard out of the way — this is about one-shot bookkeeping, not repetition.
	plainArgs := `{"operation":"exec","name":"inner","args":{"text":"y"}}`
	plain := NewToolLoopController(agent.reg.Schemas(), hints, true, nil)
	plain.RecordResult(plain.PrepareCall("tool", args, "call-3"), "inner-ok", false)
	if got := plain.PrepareCall("tool", plainArgs, "call-4"); got.Action != ActionExecute {
		t.Errorf("without projection the second dispatch must execute, got %v", got.Action)
	}
}

// --- depth cap across nested dispatch ------------------------------------

// The self-name refusal only blocks direct recursion: `tool exec run_code` →
// run_code sub-call → `tool exec …` is a legal chain, so the cap must travel with
// the context. Here a nested tool re-enters the proxy and the cap refuses the
// hop before the inner tool runs.
func TestProxyDepthCapRefusedThroughNestedTool(t *testing.T) {
	inner := &innerProbeTool{name: "inner"}
	nested := &nestedProbeTool{
		name:     "run_code",
		subName:  "tool",
		subInput: `{"operation":"exec","name":"inner","args":{}}`,
	}
	agent := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 1}, inner, nested}, nil)

	_, err := agent.executeToolWithResult(context.Background(), "tool",
		`{"operation":"exec","name":"run_code","args":{}}`, "call-1")
	if err == nil {
		t.Fatal("the chain-depth cap must refuse the nested proxy hop")
	}
	if !strings.Contains(err.Error(), "chain-depth cap") {
		t.Errorf("error = %q, want a chain-depth cap refusal", err)
	}
	if inner.count() != 0 {
		t.Errorf("inner executed %d times past the cap, want 0", inner.count())
	}

	// The same chain with room to spare executes: the cap, not the shape, is what
	// refused above.
	inner2 := &innerProbeTool{name: "inner"}
	nested2 := &nestedProbeTool{
		name:     "run_code",
		subName:  "tool",
		subInput: `{"operation":"exec","name":"inner","args":{}}`,
	}
	ok := newProxyProbeAgent([]Tool{&proxyProbeTool{maxDepth: 2}, inner2, nested2}, nil)
	if _, err := ok.executeToolWithResult(context.Background(), "tool",
		`{"operation":"exec","name":"run_code","args":{}}`, "call-2"); err != nil {
		t.Fatalf("chain under the cap must run: %v", err)
	}
	if inner2.count() != 1 {
		t.Errorf("inner executed %d times, want 1", inner2.count())
	}
}

// The depth helper itself: the cap is a pure function of the context, so any
// proxy implementation reads one rule instead of inventing its own.
func TestToolDepthHelpers(t *testing.T) {
	ctx := context.Background()
	if got := ToolDepthFrom(ctx); got != 0 {
		t.Errorf("fresh context depth = %d, want 0", got)
	}
	if err := CheckToolDepth(ctx, DefaultToolDepth); err != nil {
		t.Errorf("depth 0 must pass the default cap: %v", err)
	}
	deep := WithToolDepth(ctx, DefaultToolDepth)
	if got := ToolDepthFrom(deep); got != DefaultToolDepth {
		t.Errorf("depth = %d, want %d", got, DefaultToolDepth)
	}
	if err := CheckToolDepth(deep, DefaultToolDepth); err == nil {
		t.Error("the cap must refuse at the limit")
	}
	if err := CheckToolDepth(deep, 0); err == nil {
		t.Error("limit 0 must fall back to the default cap and refuse at the limit")
	}
	if err := CheckToolDepth(WithToolDepth(ctx, 2), 3); err != nil {
		t.Errorf("depth 2 under cap 3 must pass: %v", err)
	}
}
