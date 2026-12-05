// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// ParamDescriptor is one host-published parameter descriptor, in the shape
// OpenRouter uses: `{"type":"enum","values":[…]}`,
// `{"type":"range","min":1,"max":6}`, `{"type":"boolean"}`. Extra fields
// (`min_edge`, `max_pixels`) describe how a size should be computed, not what
// values are accepted, so they are ignored here on purpose.
type ParamDescriptor struct {
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
	Min    *int     `json:"min,omitempty"`
	Max    *int     `json:"max,omitempty"`
}

// Spec normalizes a host descriptor into the protocol-neutral ParamSpec. An
// unrecognised type becomes ParamOpen: the host said the parameter exists, and
// rejecting values it accepts would be worse than deferring the domain to the
// host's own error.
func (d ParamDescriptor) Spec() schema.ParamSpec {
	switch strings.ToLower(strings.TrimSpace(d.Type)) {
	case "enum":
		return schema.ParamSpec{Kind: schema.ParamEnum, Values: d.Values}
	case "range", "integer":
		spec := schema.ParamSpec{Kind: schema.ParamRange}
		if d.Min != nil {
			spec.Min = *d.Min
		}
		if d.Max != nil {
			spec.Max = *d.Max
		}
		return spec
	case "boolean":
		// Not ParamBool: measured on OpenRouter, this flag sits on `seed` (an
		// integer) and `size` (a pixel string) and marks presence only (§7.9).
		return schema.ParamSpec{Kind: schema.ParamOpen}
	default:
		return schema.ParamSpec{Kind: schema.ParamOpen}
	}
}

// ParseParamDescriptors converts a host's `supported_parameters` map into the
// normalized domain map. An empty or malformed map yields nil, which callers
// treat as "unknown" (fail closed for options the caller set explicitly).
func ParseParamDescriptors(raw map[string]json.RawMessage) map[string]schema.ParamSpec {
	if len(raw) == 0 {
		return nil
	}
	params := make(map[string]schema.ParamSpec, len(raw))
	for key, blob := range raw {
		var descriptor ParamDescriptor
		if err := json.Unmarshal(blob, &descriptor); err != nil {
			// A descriptor we cannot read still means "the parameter exists".
			params[key] = schema.OpenParam()
			continue
		}
		params[key] = descriptor.Spec()
	}
	return params
}

// Option is one caller-supplied parameter value awaiting validation. The tool
// layer builds these from its arguments; keeping the shape generic means a new
// option needs no new validation code, only a new entry.
type Option struct {
	// Key is the wire parameter name, e.g. "aspect_ratio".
	Key string
	// Value is the value as the caller gave it.
	Value string
	// Param is the descriptor key to look up in ImageCapabilities.Params. Empty
	// means "same as Key" — the two differ when a route's vocabulary and the
	// host's descriptor name diverge (OpenRouter's `resolution` vs a model that
	// publishes `image_size`).
	Param string
}

// ValidateOptions checks options against a model's published domain and returns
// the first violation as an `unsupported_option` ImageError naming the accepted
// domain (§7.8). It runs before a byte goes out, so a wrong knob costs nothing.
//
// Fail-closed rule: when caps.Params is nil the host published nothing, and an
// explicitly set option cannot be checked — that is the caller's decision, not
// this function's, so nil params accept everything and a non-nil map with a
// missing key rejects.
func ValidateOptions(provider string, options []Option, caps schema.ImageCapabilities) *schema.ImageError {
	if len(options) == 0 || caps.Params == nil {
		return nil
	}
	for _, option := range options {
		if strings.TrimSpace(option.Value) == "" {
			continue
		}
		key := option.Param
		if key == "" {
			key = option.Key
		}
		spec, ok := caps.Params[key]
		if !ok {
			return &schema.ImageError{
				Kind:     schema.ImageErrorUnsupportedOption,
				Provider: provider,
				Option:   option.Key,
				Accepted: describeAlternatives(caps.Params),
			}
		}
		if !spec.Accepts(option.Value) {
			return &schema.ImageError{
				Kind:     schema.ImageErrorUnsupportedOption,
				Provider: provider,
				Option:   option.Key,
				Accepted: spec.Domain(),
			}
		}
	}
	return nil
}

