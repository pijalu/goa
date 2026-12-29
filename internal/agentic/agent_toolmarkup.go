// SPDX-License-Identifier: GPL-3.0-or-later
//
// The agent-facing seam of text tool-call recovery. The interface is
// defined here — next to its only consumer, the healing policy — while the
// production implementation (toolCallMarkup) lives with the wire dialects
// it inspects. The agent layer reasons about "markup facts" only; no
// dialect name, delimiter or regex may appear on this side of the seam.

package agentic

// The seam file needs no imports: the interface and its small set helpers
// are pure.

// ToolCallMarkupInspector answers the questions the healing policy needs
// about raw model output, without leaking any wire dialect into the agent
// layer:
//
//   - RecoverableSignal: is there markup Parse could recover?
//   - Parse: recover the executable calls (truncation-tolerant).
//   - FoldedInvokes: names of blocks that fold completely.
//   - NamedInvokes: names of ALL blocks, folded or not — the difference
//     against FoldedInvokes is the dropped-call surface.
//   - OrphanFragments: markup remnants with no call identity at all
//     (truncated-stream signature), distinct from dialect documentation.
//   - Strip: remove every markup remnant from text.
//   - ContainsRawTag: does text still carry a raw markup tag (open or
//     close)? The streaming display path uses it to hold back text that a
//     later delta may still complete into a block.
type ToolCallMarkupInspector interface {
	RecoverableSignal(text string, allowGeneric bool) bool
	Parse(text string, idOffset int, allowGeneric bool) []parsedToolCall
	FoldedInvokes(text string) []string
	NamedInvokes(text string) []string
	OrphanFragments(text string) bool
	Strip(text string, final bool) string
	ContainsRawTag(text string) bool
}

// markup returns the agent's wired inspector, substituting the package
// default when the agent was built without one (struct literals in tests).
func (a *Agent) markup() ToolCallMarkupInspector {
	if a.markupIns != nil {
		return a.markupIns
	}
	return defaultToolCallMarkup
}

// filterNames keeps the names accepted by accept, preserving order.
func filterNames(names []string, accept func(string) bool) []string {
	var out []string
	for _, name := range names {
		if accept(name) {
			out = append(out, name)
		}
	}
	return out
}

// namesNotIn returns names minus the set built from exclude.
func namesNotIn(names []string, exclude map[string]bool) []string {
	var out []string
	for _, name := range names {
		if !exclude[name] {
			out = append(out, name)
		}
	}
	return out
}

// nameSet builds a set from names.
func nameSet(names []string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}
