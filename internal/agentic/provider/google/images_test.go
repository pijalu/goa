// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// onePixelPNG is a decodable 1×1 PNG: real bytes, so the sniff and the dimension
// read are exercised rather than stubbed.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg=="

func pngBytes(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(onePixelPNG)
	if err != nil {
		t.Fatalf("fixture does not decode: %v", err)
	}
	return data
}

// captured is one request as it reached the fake host.
type captured struct {
	path       string
	apiKey     string
	authHeader string
	body       map[string]any
}

// newServer answers every request with the given body, recording the path and the
// credential the codec chose.
func newServer(t *testing.T, status int, response string) (*httptest.Server, *captured) {
	t.Helper()
	record := &captured{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record.path = r.URL.Path
		record.apiKey = r.Header.Get("x-goog-api-key")
		record.authHeader = r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		record.body = map[string]any{}
		_ = json.Unmarshal(raw, &record.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)
	return server, record
}

// endpointFor builds the endpoint the tool layer would build for a Google api.
func endpointFor(server *httptest.Server, api schema.Api) images.ImageEndpoint {
	return images.ImageEndpoint{
		Provider: "google",
		BaseURL:  server.URL,
		APIKey:   "g-key",
		Auth:     images.AuthSchemeFor(api),
	}
}

func generateFixture() string {
	return `{"candidates":[{"content":{"parts":[
		{"text":"Here is your lighthouse."},
		{"inlineData":{"mimeType":"image/png","data":"` + onePixelPNG + `"}},
		{"inlineData":{"mimeType":"image/png","data":"` + onePixelPNG + `"}}
	]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1290,"totalTokenCount":1299}}`
}

func TestGenerateContent(t *testing.T) {
	server, record := newServer(t, http.StatusOK, generateFixture())

	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "gemini-3-pro-image", Prompt: "a lighthouse at dusk", Aspect: "16:9", Resolution: "2K"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if record.path != "/models/gemini-3-pro-image:generateContent" {
		t.Fatalf("path = %q", record.path)
	}
	if record.apiKey != "g-key" || record.authHeader != "" {
		t.Fatalf("auth = key %q / header %q, want x-goog-api-key only", record.apiKey, record.authHeader)
	}
	assertGenerateRequest(t, record.body)
	assertGenerateResponse(t, resp)
}

// assertGenerateRequest pins the request vocabulary: prompt and inputs as parts,
// modalities pinned to IMAGE, tiers in imageConfig.
func assertGenerateRequest(t *testing.T, body map[string]any) {
	t.Helper()
	contents, ok := body["contents"].([]any)
	if !ok || len(contents) != 1 {
		t.Fatalf("contents = %v", body["contents"])
	}
	turn, _ := contents[0].(map[string]any)
	if turn["role"] != "user" {
		t.Fatalf("role = %v", turn["role"])
	}
	parts, _ := turn["parts"].([]any)
	if len(parts) != 1 {
		t.Fatalf("parts = %v, want just the prompt", parts)
	}
	first, _ := parts[0].(map[string]any)
	if first["text"] != "a lighthouse at dusk" {
		t.Fatalf("prompt part = %+v", first)
	}
	config, ok := body["generationConfig"].(map[string]any)
	if !ok {
		t.Fatalf("generationConfig = %v", body["generationConfig"])
	}
	modalities, _ := config["responseModalities"].([]any)
	if len(modalities) != 1 || modalities[0] != "IMAGE" {
		t.Fatalf("responseModalities = %v", config["responseModalities"])
	}
	imageConfig, ok := config["imageConfig"].(map[string]any)
	if !ok || imageConfig["aspectRatio"] != "16:9" || imageConfig["imageSize"] != "2K" {
		t.Fatalf("imageConfig = %v", config["imageConfig"])
	}
}

// assertGenerateResponse pins the decode: both image parts, the prose, and usage.
func assertGenerateResponse(t *testing.T, resp *schema.ImageResponse) {
	t.Helper()
	if len(resp.Images) != 2 {
		t.Fatalf("images = %d, want 2", len(resp.Images))
	}
	for i, asset := range resp.Images {
		if asset.MimeType != "image/png" || len(asset.Data) == 0 || asset.Width != 1 || asset.Height != 1 {
			t.Fatalf("image %d = %+v", i, asset)
		}
	}
	if resp.Text != "Here is your lighthouse." {
		t.Fatalf("text = %q", resp.Text)
	}
	if resp.Usage["totalTokenCount"] != float64(1299) {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestGenerateContentHalfKTier(t *testing.T) {
	server, record := newServer(t, http.StatusOK, generateFixture())
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "gemini-3.1-flash-image", Prompt: "p", Resolution: "0.5K"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	config, _ := record.body["generationConfig"].(map[string]any)
	imageConfig, _ := config["imageConfig"].(map[string]any)
	if imageConfig["imageSize"] != "512" {
		t.Fatalf("imageSize = %v, want 512 for the 0.5K tier", imageConfig["imageSize"])
	}
	if _, ok := imageConfig["aspectRatio"]; ok {
		t.Fatalf("aspectRatio must be omitted when unset: %v", imageConfig)
	}
}

func TestGenerateContentRejectsUnsupportedOptions(t *testing.T) {
	cases := []struct {
		name   string
		req    schema.ImageRequest
		option string
	}{
		{"pixel size", schema.ImageRequest{Model: "m", Prompt: "p", Size: "1024x1024"}, "size"},
		{"several images", schema.ImageRequest{Model: "m", Prompt: "p", N: 2}, "n"},
		{"jpg output", schema.ImageRequest{Model: "m", Prompt: "p", OutputFormat: "gif"}, "output_format"},
		{"background", schema.ImageRequest{Model: "m", Prompt: "p", Background: "transparent"}, "background"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, generateFixture())
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages), tc.req)
			imgErr := mustImageError(t, genErr)
			if imgErr.Kind != schema.ImageErrorUnsupportedOption {
				t.Fatalf("kind = %q, want unsupported_option", imgErr.Kind)
			}
			if imgErr.Option != tc.option {
				t.Fatalf("option = %q, want %q", imgErr.Option, tc.option)
			}
		})
	}
}

