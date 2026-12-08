// SPDX-License-Identifier: GPL-3.0-or-later

package export

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/transport"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func summaryRef(s transport.RequestSummary) *transport.RequestSummary {
	return &s
}

// TestBuildLLMTrace_ToolResultFollowedUp verifies that a healthy tool round
// trip produces NO "tool result not forwarded" anomaly.
func TestBuildLLMTrace_ToolResultFollowedUp(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{
			Timestamp:    "t1",
			StatusCode:   200,
			FinishReason: "tool_calls",
			RequestSummary: summaryRef(transport.RequestSummary{
				MessageCount: 5, LastRole: "user", Roles: []string{"system", "user"},
			}),
		},
		{
			Timestamp:    "t2",
			StatusCode:   200,
			FinishReason: "stop",
			RequestSummary: summaryRef(transport.RequestSummary{
				MessageCount: 7, LastRole: "assistant",
				ToolCallBlocks:   1,
				ToolResultBlocks: 1, // increased => tool result was forwarded
				Roles:            []string{"assistant", "tool"},
			}),
		},
	}

	trace := buildLLMTrace(entries)
	assert.Len(t, trace.Requests, 2)
	for _, a := range trace.Anomalies {
		assert.NotContains(t, a, "did not increase toolResultBlocks")
	}
}

// TestBuildLLMTrace_ToolResultNotForwarded reproduces the user's hypothesis:
// the model called a tool, but the next request did not include the tool
// result (toolResultBlocks unchanged) -> anomaly flagged.
func TestBuildLLMTrace_ToolResultNotForwarded(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{
			StatusCode:   200,
			FinishReason: "tool_calls",
			RequestSummary: summaryRef(transport.RequestSummary{
				MessageCount: 5, ToolResultBlocks: 0,
			}),
		},
		{
			StatusCode:   200,
			FinishReason: "stop",
			RequestSummary: summaryRef(transport.RequestSummary{
				MessageCount:     6, // grew, but...
				ToolResultBlocks: 0, // ...the tool result was NOT appended
			}),
		},
	}

	trace := buildLLMTrace(entries)
	found := false
	for _, a := range trace.Anomalies {
		if contains(a, "did not increase toolResultBlocks") {
			found = true
		}
	}
	assert.True(t, found, "expected a 'tool result not forwarded' anomaly")
}

// TestBuildLLMTrace_LastRequestWasToolResult flags a turn that ended right
// after a tool result was sent to the model (possible silent stop).
func TestBuildLLMTrace_LastRequestWasToolResult(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{
			StatusCode:   200,
			FinishReason: "tool_calls",
			RequestSummary: summaryRef(transport.RequestSummary{
				MessageCount: 6, LastRole: "tool", LastIsToolResult: true,
				ToolResultBlocks: 1,
			}),
		},
	}
	trace := buildLLMTrace(entries)
	found := false
	for _, a := range trace.Anomalies {
		if contains(a, "lastRole=tool") {
			found = true
		}
	}
	assert.True(t, found)
}

// TestBuildLLMTrace_FinishReasonLength flags a truncated response.
func TestBuildLLMTrace_FinishReasonLength(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{StatusCode: 200, FinishReason: "length",
			RequestSummary: summaryRef(transport.RequestSummary{MessageCount: 3})},
	}
	trace := buildLLMTrace(entries)
	found := false
	for _, a := range trace.Anomalies {
		if contains(a, "finish_reason=length") {
			found = true
		}
	}
	assert.True(t, found)
}

// TestBuildLLMTrace_Empty has no entries and no anomalies.
func TestBuildLLMTrace_Empty(t *testing.T) {
	trace := buildLLMTrace(nil)
	assert.Empty(t, trace.Requests)
	assert.Empty(t, trace.Anomalies)
}

// TestBuildLLMTrace_PendingLastRequest reproduces the luna stuck-session
// export: the final request never finalized (stream still open). The trace
// must carry the pending marker AND an anomaly calling it out — without it an
// open-but-stalled request looks like a healthy completed one.
func TestBuildLLMTrace_PendingLastRequest(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{Timestamp: "t1", StatusCode: 200, FinishReason: "tool_calls",
			RequestSummary: summaryRef(transport.RequestSummary{MessageCount: 5, LastRole: "tool", LastIsToolResult: true, ToolResultBlocks: 1})},
		{Timestamp: "t2", StatusCode: 200, Pending: true,
			RequestSummary: summaryRef(transport.RequestSummary{MessageCount: 7})},
	}
	trace := buildLLMTrace(entries)
	require.Len(t, trace.Requests, 2)
	assert.True(t, trace.Requests[1].Pending, "pending marker must reach the trace")
	found := false
	for _, a := range trace.Anomalies {
		if contains(a, "still in flight at export time") {
			found = true
		}
	}
	assert.True(t, found, "expected a 'still in flight' anomaly for a pending last request")
}

