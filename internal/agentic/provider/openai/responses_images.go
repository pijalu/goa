// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"context"
	"encoding/base64"
	"fmt"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func init() {
	images.RegisterImageProvider(&ResponsesImagesProvider{})
}

// responsesPath is the Responses endpoint, relative to the provider base URL.
// A Codex account points its base URL at `…/backend-api/codex`, so the same path
// serves both transports (§7.5).
const responsesPath = "/responses"

// ResponsesImagesProvider is the `openai-responses-images` codec: a Responses call
// carrying the hosted `image_generation` tool.
//
// It is a codec of its own rather than a branch in the chat transport: an
// ImageRequest goes in, an ImageResponse comes out, and no conversation message is
// created (a hosted image render is not part of the append-only history, §2). The
// transport is reused only for what it already knows — base URL and headers.
type ResponsesImagesProvider struct{}

// API implements images.ImageProvider.
func (*ResponsesImagesProvider) API() schema.Api { return schema.ApiOpenAIResponsesImages }

// Capabilities implements images.ImageProvider. The hosted tool takes a pixel
// size, a format, a background and an edit action, and always returns one image;
// it has no aspect-ratio or tier vocabulary, so those are rejected up front.
func (*ResponsesImagesProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      true,
		Multi:      false,
		Size:       true,
		Aspect:     false,
		Background: true,
		Formats:    []string{"png", "jpeg", "webp"},
		MaxN:       1,
	}
}

// Generate implements images.ImageProvider.
func (p *ResponsesImagesProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	body, imgErr := buildResponsesImageBody(ctx, endpoint, req)
	if imgErr != nil {
		return nil, imgErr
	}
	raw, postErr := images.PostJSON(ctx, endpoint, responsesPath, body)
	if postErr != nil {
		return nil, refineResponsesError(postErr)
	}
	// Unwrap explicitly: a nil *schema.ImageError in an error interface is not nil.
	resp, decodeErr := decodeResponsesImage(endpoint.Provider, raw)
	if decodeErr != nil {
		return nil, decodeErr
	}
	return resp, nil
}

// hostedTool is the built-in tool name the Responses API serves.
const hostedTool = "image_generation"

// buildResponsesImageBody encodes one render as a single-turn Responses request
// carrying the hosted tool. The tool item holds every render option: the API reads
// `size`, `quality`, `output_format`, `background` and `action` there, not at the
// top level.
func buildResponsesImageBody(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (map[string]any, *schema.ImageError) {
	provider := endpoint.Provider
	parts := []map[string]any{{"type": "input_text", "text": req.Prompt}}
	inputs, imgErr := images.ResolveInputs(ctx, endpoint, req.Images)
	if imgErr != nil {
		return nil, imgErr
	}
	for _, input := range inputs {
		parts = append(parts, map[string]any{
			"type":      "input_image",
			"image_url": dataURL(input),
		})
	}
	tool, imgErr := hostedToolItem(provider, req, len(inputs) > 0)
	if imgErr != nil {
		return nil, imgErr
	}
	return map[string]any{
		"model":  req.Model,
		"stream": true,
		"store":  false,
		"input":  []map[string]any{{"role": "user", "content": parts}},
		"tools":  []map[string]any{tool},
	}, nil
}

// dataURL renders one input image as the data URL `input_image` requires.
func dataURL(input images.InputImage) string {
	mime := input.MimeType
	if mime == "" {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(input.Data)
}

// reservedToolKeys are the hosted-tool fields the codec owns. They are listed so a
// pass-through option cannot silently replace the prompt's geometry.
var reservedToolKeys = []string{"type", "action"}

// hostedToolItem builds the `tools[]` entry: the action implied by the inputs, the
// options the caller set, then the pass-through options (quality, moderation,
// input_fidelity, output_compression, …).
func hostedToolItem(provider string, req schema.ImageRequest, edits bool) (map[string]any, *schema.ImageError) {
	if imgErr := images.ValidateNative(provider, req.Native, reservedToolKeys...); imgErr != nil {
		return nil, imgErr
	}
	tool := map[string]any{"type": hostedTool, "action": "generate"}
	if edits {
		tool["action"] = "edit"
	}
	if req.Size != "" {
		tool["size"] = req.Size
	}
	if req.OutputFormat != "" {
		tool["output_format"] = req.OutputFormat
	}
	if req.Background != "" {
		tool["background"] = req.Background
	}
	for key, value := range req.Native {
		tool[key] = value
	}
	return tool, nil
}

// refineResponsesError reclassifies the one failure this transport makes
// ambiguous: a 4xx on a hosted-tool call usually means the *account* is not
// entitled, which is a different fix from a malformed request, so the advice must
// say so (§7.5).
func refineResponsesError(err *schema.ImageError) *schema.ImageError {
	if err.Status < 400 || err.Status >= 500 || err.Kind != schema.ImageErrorInvalidRequest {
		return err
	}
	refined := *err
	refined.Kind = schema.ImageErrorUnsupportedOption
	refined.Option = hostedTool
	refined.Accepted = "a plan entitled to the hosted image_generation tool"
	refined.Detail = fmt.Sprintf("the account may not be entitled to the hosted %s tool: %s", hostedTool, err.Diagnostic())
	return &refined
}
