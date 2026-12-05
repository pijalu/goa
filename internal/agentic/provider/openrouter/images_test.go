// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// pngBytes is the smallest decodable PNG (1×1, opaque black) used as the payload
// every fixture returns, so the MIME sniff and dimension read are exercised for
// real rather than mocked.
var pngBytes = mustDecodeBase64("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg==")

func mustDecodeBase64(value string) []byte {
	data, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		panic(err)
	}
	return data
}

// jpegBytes is the leading bytes of a JPEG; enough for a MIME sniff, which is all
// the contradiction check needs.
var jpegBytes = []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F'}

// capturedRequest records what the codec actually put on the wire.
type capturedRequest struct {
	Path        string
	ContentType string
	Auth        string
	Body        map[string]any
}

// newCodecServer answers every request with body (or status+body) and records the
// last request it saw.
func newCodecServer(t *testing.T, status int, body string) (*httptest.Server, *capturedRequest) {
	t.Helper()
	captured := &capturedRequest{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		captured.Path = r.URL.Path
		captured.ContentType = r.Header.Get("Content-Type")
		captured.Auth = r.Header.Get("Authorization")
		captured.Body = nil
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &captured.Body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, captured
}

// endpointFor builds an endpoint pointing at a test server.
func endpointFor(server *httptest.Server) images.ImageEndpoint {
	return images.ImageEndpoint{Provider: "openrouter", BaseURL: server.URL, APIKey: "sk-test"}
}

// b64Of encodes image bytes for a fixture body.
func b64Of(data []byte) string { return base64.StdEncoding.EncodeToString(data) }

func TestImagesProviderGenerate(t *testing.T) {
	body := `{"created":1748372400,
	  "data":[{"b64_json":"` + b64Of(pngBytes) + `","media_type":"image/png"}],
	  "usage":{"completion_tokens":4175,"total_tokens":4175,"cost":0.03}}`
	server, captured := newCodecServer(t, http.StatusOK, body)

	req := schema.ImageRequest{
		Model:        "google/gemini-2.5-flash-image",
		Prompt:       "a lighthouse at dusk",
		N:            2,
		Aspect:       "3:2",
		Resolution:   "1K",
		OutputFormat: "png",
		Background:   "opaque",
	}
	resp, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server), req)
	if err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	if len(resp.Images) != 1 {
		t.Fatalf("Generate() returned %d images, want 1", len(resp.Images))
	}
	image := resp.Images[0]
	if image.MimeType != "image/png" {
		t.Fatalf("mime = %q, want image/png", image.MimeType)
	}
	if image.Width != 1 || image.Height != 1 {
		t.Fatalf("dimensions = %dx%d, want 1x1", image.Width, image.Height)
	}
	if resp.Usage["cost"] != 0.03 {
		t.Fatalf("usage not copied: %+v", resp.Usage)
	}

	if captured.Path != "/images" {
		t.Fatalf("path = %q, want /images (not /images/generations)", captured.Path)
	}
	if captured.Auth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q", captured.Auth)
	}
	wantBody := map[string]any{
		"model":           "google/gemini-2.5-flash-image",
		"prompt":          "a lighthouse at dusk",
		"n":               float64(2),
		"aspect_ratio":    "3:2",
		"resolution":      "1K",
		"output_format":   "png",
		"background":      "opaque",
		"response_format": "b64_json",
	}
	for key, want := range wantBody {
		if got := captured.Body[key]; got != want {
			t.Fatalf("body[%q] = %v, want %v (body %+v)", key, got, want, captured.Body)
		}
	}
}

func TestImagesProviderOmitsDefaults(t *testing.T) {
	server, captured := newCodecServer(t, http.StatusOK,
		`{"data":[{"b64_json":"`+b64Of(pngBytes)+`"}]}`)

	if _, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p"}); err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	for _, key := range []string{"n", "aspect_ratio", "resolution", "size", "output_format", "background", "input_references"} {
		if _, present := captured.Body[key]; present {
			t.Fatalf("body must omit %q when the caller did not set it: %+v", key, captured.Body)
		}
	}
	if captured.Body["response_format"] != "b64_json" {
		t.Fatalf("response_format = %v, want b64_json (one round trip)", captured.Body["response_format"])
	}
}

func TestImagesProviderInputReferences(t *testing.T) {
	dir := t.TempDir()
	inputPath := dir + "/input.png"
	if err := os.WriteFile(inputPath, pngBytes, 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	server, captured := newCodecServer(t, http.StatusOK,
		`{"data":[{"b64_json":"`+b64Of(pngBytes)+`"}]}`)

	req := schema.ImageRequest{
		Model:  "m",
		Prompt: "make it blue",
		Images: []schema.ImageAssetSpec{
			{Path: inputPath},
			{URL: "https://example.com/ref.png"},
		},
	}
	if _, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server), req); err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	refs, ok := captured.Body["input_references"].([]any)
	if !ok || len(refs) != 2 {
		t.Fatalf("input_references = %v, want 2 entries", captured.Body["input_references"])
	}
	first, _ := refs[0].(string)
	if !strings.HasPrefix(first, "data:image/png;base64,") {
		t.Fatalf("first reference = %q, want a png data URL", first)
	}
	if refs[1] != "https://example.com/ref.png" {
		t.Fatalf("second reference = %v, want the http URL untouched", refs[1])
	}
}

