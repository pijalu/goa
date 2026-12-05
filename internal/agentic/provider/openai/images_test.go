// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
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

// sent is one captured request: what the codec put on the wire.
type sent struct {
	path        string
	contentType string
	body        []byte
	form        *multipart.Form
}

// newServer answers every request with the given status and body, recording what
// arrived. It is the only network in these tests.
func newServer(t *testing.T, status int, response string) (*httptest.Server, *sent) {
	t.Helper()
	record := &sent{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record.path = r.URL.Path
		record.contentType = r.Header.Get("Content-Type")
		if mediaType, _, err := mime.ParseMediaType(record.contentType); err == nil && mediaType == "multipart/form-data" {
			if err := r.ParseMultipartForm(1 << 20); err == nil {
				record.form = r.MultipartForm
			}
		}
		record.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(server.Close)
	return server, record
}

// endpointFor builds the endpoint the tool layer would build for this server.
func endpointFor(server *httptest.Server, options map[string]string) images.ImageEndpoint {
	return images.ImageEndpoint{Provider: "openai", BaseURL: server.URL, APIKey: "k", Options: options}
}

func b64Response() map[string]any {
	return map[string]any{
		"created":       1,
		"output_format": "png",
		"size":          "1254x1254",
		"quality":       "low",
		"data":          []any{map[string]any{"b64_json": onePixelPNG, "revised_prompt": "a nicer prompt"}},
		"usage":         map[string]any{"input_tokens": 12, "output_tokens": 4160},
	}
}

func jsonBody(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("request body is not JSON: %v (%s)", err, raw)
	}
	return body
}

func TestGenerateBaseline(t *testing.T) {
	payload, err := json.Marshal(b64Response())
	if err != nil {
		t.Fatalf("fixture: %v", err)
	}
	server, record := newServer(t, http.StatusOK, string(payload))

	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model:  "gpt-image-1",
		Prompt: "a lighthouse at dusk",
	})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	assertBaselineRequest(t, record)
	assertBaselineResponse(t, resp)
}

// assertBaselineRequest pins the create-path body: a single image asks for no
// count, no size and no response_format, because gpt-image returns base64 anyway.
func assertBaselineRequest(t *testing.T, record *sent) {
	t.Helper()
	if record.path != "/images/generations" {
		t.Fatalf("path = %q, want /images/generations", record.path)
	}
	body := jsonBody(t, record.body)
	if body["model"] != "gpt-image-1" || body["prompt"] != "a lighthouse at dusk" {
		t.Fatalf("body = %+v", body)
	}
	for _, absent := range []string{"n", "size", "response_format"} {
		if _, ok := body[absent]; ok {
			t.Fatalf("%q must be omitted, body = %+v", absent, body)
		}
	}
}

// assertBaselineResponse pins the decode: bytes, sniffed type, dimensions, the
// host's revised prompt, its echo of the render settings and its usage block.
func assertBaselineResponse(t *testing.T, resp *schema.ImageResponse) {
	t.Helper()
	if len(resp.Images) != 1 || resp.Images[0].MimeType != "image/png" || len(resp.Images[0].Data) == 0 {
		t.Fatalf("images = %+v", resp.Images)
	}
	if resp.Images[0].Width != 1 || resp.Images[0].Height != 1 {
		t.Fatalf("dimensions = %dx%d, want 1x1", resp.Images[0].Width, resp.Images[0].Height)
	}
	if resp.Images[0].RevisedPrompt != "a nicer prompt" {
		t.Fatalf("revised prompt = %q", resp.Images[0].RevisedPrompt)
	}
	if resp.Rendered.Format != "png" || resp.Rendered.Size != "1254x1254" || resp.Rendered.Quality != "low" {
		t.Fatalf("rendered = %+v", resp.Rendered)
	}
	if resp.Usage["output_tokens"] != float64(4160) {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestResponseFormatFamilyRules(t *testing.T) {
	cases := []struct {
		name   string
		model  string
		native map[string]any
		want   any
		sent   bool
	}{
		{name: "dall-e asks for base64", model: "dall-e-3", want: "b64_json", sent: true},
		{name: "dall-e-2 asks for base64", model: "dall-e-2", want: "b64_json", sent: true},
		{name: "gateway model asks for base64", model: "bfl/flux-2-pro", want: "b64_json", sent: true},
		{name: "gpt-image-1 omits it", model: "gpt-image-1"},
		{name: "chatgpt-image omits it", model: "chatgpt-image-latest"},
		{name: "explicit null drops it", model: "dall-e-3", native: map[string]any{"response_format": nil}},
		{name: "explicit value wins", model: "dall-e-3", native: map[string]any{"response_format": "url"}, want: "url", sent: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(b64Response())
			server, record := newServer(t, http.StatusOK, string(payload))
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
				Model: tc.model, Prompt: "p", Native: tc.native,
			})
			if genErr != nil {
				t.Fatalf("Generate() error: %v", genErr)
			}
			body := jsonBody(t, record.body)
			got, ok := body["response_format"]
			if ok != tc.sent || got != tc.want {
				t.Fatalf("response_format = %v (present %v), want %v (present %v)", got, ok, tc.want, tc.sent)
			}
		})
	}
}

