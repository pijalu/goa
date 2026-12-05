// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// TestResponseAssetRefusesAnEmptyEntry: a `data[]` element that carries neither
// b64_json nor url means the host produced no image. Decoding it as an empty asset
// would save a zero-byte file the model believes is real.
func TestResponseAssetRefusesAnEmptyEntry(t *testing.T) {
	_, err := responseAsset(context.Background(), images.ImageEndpoint{Provider: "openrouter"}, "", "", "")
	if err == nil {
		t.Fatal("responseAsset(empty entry) = nil error, want a no_image failure")
	}
	if err.Kind != schema.ImageErrorNoImage {
		t.Fatalf("Kind = %v, want ImageErrorNoImage", err.Kind)
	}
	if !strings.Contains(err.Detail, "neither b64_json nor url") {
		t.Fatalf("Detail = %q, want it to name both missing fields", err.Detail)
	}
}

// TestRefusalSuffix is the moderation channel: the host's own words are appended when
// it supplied them, and nothing is appended when it did not.
func TestRefusalSuffix(t *testing.T) {
	if got := refusalSuffix("  "); got != "" {
		t.Errorf("refusalSuffix(blank) = %q, want empty", got)
	}
	if got := refusalSuffix("content policy"); !strings.HasPrefix(got, ": ") ||
		!strings.Contains(got, "content policy") {
		t.Errorf("refusalSuffix() = %q, want \": <refusal>\"", got)
	}
}

// TestChatFailureFallsBackToType: an error object may name only a type, and an empty
// detail would render as a blank refusal.
func TestChatFailureFallsBackToType(t *testing.T) {
	withMessage := chatFailure("openrouter", &chatErrorObject{Message: "upstream is down", Type: "server_error"})
	if withMessage.Detail != "upstream is down" {
		t.Errorf("Detail = %q, want the message when present", withMessage.Detail)
	}
	withType := chatFailure("openrouter", &chatErrorObject{Type: "content_policy"})
	if withType.Detail != "content_policy" {
		t.Errorf("Detail = %q, want the type when the message is empty", withType.Detail)
	}
	if withType.Kind != schema.ImageErrorServer || withType.Provider != "openrouter" {
		t.Errorf("chatFailure() = %+v, want a server error attributed to the provider", withType)
	}
}

// TestChatImageURLShapes covers every shape `message.images[]` arrives in: the
// documented object with a nested url, the same with a bare string, a flat object, and
// junk that must not crash the decode.
func TestChatImageURLShapes(t *testing.T) {
	cases := map[string]string{
		`{"type":"image_url","image_url":{"url":"data:image/png;base64,AA"}}`: "data:image/png;base64,AA",
		`{"type":"image_url","image_url":"https://host/a.png"}`:               "https://host/a.png",
		`{"type":"image_url","url":"https://host/b.png"}`:                     "https://host/b.png",
		`{"type":"image_url","image_url":{"detail":"high"}}`:                  "",
		`{}`:                 "",
		`not json`:           "",
		`{"image_url":null}`: "",
	}
	for raw, want := range cases {
		if got := chatImageURL(json.RawMessage(raw)); got != want {
			t.Errorf("chatImageURL(%s) = %q, want %q", raw, got, want)
		}
	}
}

// TestChatImageAssetRejectsAnUnknownScheme: a reference that is neither a data URL nor
// http(s) cannot be resolved, and saying so beats fetching an empty string.
func TestChatImageAssetRejectsAnUnknownScheme(t *testing.T) {
	_, err := chatImageAsset(context.Background(), images.ImageEndpoint{Provider: "openrouter"}, "ftp://host/a.png")
	if err == nil {
		t.Fatal("chatImageAsset(ftp) = nil error, want a failure")
	}
	if err.Kind != schema.ImageErrorServer || !strings.Contains(err.Detail, "neither a data URL nor http(s)") {
		t.Fatalf("chatImageAsset() = %+v, want it to name the accepted schemes", err)
	}
	if asset, ok, err := images.DecodeDataURL("openrouter", dataURLOf(pngBytes)); !ok || err != nil || len(asset.Data) == 0 {
		t.Fatalf("DecodeDataURL() = %v, %v, %v, want the fixture decoded", len(asset.Data), ok, err)
	}
}

// TestBadFinishReasonReportsNativeReason keeps the host's more specific reason visible:
// `content_filter` says far more than a bare `stop`, and the native value is where the
// moderation wording lives.
func TestBadFinishReasonReportsNativeReason(t *testing.T) {
	cases := []struct {
		name   string
		choice chatChoice
		want   string
	}{
		{"stop is success", chatChoice{FinishReason: "stop"}, ""},
		{"end is success", chatChoice{FinishReason: "end"}, ""},
		{"absent is success", chatChoice{}, ""},
		{"plain failure", chatChoice{FinishReason: "content_filter"}, "content_filter"},
		{"native reason appended", chatChoice{FinishReason: "content_filter", NativeFinishReason: "policy"}, "content_filter (policy)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := badFinishReason(tc.choice); got != tc.want {
				t.Fatalf("badFinishReason() = %q, want %q", got, tc.want)
			}
		})
	}
}
