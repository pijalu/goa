// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// measuredDescriptors is copied from the live OpenRouter `/images/models`
// response (minimax/minimax-h3-image-highspeed): one enum, one range and the
// `boolean` presence flag that means "supported, no domain".
const measuredDescriptors = `{
  "resolution": {"type": "enum", "values": ["1K", "2K", "4K"]},
  "aspect_ratio": {"type": "enum", "values": ["1:1", "16:9", "auto"]},
  "n": {"type": "range", "min": 1, "max": 10},
  "input_references": {"type": "range", "min": 0, "max": 16},
  "size": {"type": "boolean"},
  "nested": {"type": "range", "min": 1, "max": 6}
}`

func parseMeasured(t *testing.T) map[string]schema.ParamSpec {
	t.Helper()
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(measuredDescriptors), &raw); err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	return ParseParamDescriptors(raw)
}

func TestParseParamDescriptorsEnumAndRange(t *testing.T) {
	params := parseMeasured(t)

	resolution := wantParam(t, params, "resolution")
	if resolution.Kind != schema.ParamEnum || len(resolution.Values) != 3 {
		t.Fatalf("resolution = %+v, want a 3-value enum", resolution)
	}
	if !resolution.Accepts("2K") || resolution.Accepts("3K") {
		t.Fatalf("resolution domain wrong: %q", resolution.Domain())
	}

	n := wantParam(t, params, "n")
	if n.Kind != schema.ParamRange || n.Min != 1 || n.Max != 10 {
		t.Fatalf("n = %+v, want range 1–10", n)
	}
}

func TestParseParamDescriptorsPresenceFlag(t *testing.T) {
	size := wantParam(t, parseMeasured(t), "size")
	if size.Kind != schema.ParamOpen {
		t.Fatalf("size kind = %v, want ParamOpen: the descriptor's boolean means presence only", size.Kind)
	}
	// The values OpenRouter actually accepts behind that flag.
	if !size.Accepts("1024x1024") {
		t.Fatal("size must accept a pixel string, not only true/false")
	}
	if size.Accepts("   ") {
		t.Fatal("size must reject a blank value")
	}
}

// wantParam fetches a descriptor, failing when the fixture lost it.
func wantParam(t *testing.T, params map[string]schema.ParamSpec, key string) schema.ParamSpec {
	t.Helper()
	spec, ok := params[key]
	if !ok {
		t.Fatalf("%q descriptor missing from %v", key, schema.SortedParamKeys(params))
	}
	return spec
}

