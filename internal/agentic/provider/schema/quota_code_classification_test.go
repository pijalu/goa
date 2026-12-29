// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import "testing"

// TestKindForCodeQuotaClassification pins machine-code quota classification:
// spent-balance / spend-cap codes win over a generic HTTP 400/403/429 status so
// a refused key falls back to another provider, while transient rate limits,
// server errors and prompt/policy rejections keep their own kinds.
func TestKindForCodeQuotaClassification(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		code         string
		want         ImageErrorKind
		wantFallback bool
	}{
		{"insufficient_quota on 400", 400, "insufficient_quota", ImageErrorInsufficientQuota, true},
		{"insufficient_quota on 402", 402, "insufficient_quota", ImageErrorInsufficientQuota, true},
		{"insufficient_quota on 429", 429, "insufficient_quota", ImageErrorInsufficientQuota, true},
		{"billing_hard_limit_reached beats 429", 429, "billing_hard_limit_reached", ImageErrorInsufficientQuota, true},
		{"insufficient_credits beats 403", 403, "insufficient_credits", ImageErrorInsufficientQuota, true},
		{"spend_limit_exceeded beats 400", 400, "spend_limit_exceeded", ImageErrorInsufficientQuota, true},
		{"credit_limit_exceeded beats 400", 400, "credit_limit_exceeded", ImageErrorInsufficientQuota, true},
		{"key_limit_exceeded beats 400", 400, "key_limit_exceeded", ImageErrorInsufficientQuota, true},
		{"key_limit_exceeded beats 429", 429, "key_limit_exceeded", ImageErrorInsufficientQuota, true},
		{"mixed case and whitespace normalized like policy codes", 400, " Insufficient_Quota ", ImageErrorInsufficientQuota, true},
		// Negative controls: these must not be marked session quota-exhausted.
		{"bare resource_exhausted stays 429 rate limit", 429, "resource_exhausted", ImageErrorRateLimit, true},
		{"rate_limit_exceeded stays 429 rate limit", 429, "rate_limit_exceeded", ImageErrorRateLimit, true},
		{"server_error on 500 stays server", 500, "server_error", ImageErrorServer, false},
		{"invalid_prompt on 400 stays invalid_request", 400, "invalid_prompt", ImageErrorInvalidRequest, false},
		{"policy code keeps policy kind", 403, "content_policy_violation", ImageErrorContentPolicy, false},
		{"moderation code keeps policy kind", 400, "moderation_blocked", ImageErrorContentPolicy, false},
		{"plain 403 without code stays auth", 403, "", ImageErrorAuth, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := KindForCode(tc.status, tc.code)
			if got != tc.want {
				t.Errorf("KindForCode(%d, %q) = %q, want %q", tc.status, tc.code, got, tc.want)
			}
			if fb := got.FallbackEligible(); fb != tc.wantFallback {
				t.Errorf("KindForCode(%d, %q).FallbackEligible() = %v, want %v", tc.status, tc.code, fb, tc.wantFallback)
			}
		})
	}
}
