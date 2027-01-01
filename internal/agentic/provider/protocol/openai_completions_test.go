// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package protocol

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/diag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestResolveOpenAICompat_ReasoningContentFlagPropagation is the regression
// test for the thinking-mode 400: the opencode variant profile
// carries requires_reasoning_content_on_assistant_messages=true, but
// resolveOpenAICompat dropped it, so proxied DeepSeek models 400'd with
// "reasoning_content in the thinking mode must be passed back".
func TestResolveOpenAICompat_ReasoningContentFlagPropagation(t *testing.T) {
	profile := schema.VariantProfile{
		Compat: schema.CompatFlags{
			RequiresReasoningContentOnAssistantMessages: true,
		},
	}
	compat := resolveOpenAICompat(schema.Model{}, profile)
	assert.True(t, compat.RequiresReasoningContentOnAssistantMessages,
		"profile flag must reach the serializer compat")

	compat = resolveOpenAICompat(schema.Model{}, schema.VariantProfile{})
	assert.False(t, compat.RequiresReasoningContentOnAssistantMessages,
		"flag defaults off without a profile requirement")
}

// TestConvertAssistantMessage_ReasoningContent pins reasoning_content passback:
// tool-call turns pass thinking back; when the profile requires
// reasoning_content on assistant messages (DeepSeek thinking-mode tool passback,
// where the API 400s without it and the template expects it on all assistant
// turns of tool-enabled conversations), non-blank thinking also passes back on
// plain turns and DeepSeek BOS/EOS special-token strings are stripped. Without
// the flag plain turns omit reasoning_content. Tool-call turns without thinking
// force an empty reasoning_content key when the flag is on.
func TestConvertAssistantMessage_ReasoningContent(t *testing.T) {
	toolCallBlock := schema.ContentBlock{
		Type:          schema.ContentBlockToolCall,
		ToolCallID:    "call_1",
		ToolName:      "read",
		ToolArguments: `{"path":"PLAN.md"}`,
	}
	thinkingBlock := schema.ContentBlock{Type: schema.ContentBlockThinking, Thinking: "chain of thought"}
	textBlock := schema.ContentBlock{Type: schema.ContentBlockText, Text: "answer"}
	assistantMsg := func(blocks ...schema.ContentBlock) schema.Message {
		return schema.Message{Role: schema.RoleAssistant, Content: blocks}
	}

	t.Run("plain turn with thinking and flag off drops reasoning_content", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(thinkingBlock, textBlock), openAICompletionsCompat{})
		_, ok := out["reasoning_content"]
		assert.False(t, ok, "plain turn with flag off: reasoning_content must be dropped")
		assert.Equal(t, "answer", out["content"])
	})

	t.Run("plain turn with thinking and flag on passes reasoning_content", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(thinkingBlock, textBlock),
			openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		assert.Equal(t, "chain of thought", out["reasoning_content"],
			"DeepSeek passback with tools present requires reasoning_content on non-tool turns too")
		assert.Equal(t, "answer", out["content"])
	})

	t.Run("plain turn with whitespace-only thinking and flag on omits reasoning_content", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(
			schema.ContentBlock{Type: schema.ContentBlockThinking, Thinking: "  \n\t"},
			textBlock,
		), openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		_, ok := out["reasoning_content"]
		assert.False(t, ok, "whitespace-only thinking must not be sent as non-empty reasoning_content")
	})

	t.Run("flag on strips DeepSeek BOS and EOS special tokens from reasoning_content", func(t *testing.T) {
		polluted := schema.ContentBlock{Type: schema.ContentBlockThinking, Thinking: "plan <｜begin▁of▁sentence｜> next <｜end▁of▁sentence｜> end"}
		plain := convertAssistantMessage(assistantMsg(polluted, textBlock),
			openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		rc, _ := plain["reasoning_content"].(string)
		assert.Equal(t, "plan  next  end", plain["reasoning_content"])
		assert.NotContains(t, rc, "<｜begin▁of▁sentence｜>")
		assert.NotContains(t, rc, "<｜end▁of▁sentence｜>")

		toolTurn := convertAssistantMessage(assistantMsg(polluted, toolCallBlock),
			openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		assert.Equal(t, "plan  next  end", toolTurn["reasoning_content"])
	})

	t.Run("tool-call turn passes thinking back verbatim", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(thinkingBlock, toolCallBlock), openAICompletionsCompat{})
		assert.Equal(t, "chain of thought", out["reasoning_content"],
			"tool-call turn: reasoning_content must pass back even without the flag")
	})

	t.Run("tool-call turn without thinking gets forced empty key when flag on", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(toolCallBlock),
			openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		rc, ok := out["reasoning_content"]
		require.True(t, ok, "flag on: tool-call turn must carry the reasoning_content key")
		assert.Equal(t, "", rc)
	})

	t.Run("tool-call turn without thinking and flag off omits key", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(toolCallBlock), openAICompletionsCompat{})
		_, ok := out["reasoning_content"]
		assert.False(t, ok, "flag off + no thinking: reasoning_content must be absent")
	})

	t.Run("tool-call turn with thinking and flag on keeps thinking text", func(t *testing.T) {
		out := convertAssistantMessage(assistantMsg(thinkingBlock, toolCallBlock),
			openAICompletionsCompat{RequiresReasoningContentOnAssistantMessages: true})
		assert.Equal(t, "chain of thought", out["reasoning_content"])
	})
}

