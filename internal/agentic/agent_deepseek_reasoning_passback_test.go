// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// Regression tests for export goa-export-20261229-203834 (deepseek-v4.1-flash via
// opencode-go):
//
// DeepSeek thinking-mode tool-call rounds normally carry reasoning_content and
// tool_calls with empty content. Goa's synthesizeAssistantBuffer used to promote
// that thinking into Content and clear Thinking on tool-call turns, so the next
// request serialized:
//
//	{"content": "<the model's own reasoning>", "reasoning_content": "", "tool_calls": [...]}
//
// DeepSeek's chat template rendered an empty think block followed by reasoning
// text as visible output. After a few such turns the model inverted channels on
// its own: reasoning_content became literal `" "` and then its real reasoning
// and `<｜DSML｜ calls>` markup spilled into content/thinking, producing tool
// calls inside thinking blocks, `" "` in thinking, and `finish_reason: repetition`.
//
// OpenCode's reference client (packages/ai/src/protocols/openai-chat.ts
// lowerAssistantMessage) never copies reasoning parts into `content`: text
// parts go to `content`, reasoning parts go to `reasoning_content`.

type dsPassbackRound struct {
	thinking string
	text     string
	toolName string
	toolID   string
}

type dsPassbackProvider struct {
	api    provider.Api
	rounds []dsPassbackRound

	mu       sync.Mutex
	contexts []provider.Context
}

func (p *dsPassbackProvider) API() provider.Api { return p.api }

func (p *dsPassbackProvider) Stream(_ provider.Model, ctx provider.Context, _ provider.StreamOptions) (*provider.AssistantMessageEventStream, error) {
	p.mu.Lock()
	p.contexts = append(p.contexts, ctx)
	idx := len(p.contexts) - 1
	p.mu.Unlock()

	result := provider.NewAssistantMessageEventStream(64)
	go func() {
		pushDSRound(result, p.roundForIndex(idx))
	}()
	return result, nil
}

func (p *dsPassbackProvider) roundForIndex(idx int) dsPassbackRound {
	if idx < 0 || idx >= len(p.rounds) {
		return dsPassbackRound{text: "unexpected extra round"}
	}
	return p.rounds[idx]
}

func pushDSRound(result *provider.AssistantMessageEventStream, r dsPassbackRound) {
	var blocks []provider.ContentBlock
	if r.thinking != "" {
		mid := len(r.thinking) / 2
		result.Push(provider.AssistantMessageEvent{Type: provider.EventThinkingDelta, Delta: r.thinking[:mid]})
		result.Push(provider.AssistantMessageEvent{Type: provider.EventThinkingDelta, Delta: r.thinking[mid:]})
		blocks = append(blocks, provider.ContentBlock{Type: provider.ContentBlockThinking, Thinking: r.thinking})
	}
	if r.text != "" {
		result.Push(provider.AssistantMessageEvent{Type: provider.EventTextDelta, Delta: r.text})
		blocks = append(blocks, provider.ContentBlock{Type: provider.ContentBlockText, Text: r.text})
	}
	stop := provider.StopReasonEndTurn
	if r.toolName != "" {
		tc := provider.ContentBlock{
			Type:          provider.ContentBlockToolCall,
			ToolCallID:    r.toolID,
			ToolName:      r.toolName,
			ToolArguments: "{}",
		}
		result.Push(provider.AssistantMessageEvent{
			Type:         provider.EventToolCallEnd,
			ContentIndex: len(blocks),
			ToolCall:     &tc,
		})
		blocks = append(blocks, tc)
		stop = provider.StopReasonToolCall
	}
	result.End(&provider.AssistantMessage{Content: blocks, StopReason: stop})
}

func (p *dsPassbackProvider) StreamSimple(m provider.Model, c provider.Context, o provider.SimpleStreamOptions) (*provider.AssistantMessageEventStream, error) {
	return p.Stream(m, c, provider.BuildSimpleOptions(m, o))
}

func (p *dsPassbackProvider) recordedContexts() []provider.Context {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]provider.Context(nil), p.contexts...)
}

func assertAssistantToolCallFields(t *testing.T, ctx provider.Context, toolCallID, wantThink, wantText string) {
	t.Helper()
	for _, m := range ctx.Messages {
		if m.Role != provider.RoleAssistant {
			continue
		}
		var thinking, text string
		hasCall := false
		for _, b := range m.Content {
			switch b.Type {
			case provider.ContentBlockThinking:
				thinking += b.Thinking
			case provider.ContentBlockText:
				text += b.Text
			case provider.ContentBlockToolCall:
				if b.ToolCallID == toolCallID {
					hasCall = true
				}
			}
		}
		if hasCall {
			assertBlockFieldsEqual(t, toolCallID, thinking, text, wantThink, wantText)
			return
		}
	}
	t.Fatalf("context missing assistant tool_calls message for %s", toolCallID)
}

