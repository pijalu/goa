// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package openrouter implements OpenRouter's image wire protocols.
//
// OpenRouter serves images two ways, with different paths, bodies and response
// envelopes (specs/image-generation-plan.md §7.9, §7.10):
//
//   - `POST /images` — a dedicated image API with per-model parameter
//     descriptors.
//   - `POST /chat/completions` with `modalities: ["image", …]` — the chat API,
//     where the strongest image models live and where `openrouter/auto*` is
//     reachable at all.
//
// A model id therefore carries a route tag; the wrong codec answers 404 or text.
// Both codecs register themselves, so the tool layer never switches on host
// names.
package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func init() {
	images.RegisterImageProvider(&ImagesProvider{})
	images.RegisterImageProvider(&ChatImagesProvider{})
}

// ImagesProvider is the `openrouter-images` codec: `POST /images`.
type ImagesProvider struct{}

// API implements images.ImageProvider.
func (*ImagesProvider) API() schema.Api { return schema.ApiOpenRouterImages }

// Capabilities implements images.ImageProvider. Every option the protocol can
// express is declared here; which model accepts what is the model's own
// descriptor (§7.9), enforced by images.ValidateOptions before a byte goes out.
func (*ImagesProvider) Capabilities() schema.ImageCapabilities {
	return schema.ImageCapabilities{
		Edits:      true,
		Multi:      true,
		Size:       true,
		Aspect:     true,
		Resolution: true,
		Background: true,
		Formats:    []string{"png", "jpeg", "webp"},
		// MaxReferences stays 0: the descriptor's `input_references` range is the
		// authority (0–14 or 0–16 depending on the model), and a protocol-level
		// cap would wrongly override it.
	}
}

// Generate implements images.ImageProvider.
func (p *ImagesProvider) Generate(ctx context.Context, endpoint images.ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error) {
	if err := images.ValidateRequest(endpoint.Provider, req, p.Capabilities()); err != nil {
		return nil, err
	}
	body, err := buildImagesBody(endpoint, req)
	if err != nil {
		return nil, err
	}
	raw, err := images.PostJSON(ctx, endpoint, "/images", body)
	if err != nil {
		return nil, refineQuota(err)
	}
	// Unwrap explicitly: a nil *schema.ImageError stored in an error interface is
	// not nil, and returning it would report a failure for a good response.
	resp, imgErr := decodeImagesResponse(ctx, endpoint, raw)
	if imgErr != nil {
		return nil, imgErr
	}
	return resp, nil
}

// quotaMarkers are the phrases OpenRouter uses when the key authenticates but its
// spend cap or balance blocks the call. Measured live: HTTP 403 with
// `Key limit exceeded (total limit) … $0.00 of $0.00 used; does not reset.`
//
// The refinement lives in this host's codec, not in shared code: another host may
// say "limit" for a genuine entitlement problem, and guessing that centrally is
// how a wrong class reaches the user.
var quotaMarkers = []string{
	"key limit exceeded",
	"insufficient",
	"quota",
	"credit",
	"spend limit",
	"budget",
}

// refineQuota reclassifies a 403 whose body blames the key's limit: the credential
// is valid, so telling the user to fix the API key would be wrong, and the call is
// never retryable.
func refineQuota(imgErr *schema.ImageError) *schema.ImageError {
	if imgErr == nil || imgErr.Kind != schema.ImageErrorAuth || imgErr.Status != http.StatusForbidden {
		return imgErr
	}
	lowered := strings.ToLower(imgErr.Detail)
	for _, marker := range quotaMarkers {
		if strings.Contains(lowered, marker) {
			imgErr.Kind = schema.ImageErrorInsufficientQuota
			return imgErr
		}
	}
	return imgErr
}

// reservedImagesKeys are the body fields the codec owns; Native may not override
// them.
var reservedImagesKeys = []string{
	"model", "prompt", "n", "aspect_ratio", "resolution", "size",
	"response_format", "input_references",
}

