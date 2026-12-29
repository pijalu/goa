// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/agentic/provider/schema"
)

// report is the model-facing text plus the attachment list. They are built
// together because they must agree: the text names every path it lists, and the
// attachments are exactly those paths (§8.1).
type report struct {
	text  string
	paths []string
}

// render builds the result text (§8.1). Rules, in order of how often they bite:
//   - every saved path appears, so the model never guesses a filename;
//   - the paths are project-relative when inside the project, absolute otherwise;
//   - dimensions and byte sizes appear only when known;
//   - no base64 ever: it would double the context for no information;
//   - the attachment is phrased conditionally, because the tool cannot know
//     whether the active chat model accepts images;
//   - a model that refused the call before this one is named, so the
//     substitution is never silent.
func render(c call, saved []saveResult, response *schema.ImageResponse, refused []refusal) report {
	var b strings.Builder
	b.WriteString(headline(c, saved, response))
	b.WriteString("\n")
	b.WriteString(pathLines(c.jail.projectDir, saved))
	b.WriteString(fallbackLine(refused, c.ref))
	b.WriteString(skippedProvidersLine(c.skippedProviders))
	if c.plan.note != "" {
		b.WriteString("Note: " + c.plan.note + "\n")
	}
	if extra := contextLines(c, response); extra != "" {
		b.WriteString(extra)
	}
	b.WriteString(attachmentLine(len(saved)))
	return report{text: b.String(), paths: savedPaths(saved)}
}

// skippedProvidersLine names the providers skipped up front because an earlier
// call in this session found them quota-exhausted, so a straight-to-fallback
// success is never a silent substitution (§10.1).
func skippedProvidersLine(skipped []string) string {
	if len(skipped) == 0 {
		return ""
	}
	return fmt.Sprintf("Note: skipped session quota-exhausted provider(s): %s; used remaining allowed candidates.\n",
		strings.Join(skipped, ", "))
}

// withSkippedProviders appends the skipped-provider note to an exhausted walk's
// error hint without touching single-candidate errors (skipped is empty there).
func withSkippedProviders(toolErr *internal.ToolError, skipped []string) *internal.ToolError {
	if toolErr == nil || len(skipped) == 0 {
		return toolErr
	}
	out := *toolErr
	note := strings.TrimSpace(skippedProvidersLine(skipped))
	if out.HintText == "" {
		out.HintText = note
	} else {
		out.HintText += "\n" + note
	}
	return &out
}

// headline is the "Generated N images with <ref> …" first line.
func headline(c call, saved []saveResult, response *schema.ImageResponse) string {
	verb := "Generated"
	if c.request.HasEdits() {
		verb = fmt.Sprintf("Edited (%d reference%s)", len(c.request.Images), plural(len(c.request.Images)))
	}
	shape := shapeOf(saved, response)
	line := fmt.Sprintf("%s %d image%s with %s", verb, len(saved), plural(len(saved)), refNames(c.ref))
	if shape != "" {
		line += " (" + shape + ")"
	}
	return line + "."
}

// plural is the English s, kept in one place so the count and the noun cannot
// disagree.
func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// shapeOf renders "1536x1024, 3.1 MiB" for a single image, or the shared size for
// several. Unknown dimensions are omitted rather than guessed.
func shapeOf(saved []saveResult, response *schema.ImageResponse) string {
	parts := make([]string, 0, 2)
	if size := sizeOf(response); size != "" {
		parts = append(parts, size)
	}
	if len(saved) == 1 {
		parts = append(parts, byteSize(saved[0].Bytes))
	}
	return strings.Join(parts, ", ")
}

// sizeOf returns "WxH" when every image reports the same dimensions.
func sizeOf(response *schema.ImageResponse) string {
	if response == nil || len(response.Images) == 0 {
		return ""
	}
	first := response.Images[0]
	if first.Width <= 0 || first.Height <= 0 {
		return ""
	}
	for _, asset := range response.Images[1:] {
		if asset.Width != first.Width || asset.Height != first.Height {
			return ""
		}
	}
	return fmt.Sprintf("%dx%d", first.Width, first.Height)
}

// pathLines lists every saved file, one per line, with its size when there are
// several images (the single-image case puts the size in the headline).
func pathLines(projectDir string, saved []saveResult) string {
	var b strings.Builder
	if len(saved) == 1 {
		b.WriteString("Saved: " + displayPath(saved[0].Path, projectDir))
		b.WriteString("\n")
		return b.String()
	}
	b.WriteString("Saved:\n")
	for _, file := range saved {
		fmt.Fprintf(&b, "  %s (%s)\n", displayPath(file.Path, projectDir), byteSize(file.Bytes))
	}
	return b.String()
}

