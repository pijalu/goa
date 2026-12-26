// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// chatResponse is the `POST /chat/completions` envelope for an image request.
// Only the image-bearing and error-bearing fields are decoded; everything else is
// irrelevant to a one-shot render.
type chatResponse struct {
	ID      string           `json:"id"`
	Choices []chatChoice     `json:"choices"`
	Usage   map[string]any   `json:"usage"`
	Error   *chatErrorObject `json:"error"`
}

type chatChoice struct {
	FinishReason       string           `json:"finish_reason"`
	NativeFinishReason string           `json:"native_finish_reason"`
	Message            chatMessage      `json:"message"`
	Error              *chatErrorObject `json:"error"`
}

type chatMessage struct {
	Content string `json:"content"`
	// Images appears in two shapes in the wild: `{"type":"image_url",
	// "image_url":{"url":"data:…"}}` and the same with a bare string url. The
	// element is kept raw so both decode without a second pass.
	Images []json.RawMessage `json:"images"`
	// Refusal is the moderation channel some hosts use instead of an error.
	Refusal string `json:"refusal"`
}

type chatErrorObject struct {
	Message string `json:"message"`
	Code    any    `json:"code"`
	Type    string `json:"type"`
}

// decodeChatResponse turns the chat envelope into an ImageResponse.
//
// Selection is by field, never by scanning for base64: the same body can carry
// reasoning/refusal text that looks like anything, and a scanner is how the wrong
// blob gets saved (§7.5 lesson, applied to this route).
func decodeChatResponse(ctx context.Context, endpoint images.ImageEndpoint, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	var envelope chatResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorServer, endpoint.Provider,
			fmt.Errorf("decoding /chat/completions response: %w", err))
	}
	// The choice-level error channel is checked first: a host that fails one
	// candidate still returns 200 with the top-level error field absent.
	if len(envelope.Choices) > 0 && envelope.Choices[0].Error != nil {
		return nil, chatFailure(endpoint.Provider, envelope.Choices[0].Error)
	}
	if envelope.Error != nil {
		return nil, chatFailure(endpoint.Provider, envelope.Error)
	}
	if len(envelope.Choices) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   "the host returned no choices",
		}
	}

	choice := envelope.Choices[0]
	if reason := badFinishReason(choice); reason != "" {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   fmt.Sprintf("finish_reason: %s%s", reason, refusalSuffix(choice.Message.Refusal)),
		}
	}

	assets, err := collectChatImages(ctx, endpoint, choice)
	if err != nil {
		return nil, err
	}
	if len(assets) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   "the choice completed without an image",
		}
	}

	// Prose is surfaced, not discarded: every chat-served Gemini image model
	// writes a sentence before the image, and dropping it truncates the model's
	// own explanation (§7.10).
	return &schema.ImageResponse{
		Images: assets,
		Text:   strings.TrimSpace(choice.Message.Content),
		Usage:  envelope.Usage,
	}, nil
}

// badFinishReason returns the reason when it is not a successful stop, or "" when
// the choice completed normally. `stop` and `end` are the only accepted values
// (pi enforces the same pair).
func badFinishReason(choice chatChoice) string {
	reason := strings.ToLower(strings.TrimSpace(choice.FinishReason))
	if reason == "stop" || reason == "end" || reason == "" {
		return ""
	}
	if native := strings.TrimSpace(choice.NativeFinishReason); native != "" {
		return fmt.Sprintf("%s (%s)", choice.FinishReason, native)
	}
	return choice.FinishReason
}

// refusalSuffix appends the host's refusal text when it supplied one.
func refusalSuffix(refusal string) string {
	if strings.TrimSpace(refusal) == "" {
		return ""
	}
	return ": " + refusal
}

// chatFailure classifies an error object from either error channel. The failure
// arrived inside an HTTP 200, so its own `code`/`type` and key-limit message are
// the only evidence of a spent key, a policy refusal or a backend fault. An error
// with no usable code defaults to `server` (never `network`: the host answered).
func chatFailure(provider string, failure *chatErrorObject) *schema.ImageError {
	detail := failure.Message
	if detail == "" {
		detail = failure.Type
	}
	kind, status, code := classifyChatError(failure, detail)
	return refineQuota(&schema.ImageError{
		Kind:     kind,
		Provider: provider,
		Status:   status,
		Code:     code,
		Detail:   detail,
	})
}

