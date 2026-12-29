// SPDX-License-Identifier: GPL-3.0-or-later

package tui

import (
	"strings"
	"testing"
)

// TestThinkingBlock_EmptyAndWhitespaceRenderZeroLines pins the contract that
// empty or whitespace-only thinking never renders a bare `▾ thinking...` box
// (export goa-export-20261229-231445: whitespace/placeholder reasoning after
// tool calls rendered header-only empty thinking blocks).
func TestThinkingBlock_EmptyAndWhitespaceRenderZeroLines(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		expanded bool
	}{
		{"empty expanded", "", true},
		{"single space expanded", " ", true},
		{"whitespace mix expanded", "\n\t  \n", true},
		{"empty collapsed", "", false},
		{"space collapsed", " ", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newThinkingBlock(tt.text)
			m.expanded = tt.expanded
			if lines := m.Render(80); len(lines) != 0 {
				t.Errorf("thinkingBlock.Render(%q, expanded=%v) returned %d lines (%q), want 0", tt.text, tt.expanded, len(lines), lines)
			}
		})
	}
}

// TestChatViewport_EmptyThinkingAddsNoThinkingHeader verifies the suppression
// through the full ChatViewport render path: adding whitespace-only thinking
// followed by tool/text content leaves no bare thinking header behind.
func TestChatViewport_EmptyThinkingAddsNoThinkingHeader(t *testing.T) {
	cv := NewChatViewport()
	cv.AddThinkingBlock(" ", true)
	out := strings.Join(cv.Render(100), "\n")
	if strings.Contains(out, "thinking...") {
		t.Errorf("whitespace-only thinking block rendered a thinking header: %q", out)
	}
}

// TestThinkingBlock_NonEmptyExpandedAndCollapsed verifies normal rendering is
// unchanged for non-empty thinking blocks.
func TestThinkingBlock_NonEmptyExpandedAndCollapsed(t *testing.T) {
	m := newThinkingBlock("alpha\nbeta")
	expanded := strings.Join(m.Render(80), "\n")
	if !strings.Contains(expanded, "thinking...") || !strings.Contains(expanded, "alpha") || !strings.Contains(expanded, "beta") {
		t.Errorf("expanded thinking missing header or body: %q", expanded)
	}

	m.expanded = false
	collapsed := strings.Join(m.Render(80), "\n")
	if !strings.Contains(collapsed, "thinking...") {
		t.Errorf("collapsed thinking missing header: %q", collapsed)
	}
	if strings.Contains(collapsed, "alpha") {
		t.Errorf("collapsed thinking still shows body: %q", collapsed)
	}
}
