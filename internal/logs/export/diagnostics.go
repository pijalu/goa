// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package export

import (
	"encoding/json"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/transport"
)

// llmTrace is an agent-friendly, compact timeline of the most recent LLM
// requests plus automatically detected anomalies. It lets a reader diagnose
// issues such as "a tool result was never sent back to the model" or "the
// model was truncated mid-reasoning" without scanning thousands of events.
type llmTrace struct {
	Requests  []llmTraceRequest `json:"requests"`
	Anomalies []string          `json:"anomalies,omitempty"`
}

type llmTraceRequest struct {
	Seq              int      `json:"seq"`
	Timestamp        string   `json:"timestamp"`
	Model            string   `json:"model,omitempty"`
	StatusCode       int      `json:"statusCode,omitempty"`
	DurationMs       int64    `json:"durationMs"`
	Pending          bool     `json:"pending,omitempty"` // in-flight at export time
	MessageCount     int      `json:"messageCount"`
	LastRole         string   `json:"lastRole,omitempty"`
	LastIsToolResult bool     `json:"lastIsToolResult"`
	ToolCallBlocks   int      `json:"toolCallBlocks"`
	ToolResultBlocks int      `json:"toolResultBlocks"`
	Roles            []string `json:"roles,omitempty"`
	FinishReason     string   `json:"finishReason,omitempty"`
	Error            string   `json:"error,omitempty"`
	// Usage is the provider's token accounting for this request, parsed from
	// the retained response tail. Prompt caching dominates the cost of a long
	// session, and a request that recomputed a warm prefix is only visible
	// here: the footer counters aggregate a whole session, so an export can
	// show "CM:4" with no per-request numbers to point at.
	Usage *llmUsage `json:"usage,omitempty"`
}

// llmUsage is one request's token accounting, normalised across providers.
type llmUsage struct {
	PromptTokens     int `json:"promptTokens,omitempty"`
	CachedTokens     int `json:"cachedTokens,omitempty"`
	CompletionTokens int `json:"completionTokens,omitempty"`
}

// usageWire is the union of the usage shapes providers put on the wire:
// OpenAI chat-completions (prompt_tokens/completion_tokens, cached count nested
// in prompt_tokens_details) and Anthropic-style
// (input_tokens/output_tokens/cache_read_input_tokens).
type usageWire struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadInput   int `json:"cache_read_input_tokens"`
	PromptDetails    *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// parseLLMUsage extracts the last "usage" object of a response tail. Tails are
// SSE text (a run of `data: {...}` lines), so the object is located textually
// and decoded as one JSON value; anything unparseable yields nil rather than a
// zero usage, which would read as a full cache miss.
func parseLLMUsage(tail string) *llmUsage {
	idx := strings.LastIndex(tail, `"usage"`)
	if idx < 0 {
		return nil
	}
	open := strings.IndexByte(tail[idx:], '{')
	if open < 0 {
		return nil
	}
	var w usageWire
	if err := json.NewDecoder(strings.NewReader(tail[idx+open:])).Decode(&w); err != nil {
		return nil
	}
	u := llmUsage{
		PromptTokens:     firstNonZero(w.PromptTokens, w.InputTokens),
		CompletionTokens: firstNonZero(w.CompletionTokens, w.OutputTokens),
		CachedTokens:     w.CacheReadInput,
	}
	if w.PromptDetails != nil {
		u.CachedTokens = firstNonZero(w.PromptDetails.CachedTokens, w.CacheReadInput)
	}
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.CachedTokens == 0 {
		return nil
	}
	return &u
}

