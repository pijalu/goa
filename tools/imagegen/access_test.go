// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// accessInput marshals a call and returns the access set the scheduler sees.
func accessInput(t *testing.T, tool *Tool, args map[string]any) (reads, writes []string) {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshalling args: %v", err)
	}
	access := tool.Access(string(input))
	return access.ReadPaths, access.WritePaths
}

// TestAccessDeclaresNamedOutput pins the property the scheduler depends on: two
// calls aimed at one file conflict, because interleaved temp-file renames corrupt
// both.
func TestAccessDeclaresNamedOutput(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})

	_, writes := accessInput(t, tool, map[string]any{"prompt": "fox", "path": "out/fox.png"})
	want := filepath.Join(dir, "out", "fox")
	if len(writes) != 1 || writes[0] != want {
		t.Fatalf("WritePaths = %v, want [%q]", writes, want)
	}
}

// TestAccessExpandsMultiImageOutputs covers the n>1 suffix scheme: the access set has
// to name the same files the run will write, or a second call could slip in beside it.
func TestAccessExpandsMultiImageOutputs(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.MaxOutputs = 3
	})

	_, writes := accessInput(t, tool, map[string]any{"prompt": "foxes", "path": "fox.png", "n": 3})
	if len(writes) != 3 {
		t.Fatalf("WritePaths = %v, want three paths", writes)
	}
	for i, want := range []string{"fox-1", "fox-2", "fox-3"} {
		if filepath.Base(writes[i]) != want {
			t.Fatalf("WritePaths[%d] = %q, want base %q", i, writes[i], want)
		}
	}
}

// TestAccessWithoutPathDoesNotSerialize is the deliberate half of §11.4: the tool
// mints a random name per call, so two default-output generations cannot collide and
// must not be queued behind each other for two minutes each.
func TestAccessWithoutPathDoesNotSerialize(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
	})

	_, writes := accessInput(t, tool, map[string]any{"prompt": "fox"})
	if len(writes) != 0 {
		t.Fatalf("WritePaths = %v, want none for an unnamed destination", writes)
	}
}

// TestAccessReadsLocalInputsOnly is the read half: files are declared, references are
// not — a URL names no path this process holds.
func TestAccessReadsLocalInputsOnly(t *testing.T) {
	host := newFakeHost(t)
	dir := t.TempDir()
	tool := newTestTool(t, host, dir, func(ig *config.ImageGenConfig) {
		ig.Models = []string{"openai/gpt-image-1"}
		ig.MaxInputImages = 3
	})

	reads, _ := accessInput(t, tool, map[string]any{
		"prompt": "restyle these",
		"images": []string{"refs/cat.png", "https://example.com/dog.png", "data:image/png;base64,AAAA"},
	})
	if len(reads) != 1 {
		t.Fatalf("ReadPaths = %v, want only the local file", reads)
	}
	if reads[0] != filepath.Join(dir, "refs", "cat.png") {
		t.Fatalf("ReadPaths[0] = %q, want the absolutised input path", reads[0])
	}
}

// TestAccessIgnoresBadInput keeps the contract total: the scheduler asks for access
// before execution, and a malformed call must not panic it — the tool itself reports
// the invalid JSON.
func TestAccessIgnoresBadInput(t *testing.T) {
	tool := NewTool(Environment{})
	if access := tool.Access("{not json"); access.ReadPaths != nil || access.WritePaths != nil {
		t.Fatalf("Access(bad JSON) = %+v, want zero value", access)
	}
	if access := tool.Access(`{"prompt":"fox","path":"fox.png"}`); access.WritePaths != nil {
		t.Fatalf("Access without a config = %+v, want zero value", access)
	}
}

// TestEndpointHeadersCarriesConfigAndIdentity pins the layering of the request
// headers: a provider's configured extras survive, and a subscription credential adds
// the Codex identity the hosted-tool transport rejects requests without.
func TestEndpointHeadersCarriesConfigAndIdentity(t *testing.T) {
	provider := config.ProviderConfig{
		ID:      "openai-codex",
		API:     string(schema.ApiOpenAIResponsesImages),
		BaseURL: "https://chatgpt.com/backend-api",
		Headers: map[string]string{"originator": "custom", "x-tenant": "acme"},
	}
	headers := endpointHeaders(Credential{APIKey: "token", AccountID: "acct-1"}, provider)
	for key, want := range map[string]string{
		"x-tenant":                "acme",
		schema.CodexAccountHeader: "acct-1",
		schema.CodexBetaHeader:    schema.CodexBetaValue,
		"originator":              "custom",
	} {
		if got := headers[key]; got != want {
			t.Fatalf("headers[%q] = %q, want %q", key, got, want)
		}
	}
}

// TestEndpointHeadersKeyOnlyHasNoAccount pins the other half: a plain API key must not
// carry a ChatGPT account identity, or the plain api.openai.com transport would be
// sent a Codex-only header.
func TestEndpointHeadersKeyOnlyHasNoAccount(t *testing.T) {
	headers := endpointHeaders(Credential{APIKey: "sk-test"}, config.ProviderConfig{ID: "openai"})
	if headers[schema.CodexAccountHeader] != "" {
		t.Fatalf("headers = %v, want no account identity for a key-only credential", headers)
	}
	if headers != nil {
		t.Fatalf("headers = %v, want nil when nothing applies", headers)
	}
}

// TestEndpointForAppliesHeaders checks the assembled endpoint, so the seam is proven
// where it is used rather than only where it is built.
func TestEndpointForAppliesHeaders(t *testing.T) {
	cfg := &config.Config{
		Providers: []config.ProviderConfig{{
			ID:      "openai-codex",
			API:     string(schema.ApiOpenAIResponsesImages),
			BaseURL: "https://chatgpt.com/backend-api",
			Headers: map[string]string{"x-tenant": "acme"},
		}},
		Tools: config.ToolsConfig{ImageGeneration: enabledImageConfig()},
	}
	ref := schema.ImageModelRef{Provider: "openai-codex", Model: "gpt-image-1", API: schema.ApiOpenAIResponsesImages}
	creds := CredentialsFunc(func(string) (Credential, bool) {
		return Credential{APIKey: "token", AccountID: "acct-1"}, true
	})

	endpoint, err := EndpointFor(cfg, ref, creds)
	if err != nil {
		t.Fatalf("EndpointFor() error: %v", err)
	}
	if got := endpoint.Header("x-tenant"); got != "acme" {
		t.Fatalf("endpoint x-tenant = %q, want the configured value", got)
	}
	if got := endpoint.Header(schema.CodexAccountHeader); got != "acct-1" {
		t.Fatalf("endpoint chatgpt-account-id = %q, want the credential account", got)
	}
	if want := "https://chatgpt.com/backend-api/codex"; endpoint.BaseURL != want {
		t.Fatalf("endpoint BaseURL = %q, want %q", endpoint.BaseURL, want)
	}
	if endpoint.Auth != images.AuthBearer {
		t.Fatalf("endpoint Auth = %v, want bearer", endpoint.Auth)
	}
}

// enabledImageConfig is a config with image generation switched on and no other
// opinion, so a test only states what it is about.
func enabledImageConfig() config.ImageGenConfig {
	enabled := true
	return config.ImageGenConfig{Enabled: &enabled}
}
