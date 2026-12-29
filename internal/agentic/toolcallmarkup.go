// SPDX-License-Identifier: GPL-3.0-or-later
//
// Tool-call markup inspection: the dialect-facing half of text tool-call
// recovery. Every wire dialect (DeepSeek DSML, Anthropic-legacy invoke,
// OpenAI <tool_call>/<function>) is known only inside this file and
// toolcallparser.go; the agent layer consumes the ToolCallMarkupInspector
// interface (agent_toolmarkup.go) and stays dialect-free.

package agentic

import (
	"regexp"
	"strings"
)

// orphanFragmentProseLimit bounds how much prose may surround orphan markup
// fragments before the text counts as dialect documentation instead of a
// truncated call stream: documentation outlasts the markup, a truncated
// call stream does not (a stream cut mid-call leaves fragments plus at most
// a sentence of preamble).
const orphanFragmentProseLimit = 400

// toolCallMarkup is the default ToolCallMarkupInspector. It is stateless:
// dialect facts are functions of the text alone. Instantiate per agent (or
// use defaultToolCallMarkup) and stub the interface in tests that need to
// control what the healing layer "sees".
type toolCallMarkup struct{}

// newToolCallMarkup builds the production inspector.
func newToolCallMarkup() *toolCallMarkup {
	return &toolCallMarkup{}
}

// RecoverableSignal reports whether text plausibly carries tool-call markup
// that Parse could recover: true whenever a first-class dialect signal
// exists (recovered unconditionally), or when allowGeneric is set and any
// generic XML form is present (the operator opt-in). Callers cannot — and
// must not need to — tell which dialect fired.
func (m *toolCallMarkup) RecoverableSignal(text string, allowGeneric bool) bool {
	if hasDSMLSignal(text) {
		return true
	}
	return allowGeneric && hasToolSignal(text)
}

// Parse recovers executable tool calls from text: the full multi-form set
// when allowGeneric is set (the opt-in), otherwise only the first-class
// dialect. Incomplete (truncated) blocks are tolerated either way — a call
// cut mid-stream by an output limit must still be recovered.
func (m *toolCallMarkup) Parse(text string, idOffset int, allowGeneric bool) []parsedToolCall {
	if allowGeneric {
		return parseToolCallsFromText(text, idOffset, true)
	}
	return parseDSMLToolCallsFromText(text, idOffset, true)
}

// FoldedInvokes lists the tool names of COMPLETE invoke blocks whose
// parameters parse — everything the scanner can fold into an executable
// call. Order of appearance.
func (m *toolCallMarkup) FoldedInvokes(text string) []string {
	sc := newToolCallScanner(text, 0, false)
	var names []string
	for _, pc := range sc.allInvokeCalls() {
		names = append(names, pc.name)
	}
	for _, pc := range sc.allDSMLCalls() {
		names = append(names, pc.name)
	}
	return names
}

// NamedInvokes lists every tool name an invoke block in text opens, folded
// or not: a name here may belong to a block the parser could NOT fold
// (unclosed invoke, unparseable parameter). Callers filter by registry and
// synthesize the dropped-call feedback. Order of appearance.
func (m *toolCallMarkup) NamedInvokes(text string) []string {
	text = normalizeDSMLMarkup(text)
	var names []string
	for _, match := range dsmlInvokeRE.FindAllStringSubmatch(text, -1) {
		names = append(names, match[1])
	}
	for _, match := range invokeStartRE.FindAllStringSubmatch(text, -1) {
		names = append(names, match[1])
	}
	return names
}

// OrphanFragments reports text that carries tool-call markup remnants
// without any recoverable call identity — orphan close tags, parameter
// entries, wrapper tags, bare delimiters — AND too little remaining prose
// to be dialect documentation. This is the truncated-stream signature:
// reasoning_content cut mid-call degenerates into exactly such fragments
// (export goa-export-20261228-193709: an orphan "</｜DSML｜ invoke>" plus a
// stray "<bash>", no open tag, no name).
func (m *toolCallMarkup) OrphanFragments(text string) bool {
	if !hasDSMLSignal(text) {
		return false
	}
	normalized := normalizeDSMLMarkup(text)
	fragments := 0
	for _, re := range []*regexp.Regexp{
		dsmlInvokeCloseRE, dsmlParamRE, dsmlParamCloseRE,
		dsmlToolCallsTagRE, dsmlEmptyTagRE,
	} {
		fragments += len(re.FindAllString(normalized, -1))
	}
	if fragments == 0 {
		return false
	}
	// Bare delimiters last: they only exist once a keyword-bearing pattern
	// has already consumed the full tags around them.
	fragments += len(dsmlBareDelimiterRE.FindAllString(normalized, -1))
	return len(strings.TrimSpace(m.stripTags(normalized))) < orphanFragmentProseLimit
}

// Strip removes all tool-call markup from text. When final is true,
// trailing incomplete blocks and bare delimiter remnants are removed too.
func (m *toolCallMarkup) Strip(text string, final bool) string {
	return stripToolMarkup(text, final)
}

// ContainsRawTag reports whether text still contains any raw tool-call
// markup tag (open or close, any dialect). The streaming display path uses
// it so multi-line markup that spans multiple deltas is suppressed until
// the whole block is closed and stripped.
func (m *toolCallMarkup) ContainsRawTag(text string) bool {
	text = normalizeDSMLMarkup(text)
	for _, tag := range []string{
		"<tool_call>", "</tool_call>",
		"<function=", "</function>",
		"<parameter=", "</parameter>",
		"<｜｜DSML｜｜", // any delimiter (open or close) suppresses display
	} {
		if strings.Contains(text, tag) {
			return true
		}
	}
	return false
}

// stripTags removes each fragment tag INDIVIDUALLY (never greedily), so the
// remaining prose length measures the explanation around the markup. The
// bare-delimiter pattern runs last for the same reason as above.
func (m *toolCallMarkup) stripTags(text string) string {
	for _, re := range []*regexp.Regexp{
		dsmlInvokeRE, dsmlInvokeCloseRE, dsmlParamRE, dsmlParamCloseRE,
		dsmlToolCallsTagRE, dsmlEmptyTagRE,
	} {
		text = re.ReplaceAllString(text, "")
	}
	return dsmlBareDelimiterRE.ReplaceAllString(text, "")
}

// defaultToolCallMarkup backs agents built without an explicit inspector
// (struct literals in tests); production agents get their own instance in
// NewAgent.
var defaultToolCallMarkup ToolCallMarkupInspector = newToolCallMarkup()