func TestSizeResolution(t *testing.T) {
	cases := []struct {
		name string
		req  schema.ImageRequest
		want any
	}{
		{
			name: "aspect and resolution lower to the family list",
			req:  schema.ImageRequest{Model: "gpt-image-1", Prompt: "p", Aspect: "3:2", Resolution: "1K"},
			want: "1536x1024",
		},
		{
			name: "free-size family computes a snapped size",
			req:  schema.ImageRequest{Model: "gpt-image-2", Prompt: "p", Aspect: "16:9", Resolution: "1K"},
			want: "1360x768",
		},
		{
			name: "explicit size passes through",
			req:  schema.ImageRequest{Model: "gpt-image-1", Prompt: "p", Size: "auto"},
			want: "auto",
		},
		{
			name: "no shape sends no size",
			req:  schema.ImageRequest{Model: "gpt-image-1", Prompt: "p"},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			payload, _ := json.Marshal(b64Response())
			server, record := newServer(t, http.StatusOK, string(payload))
			if _, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), tc.req); genErr != nil {
				t.Fatalf("Generate() error: %v", genErr)
			}
			if got := jsonBody(t, record.body)["size"]; got != tc.want {
				t.Fatalf("size = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestGenerateCountAndOptions(t *testing.T) {
	payload, _ := json.Marshal(b64Response())
	server, record := newServer(t, http.StatusOK, string(payload))
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model:        "gpt-image-1",
		Prompt:       "p",
		N:            3,
		OutputFormat: "webp",
		Background:   "transparent",
		Native:       map[string]any{"quality": "high", "output_compression": float64(80)},
	})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	body := jsonBody(t, record.body)
	if body["n"] != float64(3) {
		t.Fatalf("n = %v, want 3", body["n"])
	}
	if body["output_format"] != "webp" || body["background"] != "transparent" {
		t.Fatalf("body = %+v", body)
	}
	if body["quality"] != "high" || body["output_compression"] != float64(80) {
		t.Fatalf("native options not merged: %+v", body)
	}
}

func TestNativeCannotOverrideOwnedFields(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model: "gpt-image-1", Prompt: "p", Native: map[string]any{"prompt": "hijacked"},
	})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("error = %v, want invalid_request for a reserved option", imgErr)
	}
	if !strings.Contains(imgErr.Detail, "reserved") {
		t.Fatalf("detail = %q", imgErr.Detail)
	}
}

func TestMultipartEdit(t *testing.T) {
	dir := t.TempDir()
	first := dir + "/first.png"
	second := dir + "/second.png"
	data := pngBytes(t)
	for _, path := range []string{first, second} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("writing fixture: %v", err)
		}
	}
	payload, _ := json.Marshal(b64Response())
	server, record := newServer(t, http.StatusOK, string(payload))

	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model:  "gpt-image-1",
		Prompt: "make it blue",
		N:      2,
		Images: []schema.ImageAssetSpec{{Path: first}, {Path: second}},
		Native: map[string]any{"quality": "high", "mask": second},
	})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if len(resp.Images) != 1 {
		t.Fatalf("images = %d", len(resp.Images))
	}
	if record.path != "/images/edits" {
		t.Fatalf("path = %q, want /images/edits", record.path)
	}
	if !strings.HasPrefix(record.contentType, "multipart/form-data; boundary=") {
		t.Fatalf("content type = %q, want multipart", record.contentType)
	}
	assertMultipartEdit(t, record.form)
}

