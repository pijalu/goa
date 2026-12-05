// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import "testing"

// TestCodexIdentityHeadersOAuth pins the subscription contract: the account id, the
// originator tag and the beta flag, and nothing else — `accept` and `session-id` belong
// to the caller because they describe the transport, not the identity.
func TestCodexIdentityHeadersOAuth(t *testing.T) {
	headers := CodexIdentityHeaders("acct-42")
	for key, want := range map[string]string{
		CodexAccountHeader: "acct-42",
		"originator":       CodexOriginator,
		CodexBetaHeader:    CodexBetaValue,
	} {
		if got := headers[key]; got != want {
			t.Fatalf("headers[%q] = %q, want %q", key, got, want)
		}
	}
	for _, key := range []string{"accept", "session-id"} {
		if _, found := headers[key]; found {
			t.Fatalf("headers carries %q, want the transport's own business", key)
		}
	}
	if len(headers) != 3 {
		t.Fatalf("headers = %v, want exactly the three identity values", headers)
	}
}

// TestCodexIdentityHeadersAPIKey is the other transport: an API key authenticates with
// the bearer alone, so only the originator tag applies and no ChatGPT account identity
// is invented.
func TestCodexIdentityHeadersAPIKey(t *testing.T) {
	headers := CodexIdentityHeaders("")
	if headers["originator"] != CodexOriginator {
		t.Fatalf("headers = %v, want the originator tag", headers)
	}
	if _, found := headers[CodexAccountHeader]; found {
		t.Fatal("headers carries a ChatGPT account id for an API-key credential")
	}
	if _, found := headers[CodexBetaHeader]; found {
		t.Fatal("headers carries the experimental beta flag for an API-key credential")
	}
}