// TestBuildLLMTrace_NoPendingAnomalyWhenFinalized guards against the pending
// flag leaking onto healthy completed timelines.
func TestBuildLLMTrace_NoPendingAnomalyWhenFinalized(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{Timestamp: "t1", StatusCode: 200, FinishReason: "stop",
			RequestSummary: summaryRef(transport.RequestSummary{MessageCount: 3})},
	}
	trace := buildLLMTrace(entries)
	for _, a := range trace.Anomalies {
		assert.NotContains(t, a, "still in flight")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestParseLLMUsage covers the usage shapes the export has to read back from a
// retained SSE tail. A tail can hold several usage objects (streamed deltas);
// the last one wins because it is the final accounting.
func TestParseLLMUsage(t *testing.T) {
	tests := []struct {
		name string
		tail string
		want *llmUsage
	}{
		{
			name: "openai completions with nested cached tokens",
			tail: `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
				`data: {"choices":[{"delta":{}}],"usage":{"prompt_tokens":69735,"completion_tokens":120,"prompt_tokens_details":{"cached_tokens":0}}}`,
			want: &llmUsage{PromptTokens: 69735, CompletionTokens: 120},
		},
		{
			name: "warm prefix keeps its cached count",
			tail: `data: {"usage":{"prompt_tokens":57728,"completion_tokens":9,"prompt_tokens_details":{"cached_tokens":53056}}}`,
			want: &llmUsage{PromptTokens: 57728, CachedTokens: 53056, CompletionTokens: 9},
		},
		{
			name: "anthropic style",
			tail: `event: message_delta` + "\n" + `data: {"usage":{"input_tokens":1200,"output_tokens":80,"cache_read_input_tokens":900}}`,
			want: &llmUsage{PromptTokens: 1200, CachedTokens: 900, CompletionTokens: 80},
		},
		{
			name: "last usage object of a stream wins",
			tail: `data: {"usage":{"prompt_tokens":10,"completion_tokens":1}}` + "\n\n" +
				`data: {"usage":{"prompt_tokens":20,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":15}}}`,
			want: &llmUsage{PromptTokens: 20, CachedTokens: 15, CompletionTokens: 2},
		},
		{name: "no usage present", tail: `data: {"choices":[{"delta":{"content":"hi"}}]}`},
		{name: "truncated usage object", tail: `data: {"usage":{"prompt_tokens":`},
		{name: "all-zero usage is not accounting", tail: `data: {"usage":{"prompt_tokens":0,"completion_tokens":0}}`},
		{name: "empty tail", tail: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseLLMUsage(tt.tail)
			if tt.want == nil {
				if got != nil {
					t.Fatalf("parseLLMUsage = %+v, want nil", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("parseLLMUsage = nil, want %+v", *tt.want)
			}
			if *got != *tt.want {
				t.Errorf("parseLLMUsage = %+v, want %+v", *got, *tt.want)
			}
		})
	}
}

// TestBuildLLMTrace_CacheDropAnomaly pins the per-request cache accounting the
// export was missing: the footer counted CM:4 while diagnostics/trace.json held
// no token numbers at all, so a reader could not tell WHICH request recomputed
// the prefix (export goa-export-20261208-204715, round 17: 57,728 -> 0 cached
// after a tool list change grew the tool array).
func TestBuildLLMTrace_CacheDropAnomaly(t *testing.T) {
	warm := `data: {"usage":{"prompt_tokens":57728,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":53056}}}`
	cold := `data: {"usage":{"prompt_tokens":69735,"completion_tokens":41,"prompt_tokens_details":{"cached_tokens":0}}}`
	entries := []transport.HTTPLogEntry{
		{Timestamp: "t1", StatusCode: 200, ResponseTail: warm, FinishReason: "tool_calls"},
		{Timestamp: "t2", StatusCode: 200, ResponseTail: cold, FinishReason: "stop"},
	}

	trace := buildLLMTrace(entries)
	require.Len(t, trace.Requests, 2)
	require.NotNil(t, trace.Requests[0].Usage)
	assert.Equal(t, 53056, trace.Requests[0].Usage.CachedTokens)
	require.NotNil(t, trace.Requests[1].Usage)
	assert.Equal(t, 69735, trace.Requests[1].Usage.PromptTokens)
	assert.Equal(t, 0, trace.Requests[1].Usage.CachedTokens)

	joined := strings.Join(trace.Anomalies, "\n")
	assert.Contains(t, joined, "request 2 recomputed all 69735 prompt tokens",
		"the cache drop must be flagged with both request numbers and token counts")
	assert.Contains(t, joined, "although request 1 had 53056 cached")
}

// TestBuildLLMTrace_NoCacheDropAnomaly keeps the detector quiet for a healthy
// session that keeps growing its cached prefix.
func TestBuildLLMTrace_NoCacheDropAnomaly(t *testing.T) {
	entries := []transport.HTTPLogEntry{
		{Timestamp: "t1", StatusCode: 200, ResponseTail: `data: {"usage":{"prompt_tokens":1000,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":900}}}`},
		{Timestamp: "t2", StatusCode: 200, ResponseTail: `data: {"usage":{"prompt_tokens":2000,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":1800}}}`},
	}
	trace := buildLLMTrace(entries)
	for _, a := range trace.Anomalies {
		if strings.Contains(a, "recomputed all") {
			t.Fatalf("false cache-drop anomaly: %s", a)
		}
	}
}
