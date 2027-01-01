// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"github.com/pijalu/goa/internal/testenv"
	"strings"
	"testing"
	"time"
)

// effectiveImageGen is the resolved view of the block: every accessor applied,
// so a whole configuration can be checked with one comparison instead of a chain
// of ifs that has to be extended field by field.
type effectiveImageGen struct {
	enabled         bool
	autoDetect      bool
	outputDir       string
	saveRoot        string
	maxOutputs      int
	maxInputImages  int
	maxInputBytes   int
	timeout         time.Duration
	downloadTimeout time.Duration
	jailStated      bool
	jailEnabled     bool
	overwrite       string
	aspect          string
	resolution      string
	costUSD         float64
	models          int
	disabledModels  int
}

// resolveImageGen applies every accessor once.
func resolveImageGen(ig ImageGenConfig) effectiveImageGen {
	jailEnabled, jailStated := ig.JailSetting()
	return effectiveImageGen{
		enabled:         ig.ImageGenEnabled(),
		autoDetect:      ig.AutoDetectOrDefault(),
		outputDir:       ig.OutputDirOrDefault(),
		saveRoot:        ig.SaveRootOrDefault(),
		maxOutputs:      ig.MaxOutputsOrDefault(),
		maxInputImages:  ig.MaxInputImagesOrDefault(),
		maxInputBytes:   ig.MaxInputBytesOrDefault(),
		timeout:         ig.Timeout(),
		downloadTimeout: ig.DownloadTimeout(),
		jailStated:      jailStated,
		jailEnabled:     jailEnabled,
		overwrite:       ig.OverwriteOrDefault(),
		aspect:          ig.AspectOrDefault(),
		resolution:      ig.ResolutionOrDefault(),
		costUSD:         ig.ImageCostUSD,
		models:          len(ig.Models),
		disabledModels:  len(ig.DisabledModels),
	}
}

// imageGenDefaults is what a fresh install must behave like.
func imageGenDefaults() effectiveImageGen {
	return effectiveImageGen{
		enabled:         true,
		autoDetect:      true,
		outputDir:       DefaultImageGenOutputDir,
		saveRoot:        DefaultImageGenSaveRoot,
		maxOutputs:      DefaultImageGenMaxOutputs,
		maxInputImages:  DefaultImageGenMaxInputImages,
		maxInputBytes:   DefaultImageGenMaxInputBytes,
		timeout:         DefaultImageGenTimeout,
		downloadTimeout: DefaultImageGenDownloadTimeout,
		overwrite:       DefaultImageGenOverwrite,
		aspect:          DefaultImageGenAspect,
		resolution:      DefaultImageGenResolution,
	}
}

// loadImageGen loads the cascade with an empty home, i.e. the embedded defaults.
func loadImageGen(t *testing.T) ImageGenConfig {
	t.Helper()
	home := t.TempDir()
	testenv.Home(t, home)
	t.Setenv("USERPROFILE", home)
	cfg, err := NewCascadeLoader(t.TempDir(), "", nil).Load()
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	return cfg.Tools.ImageGeneration
}

// TestImageGenDefaultsMirrorEmbeddedConfig pins the two copies of the defaults
// against each other: config/configs/default.yaml exists so the user can read the
// numbers, and the Go accessors are what the code uses. If they drift, a fresh
// install behaves differently from what the shipped file promises, and the
// difference is invisible until someone reads the YAML and believes it.
func TestImageGenDefaultsMirrorEmbeddedConfig(t *testing.T) {
	got := resolveImageGen(loadImageGen(t))
	if got != imageGenDefaults() {
		t.Fatalf("embedded defaults resolve to\n %+v\nwant\n %+v", got, imageGenDefaults())
	}
}

// TestImageGenAccessorsApplyDefaults pins every accessor's fallback, so a config
// file that omits the section entirely behaves exactly like the shipped one.
func TestImageGenAccessorsApplyDefaults(t *testing.T) {
	var ig ImageGenConfig
	if got := resolveImageGen(ig); got != imageGenDefaults() {
		t.Fatalf("zero block resolves to\n %+v\nwant\n %+v", got, imageGenDefaults())
	}
	if refs, err := ig.ParseModelRefs(); err != nil || len(refs) != 0 {
		t.Fatalf("zero block model set = %v, %v", refs, err)
	}
}

