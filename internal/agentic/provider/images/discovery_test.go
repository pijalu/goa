// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// imagesCatalogFixture mirrors the live `/images/models` shape: `supported_parameters`
// descriptors, an `architecture.output_modalities` gate, and one text-only model
// that must be filtered out.
const imagesCatalogFixture = `{"data": [
  {"id": "google/gemini-3-pro-image",
   "architecture": {"input_modalities": ["text","image"], "output_modalities": ["image"]},
   "supported_parameters": {
     "aspect_ratio": {"type": "enum", "values": ["1:1","16:9","auto"]},
     "n": {"type": "range", "min": 1, "max": 4},
     "input_references": {"type": "range", "min": 0, "max": 14},
     "size": {"type": "boolean"}
   }},
  {"id": "google/gemini-2.5-flash-image",
   "architecture": {"output_modalities": ["image"]},
   "supported_parameters": {"n": {"type": "range", "min": 1, "max": 4}}},
  {"id": "openai/gpt-image-2",
   "architecture": {"output_modalities": ["image"]},
   "supported_parameters": {"n": {"type": "range", "min": 1, "max": 1}}},
  {"id": "text/only-model",
   "architecture": {"output_modalities": ["text"]},
   "supported_parameters": {}}
]}`

// chatCatalogFixture mirrors `/models`: `supported_parameters` is a flat name
// list and image output is signalled by `architecture.output_modalities`.
const chatCatalogFixture = `{"data": [
  {"id": "google/gemini-3-pro-image",
   "architecture": {"input_modalities": ["image","text"], "output_modalities": ["image","text"]},
   "supported_parameters": ["seed","temperature"]},
  {"id": "openrouter/auto",
   "architecture": {"output_modalities": ["image","text"]},
   "supported_parameters": ["seed"]},
  {"id": "text/only-model",
   "architecture": {"output_modalities": ["text"]},
   "supported_parameters": ["temperature"]}
]}`

// newCatalogServer serves path → body and records the Authorization header it saw.
func newCatalogServer(t *testing.T, routes map[string]string) (*httptest.Server, *[]string) {
	t.Helper()
	var authHeaders []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
			return
		}
		authHeaders = append(authHeaders, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, &authHeaders
}

func TestOpenRouterImageModels(t *testing.T) {
	server, authHeaders := newCatalogServer(t, map[string]string{"/images/models": imagesCatalogFixture})
	endpoint := ImageEndpoint{Provider: "openrouter", BaseURL: server.URL + "/", APIKey: "sk-test"}

	refs, err := openRouterImageModels{}.Models(context.Background(), endpoint)
	if err != nil {
		t.Fatalf("Models() error: %v", err)
	}
	wantOrder := []string{"google/gemini-2.5-flash-image", "google/gemini-3-pro-image", "openai/gpt-image-2"}
	if got := modelIDs(refs); !equalIDs(got, wantOrder) {
		t.Fatalf("Models() = %v, want %v (sorted, text-only model filtered)", got, wantOrder)
	}
	for _, ref := range refs {
		if ref.API != schema.ApiOpenRouterImages || ref.Provider != "openrouter" {
			t.Fatalf("ref identity wrong: %+v", ref)
		}
	}
	if !refs[0].Default || refs[1].Default || refs[2].Default {
		t.Fatalf("default flag must sit on %q only: %+v", wantOrder[0], refs)
	}
	if got := (*authHeaders)[0]; got != "Bearer sk-test" {
		t.Fatalf("Authorization = %q, want the bearer key", got)
	}
}

// TestOpenRouterImageModelsDescriptors pins the per-model descriptor install:
// each model keeps its own domain, and the `boolean` flag becomes an open one.
func TestOpenRouterImageModelsDescriptors(t *testing.T) {
	server, _ := newCatalogServer(t, map[string]string{"/images/models": imagesCatalogFixture})
	refs, err := openRouterImageModels{}.Models(context.Background(),
		ImageEndpoint{Provider: "openrouter", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("Models() error: %v", err)
	}
	rich := findRef(t, refs, "google/gemini-3-pro-image")
	if len(rich.Params) != 4 {
		t.Fatalf("descriptor not installed: %+v", rich.Params)
	}
	if rich.Params["size"].Kind != schema.ParamOpen {
		t.Fatalf("boolean descriptor must become an open domain, got %v", rich.Params["size"].Kind)
	}
	if sparse := findRef(t, refs, "openai/gpt-image-2"); len(sparse.Params) != 1 {
		t.Fatalf("per-model descriptors must not be merged across models: %+v", sparse.Params)
	}
}

// findRef fetches a ref by model id.
func findRef(t *testing.T, refs []schema.ImageModelRef, model string) schema.ImageModelRef {
	t.Helper()
	for _, ref := range refs {
		if ref.Model == model {
			return ref
		}
	}
	t.Fatalf("model %q missing from %v", model, modelIDs(refs))
	return schema.ImageModelRef{}
}

// equalIDs compares two model-id slices in order.
func equalIDs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// modelIDs projects refs onto their ids, for failure messages.
func modelIDs(refs []schema.ImageModelRef) []string {
	ids := make([]string, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.Model)
	}
	return ids
}

