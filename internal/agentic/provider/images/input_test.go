// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// TestEndpointInputCap pins the cap's three cases: a zero endpoint takes the
// package default, a configured value wins, and a nonsense value cannot widen the
// cap to "unlimited" (a negative limit would compare as smaller than any length
// and silently accept everything).
func TestEndpointInputCap(t *testing.T) {
	tests := []struct {
		name string
		cap  int
		want int
	}{
		{"default", 0, MaxInputBytes},
		{"configured", 1024, 1024},
		{"negative falls back", -1, MaxInputBytes},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := (ImageEndpoint{MaxInputBytes: tc.cap}).InputCap(); got != tc.want {
				t.Fatalf("InputCap() = %d, want %d", got, tc.want)
			}
		})
	}
}

// TestResolveReferencesHonoursLoweredCap is the regression this seam exists for: a
// lowered MaxInputBytes must hold for every source of input bytes, not only for
// files. A cap enforced on one path is worse than none — the caller believes it.
func TestResolveReferencesHonoursLoweredCap(t *testing.T) {
	data := pngBytes(t)
	dir := t.TempDir()
	path := dir + "/input.png"
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	endpoint := ImageEndpoint{Provider: "p", MaxInputBytes: len(data) - 1}
	specs := map[string]schema.ImageAssetSpec{
		"file":       {Path: path},
		"inline":     {Data: data},
		"data URL":   {URL: "data:image/png;base64," + onePixelPNG},
		"data URL 2": {URL: "data:image/jpeg;base64," + onePixelPNG},
	}
	for name, spec := range specs {
		t.Run(name, func(t *testing.T) {
			_, imgErr := ResolveReferences(endpoint, []schema.ImageAssetSpec{spec})
			if imgErr == nil {
				t.Fatal("an input over the configured cap must be refused")
			}
			if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, "over the") {
				t.Fatalf("error = %q/%q, want invalid_request naming the cap", imgErr.Kind, imgErr.Detail)
			}
		})
	}
}

// TestResolveReferencesAcceptsAtCap guards the boundary: the cap is a maximum, so a
// payload of exactly that size must still pass.
func TestResolveReferencesAcceptsAtCap(t *testing.T) {
	data := pngBytes(t)
	endpoint := ImageEndpoint{Provider: "p", MaxInputBytes: len(data)}
	refs, imgErr := ResolveReferences(endpoint, []schema.ImageAssetSpec{{Data: data}})
	if imgErr != nil {
		t.Fatalf("a payload of exactly the cap must pass: %v", imgErr)
	}
	if len(refs) != 1 || !strings.HasPrefix(refs[0], "data:image/png;base64,") {
		t.Fatalf("refs = %v, want one png data URL", refs)
	}
}

// TestResolveReferencesSniffsDataURL pins the sniffed type as the authority: a
// host handed a data URL that claims JPEG but holds PNG bytes must be told the
// truth, otherwise its output-type validation rejects a valid request.
func TestResolveReferencesSniffsDataURL(t *testing.T) {
	endpoint := ImageEndpoint{Provider: "p"}
	refs, imgErr := ResolveReferences(endpoint, []schema.ImageAssetSpec{
		{URL: "data:image/jpeg;base64," + onePixelPNG},
	})
	if imgErr != nil {
		t.Fatalf("ResolveReferences() error: %v", imgErr)
	}
	if !strings.HasPrefix(refs[0], "data:image/png;base64,") {
		t.Fatalf("ref = %q, want the declared type replaced by the sniffed one", refs[0])
	}
}

// TestResolveReferencesDataURLFailures covers the three ways a data URL can be
// unusable, each with the message that tells the caller what to change.
func TestResolveReferencesDataURLFailures(t *testing.T) {
	tests := []struct {
		name   string
		url    string
		wantIn string
	}{
		{"not base64", "data:image/png,rawbytes", "not a base64 data: URL"},
		{"bad base64", "data:image/png;base64,!!!!", "not valid base64"},
		{"not an image", "data:image/png;base64,bm90IGFuIGltYWdl", "not a recognisable image"},
		{"other scheme", "ftp://x/y.png", "unsupported URL scheme"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, imgErr := ResolveReferences(ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{{URL: tc.url}})
			if imgErr == nil {
				t.Fatal("expected an error")
			}
			if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, tc.wantIn) {
				t.Fatalf("error = %q/%q, want invalid_request containing %q", imgErr.Kind, imgErr.Detail, tc.wantIn)
			}
		})
	}
}

// TestResolveInputsHonoursLoweredCap mirrors the reference path: hosts that upload
// bytes must apply the same limit, so neither endpoint protocol can be a way past
// the configured cap.
func TestResolveInputsHonoursLoweredCap(t *testing.T) {
	data := pngBytes(t)
	endpoint := ImageEndpoint{Provider: "p", MaxInputBytes: len(data) - 1}
	_, imgErr := ResolveInputs(context.Background(), endpoint, []schema.ImageAssetSpec{
		{URL: "data:image/png;base64," + onePixelPNG},
	})
	if imgErr == nil {
		t.Fatal("an input over the configured cap must be refused")
	}
	if !strings.Contains(imgErr.Detail, "over the") {
		t.Fatalf("detail = %q, want the cap named", imgErr.Detail)
	}
}

// TestLoadInputFileRejectsNonImage closes the hole the old octet-stream fallback
// left open: a text file at an image path reached the host as a malformed part,
// which it reported as a protocol error rather than a caller mistake.
func TestLoadInputFileRejectsNonImage(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/not-an-image.png"
	if err := os.WriteFile(path, []byte("plain text"), 0o600); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	_, imgErr := ResolveReferences(ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{{Path: path}})
	if imgErr == nil {
		t.Fatal("a file that is not an image must be refused")
	}
	if imgErr.Kind != schema.ImageErrorInvalidRequest || !strings.Contains(imgErr.Detail, "not a recognisable image") {
		t.Fatalf("error = %q/%q, want invalid_request about the file's bytes", imgErr.Kind, imgErr.Detail)
	}
}

// TestLoadInputFileUnreadable covers a path that exists but cannot be read, which
// os.Stat accepts and os.ReadFile does not — the second error branch that the cap
// check above it must not hide.
func TestLoadInputFileUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything, so the unreadable branch cannot be reached")
	}
	dir := t.TempDir()
	path := dir + "/locked.png"
	if err := os.WriteFile(path, pngBytes(t), 0o000); err != nil {
		t.Fatalf("writing fixture: %v", err)
	}
	_, imgErr := ResolveInputs(context.Background(), ImageEndpoint{Provider: "p"}, []schema.ImageAssetSpec{{Path: path}})
	if imgErr == nil {
		t.Fatal("an unreadable file must be refused")
	}
	if !strings.Contains(imgErr.Detail, "cannot be read") {
		t.Fatalf("detail = %q, want the read failure", imgErr.Detail)
	}
}