// TestImageGenMergeExplicitOffWins is the regression test for the tri-state
// design: a shipped `enabled: true` must not survive a project-layer
// `enabled: false`. With a plain bool and a "non-zero wins" merge, the explicit
// off would be silently dropped and the tool would stay on.
func TestImageGenMergeExplicitOffWins(t *testing.T) {
	base := ImageGenConfig{Enabled: boolPtr(true), AutoDetect: boolPtr(true),
		Models: []string{"openai/gpt-image-1"}, OutputDir: "generated-images", MaxOutputs: 2}
	override := ImageGenConfig{Enabled: boolPtr(false), AutoDetect: boolPtr(false),
		Models: []string{"openrouter/google/gemini-3-pro-image"}}

	cfg := &Config{Tools: ToolsConfig{ImageGeneration: base}}
	cfg.DeepMerge(&Config{Tools: ToolsConfig{ImageGeneration: override}})

	got := cfg.Tools.ImageGeneration
	if got.ImageGenEnabled() {
		t.Fatal("an explicit enabled: false must disable the tool")
	}
	if got.AutoDetectOrDefault() {
		t.Fatal("an explicit auto_detect: false must be kept")
	}
	if len(got.Models) != 1 || got.Models[0] != "openrouter/google/gemini-3-pro-image" {
		t.Fatalf("models = %v, want the higher layer's list verbatim", got.Models)
	}
	if got.OutputDir != "generated-images" || got.MaxOutputs != 2 {
		t.Fatalf("unstated fields must keep the lower layer: %+v", got)
	}
}

// TestImageGenMergeKeepsUnstated covers the other direction: a layer that only
// touches one field must not zero the rest.
func TestImageGenMergeKeepsUnstated(t *testing.T) {
	base := ImageGenConfig{Enabled: boolPtr(true), OutputDir: "shots", TimeoutSeconds: 240,
		DefaultAspect: "16:9", ImageCostUSD: 0.04}
	cfg := &Config{Tools: ToolsConfig{ImageGeneration: base}}
	cfg.DeepMerge(&Config{Tools: ToolsConfig{ImageGeneration: ImageGenConfig{MaxOutputs: 3}}})

	got := cfg.Tools.ImageGeneration
	if !got.ImageGenEnabled() || got.OutputDir != "shots" || got.TimeoutSeconds != 240 {
		t.Fatalf("unstated fields were zeroed: %+v", got)
	}
	if got.DefaultAspect != "16:9" || got.ImageCostUSD != 0.04 || got.MaxOutputs != 3 {
		t.Fatalf("merge result = %+v", got)
	}
}

// TestValidateImageGenerationAcceptsDefaults keeps the shipped configuration
// valid: a default that fails its own validator would break every install.
func TestValidateImageGenerationAcceptsDefaults(t *testing.T) {
	cfg := &Config{Tools: ToolsConfig{ImageGeneration: ImageGenConfig{
		Enabled: boolPtr(true), AutoDetect: boolPtr(true),
		Models:         []string{"openai/gpt-image-1", "openrouter/google/gemini-3-pro-image"},
		DisabledModels: []string{"recraft", "openai/dall-e-2"},
		OutputDir:      DefaultImageGenOutputDir, SaveRoot: DefaultImageGenSaveRoot,
		MaxOutputs: 2, MaxInputImages: 4, MaxInputBytes: DefaultImageGenMaxInputBytes,
		TimeoutSeconds: 180, DownloadTimeoutSeconds: 30, Overwrite: DefaultImageGenOverwrite,
		DefaultAspect: DefaultImageGenAspect, DefaultResolution: DefaultImageGenResolution,
		ImageCostUSD: 0.04,
	}}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate() error: %v", err)
	}
}

