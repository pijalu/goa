// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package images

import (
	"math"
	"strconv"
	"strings"

	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// This file lowers the protocol-neutral shape (`aspect` + `resolution`,
// specs/image-generation-plan.md §7.1) onto the pixel size a host actually
// accepts. Hosts disagree in kind: some take any width/height inside numeric
// limits, others only a short fixed list. Both are policies over the same shape,
// so the caller resolves a size without knowing which kind it talks to.
//
// The math is a faithful port of opencode's `protocols/utils/image-sizing.ts`
// (ported, not invented: the snapping and rounding rules are what make a
// computed size pass a host's validator on the first try).

// Size is one pixel geometry.
type Size struct {
	Width  int
	Height int
}

// String renders a size in the `WIDTHxHEIGHT` form every image API accepts.
func (s Size) String() string {
	return strconv.Itoa(s.Width) + "x" + strconv.Itoa(s.Height)
}

// AspectRatio returns width over height, guarding against a zero height.
func (s Size) AspectRatio() float64 {
	if s.Height == 0 {
		return 0
	}
	return float64(s.Width) / float64(s.Height)
}

// SizingLimits describe the free width/height a host accepts. A zero field means
// "no constraint", so the zero SizingLimits accepts any size.
type SizingLimits struct {
	// Multiple is the granularity both edges snap to; 0 is treated as 1.
	Multiple int
	// MinEdge and MaxEdge bound one edge in pixels.
	MinEdge int
	MaxEdge int
	// MinPixels and MaxPixels bound the total pixel count.
	MinPixels int
	MaxPixels int
	// MaxRatio bounds the long edge over the short edge; 0 is unbounded.
	MaxRatio float64
}

// Shape is the aspect/resolution pair an image request asks for. It is the
// input to both policies, so neither needs the whole ImageRequest.
type Shape struct {
	// Aspect is a ratio token such as "1:1", "16:9" or "9:16".
	Aspect string
	// Resolution is a tier token such as "1K", "2K" or "0.5K".
	Resolution string
}

// ShapeOf extracts the shape from a request.
func ShapeOf(req schema.ImageRequest) Shape {
	return Shape{Aspect: req.Aspect, Resolution: req.Resolution}
}

// Aspects are the aspect ratios a request may name, in schema order (§8). This
// is the only copy of the list: the tool's JSON schema and the config validator
// both read it, because a config default the tool would reject is worse than no
// default at all.
var Aspects = []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"}

// Resolutions are the size tiers a request may name, in schema order (§8).
var Resolutions = []string{"0.5K", "1K", "2K", "4K"}

// ValidAspect reports whether the token is one of Aspects.
func ValidAspect(aspect string) bool { return containsToken(Aspects, aspect) }

// ValidResolution reports whether the token is one of Resolutions.
func ValidResolution(resolution string) bool { return containsToken(Resolutions, resolution) }

// containsToken reports whether token is present in the closed set.
func containsToken(set []string, token string) bool {
	for _, candidate := range set {
		if candidate == token {
			return true
		}
	}
	return false
}

// Requested reports whether the caller asked for a computed size at all. A
// request that sets neither aspect nor resolution leaves the size to the host.
func (s Shape) Requested() bool { return s.Aspect != "" || s.Resolution != "" }

// Ratio is the numeric aspect ratio; a missing or unparsable aspect is square,
// which is the only value that cannot distort an unasked render.
func (s Shape) Ratio() float64 {
	width, height, ok := strings.Cut(s.Aspect, ":")
	if !ok {
		return 1
	}
	w, wErr := strconv.ParseFloat(strings.TrimSpace(width), 64)
	h, hErr := strconv.ParseFloat(strings.TrimSpace(height), 64)
	if wErr != nil || hErr != nil || w <= 0 || h <= 0 {
		return 1
	}
	return w / h
}

// TargetPixels is the area the tier asks for: `1K` is one 1024² frame, `2K` is
// four of them, `0.5K` is a quarter. An unparsable tier counts as `1K`.
func (s Shape) TargetPixels() float64 {
	scale, ok := Tier(s.Resolution)
	if !ok {
		scale = 1
	}
	edge := scale * 1024
	return edge * edge
}

// Tier parses a resolution tier such as "1K", "2K" or "0.5K" into its scale
// factor. Anything that is not `<number>K` is not a tier.
func Tier(resolution string) (float64, bool) {
	value := strings.TrimSpace(resolution)
	if len(value) < 2 || value[len(value)-1] != 'K' && value[len(value)-1] != 'k' {
		return 0, false
	}
	scale, err := strconv.ParseFloat(value[:len(value)-1], 64)
	if err != nil || scale <= 0 {
		return 0, false
	}
	return scale, true
}

// Fit returns the free-size render of a shape inside limits: the tier sets the
// pixel count, the aspect sets the proportions, and the result is snapped to the
// granularity and clamped inward so it never crosses a limit.
func Fit(shape Shape, limits SizingLimits) Size {
	multiple := limits.Multiple
	if multiple <= 0 {
		multiple = 1
	}
	maxRatio := limits.MaxRatio
	if maxRatio <= 0 {
		maxRatio = math.Inf(1)
	}
	ratio := math.Min(maxRatio, math.Max(1/maxRatio, shape.Ratio()))
	area := shape.TargetPixels()
	width := math.Sqrt(area * ratio)
	height := math.Sqrt(area / ratio)

	up := math.Max(float64(limits.MinEdge)/math.Min(width, height), math.Sqrt(float64(limits.MinPixels)/area))
	scaled := math.Max(1, up)
	down := math.Min(
		limitOrInfinite(limits.MaxEdge)/(math.Max(width, height)*scaled),
		math.Sqrt(limitOrInfinite(limits.MaxPixels)/area)/scaled,
	)
	// Round away from a limit the size reached, including one it lands on
	// exactly, so the result never crosses it.
	round := math.Round
	switch {
	case down <= 1:
		round = math.Floor
	case up >= 1:
		round = math.Ceil
	}
	snap := func(edge float64) int {
		value := round(toSixDecimals(edge*scaled*math.Min(1, down)/float64(multiple))) * float64(multiple)
		if value < float64(multiple) {
			value = float64(multiple)
		}
		return int(value)
	}
	return Size{Width: snap(width), Height: snap(height)}
}

// limitOrInfinite converts a pixel limit into a divisor, where zero means "no
// limit" rather than "zero pixels".
func limitOrInfinite(limit int) float64 {
	if limit <= 0 {
		return math.Inf(1)
	}
	return float64(limit)
}

// toSixDecimals matches the reference implementation's `toFixed(6)`: rounding
// before the floor/ceil decision keeps floating-point noise from pushing a size
// one step over a limit it exactly meets.
func toSixDecimals(value float64) float64 {
	return math.Round(value*1e6) / 1e6
}

// Nearest returns the listed size closest to the shape: nearest aspect ratio
// first, then nearest pixel count. Lists are short, so an exhaustive scan is both
// the simplest and the exact answer.
func Nearest(shape Shape, sizes []Size) Size {
	if len(sizes) == 0 {
		return Size{}
	}
	ratio := math.Log(shape.Ratio())
	area := math.Log(shape.TargetPixels())
	distance := func(size Size) (float64, float64) {
		return math.Abs(math.Log(size.AspectRatio()) - ratio),
			math.Abs(math.Log(float64(size.Width*size.Height)) - area)
	}
	best := sizes[0]
	bestRatio, bestArea := distance(best)
	for _, size := range sizes[1:] {
		sizeRatio, sizeArea := distance(size)
		switch {
		case math.Abs(sizeRatio-bestRatio) > 1e-9:
			if sizeRatio < bestRatio {
				best, bestRatio, bestArea = size, sizeRatio, sizeArea
			}
		case sizeArea < bestArea:
			best, bestRatio, bestArea = size, sizeRatio, sizeArea
		}
	}
	return best
}

// SizePolicy is what one model accepts for width/height: either a fixed list
// (`Fixed`) or free sizes inside `Limits`. Exactly one of the two is set, which
// `Resolve` relies on.
type SizePolicy struct {
	Fixed  []Size
	Limits SizingLimits
}

// FixedSizes is a policy that only accepts the listed sizes.
func FixedSizes(sizes ...Size) SizePolicy { return SizePolicy{Fixed: sizes} }

// FreeSizes is a policy that accepts any size inside limits.
func FreeSizes(limits SizingLimits) SizePolicy { return SizePolicy{Limits: limits} }

// Resolve lowers a shape to a pixel size. The second return value is false when
// the shape requests nothing, which means the caller must leave the size to the
// host rather than invent one.
func (p SizePolicy) Resolve(shape Shape) (Size, bool) {
	if !shape.Requested() {
		return Size{}, false
	}
	if len(p.Fixed) > 0 {
		return Nearest(shape, p.Fixed), true
	}
	return Fit(shape, p.Limits), true
}

// OpenAISizePolicy is the size table of the OpenAI image model families, which
// gateways proxying `openai-images` inherit verbatim:
//
//   - `dall-e-2` — 256, 512 and 1024 squares;
//   - `dall-e-3` — 1024², 1792×1024, 1024×1792;
//   - `gpt-image-1` / `chatgpt-image*` — 1024², 1536×1024, 1024×1536;
//   - `gpt-image-2` and later — free sizes, 16-pixel grid, edges up to 3840,
//     area 655 360…8 294 400 px, ratio up to 3:1;
//   - anything else (gateway-hosted models) — free sizes on a 16-pixel grid,
//     because a gateway forwards `size` to a host whose limits Goa cannot know.
func OpenAISizePolicy(model string) SizePolicy {
	id := model
	if slash := strings.LastIndexByte(id, '/'); slash >= 0 {
		id = id[slash+1:]
	}
	switch {
	case strings.HasPrefix(id, "dall-e-2"):
		return FixedSizes(
			Size{Width: 256, Height: 256},
			Size{Width: 512, Height: 512},
			Size{Width: 1024, Height: 1024},
		)
	case strings.HasPrefix(id, "dall-e-3"):
		return FixedSizes(
			Size{Width: 1024, Height: 1024},
			Size{Width: 1792, Height: 1024},
			Size{Width: 1024, Height: 1792},
		)
	case strings.HasPrefix(id, "gpt-image-1"), strings.HasPrefix(id, "chatgpt-image"):
		return FixedSizes(
			Size{Width: 1024, Height: 1024},
			Size{Width: 1536, Height: 1024},
			Size{Width: 1024, Height: 1536},
		)
	case strings.HasPrefix(id, "gpt-image-"):
		return FreeSizes(SizingLimits{
			Multiple:  16,
			MaxEdge:   3840,
			MinPixels: 655360,
			MaxPixels: 8294400,
			MaxRatio:  3,
		})
	default:
		return FreeSizes(SizingLimits{Multiple: 16})
	}
}
