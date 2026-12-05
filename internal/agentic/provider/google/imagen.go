// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package google

import (
	"context"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ImagenProvider is the `google-imagen` codec: `models/{model}:predict`.
//
// Imagen is a different API from Gemini image generation (different body,
// different response envelope, no reference images), so it is its own codec
// rather than a branch inside §7.3.
type ImagenProvider struct{}

// API implements images.ImageProvider.
func (*ImagenProvider) API() schema.Api { return schema.ApiGoogleImagen }

// Capabilities implements images.ImageProvider. Imagen takes an aspect ratio and a
// sample count, never a pixel size or reference images; per-revision extras reach
// the wire through Native.
func (*ImagenProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      false,
		Multi:      true,
		Size:       false,
		Aspect:     true,
		Background: false,
		Formats:    []string{"png", "jpeg"},
		MaxN:       4,
	}
}

// Generate implements images.ImageProvider.
func (p *ImagenProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	body, imgErr := buildPredictBody(endpoint.Provider, req)
	if imgErr != nil {
		return nil, imgErr
	}
	raw, postErr := images.PostJSON(ctx, endpoint, modelPath(req.Model, ":predict"), body)
	if postErr != nil {
		return nil, postErr
	}
	// Unwrap explicitly: a nil *schema.ImageError in an error interface is not nil.
	resp, decodeErr := decodePredictResponse(endpoint.Provider, raw)
	if decodeErr != nil {
		return nil, decodeErr
	}
	return resp, nil
}

// predictBody is the `:predict` request shape. The two halves are separate on the
// wire for a reason: `instances` describes what to render, `parameters` how.
type predictBody struct {
	Instances  []map[string]any `json:"instances"`
	Parameters map[string]any   `json:"parameters,omitempty"`
}

// reservedPredictKeys are the parameter names the codec owns.
var reservedPredictKeys = []string{"sampleCount", "aspectRatio"}

// buildPredictBody maps an ImageRequest onto `:predict`: the prompt is the one
// instance field, the count and aspect ratio are parameters, and per-revision
// extras land in `parameters` too (never in `instances`, where no revision looks
// for an option).
func buildPredictBody(provider string, req schema.ImageRequest) (*predictBody, *schema.ImageError) {
	if imgErr := images.ValidateNative(provider, req.Native, reservedPredictKeys...); imgErr != nil {
		return nil, imgErr
	}
	parameters := make(map[string]any, len(req.Native)+2)
	for key, value := range req.Native {
		parameters[key] = value
	}
	if n := req.Count(); n > 1 {
		parameters["sampleCount"] = n
	}
	if req.Aspect != "" {
		parameters["aspectRatio"] = req.Aspect
	}
	body := &predictBody{Instances: []map[string]any{{"prompt": req.Prompt}}}
	if len(parameters) > 0 {
		body.Parameters = parameters
	}
	return body, nil
}