func TestParseParamDescriptorsIntegerAlias(t *testing.T) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"n":{"type":"integer","min":2,"max":4}}`), &raw); err != nil {
		t.Fatalf("fixture does not parse: %v", err)
	}
	params := ParseParamDescriptors(raw)
	if params["n"].Kind != schema.ParamRange || params["n"].Min != 2 {
		t.Fatalf("integer alias not normalized to a range: %+v", params["n"])
	}
}

func TestParseParamDescriptorsUnreadable(t *testing.T) {
	raw := map[string]json.RawMessage{"weird": json.RawMessage(`"not-an-object"`)}
	params := ParseParamDescriptors(raw)
	if params["weird"].Kind != schema.ParamOpen {
		t.Fatalf("an unreadable descriptor must still mean the parameter exists, got %+v", params["weird"])
	}
	if got := ParseParamDescriptors(nil); got != nil {
		t.Fatalf("ParseParamDescriptors(nil) = %v, want nil (unknown)", got)
	}
	if got := ParseParamDescriptors(map[string]json.RawMessage{}); got != nil {
		t.Fatalf("empty descriptor map must be nil (unknown), got %v", got)
	}
}

// violation is the expected shape of a rejected request. An empty wantKind means
// "no violation".
type violation struct {
	wantKind schema.ImageErrorKind
	wantOpt  string
	wantIn   string
}

// checkViolation asserts err against the expectation.
func checkViolation(t *testing.T, err *schema.ImageError, want violation) {
	t.Helper()
	if want.wantKind == "" {
		if err != nil {
			t.Fatalf("unexpected violation: %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected a %q violation", want.wantKind)
	}
	if err.Kind != want.wantKind {
		t.Fatalf("kind = %q, want %q (detail %q)", err.Kind, want.wantKind, err.Detail)
	}
	if err.Kind == schema.ImageErrorUnsupportedOption && strings.TrimSpace(err.Detail) == "" {
		t.Fatalf("pre-flight unsupported_option has an empty Detail (option %q)", err.Option)
	}
	if want.wantOpt != "" && err.Option != want.wantOpt {
		t.Fatalf("option = %q, want %q", err.Option, want.wantOpt)
	}
	combined := err.Detail + " " + err.Option + " " + err.Accepted
	if !contains(combined, want.wantIn) {
		t.Fatalf("%q missing from %q", want.wantIn, combined)
	}
}

func TestValidateOptions(t *testing.T) {
	params := parseMeasured(t)
	caps := schema.ImageCapabilities{Params: params}
	reject := violation{wantKind: schema.ImageErrorUnsupportedOption}

	tests := []struct {
		name    string
		options []Option
		caps    schema.ImageCapabilities
		want    violation
	}{
		{name: "no options", caps: caps},
		{name: "accepted enum", options: []Option{{Key: "aspect_ratio", Value: "16:9"}}, caps: caps},
		{name: "accepted open value", options: []Option{{Key: "size", Value: "1536x1024"}}, caps: caps},
		{name: "blank value is the caller's absence", options: []Option{{Key: "aspect_ratio", Value: ""}}, caps: caps},
		{name: "nil descriptor accepts everything", options: []Option{{Key: "quality", Value: "high"}}},
		{name: "redirected key is validated under the descriptor name", options: []Option{{Key: "image_size", Param: "resolution", Value: "4K"}}, caps: caps},
		{
			name:    "rejected enum value",
			options: []Option{{Key: "aspect_ratio", Value: "7:3"}},
			caps:    caps,
			want:    violation{reject.wantKind, "aspect_ratio", "one of {1:1, 16:9, auto}"},
		},
		{
			name:    "unknown key names the alternatives",
			options: []Option{{Key: "quality", Value: "high"}},
			caps:    caps,
			want:    violation{reject.wantKind, "quality", "any of "},
		},
		{
			name:    "redirected key rejects a bad value",
			options: []Option{{Key: "image_size", Param: "resolution", Value: "9K"}},
			caps:    caps,
			want:    violation{reject.wantKind, "image_size", "one of {1K, 2K, 4K}"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checkViolation(t, ValidateOptions("openrouter", tc.options, tc.caps), tc.want)
		})
	}
}

func TestValidateRequest(t *testing.T) {
	full := schema.ImageCapabilities{
		Edits:         true,
		Multi:         true,
		Size:          true,
		Aspect:        true,
		Resolution:    true,
		Background:    true,
		Formats:       []string{"png", "webp"},
		MaxN:          4,
		MaxReferences: 2,
	}

	tests := []struct {
		name string
		req  schema.ImageRequest
		caps schema.ImageCapabilities
		want violation
	}{
		{name: "minimal prompt only", req: schema.ImageRequest{Prompt: "x"}, caps: full},
		{name: "everything accepted", req: schema.ImageRequest{Prompt: "x", N: 4, Size: "1024x1024", OutputFormat: "png", Background: "opaque"}, caps: full},
		{name: "tiers accepted", req: schema.ImageRequest{Prompt: "x", Aspect: "16:9", Resolution: "1K"}, caps: full},
		{
			name: "tiers rejected without a tier vocabulary",
			req:  schema.ImageRequest{Prompt: "x", Aspect: "16:9", Resolution: "2K"},
			caps: schema.ImageCapabilities{Aspect: true},
			want: violation{wantKind: schema.ImageErrorUnsupportedOption, wantOpt: "resolution"},
		},
		{
			name: "count on a single-image protocol",
			req:  schema.ImageRequest{Prompt: "x", N: 2},
			want: violation{schema.ImageErrorUnsupportedOption, "", "call once per image"},
		},
		{
			name: "count above MaxN",
			req:  schema.ImageRequest{Prompt: "x", N: 5},
			caps: full,
			want: violation{schema.ImageErrorUnsupportedOption, "", "1–4"},
		},
		{
			name: "unsupported format",
			req:  schema.ImageRequest{Prompt: "x", OutputFormat: "gif"},
			caps: full,
			want: violation{schema.ImageErrorUnsupportedOption, "", "one of {png, webp}"},
		},
		{
			name: "size and tiers together",
			req:  schema.ImageRequest{Prompt: "x", Size: "1024x1024", Aspect: "1:1"},
			caps: full,
			want: violation{schema.ImageErrorInvalidRequest, "", "mutually exclusive"},
		},
		{
			name: "size on a tier-only protocol",
			req:  schema.ImageRequest{Prompt: "x", Size: "1024x1024"},
			caps: schema.ImageCapabilities{Aspect: true},
			want: violation{schema.ImageErrorUnsupportedOption, "", "aspect/resolution tiers"},
		},
		{
			name: "tiers on a size-only protocol",
			req:  schema.ImageRequest{Prompt: "x", Aspect: "1:1"},
			caps: schema.ImageCapabilities{Size: true},
			want: violation{schema.ImageErrorUnsupportedOption, "", "WIDTHxHEIGHT"},
		},
		{
			name: "background unsupported",
			req:  schema.ImageRequest{Prompt: "x", Background: "transparent"},
			caps: schema.ImageCapabilities{Size: true, Aspect: true},
			want: violation{schema.ImageErrorUnsupportedOption, "", "background"},
		},
		{
			name: "edits unsupported",
			req:  schema.ImageRequest{Prompt: "x", Images: []schema.ImageAssetSpec{{Path: "/tmp/a.png"}}},
			want: violation{schema.ImageErrorUnsupportedOption, "", "does not accept input images"},
		},
		{
			name: "too many references",
			req: schema.ImageRequest{Prompt: "x", Images: []schema.ImageAssetSpec{
				{Path: "/tmp/a.png"}, {Path: "/tmp/b.png"}, {Path: "/tmp/c.png"},
			}},
			caps: full,
			want: violation{schema.ImageErrorInvalidRequest, "", "3 input images exceeds the 2"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			checkViolation(t, ValidateRequest("openrouter", tc.req, tc.caps), tc.want)
		})
	}
}

// contains is strings.Contains, named so assertions read as prose.
func contains(haystack, needle string) bool { return strings.Contains(haystack, needle) }