// classifyChatError derives the kind, HTTP status hint and code string from an
// in-band error object, falling back to `type` when `code` is absent or generic.
func classifyChatError(failure *chatErrorObject, detail string) (schema.ImageErrorKind, int, string) {
	code := chatErrorCodeString(failure.Code)
	status := statusFromChatCode(code)
	kind := chatKindForCode(status, code, detail)
	if isGenericChatKind(kind) {
		if typeKind := chatTypeCodeKind(strings.TrimSpace(failure.Type)); typeKind != "" {
			kind = typeKind
		}
	}
	return kind, status, code
}

// chatErrorCodeString renders an error `code` of any JSON shape as a trimmed string.
func chatErrorCodeString(c any) string {
	switch v := c.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case float64:
		if v == float64(int64(v)) {
			return strconv.FormatInt(int64(v), 10)
		}
		return fmt.Sprint(v)
	case json.Number:
		return v.String()
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// statusFromChatCode returns the HTTP status restated in a numeric `code`, or 0.
func statusFromChatCode(codeStr string) int {
	n, err := strconv.Atoi(strings.TrimSpace(codeStr))
	if err != nil || n < 100 || n > 599 {
		return 0
	}
	return n
}

func chatKindForCode(status int, code, detail string) schema.ImageErrorKind {
	kind := schema.KindForCode(status, code)
	if status == 0 && kind == schema.ImageErrorNetwork {
		kind = schema.ImageErrorServer
	}
	return chatQuotaMessageKind(kind, detail)
}

func chatQuotaMessageKind(kind schema.ImageErrorKind, detail string) schema.ImageErrorKind {
	if kind != schema.ImageErrorServer {
		return kind
	}
	lowered := strings.ToLower(detail)
	if strings.Contains(lowered, "key limit exceeded") || strings.Contains(lowered, "insufficient_quota") {
		return schema.ImageErrorInsufficientQuota
	}
	return kind
}

// isGenericChatKind reports kinds a decisive `type` quota/policy code may refine.
func isGenericChatKind(kind schema.ImageErrorKind) bool {
	switch kind {
	case schema.ImageErrorServer, schema.ImageErrorInvalidRequest, schema.ImageErrorAuth, schema.ImageErrorRateLimit:
		return true
	default:
		return false
	}
}

// chatTypeCodeKind reads `type` only when it names a quota or moderation code.
func chatTypeCodeKind(typ string) schema.ImageErrorKind {
	if typ == "" {
		return ""
	}
	kind := schema.KindForCode(statusFromChatCode(typ), typ)
	if kind == schema.ImageErrorInsufficientQuota || kind == schema.ImageErrorContentPolicy {
		return kind
	}
	return ""
}

// chatImageURL extracts the URL from one element of `message.images`, accepting
// both the documented object shape and a bare string.
func chatImageURL(raw json.RawMessage) string {
	var shaped struct {
		Type     string `json:"type"`
		ImageURL any    `json:"image_url"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(raw, &shaped); err != nil {
		return ""
	}
	switch value := shaped.ImageURL.(type) {
	case string:
		return value
	case map[string]any:
		if url, ok := value["url"].(string); ok {
			return url
		}
	}
	return shaped.URL
}

// collectChatImages resolves every image in the choice into assets.
func collectChatImages(ctx context.Context, endpoint images.ImageEndpoint, choice chatChoice) ([]schema.ImageAsset, *schema.ImageError) {
	var assets []schema.ImageAsset
	for i, raw := range choice.Message.Images {
		url := chatImageURL(raw)
		if url == "" {
			return nil, &schema.ImageError{
				Kind:     schema.ImageErrorServer,
				Provider: endpoint.Provider,
				Detail:   fmt.Sprintf("message.images[%d] carries no url", i),
			}
		}
		asset, imgErr := chatImageAsset(ctx, endpoint, url)
		if imgErr != nil {
			return nil, imgErr
		}
		assets = append(assets, asset)
	}
	return assets, nil
}

// chatImageAsset resolves one chat image: a data URL is decoded in place, an
// http(s) URL is fetched.
func chatImageAsset(ctx context.Context, endpoint images.ImageEndpoint, url string) (schema.ImageAsset, *schema.ImageError) {
	if asset, ok, err := images.DecodeDataURL(endpoint.Provider, url); ok {
		return asset, err
	}
	if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
		return images.FetchImageURL(ctx, endpoint, url)
	}
	return schema.ImageAsset{}, &schema.ImageError{
		Kind:     schema.ImageErrorServer,
		Provider: endpoint.Provider,
		Detail:   "the host returned an image reference that is neither a data URL nor http(s)",
	}
}
