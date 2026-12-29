// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package openrouter

import (
	"context"
	"net/http"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// TestChatImagesQuotaErrorClassification pins OpenRouter quota refusal shapes
// arriving inside an HTTP 200 chat envelope (or an HTTP 403 body) to
// insufficient_quota with FallbackEligible() == true and Provider preserved.
func TestChatImagesQuotaErrorClassification(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "in-band top-level error numeric code 402",
			status: http.StatusOK,
			body:   `{"id":"gen-a","object":"chat.completion","choices":[],"error":{"message":"Key limit exceeded (total limit)","code":402,"type":"insufficient_quota"}}`,
		},
		{
			name:   "in-band top-level error numeric code 403 with key limit message",
			status: http.StatusOK,
			body:   `{"error":{"message":"openrouter key limit $0: Key limit exceeded (total limit)","code":403}}`,
		},
		{
			name:   "in-band choices[0].error numeric code 403",
			status: http.StatusOK,
			body:   `{"choices":[{"finish_reason":"error","message":{},"error":{"message":"Key limit exceeded (total limit)","code":403}}]}`,
		},
		{
			name:   "in-band string code insufficient_quota",
			status: http.StatusOK,
			body:   `{"error":{"message":"no balance remaining","code":"insufficient_quota"}}`,
		},
		{
			name:   "in-band type insufficient_quota with empty code",
			status: http.StatusOK,
			body:   `{"error":{"message":"limit reached","type":"insufficient_quota"}}`,
		},
		{
			name:   "in-band string code billing_hard_limit_reached",
			status: http.StatusOK,
			body:   `{"error":{"message":"hard cap hit","code":"billing_hard_limit_reached"}}`,
		},
		{
			name:   "in-band unrecognized code falls back to quota type",
			status: http.StatusOK,
			body:   `{"error":{"message":"limit","code":"upstream_specific_error","type":"insufficient_quota"}}`,
		},
		{
			name:   "in-band key limit message without code or type",
			status: http.StatusOK,
			body:   `{"error":{"message":"Key limit exceeded (total limit)"}}`,
		},
		{
			name:   "non-2xx 403 key limit body positive control",
			status: http.StatusForbidden,
			body:   `{"error":{"message":"Key limit exceeded (total limit)","code":403}}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertChatFailureKind(t, tc.status, tc.body, schema.ImageErrorInsufficientQuota, true)
		})
	}
}

// TestChatImagesNonQuotaErrorKeepsKind pins the negative controls: server faults,
// policy refusals and RPM throttles never masquerade as spent quota.
func TestChatImagesNonQuotaErrorKeepsKind(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantKind     schema.ImageErrorKind
		wantFallback bool
	}{
		{
			name:         "in-band numeric code 500 server error",
			status:       http.StatusOK,
			body:         `{"error":{"message":"internal upstream error","code":500}}`,
			wantKind:     schema.ImageErrorServer,
			wantFallback: false,
		},
		{
			name:         "in-band string code server_error",
			status:       http.StatusOK,
			body:         `{"error":{"message":"boom","code":"server_error"}}`,
			wantKind:     schema.ImageErrorServer,
			wantFallback: false,
		},
		{
			name:         "in-band message with no code stays server not network",
			status:       http.StatusOK,
			body:         `{"error":{"message":"upstream blew up"}}`,
			wantKind:     schema.ImageErrorServer,
			wantFallback: false,
		},
		{
			name:         "in-band content policy code stays content_policy",
			status:       http.StatusOK,
			body:         `{"error":{"message":"flagged by moderation","code":"content_policy_violation"}}`,
			wantKind:     schema.ImageErrorContentPolicy,
			wantFallback: false,
		},
		{
			name:         "in-band moderation type stays content_policy",
			status:       http.StatusOK,
			body:         `{"error":{"message":"blocked","type":"moderation_blocked"}}`,
			wantKind:     schema.ImageErrorContentPolicy,
			wantFallback: false,
		},
		{
			name:         "in-band numeric code 429 with rate_limit_exceeded type stays rate_limit",
			status:       http.StatusOK,
			body:         `{"error":{"message":"too many requests","code":429,"type":"rate_limit_exceeded"}}`,
			wantKind:     schema.ImageErrorRateLimit,
			wantFallback: true,
		},
		{
			name:         "non-2xx 400 content_policy_violation body stays content_policy",
			status:       http.StatusBadRequest,
			body:         `{"error":{"message":"prompt refused","code":"content_policy_violation"}}`,
			wantKind:     schema.ImageErrorContentPolicy,
			wantFallback: false,
		},
		{
			name:         "non-2xx 429 rate_limit_exceeded body stays rate_limit",
			status:       http.StatusTooManyRequests,
			body:         `{"error":{"message":"rate limited","code":"rate_limit_exceeded"}}`,
			wantKind:     schema.ImageErrorRateLimit,
			wantFallback: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assertChatFailureKind(t, tc.status, tc.body, tc.wantKind, tc.wantFallback)
		})
	}
}

func assertChatFailureKind(t *testing.T, status int, body string, wantKind schema.ImageErrorKind, wantFallback bool) {
	t.Helper()
	server, _ := newCodecServer(t, status, body)
	_, err := (&ChatImagesProvider{}).Generate(context.Background(), endpointFor(server),
		schema.ImageRequest{Model: "google/gemini-3-pro-image", Prompt: "a lighthouse at dusk"})
	imgErr := wantCodecError(t, err)
	if imgErr.Kind != wantKind {
		t.Fatalf("kind = %q, want %q (detail %q, code %q, status %d)",
			imgErr.Kind, wantKind, imgErr.Detail, imgErr.Code, imgErr.Status)
	}
	if fb := imgErr.Kind.FallbackEligible(); fb != wantFallback {
		t.Fatalf("FallbackEligible() = %v, want %v (kind %q)", fb, wantFallback, imgErr.Kind)
	}
	if imgErr.Provider != "openrouter" {
		t.Fatalf("Provider = %q, want openrouter", imgErr.Provider)
	}
}
