// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

// Api identifies the wire protocol / API shape used to communicate with an LLM.
// Each constant corresponds to a distinct message format, streaming protocol,
// and auth mechanism. A single provider may expose multiple APIs.
type Api string

const (
	ApiOpenAICompletions    Api = "openai-completions"
	ApiOpenAIResponses      Api = "openai-responses"
	ApiOpenAICodexResponses Api = "openai-codex-responses"
	ApiAzureOpenAIResponses Api = "azure-openai-responses"
	ApiAnthropicMessages    Api = "anthropic-messages"
	ApiGoogleGenerativeAI   Api = "google-generative-ai"
	ApiGoogleVertex         Api = "google-vertex"
	ApiMistralConversations Api = "mistral-conversations"
	ApiBedrockConverse      Api = "bedrock-converse-stream"
)

// Image generation protocols. These are wire protocols, not chat protocols: a
// provider that declares one of them can serve images even when the model ids
// it lists for chat cannot (see specs/image-generation-plan.md §6).
const (
	// ApiOpenAIImages is `POST /images/generations` + `/images/edits`.
	ApiOpenAIImages Api = "openai-images"
	// ApiGoogleImages is Gemini image-out via `:generateContent`.
	ApiGoogleImages Api = "google-images"
	// ApiGoogleImagen is Imagen via `:predict`.
	ApiGoogleImagen Api = "google-imagen"
	// ApiOpenAIResponsesImages is the hosted `image_generation` tool on the
	// Responses API (also reachable through the Codex OAuth transport).
	ApiOpenAIResponsesImages Api = "openai-responses-images"
	// ApiOpenRouterImages is OpenRouter's dedicated `POST /images`.
	ApiOpenRouterImages Api = "openrouter-images"
	// ApiOpenRouterChatImages is OpenRouter image-out via `/chat/completions`
	// with the `modalities` switch.
	ApiOpenRouterChatImages Api = "openrouter-chat-images"
)

// Provider identifies an LLM service provider. Multiple providers may share
// the same API protocol.
type Provider string

const (
	ProviderOpenAI     Provider = "openai"
	ProviderAnthropic  Provider = "anthropic"
	ProviderGoogle     Provider = "google"
	ProviderMistral    Provider = "mistral"
	ProviderAWS        Provider = "aws"
	ProviderAzure      Provider = "azure"
	ProviderGitHub     Provider = "github"
	ProviderTogether   Provider = "together"
	ProviderFireworks  Provider = "fireworks"
	ProviderGroq       Provider = "groq"
	ProviderPerplexity Provider = "perplexity"
	ProviderDeepSeek   Provider = "deepseek"
	ProviderOpenRouter Provider = "openrouter"
	ProviderLMStudio   Provider = "lm-studio"
	ProviderOllama     Provider = "ollama"
	ProviderKimi       Provider = "kimi"
	ProviderKimiCode   Provider = "kimi-code"
	ProviderZai        Provider = "zai"
	ProviderZaiApi     Provider = "zai-api"
	// ProviderZaiStartPlan / ProviderBigModelStartPlan are the ZCode-parity
	// Start Plan identities: free-tier GLM access proxied by the zcode-plan
	// backend, authenticated with the zcode JWT minted by the z.ai / BigModel
	// OAuth login (see internal/agentic/provider/oauth/zai.go and
	// internal/agentic/provider/startplan). Both are independent of the paid
	// Coding Plan connections: entitlement comes from billing/balance, never
	// from the paid plan's quota.
	ProviderZaiStartPlan      Provider = "zai-start-plan"
	ProviderBigModelStartPlan Provider = "bigmodel-start-plan"
	ProviderOpenCode          Provider = "opencode"
	ProviderOpenCodeGo        Provider = "opencode-go"
	ProviderOpenAICodex       Provider = "openai-codex"
	ProviderPoolside          Provider = "poolside"
	ProviderCustom            Provider = "custom"
	// ProviderVercel is the Vercel AI Gateway: an OpenAI-compatible gateway in
	// front of many vendors' models, addressed with vendor-namespaced model ids
	// (e.g. "stealth/pixel-canary").
	ProviderVercel Provider = "vercel"
)

// Transport indicates the wire protocol for API communication.
type Transport string

const (
	TransportSSE       Transport = "sse"
	TransportWebSocket Transport = "websocket"
)

// Role identifies the message sender.
type Role string

const (
	RoleSystem     Role = "system"
	RoleUser       Role = "user"
	RoleAssistant  Role = "assistant"
	RoleToolResult Role = "tool_result"
)

// StopReason describes why the LLM stopped generating content.
type StopReason string

const (
	StopReasonEndTurn         StopReason = "end_turn"
	StopReasonMaxTokens       StopReason = "max_tokens"
	StopReasonStopSequence    StopReason = "stop_sequence"
	StopReasonToolCall        StopReason = "tool_call"
	StopReasonError           StopReason = "error"
	StopReasonContentFiltered StopReason = "content_filtered"
)

// ContentBlockType discriminates the types of content blocks in messages.
type ContentBlockType string

const (
	ContentBlockText       ContentBlockType = "text"
	ContentBlockThinking   ContentBlockType = "thinking"
	ContentBlockToolCall   ContentBlockType = "tool_call"
	ContentBlockToolResult ContentBlockType = "tool_result"
	ContentBlockImage      ContentBlockType = "image"
)

// EventType discriminates the types of events in an AssistantMessageEventStream.
type EventType string

const (
	// Lifecycle events
	EventStart EventType = "start"
	EventDone  EventType = "done"
	EventError EventType = "error"

	// Text content events
	EventTextStart EventType = "text_start"
	EventTextDelta EventType = "text_delta"
	EventTextEnd   EventType = "text_end"

	// Thinking/reasoning content events
	EventThinkingStart EventType = "thinking_start"
	EventThinkingDelta EventType = "thinking_delta"
	EventThinkingEnd   EventType = "thinking_end"

	// Tool call events
	EventToolCallStart EventType = "toolcall_start"
	EventToolCallDelta EventType = "toolcall_delta"
	EventToolCallEnd   EventType = "toolcall_end"
)
