// SPDX-License-Identifier: GPL-3.0-or-later

package agentic

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider"
)

// Regression tests for export goa-export-20261229-231445 (deepseek-v4.1-flash
// via opencode-go): after dde9e8f9 stopped promoting Thinking into Content,
// three context shapes still taught DeepSeek to close <think> immediately
// (rendering <think></think> in DeepSeek-V4.1's chat_template.jinja whenever
// tools are present, or dropping non-tool reasoning):
//   1. convertAssistantMessage dropped reasoning_content on non-tool turns.
//   2. Summarize compaction landed a [user(frame), assistant(summary)] pair
//      (duplicating summary text and putting a <think></think> assistant stub
//      right after the first post-compaction user message).
//   3. Hallucinated DeepSeek BOS/EOS special-token strings were echoed back
//      verbatim inside reasoning_content.

func TestDeepSeekWire_NonToolReasoningPassbackAndBosStrip(t *testing.T) {
	const reasoning = "Plain-turn reasoning <｜begin▁of▁sentence｜> without BOS <｜end▁of▁sentence｜> tail"
	var wireBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &wireBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"w1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"OK\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()

	agent := NewAgent(Config{SystemPrompt: "sys", Logger: NewLogger(Error)})
	agent.SetHistory([]Message{
		{Type: Content, Role: User, Content: "first question"},
		{Type: Content, Role: Assistant, Content: "plain answer", Thinking: reasoning},
		{Type: Content, Role: User, Content: "follow up"},
	})

	model := provider.Model{
		ID:        "deepseek-v4.1-flash",
		Api:       provider.ApiOpenAICompletions,
		Provider:  provider.Provider("opencode-go"),
		BaseURL:   srv.URL + "/v1/chat/completions",
		Reasoning: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	stream, err := provider.Stream(model, provider.Context{
		Context:      ctx,
		SystemPrompt: "sys",
		Messages:     agent.buildProviderHistory(),
	}, provider.StreamOptions{APIKey: "k", Reasoning: "high"})
	if err != nil {
		t.Fatalf("provider.Stream: %v", err)
	}
	_ = stream.Result()
	if serr := stream.Err(); serr != nil {
		t.Fatalf("stream.Err: %v", serr)
	}

	msgs, _ := wireBody["messages"].([]any)
	if len(msgs) == 0 {
		t.Fatal("no wire messages captured")
	}
	found := false
	for _, raw := range msgs {
		m, _ := raw.(map[string]any)
		if m["role"] == "assistant" && m["content"] == "plain answer" {
			found = true
			wantRC := "Plain-turn reasoning  without BOS  tail"
			if got, ok := m["reasoning_content"].(string); !ok || got != wantRC {
				t.Errorf("non-tool assistant wire reasoning_content = %#v (present=%v), want %q", m["reasoning_content"], ok, wantRC)
			}
		}
	}
	if !found {
		t.Fatalf("wire body missing plain answer assistant message: %v", msgs)
	}
}

func TestLandCheckpoint_SingleUserCheckpointMatchesReplayAndSurface(t *testing.T) {
	agent := NewAgent(Config{SystemPrompt: "sys", Logger: NewLogger(Error)})
	agent.history = []Message{
		{Type: Content, Role: System, Content: "sys"},
		{Type: Content, Role: User, Content: "do work"},
		{Type: Content, Role: Assistant, Content: "worked"},
	}

	const summaryBody = "CHECKPOINT_BODY_UNIQUE_XYZ"
	_, landedSummary, _ := agent.landCheckpoint(summaryBody)
	landed := agent.GetHistory()

	if landedSummary != summaryBody {
		t.Fatalf("landedSummary = %q, want %q", landedSummary, summaryBody)
	}
	wantLanded := []Message{{Type: Content, Role: User, Content: frameCompactedSummary(summaryBody)}}
	if !reflect.DeepEqual(landed, wantLanded) {
		t.Errorf("landed history = %+v, want single user checkpoint %+v", landed, wantLanded)
	}
	if n := strings.Count(landed[0].Content, summaryBody); n != 1 {
		t.Errorf("summary body appears %d times in checkpoint, want exactly 1", n)
	}
	for _, m := range landed {
		if m.Role == Assistant {
			t.Errorf("landed checkpoint must not contain an assistant summary stub: %+v", m)
		}
	}

	// Build compaction transaction events for replay parity check.
	replayEvents := []OutputEvent{
		{Type: EventCompactionSummary, CompactionTx: &CompactionTx{
			ID: "cx1", Strategy: string(CompressionSummarize), Summary: landedSummary,
			ShadowedStart: 0, ShadowedEnd: 3, ShadowedCount: 3,
		}},
	}
	replayed := EventsToHistory(replayEvents)
	if !reflect.DeepEqual(replayed, landed) {
		t.Errorf("EventsToHistory replay = %+v, want identical to live landed history %+v", replayed, landed)
	}

	// SurfaceProjector.fold must project the same single checkpoint (no assistant duplicate).
	p := NewSurfaceProjector(SessionReferenceMaxBytes)
	p.fold(summaryBody)
	msgs, stats := p.Surface()
	if !stats.Folded {
		t.Fatal("SurfaceProjector.stats.Folded = false, want true")
	}
	if len(msgs) != 1 {
		t.Fatalf("SurfaceProjector produced %d messages after fold, want 1: %+v", len(msgs), msgs)
	}
	if msgs[0].Role != User || !msgs[0].Checkpoint || msgs[0].Content != frameCompactedSummary(summaryBody) {
		t.Errorf("SurfaceProjector checkpoint = %+v, want single framed user checkpoint", msgs[0])
	}
}
