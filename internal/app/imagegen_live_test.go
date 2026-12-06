// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package app

import (
	"context"
	"encoding/json"
	"image"
	_ "image/jpeg" // register the decoder the assertion does not expect, so its absence is the failure
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	// The image codecs register themselves in their package init, exactly as the
	// shipped binary does by importing them (cmd/goa/main.go); without these the
	// registry is empty and a live route would be reported as having no codec.
	_ "github.com/pijalu/goa/internal/agentic/provider/google"
	_ "github.com/pijalu/goa/internal/agentic/provider/openai"
	_ "github.com/pijalu/goa/internal/agentic/provider/openrouter"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
	"github.com/pijalu/goa/internal/auth"
	"github.com/pijalu/goa/provider"
	"github.com/pijalu/goa/tools"
	"github.com/pijalu/goa/tools/imagegen"
)

// The live tiers (specs/image-generation-plan.md §16.8) hit a real host, so they are
// opt-in and never part of the default run: mocks cannot catch a wire-shape change, and
// only a real call can.
//
//	GOA_IMAGE_LIVE=1                  run tier T1 (Codex OAuth, no marginal cost)
//	GOA_IMAGE_LIVE_TIER=codex|openrouter|both   select tiers (default codex)
//	GOA_IMAGE_LIVE_MODEL=<ref>        pin the model instead of taking the default
//	GOA_IMAGE_LIVE_MAX_USD=<amount>   spend cap for the paid tier (default 0.05)
//
// T1 is the tier that must be green: the Codex subscription transport serves the hosted
// image_generation tool at no marginal cost. T2 spends money and skips, never fails,
// when the key is capped — the reference machine's OpenRouter key is (403
// `Key limit exceeded`), and a spend ceiling is a precondition, not a defect.

// liveRealHome repoints the goa home at the user's real one for the length of the test.
// This package's TestMain parks GOA_HOME on a scratch directory so the ordinary tests
// see only the embedded defaults and their own layers; the live tiers are the opposite
// case — the provider list and the credential they exercise live in the real home, and
// with the scratch home the cascade loads zero providers and every tier skips.
//
// GOA_IMAGE_LIVE_HOME names an alternate home when the machine under test keeps its
// configuration somewhere other than $HOME/.goa.
func liveRealHome(t *testing.T) string {
	t.Helper()
	home := os.Getenv("GOA_IMAGE_LIVE_HOME")
	if home == "" {
		resolved, err := os.UserHomeDir()
		if err != nil {
			t.Skipf("no home directory to read the real config from: %v", err)
		}
		home = resolved
	}
	// SetGoaHome outranks GOA_HOME, so a leftover --home override would defeat the env
	// var; clear it and restore whatever was there when the test ends.
	internal.SetGoaHome("")
	t.Cleanup(func() { internal.SetGoaHome("") })
	t.Setenv("GOA_HOME", home)
	return filepath.Join(home, ".goa")
}

// liveProject writes a project config layer and loads the real cascade over it, so the
// loader, the gate and the endpoint assembly all run as they do in a session. The home
// layer still applies: that is where the credential-bearing provider lives.
func liveProject(t *testing.T, layer string) (*config.Config, string) {
	t.Helper()
	liveRealHome(t)
	projectDir := t.TempDir()
	configDir := filepath.Join(projectDir, ".goa")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("mkdir project .goa: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(layer), 0o644); err != nil {
		t.Fatalf("write project config: %v", err)
	}
	cfg, err := config.NewCascadeLoader(projectDir, "", nil).Load()
	if err != nil {
		t.Fatalf("load config cascade: %v", err)
	}
	return cfg, projectDir
}

// liveSubsystems wires the real credential store into a subsystem set, so the gate
// resolves credentials exactly as a session does.
func liveSubsystems(t *testing.T, cfg *config.Config, projectDir string) *subsystems {
	t.Helper()
	pm := provider.NewProviderManager(cfg)
	store, err := auth.NewStore(liveAuthPath(cfg, projectDir))
	if err != nil {
		t.Skipf("no usable credential store (%v); run /login first", err)
	}
	pm.SetAuthStore(store)
	return &subsystems{
		cfg:          cfg,
		providerMgr:  pm,
		toolRegistry: tools.NewToolRegistry(),
		projectDir:   projectDir,
	}
}