func firstNonZero(values ...int) int {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

// buildLLMTrace derives a compact diagnostic timeline from the HTTP log
// snapshot and flags patterns that commonly explain a silent stop.
func buildLLMTrace(entries []transport.HTTPLogEntry) llmTrace {
	trace := llmTrace{Requests: make([]llmTraceRequest, 0, len(entries))}
	if len(entries) == 0 {
		return trace
	}

	for i, e := range entries {
		req := llmTraceRequest{
			Seq:          i + 1,
			Timestamp:    e.Timestamp,
			StatusCode:   e.StatusCode,
			DurationMs:   e.DurationMs,
			Pending:      e.Pending,
			FinishReason: e.FinishReason,
			Error:        e.Error,
		}
		if e.RequestSummary != nil {
			req.Model = e.RequestSummary.Model
			req.MessageCount = e.RequestSummary.MessageCount
			req.LastRole = e.RequestSummary.LastRole
			req.LastIsToolResult = e.RequestSummary.LastIsToolResult
			req.ToolCallBlocks = e.RequestSummary.ToolCallBlocks
			req.ToolResultBlocks = e.RequestSummary.ToolResultBlocks
			req.Roles = e.RequestSummary.Roles
		}
		req.Usage = parseLLMUsage(e.ResponseTail)
		trace.Requests = append(trace.Requests, req)
	}

	trace.Anomalies = detectLLMAnomalies(trace.Requests)
	return trace
}

// detectLLMAnomalies inspects the request timeline for patterns that commonly
// explain a session that silently stopped. Each detector is a small function so
// the composite stays within the complexity budget.
func detectLLMAnomalies(reqs []llmTraceRequest) []string {
	if len(reqs) == 0 {
		return nil
	}
	var flags []string
	flags = append(flags, lastRequestAnomaly(reqs)...)
	flags = append(flags, pendingRequestAnomaly(reqs)...)    // returns at most one
	flags = append(flags, toolResultForwardAnomaly(reqs)...) // returns at most one
	flags = append(flags, perRequestAnomalies(reqs)...)
	flags = append(flags, cacheDropAnomalies(reqs)...)
	return flags
}

// cacheDropAnomalies flags requests whose prompt cache collapsed: a warm
// predecessor followed by a request that recomputed the prefix from zero. This
// is the per-request view the session footer cannot give — it only counts
// misses — and it is what identifies a cache bust after the fact (export
// goa-export-20261208-204715: round 17 went 57,728 →0 cached tokens after a
// tool schema change mid-session altered the tool array).
func cacheDropAnomalies(reqs []llmTraceRequest) []string {
	var flags []string
	warmIdx := -1
	for i := range reqs {
		u := reqs[i].Usage
		if u == nil {
			continue
		}
		if warmIdx >= 0 && u.CachedTokens == 0 && u.PromptTokens > 0 {
			warm := reqs[warmIdx].Usage
			flags = append(flags, "request "+itoa(reqs[i].Seq)+" recomputed all "+itoa(u.PromptTokens)+
				" prompt tokens although request "+itoa(reqs[warmIdx].Seq)+" had "+itoa(warm.CachedTokens)+
				" cached: the provider prefix cache went cold (look for a request-prefix change — "+
				"tool array, system prompt, or cache identity — or a server-side eviction/TTL expiry)")
		}
		if u.CachedTokens > 0 {
			warmIdx = i
		}
	}
	return flags
}

// pendingRequestAnomaly flags a final request that is still in flight at
// export time: the stream never closed, which is the signature of a provider
// stall (the luna stuck-session case — without this flag the open request is
// indistinguishable from a healthy completed one).
func pendingRequestAnomaly(reqs []llmTraceRequest) []string {
	last := reqs[len(reqs)-1]
	if !last.Pending {
		return nil
	}
	return []string{"request " + itoa(last.Seq) + " is still in flight at export time (stream open, never finalized) — " +
		"the provider may have stalled; responseBody/responseTail hold the bytes received so far"}
}

// lastRequestAnomaly flags the final request when it ended after a tool result
// was sent (possible silent stop) or was truncated by a length cap.
func lastRequestAnomaly(reqs []llmTraceRequest) []string {
	last := reqs[len(reqs)-1]
	var flags []string
	if last.LastIsToolResult {
		flags = append(flags, "last request sent a tool result back to the model (lastRole=tool); "+
			"verify whether the model actually responded — if no later request exists, "+
			"the tool result may not have been followed up (possible silent stop)")
	}
	if strings.EqualFold(last.FinishReason, "length") {
		flags = append(flags, "last response finished with finish_reason=length: the model was truncated "+
			"(likely hit a max-tokens/reasoning cap) and may not have produced content or a tool call")
	}
	return flags
}

// toolResultForwardAnomaly detects a tool round-trip where the next request did
// not append the freshly executed tool result (toolResultBlocks unchanged).
func toolResultForwardAnomaly(reqs []llmTraceRequest) []string {
	for i := 1; i < len(reqs); i++ {
		prev, cur := reqs[i-1], reqs[i]
		if cur.ToolResultBlocks == prev.ToolResultBlocks &&
			cur.MessageCount > prev.MessageCount && prev.FinishReason != "" {
			return []string{"request " + itoa(cur.Seq) + " did not increase toolResultBlocks over request " +
				itoa(prev.Seq) + " (a tool result may not have been forwarded)"}
		}
	}
	return nil
}

// perRequestAnomalies flags errors and non-2xx status codes across requests.
func perRequestAnomalies(reqs []llmTraceRequest) []string {
	var flags []string
	for _, r := range reqs {
		if r.Error != "" {
			flags = append(flags, "request "+itoa(r.Seq)+" errored: "+r.Error)
		}
		if r.StatusCode != 0 && (r.StatusCode < 200 || r.StatusCode >= 300) {
			flags = append(flags, "request "+itoa(r.Seq)+" returned HTTP "+itoa(r.StatusCode))
		}
	}
	return flags
}

// itoa is a strconv-free int->string helper to keep imports minimal.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
