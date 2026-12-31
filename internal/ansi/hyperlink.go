// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package ansi

import "strings"

// HyperlinkClose closes the active OSC-8 hyperlink (empty target). SGR reset
// (Reset) does NOT close a hyperlink: the target is OSC state, not a pen
// attribute, so a row that stops while a link is open leaves every cell a
// following write paints linked.
const HyperlinkClose = Esc + "]8;;\x07"

// hyperlinkOpen is the OSC-8 introducer: ESC ] 8 ; params ; url.
const hyperlinkOpen = Esc + "]8;"

// LeavesHyperlinkOpen reports whether s ends with an OSC-8 hyperlink still
// open: the last legitimately terminated link sequence in s carries a
// non-empty target. Rows truncated to the terminal width lose their closing
// sequence exactly here, so the caller must reap the dangling link before the
// next row is written.
func LeavesHyperlinkOpen(s string) bool {
	if !strings.Contains(s, hyperlinkOpen) {
		return false
	}
	open := false
	for i := 0; i < len(s); {
		rel := strings.Index(s[i:], hyperlinkOpen)
		if rel < 0 {
			break
		}
		start := i + rel
		end := scanOSCLikeRegex(s, start+len(hyperlinkOpen))
		if end == 0 {
			// Unterminated: it never took effect on the terminal either.
			break
		}
		open = hyperlinkTargetOpen(s[start+len(hyperlinkOpen) : end])
		i = end
	}
	return open
}

// hyperlinkTargetOpen reports whether an OSC-8 payload (params ; url plus its
// terminator) targets a hyperlink. An empty url closes the link.
func hyperlinkTargetOpen(payload string) bool {
	inner := strings.TrimSuffix(strings.TrimSuffix(payload, "\x07"), Esc+"\\")
	idx := strings.IndexByte(inner, ';')
	if idx < 0 {
		return false
	}
	return inner[idx+1:] != ""
}