// assertMultipartEdit pins the multipart shape: scalar fields, one image[] part per
// input in caller order with a real extension, and the mask last.
func assertMultipartEdit(t *testing.T, form *multipart.Form) {
	t.Helper()
	if form == nil {
		t.Fatal("request body is not a multipart form")
	}
	want := map[string]string{
		"model":         "gpt-image-1",
		"prompt":        "make it blue",
		"n":             "2",
		"quality":       "high",
		"output_format": "",
	}
	for name, value := range want {
		got := firstValue(form.Value[name])
		if got != value {
			t.Fatalf("field %q = %q, want %q", name, got, value)
		}
	}
	if len(form.File["image[]"]) != 2 {
		t.Fatalf("image[] parts = %d, want 2", len(form.File["image[]"]))
	}
	for i, header := range form.File["image[]"] {
		if header.Filename != "image-"+string(rune('0'+i))+".png" {
			t.Fatalf("part %d filename = %q, want image-%d.png", i, header.Filename, i)
		}
		if header.Header.Get("Content-Type") != "image/png" {
			t.Fatalf("part %d content type = %q", i, header.Header.Get("Content-Type"))
		}
	}
	if len(form.File["mask"]) != 1 || form.File["mask"][0].Filename != "mask.png" {
		t.Fatalf("mask parts = %+v", form.File["mask"])
	}
}

func firstValue(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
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

func TestMaskWithoutInputIsRejected(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model: "gpt-image-1", Prompt: "p", Native: map[string]any{"mask": "/tmp/mask.png"},
	})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, "mask") {
		t.Fatalf("error = %v, want invalid_request naming the mask", imgErr)
	}
}

