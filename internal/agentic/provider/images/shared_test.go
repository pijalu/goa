// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// onePixelPNG is a decodable 1×1 PNG: real bytes, so the MIME sniff and the
// dimension read are exercised rather than stubbed.
const onePixelPNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg=="

func pngBytes(t *testing.T) []byte {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(onePixelPNG)
	if err != nil {
		t.Fatalf("fixture does not decode: %v", err)
	}
	return data
}

func TestPostJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/fail" {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
			return
		}
		if r.URL.Path == "/echo" {
			_, _ = w.Write(body)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	endpoint := ImageEndpoint{Provider: "p", BaseURL: server.URL, APIKey: "key"}
	body, err := PostJSON(context.Background(), endpoint, "/images", map[string]any{"prompt": "x"})
	if err != nil {
		t.Fatalf("PostJSON() error: %v", err)
	}
	if !strings.Contains(string(body), `"ok":true`) {
		t.Fatalf("body = %q", body)
	}

	_, err = PostJSON(context.Background(), endpoint, "/fail", map[string]any{})
	if err == nil {
		t.Fatal("expected an error for a 429")
	}
	if err.Kind != schema.ImageErrorRateLimit {
		t.Fatalf("kind = %q, want rate_limit", err.Kind)
	}
	// The Retry-After header must survive as a duration for the advice text.
	if err.RetryAfter != 7*time.Second {
		t.Fatalf("RetryAfter = %v, want 7s", err.RetryAfter)
	}
	if err.Detail != "slow down" {
		t.Fatalf("detail = %q, want the host message", err.Detail)
	}
}

func TestPostJSONNetworkFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := server.URL
	server.Close()

	_, err := PostJSON(context.Background(), ImageEndpoint{Provider: "p", BaseURL: deadURL}, "/x", map[string]any{})
	if err == nil {
		t.Fatal("expected a network error")
	}
	if err.Kind != schema.ImageErrorNetwork {
		t.Fatalf("kind = %q, want network", err.Kind)
	}
}

