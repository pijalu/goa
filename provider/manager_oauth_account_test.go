// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package provider

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/oauth"
	"github.com/pijalu/goa/internal/auth"
)

// codexManager builds a provider manager over one Codex provider and an in-memory
// credential store, which is the state /login:openai leaves behind.
func codexManager(t *testing.T, providerID string, tweak func(*config.ProviderConfig)) (*ProviderManager, *auth.Store) {
	t.Helper()
	provider := config.ProviderConfig{ID: providerID, Provider: "openai", Endpoint: "https://chatgpt.com/backend-api"}
	if tweak != nil {
		tweak(&provider)
	}
	pm := NewProviderManager(&config.Config{Providers: []config.ProviderConfig{provider}})
	store, err := auth.NewStore("")
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	pm.SetAuthStore(store)
	return pm, store
}

// TestResolveOAuthAccountID_CatalogAlias verifies the catalog id resolves the same
// account the /login:openai credential carries: the image tool asks about
// "openai-codex" while the store holds "openai", and a second copy of that mapping
// would drift.
func TestResolveOAuthAccountID_CatalogAlias(t *testing.T) {
	pm, store := codexManager(t, "openai-codex", nil)
	if err := store.SetOAuth("openai", &oauth.Tokens{AccessToken: "access", RefreshToken: "refresh", AccountID: "acct-42"}); err != nil {
		t.Fatalf("SetOAuth: %v", err)
	}

	if got := pm.ResolveOAuthAccountID("openai-codex"); got != "acct-42" {
		t.Fatalf("ResolveOAuthAccountID(openai-codex) = %q, want acct-42", got)
	}

	// Both spellings configured: the same store entry answers for each.
	both := NewProviderManager(&config.Config{Providers: []config.ProviderConfig{
		{ID: "openai", Provider: "openai"},
		{ID: "openai-codex", Provider: "openai"},
	}})
	both.SetAuthStore(store)
	if got := both.ResolveOAuthAccountID("openai"); got != "acct-42" {
		t.Fatalf("ResolveOAuthAccountID(openai) = %q, want acct-42", got)
	}
	if got := both.ResolveOAuthAccountID("openai-codex"); got != "acct-42" {
		t.Fatalf("ResolveOAuthAccountID(openai-codex) = %q, want acct-42", got)
	}
}

// TestResolveOAuthAccountID_APIKeyWins verifies the precedence rule the streaming path
// already follows: an explicit API key means the plain api.openai.com transport, so no
// ChatGPT account identity applies even when an OAuth credential is still in the store.
//
// The store holds one credential per provider key, so "a stored API key beside OAuth
// tokens" is not representable; the code's own stored-key check is defensive against a
// future store shape and is covered here through the config-key path.
func TestResolveOAuthAccountID_APIKeyWins(t *testing.T) {
	pm, store := codexManager(t, "openai-codex", func(provider *config.ProviderConfig) {
		provider.APIKey = "sk-config"
	})
	if err := store.SetOAuth("openai", &oauth.Tokens{AccessToken: "access", AccountID: "acct-42"}); err != nil {
		t.Fatalf("SetOAuth: %v", err)
	}
	if got := pm.ResolveOAuthAccountID("openai-codex"); got != "" {
		t.Fatalf("ResolveOAuthAccountID with a config key = %q, want empty", got)
	}
}

// TestResolveOAuthAccountID_NoCredential covers the providers that have no OAuth
// identity at all, including the nil receiver, because the wiring calls this for every
// configured provider.
func TestResolveOAuthAccountID_NoCredential(t *testing.T) {
	pm, _ := codexManager(t, "openai-codex", nil)
	if got := pm.ResolveOAuthAccountID("openai-codex"); got != "" {
		t.Fatalf("ResolveOAuthAccountID() = %q, want empty without an OAuth credential", got)
	}
	if got := pm.ResolveOAuthAccountID("openrouter"); got != "" {
		t.Fatalf("ResolveOAuthAccountID(openrouter) = %q, want empty for a non-Codex provider", got)
	}

	noStore := NewProviderManager(&config.Config{Providers: []config.ProviderConfig{{ID: "openai-codex"}}})
	if got := noStore.ResolveOAuthAccountID("openai-codex"); got != "" {
		t.Fatalf("ResolveOAuthAccountID() without an auth store = %q, want empty", got)
	}

	var nilPM *ProviderManager
	if got := nilPM.ResolveOAuthAccountID("openai-codex"); got != "" {
		t.Fatalf("nil ResolveOAuthAccountID() = %q, want empty", got)
	}
}

// TestApplyCodexAccountIDStillStreams guards the refactor: codexAccountIDFor is now
// shared with the image tool, and the streaming path must keep tagging the same
// account it did before.
func TestApplyCodexAccountIDStillStreams(t *testing.T) {
	pm, store := codexManager(t, "openai-codex", nil)
	if err := store.SetOAuth("openai", &oauth.Tokens{AccessToken: "access", AccountID: "acct-42"}); err != nil {
		t.Fatalf("SetOAuth: %v", err)
	}

	pm.SetActive("openai-codex", "")
	opts := pm.BuildStreamOptions()
	if opts.CodexAccountID != "acct-42" {
		t.Fatalf("BuildStreamOptions().CodexAccountID = %q, want acct-42", opts.CodexAccountID)
	}
}