func TestMultipartReservedFieldRejected(t *testing.T) {
	data := pngBytes(t)
	server, _ := newServer(t, http.StatusOK, `{}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model:  "gpt-image-1",
		Prompt: "p",
		Images: []schema.ImageAssetSpec{{Data: data}},
		Native: map[string]any{"image[]": "smuggled"},
	})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("error = %v, want invalid_request", imgErr)
	}
}

func TestJSONEditMode(t *testing.T) {
	data := pngBytes(t)
	payload, _ := json.Marshal(b64Response())
	server, record := newServer(t, http.StatusOK, string(payload))

	_, genErr := (&ImagesProvider{}).Generate(context.Background(),
		endpointFor(server, map[string]string{optionImageInput: "json-edits"}), schema.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: "add a hat",
			Images: []schema.ImageAssetSpec{{Data: data}},
		})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if record.path != "/images/edits" {
		t.Fatalf("path = %q, want /images/edits", record.path)
	}
	body := jsonBody(t, record.body)
	entries, ok := body["images"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("images = %v", body["images"])
	}
	entry, _ := entries[0].(map[string]any)
	ref, _ := entry["image_url"].(string)
	if !strings.HasPrefix(ref, "data:image/png;base64,") {
		t.Fatalf("reference = %q, want a png data URL", ref)
	}
}

func TestReferencesMode(t *testing.T) {
	data := pngBytes(t)
	payload, _ := json.Marshal(b64Response())
	server, record := newServer(t, http.StatusOK, string(payload))

	_, genErr := (&ImagesProvider{}).Generate(context.Background(),
		endpointFor(server, map[string]string{optionImageInput: "references"}), schema.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: "restyle",
			Images: []schema.ImageAssetSpec{{Data: data}, {URL: "https://example.com/a.png"}},
		})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if record.path != "/images/generations" {
		t.Fatalf("path = %q, want /images/generations", record.path)
	}
	body := jsonBody(t, record.body)
	refs, ok := body["input_references"].([]any)
	if !ok || len(refs) != 2 {
		t.Fatalf("input_references = %v", body["input_references"])
	}
	first, _ := refs[0].(map[string]any)
	if first["type"] != "image_url" {
		t.Fatalf("reference = %+v, want a typed image_url", first)
	}
	second, _ := refs[1].(map[string]any)
	imageURL, _ := second["image_url"].(map[string]any)
	if imageURL["url"] != "https://example.com/a.png" {
		t.Fatalf("remote reference = %+v", second)
	}
}

func TestUnknownInputModeRejected(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(),
		endpointFor(server, map[string]string{optionImageInput: "telepathy"}), schema.ImageRequest{Model: "m", Prompt: "p"})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("error = %v, want invalid_request", imgErr)
	}
	if !strings.Contains(imgErr.Detail, "telepathy") {
		t.Fatalf("detail = %q, want the offending value named", imgErr.Detail)
	}
}

func TestGenerateErrors(t *testing.T) {
	cases := []errorCase{
		{
			name:   "unauthorized",
			status: http.StatusUnauthorized,
			body:   `{"error":{"message":"bad key","code":"invalid_api_key"}}`,
			want:   schema.ImageErrorAuth,
			code:   "invalid_api_key",
		},
		{
			name:   "rate limited",
			status: http.StatusTooManyRequests,
			body:   `{"error":{"message":"slow down","code":"rate_limit_exceeded"}}`,
			want:   schema.ImageErrorRateLimit,
			code:   "rate_limit_exceeded",
		},
		{
			name:   "spent balance is not a rate limit",
			status: http.StatusTooManyRequests,
			body:   `{"error":{"message":"You exceeded your current quota","type":"insufficient_quota","code":"insufficient_quota"}}`,
			want:   schema.ImageErrorInsufficientQuota,
			code:   "insufficient_quota",
		},
		{
			name:   "no such endpoint",
			status: http.StatusNotFound,
			body:   `{"error":{"message":"no image API here","code":"resource_not_found_error"}}`,
			want:   schema.ImageErrorUnsupportedOption,
			code:   "resource_not_found_error",
		},
		{
			name:   "content policy",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"rejected","code":"content_policy_violation"}}`,
			want:   schema.ImageErrorInvalidRequest,
			code:   "content_policy_violation",
		},
		{
			name:   "server fault",
			status: http.StatusInternalServerError,
			body:   `{"error":{"message":"boom"}}`,
			want:   schema.ImageErrorServer,
		},
		{
			name:   "empty data",
			status: http.StatusOK,
			body:   `{"data":[]}`,
			want:   schema.ImageErrorNoImage,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, tc.status, tc.body)
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
				schema.ImageRequest{Model: "gpt-image-1", Prompt: "p"})
			assertErrorCase(t, mustImageError(t, genErr), tc)
		})
	}
}

// assertErrorCase pins one classified failure: its kind, the host code it kept,
// the retry hint and the fact that the host's message survived classification.
func assertErrorCase(t *testing.T, imgErr *schema.ImageError, tc errorCase) {
	t.Helper()
	if imgErr.Kind != tc.want {
		t.Fatalf("kind = %q, want %q (%s)", imgErr.Kind, tc.want, imgErr.Detail)
	}
	if tc.code != "" && imgErr.Code != tc.code {
		t.Fatalf("code = %q, want %q", imgErr.Code, tc.code)
	}
	if tc.want == schema.ImageErrorRateLimit && imgErr.RetryAfter.Seconds() != 7 {
		t.Fatalf("retry after = %v, want 7s", imgErr.RetryAfter)
	}
	if tc.code != "" && imgErr.Detail == "" {
		t.Fatalf("host message lost: %v", imgErr)
	}
}

func TestDerivedSizeRejectionIsActionable(t *testing.T) {
	server, _ := newServer(t, http.StatusBadRequest, `{"error":{"message":"invalid size"}}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model: "gpt-image-2", Prompt: "p", Aspect: "16:9", Resolution: "1K",
	})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorUnsupportedOption || imgErr.Option != "size" {
		t.Fatalf("error = %q/%q, want unsupported_option on size", imgErr.Kind, imgErr.Option)
	}
	if !strings.Contains(imgErr.Detail, "1360x768") {
		t.Fatalf("detail = %q, want the derived size named", imgErr.Detail)
	}
}

func TestExplicitSizeRejectionStaysInvalid(t *testing.T) {
	server, _ := newServer(t, http.StatusBadRequest, `{"error":{"message":"invalid size"}}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model: "gpt-image-1", Prompt: "p", Size: "9999x9999",
	})
	if imgErr := mustImageError(t, genErr); imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("error = %v, want the caller's own size reported as invalid_request", imgErr)
	}
}

