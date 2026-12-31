// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/pijalu/goa/internal/ansi"
)

// Reference copies of the pre-optimization inline pipeline. They pin exact
// byte-for-byte equivalence: fast paths and cached strings must never change a
// single emitted byte for any combination of markers, escapes, or entities.
func refTranslateLaTeXMathContent(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			out.WriteByte(s[i])
			continue
		}
		if isLetter(s[i+1]) {
			j := i + 2
			for j < len(s) && isLetter(s[j]) {
				j++
			}
			writeCommand(&out, s[i:j])
			i = j - 1
		} else {
			out.WriteByte(s[i+1])
			i++
		}
	}
	return out.String()
}

func refTranslateLatexMath(text string) string {
	var out strings.Builder
	pos := 0
	for pos < len(text) {
		idx := strings.Index(text[pos:], "$")
		if idx < 0 {
			break
		}
		idx += pos
		out.WriteString(text[pos:idx])
		closeIdx := findLatexMathClose(text, idx)
		if closeIdx < 0 {
			out.WriteByte('$')
			pos = idx + 1
			continue
		}
		inner := text[idx+1 : closeIdx]
		out.WriteString(refTranslateLaTeXMathContent(inner))
		pos = closeIdx + 1
	}
	out.WriteString(text[pos:])
	return out.String()
}

func refTranslateEntities(text string) string {
	text = refTranslateLatexMath(text)
	for entity, char := range entityMap {
		text = strings.ReplaceAll(text, entity, char)
	}
	return text
}

func refRenderInlineEscapes(text string) string {
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && isASCIIPunct(text[i+1]) {
			out.WriteByte(text[i+1])
			i++
		} else {
			out.WriteByte(text[i])
		}
	}
	return out.String()
}

func refCodeColors(theme *Theme) (string, string) {
	bg := ansi.Bg(theme.ColorHex("code_bg"))
	fg := ansi.Fg(theme.ColorHex("code_fg"))
	if bg == ansi.Bg("") || bg == ansi.Bg("#888888") {
		bg = ansi.Bg("#21262d")
	}
	if fg == ansi.Fg("") || fg == ansi.Fg("#888888") {
		fg = ansi.Fg("#8b949e")
	}
	return bg, fg
}

func refRenderInlineCode(text string, theme *Theme) string {
	bg, fg := refCodeColors(theme)
	var out strings.Builder
	pos := 0
	for {
		content, start, end, ok := findPair(text, "`", "`", pos)
		if !ok {
			break
		}
		out.WriteString(text[pos:start])
		out.WriteString(bg)
		out.WriteString(fg)
		out.WriteString(content)
		out.WriteString(ansi.Reset)
		pos = end
	}
	out.WriteString(text[pos:])
	return out.String()
}

func refLinkColor(theme *Theme) string {
	color := ansi.Fg(theme.ColorHex("user_msg"))
	if color == ansi.Fg("") || color == ansi.Fg("#888888") {
		color = ansi.Fg("#58a6ff")
	}
	return color
}

func refRenderInlineLinks(text string, theme *Theme) string {
	color := refLinkColor(theme)
	var out strings.Builder
	pos := 0
	for {
		bracketOpen := ansi.FindNextUnescaped(text, "[", pos)
		if bracketOpen < 0 {
			break
		}
		bracketClose := ansi.FindNextUnescaped(text, "]", bracketOpen+1)
		if bracketClose < 0 {
			break
		}
		if bracketClose+1 >= len(text) || text[bracketClose+1] != '(' {
			out.WriteString(text[pos : bracketOpen+1])
			pos = bracketOpen + 1
			continue
		}
		parenClose := ansi.FindNextUnescaped(text, ")", bracketClose+2)
		if parenClose < 0 {
			break
		}
		out.WriteString(text[pos:bracketOpen])
		out.WriteString(ansi.StyleUnderline())
		out.WriteString(color)
		out.WriteString(text[bracketOpen+1 : bracketClose])
		out.WriteString(ansi.Reset)
		pos = parenClose + 1
	}
	out.WriteString(text[pos:])
	return out.String()
}

