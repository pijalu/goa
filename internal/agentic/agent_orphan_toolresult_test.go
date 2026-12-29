// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// Regression tests for export goa-export-20261229-231721 (kimi-code k3-2-flash):
// an interrupted tool round persisted EventToolCall entries with no matching
// EventToolResult. On session restore EventsToHistory rebuilt an assistant
// message carrying unanswered tool_calls followed by user messages, and nothing
// in the provider-bound projection synthesized the missing results. Every
// subsequent turn (and /compress:summarize) failed HTTP 400:
//
//	an assistant message with 'tool_calls' must be followed by tool messages
//	responding to each 'tool_call_id'.

func TestMigrateMessages_SynthesizesMissingToolResults(t *testing.T) {
	twoCalls := Message{Type: Content, Role: Assistant, ToolCalls: []ToolCallInfo{
		{ID: "s0", Type: "function", Name: "search", Arguments: `{"pattern":"mouse"}`},
		{ID: "b1", Type: "function", Name: "bash", Arguments: `{"command":"ls"}`},
	}}

	tests := []struct {
		name           string
		in             []Message
		want           []string
		wantSynthIDs   map[string]string // callID -> expected ToolName of synthesized result
		wantMissingErr bool
	}{
		{
			name:         "EXP2 zero results followed by user messages",
			in:           []Message{userMsg("q1"), twoCalls, userMsg("q2")},
			want:         []string{"U:q1", "A:s0,b1", "T:s0", "T:b1", "U:q2"},
			wantSynthIDs: map[string]string{"s0": "search", "b1": "bash"},
		},
		{
			name:         "partial results keep real result content and answer missing call",
			in:           []Message{callMsg("c1", "c2"), userMsg("notice"), resultMsg("c2")},
			want:         []string{"A:c1,c2", "T:c2", "T:c1", "U:notice"},
			wantSynthIDs: map[string]string{"c1": "x"},
		},
		{
			name: "complete adjacent results untouched",
			in: []Message{
				userMsg("q"), twoCalls,
				{Type: Content, Role: ToolRole, ToolCallID: "b1", ToolName: "bash", Content: "real-b"},
				{Type: Content, Role: ToolRole, ToolCallID: "s0", ToolName: "search", Content: "real-s"},
			},
			want:         []string{"U:q", "A:s0,b1", "T:b1", "T:s0"},
			wantSynthIDs: map[string]string{},
		},
		{
			name: "elided calls never get synthesized results",
			in: []Message{
				callMsg("c1", "elided"), userMsg("n"),
			},
			want:         []string{"U:[goa-system]", "A:c1", "T:c1", "U:n"},
			wantSynthIDs: map[string]string{"c1": "x"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out := migrateMessages(tt.in)
			got := describeProviderMessages(out)
			if strings.Join(got, " | ") != strings.Join(tt.want, " | ") {
				t.Errorf("migrateMessages sequence:\n got %v\nwant %v", got, tt.want)
			}
			assertNoForeignMessageBetweenCallAndResult(t, out, "orphan repair")
			assertEveryCallAnsweredOnce(t, out)
			assertSynthesizedResults(t, out, tt.wantSynthIDs)
			assertPureMigrationProjection(t, tt.in, out)
		})
	}
}

func assertSynthesizedResults(t *testing.T, out []provider.Message, wantSynthIDs map[string]string) {
	t.Helper()
	synthSeen := map[string]bool{}
	for _, m := range out {
		if m.Role != provider.RoleToolResult {
			continue
		}
		for _, b := range m.Content {
			if b.Type == provider.ContentBlockToolResult {
				assertToolResultBlockExpectation(t, b, wantSynthIDs, synthSeen)
			}
		}
	}
	if len(synthSeen) != len(wantSynthIDs) {
		t.Errorf("synthesized %d results (%v), want %d (%v)", len(synthSeen), synthSeen, len(wantSynthIDs), wantSynthIDs)
	}
}

func assertToolResultBlockExpectation(t *testing.T, b provider.ContentBlock, wantSynthIDs map[string]string, synthSeen map[string]bool) {
	t.Helper()
	wantName, expectedSynth := wantSynthIDs[b.ToolCallID]
	if !expectedSynth {
		if b.IsError && strings.Contains(b.Text, "interrupted before a result was recorded") {
			t.Errorf("result %s was unexpectedly synthesized (text=%q)", b.ToolCallID, b.Text)
		}
		return
	}
	synthSeen[b.ToolCallID] = true
	if !b.IsError || b.ToolName != wantName || strings.TrimSpace(b.Text) == "" {
		t.Errorf("synthesized result %s = (IsError=%v, ToolName=%q, Text=%q), want error with tool name %q and text",
			b.ToolCallID, b.IsError, b.ToolName, b.Text, wantName)
	}
}