func TestURLPayloadIsFetched(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/img.png" {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes(t))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[{"url":"`+serverURL(r)+`/img.png","b64_json":null}]}`)
	}))
	defer server.Close()

	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "dall-e-3", Prompt: "p"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if len(resp.Images) != 1 || len(resp.Images[0].Data) == 0 || resp.Images[0].MimeType != "image/png" {
		t.Fatalf("images = %+v", resp.Images)
	}
}

// serverURL reconstructs the origin the test server is reachable at, so the
// handler can point at its own other route without hard-coding a port.
func serverURL(r *http.Request) string {
	return "http://" + r.Host
}

func TestBase64WinsOverURL(t *testing.T) {
	payload, _ := json.Marshal(map[string]any{
		"data": []any{map[string]any{"b64_json": onePixelPNG, "url": "http://127.0.0.1:1/should-not-be-fetched"}},
	})
	server, _ := newServer(t, http.StatusOK, string(payload))
	resp, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
		schema.ImageRequest{Model: "gpt-image-1", Prompt: "p"})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	if len(resp.Images) != 1 {
		t.Fatalf("images = %d", len(resp.Images))
	}
}

func TestDecodeFailures(t *testing.T) {
	cases := []struct {
		name string
		body string
		kind schema.ImageErrorKind
	}{
		{"not json", `nonsense`, schema.ImageErrorServer},
		{"entry without payload", `{"data":[{"b64_json":null,"url":null}]}`, schema.ImageErrorNoImage},
		{"payload is not an image", `{"data":[{"b64_json":"cGxhaW4gdGV4dA=="}]}`, schema.ImageErrorNoImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, _ := newServer(t, http.StatusOK, tc.body)
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil),
				schema.ImageRequest{Model: "gpt-image-1", Prompt: "p"})
			if imgErr := mustImageError(t, genErr); imgErr.Kind != tc.kind {
				t.Fatalf("error = %v, want %q", imgErr, tc.kind)
			}
		})
	}
}

func TestCapabilitiesMatchTheProtocol(t *testing.T) {
	caps := (&ImagesProvider{}).Capabilities()
	if (&ImagesProvider{}).API() != schema.ApiOpenAIImages {
		t.Fatalf("API() = %q", (&ImagesProvider{}).API())
	}
	if !caps.Edits || !caps.Multi || !caps.Size || !caps.Aspect || !caps.Background {
		t.Fatalf("capabilities = %+v", caps)
	}
	if len(caps.Formats) != 3 || !caps.SupportsFormat("png") || caps.SupportsFormat("gif") {
		t.Fatalf("formats = %v", caps.Formats)
	}
}

func TestRefineHelpers(t *testing.T) {
	quota := refineQuota(&schema.ImageError{Kind: schema.ImageErrorRateLimit, Code: "insufficient_quota"})
	if quota.Kind != schema.ImageErrorInsufficientQuota {
		t.Fatalf("kind = %q", quota.Kind)
	}
	untouched := refineQuota(&schema.ImageError{Kind: schema.ImageErrorRateLimit, Code: "rate_limit_exceeded"})
	if untouched.Kind != schema.ImageErrorRateLimit {
		t.Fatalf("kind = %q", untouched.Kind)
	}
	wire := &wireRequest{Size: "1024x1024", Derived: true}
	refined := refineSizeRejection(&schema.ImageError{Kind: schema.ImageErrorInvalidRequest, Detail: "bad"}, wire)
	if refined.Kind != schema.ImageErrorUnsupportedOption || !strings.Contains(refined.Detail, "1024x1024") {
		t.Fatalf("refined = %+v", refined)
	}
	if got := refineSizeRejection(&schema.ImageError{Kind: schema.ImageErrorServer}, wire); got.Kind != schema.ImageErrorServer {
		t.Fatalf("a server error must not be reclassified: %+v", got)
	}
}