func refItalicMarkerStep(text string, pos int, marker byte) (fragment string, next int, stop bool) {
	idx := strings.IndexByte(text[pos:], marker)
	if idx < 0 {
		return "", pos, true
	}
	idx += pos
	if idx+1 < len(text) && text[idx+1] == marker {
		return text[pos : idx+2], idx + 2, false
	}
	if idx > 0 && text[idx-1] == marker {
		return text[pos : idx+1], idx + 1, false
	}
	closeIdx := strings.IndexByte(text[idx+1:], marker)
	if closeIdx < 0 {
		return "", pos, true
	}
	closeIdx += idx + 1
	if closeIdx+1 < len(text) && text[closeIdx+1] == marker {
		return text[pos : closeIdx+2], closeIdx + 2, false
	}
	if marker == '_' && isIntraWord(text, idx, closeIdx) {
		return text[pos : idx+1], idx + 1, false
	}
	return text[pos:idx] + ansi.StyleItalic() + text[idx+1:closeIdx] + ansi.Reset, closeIdx + 1, false
}

func refRenderItalicMarker(text string, marker byte) string {
	var out strings.Builder
	pos := 0
	for pos < len(text) {
		fragment, next, stop := refItalicMarkerStep(text, pos, marker)
		out.WriteString(fragment)
		if stop {
			break
		}
		pos = next
	}
	if pos < len(text) {
		out.WriteString(text[pos:])
	}
	return out.String()
}

func refRenderInline(text string, theme *Theme) string {
	r := refTranslateEntities(text)
	r = refRenderInlineEscapes(r)
	r = refRenderInlineCode(r, theme)
	r = renderInlineBold(r)
	r = refRenderItalicMarker(r, '*')
	r = refRenderItalicMarker(r, '_')
	r = renderInlineStrikethrough(r)
	r = refRenderInlineLinks(r, theme)
	return r
}

func inlineEdgeCorpus() []string {
	return []string{
		"",
		"plain prose without any special formatting at all just words here",
		"- bullet item with some longer explanation of the reasoning behind it",
		"1. numbered step explaining how the parser walks through input tokens",
		"**bold** and *italic* and _under_ and __double__ and snake_case_name",
		"`code` and ``double`` and `unclosed code",
		"\\*escaped\\* \\`tick\\` \\\\ backslash at end \\",
		"[link](https://example.com/path?a=1) and [not link] and [broken](url",
		"\x1b[1m[bracket inside ansi] \x1b[0m [real](u)",
		"$rightarrow$ $\\alpha + \\beta \\ge 90\\%$ $x+y$ $ unmatched",
		"$foo$alpha$ $$$pi$$ $unknown$ $\\to$ $\\%$ $\\unknowncmd x$",
		"$a $ b$ $ \\alpha$ $$ \\times $$ $foo\\bar$",
		"~~strike~~ ~single~ ~~~~ **~~mixed~~**",
		"***both*** ___both___ **_mix_** *a **b** c*",
		"a_b_c a__b__c foo_bar_baz _ leading and trailing _",
		"*a* *b* **c** ***d*** *x **y* z**",
		"日本語のテキスト with `コード` and **太字** and $pi$",
		"α β γ π Ω ∑ ∫ ≠ ≤ ≥ ← → ⇒ ⇔",
		"[a](b)[c](d) [](e) [x [y]](z) [x](u (v))",
		"`**not bold**` **not `code` either**",
	}
}

func TestRenderInlinePlainProseHasNearZeroAllocations(t *testing.T) {
	theme := DarkTheme()
	line := "  - the quick brown fox jumps over the lazy dog while explaining the next design step"
	allocs := testing.AllocsPerRun(100, func() {
		_ = renderInline(line, theme)
	})
	if allocs > 2 {
		t.Fatalf("renderInline(plain prose) allocated %.1f times per line, want <= 2", allocs)
	}
}

