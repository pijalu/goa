// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"strings"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/tuirender"
)

// callLabelLimit caps the prompt shown in a call header, so one long brief cannot
// flood a scrollback line.
const callLabelLimit = 60

// Renderer renders generate_image calls and results in the TUI (§12).
//
// It renders no pixels: the TUI has no graphics protocol support, so a renderer
// that pretended to show the image would lie. It shows the facts instead — what was
// asked, where it landed, how big it is — and leaves viewing to `read`.
type Renderer struct{}

var _ tuirender.ToolRenderer = (*Renderer)(nil)

// NewRenderer builds the renderer registered for the tool name.
func NewRenderer() *Renderer { return &Renderer{} }

// RenderCall returns the call header: the verb, then the first 60 characters of the
// prompt. Non-empty `images` makes it an edit, which is the one distinction that
// changes what the user expects to happen.
func (r *Renderer) RenderCall(args map[string]any, ctx tuirender.RenderContext) string {
	verb := "🎨 generate image"
	if images := argStrings(args, "images"); len(images) > 0 {
		verb = "🎨 edit image"
	}
	prompt, _ := args["prompt"].(string)
	label := truncate(oneLine(prompt), callLabelLimit)
	header := verb
	if label != "" {
		header += ": " + ansi.Bold + label + ansi.BoldReset
	}
	if ctx.IsPartial && label != "" {
		header += "…"
	}
	return header
}

// RenderResult returns the result body. The tool's own text is already one line per
// fact (§8.1), so the renderer shows it as-is when expanded and only the first line
// when collapsed — ten generations in a row stay readable.
func (r *Renderer) RenderResult(output string, ctx tuirender.RenderContext) string {
	if ctx.IsError || output == "" {
		return output
	}
	if ctx.Expanded {
		return strings.TrimRight(output, "\n")
	}
	return firstLine(output)
}

// RenderPartial shows the prompt as soon as its argument is complete, so the call
// is identifiable while the host is still generating.
func (r *Renderer) RenderPartial(args map[string]any, _ tuirender.RenderContext) string {
	prompt, _ := args["prompt"].(string)
	label := truncate(oneLine(prompt), callLabelLimit)
	if label == "" {
		return ""
	}
	return "prompt: " + label
}

// PreviewLines keeps the collapsed block to the single summary line.
func (r *Renderer) PreviewLines() int { return 1 }

// HideResultWhenCollapsed keeps the summary line visible: a generation is a user
// -visible act, so collapsing it away would hide the only evidence it happened.
func (r *Renderer) HideResultWhenCollapsed() bool { return false }

// SummarizeResult gives the scrolled-off echo the saved path, which is the detail a
// user scrolls back for.
func (r *Renderer) SummarizeResult(output string, ctx tuirender.RenderContext) string {
	if ctx.IsError {
		return ""
	}
	line := firstLine(output)
	if strings.HasPrefix(line, "Saved: ") {
		return strings.TrimPrefix(line, "Saved: ")
	}
	return ""
}

// argStrings reads a string-array argument, tolerating the []any shape a JSON
// decoder produces.
func argStrings(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			if text, ok := entry.(string); ok && text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

// oneLine collapses a multi-line prompt onto one line for a header.
func oneLine(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// truncate shortens text to maxLen runes, counting runes so a multi-byte prompt
// cannot be cut mid-character.
func truncate(text string, maxLen int) string {
	runes := []rune(text)
	if len(runes) <= maxLen {
		return text
	}
	return string(runes[:maxLen-1]) + "…"
}