// errorCase is one host failure to classify.
type errorCase struct {
	name   string
	status int
	body   string
	want   schema.ImageErrorKind
	code   string
}

func TestFormValue(t *testing.T) {
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{"string", "high", "high"},
		{"bool true", true, "true"},
		{"bool false", false, "false"},
		{"float trims the decimal", float64(2), "2"},
		{"float keeps precision", 1.5, "1.5"},
		{"int", 7, "7"},
		{"json number", json.Number("42"), "42"},
		{"object keeps its JSON spelling", map[string]any{"a": 1}, `{"a":1}`},
		{"nil is empty", nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := formValue(tc.value); got != tc.want {
				t.Fatalf("formValue(%v) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
	if got := formValue(func() {}); got == "" {
		t.Fatal("an unmarshallable value must still render something")
	}
}

func TestJSONEditWithMask(t *testing.T) {
	dir := t.TempDir()
	maskPath := dir + "/mask.png"
	if err := os.WriteFile(maskPath, pngBytes(t), 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	payload, _ := json.Marshal(b64Response())
	server, record := newServer(t, http.StatusOK, string(payload))
	_, genErr := (&ImagesProvider{}).Generate(context.Background(),
		endpointFor(server, map[string]string{optionImageInput: "json-edits"}), schema.ImageRequest{
			Model:  "gpt-image-1",
			Prompt: "add a hat",
			Images: []schema.ImageAssetSpec{{Data: pngBytes(t)}},
			Native: map[string]any{"mask": maskPath},
		})
	if genErr != nil {
		t.Fatalf("Generate() error: %v", genErr)
	}
	body := jsonBody(t, record.body)
	mask, ok := body["mask"].(map[string]any)
	if !ok {
		t.Fatalf("mask = %v, want a reference object", body["mask"])
	}
	ref, _ := mask["image_url"].(string)
	if !strings.HasPrefix(ref, "data:image/png;base64,") {
		t.Fatalf("mask reference = %q, want a png data URL", ref)
	}
}

func TestMaskMustBeAReference(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{}`)
	_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, nil), schema.ImageRequest{
		Model:  "gpt-image-1",
		Prompt: "p",
		Images: []schema.ImageAssetSpec{{Data: pngBytes(t)}},
		Native: map[string]any{"mask": float64(3)},
	})
	imgErr := mustImageError(t, genErr)
	if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, "mask") {
		t.Fatalf("error = %v, want invalid_request about the mask", imgErr)
	}
}

func TestUnmarshallableNativeFails(t *testing.T) {
	server, _ := newServer(t, http.StatusOK, `{}`)
	channel := make(chan int)
	for _, tt := range []struct {
		name   string
		images []schema.ImageAssetSpec
		mode   string
	}{
		{name: "create path"},
		{name: "json edits", images: []schema.ImageAssetSpec{{Data: pngBytes(t)}}, mode: "json-edits"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			options := map[string]string{}
			if tt.mode != "" {
				options[optionImageInput] = tt.mode
			}
			_, genErr := (&ImagesProvider{}).Generate(context.Background(), endpointFor(server, options), schema.ImageRequest{
				Model: "gpt-image-1", Prompt: "p", Images: tt.images, Native: map[string]any{"seed": channel},
			})
			imgErr := mustImageError(t, genErr)
			if imgErr.Kind != schema.ImageErrorInvalidRequest {
				t.Fatalf("error = %v, want invalid_request", imgErr)
			}
		})
	}
}

func TestWritePartReportsSinkFailure(t *testing.T) {
	form := multipart.NewWriter(failingWriter{})
	imgErr := writePart(form, "p", "image[]", "image-0", images.InputImage{Data: pngBytes(t), MimeType: "image/png"})
	if imgErr == nil || imgErr.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("error = %v, want invalid_request when the sink refuses the part", imgErr)
	}
}

// failingWriter is a sink that refuses every write, so the part encoder's error
// path is exercised without a broken filesystem.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("sink full") }
