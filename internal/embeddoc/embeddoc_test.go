// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package embeddoc

import (
	"embed"
	"strings"
	"testing"
)

//go:embed testdata/*.md
var testFS embed.FS

func TestStripHTMLComments(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"no comments", "hello\nworld", "hello\nworld"},
		{"leading SPDX block", "<!--\nSPDX-License-Identifier: GPL-3.0-or-later\n-->\n\n# Title\nbody", "# Title\nbody"},
		{"multiple leading comments", "<!-- a -->\n<!-- b -->\ntext", "text"},
		{"mid-document comment", "before\n<!-- note -->\nafter", "before\n\nafter"},
		{"inline comment", "a <!-- hidden --> b", "a  b"},
		{"multi-line comment keeps line structure", "start <!-- one\ntwo\nthree --> end", "start \n\n end"},
		{"unterminated drops to EOF", "keep <!-- never closed\ngone\ngone", "keep"},
		{"fenced code preserved", "text\n```html\n<!-- in code -->\n```\nafter", "text\n```html\n<!-- in code -->\n```\nafter"},
		{"tilde fence preserved", "~~~\n<!-- in code -->\n~~~\n<!-- real -->", "~~~\n<!-- in code -->\n~~~"},
		{"comment after closed fence", "```\ncode\n```\n<!-- trailing -->\nend", "```\ncode\n```\n\nend"},
		{"fence with language then comment", "```go\n// <!-- not a comment -->\n```\nvisible <!-- gone -->", "```go\n// <!-- not a comment -->\n```\nvisible"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(StripHTMLComments([]byte(tt.input))); got != tt.want {
				t.Errorf("StripHTMLComments(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestLoadText(t *testing.T) {
	tests := []struct {
		name     string
		file     string
		expected string
	}{
		{"existing file", "testdata/plain.md", "plain text"},
		{"missing file", "testdata/missing.md", ""},
		{"trimmed whitespace", "testdata/spaces.md", "trimmed"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := LoadText(testFS, tt.file)
			if got != tt.expected {
				t.Errorf("LoadText(%q) = %q, want %q", tt.file, got, tt.expected)
			}
		})
	}
}

func TestParseDocument_WithFrontmatter(t *testing.T) {
	doc, err := LoadDocument(testFS, "testdata/frontmatter.md")
	if err != nil {
		t.Fatalf("LoadDocument failed: %v", err)
	}

	if got := doc.Body; got != "body content" {
		t.Errorf("Body = %q, want %q", got, "body content")
	}

	if got, ok := doc.Frontmatter["name"].(string); !ok || got != "test" {
		t.Errorf("Frontmatter[name] = %v, want %q", doc.Frontmatter["name"], "test")
	}

	if got, ok := doc.Frontmatter["count"].(int); !ok || got != 42 {
		t.Errorf("Frontmatter[count] = %v, want %d", doc.Frontmatter["count"], 42)
	}
}

func TestParseDocument_WithoutFrontmatter(t *testing.T) {
	doc, err := LoadDocument(testFS, "testdata/plain.md")
	if err != nil {
		t.Fatalf("LoadDocument failed: %v", err)
	}
	if len(doc.Frontmatter) != 0 {
		t.Errorf("expected empty frontmatter, got %v", doc.Frontmatter)
	}
	if doc.Body != "plain text" {
		t.Errorf("Body = %q, want %q", doc.Body, "plain text")
	}
}

func TestParseDocument_MissingFile(t *testing.T) {
	_, err := LoadDocument(testFS, "testdata/nope.md")
	if err == nil {
		t.Error("expected error for missing file")
	}
}

// TestNormalizeEOL pins the EOL normalization contract: carriage returns are
// transport artifacts from a CRLF checkout, never content.
func TestNormalizeEOL(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"lf untouched", "a\nb\n", "a\nb\n"},
		{"empty", "", ""},
		{"crlf", "a\r\nb\r\n", "a\nb\n"},
		{"lone cr", "a\rb", "a\nb"},
		{"mixed", "a\r\nb\rc\n", "a\nb\nc\n"},
		{"cr inside line content", "art\r  \n", "art\n  \n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := NormalizeEOL(tt.in); got != tt.want {
				t.Errorf("NormalizeEOL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// TestStripHTMLComments_NormalizesCRLF: a prompt/help document read from a
// CRLF checkout must not carry carriage returns into the model prompt or the
// rendered help text.
func TestStripHTMLComments_NormalizesCRLF(t *testing.T) {
	in := "<!--\r\nSPDX-License-Identifier: GPL-3.0-or-later\r\n-->\r\n\r\n# Title\r\n\r\nbody line\r\n```go\r\ncode\r\n```\r\n"
	want := "# Title\n\nbody line\n```go\ncode\n```"
	got := string(StripHTMLComments([]byte(in)))
	if got != want {
		t.Errorf("StripHTMLComments(CRLF) = %q, want %q", got, want)
	}
	if strings.ContainsRune(got, '\r') {
		t.Errorf("output still contains CR: %q", got)
	}
}