// liveAuthPath is where the session's credentials live: the loaded config dir, else the
// home state directory, matching how the app attaches the store.
func liveAuthPath(cfg *config.Config, projectDir string) string {
	if cfg != nil && cfg.ConfigDir != "" {
		return filepath.Join(cfg.ConfigDir, "auth.json")
	}
	if home := internal.GoaHomeDir(); home != "" {
		return filepath.Join(home, "auth.json")
	}
	return filepath.Join(projectDir, ".goa", "auth.json")
}

// liveImageTool returns the registered tool, or skips when the gate is closed — on a
// machine with no image-capable provider there is nothing to verify, and a failure here
// would blame the code for the workspace.
func liveImageTool(t *testing.T, s *subsystems) *imagegen.Tool {
	t.Helper()
	if !s.refreshImageGenTool() {
		reason := imagegen.ImageGenAvailability(s.liveConfig(), s.imageGenCredentials())
		t.Skipf("image generation is unavailable here: %s", reason)
	}
	tool, ok := s.toolRegistry.Get(imagegen.ToolImageGen)
	if !ok {
		t.Fatal("the gate reported the tool available but nothing was registered")
	}
	typed, ok := tool.(*imagegen.Tool)
	if !ok {
		t.Fatalf("registered tool = %T, want *imagegen.Tool", tool)
	}
	return typed
}

// liveRef picks the model ref the tier must use: the pinned override, else the first ref
// whose provider talks to the given host family. Picking by host keeps the tiers from
// silently crossing: the codex tier must not fall back onto a paid route.
func liveRef(t *testing.T, s *subsystems, hostSuffix string) schema.ImageModelRef {
	t.Helper()
	if pinned := os.Getenv("GOA_IMAGE_LIVE_MODEL"); pinned != "" {
		set := imagegen.Evaluate(s.liveConfig(), s.imageGenCredentials()).Set
		ref, found, err := set.Find(pinned)
		if err != nil || !found {
			t.Fatalf("GOA_IMAGE_LIVE_MODEL=%q is not in the model set: %v", pinned, err)
		}
		return ref
	}
	for _, ref := range imagegen.Evaluate(s.liveConfig(), s.imageGenCredentials()).Set.Refs {
		endpoint, err := imagegen.EndpointFor(s.liveConfig(), ref, s.imageGenCredentials())
		if err != nil {
			continue
		}
		if strings.Contains(endpoint.BaseURL, hostSuffix) {
			return ref
		}
	}
	t.Skipf("no %s image route is configured here; set GOA_IMAGE_LIVE_MODEL to pick one", hostSuffix)
	return schema.ImageModelRef{}
}

// liveRefName is the form the tool accepts for the `model` argument and prints back:
// `provider/model`. ImageModelRef.String() is the diagnostic form and appends the
// protocol in brackets, which the set does not parse — passing it would be testing a
// spelling no caller uses.
func liveRefName(ref schema.ImageModelRef) string {
	return ref.Provider + "/" + ref.Model
}

// liveTimeout is the tool's own call budget, plus slack for connection setup, so the
// test never outlives the timeout the tool would enforce anyway.
func liveTimeout(cfg *config.Config) time.Duration {
	timeout := config.ImageGenConfig{}.Timeout()
	if cfg != nil {
		timeout = cfg.Tools.ImageGeneration.Timeout()
	}
	return timeout + 30*time.Second
}

// executeLive runs one generation and returns the raw result. It deliberately does
// NOT fail on error: the paid tier has to classify the failure first, because a key
// without a spend allowance is an environment precondition, not a defect.
func executeLive(t *testing.T, tool *imagegen.Tool, cfg *config.Config, args map[string]any) (agentic.ToolResult, error) {
	t.Helper()
	input, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshalling args: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), liveTimeout(cfg))
	defer cancel()
	return tool.ExecuteContextWithResult(ctx, string(input))
}

