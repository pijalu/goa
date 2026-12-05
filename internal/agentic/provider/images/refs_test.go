// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import "testing"

// TestParseModelRef pins the split rule that matters: image model ids contain
// slashes, so the provider ends at the FIRST slash.
func TestParseModelRef(t *testing.T) {
	cases := []struct {
		raw      string
		provider string
		model    string
	}{
		{"openai/gpt-image-1", "openai", "gpt-image-1"},
		{"openrouter/google/gemini-3-pro-image", "openrouter", "google/gemini-3-pro-image"},
		{"local-ark/black-forest-labs/flux-pro", "local-ark", "black-forest-labs/flux-pro"},
		{"  openai/gpt-image-1  ", "openai", "gpt-image-1"},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			ref, err := ParseModelRef(tc.raw)
			if err != nil {
				t.Fatalf("ParseModelRef(%q) error: %v", tc.raw, err)
			}
			if ref.Provider != tc.provider || ref.Model != tc.model {
				t.Fatalf("ParseModelRef(%q) = %+v", tc.raw, ref)
			}
			if got := ref.String(); got != tc.provider+"/"+tc.model {
				t.Fatalf("String() = %q", got)
			}
		})
	}
}

// TestParseModelRefRejects pins the forms a reference must not take: each one
// would otherwise select something the user did not write.
func TestParseModelRefRejects(t *testing.T) {
	for _, raw := range []string{"", "   ", "gpt-image-1", "/gpt-image-1", "openai/", "openai/*", "*/gpt-image-1", "open ai/gpt-image-1", "openai/gpt image 1"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseModelRef(raw); err == nil {
				t.Fatalf("ParseModelRef(%q) accepted an ambiguous reference", raw)
			}
		})
	}
}

// TestParseDisablePattern covers the three accepted shapes and the equivalence of
// "provider" and "provider/*" (§10.1).
func TestParseDisablePattern(t *testing.T) {
	cases := []struct {
		raw      string
		provider string
		model    string
		matches  []ModelRefSpec
		misses   []ModelRefSpec
	}{
		{
			raw: "openai/gpt-image-1", provider: "openai", model: "gpt-image-1",
			matches: []ModelRefSpec{{Provider: "openai", Model: "gpt-image-1"}},
			misses:  []ModelRefSpec{{Provider: "openai", Model: "gpt-image-2"}, {Provider: "openrouter", Model: "gpt-image-1"}},
		},
		{
			raw: "openrouter/*", provider: "openrouter",
			matches: []ModelRefSpec{{Provider: "openrouter", Model: "google/gemini-3-pro-image"}},
			misses:  []ModelRefSpec{{Provider: "openai", Model: "gpt-image-1"}},
		},
		{
			raw: "recraft", provider: "recraft",
			matches: []ModelRefSpec{{Provider: "recraft", Model: "recraft-v3"}},
			misses:  []ModelRefSpec{{Provider: "recraftx", Model: "recraft-v3"}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			pattern, err := ParseDisablePattern(tc.raw)
			if err != nil {
				t.Fatalf("ParseDisablePattern(%q) error: %v", tc.raw, err)
			}
			if pattern.Provider != tc.provider || pattern.Model != tc.model {
				t.Fatalf("pattern = %+v", pattern)
			}
			assertMatches(t, pattern, tc.raw, tc.matches)
			assertMisses(t, pattern, tc.raw, tc.misses)
		})
	}
}

// assertMatches checks the references a pattern must cover.
func assertMatches(t *testing.T, pattern DisablePattern, raw string, refs []ModelRefSpec) {
	t.Helper()
	for _, ref := range refs {
		if !pattern.Matches(ref) {
			t.Fatalf("%q must match %s", raw, ref)
		}
	}
}

// assertMisses checks the references a pattern must leave enabled.
func assertMisses(t *testing.T, pattern DisablePattern, raw string, refs []ModelRefSpec) {
	t.Helper()
	for _, ref := range refs {
		if pattern.Matches(ref) {
			t.Fatalf("%q must not match %s", raw, ref)
		}
	}
}

// TestParseDisablePatternRejects keeps typos loud: a wildcard provider or an empty
// entry must fail at config load.
func TestParseDisablePatternRejects(t *testing.T) {
	for _, raw := range []string{"", "  ", "*/gpt-image-1", "*", "/gpt-image-1", "openai/**", "openai/gpt image"} {
		t.Run(raw, func(t *testing.T) {
			if _, err := ParseDisablePattern(raw); err == nil {
				t.Fatalf("ParseDisablePattern(%q) accepted an ambiguous pattern", raw)
			}
		})
	}
}

// TestParseRefLists pins the duplicate rejection: the model list is a priority
// order, so a repeated entry makes the order ambiguous.
func TestParseRefLists(t *testing.T) {
	if _, err := ParseModelRefs([]string{"openai/gpt-image-1", "openai/gpt-image-1"}); err == nil {
		t.Fatal("duplicate model refs must be rejected")
	}
	if _, err := ParseModelRefs([]string{"openai/gpt-image-1", "openai/dall-e-2"}); err != nil {
		t.Fatalf("distinct refs rejected: %v", err)
	}
	if _, err := ParseDisablePatterns([]string{"recraft", "recraft/*"}); err == nil {
		t.Fatal("duplicate disable patterns must be rejected")
	}
	if _, err := ParseModelRefs([]string{"openai/gpt-image-1", "nonsense"}); err == nil {
		t.Fatal("a malformed entry must fail the whole list")
	}
	if _, err := ParseDisablePatterns([]string{"recraft", "nonsense/*/x"}); err == nil {
		t.Fatal("a malformed disable entry must fail the whole list")
	}
}

// TestModelRefSpecString pins the round trip, including the provider-less form
// that only arises for a hand-built ref.
func TestModelRefSpecString(t *testing.T) {
	if got := (ModelRefSpec{Provider: "openai", Model: "gpt-image-1"}).String(); got != "openai/gpt-image-1" {
		t.Fatalf("String() = %q", got)
	}
	if got := (ModelRefSpec{Model: "gpt-image-1"}).String(); got != "gpt-image-1" {
		t.Fatalf("String() = %q", got)
	}
	if got := (DisablePattern{Provider: "recraft"}).String(); got != "recraft/*" {
		t.Fatalf("String() = %q", got)
	}
}

// TestSelectable pins that the subtraction runs last: an explicit off beats an
// explicit allow entry of the same model.
func TestSelectable(t *testing.T) {
	refs := []ModelRefSpec{
		{Provider: "openai", Model: "gpt-image-1"},
		{Provider: "openai", Model: "dall-e-2"},
		{Provider: "openrouter", Model: "google/gemini-3-pro-image"},
	}
	disabled, err := ParseDisablePatterns([]string{"openai/dall-e-2", "openrouter"})
	if err != nil {
		t.Fatalf("ParseDisablePatterns error: %v", err)
	}
	if kept := Selectable(refs, nil); len(kept) != len(refs) {
		t.Fatalf("no patterns must keep every ref, got %+v", kept)
	}
	kept := Selectable(refs, disabled)
	if len(kept) != 1 || kept[0].Model != "gpt-image-1" {
		t.Fatalf("kept = %+v", kept)
	}
	if !AnyMatches(disabled, ModelRefSpec{Provider: "openrouter", Model: "anything"}) {
		t.Fatal("a whole-provider pattern must match any model of that provider")
	}
	if AnyMatches(nil, refs[0]) {
		t.Fatal("no patterns must not disable anything")
	}
}
