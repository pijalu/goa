// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package auth

import (
	"fmt"
	"strings"
	"time"

	oauth "github.com/pijalu/goa/internal/agentic/provider/oauth"
)

// Kind identifies the type of credential stored for a provider.
type Kind string

const (
	KindOAuth  Kind = "oauth"
	KindAPIKey Kind = "apikey"
)

// Credential stores authentication material for a provider. Exactly one of
// Tokens or APISecret is populated depending on Kind.
type Credential struct {
	Provider  string        `json:"provider"`
	Kind      Kind          `json:"kind"`
	APISecret string        `json:"api_secret,omitempty"`
	Tokens    *oauth.Tokens `json:"tokens,omitempty"`
	CreatedAt time.Time     `json:"created_at"`
}

// NewOAuthCredential builds a credential backed by OAuth tokens.
func NewOAuthCredential(provider string, tokens *oauth.Tokens) Credential {
	return Credential{
		Provider:  provider,
		Kind:      KindOAuth,
		Tokens:    tokens,
		CreatedAt: time.Now(),
	}
}

// NewAPIKeyCredential builds a credential backed by an API key.
func NewAPIKeyCredential(provider, key string) Credential {
	return Credential{
		Provider:  provider,
		Kind:      KindAPIKey,
		APISecret: key,
		CreatedAt: time.Now(),
	}
}

// IsOAuth returns true if the credential is OAuth-based.
func (c Credential) IsOAuth() bool { return c.Kind == KindOAuth }

// ValidateAPIKey checks that a value about to be stored as an API key can be
// one, and returns it trimmed. It is the store-side half of the same rule the
// wire path enforces (provider/schema.ValidateAPIKey): non-empty printable
// ASCII with no whitespace — plus one shape only the entry point can see, a
// leading "/".
//
// The slash rule exists because the credential prompt is the SAME input line as
// the chat prompt: an API key prompt that is open when the user types their
// next command stored the command itself (observed: kimi-code got the literal
// "/provider" as its key, so every request to that provider 401'd as "The API
// Key appears to be invalid or may have expired" while the user believed a key
// was set). No provider issues slash-prefixed keys, so rejecting the shape at
// the door costs nothing and turns a silent, baffling 401 into an error at the
// moment of entry.
func ValidateAPIKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", fmt.Errorf("API key cannot be empty")
	}
	if strings.HasPrefix(key, "/") {
		return "", fmt.Errorf("%q looks like a slash command, not an API key", firstField(key))
	}
	for i := 0; i < len(key); i++ {
		if c := key[i]; c < 0x21 || c > 0x7E {
			return "", fmt.Errorf("API key must be printable ASCII with no spaces")
		}
	}
	return key, nil
}

// firstField returns the first whitespace-delimited word of s, so an error
// message can name the rejected value without echoing a whole pasted line.
func firstField(s string) string {
	if i := strings.IndexAny(s, " \t\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// IsAPIKey returns true if the credential is API-key-based.
func (c Credential) IsAPIKey() bool { return c.Kind == KindAPIKey }
