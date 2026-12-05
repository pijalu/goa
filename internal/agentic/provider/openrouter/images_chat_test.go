// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// chatBodyWith wraps an image data URL in the chat envelope shape.
func chatBodyWith(content, imagesJSON, finishReason string) string {
	return `{"id":"gen-1",
	  "choices":[{"finish_reason":"` + finishReason + `",
	    "message":{"content":` + quote(content) + `,"images":` + imagesJSON + `}}],
	  "usage":{"prompt_tokens":12,"completion_tokens":4175,"total_tokens":4187,
	           "completion_tokens_details":{"image_tokens":4160}}}`
}

// quote JSON-encodes a string, or null when empty.
func quote(value string) string {
	if value == "" {
		return "null"
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// dataURLOf renders image bytes as a png data URL.
func dataURLOf(data []byte) string {
	return "data:image/png;base64," + b64Of(data)
}

func TestChatImagesProviderGenerate(t *testing.T) {
	imagesJSON := `[{"type":"image_url","image_url":{"url":"` + dataURLOf(pngBytes) + `"}}]`
	server, captured := newCodecServer(t, http.StatusOK, chatBodyWith("Here is the image.", imagesJSON, "stop"))

	req := schema.ImageRequest{
		Model:      "google/gemini-3-pro-image",
		Prompt:     "a lighthouse at dusk",
		Aspect:     "3:2",
		Resolution: "2K",
	}
	resp, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server), req)
	if err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	checkChatResponse(t, resp)
	checkChatWireFormat(t, captured)
}

// checkChatResponse asserts the decoded result.
func checkChatResponse(t *testing.T, resp *schema.ImageResponse) {
	t.Helper()
	if len(resp.Images) != 1 || resp.Images[0].MimeType != "image/png" {
		t.Fatalf("images = %+v, want one PNG", resp.Images)
	}
	if resp.Text != "Here is the image." {
		t.Fatalf("prose was not surfaced: %q", resp.Text)
	}
	if resp.Usage["completion_tokens"] != float64(4175) {
		t.Fatalf("usage not copied: %+v", resp.Usage)
	}
}

// checkChatWireFormat asserts the request body this route requires.
func checkChatWireFormat(t *testing.T, captured *capturedRequest) {
	t.Helper()
	if captured.Path != "/chat/completions" {
		t.Fatalf("path = %q, want /chat/completions", captured.Path)
	}
	// `modalities` is the switch without which the same model answers text only.
	modalities, ok := captured.Body["modalities"].([]any)
	if !ok || len(modalities) != 2 || modalities[0] != "image" {
		t.Fatalf("modalities = %v, want [image text]", captured.Body["modalities"])
	}
	if captured.Body["stream"] != false {
		t.Fatalf("stream = %v, want false (a partial image is not a deliverable)", captured.Body["stream"])
	}
	config, ok := captured.Body["image_config"].(map[string]any)
	if !ok {
		t.Fatalf("image_config missing: %+v", captured.Body)
	}
	if config["aspect_ratio"] != "3:2" || config["image_size"] != "2K" {
		t.Fatalf("image_config = %v, want aspect_ratio/image_size (not the /images names)", config)
	}
	if _, topLevel := captured.Body["aspect_ratio"]; topLevel {
		t.Fatal("aspect_ratio must travel inside image_config on this route")
	}
	// The prompt is a text part, as every multimodal chat host expects.
	messages, _ := captured.Body["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages = %v", captured.Body["messages"])
	}
}

func TestChatImagesProviderAcceptsBothImageShapes(t *testing.T) {
	tests := []struct {
		name       string
		imagesJSON string
	}{
		{"object url", `[{"type":"image_url","image_url":{"url":"` + dataURLOf(pngBytes) + `"}}]`},
		{"string url", `[{"type":"image_url","image_url":"` + dataURLOf(pngBytes) + `"}]`},
		{"bare url field", `[{"type":"image_url","url":"` + dataURLOf(pngBytes) + `"}]`},
		{"nested result", `[{"image_url":{"url":"` + dataURLOf(pngBytes) + `"},"type":"image_url"}]`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newCodecServer(t, http.StatusOK, chatBodyWith("", tc.imagesJSON, "stop"))
			resp, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if err != nil {
				t.Fatalf("Generate() error: %v", err)
			}
			if len(resp.Images) != 1 {
				t.Fatalf("images = %d, want 1", len(resp.Images))
			}
			if resp.Text != "" {
				t.Fatalf("null content must stay empty, got %q", resp.Text)
			}
		})
	}
}

