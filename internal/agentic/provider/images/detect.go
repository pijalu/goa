// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ProviderSignature is what a detector is allowed to look at: the identity of a
// configured provider, never the whole config. Capability lives with the
// protocols, so this is the only provider-shaped input the image layer takes.
type ProviderSignature struct {
	// Name is the configured provider id, e.g. "openrouter", "openai-codex".
	Name string
	// API is the protocol the user pinned with `api:`, empty when unset.
	API string
	// Endpoint is the resolved base URL / endpoint, empty when unset.
	Endpoint string
}

// ModelSource discovers the image models one route's host publishes. It is an
// interface rather than a function because discovery is per-host behaviour with
// per-host caching: the tool layer holds one instance per route and refreshes it
// on a TTL (§10.2).
type ModelSource interface {
	// Models returns the discoverable image models for the route, in host
	// order. An error means discovery failed and the route's static defaults
	// stand; it never disables the route.
	Models(ctx context.Context, endpoint ImageEndpoint) ([]schema.ImageModelRef, error)
}

// ImageRoute is one way a host can serve images: the protocol that answers, the
// discovery source for its model set, and the model to use when discovery
// yields nothing (§10.3).
type ImageRoute struct {
	// API is the image wire protocol; it must have a registered codec to be
	// usable.
	API schema.Api
	// Source discovers this route's models; nil means static defaults only.
	Source ModelSource
	// DefaultModel is used when the user configured no model and discovery
	// returns nothing. Empty means "the provider's active chat model", which is
	// how the hosted Responses route works (the chat model renders the image).
	DefaultModel string
}

// Detector maps a provider signature onto the routes its host serves. Returning
// no routes means "this detector does not recognise the provider", never "the
// provider cannot serve images" — the next detector still gets a turn.
type Detector func(ProviderSignature) []ImageRoute

var (
	detectors   []Detector
	detectorsMu sync.RWMutex
)

// RegisterDetector adds a host-family detector. Registration happens from
// init(), so the union of detectors is fixed at startup and needs no locking on
// the read path beyond the copy.
func RegisterDetector(d Detector) {
	if d == nil {
		return
	}
	detectorsMu.Lock()
	defer detectorsMu.Unlock()
	detectors = append(detectors, d)
}

// ClearDetectors removes every registered detector. Tests only.
func ClearDetectors() {
	detectorsMu.Lock()
	defer detectorsMu.Unlock()
	detectors = nil
}

// DetectRoutes returns the union of every detector's routes for sig, deduplicated
// by protocol so a host matched by both its name and its endpoint does not offer
// the same route twice. Order follows registration order, which keeps the
// default model choice stable across runs.
func DetectRoutes(sig ProviderSignature) []ImageRoute {
	detectorsMu.RLock()
	registered := make([]Detector, len(detectors))
	copy(registered, detectors)
	detectorsMu.RUnlock()

	var routes []ImageRoute
	seen := make(map[schema.Api]bool, 2)
	for _, detector := range registered {
		for _, route := range detector(sig) {
			if !APISupportsImageGeneration(route.API) || seen[route.API] {
				continue
			}
			seen[route.API] = true
			routes = append(routes, route)
		}
	}
	return routes
}

// DefaultRoute returns the route whose protocol is api, if the host serves it.
func DefaultRoute(routes []ImageRoute, api schema.Api) (ImageRoute, bool) {
	for _, route := range routes {
		if route.API == api {
			return route, true
		}
	}
	return ImageRoute{}, false
}

// RouteAPIs returns the protocols of routes, in order.
func RouteAPIs(routes []ImageRoute) []schema.Api {
	apis := make([]schema.Api, 0, len(routes))
	for _, route := range routes {
		apis = append(apis, route.API)
	}
	return apis
}

// ---------------------------------------------------------------------------
// Built-in detectors
// ---------------------------------------------------------------------------

// Built-in host families. Match on the provider id first (a name is a promise),
// then on the endpoint host (the same host configured under another name still
// serves the same API surface).
const (
	hostOpenRouter   = "openrouter.ai"
	hostOpenAI       = "api.openai.com"
	hostChatGPT      = "chatgpt.com"
	hostGoogleGemini = "generativelanguage.googleapis.com"
	hostGoogleVertex = "aiplatform.googleapis.com"
)

// Default models per route, used only when the user configured none and
// discovery returned nothing (§10.3). They are the current GA image model of
// each family; every one is overridable by config.
const (
	DefaultOpenAIImagesModel          = "gpt-image-1"
	DefaultOpenRouterImagesModel      = "google/gemini-2.5-flash-image"
	DefaultOpenRouterChatImagesModel  = "google/gemini-3-pro-image"
	DefaultGoogleImagesModel          = "gemini-3-pro-image"
	DefaultGoogleImagenModel          = "imagen-4.0-generate-001"
	DefaultOpenRouterChatDisplayModel = "google/gemini-3-pro-image"
)

