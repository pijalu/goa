// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestParamSpecAccepts(t *testing.T) {
	tests := []struct {
		name  string
		spec  ParamSpec
		value string
		want  bool
	}{
		{"enum hit", EnumParam("1K", "2K", "4K"), "2K", true},
		{"enum miss", EnumParam("1K", "2K", "4K"), "3K", false},
		{"enum wrong case", EnumParam("png", "jpeg"), "PNG", false},
		{"enum empty value", EnumParam("1:1", "16:9"), "", false},
		{"enum no values", ParamSpec{Kind: ParamEnum}, "anything", false},
		{"range inside", RangeParam(1, 4), "3", true},
		{"range lower bound", RangeParam(1, 4), "1", true},
		{"range upper bound", RangeParam(1, 4), "4", true},
		{"range below", RangeParam(1, 4), "0", false},
		{"range above", RangeParam(1, 4), "5", false},
		{"range not a number", RangeParam(1, 4), "many", false},
		{"range open top", ParamSpec{Kind: ParamRange, Min: 2}, "99", true},
		{"range open bottom", ParamSpec{Kind: ParamRange, Max: 2}, "1", true},
		{"range open bottom rejects high", ParamSpec{Kind: ParamRange, Max: 2}, "3", false},
		{"bool true", BoolParam(), "true", true},
		{"bool false", BoolParam(), "false", true},
		{"bool upper", BoolParam(), "TRUE", true},
		{"bool numeric", BoolParam(), "1", true},
		{"bool padded", BoolParam(), " yes ", true},
		{"bool nonsense", BoolParam(), "maybe", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.spec.Accepts(tc.value); got != tc.want {
				t.Fatalf("Accepts(%q) = %v, want %v (domain %q)", tc.value, got, tc.want, tc.spec.Domain())
			}
		})
	}
}

