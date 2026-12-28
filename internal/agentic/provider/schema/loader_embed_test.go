// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package schema

import (
	"github.com/pijalu/goa/internal/testenv"
	"path"
	"path/filepath"
	"testing"
)

// TestLoadEmbeddedProfiles_ReadsEveryVariant guards the embed.FS path
// construction. embed.FS is always slash-separated and case-sensitive, so
// building the path with filepath.Join breaks on Windows
// (variants\opencode-go.json is not a member of the embedded tree). The read
// error used to propagate into ResolveProfile, which silently returned an empty
// profile — no auth header, no compat, no cache policy — so every Windows run
// failed with "requires an API key" while Linux worked.
func TestLoadEmbeddedProfiles_ReadsEveryVariant(t *testing.T) {
	profiles, err := LoadEmbeddedProfiles()
	if err != nil {
		t.Fatalf("LoadEmbeddedProfiles() error = %v; embedded paths must use forward slashes on every OS", err)
	}
	if len(profiles) == 0 {
		t.Fatal("LoadEmbeddedProfiles() returned no profiles")
	}
	var found bool
	for _, p := range profiles {
		if p.ID == "opencode-go" {
			found = true
		}
		if p.ID == "" {
			t.Errorf("profile with empty ID in embedded set")
		}
	}
	if !found {
		t.Errorf("embedded opencode-go profile missing from %d loaded profiles", len(profiles))
	}
}

// TestEmbeddedVariantPathIsSlashSeparated pins the invariant directly: the
// embed.FS member must be addressable with a slash path, and (on Windows) the
// filepath.Join form must not be what the loader relies on.
func TestEmbeddedVariantPathIsSlashSeparated(t *testing.T) {
	entries, err := variantsFS.ReadDir("variants")
	if err != nil {
		t.Fatalf("ReadDir(variants) error = %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("embedded variants directory is empty")
	}
	for _, e := range entries {
		slashPath := path.Join("variants", e.Name())
		if _, err := variantsFS.ReadFile(slashPath); err != nil {
			t.Errorf("ReadFile(%q) error = %v", slashPath, err)
		}
	}
}

// TestResolveProfile_OpenCodeGoInjectsBearerAuth is the behavioural regression
// test: resolving the opencode-go profile must yield the bearer-token auth
// config the gateway requires. On Windows this failed before the embed path fix
// because ResolveProfile fell back to an empty profile.
func TestResolveProfile_OpenCodeGoInjectsBearerAuth(t *testing.T) {
	profile := ResolveProfile(Model{
		ID:       "deepseek-v4.1-flash",
		Provider: ProviderOpenCodeGo,
		BaseURL:  "https://opencode.ai/zen/go/v1/chat/completions",
	})
	if profile.Auth.Header != "Authorization" {
		t.Fatalf("Auth.Header = %q, want %q (empty profile => no Authorization header on the wire)", profile.Auth.Header, "Authorization")
	}
	if profile.Auth.Prefix != "Bearer " {
		t.Errorf("Auth.Prefix = %q, want %q", profile.Auth.Prefix, "Bearer ")
	}
	if !profile.Auth.Required {
		t.Error("Auth.Required = false, want true for the opencode-go gateway")
	}
	if profile.Defaults.MaxTokens == nil || *profile.Defaults.MaxTokens == 0 {
		t.Error("profile defaults not applied (MaxTokens unset)")
	}
}

// TestProfileSearchSourcesUsesEmbedsOnlyWhereNeeded documents that on-disk
// layer paths are real filesystem paths (separator-agnostic) while embed paths
// are not: filepath.Join is correct for the former, path.Join for the latter.
func TestProfileSearchSourcesUsesEmbedsOnlyWhereNeeded(t *testing.T) {
	for _, src := range profileSearchSources() {
		if src.dir == "" {
			t.Errorf("empty search source dir for layer %q", src.name)
			continue
		}
		// A filesystem source path must survive a round-trip through the OS
		// separator; if it were an embed path it would not (and would have to
		// be slash-built instead).
		if got := filepath.FromSlash(filepath.ToSlash(src.dir)); got != src.dir {
			t.Errorf("layer %q dir %q is not a stable filesystem path", src.name, src.dir)
		}
	}
}

// setHome points the user-home resolution at dir for the duration of the test.
// os.UserHomeDir reads $HOME on Unix and %USERPROFILE% on Windows, so setting
// only HOME makes such tests pass on Linux and fail on Windows.
func setHome(t *testing.T, dir string) {
	t.Helper()
	testenv.Home(t, dir)
	t.Setenv("USERPROFILE", dir)
}
