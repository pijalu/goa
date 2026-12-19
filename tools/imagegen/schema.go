// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"strconv"
	"strings"

	"github.com/pijalu/goa/config"
	"github.com/pijalu/goa/internal/agentic/provider/images"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// optionSupport summarises how one optional schema property fares across the
// allowed models: which accept it, which refuse it, and which advertised
// vocabulary values at least one of them honours.
type optionSupport struct {
	accepted []string
	refused  []string
	values   []string
}

// supported reports whether at least one allowed model accepts the option. An
// option no allowed model accepts is omitted from the schema.
func (s optionSupport) supported() bool { return len(s.accepted) > 0 }

// note renders the per-option model marking appended to the description.
func (s optionSupport) note() string {
	if len(s.accepted) == 0 {
		return ""
	}
	accepted := strings.Join(s.accepted, ", ")
	if len(s.refused) == 0 {
		return " — accepted by: " + accepted + "; refused by: none."
	}
	return " — accepted by: " + accepted + "; refused by: " + strings.Join(s.refused, ", ") + "."
}

// optionProbe is the capability question for one schema property: a presence
// predicate plus, for fixed-vocabulary options, the advertised values and how a
// model answers each one. Keeping this as data means a new option adds one row,
// not another branch through schema assembly.
type optionProbe struct {
	param        string
	accepts      func(schema.ImageCapabilities) bool
	values       []string
	acceptsValue func(schema.ImageCapabilities, string) bool
}

// paramValueProbe builds a probe for an option whose accepted values the model
// publishes under param (OpenRouter's aspect_ratio/resolution/background).
func paramValueProbe(accepts func(schema.ImageCapabilities) bool, param string,
	values []string) optionProbe {
	return optionProbe{
		param:   param,
		accepts: accepts,
		values:  values,
		acceptsValue: func(c schema.ImageCapabilities, value string) bool {
			return accepts(c) && c.ParamAccepts(param, value)
		},
	}
}

// optionProbes is the per-property capability vocabulary. A nil values slice is
// a free-form option (a pixel size, a reference list); a non-nil one is a fixed
// enum whose advertised values are narrowed to what the allowed models honour.
var optionProbes = map[string]optionProbe{
	"images": {
		param:   "input_references",
		accepts: func(c schema.ImageCapabilities) bool { return c.Edits },
	},
	"aspect": paramValueProbe(
		func(c schema.ImageCapabilities) bool { return c.Aspect }, "aspect_ratio", images.Aspects),
	"resolution": paramValueProbe(
		func(c schema.ImageCapabilities) bool { return c.Resolution }, "resolution", images.Resolutions),
	"size": {
		param:   "size",
		accepts: func(c schema.ImageCapabilities) bool { return c.Size },
	},
	"output_format": {
		param:   "output_format",
		accepts: func(c schema.ImageCapabilities) bool { return len(c.Formats) > 0 },
		values:  images.OutputFormats,
		acceptsValue: func(c schema.ImageCapabilities, value string) bool {
			return c.SupportsFormat(value) && c.ParamAccepts("output_format", value)
		},
	},
	"background": paramValueProbe(
		func(c schema.ImageCapabilities) bool { return c.Background }, "background", images.Backgrounds),
}

// probedOptionKeys is the deterministic order of the fixed-vocabulary and
// free-form probes; images and n carry computed limits and are handled apart.
var probedOptionKeys = []string{"aspect", "resolution", "size", "output_format", "background"}

// support answers one probe across the allowed refs.
func (p optionProbe) support(refs []schema.ImageModelRef) optionSupport {
	var out optionSupport
	seen := make(map[string]bool, len(refs))
	admitted := make(map[string]bool, len(p.values))
	for _, ref := range refs {
		name := refNames(ref)
		if seen[name] {
			continue
		}
		seen[name] = true
		caps := images.CapabilitiesFor(ref)
		if !p.modelAccepts(caps) {
			out.refused = append(out.refused, name)
			continue
		}
		out.accepted = append(out.accepted, name)
		for _, value := range p.values {
			if p.acceptsValue != nil && p.acceptsValue(caps, value) {
				admitted[value] = true
			}
		}
	}
	out.values = filterValues(p.values, admitted)
	return out
}

// modelAccepts answers whether one model accepts the option at all.
func (p optionProbe) modelAccepts(caps schema.ImageCapabilities) bool {
	if p.accepts == nil || !p.accepts(caps) {
		return false
	}
	if p.param != "" && !caps.ParamSupports(p.param) {
		return false
	}
	if len(p.values) == 0 {
		return true
	}
	for _, value := range p.values {
		if p.acceptsValue != nil && p.acceptsValue(caps, value) {
			return true
		}
	}
	return false
}

