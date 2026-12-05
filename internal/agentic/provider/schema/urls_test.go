// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import "testing"

// TestCodexResponsesURL pins the ChatGPT/Codex path rule. The subscription
// transport serves the Responses API only under /codex/responses — the bare
// https://chatgpt.com/backend-api 404s, and the failure reads like a missing
// entitlement rather than a wrong path — so every spelling of the base has to land
// on the one URL.
func TestCodexResponsesURL(t *testing.T) {
	cases := map[string]string{
		"https://chatgpt.com/backend-api":                 "https://chatgpt.com/backend-api/codex/responses",
		"https://chatgpt.com/backend-api/":                "https://chatgpt.com/backend-api/codex/responses",
		"https://chatgpt.com/backend-api/codex":           "https://chatgpt.com/backend-api/codex/responses",
		"https://chatgpt.com/backend-api/codex/":          "https://chatgpt.com/backend-api/codex/responses",
		"https://chatgpt.com/backend-api/codex/responses": "https://chatgpt.com/backend-api/codex/responses",
		"": "/codex/responses",
	}
	for base, want := range cases {
		if got := CodexResponsesURL(base); got != want {
			t.Errorf("CodexResponsesURL(%q) = %q, want %q", base, got, want)
		}
	}
}

// TestResponsesBaseURL is the same rule seen from the caller's side: the codec
// appends "/responses", so the base it is given must already carry "/codex" for a
// subscription account and must not for a plain OpenAI key.
func TestResponsesBaseURL(t *testing.T) {
	cases := []struct {
		base  string
		codex bool
		want  string
	}{
		{"https://chatgpt.com/backend-api", true, "https://chatgpt.com/backend-api/codex"},
		{"https://chatgpt.com/backend-api/codex/responses", true, "https://chatgpt.com/backend-api/codex"},
		{"https://api.openai.com/v1", false, "https://api.openai.com/v1"},
		{"https://api.openai.com/v1/responses", false, "https://api.openai.com/v1"},
		{"https://api.openai.com/v1/", false, "https://api.openai.com/v1"},
	}
	for _, tc := range cases {
		if got := ResponsesBaseURL(tc.base, tc.codex); got != tc.want {
			t.Errorf("ResponsesBaseURL(%q, %v) = %q, want %q", tc.base, tc.codex, got, tc.want)
		}
	}
	if got := ResponsesBaseURL("https://chatgpt.com/backend-api", true) + "/responses"; got != CodexResponsesURL("https://chatgpt.com/backend-api") {
		t.Fatalf("the two rules disagree: %q vs %q", got, CodexResponsesURL("https://chatgpt.com/backend-api"))
	}
}

// TestOpenParamAcceptsAnyValue documents the "supported, domain unpublished"
// descriptor: it is the shape OpenRouter's flat `supported_parameters` list produces,
// where the route says a knob exists but not what it takes. Anything non-empty passes
// so the host is the authority, and an empty value is still refused.
func TestOpenParamAcceptsAnyValue(t *testing.T) {
	param := OpenParam()
	if param.Kind != ParamOpen {
		t.Fatalf("OpenParam().Kind = %v, want ParamOpen", param.Kind)
	}
	for _, value := range []string{"1024x1024", "2", "true", "auto"} {
		if !param.Accepts(value) {
			t.Errorf("OpenParam().Accepts(%q) = false, want true", value)
		}
	}
	for _, value := range []string{"", "   "} {
		if param.Accepts(value) {
			t.Errorf("OpenParam().Accepts(%q) = true, want false", value)
		}
	}
}
