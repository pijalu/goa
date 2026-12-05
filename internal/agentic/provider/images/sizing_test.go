// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"testing"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

func TestSizeString(t *testing.T) {
	if got := (Size{Width: 1536, Height: 1024}).String(); got != "1536x1024" {
		t.Fatalf("String() = %q, want 1536x1024", got)
	}
	if got := (Size{Width: 4, Height: 2}).AspectRatio(); got != 2 {
		t.Fatalf("AspectRatio() = %v, want 2", got)
	}
	if got := (Size{Width: 4}).AspectRatio(); got != 0 {
		t.Fatalf("AspectRatio() with zero height = %v, want 0", got)
	}
}

func TestTier(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"1K", 1, true},
		{"2k", 2, true},
		{"0.5K", 0.5, true},
		{" 4K ", 4, true},
		{"", 0, false},
		{"K", 0, false},
		{"1", 0, false},
		{"1M", 0, false},
		{"0K", 0, false},
		{"-1K", 0, false},
	}
	for _, tc := range cases {
		got, ok := Tier(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Fatalf("Tier(%q) = %v,%v want %v,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestShapeRatios(t *testing.T) {
	cases := []struct {
		aspect     string
		resolution string
		ratio      float64
		pixels     float64
	}{
		{"16:9", "1K", 16.0 / 9.0, 1024 * 1024},
		{"", "", 1, 1024 * 1024},
		{"9:16", "2K", 9.0 / 16.0, 2048 * 2048},
		{"banana", "nope", 1, 1024 * 1024},
		{"0:1", "0.5K", 1, 512 * 512},
		{"4:x", "1K", 1, 1024 * 1024},
	}
	for _, tc := range cases {
		shape := Shape{Aspect: tc.aspect, Resolution: tc.resolution}
		if got := shape.Ratio(); got < tc.ratio-1e-9 || got > tc.ratio+1e-9 {
			t.Fatalf("Ratio(%q) = %v, want %v", tc.aspect, got, tc.ratio)
		}
		if got := shape.TargetPixels(); got != tc.pixels {
			t.Fatalf("TargetPixels(%q) = %v, want %v", tc.resolution, got, tc.pixels)
		}
	}
	if (Shape{}).Requested() {
		t.Fatal("an empty shape must not count as requested")
	}
	if !(Shape{Aspect: "1:1"}).Requested() || !(Shape{Resolution: "1K"}).Requested() {
		t.Fatal("aspect or resolution alone must count as requested")
	}
}

func TestFit(t *testing.T) {
	gptImage2 := SizingLimits{Multiple: 16, MaxEdge: 3840, MinPixels: 655360, MaxPixels: 8294400, MaxRatio: 3}
	cases := []struct {
		name   string
		shape  Shape
		limits SizingLimits
		want   Size
	}{
		{
			name:   "free sixteen pixel grid",
			shape:  Shape{Aspect: "1:1", Resolution: "1K"},
			limits: SizingLimits{Multiple: 16},
			want:   Size{Width: 1024, Height: 1024},
		},
		{
			name:   "tier 2K doubles both edges",
			shape:  Shape{Aspect: "1:1", Resolution: "2K"},
			limits: SizingLimits{Multiple: 16},
			want:   Size{Width: 2048, Height: 2048},
		},
		{
			name:   "16:9 snaps down to the grid",
			shape:  Shape{Aspect: "16:9", Resolution: "1K"},
			limits: gptImage2,
			want:   Size{Width: 1360, Height: 768},
		},
		{
			name:   "max ratio clamps a panoramic aspect",
			shape:  Shape{Aspect: "32:1", Resolution: "1K"},
			limits: gptImage2,
			want:   Size{Width: 1776, Height: 592},
		},
		{
			name:   "min pixels rounds away from the limit",
			shape:  Shape{Aspect: "1:1", Resolution: "0.5K"},
			limits: gptImage2,
			want:   Size{Width: 816, Height: 816},
		},
		{
			name:   "unbounded ratio when no max ratio is declared",
			shape:  Shape{Aspect: "32:1", Resolution: "1K"},
			limits: SizingLimits{Multiple: 16},
			want:   Size{Width: 5792, Height: 176},
		},
		{
			name:   "max edge clamps the long side",
			shape:  Shape{Aspect: "1:1", Resolution: "4K"},
			limits: SizingLimits{Multiple: 16, MaxEdge: 2048, MaxPixels: 8294400},
			want:   Size{Width: 2048, Height: 2048},
		},
		{
			name:   "zero limits mean no constraint and no snapping",
			shape:  Shape{Aspect: "4:3", Resolution: "1K"},
			limits: SizingLimits{},
			want:   Size{Width: 1182, Height: 887},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Fit(tc.shape, tc.limits)
			if got != tc.want {
				t.Fatalf("Fit(%v, %+v) = %v, want %v", tc.shape, tc.limits, got, tc.want)
			}
			assertWithinLimits(t, got, tc.limits)
		})
	}
}

// assertWithinLimits checks the invariants every computed size must satisfy: a
// size that misses one is rejected by the host on the first try, which is the
// whole point of the snapping rules.
func assertWithinLimits(t *testing.T, size Size, limits SizingLimits) {
	t.Helper()
	if size.Width <= 0 || size.Height <= 0 {
		t.Fatalf("size %v is not positive", size)
	}
	assertGranularity(t, size, limits)
	assertPixelBounds(t, size, limits)
	assertRatioBound(t, size, limits)
}

// assertGranularity checks the edge snap and the maximum edge.
func assertGranularity(t *testing.T, size Size, limits SizingLimits) {
	t.Helper()
	if limits.Multiple > 0 && (size.Width%limits.Multiple != 0 || size.Height%limits.Multiple != 0) {
		t.Fatalf("size %v is not a multiple of %d", size, limits.Multiple)
	}
	if limits.MaxEdge > 0 && (size.Width > limits.MaxEdge || size.Height > limits.MaxEdge) {
		t.Fatalf("size %v exceeds max edge %d", size, limits.MaxEdge)
	}
}

// assertPixelBounds checks the area bounds.
func assertPixelBounds(t *testing.T, size Size, limits SizingLimits) {
	t.Helper()
	pixels := size.Width * size.Height
	if limits.MinPixels > 0 && pixels < limits.MinPixels {
		t.Fatalf("size %v has %d pixels, under min %d", size, pixels, limits.MinPixels)
	}
	if limits.MaxPixels > 0 && pixels > limits.MaxPixels {
		t.Fatalf("size %v has %d pixels, over max %d", size, pixels, limits.MaxPixels)
	}
}

// assertRatioBound checks the aspect bound.
func assertRatioBound(t *testing.T, size Size, limits SizingLimits) {
	t.Helper()
	if limits.MaxRatio <= 0 {
		return
	}
	long, short := size.Width, size.Height
	if long < short {
		long, short = short, long
	}
	if ratio := float64(long) / float64(short); ratio > limits.MaxRatio+1e-9 {
		t.Fatalf("size %v has ratio %v, over max %v", size, ratio, limits.MaxRatio)
	}
}

func TestNearest(t *testing.T) {
	dallE3 := []Size{{Width: 1024, Height: 1024}, {Width: 1792, Height: 1024}, {Width: 1024, Height: 1792}}
	cases := []struct {
		name  string
		shape Shape
		sizes []Size
		want  Size
	}{
		{"landscape picks the wide entry", Shape{Aspect: "16:9", Resolution: "1K"}, dallE3, Size{Width: 1792, Height: 1024}},
		{"portrait picks the tall entry", Shape{Aspect: "9:16", Resolution: "1K"}, dallE3, Size{Width: 1024, Height: 1792}},
		{"square is exact", Shape{Aspect: "1:1", Resolution: "1K"}, dallE3, Size{Width: 1024, Height: 1024}},
		{
			"aspect beats area",
			Shape{Aspect: "3:2", Resolution: "1K"},
			[]Size{{Width: 1024, Height: 1024}, {Width: 512, Height: 512}},
			Size{Width: 1024, Height: 1024},
		},
		{"empty list has no answer", Shape{Aspect: "1:1", Resolution: "1K"}, nil, Size{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Nearest(tc.shape, tc.sizes); got != tc.want {
				t.Fatalf("Nearest = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOpenAISizePolicy(t *testing.T) {
	cases := []struct {
		name  string
		model string
		shape Shape
		want  Size
		ok    bool
	}{
		{"dall-e-2 square", "dall-e-2", Shape{Aspect: "1:1", Resolution: "1K"}, Size{Width: 1024, Height: 1024}, true},
		{"dall-e-2 small tier", "dall-e-2", Shape{Aspect: "1:1", Resolution: "0.5K"}, Size{Width: 512, Height: 512}, true},
		{"dall-e-3 landscape", "dall-e-3", Shape{Aspect: "16:9", Resolution: "1K"}, Size{Width: 1792, Height: 1024}, true},
		{"dall-e-3 portrait", "dall-e-3", Shape{Aspect: "9:16", Resolution: "1K"}, Size{Width: 1024, Height: 1792}, true},
		{"gpt-image-1 wide", "gpt-image-1", Shape{Aspect: "3:2", Resolution: "1K"}, Size{Width: 1536, Height: 1024}, true},
		{"gpt-image-1 tall", "gpt-image-1", Shape{Aspect: "2:3", Resolution: "1K"}, Size{Width: 1024, Height: 1536}, true},
		{"chatgpt-image prefix", "chatgpt-image-latest", Shape{Aspect: "1:1", Resolution: "1K"}, Size{Width: 1024, Height: 1024}, true},
		{"gpt-image-2 free size", "gpt-image-2", Shape{Aspect: "16:9", Resolution: "1K"}, Size{Width: 1360, Height: 768}, true},
		{"vendor prefix is stripped", "openai/gpt-image-2", Shape{Aspect: "16:9", Resolution: "1K"}, Size{Width: 1360, Height: 768}, true},
		{"unknown gateway model uses the grid", "bfl/flux-2-pro", Shape{Aspect: "1:1", Resolution: "1K"}, Size{Width: 1024, Height: 1024}, true},
		{"no shape means no computed size", "gpt-image-1", Shape{}, Size{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := OpenAISizePolicy(tc.model).Resolve(tc.shape)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("Resolve(%q, %v) = %v,%v want %v,%v", tc.model, tc.shape, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestShapeOf(t *testing.T) {
	shape := ShapeOf(schema.ImageRequest{Aspect: "16:9", Resolution: "2K"})
	if shape != (Shape{Aspect: "16:9", Resolution: "2K"}) {
		t.Fatalf("ShapeOf = %+v", shape)
	}
}

// TestShapeEnums pins the closed vocabulary the tool schema publishes and the
// config validator enforces. Both read these slices, so the assertion is that
// membership is exact: "5:4" and "3K" must not slip through as "close enough".
func TestShapeEnums(t *testing.T) {
	for _, aspect := range Aspects {
		if !ValidAspect(aspect) {
			t.Fatalf("ValidAspect(%q) = false", aspect)
		}
	}
	for _, resolution := range Resolutions {
		if !ValidResolution(resolution) {
			t.Fatalf("ValidResolution(%q) = false", resolution)
		}
	}
	for _, bad := range []string{"", "5:4", "1/1", "16-9"} {
		if ValidAspect(bad) {
			t.Fatalf("ValidAspect(%q) = true", bad)
		}
	}
	for _, bad := range []string{"", "3K", "1k ", "1024"} {
		if ValidResolution(bad) {
			t.Fatalf("ValidResolution(%q) = true", bad)
		}
	}
}

func TestFixedAndFreePolicies(t *testing.T) {
	fixed := FixedSizes(Size{Width: 256, Height: 256})
	if size, ok := fixed.Resolve(Shape{Aspect: "1:1", Resolution: "2K"}); !ok || size != (Size{Width: 256, Height: 256}) {
		t.Fatalf("fixed policy = %v,%v", size, ok)
	}
	free := FreeSizes(SizingLimits{Multiple: 8})
	if size, ok := free.Resolve(Shape{Aspect: "1:1", Resolution: "1K"}); !ok || size != (Size{Width: 1024, Height: 1024}) {
		t.Fatalf("free policy = %v,%v", size, ok)
	}
	if _, ok := (SizePolicy{}).Resolve(Shape{Aspect: "1:1"}); !ok {
		t.Fatal("an empty policy must still resolve a shape")
	}
}
