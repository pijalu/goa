// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"strings"
	"testing"
)

// webfetchBoundsTool builds a tool with the production config defaults so the
// bound tests exercise the same max_lines handling a live call gets.
func webfetchBoundsTool() *WebFetchTool {
	return &WebFetchTool{Config: WebFetchConfig{MaxLinesDefault: 250, MaxLinesHard: 4096}}
}

// TestWebFetchRenderEntryEmptyDocument pins B59: a response whose extracted
// content converts to an empty Markdown string makes splitLines return zero
// lines, and the previous code sliced lines[start-1:end] with start==0,
// panicking with "slice bounds out of range [-1:]" — a runtime panic in place
// of a tool error, for a URL the NETGEAR page reproduced.
func TestWebFetchRenderEntryEmptyDocument(t *testing.T) {
	tool := webfetchBoundsTool()
	meta := WebFetchMeta{ContentType: "text/html"}

	for _, tc := range []struct {
		name     string
		markdown string
	}{
		{name: "empty", markdown: ""},
		{name: "single newline", markdown: "\n"},
		{name: "blank lines only", markdown: "\n\n\n"},
		{name: "spaces and newline", markdown: "   \n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := tool.renderEntry("https://example.com/empty", []byte(tc.markdown), webfetchParams{StartLine: 1, MaxLines: 250}, meta)
			if !strings.HasPrefix(out, "webfetch https://example.com/empty:") {
				t.Fatalf("missing header: %q", out)
			}
			if !strings.Contains(out, "empty document") {
				t.Errorf("empty response must be reported explicitly, got %q", out)
			}
			if strings.Contains(out, "ttl:") {
				t.Errorf("an empty response must not also print a line-count/ttl footer: %q", out)
			}
		})
	}
}

// TestWebFetchRenderGoaDocEntryEmptyDocument pins the second unguarded slice
// site: views render the embedded-doc block with the same clamp.
func TestWebFetchRenderGoaDocEntryEmptyDocument(t *testing.T) {
	out := renderGoaDocEntry("goa://docs/EMPTY", "", webfetchParams{StartLine: 1, MaxLines: 250})
	if !strings.Contains(out, "empty document") {
		t.Errorf("empty embedded doc must be reported explicitly, got %q", out)
	}
}

// TestWebFetchRenderEntryNegativeMaxLines pins the second panic class in the
// same function: max_lines is not validated, and selected[:p.MaxLines] with a
// negative value panics with "slice bounds out of range [:-5]".
func TestWebFetchRenderEntryNegativeMaxLines(t *testing.T) {
	tool := webfetchBoundsTool()
	markdown := "line one\nline two\nline three"

	p, err := tool.parseParams(`{"url":"https://example.com/x","max_lines":-5}`)
	if err != nil {
		t.Fatalf("parseParams: %v", err)
	}
	if p.MaxLines != 250 {
		t.Errorf("negative max_lines must fall back to the default (250), got %d", p.MaxLines)
	}

	out := tool.renderEntry("https://example.com/x", []byte(markdown), p, WebFetchMeta{})
	if !strings.Contains(out, "line one") {
		t.Errorf("rendered output lost the content: %q", out)
	}
	if !strings.Contains(out, "3 lines shown") {
		t.Errorf("negative max_lines must not cap the output, got %q", out)
	}
}

// TestWebFetchParseParamsClamps checks the remaining out-of-range inputs.
func TestWebFetchParseParamsClamps(t *testing.T) {
	tool := webfetchBoundsTool()

	for _, tc := range []struct {
		name    string
		input   string
		wantMax int
		wantMin int
	}{
		{name: "zero max_lines", input: `{"url":"https://e.com","max_lines":0}`, wantMax: 250},
		{name: "max_lines above hard limit", input: `{"url":"https://e.com","max_lines":99999}`, wantMax: 4096},
		{name: "negative start_line", input: `{"url":"https://e.com","start_line":-3,"max_lines":10}`, wantMax: 10, wantMin: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := tool.parseParams(tc.input)
			if err != nil {
				t.Fatalf("parseParams: %v", err)
			}
			if p.MaxLines != tc.wantMax {
				t.Errorf("max_lines = %d, want %d", p.MaxLines, tc.wantMax)
			}
			if p.StartLine < 1 {
				t.Errorf("start_line = %d, want >= 1", p.StartLine)
			}
		})
	}

	// A tool whose config never supplied max_lines values must still produce a
	// positive cap: the old code zeroed max_lines against a zero hard limit.
	bare := &WebFetchTool{}
	p, err := bare.parseParams(`{"url":"https://e.com"}`)
	if err != nil {
		t.Fatalf("parseParams: %v", err)
	}
	if p.MaxLines < 1 {
		t.Errorf("unconfigured max_lines = %d, want >= 1", p.MaxLines)
	}
}

// TestClampLineRangeNeverReturnsZeroStart is the invariant behind B59: every
// caller slices lines[start-1:end], so start must be usable as a 1-based index
// even for an empty document.
func TestClampLineRangeNeverReturnsZeroStart(t *testing.T) {
	for _, tc := range []struct {
		name       string
		start, end int
		total, max int
	}{
		{name: "empty document", start: 0, end: 0, total: 0, max: 250},
		{name: "empty document explicit start", start: 1, end: 10, total: 0, max: 250},
		{name: "start beyond total", start: 99, end: 0, total: 3, max: 250},
		{name: "end before start", start: 5, end: 2, total: 10, max: 250},
		{name: "negative start", start: -4, end: 3, total: 10, max: 250},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start, end := clampLineRange(tc.start, tc.end, tc.total, tc.max)
			if start < 1 {
				t.Errorf("clampLineRange start = %d, want >= 1 (end=%d)", start, end)
			}
			if end < 0 {
				t.Errorf("clampLineRange end = %d, want >= 0", end)
			}
			if start > end+1 {
				t.Errorf("clampLineRange start = %d beyond end = %d", start, end)
			}
			// The slice every caller performs must be in bounds.
			lines := make([]string, tc.total)
			_ = lines[start-1 : end]
		})
	}
}
