// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// orImagesCatalog is a `/images/models` body: one image-output model, one
// text-only model that discovery must drop, and one entry with no id.
const orImagesCatalog = `{"data":[
	{"id":"recraft/v3","architecture":{"output_modalities":["image"]},"supported_parameters":{}},
	{"id":"text-only/model","architecture":{"output_modalities":["text"]}},
	{"id":"","architecture":{"output_modalities":["image"]}}
]}`

// orChatCatalog is a `/models` body: an image-output chat model plus a text model.
const orChatCatalog = `{"data":[
	{"id":"google/gemini-3-pro-image-preview","architecture":{"output_modalities":["image","text"]}},
	{"id":"plain-chat","architecture":{"output_modalities":["text"]}}
]}`

// catalogHost is a stand-in OpenRouter catalog: both discovery paths answer from
// configured bodies, and the hit counter proves a test that expects no request
// really made none.
type catalogHost struct {
	server *httptest.Server
	hits   atomic.Int32
}

func newCatalogHost(t *testing.T, status int, imagesBody, chatBody string) *catalogHost {
	t.Helper()
	host := &catalogHost{}
	host.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host.hits.Add(1)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"catalog is down"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/images/models":
			_, _ = w.Write([]byte(imagesBody))
		case "/models":
			_, _ = w.Write([]byte(chatBody))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"no such path"}}`))
		}
	}))
	t.Cleanup(host.server.Close)
	return host
}

// openRouterConfig points one discovered OpenRouter provider at a catalog host. The
// id alone selects the routes: OpenRouter serves images on two endpoints, so it is
// the only provider shape with two discovery sources.
func openRouterConfig(baseURL string, tweak func(*config.ImageGenConfig)) *config.Config {
	enabled := true
	ig := config.ImageGenConfig{Enabled: &enabled}
	if tweak != nil {
		tweak(&ig)
	}
	return &config.Config{
		Providers: []config.ProviderConfig{{ID: "openrouter", BaseURL: baseURL}},
		Tools:     config.ToolsConfig{ImageGeneration: ig},
	}
}

// TestDiscoverReplacesDefaultsWithHostCatalog is the point of discovery: the set the
// gate computed from route defaults is replaced by the ids the host actually lists,
// per route, with the non-image models dropped.
func TestDiscoverReplacesDefaultsWithHostCatalog(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	cfg := openRouterConfig(host.server.URL, nil)

	set := Discover(context.Background(), cfg, anyCreds)
	want := []string{
		"openrouter/google/gemini-3-pro-image-preview",
		"openrouter/recraft/v3",
	}
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, want) {
		t.Fatalf("Discover().Refs = %v, want %v", got, want)
	}
	if set.Fallback {
		t.Error("Fallback = true, want false once a listing replaced the route defaults")
	}
	if !set.Refs[0].Default {
		t.Error("first discovered ref is not marked default")
	}
	if set.Refs[1].Default {
		t.Error("second discovered ref is marked default")
	}
	if set.Refs[0].API != schema.ApiOpenRouterChatImages {
		t.Errorf("ref 0 api = %q, want the chat-image protocol of the route that listed it", set.Refs[0].API)
	}
	if set.Refs[1].API != schema.ApiOpenRouterImages {
		t.Errorf("ref 1 api = %q, want the dedicated images protocol of the route that listed it", set.Refs[1].API)
	}
}

// TestDiscoverFallsBackPerRouteWhenCatalogFails pins the degradation rule (§10.2): a
// host that answers 500 contributes each route's default model rather than nothing, so
// a flaky catalog can never empty a provider the user configured.
func TestDiscoverFallsBackPerRouteWhenCatalogFails(t *testing.T) {
	host := newCatalogHost(t, http.StatusInternalServerError, "", "")
	cfg := openRouterConfig(host.server.URL, nil)

	set := Discover(context.Background(), cfg, anyCreds)
	want := []string{
		"openrouter/" + images.DefaultOpenRouterChatImagesModel,
		"openrouter/" + images.DefaultOpenRouterImagesModel,
	}
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, want) {
		t.Fatalf("Discover().Refs = %v, want the route defaults %v", got, want)
	}
	if got := host.hits.Load(); got != 2 {
		t.Fatalf("catalog hits = %d, want one per route (2)", got)
	}
}

// TestDiscoverFallsBackOnEmptyListing covers the other silent failure: a 200 with no
// image models is a host that lists nothing, which must read exactly like a failure.
func TestDiscoverFallsBackOnEmptyListing(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, `{"data":[]}`, `{"data":[{"id":"chat","architecture":{"output_modalities":["text"]}}]}`)
	cfg := openRouterConfig(host.server.URL, nil)

	set := Discover(context.Background(), cfg, anyCreds)
	want := []string{
		"openrouter/" + images.DefaultOpenRouterChatImagesModel,
		"openrouter/" + images.DefaultOpenRouterImagesModel,
	}
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, want) {
		t.Fatalf("Discover().Refs = %v, want the route defaults %v", got, want)
	}
}

// TestDiscoverSkipsExplicitModels: a user-pinned list is the user's answer, so
// discovery must not overwrite it.
func TestDiscoverSkipsExplicitModels(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	cfg := openRouterConfig(host.server.URL, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openrouter/google/gemini-3-pro-image-preview"}
	})

	set := Discover(context.Background(), cfg, anyCreds)
	if !set.Explicit {
		t.Fatal("Explicit = false, want the configured list to stay authoritative")
	}
	if got := host.hits.Load(); got != 0 {
		t.Fatalf("catalog hits = %d, want 0 when models: is pinned", got)
	}
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, []string{"openrouter/google/gemini-3-pro-image-preview"}) {
		t.Fatalf("Discover().Refs = %v, want the pinned ref untouched", got)
	}
}

// TestDiscoverSkipsWhenAutoDetectIsOff: `auto_detect: false` with no list means "no
// models", which is a valid answer that a catalog round trip must not override.
func TestDiscoverSkipsWhenAutoDetectOff(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	off := false
	cfg := openRouterConfig(host.server.URL, func(ig *config.ImageGenConfig) { ig.AutoDetect = &off })

	set := Discover(context.Background(), cfg, anyCreds)
	if !set.Empty() {
		t.Fatalf("Discover().Refs = %v, want empty", refStrings(set.Refs))
	}
	if got := host.hits.Load(); got != 0 {
		t.Fatalf("catalog hits = %d, want 0 when auto_detect is off", got)
	}
}

// TestDiscoverAppliesDisabledModelsAfterListing is §10.1 step 4 on the discovered set:
// an explicit off wins over what the host advertises.
func TestDiscoverAppliesDisabledModelsAfterListing(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	cfg := openRouterConfig(host.server.URL, func(ig *config.ImageGenConfig) {
		ig.DisabledModels = []string{"openrouter/recraft/v3"}
	})

	set := Discover(context.Background(), cfg, anyCreds)
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, []string{"openrouter/google/gemini-3-pro-image-preview"}) {
		t.Fatalf("Discover().Refs = %v, want the disabled model subtracted", got)
	}
}

// TestDiscoverNeedsACredential: discovery spends a request, so a provider whose
// credential does not resolve is never asked, and the set stays as Evaluate left it.
func TestDiscoverNeedsACredential(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	cfg := openRouterConfig(host.server.URL, nil)

	set := Discover(context.Background(), cfg, noCreds)
	if !set.Empty() {
		t.Fatalf("Discover().Refs = %v, want empty without a credential", refStrings(set.Refs))
	}
	if got := host.hits.Load(); got != 0 {
		t.Fatalf("catalog hits = %d, want 0 without a credential", got)
	}
}

// TestDiscoverIgnoresRoutesWithoutASource: the OpenAI images route publishes no
// catalog, so discovery must not spend a request and the default model must survive.
func TestDiscoverIgnoresRoutesWithoutASource(t *testing.T) {
	host := newCatalogHost(t, http.StatusOK, orImagesCatalog, orChatCatalog)
	enabled := true
	cfg := &config.Config{
		Providers: []config.ProviderConfig{{ID: "openai", BaseURL: host.server.URL}},
		Tools:     config.ToolsConfig{ImageGeneration: config.ImageGenConfig{Enabled: &enabled}},
	}

	set := Discover(context.Background(), cfg, anyCreds)
	if got := refStrings(set.Refs); !reflect.DeepEqual(got, []string{"openai/" + images.DefaultOpenAIImagesModel}) {
		t.Fatalf("Discover().Refs = %v, want the OpenAI default model", got)
	}
	if got := host.hits.Load(); got != 0 {
		t.Fatalf("catalog hits = %d, want 0 for a route with no source", got)
	}
}

// TestRouteListingWithoutEndpoint returns nothing rather than guessing a host: a
// provider with no base URL cannot be asked for its catalog.
func TestRouteListingWithoutEndpoint(t *testing.T) {
	routes := images.DetectRoutes(images.ProviderSignature{Name: "openrouter"})
	if len(routes) == 0 || routes[0].Source == nil {
		t.Fatal("the openrouter route has no discovery source to test against")
	}
	if got := routeListing(context.Background(), routes[0], imageProvider{id: "openrouter"}, Credential{}); len(got) != 0 {
		t.Fatalf("routeListing() = %v, want nothing without an endpoint", refStrings(got))
	}
}

// TestDiscoverProviderSkipsARouteWithNothingToOffer: a route whose listing is empty and
// which names no default model contributes no ref, instead of an empty model id.
func TestDiscoverProviderSkipsRouteWithNothingToOffer(t *testing.T) {
	candidate := imageProvider{
		id: "openrouter",
		routes: []images.ImageRoute{
			{API: schema.ApiOpenRouterImages},
		},
	}
	if got := discoverProvider(context.Background(), candidate, Credential{}); len(got) != 0 {
		t.Fatalf("discoverProvider() = %v, want no refs", refStrings(got))
	}
}
