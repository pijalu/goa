// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"testing"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/imagegen"
	imagegentui "github.com/pijalu/goa/tui/imagegen"
)

// imageWiringConfig is a config with one image-capable provider. The credential is an
// inline key so the gate resolves without an auth store; a test that needs the store
// path exercises ResolveAPIKey itself.
func imageWiringConfig(apiKey string, tweak func(*config.ImageGenConfig)) *config.Config {
	enabled := true
	ig := config.ImageGenConfig{Enabled: &enabled}
	if tweak != nil {
		tweak(&ig)
	}
	return &config.Config{
		Providers: []config.ProviderConfig{{
			ID:      "openai",
			API:     "openai",
			BaseURL: "https://api.openai.com/v1",
			APIKey:  apiKey,
		}},
		Tools: config.ToolsConfig{ImageGeneration: ig},
	}
}

// imageWiring builds the smallest subsystem set the gate reads: a registry, the live
// config through a provider manager, and a project dir.
func imageWiring(t *testing.T, cfg *config.Config) *subsystems {
	t.Helper()
	pm := provider.NewProviderManager(cfg)
	return &subsystems{
		cfg:          cfg,
		providerMgr:  pm,
		toolRegistry: tools.NewToolRegistry(),
		projectDir:   t.TempDir(),
	}
}

// registeredImageTool returns the registered generate_image tool, or nil.
func registeredImageTool(s *subsystems) agentic.Tool {
	tool, ok := s.toolRegistry.Get(imagegen.ToolImageGen)
	if !ok {
		return nil
	}
	return tool
}

// TestRefreshImageGenToolRegistersWhenGateOpen is the high-level spec: a workspace
// with any image-capable provider gets the tool, without naming a model first.
func TestRefreshImageGenToolRegistersWhenGateOpen(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	if !s.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = false, want the gate open for a configured provider")
	}
	tool := registeredImageTool(s)
	if tool == nil {
		t.Fatal("generate_image is not in the registry")
	}
	if _, ok := tool.(*imagegen.Tool); !ok {
		t.Fatalf("registered tool = %T, want *imagegen.Tool", tool)
	}
}

// TestRefreshImageGenToolClosesWhenDisabled covers the master switch, including the
// second half of the promise: turning it off removes the tool everywhere, because an
// unregistered tool also leaves the `tool` proxy catalog.
func TestRefreshImageGenToolClosesWhenDisabled(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	s.refreshImageGenTool()

	off := false
	closed := imageWiringConfig("sk-test", func(ig *config.ImageGenConfig) { ig.Enabled = &off })
	s.providerMgr.SetConfig(closed)
	if s.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = true, want the tool removed when tools.image_generation.enabled is false")
	}
	if tool := registeredImageTool(s); tool != nil {
		t.Fatalf("generate_image is still registered: %T", tool)
	}
}

// TestRefreshImageGenToolNeedsCredential pins the credential half of the gate: a
// provider with no key is not offered, so a generation never fails after the prompt
// was written.
func TestRefreshImageGenToolNeedsCredential(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("", nil))
	if s.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = true, want the gate closed without a credential")
	}
	if tool := registeredImageTool(s); tool != nil {
		t.Fatalf("generate_image registered without a credential: %T", tool)
	}
}

// TestRefreshImageGenToolReopensAfterConfigChange is the hot-reload promise: the same
// subsystem object gains the tool when the file starts naming a usable provider,
// because the gate is recomputed rather than recorded.
func TestRefreshImageGenToolReopensAfterConfigChange(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("", nil))
	s.refreshImageGenTool()
	if tool := registeredImageTool(s); tool != nil {
		t.Fatalf("generate_image registered without a credential: %T", tool)
	}

	s.providerMgr.SetConfig(imageWiringConfig("sk-live", nil))
	if !s.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = false, want the tool after a credential appeared")
	}
	if tool := registeredImageTool(s); tool == nil {
		t.Fatal("generate_image is not in the registry after the config change")
	}
}

// TestImageGenToolNameMatchesRenderer keeps the two spellings of the tool name in
// step. The renderer cannot import the tool package (tui → tools/imagegen → config →
// tui is a cycle), so the name is written twice and asserted once.
func TestImageGenToolNameMatchesRenderer(t *testing.T) {
	if imagegen.ToolImageGen != imagegentui.ToolName {
		t.Fatalf("imagegen.ToolImageGen = %q, imagegentui.ToolName = %q",
			imagegen.ToolImageGen, imagegentui.ToolName)
	}
}