func TestGenerateContentUsesNativeVerbatim(t *testing.T) {
	server, record := newServer(t, http.StatusOK, generateFixture())
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{
			Model:  "gemini-3-pro-image",
			Prompt: "p",
			Native: map[string]any{"thinkingConfig": map[string]any{"thinkingBudget": float64(0)}},
		})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if _, ok := record.body["thinkingConfig"]; !ok {
		t.Fatalf("native option did not reach the body: %+v", record.body)
	}
}

func TestGenerateContentWithInputImage(t *testing.T) {
	server, record := newServer(t, http.StatusOK, generateFixture())
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "gemini-3-pro-image", Prompt: "make it blue", Images: []schema.ImageAssetSpec{{Data: pngBytes(t)}}})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	contents, _ := record.body["contents"].([]any)
	turn, _ := contents[0].(map[string]any)
	parts, _ := turn["parts"].([]any)
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want prompt plus one inline image", len(parts))
	}
	imagePart, _ := parts[1].(map[string]any)
	inline, ok := imagePart["inlineData"].(map[string]any)
	if !ok || inline["mimeType"] != "image/png" || inline["data"] != onePixelPNG {
		t.Fatalf("inline image part = %+v", imagePart)
	}
}

func TestGenerateContentBlockedPrompt(t *testing.T) {
	server, _ := newServer(t, http.StatusOK,
		`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT","blockReasonMessage":"policy"},"candidates":[]}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorContentPolicy {
		t.Fatalf("kind = %q, want content_policy", imgErr.Kind)
	}
}

func TestGenerateContentFilteredCandidate(t *testing.T) {
	server, _ := newServer(t, http.StatusOK,
		`{"candidates":[{"content":{"parts":[{"text":"I can't help with that."}]},"finishReason":"SAFETY"}]}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorContentPolicy {
		t.Fatalf("kind = %q, want content_policy", imgErr.Kind)
	}
}

func TestGenerateContentNoImage(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"text only", `{"candidates":[{"content":{"parts":[{"text":"no image for you"}]},"finishReason":"STOP"}]}`},
		{"no candidates", `{"candidates":[]}`},
		{"no finish reason", `{"candidates":[{"content":{"parts":[]}}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, tc.body)
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorNoImage {
				t.Fatalf("kind = %q, want no_image", imgErr.Kind)
			}
		})
	}
}

func TestGenerateContentErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		want   schema.ImageErrorKind
	}{
		{"bad key", http.StatusForbidden, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"denied"}}`, schema.ImageErrorAuth},
		{"quota", http.StatusTooManyRequests, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`, schema.ImageErrorRateLimit},
		{"backend", http.StatusInternalServerError, `{"error":{"message":"boom"}}`, schema.ImageErrorServer},
		{"not json", http.StatusOK, `nonsense`, schema.ImageErrorServer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, tc.status, tc.body)
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != tc.want {
				t.Fatalf("kind = %q, want %q (%s)", imgErr.Kind, tc.want, imgErr.Detail)
			}
		})
	}
}

func TestImagenPredict(t *testing.T) {
	body := `{"predictions":[{"bytesBase64Encoded":"` + onePixelPNG + `","mimeType":"image/png"}]}`
	server, record := newServer(t, http.StatusOK, body)

	resp, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
		schema.ImageRequest{Model: "imagen-4.0-generate-001", Prompt: "a lighthouse", Aspect: "3:2", N: 2})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if record.path != "/models/imagen-4.0-generate-001:predict" {
		t.Fatalf("path = %q", record.path)
	}
	assertPredictRequest(t, record.body)
	if len(resp.Images) != 1 || resp.Images[0].MimeType != "image/png" {
		t.Fatalf("images = %+v", resp.Images)
	}
}

// assertPredictRequest pins the split: the prompt is the only instance field, the
// count and aspect ratio are parameters.
func assertPredictRequest(t *testing.T, body map[string]any) {
	t.Helper()
	instances, ok := body["instances"].([]any)
	if !ok || len(instances) != 1 {
		t.Fatalf("instances = %v", body["instances"])
	}
	instance, _ := instances[0].(map[string]any)
	if instance["prompt"] != "a lighthouse" || len(instance) != 1 {
		t.Fatalf("instance = %+v, want only the prompt", instance)
	}
	parameters, ok := body["parameters"].(map[string]any)
	if !ok {
		t.Fatalf("parameters = %v", body["parameters"])
	}
	if parameters["sampleCount"] != float64(2) || parameters["aspectRatio"] != "3:2" {
		t.Fatalf("parameters = %+v", parameters)
	}
}

func TestImagenOmitsEmptyParameters(t *testing.T) {
	server, record := newServer(t, http.StatusOK, `{"predictions":[{"bytesBase64Encoded":"`+onePixelPNG+`"}]}`)
	_, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
		schema.ImageRequest{Model: "imagen-4.0-generate-001", Prompt: "p"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if _, ok := record.body["parameters"]; ok {
		t.Fatalf("parameters must be omitted when nothing was set: %+v", record.body)
	}
}

func TestImagenEndpointModelIdIsVerbatim(t *testing.T) {
	server, record := newServer(t, http.StatusOK, `{"predictions":[]}`)
	_, _ = (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
		schema.ImageRequest{Model: "endpoints/12345", Prompt: "p"})
	if record.path != "/endpoints/12345:predict" {
		t.Fatalf("path = %q, want the Vertex endpoint form kept verbatim", record.path)
	}
}

func TestImagenRejections(t *testing.T) {
	cases := []struct {
		name   string
		req    schema.ImageRequest
		option string
	}{
		{"pixel size", schema.ImageRequest{Model: "m", Prompt: "p", Size: "1024x1024"}, "size"},
		{"resolution", schema.ImageRequest{Model: "m", Prompt: "p", Aspect: "1:1", Resolution: "2K"}, "resolution"},
		{"references", schema.ImageRequest{Model: "m", Prompt: "p", Images: []schema.ImageAssetSpec{{URL: "https://x/y.png"}}}, "images"},
		{"too many samples", schema.ImageRequest{Model: "m", Prompt: "p", N: 5}, "n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, `{"predictions":[]}`)
			_, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen), tc.req)
			imgErr := mustImageError(t, genErr)
			if imgErr.Kind != schema.ImageErrorUnsupportedOption {
				t.Fatalf("kind = %q, want unsupported_option (%s)", imgErr.Kind, imgErr.Detail)
			}
			if imgErr.Option != tc.option {
				t.Fatalf("option = %q, want %q", imgErr.Option, tc.option)
			}
		})
	}
}

func TestImagenNativeGoesToParameters(t *testing.T) {
	server, record := newServer(t, http.StatusOK, `{"predictions":[{"bytesBase64Encoded":"`+onePixelPNG+`"}]}`)
	_, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
		schema.ImageRequest{Model: "m", Prompt: "p", Native: map[string]any{"sampleImageSize": "2K"}})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	parameters, _ := record.body["parameters"].(map[string]any)
	if parameters["sampleImageSize"] != "2K" {
		t.Fatalf("parameters = %+v", parameters)
	}
	instances, _ := record.body["instances"].([]any)
	instance, _ := instances[0].(map[string]any)
	if _, leaked := instance["sampleImageSize"]; leaked {
		t.Fatalf("option leaked into the instance: %+v", instance)
	}
}

func TestImagenReservedNativeRejected(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{"predictions":[]}`)
	_, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
		schema.ImageRequest{Model: "m", Prompt: "p", Native: map[string]any{"sampleCount": float64(3)}})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", imgErr.Kind)
	}
}

