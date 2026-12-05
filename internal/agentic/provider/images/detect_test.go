// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func TestDetectRoutesByHostFamily(t *testing.T) {
	tests := []struct {
		name     string
		sig      ProviderSignature
		wantAPIs []schema.Api
	}{
		{
			name:     "openrouter by name",
			sig:      ProviderSignature{Name: "openrouter"},
			wantAPIs: []schema.Api{schema.ApiOpenRouterChatImages, schema.ApiOpenRouterImages},
		},
		{
			name:     "openrouter by endpoint host",
			sig:      ProviderSignature{Name: "my-router", Endpoint: "https://openrouter.ai/api/v1"},
			wantAPIs: []schema.Api{schema.ApiOpenRouterChatImages, schema.ApiOpenRouterImages},
		},
		{
			name:     "openai by name",
			sig:      ProviderSignature{Name: "openai"},
			wantAPIs: []schema.Api{schema.ApiOpenAIImages},
		},
		{
			name:     "openai by endpoint host",
			sig:      ProviderSignature{Name: "vendor", Endpoint: "https://api.openai.com/v1"},
			wantAPIs: []schema.Api{schema.ApiOpenAIImages},
		},
		{
			name:     "google gemini host",
			sig:      ProviderSignature{Name: "g", Endpoint: "https://generativelanguage.googleapis.com/v1beta"},
			wantAPIs: []schema.Api{schema.ApiGoogleImages, schema.ApiGoogleImagen},
		},
		{
			name:     "google vertex host",
			sig:      ProviderSignature{Name: "g", Endpoint: "https://us-central1-aiplatform.googleapis.com"},
			wantAPIs: []schema.Api{schema.ApiGoogleImages, schema.ApiGoogleImagen},
		},
		{
			name:     "codex oauth account",
			sig:      ProviderSignature{Name: "openai-codex", Endpoint: "https://chatgpt.com/backend-api"},
			wantAPIs: []schema.Api{schema.ApiOpenAIResponsesImages},
		},
		{
			name:     "unknown host has no route",
			sig:      ProviderSignature{Name: "deepseek", Endpoint: "https://api.deepseek.com"},
			wantAPIs: nil,
		},
		{
			name:     "empty signature has no route",
			sig:      ProviderSignature{},
			wantAPIs: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := RouteAPIs(DetectRoutes(tc.sig))
			if len(got) != len(tc.wantAPIs) {
				t.Fatalf("DetectRoutes(%+v) = %v, want %v", tc.sig, got, tc.wantAPIs)
			}
			for i := range tc.wantAPIs {
				if got[i] != tc.wantAPIs[i] {
					t.Fatalf("DetectRoutes(%+v) = %v, want %v", tc.sig, got, tc.wantAPIs)
				}
			}
		})
	}
}

// TestDetectOpenAICodexHasNoDefaultModel pins the one route whose model is the
// account's chat model: naming a model there would send a chat model id to the
// image codec.
func TestDetectOpenAICodexHasNoDefaultModel(t *testing.T) {
	routes := DetectRoutes(ProviderSignature{Name: "openai-codex"})
	if len(routes) != 1 {
		t.Fatalf("expected one codex route, got %v", RouteAPIs(routes))
	}
	if routes[0].DefaultModel != "" {
		t.Fatalf("codex route default model = %q, want empty", routes[0].DefaultModel)
	}
}

// TestDetectRoutesCarryDefaults checks every detected route names a fallback
// model or deliberately none.
func TestDetectRoutesCarryDefaults(t *testing.T) {
	tests := []struct {
		sig  ProviderSignature
		api  schema.Api
		want string
	}{
		{ProviderSignature{Name: "openai"}, schema.ApiOpenAIImages, DefaultOpenAIImagesModel},
		{ProviderSignature{Name: "openrouter"}, schema.ApiOpenRouterImages, DefaultOpenRouterImagesModel},
		{ProviderSignature{Name: "openrouter"}, schema.ApiOpenRouterChatImages, DefaultOpenRouterChatImagesModel},
		{ProviderSignature{Name: "google"}, schema.ApiGoogleImages, DefaultGoogleImagesModel},
		{ProviderSignature{Name: "google"}, schema.ApiGoogleImagen, DefaultGoogleImagenModel},
	}
	for _, tc := range tests {
		route, ok := DefaultRoute(DetectRoutes(tc.sig), tc.api)
		if !ok {
			t.Fatalf("%s did not offer %q", tc.sig.Name, tc.api)
		}
		if route.DefaultModel != tc.want {
			t.Fatalf("%s %q default model = %q, want %q", tc.sig.Name, tc.api, route.DefaultModel, tc.want)
		}
	}

	if _, ok := DefaultRoute(DetectRoutes(ProviderSignature{Name: "google"}), schema.ApiOpenAIImages); ok {
		t.Fatal("DefaultRoute found a route the host does not serve")
	}
}

