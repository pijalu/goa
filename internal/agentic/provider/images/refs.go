// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"fmt"
	"strings"
)

// ModelRefSpec is a parsed "provider/model" reference: how a user names one
// selectable image model in config, and how the tool names it back.
//
// The split is at the FIRST slash, because image model ids contain slashes of
// their own ("google/gemini-3-pro-image" on OpenRouter, "black-forest-labs/
// flux-pro" on aggregators). Splitting at the last slash — or on every slash —
// turns "openrouter/google/gemini-3-pro-image" into a provider named
// "openrouter/google", which then never matches a configured provider and
// surfaces as a silently empty model set.
type ModelRefSpec struct {
	// Provider is the configured provider id, e.g. "openrouter".
	Provider string
	// Model is the wire model id, e.g. "google/gemini-3-pro-image".
	Model string
}

// String renders the reference the way config spells it.
func (r ModelRefSpec) String() string {
	if r.Provider == "" {
		return r.Model
	}
	return r.Provider + "/" + r.Model
}

// ParseModelRef parses one "provider/model" reference. Wildcards and bare
// model ids are rejected: a reference names exactly one model, so anything
// looser is a typo that would otherwise disable or enable the wrong entry.
func ParseModelRef(raw string) (ModelRefSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ModelRefSpec{}, fmt.Errorf("empty model reference")
	}
	provider, model, found := strings.Cut(trimmed, "/")
	if !found {
		return ModelRefSpec{}, fmt.Errorf("model reference %q must be \"provider/model\"", raw)
	}
	if err := checkRefPart(provider, "provider", raw); err != nil {
		return ModelRefSpec{}, err
	}
	if err := checkRefPart(model, "model", raw); err != nil {
		return ModelRefSpec{}, err
	}
	return ModelRefSpec{Provider: provider, Model: model}, nil
}

// checkRefPart rejects the shapes that make a reference ambiguous: an empty
// part, a wildcard, or embedded whitespace.
func checkRefPart(part, role, raw string) error {
	switch {
	case part == "":
		return fmt.Errorf("model reference %q has an empty %s", raw, role)
	case part == "*" || strings.Contains(part, "*"):
		return fmt.Errorf("model reference %q may not contain a wildcard in the %s", raw, role)
	case strings.ContainsAny(part, " \t"):
		return fmt.Errorf("model reference %q may not contain whitespace", raw)
	}
	return nil
}

// DisablePattern is one parsed entry of disabled_models. Three forms are
// accepted and nothing fuzzier (§10.1): "provider/model" (that model),
// "provider/*" and "provider" (both mean the whole provider).
type DisablePattern struct {
	// Provider is the provider id this pattern applies to; never empty.
	Provider string
	// Model limits the pattern to one model; empty means the whole provider.
	Model string
}

// String renders the pattern the way config spells it.
func (p DisablePattern) String() string {
	if p.Model == "" {
		return p.Provider + "/*"
	}
	return p.Provider + "/" + p.Model
}

// ParseDisablePattern parses one disabled_models entry. No substring globs: a
// typo must fail at config load rather than silently disable the wrong model.
func ParseDisablePattern(raw string) (DisablePattern, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DisablePattern{}, fmt.Errorf("empty disabled-models entry")
	}
	provider, model, found := strings.Cut(trimmed, "/")
	if err := checkRefPart(provider, "provider", raw); err != nil {
		return DisablePattern{}, err
	}
	if !found {
		return DisablePattern{Provider: provider}, nil
	}
	if model == "*" {
		return DisablePattern{Provider: provider}, nil
	}
	if err := checkRefPart(model, "model", raw); err != nil {
		return DisablePattern{}, err
	}
	return DisablePattern{Provider: provider, Model: model}, nil
}

// ParseDisablePatterns parses a whole disabled_models list. Duplicates are
// rejected: a repeated pattern means the list does not say what the user meant.
func ParseDisablePatterns(raw []string) ([]DisablePattern, error) {
	patterns := make([]DisablePattern, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, entry := range raw {
		pattern, err := ParseDisablePattern(entry)
		if err != nil {
			return nil, err
		}
		key := pattern.String()
		if seen[key] {
			return nil, fmt.Errorf("duplicate disabled-models entry %q", key)
		}
		seen[key] = true
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

// ParseModelRefs parses a whole models list, rejecting duplicate refs: two equal
// entries make the priority order ambiguous (§10.1 step 1).
func ParseModelRefs(raw []string) ([]ModelRefSpec, error) {
	refs := make([]ModelRefSpec, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, entry := range raw {
		ref, err := ParseModelRef(entry)
		if err != nil {
			return nil, err
		}
		key := ref.String()
		if seen[key] {
			return nil, fmt.Errorf("duplicate model reference %q", key)
		}
		seen[key] = true
		refs = append(refs, ref)
	}
	return refs, nil
}

// Matches reports whether the pattern disables the given reference.
func (p DisablePattern) Matches(ref ModelRefSpec) bool {
	if !strings.EqualFold(p.Provider, ref.Provider) {
		return false
	}
	return p.Model == "" || p.Model == ref.Model
}

// Selectable removes the models the disable patterns name (§10.1 step 4). The
// subtraction runs last, so an explicit off always wins — even over an explicit
// allow entry, because that is what the word "disable" means.
func Selectable(refs []ModelRefSpec, disabled []DisablePattern) []ModelRefSpec {
	if len(disabled) == 0 {
		return refs
	}
	kept := make([]ModelRefSpec, 0, len(refs))
	for _, ref := range refs {
		if !AnyMatches(disabled, ref) {
			kept = append(kept, ref)
		}
	}
	return kept
}

// AnyMatches reports whether any pattern disables the reference.
func AnyMatches(disabled []DisablePattern, ref ModelRefSpec) bool {
	for _, pattern := range disabled {
		if pattern.Matches(ref) {
			return true
		}
	}
	return false
}