// runLive generates one image through the tool and returns the saved path.
func runLive(t *testing.T, tool *imagegen.Tool, cfg *config.Config, args map[string]any) (string, string) {
	t.Helper()
	result, callErr := executeLive(t, tool, cfg, args)
	if callErr != nil || result.Error != nil {
		err := callErr
		if err == nil {
			err = result.Error
		}
		t.Fatalf("generate_image failed: %v\noutput: %s", err, result.Output)
	}
	if len(result.Images) == 0 {
		t.Fatalf("no image path returned; output: %s", result.Output)
	}
	return result.Images[0], result.Output
}

// runPaidLive is runLive for the paid tier: when the key itself has no spend
// allowance the scenario skips instead of failing, because no code change can fix
// an account limit.
func runPaidLive(t *testing.T, tool *imagegen.Tool, cfg *config.Config, args map[string]any) (string, string) {
	t.Helper()
	result, callErr := executeLive(t, tool, cfg, args)
	if callErr != nil || result.Error != nil {
		reason := string(result.Output)
		if callErr != nil {
			reason = callErr.Error()
		}
		if strings.Contains(reason, string(schema.ImageErrorInsufficientQuota)) ||
			strings.Contains(reason, "insufficient_quota") ||
			strings.Contains(reason, "Key limit exceeded") {
			t.Skipf("the OpenRouter key has no spend allowance: %s", reason)
		}
		t.Fatalf("generate_image failed: %s", reason)
	}
	if len(result.Images) == 0 {
		t.Fatalf("no image path returned; output: %s", result.Output)
	}
	return result.Images[0], result.Output
}

// skipUnlessOpenRouterTier gates the paid tier on three explicit preconditions:
// the opt-in, the tier selector and a non-zero spend ceiling.
func skipUnlessOpenRouterTier(t *testing.T) {
	t.Helper()
	if os.Getenv("GOA_IMAGE_LIVE") != "1" {
		t.Skip("set GOA_IMAGE_LIVE=1 to run the live image generation tests")
	}
	if tier := strings.ToLower(os.Getenv("GOA_IMAGE_LIVE_TIER")); tier != "openrouter" && tier != "both" {
		t.Skip("set GOA_IMAGE_LIVE_TIER=openrouter (or both) to spend on the paid tier")
	}
	if limit := os.Getenv("GOA_IMAGE_LIVE_MAX_USD"); limit == "" || limit == "0" {
		t.Skip("set GOA_IMAGE_LIVE_MAX_USD to allow spending on this tier")
	}
}

// assertDecodableImage proves the bytes are an image this side can read: the formats the
// tool saves are the formats a viewer opens, and a shape change on the wire that produced
// text where bytes belong would show up here and nowhere else.
func assertDecodableImage(t *testing.T, path string) (format string, width, height int) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = file.Close() }()
	cfg, format, err := image.DecodeConfig(file)
	if err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Size() == 0 {
		t.Fatalf("%s is empty", path)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		t.Fatalf("%s has no usable dimensions: %dx%d", path, cfg.Width, cfg.Height)
	}
	return format, cfg.Width, cfg.Height
}