func TestRegisterDetectorDeduplicatesByProtocol(t *testing.T) {
	detectorsMu.Lock()
	saved := detectors
	detectors = nil
	detectorsMu.Unlock()
	defer func() {
		detectorsMu.Lock()
		detectors = saved
		detectorsMu.Unlock()
	}()

	first := func(ProviderSignature) []ImageRoute {
		return []ImageRoute{{API: schema.ApiOpenAIImages, DefaultModel: "first"}}
	}
	second := func(ProviderSignature) []ImageRoute {
		return []ImageRoute{
			{API: schema.ApiOpenAIImages, DefaultModel: "second"},
			{API: schema.ApiGoogleImages, DefaultModel: "google"},
		}
	}
	// A detector naming a chat protocol must be filtered out, not trusted.
	bogus := func(ProviderSignature) []ImageRoute {
		return []ImageRoute{{API: schema.ApiOpenAICompletions, DefaultModel: "chat"}}
	}

	RegisterDetector(first)
	RegisterDetector(second)
	RegisterDetector(bogus)
	RegisterDetector(nil) // ignored

	routes := DetectRoutes(ProviderSignature{Name: "anything"})
	if len(routes) != 2 {
		t.Fatalf("expected 2 deduplicated routes, got %v", RouteAPIs(routes))
	}
	if routes[0].API != schema.ApiOpenAIImages || routes[0].DefaultModel != "first" {
		t.Fatalf("first registration must win, got %+v", routes[0])
	}
	if routes[1].API != schema.ApiGoogleImages {
		t.Fatalf("second route = %q, want google-images", routes[1].API)
	}

	ClearDetectors()
	if got := DetectRoutes(ProviderSignature{Name: "openai"}); len(got) != 0 {
		t.Fatalf("ClearDetectors left %v", RouteAPIs(got))
	}
}

func TestHostMatching(t *testing.T) {
	tests := []struct {
		sig   ProviderSignature
		name  string
		hosts []string
		want  bool
	}{
		{ProviderSignature{Endpoint: "https://api.openai.com/v1"}, "openai", []string{"api.openai.com"}, true},
		{ProviderSignature{Endpoint: "api.openai.com/v1"}, "openai", []string{"api.openai.com"}, true},
		{ProviderSignature{Endpoint: "https://sub.api.openai.com"}, "openai", []string{"api.openai.com"}, true},
		{ProviderSignature{Endpoint: "https://evilopenai.com"}, "openai", []string{"openai.com"}, false},
		{ProviderSignature{Endpoint: "https://evilopenai.com"}, "openai", []string{"api.openai.com"}, false},
		{ProviderSignature{Endpoint: ""}, "openai", []string{"api.openai.com"}, false},
		{ProviderSignature{Endpoint: "://"}, "openai", []string{"api.openai.com"}, false},
		{ProviderSignature{Name: "OpenAI"}, "openai", nil, true},
		{ProviderSignature{Name: " openai "}, "openai", nil, true},
		// Exact id match only: a prefix must not leak one host onto another,
		// which is why openai-codex is its own detector.
		{ProviderSignature{Name: "openai-codex"}, "openai", []string{"api.openai.com"}, false},
		{ProviderSignature{Name: "openai-codex"}, "openai-codex", nil, true},
		// Vertex is region-prefixed with a dash, not a subdomain.
		{ProviderSignature{Endpoint: "https://us-central1-aiplatform.googleapis.com"}, "google", []string{"aiplatform.googleapis.com"}, true},
		{ProviderSignature{Endpoint: "https://aiplatform.googleapis.com"}, "google", []string{"aiplatform.googleapis.com"}, true},
		{ProviderSignature{Endpoint: "https://notaiplatform.googleapis.com"}, "google", []string{"aiplatform.googleapis.com"}, false},
	}
	for _, tc := range tests {
		if got := matchesProvider(tc.sig, tc.name, tc.hosts...); got != tc.want {
			t.Fatalf("matchesProvider(%+v, %q, %v) = %v, want %v", tc.sig, tc.name, tc.hosts, got, tc.want)
		}
	}
}

func TestModelRefsFromIDs(t *testing.T) {
	params := map[string]schema.ParamSpec{"n": schema.RangeParam(1, 2)}
	refs := ModelRefsFromIDs("openrouter", schema.ApiOpenRouterImages, []string{"b", "a", "b", ""}, "a", params)
	if len(refs) != 2 {
		t.Fatalf("ModelRefsFromIDs returned %d refs, want 2 (duplicates and empties dropped)", len(refs))
	}
	if refs[0].Model != "b" || refs[1].Model != "a" {
		t.Fatalf("ModelRefsFromIDs must preserve host order, got %v", refs)
	}
	if refs[0].Default || !refs[1].Default {
		t.Fatalf("default flag landed on the wrong ref: %+v", refs)
	}
	if refs[0].Provider != "openrouter" || refs[0].API != schema.ApiOpenRouterImages {
		t.Fatalf("ref identity lost: %+v", refs[0])
	}
	if refs[0].Params["n"].Max != 2 {
		t.Fatalf("params not installed: %+v", refs[0].Params)
	}

	SortModelRefs(refs)
	if refs[0].Model != "a" || refs[1].Model != "b" {
		t.Fatalf("SortModelRefs did not order by model id: %v", refs)
	}
}
