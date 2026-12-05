// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

// The ChatGPT/Codex subscription wire contract: an OAuth credential is not
// accepted on its own. The backend also wants the account it belongs to tagged on
// the request (a missing `chatgpt-account-id` is rejected as an authentication
// failure, which reads like an expired token), the client identified, and the
// experimental Responses beta selected. Measured on a live account: omitting the
// account id returns 401 while the same bearer token succeeds with it.
//
// It lives here, beside CodexResponsesURL, because every layer that talks to that
// host needs the same four values — the chat SSE transport, the WebSocket
// transport, and the image tool's hosted-tool request — and a per-layer copy drifts
// the first time the beta flag is renamed.

// Codex identity header values. Exported so a caller that already owns a header
// map (rather than a request) can apply them one by one and keep its own
// don't-override rules.
const (
	// CodexOriginator is the client tag the Codex backend attributes requests to.
	CodexOriginator = "goa"
	// CodexBetaHeader is the header carrying the Responses beta selection.
	CodexBetaHeader = "OpenAI-Beta"
	// CodexBetaValue selects the experimental Responses surface the hosted
	// image_generation tool is served on.
	CodexBetaValue = "responses=experimental"
	// CodexAccountHeader carries the ChatGPT account id an OAuth token belongs to.
	CodexAccountHeader = "chatgpt-account-id"
)

// CodexIdentityHeaders returns the identity headers a Codex credential requires.
// The originator tag is unconditional — both transports send it, which is how the
// backend tells a first-party client from a raw bearer. An OAuth credential
// (non-empty accountID) adds the ChatGPT account id and the experimental beta flag
// the hosted-tool surface is served on; a plain API key must not carry a ChatGPT
// account identity, so it gets the originator alone.
//
// The returned map never contains `accept` or `session-id`: whether the caller
// streams, and which session cache it belongs to, are its own business.
func CodexIdentityHeaders(accountID string) map[string]string {
	headers := map[string]string{"originator": CodexOriginator}
	if accountID == "" {
		return headers
	}
	headers[CodexAccountHeader] = accountID
	headers[CodexBetaHeader] = CodexBetaValue
	return headers
}
