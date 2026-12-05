// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// fakeProvider is a minimal codec used to exercise the registry without any
// network or protocol behaviour.
type fakeProvider struct {
	api  schema.Api
	caps schema.ImageCapabilities
}

func (f *fakeProvider) API() schema.Api { return f.api }

func (f *fakeProvider) Capabilities() schema.ImageCapabilities { return f.caps }

func (f *fakeProvider) Generate(context.Context, ImageEndpoint, schema.ImageRequest) (*schema.ImageResponse, error) {
	return &schema.ImageResponse{}, nil
}

// withEmptyRegistry runs fn with no registered codecs and restores the package
// registry afterwards, so tests neither depend on nor disturb init() ordering.
func withEmptyRegistry(t *testing.T, fn func()) {
	t.Helper()
	registryMu.Lock()
	saved := registry
	registry = make(map[schema.Api]ImageProvider)
	registryMu.Unlock()
	defer func() {
		registryMu.Lock()
		registry = saved
		registryMu.Unlock()
	}()
	fn()
}

func TestAPISupportsImageGeneration(t *testing.T) {
	imageAPIs := ImageAPIs()
	if len(imageAPIs) != len(imageProtocols) {
		t.Fatalf("ImageAPIs returned %d protocols, taxonomy has %d", len(imageAPIs), len(imageProtocols))
	}
	for _, api := range imageAPIs {
		if !APISupportsImageGeneration(api) {
			t.Fatalf("APISupportsImageGeneration(%q) = false, want true", api)
		}
		if _, ok := ParseImageAPI(string(api)); !ok {
			t.Fatalf("ParseImageAPI(%q) not recognised", api)
		}
	}

	notImage := []schema.Api{
		schema.ApiOpenAICompletions,
		schema.ApiOpenAIResponses,
		schema.ApiOpenAICodexResponses,
		schema.ApiAnthropicMessages,
		schema.ApiGoogleGenerativeAI,
		schema.Api(""),
		schema.Api("made-up"),
	}
	for _, api := range notImage {
		if APISupportsImageGeneration(api) {
			t.Fatalf("APISupportsImageGeneration(%q) = true, want false", api)
		}
		if _, ok := ParseImageAPI(string(api)); ok {
			t.Fatalf("ParseImageAPI(%q) recognised, want false", api)
		}
	}
}

func TestRegisterImageProvider(t *testing.T) {
	withEmptyRegistry(t, func() {
		codec := &fakeProvider{api: schema.ApiOpenAIImages}
		RegisterImageProvider(codec)

		got, ok := GetImageProvider(schema.ApiOpenAIImages)
		if !ok || got != codec {
			t.Fatalf("GetImageProvider returned (%v, %v), want the registered codec", got, ok)
		}
		if _, ok := GetImageProvider(schema.ApiGoogleImages); ok {
			t.Fatal("GetImageProvider found an unregistered protocol")
		}
		apis := RegisteredImageAPIs()
		if len(apis) != 1 || apis[0] != schema.ApiOpenAIImages {
			t.Fatalf("RegisteredImageAPIs() = %v, want [openai-images]", apis)
		}

		ClearImageProviders()
		if len(RegisteredImageAPIs()) != 0 {
			t.Fatal("ClearImageProviders left registrations behind")
		}
	})
}

func TestRegisterImageProviderRejectsDuplicates(t *testing.T) {
	withEmptyRegistry(t, func() {
		RegisterImageProvider(&fakeProvider{api: schema.ApiGoogleImages})
		defer func() {
			if recover() == nil {
				t.Fatal("registering a second codec for one protocol must panic")
			}
		}()
		RegisterImageProvider(&fakeProvider{api: schema.ApiGoogleImages})
	})
}

func TestRegisterImageProviderRejectsNonImageProtocol(t *testing.T) {
	withEmptyRegistry(t, func() {
		defer func() {
			if recover() == nil {
				t.Fatal("registering a chat protocol as an image codec must panic")
			}
		}()
		RegisterImageProvider(&fakeProvider{api: schema.ApiOpenAICompletions})
	})
}

func TestRegisteredImageAPIsIsStableOrder(t *testing.T) {
	withEmptyRegistry(t, func() {
		// Register in reverse taxonomy order and expect taxonomy order back.
		for i := len(ImageAPIs()) - 1; i >= 0; i-- {
			RegisterImageProvider(&fakeProvider{api: ImageAPIs()[i]})
		}
		got := RegisteredImageAPIs()
		want := ImageAPIs()
		if len(got) != len(want) {
			t.Fatalf("RegisteredImageAPIs returned %d, want %d", len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("RegisteredImageAPIs[%d] = %q, want %q", i, got[i], want[i])
			}
		}
	})
}

func TestWithParamsAndCapabilitiesFor(t *testing.T) {
	withEmptyRegistry(t, func() {
		protocolCaps := schema.ImageCapabilities{
			Edits: true,
			Multi: false,
			Size:  true,
			Params: map[string]schema.ParamSpec{
				"native_only": schema.EnumParam("x"),
			},
		}
		RegisterImageProvider(&fakeProvider{api: schema.ApiOpenRouterImages, caps: protocolCaps})

		if caps := WithParams(protocolCaps, nil); caps.Params["native_only"].Values[0] != "x" {
			t.Fatal("WithParams(nil) must keep the protocol's own params")
		}

		modelParams := map[string]schema.ParamSpec{"n": schema.RangeParam(1, 4)}
		ref := schema.ImageModelRef{Provider: "openrouter", Model: "m", API: schema.ApiOpenRouterImages, Params: modelParams}
		got := CapabilitiesFor(ref)
		if !got.Edits || !got.Size {
			t.Fatalf("CapabilitiesFor dropped the protocol booleans: %+v", got)
		}
		if _, ok := got.Params["n"]; !ok {
			t.Fatal("CapabilitiesFor must install the model descriptor")
		}
		if _, ok := got.Params["native_only"]; ok {
			t.Fatal("a model descriptor must replace, not merge with, the protocol params")
		}

		unknown := CapabilitiesFor(schema.ImageModelRef{API: schema.ApiAnthropicMessages})
		if unknown.Edits || unknown.Multi || unknown.Size || unknown.Params != nil {
			t.Fatalf("an unregistered protocol must yield zero capabilities, got %+v", unknown)
		}
	})
}

func TestImageEndpointHelpers(t *testing.T) {
	endpoint := ImageEndpoint{
		Headers: map[string]string{"ChatGPT-Account-ID": "acct", "originator": "goa"},
		Timeout: 30 * time.Second,
	}
	if got := endpoint.Header("chatgpt-account-id"); got != "acct" {
		t.Fatalf("Header is not case-insensitive: got %q", got)
	}
	if got := endpoint.Header("ORIGINATOR"); got != "goa" {
		t.Fatalf("Header(ORIGINATOR) = %q, want goa", got)
	}
	if got := endpoint.Header("missing"); got != "" {
		t.Fatalf("Header(missing) = %q, want empty", got)
	}
	if got := (ImageEndpoint{}).HTTPClient(); got == nil {
		t.Fatal("HTTPClient() must never return nil")
	}

	bounded, cancel := endpoint.Context(context.Background())
	defer cancel()
	if _, ok := bounded.Deadline(); !ok {
		t.Fatal("Context() must apply the endpoint timeout")
	}

	unbounded, cancelBare := ImageEndpoint{}.Context(context.Background())
	defer cancelBare()
	if _, hasDeadline := unbounded.Deadline(); hasDeadline {
		t.Fatal("Context() must not invent a deadline when Timeout is zero")
	}
}