func assertBlockFieldsEqual(t *testing.T, id, thinking, text, wantThink, wantText string) {
	t.Helper()
	if thinking != wantThink {
		t.Errorf("%s thinking = %q, want %q", id, thinking, wantThink)
	}
	if text != wantText {
		t.Errorf("%s text = %q, want %q", id, text, wantText)
	}
}

func assertToolResultsPresent(t *testing.T, ctx provider.Context, ids ...string) {
	t.Helper()
	found := make(map[string]bool)
	for _, m := range ctx.Messages {
		if m.Role != provider.RoleToolResult {
			continue
		}
		for _, b := range m.Content {
			if b.Type == provider.ContentBlockToolResult {
				found[b.ToolCallID] = true
			}
		}
	}
	for _, id := range ids {
		if !found[id] {
			t.Errorf("context missing tool result for %s", id)
		}
	}
}

func runDSPassbackAgent(t *testing.T, input string, rounds []dsPassbackRound, tools ...Tool) (*Agent, *dsPassbackProvider) {
	t.Helper()
	p := &dsPassbackProvider{
		api:    provider.Api(fmt.Sprintf("test-ds-passback-%d", testProviderCounter.Add(1))),
		rounds: rounds,
	}
	provider.RegisterApiProvider(p)

	agent := NewAgent(Config{
		Model:        testModel(p.api),
		SystemPrompt: "test",
		Tools:        tools,
		Logger:       NewLogger(Error),
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	answer, err := agent.RunAndCollect(ctx, input)
	if err != nil {
		t.Fatalf("RunAndCollect: %v", err)
	}
	if len(rounds) > 0 && rounds[len(rounds)-1].text != "" && !strings.Contains(answer, rounds[len(rounds)-1].text) {
		t.Fatalf("final answer = %q, want substring %q", answer, rounds[len(rounds)-1].text)
	}
	return agent, p
}

func TestDeepSeekToolRounds_PassThinkingBackAsReasoningNotContent(t *testing.T) {
	const think1 = "Continue: resume goal, then edit design/uix-ui.uis."
	const think2 = "Now inspect design/uix-ui.uis relevant parts to add affordances."
	tools := []Tool{
		&autoHealMockTool{name: "ds_probe_a", exec: func(string) (string, error) { return "ok-a", nil }},
		&autoHealMockTool{name: "ds_probe_b", exec: func(string) (string, error) { return "ok-b", nil }},
	}
	agent, p := runDSPassbackAgent(t, "resume", []dsPassbackRound{
		{thinking: think1, toolName: "ds_probe_a", toolID: "call_r1"},
		{thinking: think2, toolName: "ds_probe_b", toolID: "call_r2"},
		{thinking: "Both checks finished.", text: "Design inspected."},
	}, tools...)

	contexts := p.recordedContexts()
	if len(contexts) != 3 {
		t.Fatalf("expected 3 stream rounds, got %d", len(contexts))
	}
	assertAssistantToolCallFields(t, contexts[1], "call_r1", think1, "")
	assertAssistantToolCallFields(t, contexts[2], "call_r1", think1, "")
	assertAssistantToolCallFields(t, contexts[2], "call_r2", think2, "")
	assertToolResultsPresent(t, contexts[2], "call_r1", "call_r2")
	assertHistoryToolThinking(t, agent.GetHistory(), map[string]string{
		"call_r1": think1,
		"call_r2": think2,
	})
}

func assertHistoryToolThinking(t *testing.T, hist []Message, wantByCallID map[string]string) {
	t.Helper()
	seen := 0
	for _, m := range hist {
		if m.Role != Assistant || len(m.ToolCalls) == 0 {
			continue
		}
		for _, tc := range m.ToolCalls {
			want, ok := wantByCallID[tc.ID]
			if !ok {
				continue
			}
			seen++
			if m.Content != "" || m.Thinking != want {
				t.Errorf("history tool message %s = (Content=%q, Thinking=%q), want (%q, %q)", tc.ID, m.Content, m.Thinking, "", want)
			}
		}
	}
	if seen != len(wantByCallID) {
		t.Errorf("found %d matching history tool calls, want %d", seen, len(wantByCallID))
	}
}

func TestDeepSeekToolRounds_ContentAndThinkingStaySeparate(t *testing.T) {
	tool := &autoHealMockTool{name: "ds_probe_c", exec: func(string) (string, error) { return "ok-c", nil }}
	_, p := runDSPassbackAgent(t, "check", []dsPassbackRound{
		{thinking: "Plan the edit.", text: "Checking the file first.", toolName: "ds_probe_c", toolID: "call_t1"},
		{thinking: "Done.", text: "All done."},
	}, tool)

	contexts := p.recordedContexts()
	if len(contexts) != 2 {
		t.Fatalf("expected 2 stream rounds, got %d", len(contexts))
	}
	assertAssistantToolCallFields(t, contexts[1], "call_t1", "Plan the edit.", "Checking the file first.")
}

// --- Wire-level JSON passback through the real GenericStream pipeline -------

type dsWireCapture struct {
	mu     sync.Mutex
	bodies [][]byte
}

func (c *dsWireCapture) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.bodies = append(c.bodies, raw)
	c.mu.Unlock()

	w.Header().Set("Content-Type", "text/event-stream")
	fl, _ := w.(http.Flusher)
	_, _ = io.WriteString(w, "data: {\"id\":\"w1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"reply thought\"}}]}\n\n")
	_, _ = io.WriteString(w, "data: {\"id\":\"w1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\n")
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if fl != nil {
		fl.Flush()
	}
}

func (c *dsWireCapture) lastBody(t *testing.T) []byte {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.bodies) != 1 {
		t.Fatalf("expected 1 HTTP request, got %d", len(c.bodies))
	}
	return c.bodies[0]
}