// contextLines adds the host's prose and the cost/usage annotation when present.
func contextLines(c call, response *schema.ImageResponse) string {
	var b strings.Builder
	if response != nil && response.Text != "" {
		b.WriteString("Provider note: " + firstLine(response.Text) + "\n")
	}
	if cost := costLine(c, response); cost != "" {
		b.WriteString(cost + "\n")
	}
	return b.String()
}

// attachmentLine phrases the attachment conditionally: `appendToolResults` drops
// images for text-only models and says so itself, so the tool must not claim the
// attachment happened (§8.1).
func attachmentLine(count int) string {
	what, them := "the image", "it"
	if count > 1 {
		what, them = "the images", "them"
	}
	return fmt.Sprintf("If %s %s attached above, no need to read %s again; otherwise call read "+
		"with include_image: true to view %s.\n", what, isAre(count), them, them)
}

// isAre agrees with the count.
func isAre(count int) string {
	if count == 1 {
		return "is"
	}
	return "are"
}

// costLine renders the declared per-image price and the host's usage (§14). Both
// halves are omitted when unknown: a guessed cost is worse than no cost.
func costLine(c call, response *schema.ImageResponse) string {
	parts := make([]string, 0, 2)
	if c.jail.cfg.ImageCostUSD > 0 {
		total := c.jail.cfg.ImageCostUSD * float64(len(savedOrZero(response)))
		parts = append(parts, fmt.Sprintf("≈ $%.2f", total))
	}
	if usage := usageLine(response); usage != "" {
		parts = append(parts, usage)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Cost: " + strings.Join(parts, " · ")
}

// savedOrZero returns the images so the cost multiplies by what was produced, not
// by what was requested.
func savedOrZero(response *schema.ImageResponse) []schema.ImageAsset {
	if response == nil {
		return nil
	}
	return response.Images
}

// usageLine renders the host's token usage as "1234 in / 56 out" when it reported
// recognizable counts.
func usageLine(response *schema.ImageResponse) string {
	if response == nil {
		return ""
	}
	in, out := usageCounts(response.Usage)
	switch {
	case in > 0 && out > 0:
		return fmt.Sprintf("%d in / %d out tokens", in, out)
	case in > 0:
		return fmt.Sprintf("%d in tokens", in)
	case out > 0:
		return fmt.Sprintf("%d out tokens", out)
	default:
		return ""
	}
}

// usageCounts pulls input/output token counts out of the host's usage map, which is
// kept as raw JSON because every protocol names them differently.
func usageCounts(usage map[string]any) (int, int) {
	return firstCount(usage, "input_tokens", "prompt_tokens", "promptTokenCount"),
		firstCount(usage, "output_tokens", "completion_tokens", "candidatesTokenCount")
}

// firstCount returns the first key that holds a usable number.
func firstCount(usage map[string]any, keys ...string) int {
	for _, key := range keys {
		if count, ok := usage[key].(float64); ok && count > 0 {
			return int(count)
		}
		if count, ok := usage[key].(int); ok && count > 0 {
			return count
		}
	}
	return 0
}

// savedPaths is the attachment list: absolute paths, because the loader that reads
// them back must not depend on a working directory.
func savedPaths(saved []saveResult) []string {
	paths := make([]string, 0, len(saved))
	for _, file := range saved {
		paths = append(paths, file.Path)
	}
	return paths
}

// displayPath renders a path relative to the project when it is inside it, and
// absolute otherwise. A relative path is what the model should pass to `read`, and
// an absolute one is the only unambiguous form outside the project.
func displayPath(path, projectDir string) string {
	relative, err := filepath.Rel(projectDir, path)
	if err != nil || strings.HasPrefix(relative, "..") {
		return path
	}
	return relative
}

// byteSize renders a byte count the way a person reads it.
func byteSize(count int) string {
	const unit = 1024
	if count < unit {
		return fmt.Sprintf("%d B", count)
	}
	value := float64(count)
	for _, suffix := range []string{"KiB", "MiB", "GiB"} {
		value /= unit
		if value < unit {
			return fmt.Sprintf("%.1f %s", value, suffix)
		}
	}
	return fmt.Sprintf("%.1f TiB", value/unit)
}