func TestOpenRouterChatModels(t *testing.T) {
	server, _ := newCatalogServer(t, map[string]string{"/models": chatCatalogFixture})
	endpoint := ImageEndpoint{Provider: "openrouter", BaseURL: server.URL}

	refs, err := openRouterChatModels{}.Models(context.Background(), endpoint)
	if err != nil {
		t.Fatalf("Models() error: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("Models() returned %d refs, want 2: %v", len(refs), refs)
	}
	// The chat catalog publishes no image-option domain, so refs must carry nil
	// params rather than an invented one: nil means unknown, and the host's own
	// rejection is mapped instead of guessing here.
	for _, ref := range refs {
		if ref.API != schema.ApiOpenRouterChatImages {
			t.Fatalf("ref route = %q", ref.API)
		}
		if ref.Params != nil {
			t.Fatalf("chat-route refs must not invent a descriptor, got %+v", ref.Params)
		}
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		seen[ref.Model] = true
	}
	if !seen["openrouter/auto"] {
		t.Fatal("the auto router is chat-served only and must be discovered")
	}
	if seen["text/only-model"] {
		t.Fatal("text-only model must be filtered out")
	}
}

func TestDiscoveryErrors(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		body       string
		wantKind   schema.ImageErrorKind
		wantStatus int
	}{
		{"auth", http.StatusUnauthorized, `{"error":{"message":"no key"}}`, schema.ImageErrorAuth, 401},
		{"rate limit", http.StatusTooManyRequests, `{"error":{"message":"slow down"}}`, schema.ImageErrorRateLimit, 429},
		{"server", http.StatusBadGateway, `oops`, schema.ImageErrorServer, 502},
		{"unsupported", http.StatusNotFound, `{"error":{"message":"no image api"}}`, schema.ImageErrorUnsupportedOption, 404},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := discoveryError(t, tc.status, tc.body)
			imgErr := wantImageError(t, err)
			if imgErr.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q", imgErr.Kind, tc.wantKind)
			}
			if imgErr.Status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", imgErr.Status, tc.wantStatus)
			}
			if contains(imgErr.Detail, "\n") {
				t.Fatalf("detail must stay on one line: %q", imgErr.Detail)
			}
		})
	}
}

// discoveryError runs one discovery call against a server answering status+body.
func discoveryError(t *testing.T, status int, body string) error {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	_, err := openRouterImageModels{}.Models(context.Background(),
		ImageEndpoint{Provider: "openrouter", BaseURL: server.URL})
	if err == nil {
		t.Fatal("expected a discovery error")
	}
	return err
}

// wantImageError asserts err is a classified ImageError and returns it.
func wantImageError(t *testing.T, err error) *schema.ImageError {
	t.Helper()
	imgErr, ok := schema.AsImageError(err)
	if !ok {
		t.Fatalf("error is not an ImageError: %T %v", err, err)
	}
	return imgErr
}

func TestDiscoveryMalformedBody(t *testing.T) {
	server, _ := newCatalogServer(t, map[string]string{"/images/models": `{"data": "not-a-list"}`})
	_, err := openRouterImageModels{}.Models(context.Background(),
		ImageEndpoint{Provider: "openrouter", BaseURL: server.URL})
	imgErr, ok := schema.AsImageError(err)
	if !ok {
		t.Fatalf("error is not an ImageError: %v", err)
	}
	if imgErr.Kind != schema.ImageErrorServer {
		t.Fatalf("kind = %q, want server", imgErr.Kind)
	}
}

func TestDiscoveryNetworkFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := server.URL
	server.Close() // nothing is listening now

	_, err := openRouterChatModels{}.Models(context.Background(),
		ImageEndpoint{Provider: "openrouter", BaseURL: deadURL})
	imgErr, ok := schema.AsImageError(err)
	if !ok {
		t.Fatalf("error is not an ImageError: %v", err)
	}
	if imgErr.Kind != schema.ImageErrorNetwork {
		t.Fatalf("kind = %q, want network", imgErr.Kind)
	}
}

func TestDiscoveryEmptyCatalogIsNotAnError(t *testing.T) {
	server, _ := newCatalogServer(t, map[string]string{"/images/models": `{"data": []}`})
	refs, err := openRouterImageModels{}.Models(context.Background(),
		ImageEndpoint{Provider: "openrouter", BaseURL: server.URL})
	if err != nil {
		t.Fatalf("an empty catalog is not a failure: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("expected no refs, got %v", refs)
	}
}

func TestTruncateDetail(t *testing.T) {
	short := "  a short message  "
	if got := truncateDetail(short); got != "a short message" {
		t.Fatalf("truncateDetail(%q) = %q", short, got)
	}
	long := make([]byte, 4096)
	for i := range long {
		long[i] = 'x'
	}
	got := truncateDetail(string(long))
	if len(got) > 520 {
		t.Fatalf("truncateDetail kept %d bytes, want it bounded", len(got))
	}
	if !contains(got, "…") {
		t.Fatal("truncateDetail must mark the truncation")
	}
}