func TestParamSpecDomain(t *testing.T) {
	tests := []struct {
		name string
		spec ParamSpec
		want string
	}{
		{"enum", EnumParam("1K", "2K", "4K"), "one of {1K, 2K, 4K}"},
		{"enum single", EnumParam("auto"), "one of {auto}"},
		{"enum empty", ParamSpec{Kind: ParamEnum}, "no accepted values"},
		{"range closed", RangeParam(1, 4), "1–4"},
		{"range open top", ParamSpec{Kind: ParamRange, Min: 2}, "≥2"},
		{"range open bottom", ParamSpec{Kind: ParamRange, Max: 8}, "≤8"},
		{"range unbounded", ParamSpec{Kind: ParamRange}, "any integer"},
		{"bool", BoolParam(), "true/false"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.spec.Domain(); got != tc.want {
				t.Fatalf("Domain() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestImageCapabilitiesParamLookup(t *testing.T) {
	caps := ImageCapabilities{
		Formats: []string{"png", "jpeg"},
		Params: map[string]ParamSpec{
			"n":            RangeParam(1, 4),
			"aspect_ratio": EnumParam("1:1", "16:9"),
		},
	}

	if !caps.HasParam("n") {
		t.Fatal("HasParam(n) = false, want true")
	}
	if caps.HasParam("resolution") {
		t.Fatal("HasParam(resolution) = true, want false (absent descriptor means unsupported)")
	}
	spec, ok := caps.Param("aspect_ratio")
	if !ok {
		t.Fatal("Param(aspect_ratio) not found")
	}
	if !spec.Accepts("16:9") {
		t.Fatalf("aspect_ratio descriptor should accept 16:9, domain %q", spec.Domain())
	}

	// A nil descriptor means unknown, and unknown fails closed.
	var unknown ImageCapabilities
	if unknown.HasParam("n") {
		t.Fatal("nil Params must report no known parameter")
	}

	formatTests := []struct {
		format string
		want   bool
	}{
		{"", true},
		{"png", true},
		{"PNG", true},
		{"jpeg", true},
		{"webp", false},
	}
	for _, tc := range formatTests {
		if got := caps.SupportsFormat(tc.format); got != tc.want {
			t.Fatalf("SupportsFormat(%q) = %v, want %v", tc.format, got, tc.want)
		}
	}

	var noFormats ImageCapabilities
	if noFormats.SupportsFormat("png") {
		t.Fatal("empty Formats must reject an explicit format")
	}
}

// TestParamSupportQueries pins the generic presence/value questions the schema
// asks when narrowing options to what a model publishes.
func TestParamSupportQueries(t *testing.T) {
	caps := ImageCapabilities{Params: map[string]ParamSpec{
		"n":            RangeParam(1, 4),
		"aspect_ratio": EnumParam("1:1", "16:9"),
		"empty":        EnumParam(),
		"inverted":     ParamSpec{Kind: ParamRange, Min: 5, Max: 2},
	}}
	if !caps.ParamSupports("n") || !caps.ParamSupports("aspect_ratio") {
		t.Fatal("published parameters must report support")
	}
	if caps.ParamSupports("resolution") {
		t.Fatal("absent parameter must report no support")
	}
	if caps.ParamSupports("empty") || caps.ParamSupports("inverted") {
		t.Fatal("a descriptor with no admissible value must report no support")
	}
	if !caps.ParamAccepts("aspect_ratio", "16:9") || caps.ParamAccepts("aspect_ratio", "7:3") {
		t.Fatal("ParamAccepts must follow the published enum")
	}

	var unknown ImageCapabilities
	if !unknown.ParamSupports("anything") || !unknown.ParamAccepts("anything", "value") {
		t.Fatal("nil Params is unknown and accepts everything")
	}
}

func TestImageRequestCount(t *testing.T) {
	tests := []struct {
		n    int
		want int
	}{
		{0, 1},
		{1, 1},
		{2, 2},
		{-3, 1},
	}
	for _, tc := range tests {
		req := ImageRequest{N: tc.n}
		if got := req.Count(); got != tc.want {
			t.Fatalf("Count() with N=%d = %d, want %d", tc.n, got, tc.want)
		}
	}
}

func TestImageRequestHasEdits(t *testing.T) {
	if (ImageRequest{}).HasEdits() {
		t.Fatal("empty request must report no edits")
	}
	if !(ImageRequest{Images: []ImageAssetSpec{{Path: "/tmp/a.png"}}}).HasEdits() {
		t.Fatal("request with an input image must report edits")
	}
	if !(ImageAssetSpec{URL: "https://x/y.png"}).Empty() == false {
		t.Fatal("URL spec must not report empty")
	}
}

func TestImageAssetSpecEmpty(t *testing.T) {
	tests := []struct {
		name string
		spec ImageAssetSpec
		want bool
	}{
		{"nothing", ImageAssetSpec{}, true},
		{"path", ImageAssetSpec{Path: "/tmp/a.png"}, false},
		{"url", ImageAssetSpec{URL: "data:image/png;base64,AA"}, false},
		{"data", ImageAssetSpec{Data: []byte{1}}, false},
		{"mime only", ImageAssetSpec{MimeType: "image/png"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.spec.Empty(); got != tc.want {
				t.Fatalf("Empty() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestKindForStatus(t *testing.T) {
	tests := []struct {
		status int
		want   ImageErrorKind
	}{
		{0, ImageErrorNetwork},
		{400, ImageErrorInvalidRequest},
		{401, ImageErrorAuth},
		{402, ImageErrorInsufficientQuota},
		{403, ImageErrorAuth},
		{404, ImageErrorUnsupportedOption},
		{408, ImageErrorNetwork},
		{413, ImageErrorInvalidRequest},
		{429, ImageErrorRateLimit},
		{500, ImageErrorServer},
		{503, ImageErrorServer},
		// A 2xx never reaches classification, but the default must still be a
		// coherent kind rather than the zero value.
		{200, ImageErrorServer},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			if got := KindForStatus(tc.status); got != tc.want {
				t.Fatalf("KindForStatus(%d) = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

// TestKindForCode pins the one place where the host's code outranks the status. A
// 400 is the status of most failures in this API, so without the code a refused
// prompt would be reported as a malformed request and get "fix the argument"
// advice for something the caller can only reword.
func TestKindForCode(t *testing.T) {
	tests := []struct {
		status int
		code   string
		want   ImageErrorKind
	}{
		{400, "content_policy_violation", ImageErrorContentPolicy},
		{400, "moderation_blocked", ImageErrorContentPolicy},
		{400, "SAFETY", ImageErrorContentPolicy},
		{400, "  content_filter  ", ImageErrorContentPolicy},
		{400, "invalid_value", ImageErrorInvalidRequest},
		{401, "content_policy_violation", ImageErrorContentPolicy},
		{429, "", ImageErrorRateLimit},
		{500, "boom", ImageErrorServer},
	}
	for _, tc := range tests {
		t.Run(tc.code, func(t *testing.T) {
			if got := KindForCode(tc.status, tc.code); got != tc.want {
				t.Fatalf("KindForCode(%d, %q) = %q, want %q", tc.status, tc.code, got, tc.want)
			}
		})
	}
}

func TestImageErrorKindRetryable(t *testing.T) {
	tests := []struct {
		kind ImageErrorKind
		want bool
	}{
		{ImageErrorAuth, false},
		{ImageErrorRateLimit, true},
		{ImageErrorContentPolicy, false},
		{ImageErrorInvalidRequest, false},
		{ImageErrorUnsupportedOption, false},
		{ImageErrorInsufficientQuota, false},
		{ImageErrorServer, true},
		{ImageErrorNetwork, true},
		{ImageErrorNoImage, false},
	}
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.Retryable(); got != tc.want {
				t.Fatalf("%q.Retryable() = %v, want %v", tc.kind, got, tc.want)
			}
		})
	}
}

// TestImageErrorKindFallbackEligible pins which refusals may be handed to
// another model: only those where the host refused before any billable work.
// A server/network/no-image failure may already have been served, so another
// model would bill the same image twice; a prompt or option problem would be
// refused elsewhere too.
func TestImageErrorKindFallbackEligible(t *testing.T) {
	tests := []struct {
		kind ImageErrorKind
		want bool
	}{
		{ImageErrorAuth, true},
		{ImageErrorRateLimit, true},
		{ImageErrorInsufficientQuota, true},
		{ImageErrorContentPolicy, false},
		{ImageErrorInvalidRequest, false},
		{ImageErrorUnsupportedOption, false},
		{ImageErrorServer, false},
		{ImageErrorNetwork, false},
		{ImageErrorNoImage, false},
	}
	for _, tc := range tests {
		t.Run(string(tc.kind), func(t *testing.T) {
			if got := tc.kind.FallbackEligible(); got != tc.want {
				t.Fatalf("%q.FallbackEligible() = %v, want %v", tc.kind, got, tc.want)
			}
		})
	}
}

func TestImageErrorMessageAndAdvice(t *testing.T) {
	cause := errors.New("Key limit exceeded (total limit)")
	cases := []adviceCase{
		{
			name:       "auth",
			err:        &ImageError{Kind: ImageErrorAuth, Provider: "openai", Status: 401, Detail: "invalid api key"},
			wantMsg:    []string{"via openai", "HTTP 401", "auth", "invalid api key"},
			wantAdvice: []string{"openai", "rejected the credential", "api_key", "generate_image"},
		},
		{
			name:       "rate limit with hint",
			err:        &ImageError{Kind: ImageErrorRateLimit, Provider: "openrouter", Status: 429, RetryAfter: 12 * time.Second},
			wantMsg:    []string{"rate_limit", "HTTP 429"},
			wantAdvice: []string{"Rate limited by openrouter", "retry after 12s", "generate_image"},
		},
		{
			name:       "rate limit no hint",
			err:        &ImageError{Kind: ImageErrorRateLimit, Provider: "openrouter"},
			wantMsg:    []string{"rate_limit"},
			wantAdvice: []string{"Wait, then call generate_image again"},
		},
		{
			name:       "content policy",
			err:        &ImageError{Kind: ImageErrorContentPolicy, Provider: "openai", Status: 400, Detail: "moderation_blocked"},
			wantMsg:    []string{"content_policy", "moderation_blocked"},
			wantAdvice: []string{"content policy", "retry once with a reworded prompt"},
		},
		{
			name:       "unsupported option with domain",
			err:        &ImageError{Kind: ImageErrorUnsupportedOption, Provider: "google", Option: "size", Accepted: "one of {1:1, 16:9}"},
			wantMsg:    []string{`option "size" is not supported`, "accepted: one of {1:1, 16:9}"},
			wantAdvice: []string{`does not accept "size"`, "one of {1:1, 16:9}"},
		},
		{
			name:       "unsupported option without domain",
			err:        &ImageError{Kind: ImageErrorUnsupportedOption, Provider: "openrouter", Option: "seed"},
			wantMsg:    []string{`option "seed" is not supported`},
			wantAdvice: []string{`does not accept "seed"`, "Drop it"},
		},
		{
			name:       "unsupported option bare",
			err:        &ImageError{Kind: ImageErrorUnsupportedOption, Provider: "kimi-code", Status: 404},
			wantMsg:    []string{"unsupported_option", "HTTP 404"},
			wantAdvice: []string{"serves no image API at this endpoint", "tools.image_generation"},
		},
		{
			name:       "insufficient quota",
			err:        &ImageError{Kind: ImageErrorInsufficientQuota, Provider: "openrouter", Status: 403, Err: cause},
			wantMsg:    []string{"insufficient_quota", "Key limit exceeded"},
			wantAdvice: []string{"spend limit", "generate_image"},
		},
		{
			name:       "invalid request",
			err:        &ImageError{Kind: ImageErrorInvalidRequest, Provider: "openai", Status: 400, Detail: "bad size"},
			wantMsg:    []string{"invalid_request", "bad size"},
			wantAdvice: []string{"Correct the request"},
		},
		{
			name:       "no image",
			err:        &ImageError{Kind: ImageErrorNoImage, Provider: "openrouter", Detail: "finish_reason: content_filter"},
			wantMsg:    []string{"no_image", "finish_reason"},
			wantAdvice: []string{"returned no image", "different model"},
		},
		{
			name:       "network",
			err:        &ImageError{Kind: ImageErrorNetwork, Provider: "openai", Detail: "dial tcp: timeout"},
			wantMsg:    []string{"network", "dial tcp"},
			wantAdvice: []string{"could not be reached", "may or may not have been billed"},
		},
		{
			name:       "server",
			err:        &ImageError{Kind: ImageErrorServer, Provider: "openai", Status: 500},
			wantMsg:    []string{"server", "HTTP 500"},
			wantAdvice: []string{"failed while generating", "may or may not have been billed"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantContains(t, "Error()", tc.err.Error(), tc.wantMsg)
			advice := tc.err.Advice("generate_image")
			if advice == "" {
				t.Fatal("Advice() must never be empty: every kind needs a next action")
			}
			wantContains(t, "Advice()", advice, tc.wantAdvice)
		})
	}
}

// adviceCase is one entry of the taxonomy message/advice table.
type adviceCase struct {
	name       string
	err        *ImageError
	wantMsg    []string
	wantAdvice []string
}

// wantContains asserts every fragment appears in got.
func wantContains(t *testing.T, what, got string, want []string) {
	t.Helper()
	for _, fragment := range want {
		if !strings.Contains(got, fragment) {
			t.Fatalf("%s = %q, missing %q", what, got, fragment)
		}
	}
}

func TestImageErrorAdviceDefaultToolName(t *testing.T) {
	err := &ImageError{Kind: ImageErrorAuth, Provider: "openai"}
	if advice := err.Advice(""); !strings.Contains(advice, "the image tool") {
		t.Fatalf("Advice(\"\") = %q, want the generic tool name", advice)
	}
}

// TestImageErrorEveryKindHasAdvice pins the invariant the taxonomy exists for:
// no failure can reach the model without a next action.
func TestImageErrorEveryKindHasAdvice(t *testing.T) {
	kinds := []ImageErrorKind{
		ImageErrorAuth,
		ImageErrorRateLimit,
		ImageErrorContentPolicy,
		ImageErrorInvalidRequest,
		ImageErrorUnsupportedOption,
		ImageErrorInsufficientQuota,
		ImageErrorServer,
		ImageErrorNetwork,
		ImageErrorNoImage,
	}
	for _, kind := range kinds {
		err := &ImageError{Kind: kind, Provider: "p"}
		if advice := err.Advice("generate_image"); advice == "" {
			t.Fatalf("kind %q has no advice", kind)
		}
		if msg := err.Error(); msg == "" {
			t.Fatalf("kind %q has no message", kind)
		}
	}
}

func TestImageErrorUnwrap(t *testing.T) {
	cause := errors.New("boom")
	err := NewImageError(ImageErrorServer, "openai", cause)
	err.Status = 502
	if !errors.Is(err, cause) {
		t.Fatal("errors.Is must see the wrapped cause")
	}
	if err.Detail != "boom" {
		t.Fatalf("NewImageError Detail = %q, want the cause text", err.Detail)
	}
	got, ok := AsImageError(fmt.Errorf("wrapper: %w", err))
	if !ok {
		t.Fatal("AsImageError must find a wrapped ImageError")
	}
	if got.Status != 502 {
		t.Fatalf("AsImageError status = %d, want 502", got.Status)
	}
	if _, ok := AsImageError(errors.New("plain")); ok {
		t.Fatal("AsImageError must not classify a plain error")
	}
	if _, ok := AsImageError(nil); ok {
		t.Fatal("AsImageError(nil) must report false")
	}
}

func TestImageModelRefString(t *testing.T) {
	tests := []struct {
		name string
		ref  ImageModelRef
		want string
	}{
		{
			name: "with provider",
			ref:  ImageModelRef{Provider: "openrouter", Model: "google/gemini-3-pro-image", API: ApiOpenRouterChatImages},
			want: "openrouter/google/gemini-3-pro-image [openrouter-chat-images]",
		},
		{
			name: "model only",
			ref:  ImageModelRef{Model: "gpt-image-1", API: ApiOpenAIImages},
			want: "gpt-image-1 [openai-images]",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.ref.String(); got != tc.want {
				t.Fatalf("String() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSortedParamKeys(t *testing.T) {
	params := map[string]ParamSpec{
		"n":            RangeParam(1, 4),
		"aspect_ratio": EnumParam("1:1"),
		"size":         EnumParam("1024x1024"),
	}
	got := SortedParamKeys(params)
	want := []string{"aspect_ratio", "n", "size"}
	if len(got) != len(want) {
		t.Fatalf("SortedParamKeys returned %d keys, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SortedParamKeys[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if keys := SortedParamKeys(nil); len(keys) != 0 {
		t.Fatalf("SortedParamKeys(nil) = %v, want empty", keys)
	}
}

func TestImageProtocolAPIConstants(t *testing.T) {
	// The wire strings are part of the config contract (§5): users write them in
	// `api:`. Pin them so a rename cannot silently invalidate configs.
	tests := []struct {
		api  Api
		want string
	}{
		{ApiOpenAIImages, "openai-images"},
		{ApiGoogleImages, "google-images"},
		{ApiGoogleImagen, "google-imagen"},
		{ApiOpenAIResponsesImages, "openai-responses-images"},
		{ApiOpenRouterImages, "openrouter-images"},
		{ApiOpenRouterChatImages, "openrouter-chat-images"},
	}
	for _, tc := range tests {
		if string(tc.api) != tc.want {
			t.Fatalf("%q != %q", tc.api, tc.want)
		}
	}
}
