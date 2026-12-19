// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package config

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/images"
)

// Image generation defaults. They live here, in Go, and the embedded
// default.yaml repeats them so the user can read them. Two copies mean drift is
// possible, so a test asserts the YAML block resolves to exactly these values —
// do not "fix" a mismatch by editing the test.
const (
	// DefaultImageGenOutputDir is where generated images land when the user does
	// not choose a directory.
	DefaultImageGenOutputDir = "generated-images"
	// DefaultImageGenSaveRoot writes under the project by default.
	DefaultImageGenSaveRoot = "project"
	// DefaultImageGenMaxOutputs is the per-call image count when unset.
	DefaultImageGenMaxOutputs = 1
	// DefaultImageGenMaxInputImages bounds the reference/edit inputs per call.
	DefaultImageGenMaxInputImages = 4
	// DefaultImageGenMaxInputBytes bounds one input image (20 MiB).
	DefaultImageGenMaxInputBytes = 20 << 20
	// DefaultImageGenTimeout is the wall-clock budget for one provider call.
	DefaultImageGenTimeout = 180 * time.Second
	// DefaultImageGenDownloadTimeout bounds fetching a remote input image.
	DefaultImageGenDownloadTimeout = 30 * time.Second
	// DefaultImageGenOverwrite is the collision policy when unset.
	DefaultImageGenOverwrite = "ask"
	// DefaultImageGenAspect and DefaultImageGenResolution are the shape defaults.
	DefaultImageGenAspect     = "1:1"
	DefaultImageGenResolution = "1K"
	imageGenMaxOutputsCeiling = 4
	imageGenMinTimeoutSeconds = 5
	imageGenSaveRootProject   = "project"
	imageGenSaveRootSession   = "session"
	imageGenOverwriteAsk      = "ask"
	imageGenOverwriteAlways   = "always"
	imageGenOverwriteNever    = "never"
)

// ImageGenMaxOutputsCeiling is the largest max_outputs the tool accepts. Exported
// so the config surfaces bound the value with the same number the validator and
// the tool use, instead of hard-coding a second copy that can drift.
func ImageGenMaxOutputsCeiling() int { return imageGenMaxOutputsCeiling }

// ImageGenConfig controls the generate_image tool.
//
// Three fields decide the *model set* (specs/image-generation-plan.md §10.1);
// none of them decide whether the tool exists — that is the provider capability
// gate (§6.1). An empty Models list is therefore not a broken configuration: it
// means "discover".
//
// Enabled and AutoDetect are tri-state pointers, not bools. The tool is ON by
// default, and a `bool` merged with a "non-zero wins" rule turns an explicit
// `enabled: false` from a higher cascade layer into a no-op — the same trap
// documented on Sessions.Retention (§9.1). nil means "not stated here".
type ImageGenConfig struct {
	// Enabled is the master switch for the tool. nil = true; an explicit false
	// in any cascade layer turns the tool off.
	Enabled *bool `yaml:"enabled,omitempty"`
	// AutoDetect fills the model set from the configured providers when Models
	// is empty. nil = true.
	AutoDetect *bool `yaml:"auto_detect,omitempty"`
	// Models is the optional explicit set of "provider/model" refs. Non-empty
	// REPLACES detection; entry 0 is the default (§10.1), and the order is also
	// the fallback order: a model that refuses a call before any billable work
	// (spent key, refused credential, throttle) hands the request to the next
	// entry, with the substitution named in the result.
	Models []string `yaml:"models,omitempty"`
	// DisabledModels subtracts from whatever the set would otherwise be,
	// including an explicit Models list. Accepts "provider/model", "provider/*"
	// or "provider". Explicit off wins.
	DisabledModels []string `yaml:"disabled_models,omitempty"`
	// OutputDir is where images are written, relative to the project by default.
	OutputDir string `yaml:"output_dir,omitempty"`
	// SaveRoot is "project" (default) or "session".
	SaveRoot string `yaml:"save_root,omitempty"`
	// MaxOutputs is the per-call image count bound.
	MaxOutputs int `yaml:"max_outputs,omitempty"`
	// MaxInputImages bounds the number of edit/reference inputs.
	MaxInputImages int `yaml:"max_input_images,omitempty"`
	// MaxInputBytes bounds one input image in bytes.
	MaxInputBytes int `yaml:"max_input_bytes,omitempty"`
	// TimeoutSeconds is the provider call budget.
	TimeoutSeconds int `yaml:"timeout_seconds,omitempty"`
	// DownloadTimeoutSeconds bounds fetching a remote input image.
	DownloadTimeoutSeconds int `yaml:"download_timeout_seconds,omitempty"`
	// Jail is the image-path jail: nil inherits the tools jail, an explicit
	// value overrides it for image paths only.
	Jail *bool `yaml:"jail,omitempty"`
	// Overwrite is "ask" (default), "always" or "never".
	Overwrite string `yaml:"overwrite,omitempty"`
	// DefaultAspect and DefaultResolution are the shape used when the model
	// names neither.
	DefaultAspect     string `yaml:"default_aspect,omitempty"`
	DefaultResolution string `yaml:"default_resolution,omitempty"`
	// ImageCostUSD is an optional per-image price for the cost line. 0 = unknown.
	ImageCostUSD float64 `yaml:"image_cost_usd,omitempty"`
}