func TestChatImagesProviderFinishAndErrorChannels(t *testing.T) {
	tests := []struct {
		name     string
		body     string
		wantKind schema.ImageErrorKind
		wantIn   string
	}{
		{
			name:     "content filter maps to no_image",
			body:     chatBodyWith("", `[]`, "content_filter"),
			wantKind: schema.ImageErrorNoImage,
			wantIn:   "finish_reason: content_filter",
		},
		{
			name:     "error finish maps to no_image",
			body:     chatBodyWith("", `null`, "error"),
			wantKind: schema.ImageErrorNoImage,
			wantIn:   "finish_reason: error",
		},
		{
			name:     "stop without an image maps to no_image",
			body:     chatBodyWith("no image for you", `[]`, "stop"),
			wantKind: schema.ImageErrorNoImage,
			wantIn:   "without an image",
		},
		{
			name:     "choice error channel wins",
			body:     `{"choices":[{"finish_reason":"stop","message":{},"error":{"message":"upstream blew up"}}]}`,
			wantKind: schema.ImageErrorServer,
			wantIn:   "upstream blew up",
		},
		{
			name:     "top-level error channel",
			body:     `{"error":{"message":"model unavailable"},"choices":[]}`,
			wantKind: schema.ImageErrorServer,
			wantIn:   "model unavailable",
		},
		{
			name:     "no choices",
			body:     `{"choices":[]}`,
			wantKind: schema.ImageErrorNoImage,
			wantIn:   "no choices",
		},
		{
			name:     "image without a url",
			body:     chatBodyWith("", `[{"type":"image_url"}]`, "stop"),
			wantKind: schema.ImageErrorServer,
			wantIn:   "carries no url",
		},
		{
			name:     "image url that is neither data nor http",
			body:     chatBodyWith("", `[{"image_url":{"url":"ftp://x/y.png"}}]`, "stop"),
			wantKind: schema.ImageErrorServer,
			wantIn:   "neither a data URL nor http(s)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newCodecServer(t, http.StatusOK, tc.body)
			_, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			imgErr := wantCodecError(t, err)
			if imgErr.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q (detail %q)", imgErr.Kind, tc.wantKind, imgErr.Detail)
			}
			if !strings.Contains(imgErr.Detail, tc.wantIn) {
				t.Fatalf("detail = %q, want it to contain %q", imgErr.Detail, tc.wantIn)
			}
		})
	}
}

func TestChatImagesProviderRejectsUnsupportedRequest(t *testing.T) {
	server, _ := newCodecServer(t, http.StatusOK, chatBodyWith("", `[]`, "stop"))

	// This route renders one image per call: N > 1 is refused before spending.
	_, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p", N: 2})
	imgErr := wantCodecError(t, err)
	if imgErr.Kind != schema.ImageErrorUnsupportedOption {
		t.Fatalf("kind = %q, want unsupported_option", imgErr.Kind)
	}

	// A native collision is refused rather than silently dropped.
	_, err = (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p", Native: map[string]any{"modalities": []string{"text"}}})
	imgErr = wantCodecError(t, err)
	if imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", imgErr.Kind)
	}
}

func TestChatImagesProviderInputImagePart(t *testing.T) {
	server, captured := newCodecServer(t, http.StatusOK,
		chatBodyWith("", `[{"image_url":{"url":"`+dataURLOf(pngBytes)+`"}}]`, "stop"))

	req := schema.ImageRequest{
		Model:  "m",
		Prompt: "edit this",
		Images: []schema.ImageAssetSpec{{Data: pngBytes, MimeType: "image/png"}},
	}
	if _, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server), req); err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	messages, _ := captured.Body["messages"].([]any)
	if len(messages) != 1 {
		t.Fatalf("messages = %v", captured.Body["messages"])
	}
	parts, _ := messages[0].(map[string]any)["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("content parts = %d, want text + image", len(parts))
	}
	if parts[0].(map[string]any)["type"] != "text" {
		t.Fatalf("first part = %v, want text", parts[0])
	}
	if parts[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("second part = %v, want image_url", parts[1])
	}
}
