// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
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

// chatFailure classifies an error object from either error channel. There is no
// HTTP status to lean on here — the failure arrived inside a 200 — so the kind is
// `server`: the host reported an error where it should have reported an image, and
// nothing in the body distinguishes a policy refusal from a backend fault more
// reliably than the `finish_reason` path above already does.
func chatFailure(provider string, failure *chatErrorObject) *schema.ImageError {
	detail := failure.Message
	if detail == "" {
		detail = failure.Type
	}
	return &schema.ImageError{Kind: schema.ImageErrorServer, Provider: provider, Detail: detail}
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