func TestRenderInlineMatchesReferencePipelineOnEdgeCorpus(t *testing.T) {
	theme := DarkTheme()
	tokens := []string{
		"a", " ", "ab", "$", "**", "*", "_", "__", "~~", "`", "\\", "[", "]", "(", ")",
		"$alpha$", "$\\to$", "$x+y$", "snake_case", "\x1b[0m", "\x1b[1m", "\x1b]0;t\x07",
		"é", "日", "\\alpha", "\\%", "~~~", "***", "](u)",
	}
	rng := rand.New(rand.NewSource(20261225))
	inputs := append([]string(nil), inlineEdgeCorpus()...)
	for i := 0; i < 3000; i++ {
		var sb strings.Builder
		n := rng.Intn(18)
		for j := 0; j < n; j++ {
			sb.WriteString(tokens[rng.Intn(len(tokens))])
		}
		inputs = append(inputs, sb.String())
	}
	for i, in := range inputs {
		want := refRenderInline(in, theme)
		got := renderInline(in, theme)
		if got != want {
			t.Fatalf("case %d input %q:\n got  %q\n want %q", i, in, got, want)
		}
	}
}

func TestInlinePassesMatchReferencesWhenTriggered(t *testing.T) {
	theme := DarkTheme()
	checks := []struct {
		trigger string
		fn      func(string) string
		ref     func(string) string
	}{
		{"`", func(s string) string { return renderInlineCode(s, theme) }, func(s string) string { return refRenderInlineCode(s, theme) }},
		{"[", func(s string) string { return renderInlineLinks(s, theme) }, func(s string) string { return refRenderInlineLinks(s, theme) }},
		{"\\", renderInlineEscapes, refRenderInlineEscapes},
		{"$", translateEntities, refTranslateEntities},
		{"*", func(s string) string { return renderItalicMarker(s, '*') }, func(s string) string { return refRenderItalicMarker(s, '*') }},
		{"_", func(s string) string { return renderItalicMarker(s, '_') }, func(s string) string { return refRenderItalicMarker(s, '_') }},
	}
	for _, c := range checks {
		checkInlineTriggerCases(t, c.trigger, c.fn, c.ref)
	}
}

func checkInlineTriggerCases(t *testing.T, trigger string, fn, ref func(string) string) {
	t.Helper()
	for _, s := range inlineEdgeCorpus() {
		if strings.Contains(s, trigger) {
			if got, want := fn(s), ref(s); got != want {
				t.Errorf("pass %q on %q = %q, want %q", trigger, s, got, want)
			}
		}
	}
}

func TestInlineTriggeredPassesAllocationBudgets(t *testing.T) {
	theme := DarkTheme()
	codeIn := "Use `fooBar` and `bazQux` and `quuxCorge` plus `grault` here"
	linksIn := "See [alpha](https://a.example) and [beta](https://b.example) plus [gamma](https://c.example)"
	italIn := "this is *important* and *key* point with more text"

	codeAllocs := testing.AllocsPerRun(200, func() { renderInlineCode(codeIn, theme) })
	if codeAllocs > 2 {
		t.Errorf("renderInlineCode multi-span allocs = %.1f, want <= 2", codeAllocs)
	}
	linksAllocs := testing.AllocsPerRun(200, func() { renderInlineLinks(linksIn, theme) })
	if linksAllocs > 2 {
		t.Errorf("renderInlineLinks multi-link allocs = %.1f, want <= 2", linksAllocs)
	}
	italAllocs := testing.AllocsPerRun(200, func() { renderInlineItalic(italIn) })
	if italAllocs > 4 {
		t.Errorf("renderInlineItalic two-span allocs = %.1f, want <= 4", italAllocs)
	}
	// Unpaired or literal-only delimiters must return the original text with zero allocations.
	for _, c := range []struct {
		name string
		fn   func() string
	}{
		{"code", func() string { return renderInlineCode("unpaired ` tick", theme) }},
		{"links", func() string { return renderInlineLinks("[not a link] plain", theme) }},
		{"star", func() string { return renderItalicMarker("multiply 2 * 3 only one star", '*') }},
		{"underscore", func() string { return renderItalicMarker("snake_case_name here", '_') }},
		{"bold", func() string { return renderInlineBold("unclosed ** bold") }},
		{"strike", func() string { return renderInlineStrikethrough("unclosed ~~ strike") }},
	} {
		if got := testing.AllocsPerRun(200, func() { _ = c.fn() }); got != 0 {
			t.Errorf("unmatched %s allocs = %.1f, want 0", c.name, got)
		}
	}
}
