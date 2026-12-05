// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ChatImagesProvider is the `openrouter-chat-images` codec: the chat API with the
// `modalities` switch (§7.10). It exists separately from ImagesProvider because
// everything differs — path, knob names (`image_config`), the response envelope,
// and the fact that the model may answer with prose as well as an image.
type ChatImagesProvider struct{}

// API implements images.ImageProvider.
func (*ChatImagesProvider) API() schema.Api { return schema.ApiOpenRouterChatImages }

// Capabilities implements images.ImageProvider.
//
// The parameter domain is unknown here on purpose: `/models` publishes only
// sampling parameter names, and the image knobs travel inside `image_config`,
// which it never describes. Refs discovered from that catalog therefore carry nil
// Params, and options pass through to the host, whose own 400 becomes
// `invalid_request` naming the field (§7.8).
func (*ChatImagesProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      true, // input images go in the message content
		Multi:      false,
		Size:       false,
		Aspect:     true,
		Resolution: true, // image_config.image_size
		Background: false,
		Formats:    []string{"png", "jpeg", "webp"},
	}
}

// Generate implements images.ImageProvider.
func (p *ChatImagesProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	body, err := buildChatBody(endpoint, req)
	if err != nil {
		return nil, err
	}
	raw, err := images.PostJSON(ctx, endpoint, "/chat/completions", body)
	if err != nil {
		return nil, refineQuota(err)
	}
	// Unwrap explicitly: a nil *schema.ImageError stored in an error interface is
	// not nil, and returning it would report a failure for a good response.
	resp, imgErr := decodeChatResponse(ctx, endpoint, raw)
	if imgErr != nil {
		return nil, imgErr
	}
	return resp, nil
}

// reservedChatKeys are the body fields the codec owns.
var reservedChatKeys = []string{"model", "messages", "stream", "modalities", "image_config"}

// buildChatBody maps an ImageRequest onto a chat completion that asks for an
// image. Three details are load-bearing:
//
//   - `modalities: ["image","text"]` is the switch. Without it the same model
//     answers text only, which is why this route cannot reuse the chat codec.
//   - The knobs are named `image_config.aspect_ratio` / `image_config.image_size`,
//     not the top-level `aspect_ratio` / `resolution` of `POST /images`.
//   - `stream: false` is always sent: a streamed partial image is not a
//     deliverable (§20).
func buildChatBody(endpoint images.ImageEndpoint, req schema.ImageRequest) (map[string]any, *schema.ImageError) {
	provider := endpoint.Provider
	content, err := chatContent(endpoint, req)
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"model":      req.Model,
		"messages":   []any{map[string]any{"role": "user", "content": content}},
		"stream":     false,
		"modalities": []string{"image", "text"},
	}
	if config := imageConfig(provider, req); len(config) > 0 {
		body["image_config"] = config
	}
	if err := images.MergeNative(provider, body, req.Native, reservedChatKeys...); err != nil {
		return nil, err
	}
	return body, nil
}

// chatContent builds the user message: text first, then one image_url part per
// input image as a data URL, which every multimodal chat host accepts.
func chatContent(endpoint images.ImageEndpoint, req schema.ImageRequest) ([]any, *schema.ImageError) {
	content := []any{map[string]any{"type": "text", "text": req.Prompt}}
	refs, err := images.ResolveReferences(endpoint, req.Images)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		content = append(content, map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": ref},
		})
	}
	return content, nil
}

// imageConfig maps the request's geometry onto `image_config`. An unsupported knob
// is dropped rather than sent empty: a host that receives `image_size: ""` may
// reject the whole call.
func imageConfig(provider string, req schema.ImageRequest) map[string]any {
	config := make(map[string]any, 3)
	addIfSet(config, "aspect_ratio", req.Aspect)
	addIfSet(config, "image_size", req.Resolution)
	addIfSet(config, "background", req.Background)
	return config
}
