// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package google implements Google's two image wire protocols.
//
// They are separate protocols because they are separate APIs, not two spellings
// of one (specs/image-generation-plan.md §7.3, §7.4):
//
//   - `gemini-*-image` models answer `models/{model}:generateContent` with the
//     image inline in a candidate's parts;
//   - Imagen models answer `models/{model}:predict` with base64 predictions.
//
// Both register themselves, so the tool layer never switches on host names.
package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func init() {
	images.RegisterImageProvider(&ImagesProvider{})
	images.RegisterImageProvider(&ImagenProvider{})
}

// ImagesProvider is the `google-images` codec: `models/{model}:generateContent`.
type ImagesProvider struct{}

// API implements images.ImageProvider.
func (*ImagesProvider) API() schema.Api { return schema.ApiGoogleImages }

// Capabilities implements images.ImageProvider. Gemini image models take an aspect
// ratio and a resolution tier, never a pixel size, and one image per call (Google
// rejects `candidateCount > 1` for image output, so the codec rejects `n > 1`
// before spending).
func (*ImagesProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      true,
		Multi:      false,
		Size:       false,
		Aspect:     true,
		Resolution: true,
		Background: false,
		Formats:    []string{"png", "jpeg", "webp"},
		MaxN:       1,
	}
}

// Generate implements images.ImageProvider.
func (p *ImagesProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	body, imgErr := buildGenerateBody(ctx, endpoint, req)
	if imgErr != nil {
		return nil, imgErr
	}
	raw, postErr := images.PostJSON(ctx, endpoint, modelPath(req.Model, ":generateContent"), body)
	if postErr != nil {
		return nil, postErr
	}
	// Unwrap explicitly: a nil *schema.ImageError in an error interface is not nil.
	resp, decodeErr := decodeGenerateResponse(endpoint.Provider, raw)
	if decodeErr != nil {
		return nil, decodeErr
	}
	return resp, nil
}

// modelPath renders `models/{model}:{verb}`, keeping a fully qualified Vertex id
// (`endpoints/123`) verbatim — that form is a path, not a name, and escaping it
// would point at nothing (§7.4).
func modelPath(model, verb string) string {
	if strings.HasPrefix(model, "models/") || strings.HasPrefix(model, "endpoints/") {
		return model + verb
	}
	return "models/" + model + verb
}

// generateBody is the `:generateContent` request shape.
type generateBody struct {
	Contents         []content        `json:"contents"`
	GenerationConfig generationConfig `json:"generationConfig"`
}

type content struct {
	Role  string `json:"role"`
	Parts []part `json:"parts"`
}

type part struct {
	// Text is the prompt (or, on the way back, the model's commentary).
	Text string `json:"text,omitempty"`
	// InlineData carries one input image.
	InlineData *inlineData `json:"inlineData,omitempty"`
}

type inlineData struct {
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"`
}

type generationConfig struct {
	// ResponseModalities pins the answer to an image: without it Gemini answers
	// with prose only.
	ResponseModalities []string     `json:"responseModalities,omitempty"`
	ImageConfig        *imageConfig `json:"imageConfig,omitempty"`
}

type imageConfig struct {
	AspectRatio string `json:"aspectRatio,omitempty"`
	ImageSize   string `json:"imageSize,omitempty"`
}

// buildGenerateBody maps an ImageRequest onto `:generateContent`'s vocabulary:
// prompt and inputs become `contents[].parts` in caller order (prompt first, the
// way the model reads it), and the tiers become `imageConfig`.
func buildGenerateBody(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (map[string]any, *schema.ImageError) {
	provider := endpoint.Provider
	parts := []part{{Text: req.Prompt}}
	inputs, imgErr := images.ResolveInputs(ctx, endpoint, req.Images)
	if imgErr != nil {
		return nil, imgErr
	}
	for _, input := range inputs {
		parts = append(parts, part{InlineData: &inlineData{MimeType: input.MimeType, Data: base64.StdEncoding.EncodeToString(input.Data)}})
	}
	body := generateBody{
		Contents:         []content{{Role: "user", Parts: parts}},
		GenerationConfig: generationConfig{ResponseModalities: []string{"IMAGE"}},
	}
	if config := imageOptions(req); config != nil {
		body.GenerationConfig.ImageConfig = config
	}
	envelope, imgErr := toMap(provider, body)
	if imgErr != nil {
		return nil, imgErr
	}
	if imgErr := images.MergeNative(provider, envelope, req.Native, reservedKeys...); imgErr != nil {
		return nil, imgErr
	}
	return envelope, nil
}

// reservedKeys are the body fields the codec owns.
var reservedKeys = []string{"contents", "generationConfig"}

// imageOptions lowers aspect/resolution onto imageConfig. `0.5K` is sent as `512`:
// Google rejects the tier token it accepts nowhere else (§7.3).
func imageOptions(req schema.ImageRequest) *imageConfig {
	if req.Aspect == "" && req.Resolution == "" {
		return nil
	}
	config := &imageConfig{AspectRatio: req.Aspect}
	if req.Resolution != "" {
		config.ImageSize = googleResolution(req.Resolution)
	}
	return config
}

// googleResolution maps a tier token onto Google's vocabulary.
func googleResolution(resolution string) string {
	upper := strings.ToUpper(strings.TrimSpace(resolution))
	if upper == "0.5K" {
		return "512"
	}
	return upper
}

// toMap re-encodes a typed body into a map so pass-through options can be merged
// without a second, hand-written mapper that would drift from the struct tags.
func toMap(provider string, body any) (map[string]any, *schema.ImageError) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorInvalidRequest, provider, err)
	}
	return out, nil
}