// TestResolveProfile_OpencodeCarriesReasoningContentFlag verifies the
// embedded opencode variant (zen proxy, DeepSeek-class models) resolves with
// the requirement set for a proxied deepseek model id unknown to the models
// registry.
func TestResolveProfile_OpencodeCarriesReasoningContentFlag(t *testing.T) {
	profile := schema.ResolveProfile(schema.Model{
		ID:       "deepseek-v4-flash-free",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.Provider("opencode"),
		BaseURL:  "https://opencode.ai/zen",
	})
	assert.True(t, profile.Compat.RequiresReasoningContentOnAssistantMessages,
		"embedded opencode variant must require reasoning_content passback")
}

// TestSummarizeRequestIsStrictAppendOfConversation proves the CA1 wire
// contract on the DeepSeek route WITHOUT any provider call: the summarize
// request body (conversation system prompt + tools + history, with the
// instruction appended as the final user message — the shape
// agentic.summarizeHistory builds) serializes to a byte-prefix of the next
// conversation turn's body, minus only the diverging final message. On
// DeepSeek's automatic prefix caching, everything up to that final message
// is a cache hit; the pre-fix shape (summarizer system prompt, no tools)
// missed from token 0.
func TestSummarizeRequestIsStrictAppendOfConversation(t *testing.T) {
	model := schema.Model{
		ID:       "deepseek-v4-flash",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.ProviderDeepSeek,
		BaseURL:  "https://api.deepseek.com",
	}
	profile := schema.ResolveProfile(model)
	opts := schema.StreamOptions{}
	tools := []schema.ToolSchema{{
		Name:        "bash",
		Description: "run a command",
		InputSchema: map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}},
	}}
	history := []schema.Message{
		schema.NewUserMessage("first question"),
		schema.NewAssistantMessage([]schema.ContentBlock{{Type: schema.ContentBlockText, Text: "first answer"}}),
		schema.NewUserMessage("second question"),
		schema.NewAssistantMessage([]schema.ContentBlock{{Type: schema.ContentBlockText, Text: "second answer"}}),
	}
	const systemPrompt = "You are helpful."

	p := ForAPI(schema.ApiOpenAICompletions)
	build := func(msgs []schema.Message) map[string]any {
		body, err := p.BuildRequest(model, schema.Context{
			SystemPrompt: systemPrompt,
			Messages:     msgs,
			Tools:        tools,
		}, opts, profile)
		require.NoError(t, err)
		var req map[string]any
		require.NoError(t, json.Unmarshal(body, &req))
		return req
	}

	// Conversation request: prefix + next user turn.
	conversation := build(append(append([]schema.Message{}, history...), schema.NewUserMessage("third question")))
	// Summarize request (post-CA1 shape): prefix + instruction.
	summarize := build(append(append([]schema.Message{}, history...), schema.NewUserMessage(
		"Summarize the conversation above concisely, preserving key facts, decisions, and context.")))

	convMsgs, ok := conversation["messages"].([]any)
	require.True(t, ok)
	sumMsgs, ok := summarize["messages"].([]any)
	require.True(t, ok)
	require.Equal(t, len(convMsgs), len(sumMsgs),
		"both requests must carry system + history + one trailing user message")

	// Tools arrays must be identical — a tools change realigns every
	// subsequent token and would forfeit the cached prefix.
	assert.Equal(t, conversation["tools"], summarize["tools"], "tools must serialize identically")

	// Every message except the final one must serialize byte-identically:
	// same leading system message, same history — only the trailing user
	// message (turn prompt vs. instruction) diverges.
	marshal := func(v any) string { b, err := json.Marshal(v); require.NoError(t, err); return string(b) }
	for i := 0; i < len(convMsgs)-1; i++ {
		require.Equal(t, marshal(convMsgs[i]), marshal(sumMsgs[i]),
			"message %d must be byte-identical across conversation and summarize requests", i)
	}
	require.NotEqual(t, marshal(convMsgs[len(convMsgs)-1]), marshal(sumMsgs[len(sumMsgs)-1]),
		"only the final user message may differ")

	// The shared leading message is the conversation's own system prompt —
	// the pre-fix failure was a swapped-in summarizer system prompt here.
	first, ok := sumMsgs[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "system", first["role"])
	assert.Equal(t, systemPrompt, first["content"])

	// And the trailing summarize message is the user-role instruction.
	last, ok := sumMsgs[len(sumMsgs)-1].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "user", last["role"])
	assert.Contains(t, last["content"], "Summarize the conversation above")
}

