// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package imagegen

import (
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/tuirender"
)

// TestRenderCallLabelsGenerationAndEdit pins the one distinction the header makes: a
// call with input images reworks existing ones, and the user should see that before the
// result arrives.
func TestRenderCallLabelsGenerationAndEdit(t *testing.T) {
	r := NewRenderer()
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"generate", map[string]any{"prompt": "a red fox in snow"}, "generate image"},
		{"edit", map[string]any{"prompt": "at dusk", "images": []any{"fox.png"}}, "edit image"},
		{"edit as strings", map[string]any{"prompt": "at dusk", "images": []string{"fox.png"}}, "edit image"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			header := ansi.Strip(r.RenderCall(tc.args, tuirender.RenderContext{}))
			if !strings.Contains(header, tc.want) {
				t.Fatalf("RenderCall() = %q, want it to contain %q", header, tc.want)
			}
		})
	}
}

// TestRenderCallShowsPartialPrompt covers the streaming case: the prompt arrives before
// the call completes, and an identifying header is the whole point of RenderPartial.
func TestRenderCallShowsPartialPrompt(t *testing.T) {
	r := NewRenderer()
	partial := r.RenderPartial(map[string]any{"prompt": "a red fox"}, tuirender.RenderContext{IsPartial: true})
	if !strings.Contains(ansi.Strip(partial), "a red fox") {
		t.Fatalf("RenderPartial() = %q, want the prompt preview", partial)
	}
	if got := r.RenderPartial(map[string]any{}, tuirender.RenderContext{IsPartial: true}); got != "" {
		t.Fatalf("RenderPartial() with no prompt = %q, want empty", got)
	}
}

// TestRenderCallTruncatesLongPrompt keeps a long brief from flooding a scrollback line,
// and counts runes so a multi-byte prompt cannot be cut mid-character.
func TestRenderCallTruncatesLongPrompt(t *testing.T) {
	r := NewRenderer()
	long := strings.Repeat("é", 200)
	header := ansi.Strip(r.RenderCall(map[string]any{"prompt": long}, tuirender.RenderContext{}))
	if !strings.Contains(header, "…") {
		t.Fatalf("RenderCall() = %q, want a truncation marker", header)
	}
	if !strings.Contains(header, strings.Repeat("é", callLabelLimit-1)) {
		t.Fatalf("RenderCall() dropped the rune-aligned prefix: %q", header)
	}
}

// TestRenderResultCollapsesToFirstLine keeps ten generations in a row readable: the
// collapsed block is the summary line, and the full text is one expansion away.
func TestRenderResultCollapsesToFirstLine(t *testing.T) {
	r := NewRenderer()
	output := "Generated 1 image with openai/gpt-image-1 (1024x1024, 1.5 MB)\nSaved: generated-images/fox.png\n"

	collapsed := r.RenderResult(output, tuirender.RenderContext{})
	if strings.Contains(collapsed, "Saved:") {
		t.Fatalf("RenderResult(collapsed) = %q, want only the first line", collapsed)
	}
	expanded := r.RenderResult(output, tuirender.RenderContext{Expanded: true})
	if !strings.Contains(expanded, "Saved:") {
		t.Fatalf("RenderResult(expanded) = %q, want the whole text", expanded)
	}
	if strings.HasSuffix(expanded, "\n") {
		t.Fatalf("RenderResult(expanded) = %q, want the trailing newline trimmed", expanded)
	}
}

// TestRenderResultPassesErrorsThrough keeps the failure text exactly as the tool wrote
// it: a renderer that reformatted an error could hide the hint that fixes it.
func TestRenderResultPassesErrorsThrough(t *testing.T) {
	r := NewRenderer()
	output := "generate_image failed [content_policy]: the prompt was rejected\n"
	if got := r.RenderResult(output, tuirender.RenderContext{IsError: true}); got != output {
		t.Fatalf("RenderResult(error) = %q, want the output untouched", got)
	}
}

// TestSummarizeResultReportsSavedPath is what the scrolled-off echo shows: the file the
// user scrolls back to find.
func TestSummarizeResultReportsSavedPath(t *testing.T) {
	r := NewRenderer()
	output := "Generated 1 image with openai/gpt-image-1 (1024x1024, 1.5 MB)\nSaved: generated-images/fox.png\n"
	if got := r.SummarizeResult(output, tuirender.RenderContext{}); got != "generated-images/fox.png" {
		t.Fatalf("SummarizeResult() = %q, want the saved path", got)
	}
	if got := r.SummarizeResult(output, tuirender.RenderContext{IsError: true}); got != "" {
		t.Fatalf("SummarizeResult(error) = %q, want empty", got)
	}
	if got := r.SummarizeResult("Note: no session id\n", tuirender.RenderContext{}); got != "" {
		t.Fatalf("SummarizeResult(no saved path) = %q, want empty", got)
	}
}

// TestPreviewPolicy pins the collapse behaviour: one line, always visible, because a
// generation is a user-visible act and hiding it would hide the only evidence.
func TestPreviewPolicy(t *testing.T) {
	r := NewRenderer()
	if got := r.PreviewLines(); got != 1 {
		t.Fatalf("PreviewLines() = %d, want 1", got)
	}
	if r.HideResultWhenCollapsed() {
		t.Fatal("HideResultWhenCollapsed() = true, want the summary line visible")
	}
}