func TestImagenFiltered(t *testing.T) {
	cases := []struct {
		name string
		body string
		want schema.ImageErrorKind
	}{
		{"per-prediction filter", `{"predictions":[{"raiFilteredReason":"safety"}]}`, schema.ImageErrorContentPolicy},
		{"top level filter", `{"predictions":[],"raiFilteredReason":"safety"}`, schema.ImageErrorContentPolicy},
		{"empty predictions", `{"predictions":[]}`, schema.ImageErrorNoImage},
		{"prediction without bytes", `{"predictions":[{"mimeType":"image/png"}]}`, schema.ImageErrorNoImage},
		{"not json", `nonsense`, schema.ImageErrorServer},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, tc.body)
			_, genErr := (&ImagenProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImagen),
				schema.ImageRequest{Model: "m", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != tc.want {
				t.Fatalf("kind = %q, want %q", imgErr.Kind, tc.want)
			}
		})
	}
}

func TestCapabilitiesMatchProtocols(t *testing.T) {
	imagesCaps := (&ImagesProvider{}).Capabilities()
	if (&ImagesProvider{}).API() != schema.ApiGoogleImages || (&ImagenProvider{}).API() != schema.ApiGoogleImagen {
		t.Fatalf("apis = %q / %q", (&ImagesProvider{}).API(), (&ImagenProvider{}).API())
	}
	if imagesCaps.Size || imagesCaps.Multi || !imagesCaps.Aspect || !imagesCaps.Edits {
		t.Fatalf("google-images capabilities = %+v", imagesCaps)
	}
	imagenCaps := (&ImagenProvider{}).Capabilities()
	if imagenCaps.Size || imagenCaps.Edits || !imagenCaps.Multi || imagenCaps.MaxN != 4 {
		t.Fatalf("google-imagen capabilities = %+v", imagenCaps)
	}
}