// ImageGenEnabled reports whether the tool may be offered. The embedded default
// sets true; a user who wants it off writes `enabled: false`.
//
// Note the deliberate absence of a second switch: `tools.enabled.image_generation`
// would be a redundant kill path that can disagree with this one (§5.1).
func (c ImageGenConfig) ImageGenEnabled() bool { return c.Enabled == nil || *c.Enabled }

// AutoDetectOrDefault reports whether discovery fills the model set.
func (c ImageGenConfig) AutoDetectOrDefault() bool {
	return c.AutoDetect == nil || *c.AutoDetect
}

// OutputDirOrDefault is the directory generated images are written under.
func (c ImageGenConfig) OutputDirOrDefault() string {
	if c.OutputDir == "" {
		return DefaultImageGenOutputDir
	}
	return c.OutputDir
}

// SaveRootOrDefault is "project" or "session".
func (c ImageGenConfig) SaveRootOrDefault() string {
	if c.SaveRoot == "" {
		return DefaultImageGenSaveRoot
	}
	return c.SaveRoot
}

// MaxOutputsOrDefault is the per-call image count bound.
func (c ImageGenConfig) MaxOutputsOrDefault() int {
	if c.MaxOutputs == 0 {
		return DefaultImageGenMaxOutputs
	}
	return c.MaxOutputs
}

// MaxInputImagesOrDefault bounds the reference/edit inputs per call.
func (c ImageGenConfig) MaxInputImagesOrDefault() int {
	if c.MaxInputImages == 0 {
		return DefaultImageGenMaxInputImages
	}
	return c.MaxInputImages
}

// MaxInputBytesOrDefault bounds one input image in bytes.
func (c ImageGenConfig) MaxInputBytesOrDefault() int {
	if c.MaxInputBytes == 0 {
		return DefaultImageGenMaxInputBytes
	}
	return c.MaxInputBytes
}

// Timeout is the provider call budget.
func (c ImageGenConfig) Timeout() time.Duration {
	if c.TimeoutSeconds == 0 {
		return DefaultImageGenTimeout
	}
	return time.Duration(c.TimeoutSeconds) * time.Second
}

// DownloadTimeout bounds fetching a remote input image.
func (c ImageGenConfig) DownloadTimeout() time.Duration {
	if c.DownloadTimeoutSeconds == 0 {
		return DefaultImageGenDownloadTimeout
	}
	return time.Duration(c.DownloadTimeoutSeconds) * time.Second
}

// JailSetting returns the explicit jail override and whether one was stated.
// An unstated jail inherits the tools policy, which is why this is not a bool.
func (c ImageGenConfig) JailSetting() (enabled bool, stated bool) {
	if c.Jail == nil {
		return false, false
	}
	return *c.Jail, true
}

// OverwriteOrDefault is the collision policy.
func (c ImageGenConfig) OverwriteOrDefault() string {
	if c.Overwrite == "" {
		return DefaultImageGenOverwrite
	}
	return c.Overwrite
}

// AspectOrDefault is the shape used when the model names no aspect.
func (c ImageGenConfig) AspectOrDefault() string {
	if c.DefaultAspect == "" {
		return DefaultImageGenAspect
	}
	return c.DefaultAspect
}

// ResolutionOrDefault is the tier used when the model names no resolution.
func (c ImageGenConfig) ResolutionOrDefault() string {
	if c.DefaultResolution == "" {
		return DefaultImageGenResolution
	}
	return c.DefaultResolution
}

// ParseModelRefs parses the configured model set, keeping the priority order.
func (c ImageGenConfig) ParseModelRefs() ([]images.ModelRefSpec, error) {
	return images.ParseModelRefs(c.Models)
}

// ParseDisabledModels parses the disable list.
func (c ImageGenConfig) ParseDisabledModels() ([]images.DisablePattern, error) {
	return images.ParseDisablePatterns(c.DisabledModels)
}

// mergeImageGen merges the image-generation block field by field. Pointers and
// slices copy only when stated, so an explicit `enabled: false` or an empty
// `models: []` means what it says while an unstated field keeps the lower
// layer's value.
func mergeImageGen(dst, src *ImageGenConfig) {
	mergeNonZeroScalars(reflect.ValueOf(dst).Elem(), reflect.ValueOf(src).Elem())
}

