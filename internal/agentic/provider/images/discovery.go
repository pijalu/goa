// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// Discovery is how a route learns its model set (§10.2). Every source is a small
// type with one HTTP GET and one filter, so a new host adds a value, not a
// branch. Callers cache the result (§10.2 TTL); these types hold no state.

// maxDiscoveryBytes bounds a model-catalog response. Catalogs are large but
// bounded (OpenRouter's is ~2 MB); a bigger body is a host fault.
const maxDiscoveryBytes = 8 << 20

// getJSON performs one authenticated GET and decodes the body into out.
func getJSON(ctx context.Context, endpoint ImageEndpoint, path string, out any) error {
	requestURL := strings.TrimRight(endpoint.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return schema.NewImageError(schema.ImageErrorInvalidRequest, endpoint.Provider, err)
	}
	req.Header.Set("Accept", "application/json")
	if endpoint.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+endpoint.APIKey)
	}
	for key, value := range endpoint.Headers {
		req.Header.Set(key, value)
	}

	resp, err := endpoint.HTTPClient().Do(req)
	if err != nil {
		return schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDiscoveryBytes))
	if err != nil {
		return schema.NewImageError(schema.ImageErrorNetwork, endpoint.Provider, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError(endpoint.Provider, resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		return schema.NewImageError(schema.ImageErrorServer, endpoint.Provider,
			fmt.Errorf("decoding %s: %w", path, err))
	}
	return nil
}

// httpError classifies a non-2xx discovery response. Discovery failures never
// disable a route, so the point of the taxonomy here is a readable message — and
// the host's own words, extracted from its envelope, are the readable part.
func httpError(provider string, status int, body []byte) *schema.ImageError {
	code := ErrorCode(body)
	imgErr := schema.NewImageError(schema.KindForCode(status, code), provider, nil)
	imgErr.Status = status
	imgErr.Code = code
	imgErr.Detail = truncateDetail(ErrorMessage(body))
	return imgErr
}

// truncateDetail keeps a host message readable in one log line without
// discarding the beginning, which is where the host states the reason.
func truncateDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	const limit = 512
	if len(detail) <= limit {
		return detail
	}
	return detail[:limit] + "…"
}

// ---------------------------------------------------------------------------
// OpenRouter: dedicated image API (`POST /images`)
// ---------------------------------------------------------------------------

// openRouterImageModels discovers the models OpenRouter's dedicated image API
// serves: `GET /images/models` returns 67 models on this machine, each with a
// `supported_parameters` descriptor map that is the model's real domain
// (measured: enum/range/boolean only, §7.9).
type openRouterImageModels struct{}

// orImageCatalog is the `/images/models` envelope. Only the fields that carry
// meaning for us are decoded.
type orImageCatalog struct {
	Data []struct {
		ID                  string                     `json:"id"`
		Architecture        orArchitecture             `json:"architecture"`
		SupportedParameters map[string]json.RawMessage `json:"supported_parameters"`
	} `json:"data"`
}

type orArchitecture struct {
	InputModalities  []string `json:"input_modalities"`
	OutputModalities []string `json:"output_modalities"`
}

// Models implements ModelSource.
func (openRouterImageModels) Models(ctx context.Context, endpoint ImageEndpoint) ([]schema.ImageModelRef, error) {
	var catalog orImageCatalog
	if err := getJSON(ctx, endpoint, "/images/models", &catalog); err != nil {
		return nil, err
	}
	var refs []schema.ImageModelRef
	for _, entry := range catalog.Data {
		if entry.ID == "" || !outputsImage(entry.Architecture.OutputModalities) {
			continue
		}
		refs = append(refs, schema.ImageModelRef{
			Provider: endpoint.Provider,
			Model:    entry.ID,
			API:      schema.ApiOpenRouterImages,
			Params:   ParseParamDescriptors(entry.SupportedParameters),
			Default:  entry.ID == DefaultOpenRouterImagesModel,
		})
	}
	if len(refs) == 0 {
		return nil, nil
	}
	SortModelRefs(refs)
	return refs, nil
}

// ---------------------------------------------------------------------------
// OpenRouter: chat completions with image output (`modalities`)
// ---------------------------------------------------------------------------

// openRouterChatModels discovers the image-output models on OpenRouter's chat
// API: `GET /models` filtered on `architecture.output_modalities ∋ image`
// (measured: 12 of 428, of which 9 also appear on /images/models and 3 are the
// `openrouter/auto*` routers that only the chat route can serve, §7.10).
//
// The chat catalog publishes `supported_parameters` as a flat list of sampling
// parameter names — no image-option domain, because `aspect_ratio`/`image_size`
// travel inside `image_config`, which that list does not describe. The refs
// therefore carry a nil domain ("unknown"), so route-declared options are passed
// through and a host rejection surfaces as `invalid_request` naming the field
// rather than as a guess here.
type openRouterChatModels struct{}

// orChatCatalog is the `/models` envelope, trimmed to the fields we use.
type orChatCatalog struct {
	Data []struct {
		ID           string         `json:"id"`
		Architecture orArchitecture `json:"architecture"`
	} `json:"data"`
}

// Models implements ModelSource.
func (openRouterChatModels) Models(ctx context.Context, endpoint ImageEndpoint) ([]schema.ImageModelRef, error) {
	var catalog orChatCatalog
	if err := getJSON(ctx, endpoint, "/models", &catalog); err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range catalog.Data {
		if entry.ID == "" || !outputsImage(entry.Architecture.OutputModalities) {
			continue
		}
		ids = append(ids, entry.ID)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	refs := ModelRefsFromIDs(endpoint.Provider, schema.ApiOpenRouterChatImages, ids, DefaultOpenRouterChatImagesModel, nil)
	SortModelRefs(refs)
	return refs, nil
}

// outputsImage reports whether a modality list contains image output.
func outputsImage(modalities []string) bool {
	for _, modality := range modalities {
		if strings.EqualFold(modality, "image") {
			return true
		}
	}
	return false
}
