// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import "strings"

// CodexResponsesURL normalizes a ChatGPT/Codex base URL to the Responses
// endpoint, mirroring pi's resolveCodexUrl: the subscription transport serves the
// Responses API at {base}/codex/responses (the base
// https://chatgpt.com/backend-api has no bare responses route and 404s).
//
// It lives here rather than in the provider package because two callers need the
// same rule and they sit on opposite sides of the dependency graph: the chat
// transport builds its streaming URL with it, and the image tool builds the
// hosted-tool endpoint with it. Two copies would drift the first time a host
// moves its path, and the failure mode is a 404 that looks like a missing
// entitlement.
func CodexResponsesURL(baseURL string) string {
	u := strings.TrimRight(baseURL, "/")
	if strings.HasSuffix(u, "/codex/responses") {
		return u
	}
	if strings.HasSuffix(u, "/codex") {
		return u + "/responses"
	}
	return u + "/codex/responses"
}

// ResponsesBaseURL normalizes a base URL to the one a Responses codec appends
// "/responses" to. A Codex account needs the "/codex" segment; a plain OpenAI
// account does not, so the caller says which family it is talking to.
func ResponsesBaseURL(baseURL string, codex bool) string {
	if codex {
		return strings.TrimSuffix(CodexResponsesURL(baseURL), "/responses")
	}
	u := strings.TrimRight(baseURL, "/")
	return strings.TrimSuffix(u, "/responses")
}
