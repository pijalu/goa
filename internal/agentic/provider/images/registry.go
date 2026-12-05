// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

// Package images is the config-free provider layer for image generation.
//
// It holds one small registered primitive per concern — an ImageProvider per
// wire protocol, a Detector per host family, a ModelSource per discovery shape —
// so adding a host or a protocol is one registration and no change to the tool
// layer (specs/image-generation-plan.md §4, §6.2, §7). Nothing here reads
// config, knows a tool name, or formats user-facing advice: it converts an
// ImageRequest into bytes on the wire and the host's answer into an
// ImageResponse.
package images

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// AuthScheme is how a host expects the credential to arrive. It is data, not
// protocol logic: the tool layer picks it from the resolved image api
// (AuthSchemeFor) when it builds the endpoint, so a codec never has to know how it
// is authenticated.
type AuthScheme string

const (
	// AuthBearer sends `Authorization: Bearer <key>`. The zero value, so an
	// endpoint that says nothing still authenticates.
	AuthBearer AuthScheme = ""
	// AuthGoogleKey sends `x-goog-api-key: <key>`, the scheme the Generative
	// Language API accepts without putting the key in a URL that ends up in logs.
	AuthGoogleKey AuthScheme = "google-key"
	// AuthNone sends no credential at all, for a host behind a local proxy.
	AuthNone AuthScheme = "none"
)

// AuthSchemeFor returns the scheme the given image api expects. Vertex-backed
// Google ids are the documented exception: they want an OAuth2 token, which the
// caller supplies through endpoint Headers (a configured Authorization header
// always wins), so the scheme only covers the API-key form.
func AuthSchemeFor(api schema.Api) AuthScheme {
	switch api {
	case schema.ApiGoogleImages, schema.ApiGoogleImagen:
		return AuthGoogleKey
	default:
		return AuthBearer
	}
}

// ImageEndpoint is everything a codec needs to talk to one configured host: the
// base URL, the credential, extra headers and the HTTP client. The tool layer
// builds it from config, which is what keeps this package config-free.
type ImageEndpoint struct {
	// Provider is the configured provider id, used only for error messages.
	Provider string
	// BaseURL is the host's API root, without a trailing slash.
	BaseURL string
	// APIKey is the resolved credential; empty for OAuth transports whose
	// token arrives through Headers.
	APIKey string
	// Auth is how APIKey reaches the host. The zero value (AuthBearer) suits every
	// host that takes `Authorization: Bearer`, which is all of them except Google.
	Auth AuthScheme
	// Headers are sent verbatim on every request (OAuth bearer tokens,
	// `chatgpt-account-id`, `originator`, host-specific extras).
	Headers map[string]string
	// Client performs the request; nil means a default client. Image
	// generation is long-running, so callers pass a client with a generous
	// total timeout, never a streaming one.
	Client *http.Client
	// Timeout bounds one Generate call; 0 means the client's own timeout
	// applies.
	Timeout time.Duration
	// Options are protocol switches the tool layer copies verbatim from the
	// provider's config `extra`. Each codec reads only the keys it defines (for
	// example `openai-images` reads `image_input`) and ignores the rest, which
	// keeps host-specific policy out of shared code and config knowledge out of
	// this package.
	Options map[string]string
	// MaxInputBytes caps one decoded input image. Zero means the package default
	// (20 MiB); the tool passes tools.image_generation.max_input_bytes through
	// here so the limit is the user's, not a constant buried in a codec.
	MaxInputBytes int
	// Verbose enables per-request diagnostics in codec logs.
	Verbose bool
}

// HTTPClient returns the client to use, defaulting to http.DefaultClient.
func (e ImageEndpoint) HTTPClient() *http.Client {
	if e.Client != nil {
		return e.Client
	}
	return http.DefaultClient
}

// Context returns ctx bounded by the endpoint timeout, plus the cancel func the
// caller must defer.
func (e ImageEndpoint) Context(ctx context.Context) (context.Context, context.CancelFunc) {
	if e.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, e.Timeout)
}

// Header returns the value of a configured extra header.
func (e ImageEndpoint) Header(key string) string {
	for k, v := range e.Headers {
		if equalFoldASCII(k, key) {
			return v
		}
	}
	return ""
}