func assertPureMigrationProjection(t *testing.T, in []Message, out []provider.Message) {
	t.Helper()
	inBefore := append([]Message(nil), in...)
	_ = migrateMessages(in)
	if !reflect.DeepEqual(in, inBefore) {
		t.Fatal("migrateMessages mutated its input slice")
	}
	if again := migrateMessages(in); !reflect.DeepEqual(out, again) {
		t.Error("migrateMessages is not deterministic across repeated calls on same snapshot")
	}
}

// partial results case in the table above has user before resultMsg("c2") — the real result
// for c2 must be preserved verbatim (not marked IsError).
func TestMigrateMessages_PreservesRealPartialResult(t *testing.T) {
	in := []Message{
		callMsg("c1", "c2"),
		{Type: Content, Role: ToolRole, ToolCallID: "c2", ToolName: "x", Content: "real-c2-output"},
		userMsg("later user"),
	}
	txt, isErr := toolResultTextByID(migrateMessages(in), "c2")
	if txt != "real-c2-output" || isErr {
		t.Errorf("real result c2 = (%q, isErr=%v), want (%q, false)", txt, isErr, "real-c2-output")
	}
}

func toolResultTextByID(msgs []provider.Message, callID string) (string, bool) {
	for _, m := range msgs {
		if m.Role != provider.RoleToolResult {
			continue
		}
		for _, b := range m.Content {
			if b.Type == provider.ContentBlockToolResult && b.ToolCallID == callID {
				return b.Text, b.IsError
			}
		}
	}
	return "", false
}

func TestMigrateMessages_SkipsEmptyNonToolAssistant(t *testing.T) {
	in := []Message{
		userMsg("hi"),
		{Type: Content, Role: Assistant, Content: "", Thinking: ""},
		{Type: Content, Role: Assistant, Content: "", Thinking: "kept reasoning"},
		{Type: Content, Role: Assistant, Content: "", ToolCalls: []ToolCallInfo{{ID: "c1", Type: "function", Name: "read", Arguments: "{}"}}},
		{Type: Content, Role: ToolRole, ToolCallID: "c1", ToolName: "read", Content: "ok"},
	}
	out := migrateMessages(in)
	var asst []provider.Message
	for _, m := range out {
		if m.Role == provider.RoleAssistant {
			asst = append(asst, m)
		}
	}
	if len(asst) != 2 {
		t.Fatalf("expected 2 assistant wire messages (thinking-only + tool call), got %d (%v)", len(asst), describeProviderMessages(out))
	}
	foundThink := false
	for _, b := range asst[0].Content {
		if b.Type == provider.ContentBlockThinking && b.Thinking == "kept reasoning" {
			foundThink = true
		}
	}
	if !foundThink {
		t.Errorf("thinking-only assistant message lost its thinking block: %+v", asst[0].Content)
	}
	if ids := toolCallIDsOf(asst[1].Content); len(ids) != 1 || ids[0] != "c1" {
		t.Errorf("tool-call assistant message lost its tool call: %v", ids)
	}
}

// --- End-to-end EXP2 reproduction through real Agent.Run + summarizeHistory ---

func otmExp2OrphanEvents() []OutputEvent {
	return []OutputEvent{
		{Type: EventContent, Role: User, State: StateContent, Text: "it does not detect my mouse"},
		{Type: EventContent, Role: Assistant, State: StateThinking, IsDelta: true, Text: "plan mouse search"},
		{Type: EventContent, Role: Assistant, State: StateContent, IsDelta: true, Text: "Mode: debug — localize mouse handling."},
		{Type: EventToolCall, State: StateToolCall, ToolName: "search", ToolInput: `{"pattern":"mouse"}`, ToolCallID: "call_s1"},
		{Type: EventToolCall, State: StateToolCall, ToolName: "bash", ToolInput: `{"command":"ls"}`, ToolCallID: "call_b1"},
		// Tools interrupted: no EventToolResult and no EventEnd persisted.
	}
}

func otmToolCallIDs(m map[string]any) []string {
	raw, ok := m["tool_calls"].([]any)
	if !ok {
		return nil
	}
	var ids []string
	for _, item := range raw {
		tc, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id, ok := tc["id"].(string); ok {
			ids = append(ids, id)
		}
	}
	return ids
}

func otmValidateToolPairing(messages []map[string]any) error {
	for i := 0; i < len(messages); i++ {
		role, _ := messages[i]["role"].(string)
		if role == "tool" {
			return fmt.Errorf("orphan tool message at index %d without preceding assistant tool_calls", i)
		}
		if role != "assistant" {
			continue
		}
		ids := otmToolCallIDs(messages[i])
		if len(ids) == 0 {
			continue
		}
		next, missing := otmMissingToolResponses(messages, i+1, ids)
		if len(missing) > 0 {
			return fmt.Errorf("an assistant message with 'tool_calls' must be followed by tool messages responding to each 'tool_call_id'. The following tool_call_ids did not have response messages: %s", strings.Join(missing, ", "))
		}
		i = next - 1
	}
	return nil
}