func TestImagesProviderNativePassthrough(t *testing.T) {
	server, captured := newCodecServer(t, http.StatusOK,
		`{"data":[{"b64_json":"`+b64Of(pngBytes)+`"}]}`)

	req := schema.ImageRequest{Model: "m", Prompt: "p", Native: map[string]any{"seed": 7, "quality": "high"}}
	if _, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server), req); err != nil {
		t.Fatalf("Generate() error: %v", err)
	}
	if captured.Body["seed"] != float64(7) || captured.Body["quality"] != "high" {
		t.Fatalf("native options not passed through: %+v", captured.Body)
	}

	// A reserved key is refused rather than silently overridden.
	req.Native = map[string]any{"model": "other"}
	_, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server), req)
	imgErr := wantCodecError(t, err)
	if imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", imgErr.Kind)
	}
	if !strings.Contains(imgErr.Detail, "reserved") {
		t.Fatalf("detail = %q, want it to name the reserved field", imgErr.Detail)
	}
}

func TestImagesProviderMediaTypeContradiction(t *testing.T) {
	// The host declares PNG but sends JPEG bytes.
	body := `{"data":[{"b64_json":"` + b64Of(jpegBytes) + `","media_type":"image/png"}]}`
	server, _ := newCodecServer(t, http.StatusOK, body)

	_, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := wantCodecError(t, err)
	if imgErr.Kind != schema.ImageErrorServer {
		t.Fatalf("kind = %q, want server", imgErr.Kind)
	}
	if !strings.Contains(imgErr.Detail, "declared") {
		t.Fatalf("detail = %q, want it to report the contradiction", imgErr.Detail)
	}
}

func TestImagesProviderJpegSynonymAccepted(t *testing.T) {
	body := `{"data":[{"b64_json":"` + b64Of(jpegBytes) + `","media_type":"image/jpg"}]}`
	server, _ := newCodecServer(t, http.StatusOK, body)

	resp, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	if err != nil {
		t.Fatalf("image/jpg is a synonym for image/jpeg, not a contradiction: %v", err)
	}
	if resp.Images[0].MimeType != "image/jpeg" {
		t.Fatalf("mime = %q, want the sniffed image/jpeg", resp.Images[0].MimeType)
	}
}

func TestImagesProviderEmptyData(t *testing.T) {
	server, _ := newCodecServer(t, http.StatusOK, `{"data":[]}`)
	_, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := wantCodecError(t, err)
	if imgErr.Kind != schema.ImageErrorNoImage {
		t.Fatalf("kind = %q, want no_image", imgErr.Kind)
	}
}

func TestImagesProviderErrorClassification(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		retryAfter string
		body       string
		wantKind   schema.ImageErrorKind
		wantIn     string
	}{
		{
			name:     "spend cap is quota, not auth",
			status:   http.StatusForbidden,
			body:     `{"error":{"message":"Key limit exceeded (total limit) $0.00 of $0.00 used; does not reset.","code":403}}`,
			wantKind: schema.ImageErrorInsufficientQuota,
			wantIn:   "Key limit exceeded",
		},
		{
			name:     "403 without quota wording stays auth",
			status:   http.StatusForbidden,
			body:     `{"error":{"message":"forbidden"}}`,
			wantKind: schema.ImageErrorAuth,
			wantIn:   "forbidden",
		},
		{
			name:     "auth",
			status:   http.StatusUnauthorized,
			body:     `{"error":{"message":"No auth credentials found"}}`,
			wantKind: schema.ImageErrorAuth,
			wantIn:   "No auth credentials",
		},
		{
			name:       "rate limit keeps the hint",
			status:     http.StatusTooManyRequests,
			retryAfter: "12",
			body:       `{"error":{"message":"rate limited"}}`,
			wantKind:   schema.ImageErrorRateLimit,
			wantIn:     "rate limited",
		},
		{
			name:     "unknown model",
			status:   http.StatusNotFound,
			body:     `{"error":{"message":"No endpoints found for model"}}`,
			wantKind: schema.ImageErrorUnsupportedOption,
			wantIn:   "No endpoints found",
		},
		{
			name:     "server",
			status:   http.StatusBadGateway,
			body:     `{"error":{"message":"upstream down"}}`,
			wantKind: schema.ImageErrorServer,
			wantIn:   "upstream down",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.retryAfter != "" {
					w.Header().Set("Retry-After", tc.retryAfter)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			_, err := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			imgErr := wantCodecError(t, err)
			if imgErr.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q", imgErr.Kind, tc.wantKind)
			}
			if !strings.Contains(imgErr.Detail, tc.wantIn) {
				t.Fatalf("detail = %q, want it to contain %q", imgErr.Detail, tc.wantIn)
			}
			if tc.retryAfter != "" && imgErr.RetryAfter == 0 {
				t.Fatal("Retry-After was not parsed")
			}
		})
	}
}

// wantCodecError asserts err is a classified ImageError.
func wantCodecError(t *testing.T, err error) *schema.ImageError {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	imgErr, ok := schema.AsImageError(err)
	if !ok {
		t.Fatalf("error is not an ImageError: %T %v", err, err)
	}
	return imgErr
}
