// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/pijalu/goa/core/plan"
	"github.com/pijalu/goa/internal/ansi"
)

// TextSnapshotter produces an ANSI-free plain-text snapshot of a component's
// current content without requiring a terminal render or mutating viewport
// cursor state. Used by native chat pager/pty producers (Phase 2a).
type TextSnapshotter interface {
	PlainTextSnapshot(maxLines int) string
}

// IsPreformatted reports whether this system message view renders its body
// line-by-line as preformatted text (no Markdown reflow).
func (m *systemMessage) IsPreformatted() bool { return m != nil && m.preformatted }

// PreformattedMarker is implemented by system message views carrying
// preformatted text (checked by semantic chat serializers without rendering).
type PreformattedMarker interface {
	IsPreformatted() bool
}

// capPlainTextTail joins the last maxLines lines and bounds the result to
// maxBytes bytes (UTF-8 boundary safe). maxLines <= 0 defaults to 200 and
// maxBytes <= 0 defaults to 64 KiB.
func capPlainTextTail(text string, maxLines, maxBytes int) string {
	if maxLines <= 0 {
		maxLines = 200
	}
	if maxBytes <= 0 {
		maxBytes = 64 << 10
	}
	lines := strings.Split(text, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := ansi.Strip(strings.Join(lines, "\n"))
	if len(out) > maxBytes {
		out = out[len(out)-maxBytes:]
		for len(out) > 0 && !utf8.RuneStart(out[0]) {
			out = out[1:]
		}
	}
	return strings.TrimRight(out, "\r\n")
}

// PlainTextSnapshot returns the current plan rendered as plain Markdown lines
// without touching pager scroll/cursor fields.
func (p *PlanPager) PlainTextSnapshot(maxLines int) string {
	if p == nil {
		return ""
	}
	if p.Store != nil {
		if snap, err := p.Store.Snapshot(); err == nil {
			md, _ := plan.Render(snap)
			return capPlainTextTail(md, maxLines, 2<<20)
		}
	}
	return capPlainTextTail(strings.Join(p.lines, "\n"), maxLines, 2<<20)
}

// PlainTextSnapshot returns the review diff lines as plain text without
// mutating cursor state or calling Render.
func (p *ReviewPager) PlainTextSnapshot(maxLines int) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	if p.Session != nil {
		id := p.Session.ID
		if len(id) > 8 {
			id = id[:8]
		}
		fmt.Fprintf(&b, "Review %s  base:%s  comments:%d\n", id, p.Session.BaseRef, len(p.Session.Comments))
	}
	if len(p.lines) == 0 && p.Diff != "" {
		b.WriteString(p.Diff)
		return capPlainTextTail(b.String(), maxLines, 2<<20)
	}
	for i, l := range p.lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(ansi.Strip(l.Raw))
	}
	return capPlainTextTail(b.String(), maxLines, 2<<20)
}

// PlainTextSnapshot returns the file review header and source lines as plain text.
func (p *FileReviewPager) PlainTextSnapshot(maxLines int) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(ansi.Strip(p.title()))
	if p.Content != nil {
		for _, line := range p.Content.Lines {
			b.WriteByte('\n')
			b.WriteString(ansi.Strip(line))
		}
	}
	return capPlainTextTail(b.String(), maxLines, 2<<20)
}

// PlainTextSnapshot returns the plan status overlay content as plain text.
func (o *PlanStatusOverlay) PlainTextSnapshot(maxLines int) string {
	if o == nil || o.Store == nil {
		return ""
	}
	snap, err := o.Store.Snapshot()
	if err != nil {
		return "Error loading plan"
	}
	md, _ := plan.Render(snap)
	return capPlainTextTail(md, maxLines, 2<<20)
}