func otmMissingToolResponses(messages []map[string]any, start int, ids []string) (int, []string) {
	got := map[string]int{}
	j := start
	for ; j < len(messages); j++ {
		if r, _ := messages[j]["role"].(string); r != "tool" {
			break
		}
		tid, _ := messages[j]["tool_call_id"].(string)
		got[tid]++
	}
	var missing []string
	for _, id := range ids {
		if got[id] == 0 {
			missing = append(missing, id)
		}
	}
	return j, missing
}

type otmStrictServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []map[string]any
}

func otmNewStrictServer(reply string) *otmStrictServer {
	s := &otmStrictServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		msgs, _ := body["messages"].([]any)
		var maps []map[string]any
		for _, m := range msgs {
			if mm, ok := m.(map[string]any); ok {
				maps = append(maps, mm)
			}
		}
		if err := otmValidateToolPairing(maps); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"error":{"message":%q,"type":"invalid_request_error"}}`, err.Error()))
			return
		}
		s.mu.Lock()
		s.requests = append(s.requests, body)
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		fl, _ := w.(http.Flusher)
		payload := fmt.Sprintf(`{"id":"r1","object":"chat.completion.chunk","created":1,"model":"k3.2-flash","choices":[{"index":0,"delta":{"content":%q},"finish_reason":"stop"}]}`, reply)
		_, _ = io.WriteString(w, "data: "+payload+"\n\ndata: [DONE]\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	return s
}

func (s *otmStrictServer) countRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func otmKimiTestModel(baseURL string) provider.Model {
	return provider.Model{
		ID:        "k3.2-flash",
		Api:       provider.ApiOpenAICompletions,
		Provider:  provider.Provider("kimi-code"),
		BaseURL:   baseURL + "/v1/chat/completions",
		Reasoning: true,
	}
}

func TestAgentRun_InterruptedRestoredToolRoundDoesNot400(t *testing.T) {
	srv := otmNewStrictServer("Recovered OK.")
	defer srv.Close()

	replayed := EventsToHistory(otmExp2OrphanEvents())
	// Fixture must reproduce EXP2's broken shape: assistant with 2 tool_calls and zero tool results in replayed history.
	var orphanAsst bool
	for _, m := range replayed {
		if m.Role == ToolRole {
			t.Fatal("fixture must not contain tool results")
		}
		if m.Role == Assistant && len(m.ToolCalls) == 2 {
			orphanAsst = true
		}
	}
	if !orphanAsst || countWedgedPairs(rawProviderMessages(replayed)) == 0 {
		t.Fatal("fixture must contain wedged/unanswered tool calls before wire repair")
	}

	agent := NewAgent(Config{
		Model:        otmKimiTestModel(srv.URL),
		SystemPrompt: "sys",
		StreamOptions: provider.StreamOptions{
			APIKey:     "test-key",
			MaxRetries: 1,
		},
		Logger: NewLogger(Error),
	})
	agent.SetHistory(replayed)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	answer, err := agent.RunAndCollect(ctx, "seems the fix create issues")
	if err != nil {
		t.Fatalf("RunAndCollect failed (EXP2 session-bricking reproduction): %v", err)
	}
	if !strings.Contains(answer, "Recovered OK.") {
		t.Errorf("answer = %q, want substring %q", answer, "Recovered OK.")
	}
	if n := srv.countRequests(); n != 1 {
		t.Errorf("expected exactly 1 accepted HTTP request, got %d", n)
	}
	// Live a.history must stay append-only: synthetic results belong only to the
	// wire projection, never appended into the agent's durable history.
	for _, m := range agent.GetHistory() {
		if strings.Contains(m.Content, "interrupted before a result was recorded") {
			t.Error("synthesized wire-only result leaked into live agent history")
		}
	}
	assertNoForeignMessageBetweenCallAndResult(t, migrateMessages(agent.GetHistory()), "live history after turn")
}

func TestSummarizeHistory_OrphanedToolCallsSendsPairedRequests(t *testing.T) {
	srv := otmNewStrictServer("## Summary\ncheckpoint text")
	defer srv.Close()

	agent := NewAgent(Config{
		Model:         otmKimiTestModel(srv.URL),
		SystemPrompt:  "sys",
		StreamOptions: provider.StreamOptions{APIKey: "test-key", MaxRetries: 1},
		Logger:        NewLogger(Error),
	})
	agent.SetHistory(EventsToHistory(otmExp2OrphanEvents()))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	summary, _, err := agent.summarizeHistory(ctx)
	if err != nil {
		t.Fatalf("summarizeHistory (/compress:summarize) failed on restored interrupted history: %v", err)
	}
	if !strings.Contains(summary, "checkpoint text") {
		t.Errorf("summary = %q, want checkpoint text", summary)
	}
	if n := srv.countRequests(); n != 1 {
		t.Errorf("expected exactly 1 accepted summarize HTTP request, got %d", n)
	}
}
