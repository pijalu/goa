// SPDX-License-Identifier: GPL-3.0-or-later

package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestOriginGuardLoginFormNullOriginFetchMetadata verifies browser native form
// POST to /login succeeds when Referrer-Policy: no-referrer causes Chromium to
// serialize Origin as "null" alongside Sec-Fetch-Site: same-origin, while all
// cross-site/unverifiable Origins stay refused.
func TestOriginGuardLoginFormNullOriginFetchMetadata(t *testing.T) {
	t.Parallel()
	g, err := NewGuard(AuthConfig{Mode: AuthToken, Token: "test-login-token"}, 0)
	if err != nil {
		t.Fatalf("NewGuard: %v", err)
	}
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusSeeOther)
	})
	h := g.originGuard(okHandler)

	cases := []struct {
		name        string
		path        string
		origins     []string
		fetchSite   string
		wantAllowed bool
	}{
		{"login null origin with same-origin fetch metadata", "/login", []string{"null"}, "same-origin", true},
		{"login null origin with cross-site fetch metadata", "/login", []string{"null"}, "cross-site", false},
		{"login null origin with same-site fetch metadata", "/login", []string{"null"}, "same-site", false},
		{"login null origin without fetch metadata", "/login", []string{"null"}, "", false},
		{"login duplicate null origins", "/login", []string{"null", "null"}, "same-origin", false},
		{"non-login null origin with same-origin fetch metadata", "/connect", []string{"null"}, "same-origin", false},
		{"non-login null origin with same-origin fetch metadata chat", "/chat/actions", []string{"null"}, "same-origin", false},
		{"login evil origin with cross-site metadata", "/login", []string{"http://evil.example"}, "cross-site", false},
		{"login normal same origin still allowed", "/login", []string{"http://goa.local:8080"}, "same-origin", true},
		{"login native client no origin still allowed", "/login", nil, "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader("token=x"))
			req.Host = "goa.local:8080"
			for _, o := range tc.origins {
				req.Header.Add("Origin", o)
			}
			if tc.fetchSite != "" {
				req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			gotAllowed := rec.Code == http.StatusSeeOther
			if gotAllowed != tc.wantAllowed {
				t.Fatalf("status = %d, allowed = %v, want allowed = %v", rec.Code, gotAllowed, tc.wantAllowed)
			}
		})
	}
}