// ---------------------------------------------------------------------------
// P21 (DS2) — default max-tokens resolution
// ---------------------------------------------------------------------------

func buildOpenAIRequest(t *testing.T, model schema.Model, opts schema.StreamOptions) map[string]any {
	t.Helper()
	profile := schema.ResolveProfile(model)
	body, err := ForAPI(schema.ApiOpenAICompletions).BuildRequest(model, schema.Context{
		Messages: []schema.Message{schema.NewUserMessage("hi")},
	}, opts, profile)
	require.NoError(t, err)
	var req map[string]any
	require.NoError(t, json.Unmarshal(body, &req))
	return req
}

// TestDefaultMaxTokens_MaterializedOnDeepSeekRoute is the P21 acceptance core:
// on the DeepSeek route with no explicit max_tokens, the wire request carries
// the catalog's default_max_tokens (256000) in the max_tokens field instead of
// omitting it — the request is always explicit and reconstructable (dsh
// adapter DEFAULT_MAX_TOKENS=256_000, adapter.ts:91-93).
func TestDefaultMaxTokens_MaterializedOnDeepSeekRoute(t *testing.T) {
	model := schema.Model{
		ID:       "deepseek-v4-flash",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.ProviderDeepSeek,
		BaseURL:  "https://api.deepseek.com",
	}
	req := buildOpenAIRequest(t, model, schema.StreamOptions{})
	assert.Equal(t, float64(256000), req["max_tokens"],
		"DeepSeek route without explicit max_tokens must materialize the catalog default")
}

// TestDefaultMaxTokens_ExplicitWins is the P21 acceptance guard: an explicit
// request value always wins over the catalog default (dsh: "an explicit cap
// wins").
func TestDefaultMaxTokens_ExplicitWins(t *testing.T) {
	model := schema.Model{
		ID:       "deepseek-v4-flash",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.ProviderDeepSeek,
		BaseURL:  "https://api.deepseek.com",
	}
	req := buildOpenAIRequest(t, model, schema.StreamOptions{MaxTokens: 100})
	assert.Equal(t, float64(100), req["max_tokens"],
		"explicit max_tokens must always win over the catalog default")
}