func init() {
	RegisterDetector(detectOpenRouter)
	RegisterDetector(detectOpenAI)
	RegisterDetector(detectGoogle)
	RegisterDetector(detectOpenAICodex)
}

// detectOpenRouter: OpenRouter serves images on two endpoints with different
// bodies, so it declares two routes (§7.9, §7.10). A model id carries a route
// tag; picking the wrong codec answers 404 or text, which is why both exist.
func detectOpenRouter(sig ProviderSignature) []ImageRoute {
	if !matchesProvider(sig, "openrouter", hostOpenRouter) {
		return nil
	}
	return []ImageRoute{
		{API: schema.ApiOpenRouterChatImages, Source: openRouterChatModels{}, DefaultModel: DefaultOpenRouterChatImagesModel},
		{API: schema.ApiOpenRouterImages, Source: openRouterImageModels{}, DefaultModel: DefaultOpenRouterImagesModel},
	}
}

// detectOpenAI: the documented images endpoints on api.openai.com.
func detectOpenAI(sig ProviderSignature) []ImageRoute {
	if !matchesProvider(sig, "openai", hostOpenAI) {
		return nil
	}
	return []ImageRoute{
		{API: schema.ApiOpenAIImages, DefaultModel: DefaultOpenAIImagesModel},
	}
}

// detectGoogle: Gemini image-out and Imagen live on the same host behind
// different endpoints and bodies, so they are two routes.
func detectGoogle(sig ProviderSignature) []ImageRoute {
	if !matchesProvider(sig, "google", hostGoogleGemini, hostGoogleVertex) {
		return nil
	}
	return []ImageRoute{
		{API: schema.ApiGoogleImages, DefaultModel: DefaultGoogleImagesModel},
		{API: schema.ApiGoogleImagen, DefaultModel: DefaultGoogleImagenModel},
	}
}

// detectOpenAICodex: a ChatGPT/Codex OAuth account serves the hosted
// `image_generation` tool, and there is no model to name — the account's chat
// model renders the image, so DefaultModel stays empty (§7.5).
func detectOpenAICodex(sig ProviderSignature) []ImageRoute {
	if !matchesProvider(sig, "openai-codex", hostChatGPT) {
		return nil
	}
	return []ImageRoute{
		{API: schema.ApiOpenAIResponsesImages},
	}
}

// matchesProvider reports whether sig names the given provider id or resolves to
// one of the given API hosts. The id is compared in full (so "openai" does not
// match "openai-codex" by prefix) and the host by suffix (so a regional Vertex
// host matches its family).
func matchesProvider(sig ProviderSignature, name string, hosts ...string) bool {
	if strings.EqualFold(strings.TrimSpace(sig.Name), name) {
		return true
	}
	host := endpointHost(sig.Endpoint)
	if host == "" {
		return false
	}
	for _, base := range hosts {
		if hostMatches(host, base) {
			return true
		}
	}
	return false
}

// endpointHost extracts the lowercased host of an endpoint URL, tolerating a
// bare host and an unparsable value (config validation reports the latter).
func endpointHost(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return ""
	}
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// hostMatches reports whether host belongs to the base domain. Three shapes
// occur in practice and all three are accepted:
//
//	api.openai.com                     == base (openai.com)
//	sub.api.openai.com                 subdomain
//	us-central1-aiplatform.googleapis.com   region prefix (Vertex)
//
// The required separator stops "evilopenai.com" from matching "openai.com".
func hostMatches(host, base string) bool {
	if host == base {
		return true
	}
	return strings.HasSuffix(host, "."+base) || strings.HasSuffix(host, "-"+base)
}

// ModelRefsFromIDs builds refs for one provider+route+descriptor set, marking
// the route default. It is the shared constructor so every codec and detector
// produces refs the same way.
func ModelRefsFromIDs(provider string, api schema.Api, ids []string, defaultModel string, params map[string]schema.ParamSpec) []schema.ImageModelRef {
	refs := make([]schema.ImageModelRef, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		refs = append(refs, schema.ImageModelRef{
			Provider: provider,
			Model:    id,
			API:      api,
			Params:   params,
			Default:  id == defaultModel,
		})
	}
	return refs
}

// SortModelRefs orders refs by model id so listings are stable across hosts that
// publish in arbitrary order.
func SortModelRefs(refs []schema.ImageModelRef) {
	sort.SliceStable(refs, func(i, j int) bool { return refs[i].Model < refs[j].Model })
}