// TestImageGenToolIsDeferred pins the schema-cost decision (§6.5): the loader must
// find it, so it is withheld from the tool array and run through the proxy.
func TestImageGenToolIsDeferred(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	s.refreshImageGenTool()
	tool := registeredImageTool(s)
	deferred, ok := tool.(agentic.Deferred)
	if !ok || !deferred.Deferred() {
		t.Fatalf("registered tool %T does not declare itself deferred", tool)
	}
}

// TestImageGenEnvironmentFollowsLiveConfig pins the seam that makes hot reload work:
// the environment reads the config on each call instead of capturing the one that was
// current when the tool was registered.
func TestImageGenEnvironmentFollowsLiveConfig(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	env := s.imageGenEnvironment()

	updated := imageWiringConfig("sk-test", func(ig *config.ImageGenConfig) { ig.MaxOutputs = 3 })
	s.providerMgr.SetConfig(updated)
	if got := env.Config().Tools.ImageGeneration.MaxOutputs; got != 3 {
		t.Fatalf("Environment.Config() max_outputs = %d, want the reloaded 3", got)
	}
	if got := env.ProjectDir(); got != s.projectDir {
		t.Fatalf("Environment.ProjectDir() = %q, want %q", got, s.projectDir)
	}
	if got := env.SessionID(); got != "" {
		t.Fatalf("Environment.SessionID() = %q, want empty without an agent manager", got)
	}
}

// TestImageGenEnvironmentResolvesCredentials exercises the credential seam through the
// provider manager, so a config key, a store key and an OAuth token all resolve the
// same way a chat request would.
func TestImageGenEnvironmentResolvesCredentials(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	creds := s.imageGenCredentials()

	credential, ok := creds.Resolve("openai")
	if !ok {
		t.Fatal("Resolve(openai) = false, want the configured key")
	}
	if credential.APIKey != "sk-test" {
		t.Fatalf("credential APIKey = %q, want the configured key", credential.APIKey)
	}
	if credential.AccountID != "" {
		t.Fatalf("credential AccountID = %q, want empty for an API-key provider", credential.AccountID)
	}
	if _, ok := creds.Resolve("unknown-provider"); ok {
		t.Fatal("Resolve(unknown-provider) = true, want false")
	}
}

// TestImageGenJailFollowsBashTool pins the inheritance rule to the live field: the jail
// is also flipped at runtime by SOLO autonomy, so reading config would report the boot
// value and let an image write escape a jail the user turned on mid-session.
func TestImageGenJailFollowsBashTool(t *testing.T) {
	s := imageWiring(t, imageWiringConfig("sk-test", nil))
	if s.imageGenJail() {
		t.Fatal("imageGenJail() = true, want false without a bash tool and with jail off in config")
	}

	bash := &tools.BashTool{ProjectDir: s.projectDir}
	s.toolRegistry.Register(bash)
	if s.imageGenJail() {
		t.Fatal("imageGenJail() = true, want the bash tool's own value")
	}
	bash.Jail = true
	if !s.imageGenJail() {
		t.Fatal("imageGenJail() = false, want true after the jail was switched on at runtime")
	}

	// A registry without the bash tool falls back to the configured value.
	s.toolRegistry.Unregister("bash")
	s.providerMgr.SetConfig(&config.Config{Tools: config.ToolsConfig{Bash: config.BashConfig{Jail: true}}})
	if !s.imageGenJail() {
		t.Fatal("imageGenJail() = false, want the configured fallback when no bash tool is registered")
	}

	// A nil tool registry also falls back to liveConfig, never panicking.
	s.toolRegistry = nil
	if !s.imageGenJail() {
		t.Fatal("imageGenJail() = false, want liveConfig fallback when toolRegistry is nil")
	}
	s.providerMgr.SetConfig(&config.Config{Tools: config.ToolsConfig{Bash: config.BashConfig{Jail: false}}})
	if s.imageGenJail() {
		t.Fatal("imageGenJail() = true, want false from liveConfig fallback")
	}

	var nilSubs *subsystems
	if nilSubs.imageGenJail() {
		t.Fatal("nil subsystems imageGenJail() = true, want false")
	}
}

// TestRefreshImageGenToolToleratesMissingParts keeps the hook total: it runs from the
// config watcher and the session path, either of which can exist before every
// subsystem is wired, and a nil dereference there would take down the reload.
func TestRefreshImageGenToolToleratesMissingParts(t *testing.T) {
	var nilSubs *subsystems
	if nilSubs.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = true on a nil subsystem")
	}
	partial := &subsystems{}
	if partial.refreshImageGenTool() {
		t.Fatal("refreshImageGenTool() = true without a registry")
	}
}