func seedDeepSeekToolHistory(t *testing.T, think1 string) []provider.Message {
	t.Helper()
	agent := NewAgent(Config{SystemPrompt: "test", Logger: NewLogger(Error)})
	agent.thinkingBuf.WriteString(think1)
	agent.appendAssistantToolCallMessage([]provider.ContentBlock{{
		Type:          provider.ContentBlockToolCall,
		ToolCallID:    "call_27e8",
		ToolName:      "bash",
		ToolArguments: `{"command":"git status"}`,
	}})
	agent.history = append(agent.history, Message{
		Type: Content, Role: ToolRole, ToolCallID: "call_27e8", ToolName: "bash", Content: "clean",
	})
	agent.thinkingBuf.Reset()
	agent.contentBuf.Reset()

	// Round 2: a tool-call turn that genuinely produced no reasoning tokens.
	agent.appendAssistantToolCallMessage([]provider.ContentBlock{{
		Type:          provider.ContentBlockToolCall,
		ToolCallID:    "call_no_think",
		ToolName:      "bash",
		ToolArguments: `{"command":"ls"}`,
	}})
	agent.history = append(agent.history, Message{
		Type: Content, Role: ToolRole, ToolCallID: "call_no_think", ToolName: "bash", Content: "a.go",
	})
	agent.history = append(agent.history, Message{Type: Content, Role: User, Content: "continue"})
	return migrateMessages(agent.GetHistory())
}

func wireToolMessageByCallID(t *testing.T, messages []map[string]any, id string) map[string]any {
	t.Helper()
	for _, m := range messages {
		if m["role"] != "assistant" {
			continue
		}
		tcs, _ := m["tool_calls"].([]any)
		for _, raw := range tcs {
			tc, _ := raw.(map[string]any)
			if tc["id"] == id {
				return m
			}
		}
	}
	t.Fatalf("wire body missing assistant tool_calls message for %s", id)
	return nil
}

func assertWireReasoningPassback(t *testing.T, m map[string]any, id, wantReasoning string) {
	t.Helper()
	if m["content"] != "" {
		t.Errorf("%s wire content = %#v, want empty string (reasoning must not be in content)", id, m["content"])
	}
	if rc, ok := m["reasoning_content"]; !ok || rc != wantReasoning {
		t.Errorf("%s wire reasoning_content = %#v (present=%v), want %q", id, rc, ok, wantReasoning)
	}
}

func TestDeepSeekOpencodeGo_WireBodyCarriesReasoningContentOnToolTurns(t *testing.T) {
	const think1 = "Continue: resume goal, then edit design/uix-ui.uis.\n\nLet me first update goal status to active, and check state."
	capture := &dsWireCapture{}
	srv := httptest.NewServer(http.HandlerFunc(capture.handle))
	defer srv.Close()

	model := provider.Model{
		ID:        "deepseek-v4.1-flash",
		Api:       provider.ApiOpenAICompletions,
		Provider:  provider.Provider("opencode-go"),
		BaseURL:   srv.URL + "/v1/chat/completions",
		Reasoning: true,
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stream, err := provider.Stream(model, provider.Context{
		Context:      reqCtx,
		SystemPrompt: "sys",
		Messages:     seedDeepSeekToolHistory(t, think1),
	}, provider.StreamOptions{APIKey: "test-key", Reasoning: "high"})
	if err != nil {
		t.Fatalf("provider.Stream: %v", err)
	}
	_ = stream.Result()
	if serr := stream.Err(); serr != nil {
		t.Fatalf("stream.Err: %v", serr)
	}

	var wire struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(capture.lastBody(t), &wire); err != nil {
		t.Fatalf("unmarshal wire body: %v", err)
	}

	assertWireReasoningPassback(t, wireToolMessageByCallID(t, wire.Messages, "call_27e8"), "call_27e8", think1)
	assertWireReasoningPassback(t, wireToolMessageByCallID(t, wire.Messages, "call_no_think"), "call_no_think", "")
}