// describeAlternatives names the options the model does publish, so a rejected
// knob tells the caller what it may use instead.
func describeAlternatives(params map[string]schema.ParamSpec) string {
	if len(params) == 0 {
		return ""
	}
	names := schema.SortedParamKeys(params)
	return "any of " + strings.Join(names, ", ")
}

// ValidateRequest checks the protocol-neutral parts of req against caps: the
// render count, output format, input images, geometry and background, and the
// size-vs-tiers exclusivity rule. Codec-specific vocabulary is checked by
// ValidateOptions, because only the route knows its host's parameter names.
func ValidateRequest(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	checks := []func(string, schema.ImageRequest, schema.ImageCapabilities) *schema.ImageError{
		validateCount,
		validateFormat,
		validateGeometry,
		validateBackground,
		validateReferences,
	}
	for _, check := range checks {
		if err := check(provider, req, caps); err != nil {
			return err
		}
	}
	return nil
}

// validateCount enforces Multi/MaxN.
func validateCount(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	count := req.Count()
	if count > 1 && !caps.Multi {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "n",
			Accepted: "1 (call once per image)",
		}
	}
	if caps.MaxN > 0 && count > caps.MaxN {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "n",
			Accepted: fmt.Sprintf("1–%d", caps.MaxN),
		}
	}
	return nil
}

// validateFormat enforces the protocol's format list.
func validateFormat(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	if caps.SupportsFormat(req.OutputFormat) {
		return nil
	}
	return &schema.ImageError{
		Kind:     schema.ImageErrorUnsupportedOption,
		Provider: provider,
		Option:   "output_format",
		Accepted: "one of {" + strings.Join(caps.Formats, ", ") + "}",
	}
}

// validateGeometry enforces the size-vs-(aspect,resolution) exclusivity rule and
// that the protocol supports whichever the caller chose.
func validateGeometry(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	if req.Size != "" && (req.Aspect != "" || req.Resolution != "") {
		return &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   "size is mutually exclusive with aspect/resolution: send size for a pixel-exact render, or aspect/resolution for a tier",
		}
	}
	if req.Size != "" && !caps.Size {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "size",
			Accepted: "aspect/resolution tiers",
		}
	}
	if (req.Aspect != "" || req.Resolution != "") && !caps.Aspect {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "aspect",
			Accepted: "size (WIDTHxHEIGHT)",
		}
	}
	if req.Resolution != "" && !caps.Resolution {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "resolution",
			Accepted: "aspect (a ratio such as 1:1, 3:2 or 16:9)",
		}
	}
	return nil
}

// validateBackground enforces the protocol's background support.
func validateBackground(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	if req.Background == "" || caps.Background {
		return nil
	}
	return &schema.ImageError{
		Kind:     schema.ImageErrorUnsupportedOption,
		Provider: provider,
		Option:   "background",
	}
}

// validateReferences enforces Edits/MaxReferences.
func validateReferences(provider string, req schema.ImageRequest, caps schema.ImageCapabilities) *schema.ImageError {
	if !req.HasEdits() {
		return nil
	}
	if !caps.Edits {
		return &schema.ImageError{
			Kind:     schema.ImageErrorUnsupportedOption,
			Provider: provider,
			Option:   "images",
			Accepted: "prompt only (this protocol does not accept input images)",
		}
	}
	if maxRefs := caps.MaxReferences; maxRefs > 0 && len(req.Images) > maxRefs {
		return &schema.ImageError{
			Kind:     schema.ImageErrorInvalidRequest,
			Provider: provider,
			Detail:   fmt.Sprintf("%d input images exceeds the %d this model accepts", len(req.Images), maxRefs),
		}
	}
	return nil
}