func TestApplyAuthPrecedence(t *testing.T) {
	tests := []struct {
		name     string
		endpoint ImageEndpoint
		want     string
	}{
		{"api key", ImageEndpoint{APIKey: "k"}, "Bearer k"},
		{"no credential", ImageEndpoint{}, ""},
		{"oauth header wins", ImageEndpoint{APIKey: "k", Headers: map[string]string{"Authorization": "Bearer oauth"}}, "Bearer oauth"},
		{"scheme is preserved", ImageEndpoint{Headers: map[string]string{"Authorization": "Basic abc"}}, "Basic abc"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "https://example.com", nil)
			if err != nil {
				t.Fatalf("building request: %v", err)
			}
			applyAuth(req, tc.endpoint)
			if got := req.Header.Get("Authorization"); got != tc.want {
				t.Fatalf("Authorization = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestParseRetryAfter(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"empty", "", 0},
		{"seconds", "12", 12 * time.Second},
		{"zero", "0", 0},
		{"negative", "-5", 0},
		{"junk", "soon", 0},
		{"future date", time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat), 30 * time.Second},
		{"past date", time.Now().Add(-time.Hour).UTC().Format(http.TimeFormat), 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := parseRetryAfter(tc.value)
			// A date-derived duration loses sub-second precision in the header.
			if tc.name == "future date" {
				if got < 25*time.Second || got > 31*time.Second {
					t.Fatalf("parseRetryAfter(%q) = %v, want ~30s", tc.value, got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("parseRetryAfter(%q) = %v, want %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestErrorMessageShapes(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"nested message", `{"error":{"message":"upstream said no"}}`, "upstream said no"},
		{"nested string", `{"error":"flat string"}`, "flat string"},
		{"nested detail", `{"error":{"detail":"detail text"}}`, "detail text"},
		{"top level message", `{"message":"top"}`, "top"},
		{"empty nested falls back", `{"error":{}}`, `{"error":{}}`},
		{"not json", `plain text failure`, "plain text failure"},
		{"empty", "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ErrorMessage([]byte(tc.body)); got != tc.want {
				t.Fatalf("ErrorMessage(%q) = %q, want %q", tc.body, got, tc.want)
			}
		})
	}
}

func TestDecodeBase64Image(t *testing.T) {
	data := pngBytes(t)

	asset, err := DecodeBase64Image("p", base64.StdEncoding.EncodeToString(data), "image/png")
	if err != nil {
		t.Fatalf("DecodeBase64Image() error: %v", err)
	}
	if asset.MimeType != "image/png" || asset.Width != 1 || asset.Height != 1 {
		t.Fatalf("asset = %+v, want a 1x1 png", asset)
	}

	// Line-wrapped base64 is common; the whitespace must not defeat the decode.
	wrapped := base64.StdEncoding.EncodeToString(data)
	wrapped = wrapped[:8] + "\n" + wrapped[8:]
	if _, err := DecodeBase64Image("p", wrapped, ""); err != nil {
		t.Fatalf("wrapped base64 must decode: %v", err)
	}

	// The declared type is never trusted over the bytes.
	asset, err = DecodeBase64Image("p", base64.StdEncoding.EncodeToString(data), "image/webp")
	if err != nil {
		t.Fatalf("DecodeBase64Image() error: %v", err)
	}
	if asset.MimeType != "image/png" {
		t.Fatalf("mime = %q, want the sniffed image/png", asset.MimeType)
	}
}

func TestDecodeBase64ImageFailures(t *testing.T) {
	tests := []struct {
		name     string
		payload  string
		wantKind schema.ImageErrorKind
	}{
		{"not base64", "!!!not-base64!!!", schema.ImageErrorServer},
		{"empty payload", "", schema.ImageErrorNoImage},
		{"valid base64 of non-image", base64.StdEncoding.EncodeToString([]byte("hello world")), schema.ImageErrorNoImage},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeBase64Image("p", tc.payload, "")
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q (detail %q)", err.Kind, tc.wantKind, err.Detail)
			}
		})
	}
}

func TestImageAssetFromBytesOversize(t *testing.T) {
	oversize := make([]byte, MaxOutputBytes+1)
	copy(oversize, []byte("\x89PNG\r\n\x1a\n"))
	_, err := ImageAssetFromBytes("p", oversize, "image/png")
	if err == nil {
		t.Fatal("expected an error for an oversize payload")
	}
	if err.Kind != schema.ImageErrorServer {
		t.Fatalf("kind = %q, want server", err.Kind)
	}
}

func TestDecodeDataURL(t *testing.T) {
	data := pngBytes(t)
	valid := "data:image/png;base64," + base64.StdEncoding.EncodeToString(data)

	asset, ok, err := DecodeDataURL("p", valid)
	if !ok || err != nil {
		t.Fatalf("DecodeDataURL(valid) = (%v, %v)", ok, err)
	}
	if asset.MimeType != "image/png" {
		t.Fatalf("mime = %q", asset.MimeType)
	}

	notDataURLs := []string{"https://example.com/x.png", "data:image/png,plain", "data:image/png;base64"}
	for _, value := range notDataURLs {
		if _, ok, err := DecodeDataURL("p", value); ok || err != nil {
			t.Fatalf("DecodeDataURL(%q) = (%v, %v), want (false, nil)", value, ok, err)
		}
	}
}

func TestFetchImageURL(t *testing.T) {
	data := pngBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(data)
		case "/missing":
			w.WriteHeader(http.StatusNotFound)
		case "/huge":
			w.Header().Set("Content-Length", "999999999")
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	endpoint := ImageEndpoint{Provider: "p", Client: server.Client()}
	asset, err := FetchImageURL(context.Background(), endpoint, server.URL+"/ok")
	if err != nil {
		t.Fatalf("FetchImageURL() error: %v", err)
	}
	if asset.MimeType != "image/png" {
		t.Fatalf("mime = %q", asset.MimeType)
	}

	for path, wantKind := range map[string]schema.ImageErrorKind{
		"/missing": schema.ImageErrorUnsupportedOption,
		"/huge":    schema.ImageErrorInvalidRequest,
		"/boom":    schema.ImageErrorServer,
	} {
		_, imgErr := FetchImageURL(context.Background(), endpoint, server.URL+path)
		if imgErr == nil {
			t.Fatalf("FetchImageURL(%s) must fail", path)
		}
		if imgErr.Kind != wantKind {
			t.Fatalf("%s kind = %q, want %q", path, imgErr.Kind, wantKind)
		}
	}
}

func TestSameImageFormat(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{"image/png", "image/png", true},
		{"image/jpg", "image/jpeg", true},
		{"IMAGE/PNG", "png", true},
		{"image/png", "image/webp", false},
		{"png", "webp", false},
	}
	for _, tc := range tests {
		if got := SameImageFormat(tc.a, tc.b); got != tc.want {
			t.Fatalf("SameImageFormat(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
	if got := MimeToFormat("image/jpeg"); got != "jpeg" {
		t.Fatalf("MimeToFormat(image/jpeg) = %q, want jpeg", got)
	}
}

func TestResolveReferences(t *testing.T) {
	data := pngBytes(t)
	dir := t.TempDir()
	path := dir + "/input.png"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}

	refs, err := ResolveReferences(ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{
		{URL: "https://example.com/a.png"},
		{Path: path},
		{Data: data, MimeType: "image/png"},
	})
	if err != nil {
		t.Fatalf("ResolveReferences() error: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("refs = %d, want 3", len(refs))
	}
	if refs[0] != "https://example.com/a.png" {
		t.Fatalf("http reference was rewritten: %q", refs[0])
	}
	for _, ref := range refs[1:] {
		if !strings.HasPrefix(ref, "data:image/png;base64,") {
			t.Fatalf("reference = %q, want a png data URL", ref)
		}
	}
}

func TestResolveReferencesFailures(t *testing.T) {
	tests := []struct {
		name   string
		spec   schema.ImageAssetSpec
		wantIn string
	}{
		{"unsupported scheme", schema.ImageAssetSpec{URL: "ftp://x/y.png"}, "unsupported URL scheme"},
		{"missing file", schema.ImageAssetSpec{Path: "/nonexistent/nope.png"}, "cannot be read"},
		{"no source", schema.ImageAssetSpec{MimeType: "image/png"}, "no path, URL or bytes"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ResolveReferences(ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{tc.spec})
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Kind != schema.ImageErrorInvalidRequest {
				t.Fatalf("kind = %q, want invalid_request", err.Kind)
			}
			if !strings.Contains(err.Detail, tc.wantIn) {
				t.Fatalf("detail = %q, want %q", err.Detail, tc.wantIn)
			}
		})
	}

	if refs, err := ResolveReferences(ImageEndpoint{Provider: "p"}, nil); refs != nil || err != nil {
		t.Fatalf("ResolveReferences(nil) = (%v, %v), want (nil, nil)", refs, err)
	}
}

func TestResolveReferencesOversizeInput(t *testing.T) {
	dir := t.TempDir()
	big := dir + "/big.png"
	file, err := os.Create(big)
	if err != nil {
		t.Fatalf("creating fixture: %v", err)
	}
	if err := file.Truncate(MaxInputBytes + 1); err != nil {
		t.Fatalf("sizing fixture: %v", err)
	}
	_ = file.Close()

	_, imgErr := ResolveReferences(ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{{Path: big}})
	if imgErr == nil {
		t.Fatal("an oversize input image must be refused before spending")
	}
	if !strings.Contains(imgErr.Detail, "over the") {
		t.Fatalf("detail = %q, want the cap named", imgErr.Detail)
	}
}

func TestMergeNative(t *testing.T) {
	body := map[string]any{"model": "m"}
	if err := MergeNative("p", body, nil, "model"); err != nil {
		t.Fatalf("MergeNative(nil) error: %v", err)
	}
	if err := MergeNative("p", body, map[string]any{"seed": 1, "quality": "high"}, "model"); err != nil {
		t.Fatalf("MergeNative() error: %v", err)
	}
	if body["seed"] != 1 || body["quality"] != "high" {
		t.Fatalf("native options not merged: %+v", body)
	}

	err := MergeNative("p", body, map[string]any{"model": "other"}, "model")
	if err == nil {
		t.Fatal("a reserved key must be refused")
	}
	if err.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", err.Kind)
	}
	if body["model"] != "m" {
		t.Fatalf("reserved field was overwritten: %v", body["model"])
	}
}

// TestPostJSONBodyMarshals guards the one thing that would silently send an empty
// request: a body that cannot be marshalled must fail before the round trip.
func TestPostJSONBodyMarshals(t *testing.T) {
	_, err := PostJSON(context.Background(), ImageEndpoint{Provider: "p", BaseURL: "http://127.0.0.1:1"},
		"/x", map[string]any{"bad": make(chan int)})
	if err == nil {
		t.Fatal("an unmarshallable body must fail")
	}
	if err.Kind != schema.ImageErrorInvalidRequest {
		t.Fatalf("kind = %q, want invalid_request", err.Kind)
	}
	var raw json.RawMessage
	if json.Unmarshal([]byte(`{}`), &raw) != nil {
		t.Fatal("sanity")
	}
}

func TestResolveInputs(t *testing.T) {
	data := pngBytes(t)
	dir := t.TempDir()
	path := dir + "/input.png"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer server.Close()

	inputs, err := ResolveInputs(context.Background(), ImageEndpoint{Provider: "p", BaseURL: server.URL},
		[]schema.ImageAssetSpec{
			{Path: path},
			{Data: data, MimeType: "image/jpeg"},
			{URL: "data:image/png;base64," + onePixelPNG},
			{URL: server.URL + "/a.png"},
		})
	if err != nil {
		t.Fatalf("ResolveInputs() error: %v", err)
	}
	if len(inputs) != 4 {
		t.Fatalf("inputs = %d, want 4", len(inputs))
	}
	for i, input := range inputs {
		if input.MimeType != "image/png" || input.Format() != "png" {
			t.Fatalf("input %d = %q/%q, want the sniffed png type", i, input.MimeType, input.Format())
		}
		if len(input.Data) == 0 {
			t.Fatalf("input %d carries no bytes", i)
		}
	}

	if none, err := ResolveInputs(context.Background(), ImageEndpoint{Provider: "p"}, nil); none != nil || err != nil {
		t.Fatalf("ResolveInputs(nil) = (%v, %v), want (nil, nil)", none, err)
	}
}

func TestResolveInputsFailures(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer server.Close()

	tests := []struct {
		name   string
		spec   schema.ImageAssetSpec
		kind   schema.ImageErrorKind
		wantIn string
	}{
		{"unsupported scheme", schema.ImageAssetSpec{URL: "ftp://x/y.png"}, schema.ImageErrorInvalidRequest, "unsupported URL scheme"},
		{"no source", schema.ImageAssetSpec{MimeType: "image/png"}, schema.ImageErrorInvalidRequest, "no path, URL or bytes"},
		{"not an image", schema.ImageAssetSpec{Data: []byte("plain text")}, schema.ImageErrorInvalidRequest, "not a recognisable image"},
		{"missing file", schema.ImageAssetSpec{Path: "/nonexistent/nope.png"}, schema.ImageErrorInvalidRequest, "cannot be read"},
		{"remote failure", schema.ImageAssetSpec{URL: server.URL + "/missing.png"}, schema.ImageErrorUnsupportedOption, "gone"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, imgErr := ResolveInputs(context.Background(), ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{tc.spec})
			if imgErr == nil {
				t.Fatal("expected an error")
			}
			if imgErr.Kind != tc.kind || !strings.Contains(imgErr.Detail, tc.wantIn) {
				t.Fatalf("error = %q/%q, want %q containing %q", imgErr.Kind, imgErr.Detail, tc.kind, tc.wantIn)
			}
		})
	}
}