// filterValues keeps order's entries that at least one model admitted.
func filterValues(order []string, admitted map[string]bool) []string {
	out := make([]string, 0, len(order))
	for _, value := range order {
		if admitted[value] {
			out = append(out, value)
		}
	}
	return out
}

// nSupport computes the count option's marking and its advertised ceiling. n=1
// is always implicit, so a model refuses the option only when it cannot honour
// n>1.
func nSupport(refs []schema.ImageModelRef, configuredMax int) (optionSupport, int) {
	var out optionSupport
	seen := make(map[string]bool, len(refs))
	unbounded := false
	largest := 0
	for _, ref := range refs {
		name := refNames(ref)
		if seen[name] {
			continue
		}
		seen[name] = true
		limit := modelMaxN(images.CapabilitiesFor(ref))
		if limit == 1 {
			out.refused = append(out.refused, name)
			continue
		}
		out.accepted = append(out.accepted, name)
		if limit == 0 {
			unbounded = true
		} else if limit > largest {
			largest = limit
		}
	}
	maximum := configuredMax
	if !unbounded && largest > 0 && largest < maximum {
		maximum = largest
	}
	return out, maximum
}

// modelMaxN is the highest count one model accepts: 1 means single-image only,
// 0 means unbounded (the config ceiling applies).
func modelMaxN(caps schema.ImageCapabilities) int {
	if !caps.Multi {
		return 1
	}
	limit := caps.MaxN
	if caps.Params != nil {
		spec, ok := caps.Params["n"]
		if !ok || !spec.AdmitsAny() {
			return 1
		}
		if descriptorLimit := descriptorMaxN(spec); descriptorLimit > 0 &&
			(limit == 0 || descriptorLimit < limit) {
			limit = descriptorLimit
		}
	}
	if limit == 1 {
		return 1
	}
	return limit
}

// descriptorMaxN reads the count ceiling a published descriptor implies; 0
// means the descriptor does not bound it.
func descriptorMaxN(spec schema.ParamSpec) int {
	switch spec.Kind {
	case schema.ParamRange:
		return spec.Max
	case schema.ParamEnum:
		top := 0
		for _, value := range spec.Values {
			if n, err := strconv.Atoi(value); err == nil && n > top {
				top = n
			}
		}
		return top
	default:
		return 0
	}
}

// imagesMaxItems caps the advertised reference count at the narrowest limit the
// allowed edit-capable models impose, still bounded by the config ceiling.
func imagesMaxItems(refs []schema.ImageModelRef, configuredMax int) int {
	probe := optionProbes["images"]
	unbounded := false
	largest := 0
	for _, ref := range refs {
		caps := images.CapabilitiesFor(ref)
		if !probe.modelAccepts(caps) {
			continue
		}
		limit := modelMaxReferences(caps)
		if limit <= 0 {
			unbounded = true
		} else if limit > largest {
			largest = limit
		}
	}
	if unbounded || largest == 0 {
		return configuredMax
	}
	if largest < configuredMax {
		return largest
	}
	return configuredMax
}

// modelMaxReferences is the reference-count ceiling one model publishes; 0
// means unbounded.
func modelMaxReferences(caps schema.ImageCapabilities) int {
	limit := caps.MaxReferences
	if caps.Params != nil {
		spec, ok := caps.Params["input_references"]
		if ok && spec.Kind == schema.ParamRange && spec.Max > 0 &&
			(limit == 0 || spec.Max < limit) {
			limit = spec.Max
		}
	}
	return limit
}

// optionBaseValues is what each probed enum advertises when no allowed model
// narrows it.
var optionBaseValues = map[string][]string{
	"aspect":        images.Aspects,
	"resolution":    images.Resolutions,
	"size":          nil,
	"output_format": images.OutputFormats,
	"background":    images.Backgrounds,
}

// optionBuilders renders one optional property from its support summary. The
// builders are shared by the capability-aware and the unconstrained schema so
// both paths describe an option identically.
var optionBuilders = map[string]func(optionSupport) map[string]any{
	"aspect": func(s optionSupport) map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        s.values,
			"description": "Aspect ratio. Defaults to the configured default (usually 1:1)." + s.note(),
		}
	},
	"resolution": func(s optionSupport) map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        s.values,
			"description": "Size tier: 1K ≈ 1024×1024 at the requested aspect, 2K ≈ 2048²." + s.note(),
		}
	},
	"size": func(s optionSupport) map[string]any {
		return map[string]any{
			"type": "string",
			"description": "Native WIDTHxHEIGHT (e.g. 1536x1024) for hosts that require exact pixels. " +
				"Cannot be combined with aspect/resolution." + s.note(),
		}
	},
	"output_format": func(s optionSupport) map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        s.values,
			"description": "Output format when the provider supports a choice. Defaults to the provider's default." + s.note(),
		}
	},
	"background": func(s optionSupport) map[string]any {
		return map[string]any{
			"type":        "string",
			"enum":        s.values,
			"description": "Background mode, provider-dependent. Use transparent for cutouts; do not promise it if the provider ignores it." + s.note(),
		}
	},
}