// TestValidateImageGenerationRejects pins each rejection with the config key it
// must name, so the user can find the field from the message alone.
func TestValidateImageGenerationRejects(t *testing.T) {
	cases := []struct {
		name string
		ig   ImageGenConfig
		want string
	}{
		{"too many outputs", ImageGenConfig{MaxOutputs: 5}, "tools.image_generation.max_outputs"},
		{"negative outputs", ImageGenConfig{MaxOutputs: -1}, "tools.image_generation.max_outputs"},
		{"negative inputs", ImageGenConfig{MaxInputImages: -1}, "tools.image_generation.max_input_images"},
		{"negative bytes", ImageGenConfig{MaxInputBytes: -1}, "tools.image_generation.max_input_bytes"},
		{"short timeout", ImageGenConfig{TimeoutSeconds: 4}, "tools.image_generation.timeout_seconds"},
		{"negative download timeout", ImageGenConfig{DownloadTimeoutSeconds: -1}, "tools.image_generation.download_timeout_seconds"},
		{"negative cost", ImageGenConfig{ImageCostUSD: -0.01}, "tools.image_generation.image_cost_usd"},
		{"bad overwrite", ImageGenConfig{Overwrite: "maybe"}, "tools.image_generation.overwrite"},
		{"bad save root", ImageGenConfig{SaveRoot: "tmp"}, "tools.image_generation.save_root"},
		{"escaping output dir", ImageGenConfig{OutputDir: "../outside"}, "tools.image_generation.output_dir"},
		{"bare parent output dir", ImageGenConfig{OutputDir: ".."}, "tools.image_generation.output_dir"},
		{"bad aspect", ImageGenConfig{DefaultAspect: "5:4"}, "tools.image_generation.default_aspect"},
		{"bad resolution", ImageGenConfig{DefaultResolution: "3K"}, "tools.image_generation.default_resolution"},
		{"malformed model", ImageGenConfig{Models: []string{"gpt-image-1"}}, "tools.image_generation.models"},
		{"wildcard model", ImageGenConfig{Models: []string{"openai/*"}}, "tools.image_generation.models"},
		{"duplicate model", ImageGenConfig{Models: []string{"openai/gpt-image-1", "openai/gpt-image-1"}}, "tools.image_generation.models"},
		{"malformed disable", ImageGenConfig{DisabledModels: []string{"*/x"}}, "tools.image_generation.disabled_models"},
		{"duplicate disable", ImageGenConfig{DisabledModels: []string{"recraft", "recraft/*"}}, "tools.image_generation.disabled_models"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{Tools: ToolsConfig{ImageGeneration: tc.ig}}
			err := cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() accepted %+v", tc.ig)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want it to name %q", err, tc.want)
			}
		})
	}
}

// TestImageGenJailOverride pins that an explicit jail setting is reported as
// stated, including false — the value a plain bool could not express.
func TestImageGenJailOverride(t *testing.T) {
	enabled, stated := ImageGenConfig{Jail: boolPtr(false)}.JailSetting()
	if !stated || enabled {
		t.Fatalf("JailSetting() = %v, %v; want false, true", enabled, stated)
	}
}

// TestImageGenDeepCopyIsolatesLists keeps a copied config from sharing the model
// lists with its source: a caller that appends to one must not edit the other.
func TestImageGenDeepCopyIsolatesLists(t *testing.T) {
	original := &Config{Tools: ToolsConfig{ImageGeneration: ImageGenConfig{
		Enabled: boolPtr(true), Models: []string{"openai/gpt-image-1"}, DisabledModels: []string{"recraft"},
	}}}
	copied := original.DeepCopy()
	copied.Tools.ImageGeneration.Models[0] = "openrouter/x"
	copied.Tools.ImageGeneration.DisabledModels[0] = "zai"
	*copied.Tools.ImageGeneration.Enabled = false

	if original.Tools.ImageGeneration.Models[0] != "openai/gpt-image-1" {
		t.Fatal("copied models list aliases the original")
	}
	if original.Tools.ImageGeneration.DisabledModels[0] != "recraft" {
		t.Fatal("copied disabled list aliases the original")
	}
	if !original.Tools.ImageGeneration.ImageGenEnabled() {
		t.Fatal("copied Enabled pointer aliases the original")
	}
}