// TestLiveImageGenCodexOAuth is tier T1: the real cascade, the real gate, the real
// credential store and the real hosted-tool wire. It costs nothing on a Codex
// subscription and is the tier that must stay green.
func TestLiveImageGenCodexOAuth(t *testing.T) {
	if os.Getenv("GOA_IMAGE_LIVE") != "1" {
		t.Skip("set GOA_IMAGE_LIVE=1 to run the live image generation tests")
	}
	tier := strings.ToLower(os.Getenv("GOA_IMAGE_LIVE_TIER"))
	if tier == "openrouter" {
		t.Skip("GOA_IMAGE_LIVE_TIER excludes the codex tier")
	}

	cfg, projectDir := liveProject(t, `
tools:
  image_generation:
    enabled: true
    max_outputs: 1
`)
	s := liveSubsystems(t, cfg, projectDir)
	ref := liveRef(t, s, "chatgpt.com")
	if ref.API != schema.ApiOpenAIResponsesImages {
		t.Fatalf("codex route resolved to api %q, want %q", ref.API, schema.ApiOpenAIResponsesImages)
	}
	tool := liveImageTool(t, s)

	path, output := runLive(t, tool, s.liveConfig(), map[string]any{
		"prompt": "a single small red dot centred on a plain white background, flat vector style",
		"model":  liveRefName(ref),
	})

	format, width, height := assertDecodableImage(t, path)
	t.Logf("codex: %s (%dx%d, format %s)", path, width, height, format)
	for _, want := range []string{"Generated 1 image with " + liveRefName(ref), "x", "Saved: "} {
		if !strings.Contains(output, want) {
			t.Fatalf("output %q does not contain %q", output, want)
		}
	}
	if !strings.HasPrefix(format, "png") {
		t.Fatalf("format = %q, want the host's png", format)
	}
	if !strings.HasPrefix(path, projectDir) {
		t.Fatalf("saved path %q is outside the project %q", path, projectDir)
	}
}

// TestLiveImageGenOpenRouter is tier T2: the paid routes. It skips when the key is capped
// — a spend ceiling is a precondition of the environment, not a defect in the code — and
// it refuses to run without an explicit allowance.
func TestLiveImageGenOpenRouter(t *testing.T) {
	skipUnlessOpenRouterTier(t)

	cfg, projectDir := liveProject(t, `
tools:
  image_generation:
    enabled: true
    max_outputs: 1
`)
	s := liveSubsystems(t, cfg, projectDir)
	ref := liveRef(t, s, "openrouter")
	tool := liveImageTool(t, s)

	path, _ := runPaidLive(t, tool, s.liveConfig(), map[string]any{
		"prompt": "a single small blue square centred on a plain white background",
		"model":  liveRefName(ref),
	})
	format, width, height := assertDecodableImage(t, path)
	t.Logf("openrouter %s (%s): %s (%dx%d)", ref.String(), format, path, width, height)
}

// TestLiveImageGenRoutesResolve is the network-free rehearsal of both tiers: it proves the
// gate, the model set and the endpoint assembly agree with a real config before any byte
// is spent, so a live failure is a wire failure rather than a wiring one.
func TestLiveImageGenRoutesResolve(t *testing.T) {
	if os.Getenv("GOA_IMAGE_LIVE") != "1" {
		t.Skip("set GOA_IMAGE_LIVE=1 to run the live image generation tests")
	}
	cfg, projectDir := liveProject(t, `
tools:
  image_generation:
    enabled: true
`)
	s := liveSubsystems(t, cfg, projectDir)
	if !s.refreshImageGenTool() {
		t.Skipf("image generation is unavailable here: %s",
			imagegen.ImageGenAvailability(s.liveConfig(), s.imageGenCredentials()))
	}
	for _, ref := range imagegen.Evaluate(s.liveConfig(), s.imageGenCredentials()).Set.Refs {
		endpoint, err := imagegen.EndpointFor(s.liveConfig(), ref, s.imageGenCredentials())
		if err != nil {
			t.Fatalf("EndpointFor(%s) error: %v", ref.String(), err)
		}
		if _, ok := images.GetImageProvider(ref.API); !ok {
			t.Fatalf("ref %s resolved to api %q with no registered codec", ref.String(), ref.API)
		}
		if endpoint.APIKey == "" {
			t.Fatalf("ref %s resolved no credential", ref.String())
		}
		account := endpoint.Header(schema.CodexAccountHeader)
		t.Logf("%s api=%s base=%s account=%q", ref.String(), ref.API, endpoint.BaseURL, account)
		if strings.Contains(endpoint.BaseURL, "chatgpt.com") && account == "" {
			t.Fatalf("ref %s is a Codex route without a chatgpt-account-id header", ref.String())
		}
	}
}