// allowedRefs is the evaluated allowed model set, in priority order.
func (t *Tool) allowedRefs(cfg *config.Config) []schema.ImageModelRef {
	if cfg == nil {
		return nil
	}
	return Evaluate(cfg, t.env.Credentials).Set.Refs
}

// schemaProperties builds the parameter map (§8). Every optional property is
// derived from the allowed model set: an option no allowed model accepts is
// omitted, enum vocabularies are narrowed to values at least one allowed model
// honours, and each remaining option names the models that accept and refuse
// it. With no allowed model known the schema stays unconstrained.
func (t *Tool) schemaProperties(cfg *config.Config) map[string]any {
	refs := t.allowedRefs(cfg)
	names := refNamesList(refs)
	if len(refs) == 0 {
		return unconstrainedProperties(cfg, names)
	}
	return capabilityProperties(cfg, refs, names)
}

// refNamesList renders refs as the schema enum lists them.
func refNamesList(refs []schema.ImageModelRef) []string {
	if len(refs) == 0 {
		return nil
	}
	names := make([]string, 0, len(refs))
	for _, ref := range refs {
		names = append(names, refNames(ref))
	}
	return names
}

// identityProperties are the arguments every allowed model accepts: the prompt,
// the destination, and the model selector itself.
func identityProperties(names []string) map[string]any {
	model := map[string]any{
		"type": "string",
		"description": "Optional. One of the image models this workspace allows; omit for the " +
			"default. Never pick a model the user did not allow, and omit this unless the " +
			"request needs a specific one.",
	}
	if len(names) > 0 {
		model["enum"] = names
	}
	return map[string]any{
		"prompt": map[string]any{
			"type": "string",
			"description": "What to create, or what to change when images are given. Be specific " +
				"about subject, style, composition, and any text that must appear verbatim.",
		},
		"path": map[string]any{
			"type": "string",
			"description": "Where to save the image (project-relative or absolute). The extension is " +
				"replaced with the real output format; with n>1 a -<index> suffix is added per file. " +
				"Defaults to <output_dir>/image_<id>.",
		},
		"model": model,
	}
}

// capabilityProperties builds the schema for a known model set.
func capabilityProperties(cfg *config.Config, refs []schema.ImageModelRef, names []string) map[string]any {
	props := identityProperties(names)
	if support := optionProbes["images"].support(refs); support.supported() {
		props["images"] = imagesProperty(imagesMaxItems(refs, maxInputImages(cfg)), support.note())
	}
	for _, key := range probedOptionKeys {
		support := optionProbes[key].support(refs)
		if !support.supported() {
			continue
		}
		props[key] = optionBuilders[key](support)
	}
	if support, maximum := nSupport(refs, maxOutputs(cfg)); support.supported() {
		props["n"] = nProperty(maximum, support.note())
	}
	return props
}

// unconstrainedProperties is the schema when no allowed model can be resolved:
// every option is advertised with its full vocabulary and no model marking.
func unconstrainedProperties(cfg *config.Config, names []string) map[string]any {
	props := identityProperties(names)
	props["images"] = imagesProperty(maxInputImages(cfg), "")
	for _, key := range probedOptionKeys {
		props[key] = optionBuilders[key](optionSupport{values: optionBaseValues[key]})
	}
	props["n"] = nProperty(maxOutputs(cfg), "")
	return props
}

// imagesProperty renders the reference array.
func imagesProperty(maxItems int, note string) map[string]any {
	return map[string]any{
		"type":     "array",
		"items":    map[string]any{"type": "string"},
		"maxItems": maxItems,
		"description": "Input images: project-relative or absolute paths, or http(s) URLs. " +
			"In order. Used as edit sources, or as style/subject references." + note,
	}
}

// nProperty renders the image-count argument.
func nProperty(maximum int, note string) map[string]any {
	return map[string]any{
		"type":        "integer",
		"minimum":     1,
		"maximum":     maximum,
		"description": "How many images to generate (each saved as its own file). Keep it small: every image is billed." + note,
	}
}