func TestInputFromBytesOversize(t *testing.T) {
	_, imgErr := inputFromBytes("p", 0, make([]byte, MaxInputBytes+1), MaxInputBytes)
	if imgErr == nil || !strings.Contains(imgErr.Detail, "over the") {
		t.Fatalf("error = %v, want the byte cap named", imgErr)
	}
}

func TestWithoutKeys(t *testing.T) {
	native := map[string]any{"seed": 1, "quality": "high", "response_format": nil}
	trimmed := WithoutKeys(native, "response_format")
	if len(trimmed) != 2 || trimmed["seed"] != 1 || trimmed["quality"] != "high" {
		t.Fatalf("WithoutKeys = %+v", trimmed)
	}
	if len(native) != 3 {
		t.Fatalf("WithoutKeys mutated its input: %+v", native)
	}
	if WithoutKeys(nil, "x") != nil {
		t.Fatal("WithoutKeys(nil) must stay nil")
	}
}

func TestErrorCode(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"openai code", `{"error":{"message":"quota","type":"insufficient_quota","code":"insufficient_quota"}}`, "insufficient_quota"},
		{"anthropic type", `{"error":{"message":"nope","type":"invalid_request_error"}}`, "invalid_request_error"},
		{"google status", `{"error":{"code":400,"message":"bad","status":"INVALID_ARGUMENT"}}`, "INVALID_ARGUMENT"},
		{"top level code", `{"code":"key limit exceeded","message":"no"}`, "key limit exceeded"},
		{"error as string", `{"error":"payment_required"}`, "payment_required"},
		{"no code", `{"message":"no code here"}`, ""},
		{"not json", `not json at all`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ErrorCode([]byte(tc.body)); got != tc.want {
				t.Fatalf("ErrorCode = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHTTPErrorRecordsCode(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		code     string
		wantKind schema.ImageErrorKind
	}{
		{"quota code overrides 429 status default", 429, "insufficient_quota", schema.ImageErrorInsufficientQuota},
		{"quota code overrides 400 status default", 400, "insufficient_quota", schema.ImageErrorInsufficientQuota},
		{"non-quota code keeps 429 status default rate_limit", 429, "rate_limit_exceeded", schema.ImageErrorRateLimit},
		{"non-quota code keeps 400 status default invalid_request", 400, "invalid_request_error", schema.ImageErrorInvalidRequest},
		{"missing code keeps 429 status default rate_limit", 429, "", schema.ImageErrorRateLimit},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"error":{"code":%q,"message":"spent"}}`, tc.code)
			imgErr := httpError("p", tc.status, []byte(body))
			if imgErr.Code != tc.code {
				t.Fatalf("Code = %q, want %q recorded verbatim", imgErr.Code, tc.code)
			}
			if imgErr.Kind != tc.wantKind {
				t.Fatalf("kind = %q, want %q", imgErr.Kind, tc.wantKind)
			}
		})
	}
}

func TestApplyAuthSchemes(t *testing.T) {
	// AuthSchemeFor decides the header a configured image api authenticates with;
	// the credential must never ride in a URL, because URLs land in logs.
	cases := []struct {
		name       string
		endpoint   ImageEndpoint
		wantKey    string
		wantBearer string
	}{
		{
			name:       "google key header",
			endpoint:   ImageEndpoint{APIKey: "k", Auth: AuthSchemeFor(schema.ApiGoogleImages)},
			wantKey:    "k",
			wantBearer: "",
		},
		{
			name:       "imagen uses the same header",
			endpoint:   ImageEndpoint{APIKey: "k", Auth: AuthSchemeFor(schema.ApiGoogleImagen)},
			wantKey:    "k",
			wantBearer: "",
		},
		{
			name:       "openai defaults to bearer",
			endpoint:   ImageEndpoint{APIKey: "k", Auth: AuthSchemeFor(schema.ApiOpenAIImages)},
			wantBearer: "Bearer k",
		},
		{
			name:       "no credential",
			endpoint:   ImageEndpoint{},
			wantBearer: "",
		},
		{
			name:     "explicit none sends nothing",
			endpoint: ImageEndpoint{APIKey: "k", Auth: AuthNone},
		},
		{
			name:       "configured header wins over bearer",
			endpoint:   ImageEndpoint{APIKey: "k", Headers: map[string]string{"Authorization": "Bearer oauth"}},
			wantBearer: "Bearer oauth",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodPost, "http://x/y", nil)
			if err != nil {
				t.Fatalf("building request: %v", err)
			}
			applyAuth(req, tc.endpoint)
			if got := req.Header.Get("x-goog-api-key"); got != tc.wantKey {
				t.Fatalf("x-goog-api-key = %q, want %q", got, tc.wantKey)
			}
			if got := req.Header.Get("Authorization"); got != tc.wantBearer {
				t.Fatalf("Authorization = %q, want %q", got, tc.wantBearer)
			}
		})
	}
}