// buildImagesBody maps an ImageRequest onto `POST /images`' vocabulary. The
// mapping lives here, the vocabulary in ImageRequest (§7.1): `aspect_ratio` ←
// Aspect, `resolution` ← Resolution tier (no `0.5K` remap — that is
// google-images), `input_references` ← resolved inputs.
func buildImagesBody(endpoint images.ImageEndpoint, req schema.ImageRequest) (map[string]any, *schema.ImageError) {
	provider := endpoint.Provider
	body := map[string]any{
		"model":  req.Model,
		"prompt": req.Prompt,
		// b64_json keeps one round trip and avoids the 24 h expiry of signed
		// URLs; an explicit format is only added when the caller asked.
		"response_format": "b64_json",
	}
	if n := req.Count(); n > 1 {
		body["n"] = n
	}
	addIfSet(body, "aspect_ratio", req.Aspect)
	addIfSet(body, "resolution", req.Resolution)
	addIfSet(body, "size", req.Size)
	addIfSet(body, "output_format", req.OutputFormat)
	addIfSet(body, "background", req.Background)

	refs, err := images.ResolveReferences(endpoint, req.Images)
	if err != nil {
		return nil, err
	}
	if len(refs) > 0 {
		body["input_references"] = refs
	}
	if err := images.MergeNative(provider, body, req.Native, reservedImagesKeys...); err != nil {
		return nil, err
	}
	return body, nil
}

// addIfSet sets a body field only when the caller asked for it, so a host default
// is never overwritten by an empty string.
func addIfSet(body map[string]any, key, value string) {
	if value != "" {
		body[key] = value
	}
}

// imagesResponse is the `POST /images` envelope. `media_type` is authoritative
// when present; the bytes are sniffed anyway, and a contradiction is a host fault
// (§7.9).
type imagesResponse struct {
	Created int64 `json:"created"`
	Data    []struct {
		B64JSON   string `json:"b64_json"`
		URL       string `json:"url"`
		MediaType string `json:"media_type"`
		ExpiresAt int64  `json:"expires_at"`
	} `json:"data"`
	Usage map[string]any `json:"usage"`
}

// decodeImagesResponse turns the envelope into an ImageResponse, fetching url
// payloads when the host did not inline bytes.
func decodeImagesResponse(ctx context.Context, endpoint images.ImageEndpoint, raw []byte) (*schema.ImageResponse, *schema.ImageError) {
	var envelope imagesResponse
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, schema.NewImageError(schema.ImageErrorServer, endpoint.Provider,
			fmt.Errorf("decoding /images response: %w", err))
	}
	response := &schema.ImageResponse{Usage: envelope.Usage}
	for _, item := range envelope.Data {
		asset, err := responseAsset(ctx, endpoint, item.B64JSON, item.URL, item.MediaType)
		if err != nil {
			return nil, err
		}
		response.Images = append(response.Images, asset)
	}
	if len(response.Images) == 0 {
		return nil, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   "the host returned an empty data array",
		}
	}
	return response, nil
}

// responseAsset resolves one `data[]` entry: inline bytes win, a url is fetched,
// and anything else means the host produced no image.
func responseAsset(ctx context.Context, endpoint images.ImageEndpoint, b64, rawURL, mediaType string) (schema.ImageAsset, *schema.ImageError) {
	switch {
	case b64 != "":
		asset, err := images.DecodeBase64Image(endpoint.Provider, b64, mediaType)
		if err != nil {
			return schema.ImageAsset{}, err
		}
		if mediaType != "" && !images.SameImageFormat(mediaType, asset.MimeType) {
			return schema.ImageAsset{}, &schema.ImageError{
				Kind:     schema.ImageErrorServer,
				Provider: endpoint.Provider,
				Detail:   fmt.Sprintf("the host declared %s but sent %s bytes", mediaType, asset.MimeType),
			}
		}
		return asset, nil
	case rawURL != "":
		return images.FetchImageURL(ctx, endpoint, rawURL)
	default:
		return schema.ImageAsset{}, &schema.ImageError{
			Kind:     schema.ImageErrorNoImage,
			Provider: endpoint.Provider,
			Detail:   "a data entry carried neither b64_json nor url",
		}
	}
}