// mustImageError asserts the call failed with the typed image error the rest of
// the assertions read.
func mustImageError(t *testing.T, err error) *schema.ImageError {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error")
	}
	imgErr, ok := schema.AsImageError(err)
	if !ok {
		t.Fatalf("error = %v, want an *schema.ImageError", err)
	}
	return imgErr
}

func TestGenerateContentJoinsProse(t *testing.T) {
	body := `{"candidates":[{"content":{"parts":[{"text":"first"},{"text":"second"},` +
		`{"inlineData":{"mimeType":"image/png","data":"` + onePixelPNG + `"}}]},"finishReason":"STOP"}]}`
	server, _ := newServer(t, http.StatusOK, body)
	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if resp.Text != "first\nsecond" {
		t.Fatalf("text = %q, want the two prose parts joined", resp.Text)
	}
}

func TestBlockedPromptWithoutMessage(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{"promptFeedback":{"blockReason":"SAFETY"},"candidates":[]}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorContentPolicy || !strings.Contains(imgErr.Detail, "SAFETY") {
		t.Fatalf("error = %v, want content_policy naming the reason", imgErr)
	}
}

// TestGenerateContentFailsOnUnreadableInput covers the input-materialising failure:
// a path this side cannot read must fail before the request is sent, because the
// alternative is paying for a render that silently dropped the reference image.
func TestGenerateContentFailsOnUnreadableInput(t *testing.T) {
	server, record := newServer(t, http.StatusOK, generateFixture())
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p", Images: []schema.ImageAssetSpec{{Path: "/nonexistent/ref.png"}}})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("Kind = %v, want invalid_request for an unreadable input path", imgErr.Kind)
	}
	if record.body != nil {
		t.Fatal("the host received a body, want the failure before the request")
	}
}

// TestGenerateContentFailsOnEmptyInputSpec covers the spec that names no source at
// all: there are no bytes to send and no way to guess them.
func TestGenerateContentFailsOnEmptyInputSpec(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, generateFixture())
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, schema.ApiGoogleImages),
		schema.ImageRequest{Model: "m", Prompt: "p", Images: []schema.ImageAssetSpec{{}}})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, "no path, URL or bytes") {
		t.Fatalf("error = %v, want invalid_request naming the empty spec", imgErr)
	}
}