// validateImageGeneration rejects image-generation settings that would fail
// later, at the worst possible moment: after the call was billed. An empty
// `models` list is deliberately NOT an error — it means "discover" (§10.1) —
// while a malformed or duplicated entry is, because a typo there silently
// selects the wrong model.
func (c *Config) validateImageGeneration(ve *internal.ValidationError) {
	ig := c.Tools.ImageGeneration
	validateImageGenLimits(ig, ve)
	validateImageGenPolicy(ig, ve)
	validateImageGenShape(ig, ve)
	validateImageGenModels(ig, ve)
}

// validateImageGenLimits checks the numeric bounds. Zero means "use the
// default", so only negative values and the too-small timeout are rejected.
func validateImageGenLimits(ig ImageGenConfig, ve *internal.ValidationError) {
	if ig.MaxOutputs < 0 || ig.MaxOutputs > imageGenMaxOutputsCeiling {
		ve.Add(fmt.Sprintf("tools.image_generation.max_outputs: must be between 1 and %d (got %d)", imageGenMaxOutputsCeiling, ig.MaxOutputs))
	}
	if ig.MaxInputImages < 0 {
		ve.Add(fmt.Sprintf("tools.image_generation.max_input_images: must be a non-negative integer (got %d)", ig.MaxInputImages))
	}
	if ig.MaxInputBytes < 0 {
		ve.Add(fmt.Sprintf("tools.image_generation.max_input_bytes: must be a non-negative integer (got %d)", ig.MaxInputBytes))
	}
	if ig.TimeoutSeconds != 0 && ig.TimeoutSeconds < imageGenMinTimeoutSeconds {
		ve.Add(fmt.Sprintf("tools.image_generation.timeout_seconds: must be at least %d seconds (got %d)", imageGenMinTimeoutSeconds, ig.TimeoutSeconds))
	}
	if ig.DownloadTimeoutSeconds < 0 {
		ve.Add(fmt.Sprintf("tools.image_generation.download_timeout_seconds: must be a non-negative integer (got %d)", ig.DownloadTimeoutSeconds))
	}
	if ig.ImageCostUSD < 0 {
		ve.Add(fmt.Sprintf("tools.image_generation.image_cost_usd: must be non-negative (got %g)", ig.ImageCostUSD))
	}
}

// validateImageGenPolicy checks the enum-shaped policy fields and the output
// directory, which may not climb out of the project when it is relative.
func validateImageGenPolicy(ig ImageGenConfig, ve *internal.ValidationError) {
	switch ig.OverwriteOrDefault() {
	case imageGenOverwriteAsk, imageGenOverwriteAlways, imageGenOverwriteNever:
	default:
		ve.Add(fmt.Sprintf("tools.image_generation.overwrite: must be one of %q, %q or %q (got %q)",
			imageGenOverwriteAsk, imageGenOverwriteAlways, imageGenOverwriteNever, ig.Overwrite))
	}
	switch ig.SaveRootOrDefault() {
	case imageGenSaveRootProject, imageGenSaveRootSession:
	default:
		ve.Add(fmt.Sprintf("tools.image_generation.save_root: must be %q or %q (got %q)",
			imageGenSaveRootProject, imageGenSaveRootSession, ig.SaveRoot))
	}
	if dir := ig.OutputDir; dir != "" && !filepath.IsAbs(dir) {
		if cleaned := filepath.Clean(dir); cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
			ve.Add(fmt.Sprintf("tools.image_generation.output_dir: must stay inside the project (got %q)", dir))
		}
	}
}

// validateImageGenShape checks the shape defaults against the same enums the
// tool schema publishes: a default the tool would reject would fail every call
// that omits the argument.
func validateImageGenShape(ig ImageGenConfig, ve *internal.ValidationError) {
	if aspect := ig.DefaultAspect; aspect != "" && !images.ValidAspect(aspect) {
		ve.Add(fmt.Sprintf("tools.image_generation.default_aspect: must be one of %s (got %q)",
			strings.Join(images.Aspects, ", "), aspect))
	}
	if resolution := ig.DefaultResolution; resolution != "" && !images.ValidResolution(resolution) {
		ve.Add(fmt.Sprintf("tools.image_generation.default_resolution: must be one of %s (got %q)",
			strings.Join(images.Resolutions, ", "), resolution))
	}
}

// validateImageGenModels checks both model lists. Duplicates are rejected
// because the list is a priority order: two equal entries make it ambiguous.
func validateImageGenModels(ig ImageGenConfig, ve *internal.ValidationError) {
	if _, err := ig.ParseModelRefs(); err != nil {
		ve.Add(fmt.Sprintf("tools.image_generation.models: %v", err))
	}
	if _, err := ig.ParseDisabledModels(); err != nil {
		ve.Add(fmt.Sprintf("tools.image_generation.disabled_models: %v", err))
	}
}