// TestDefaultMaxTokens_OmittedWithoutCatalogDefault verifies providers without
// a catalog default_max_tokens keep the historical behavior: no max_tokens
// field when the request doesn't set one (the server applies its own default).
func TestDefaultMaxTokens_OmittedWithoutCatalogDefault(t *testing.T) {
	model := schema.Model{
		ID:       "gpt-4o",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.ProviderOpenAI,
		BaseURL:  "https://api.openai.com/v1",
	}
	req := buildOpenAIRequest(t, model, schema.StreamOptions{})
	_, ok := req["max_completion_tokens"]
	assert.False(t, ok, "provider without catalog default must omit max_completion_tokens")
	_, ok = req["max_tokens"]
	assert.False(t, ok, "provider without catalog default must omit max_tokens")
}

// TestDefaultMaxTokens_LogsDefaultedField is the P21 "log which fields came
// from defaults" guard: materializing the catalog default emits a diagnostic
// line naming the field and its source, while an explicit value stays silent.
//
// B21: the line has to say *why* the value applies (a reader could not tell a
// safe fallback from a model's maximum output), and it must appear once per
// (model, source) — it used to repeat on every request, straight onto the TUI's
// screen.
func TestDefaultMaxTokens_LogsDefaultedField(t *testing.T) {
	model := schema.Model{
		ID:       "deepseek-v4-flash",
		Api:      schema.ApiOpenAICompletions,
		Provider: schema.ProviderDeepSeek,
		BaseURL:  "https://api.deepseek.com",
	}

	var buf bytes.Buffer
	oldSink := diag.Writer()
	diag.SetOutput(&buf)
	oldNotes := maxTokensNotes
	maxTokensNotes = &defaultNotes{}
	defer func() { diag.SetOutput(oldSink); maxTokensNotes = oldNotes }()

	buildOpenAIRequest(t, model, schema.StreamOptions{})
	logged := buf.String()
	assert.Contains(t, logged, "max_tokens",
		"default materialization must log the field name")
	assert.Contains(t, logged, "provider",
		"default materialization must log the source")
	assert.Contains(t, logged, "model=deepseek-v4-flash",
		"default materialization must name the model")
	assert.Contains(t, logged, "provider catalog default applies",
		"the line must say why the value applies")

	// The same resolution must not be reported again on the next request.
	buf.Reset()
	buildOpenAIRequest(t, model, schema.StreamOptions{})
	assert.Empty(t, buf.String(),
		"a repeated (model, source) resolution must not log again")

	// An explicit value never logs.
	buf.Reset()
	buildOpenAIRequest(t, model, schema.StreamOptions{MaxTokens: 100})
	assert.Empty(t, buf.String(),
		"an explicit max_tokens must not log a default materialization")
}

// TestDefaultMaxTokens_ReasoningCeilingWording pins the line the report in B21
// quoted: a model with no provider default and no explicit cap is capped at its
// own maximum output, and the message must say exactly that instead of calling a
// model's ceiling a "default".
func TestDefaultMaxTokens_ReasoningCeilingWording(t *testing.T) {
	model := schema.Model{
		ID:        "deepseek-v4.1-flash",
		Api:       schema.ApiOpenAICompletions,
		Provider:  "opencode-go",
		BaseURL:   "https://example.invalid/v1",
		MaxTokens: 384000,
		Reasoning: true,
	}

	var buf bytes.Buffer
	oldSink := diag.Writer()
	diag.SetOutput(&buf)
	oldNotes := maxTokensNotes
	maxTokensNotes = &defaultNotes{}
	defer func() { diag.SetOutput(oldSink); maxTokensNotes = oldNotes }()

	req := buildOpenAIRequest(t, model, schema.StreamOptions{})
	assert.Equal(t, float64(384000), req["max_tokens"],
		"the model's output ceiling must cap the request")

	logged := buf.String()
	assert.Contains(t, logged, "max_tokens=384000",
		"the line must state the resolved value")
	assert.Contains(t, logged, "model's maximum output applies",
		"the line must say the ceiling is what applies")
	assert.Contains(t, logged, "model=deepseek-v4.1-flash",
		"the line must name the model")
	assert.Contains(t, logged, "provider=opencode-go",
		"the line must name the provider")
	assert.NotContains(t, logged, "came from",
		"the old wording is what B21 reported as unclear")
}