// equalFoldASCII compares two header names without allocating; HTTP header
// names are ASCII by definition.
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// ImageProvider is the single primitive every image wire protocol implements.
// A codec owns exactly one protocol: its body shape, its response shape, and its
// error mapping. It never chooses between protocols and never re-enters the chat
// stream path.
type ImageProvider interface {
	// API identifies the wire protocol this codec speaks. One codec answers
	// exactly one Api, so a model id always has one unambiguous decoder.
	API() schema.Api
	// Capabilities reports what the protocol supports when no per-model
	// descriptor is available. Callers merge the model's published descriptor
	// over this (WithParams).
	Capabilities() schema.ImageCapabilities
	// Generate performs one render. It must not retry: image generation is
	// billed per completed image (§7.7).
	Generate(ctx context.Context, endpoint ImageEndpoint, req schema.ImageRequest) (*schema.ImageResponse, error)
}

// imageProtocols is the closed set of wire protocols that can produce images.
// It is static rather than derived from the registry so config validation and
// the capability gate work even when a provider package was never imported.
var imageProtocols = map[schema.Api]bool{
	schema.ApiOpenAIImages:          true,
	schema.ApiGoogleImages:          true,
	schema.ApiGoogleImagen:          true,
	schema.ApiOpenAIResponsesImages: true,
	schema.ApiOpenRouterImages:      true,
	schema.ApiOpenRouterChatImages:  true,
}

// ImageAPIs returns the image wire protocols in a stable order.
func ImageAPIs() []schema.Api {
	return []schema.Api{
		schema.ApiOpenAIImages,
		schema.ApiOpenRouterImages,
		schema.ApiOpenRouterChatImages,
		schema.ApiOpenAIResponsesImages,
		schema.ApiGoogleImages,
		schema.ApiGoogleImagen,
	}
}

// APISupportsImageGeneration reports whether api is an image wire protocol. It
// is the cheapest capability check the gate makes (§6.1): a provider that
// declares one of these can serve images regardless of the model ids it lists
// for chat.
func APISupportsImageGeneration(api schema.Api) bool {
	return imageProtocols[api]
}

// ParseImageAPI returns the image protocol named by s.
func ParseImageAPI(s string) (schema.Api, bool) {
	api := schema.Api(s)
	return api, imageProtocols[api]
}

// ---------------------------------------------------------------------------
// Registry
// ---------------------------------------------------------------------------

var (
	registry   = make(map[schema.Api]ImageProvider)
	registryMu sync.RWMutex
)

// RegisterImageProvider registers a codec for its protocol. It panics on a
// duplicate, exactly like provider.RegisterApiProvider: two codecs for one
// protocol would make decoding depend on import order.
func RegisterImageProvider(p ImageProvider) {
	registryMu.Lock()
	defer registryMu.Unlock()
	api := p.API()
	if !imageProtocols[api] {
		panic(fmt.Sprintf("RegisterImageProvider: %q is not an image protocol", api))
	}
	if _, exists := registry[api]; exists {
		panic(fmt.Sprintf("image provider already registered for API type %q", api))
	}
	registry[api] = p
}

// GetImageProvider returns the codec registered for api.
func GetImageProvider(api schema.Api) (ImageProvider, bool) {
	registryMu.RLock()
	defer registryMu.RUnlock()
	p, ok := registry[api]
	return p, ok
}

// RegisteredImageAPIs returns the protocols that have a codec, in a stable
// order. It is what a startup check and the tool's diagnostics report.
func RegisteredImageAPIs() []schema.Api {
	registryMu.RLock()
	defer registryMu.RUnlock()
	apis := make([]schema.Api, 0, len(registry))
	for _, api := range ImageAPIs() {
		if _, ok := registry[api]; ok {
			apis = append(apis, api)
		}
	}
	return apis
}

// ClearImageProviders removes every registered codec. Tests only.
func ClearImageProviders() {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry = make(map[schema.Api]ImageProvider)
}

// WithParams returns caps with the model's published parameter domain installed,
// leaving the protocol's own booleans intact. A nil params map means the host
// published nothing, and the protocol default stands (§7.9).
func WithParams(caps schema.ImageCapabilities, params map[string]schema.ParamSpec) schema.ImageCapabilities {
	if len(params) > 0 {
		caps.Params = params
	}
	return caps
}

// CapabilitiesFor returns the effective capabilities for one model ref: the
// codec's protocol defaults with the ref's descriptor merged over them. A ref
// with an unregistered protocol yields the zero value, which fails closed.
func CapabilitiesFor(ref schema.ImageModelRef) schema.ImageCapabilities {
	codec, ok := GetImageProvider(ref.API)
	if !ok {
		return schema.ImageCapabilities{}
	}
	return WithParams(codec.Capabilities(), ref.Params)
}
