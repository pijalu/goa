// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"fmt"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ToolImageGen is the tool name: what the model calls, what the policy seams
// recognise, and what the docs list.
const ToolImageGen = "generate_image"

// params is the tool's argument set (§8). It is a plain struct so the schema and
// the parser cannot drift: buildSchema reads the same tags the parser does.
type params struct {
	Prompt       string   `json:"prompt"`
	Images       []string `json:"images,omitempty"`
	Path         string   `json:"path,omitempty"`
	Model        string   `json:"model,omitempty"`
	Aspect       string   `json:"aspect,omitempty"`
	Resolution   string   `json:"resolution,omitempty"`
	Size         string   `json:"size,omitempty"`
	OutputFormat string   `json:"output_format,omitempty"`
	Background   string   `json:"background,omitempty"`
	N            int      `json:"n,omitempty"`
}

// Count is the requested image count, defaulting to one.
func (p params) Count() int {
	if p.N <= 0 {
		return 1
	}
	return p.N
}

// validate checks everything that can be decided before the first network byte or
// the first directory creation (§9 step 1). Ordering matters: the cheapest and
// most obvious mistake is reported first, and every message names the fix.
func (p params) validate(cfg *config.Config) *internal.ToolError {
	ig := cfg.Tools.ImageGeneration
	if strings.TrimSpace(p.Prompt) == "" {
		return errInvalidInput("prompt is empty", "describe the image to create (subject, style, composition)")
	}
	if len(p.Images) > ig.MaxInputImagesOrDefault() {
		return errInvalidInput(
			fmt.Sprintf("%d input images exceed the configured limit of %d", len(p.Images), ig.MaxInputImagesOrDefault()),
			"pass fewer images or raise tools.image_generation.max_input_images")
	}
	if p.N < 0 {
		return errInvalidInput(fmt.Sprintf("n must be at least 1 (got %d)", p.N), "omit n for a single image")
	}
	if p.Count() > ig.MaxOutputsOrDefault() {
		return errInvalidInput(
			fmt.Sprintf("n=%d exceeds the configured maximum of %d", p.N, ig.MaxOutputsOrDefault()),
			"ask for fewer images or raise tools.image_generation.max_outputs")
	}
	if err := p.validateShape(); err != nil {
		return err
	}
	return p.validateBackground()
}

// validateBackground checks the optional background mode against its enum.
func (p params) validateBackground() *internal.ToolError {
	if p.Background == "" || images.ValidBackground(p.Background) {
		return nil
	}
	return errInvalidInput(
		fmt.Sprintf("background %q is not one of auto, opaque, transparent", p.Background),
		"omit background to take the provider default")
}

// validateShape checks the geometry arguments against their enums and against each
// other: a native size and a computed shape are two answers to one question.
func (p params) validateShape() *internal.ToolError {
	if p.Size != "" && (p.Aspect != "" || p.Resolution != "") {
		return errInvalidInput("size cannot be combined with aspect or resolution",
			"pass either an exact size (WIDTHxHEIGHT) or an aspect/resolution pair")
	}
	if p.Aspect != "" && !images.ValidAspect(p.Aspect) {
		return errInvalidInput(
			fmt.Sprintf("aspect %q is not one of %s", p.Aspect, strings.Join(images.Aspects, ", ")),
			"use one of the listed ratios")
	}
	if p.Resolution != "" && !images.ValidResolution(p.Resolution) {
		return errInvalidInput(
			fmt.Sprintf("resolution %q is not one of %s", p.Resolution, strings.Join(images.Resolutions, ", ")),
			"use one of the listed tiers")
	}
	if p.OutputFormat != "" && !images.ValidFormat(p.OutputFormat) {
		return errInvalidInput(
			fmt.Sprintf("output_format %q is not one of png, jpeg, webp", p.OutputFormat),
			"omit output_format to take the provider default")
	}
	return nil
}

// applyDefaults fills the shape defaults from config so a codec always has a
// complete request. It never overrides a value the model set, and it leaves a
// native size alone: a size and a computed shape are two answers to one question.
//
// A default the selected route cannot honour is not applied. The default is the
// tool's suggestion, not a user request: sending it to a route that only accepts
// `size` would make every call fail with `unsupported_option` before the user ever
// chose a shape (§7.8 rejects what the *caller* asked for; it must not reject what
// the tool volunteered). An explicitly passed value is still validated and still
// fails closed.
func (p params) applyDefaults(cfg *config.Config, caps schema.ImageCapabilities) params {
	ig := cfg.Tools.ImageGeneration
	if p.Aspect == "" && p.Size == "" && caps.Aspect {
		p.Aspect = ig.AspectOrDefault()
	}
	if p.Resolution == "" && p.Size == "" && caps.Resolution {
		p.Resolution = ig.ResolutionOrDefault()
	}
	return p
}

// request converts the parsed params into the protocol-neutral request the codecs
// take. The input specs are already authorised and absolutised by the caller, so
// nothing here can point outside the jail. Nothing in schema knows about JSON tags
// or config.
func (p params) request(ref schema.ImageModelRef, specs []schema.ImageAssetSpec) schema.ImageRequest {
	return schema.ImageRequest{
		Model:        ref.Model,
		Prompt:       strings.TrimSpace(p.Prompt),
		Images:       specs,
		N:            p.Count(),
		Aspect:       p.Aspect,
		Resolution:   p.Resolution,
		Size:         p.Size,
		OutputFormat: p.OutputFormat,
		Background:   p.Background,
	}
}

// errInvalidInput is the shape every parameter problem takes.
func errInvalidInput(detail, hint string) *internal.ToolError {
	return &internal.ToolError{Tool: ToolImageGen, Type: "invalid_input", Detail: detail, HintText: hint}
}
