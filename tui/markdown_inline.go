// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tui

import (
	"strings"

	"github.com/pijalu/goa/internal/ansi"
)

// ── Inline rendering (pattern matching) ────────────────────────

// entityMap maps $entity_name$ patterns to their Unicode characters.
// These are commonly used in LLM-generated markdown for math symbols
// and special characters.
var entityMap = map[string]string{
	"$rightarrow$":     "→",
	"$leftarrow$":      "←",
	"$uparrow$":        "↑",
	"$downarrow$":      "↓",
	"$Rightarrow$":     "⇒",
	"$Leftarrow$":      "⇐",
	"$leftrightarrow$": "↔",
	"$Leftrightarrow$": "⇔",
	"$mapsto$":         "↦",
	"$times$":          "×",
	"$div$":            "÷",
	"$pm$":             "±",
	"$alpha$":          "α",
	"$beta$":           "β",
	"$gamma$":          "γ",
	"$delta$":          "δ",
	"$epsilon$":        "ε",
	"$zeta$":           "ζ",
	"$eta$":            "η",
	"$theta$":          "θ",
	"$iota$":           "ι",
	"$kappa$":          "κ",
	"$lambda$":         "λ",
	"$mu$":             "μ",
	"$nu$":             "ν",
	"$xi$":             "ξ",
	"$omicron$":        "ο",
	"$pi$":             "π",
	"$rho$":            "ρ",
	"$sigma$":          "σ",
	"$tau$":            "τ",
	"$upsilon$":        "υ",
	"$phi$":            "φ",
	"$chi$":            "χ",
	"$psi$":            "ψ",
	"$omega$":          "ω",
	"$Gamma$":          "Γ",
	"$Delta$":          "Δ",
	"$Theta$":          "Θ",
	"$Lambda$":         "Λ",
	"$Xi$":             "Ξ",
	"$Pi$":             "Π",
	"$Sigma$":          "Σ",
	"$Phi$":            "Φ",
	"$Psi$":            "Ψ",
	"$Omega$":          "Ω",
	"$infty$":          "∞",
	"$partial$":        "∂",
	"$nabla$":          "∇",
	"$exists$":         "∃",
	"$forall$":         "∀",
	"$in$":             "∈",
	"$notin$":          "∉",
	"$subset$":         "⊂",
	"$supset$":         "⊃",
	"$subseteq$":       "⊆",
	"$supseteq$":       "⊇",
	"$cup$":            "∪",
	"$cap$":            "∩",
	"$vee$":            "∨",
	"$wedge$":          "∧",
	"$oplus$":          "⊕",
	"$otimes$":         "⊗",
	"$sim$":            "∼",
	"$simeq$":          "≃",
	"$approx$":         "≈",
	"$equiv$":          "≡",
	"$neq$":            "≠",
	"$leq$":            "≤",
	"$geq$":            "≥",
	"$perp$":           "⊥",
	"$parallel$":       "∥",
	"$angle$":          "∠",
	"$sqrt$":           "√",
	"$therefore$":      "∴",
	"$because$":        "∵",
	"$cdot$":           "·",
	"$cdots$":          "⋯",
	"$ldots$":          "…",
	"$dots$":           "…",
	"$star$":           "★",
	"$diamond$":        "◇",
	"$square$":         "□",
	"$triangle$":       "△",
	"$checkmark$":      "✓",
	"$cross$":          "✗",
	"$circ$":           "∘",
	"$bullet$":         "•",
	"$degree$":         "°",
	"$prime$":          "′",
	"$dprime$":         "″",
	"$hellip$":         "…",
	"$ndash$":          "–",
	"$mdash$":          "—",
	"$lsquo$":          "‘",
	"$rsquo$":          "’",
	"$ldquo$":          "“",
	"$rdquo$":          "”",
	"$laquo$":          "«",
	"$raquo$":          "»",
	"$cent$":           "¢",
	"$pound$":          "£",
	"$euro$":           "€",
	"$yen$":            "¥",
	"$copy$":           "©",
	"$reg$":            "®",
	"$trade$":          "™",
	"$sect$":           "§",
	"$para$":           "¶",
	"$dagger$":         "†",
	"$Dagger$":         "‡",
}

// mathCommandMap maps LaTeX command names (without backslash) to Unicode characters.
// Derived from entityMap by stripping $ delimiters, plus LaTeX shorthands.
var mathCommandMap map[string]string

func init() {
	mathCommandMap = make(map[string]string, len(entityMap)+4)
	for entity, char := range entityMap {
		if len(entity) >= 2 && entity[0] == '$' && entity[len(entity)-1] == '$' {
			name := entity[1 : len(entity)-1]
			mathCommandMap[name] = char
		}
	}
	// Add LaTeX shorthands not present in entityMap
	mathCommandMap["ge"] = "≥" // shorthand for \geq
	mathCommandMap["le"] = "≤" // shorthand for \leq
	mathCommandMap["ne"] = "≠" // shorthand for \neq
	mathCommandMap["to"] = "→" // shorthand for \to
}

// isLetter reports whether b is an ASCII letter.
func isLetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// translateLaTeXMathContent processes the inner content of a $...$ math block
// (without the outer $ delimiters). It translates:
//   - \command → Unicode character (via mathCommandMap)
//   - \X (non-letter escape) → X (e.g., \% → %)
//   - All other text is preserved literally.
func translateLaTeXMathContent(s string) string {
	if strings.IndexByte(s, '\\') < 0 {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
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

func writeCommand(out *strings.Builder, raw string) {
	cmdName := raw[1:]
	if char, ok := mathCommandMap[cmdName]; ok {
		out.WriteString(char)
	} else {
		out.WriteString(raw)
	}
}

func translateLatexMath(text string) string {
	if strings.IndexByte(text, '$') < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	pos := 0
	changed := false
	for pos < len(text) {
		idx := strings.IndexByte(text[pos:], '$')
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
		changed = true
		inner := text[idx+1 : closeIdx]
		out.WriteString(translateLaTeXMathContent(inner))
		pos = closeIdx + 1
	}
	if !changed {
		return text
	}
	out.WriteString(text[pos:])
	return out.String()
}

func findLatexMathClose(text string, start int) int {
	if start+1 < len(text) && text[start+1] == '\\' {
		return nextDollarAfter(text, start+1)
	}
	nextDollar := strings.Index(text[start+1:], "$")
	if nextDollar <= 0 {
		return -1
	}
	between := text[start+1 : start+1+nextDollar]
	if !strings.Contains(between, "\\") {
		return -1
	}
	return nextDollarAfter(text, start+1)
}

func nextDollarAfter(text string, pos int) int {
	if idx := strings.Index(text[pos:], "$"); idx >= 0 {
		return idx + pos
	}
	return -1
}

// translateEntities replaces special entity patterns with their Unicode equivalents.
// Order of operations:
//  1. Process $\...$ LaTeX math blocks (e.g., $\ge 90\%$ → ≥ 90%)
//  2. Replace exact $entity$ patterns from entityMap (e.g., $rightarrow$ → →)
func translateEntities(text string) string {
	if strings.IndexByte(text, '$') < 0 {
		return text
	}
	// First pass: handle LaTeX math blocks with $\...$
	text = translateLatexMath(text)
	// Second pass: handle exact $entity$ matches (every entity needs two '$').
	if strings.Count(text, "$") < 2 {
		return text
	}
	for entity, char := range entityMap {
		text = strings.ReplaceAll(text, entity, char)
	}
	return text
}

// renderInline converts markdown inline formatting to ANSI escape codes.
// It only formats COMPLETE constructs; incomplete ones at EOF are left as
// plain text. Processed in order: entities, escapes, code, bold, italic,
// strikethrough, links.
func renderInline(text string, theme *Theme) string {
	result := translateEntities(text)
	result = renderInlineEscapes(result)
	result = renderInlineCode(result, theme)
	result = renderInlineBold(result)
	result = renderInlineItalic(result)
	result = renderInlineStrikethrough(result)
	result = renderInlineLinks(result, theme)
	return result
}

// findPair locates the first complete delimiter pair in text starting from
// position start. It returns the content between the delimiters and the
// positions of the opening and closing delimiters. If no complete pair is
// found, found is false.
func findPair(text, open, close string, start int) (content string, openStart, closeEnd int, found bool) {
	openStart = strings.Index(text[start:], open)
	if openStart < 0 {
		return "", 0, 0, false
	}
	openStart += start
	afterOpen := openStart + len(open)
	closeStart := strings.Index(text[afterOpen:], close)
	if closeStart < 0 {
		return "", 0, 0, false
	}
	closeStart += afterOpen
	return text[afterOpen:closeStart], openStart, closeStart + len(close), true
}

// renderInlineCode replaces `code` spans with ANSI-colored backgrounds.
func renderInlineCode(text string, theme *Theme) string {
	if strings.IndexByte(text, '`') < 0 {
		return text
	}
	var buf []byte
	bg, fg := "", ""
	pos := 0
	for {
		content, start, end, ok := findPair(text, "`", "`", pos)
		if !ok {
			break
		}
		if buf == nil {
			buf = make([]byte, 0, len(text)+strings.Count(text, "`")*24+32)
			bg = ansi.Bg(theme.ColorHex("code_bg"))
			fg = ansi.Fg(theme.ColorHex("code_fg"))
			if bg == ansi.Bg("") || bg == ansi.Bg("#888888") {
				bg = ansi.Bg("#21262d")
			}
			if fg == ansi.Fg("") || fg == ansi.Fg("#888888") {
				fg = ansi.Fg("#8b949e")
			}
		}
		buf = append(buf, text[pos:start]...)
		buf = append(buf, bg...)
		buf = append(buf, fg...)
		buf = append(buf, content...)
		buf = append(buf, ansi.Reset...)
		pos = end
	}
	if buf == nil {
		return text
	}
	buf = append(buf, text[pos:]...)
	return string(buf)
}

// renderInlineBold replaces **text** with bold ANSI (gated by font styles).
func renderInlineBold(text string) string {
	if !strings.Contains(text, "**") {
		return text
	}
	var buf []byte
	pos := 0
	for {
		content, start, end, ok := findPair(text, "**", "**", pos)
		if !ok {
			break
		}
		if buf == nil {
			buf = make([]byte, 0, len(text)+strings.Count(text, "**")*4+32)
		}
		buf = append(buf, text[pos:start]...)
		buf = append(buf, ansi.StyleBold()...)
		buf = append(buf, content...)
		buf = append(buf, ansi.Reset...)
		pos = end
	}
	if buf == nil {
		return text
	}
	buf = append(buf, text[pos:]...)
	return string(buf)
}

// renderInlineItalic replaces *text* and _text_ with italic ANSI (gated by
// font styles). It skips ** which was already handled by renderInlineBold.
func renderInlineItalic(text string) string {
	text = renderItalicMarker(text, '*')
	text = renderItalicMarker(text, '_')
	return text
}

// renderItalicMarker replaces marker-delimited spans (single * or _) with
// italic ANSI, skipping the bold double-marker form. For '_' (unlike '*'),
// CommonMark flanking rules apply: intra-word underscores (snake_case) are
// NOT emphasis, so a '_' immediately preceded and followed by a letter/digit
// is left literal.
func renderItalicMarker(text string, marker byte) string {
	if strings.IndexByte(text, marker) < 0 {
		return text
	}
	var buf []byte
	scanPos, emitPos := 0, 0
	for scanPos < len(text) {
		open, closeIdx, next := italicSpanBounds(text, scanPos, marker)
		if open < 0 {
			if next == scanPos {
				break
			}
			scanPos = next
			continue
		}
		if buf == nil {
			buf = make([]byte, 0, len(text)*2+64)
		}
		buf = append(buf, text[emitPos:open]...)
		buf = append(buf, ansi.StyleItalic()...)
		buf = append(buf, text[open+1:closeIdx]...)
		buf = append(buf, ansi.Reset...)
		scanPos = next
		emitPos = next
	}
	if buf == nil {
		return text
	}
	buf = append(buf, text[emitPos:]...)
	return string(buf)
}

// italicSpanBounds finds the next italic span starting at or after pos. When
// open < 0 the step is literal text advancing to next, except when next == pos
// which signals stopping (unclosed marker or no marker remaining).
func italicSpanBounds(text string, pos int, marker byte) (open, close, next int) {
	idx := strings.IndexByte(text[pos:], marker)
	if idx < 0 {
		return -1, -1, pos
	}
	idx += pos
	if idx+1 < len(text) && text[idx+1] == marker {
		return -1, -1, idx + 2
	}
	if idx > 0 && text[idx-1] == marker {
		return -1, -1, idx + 1
	}
	closeIdx := strings.IndexByte(text[idx+1:], marker)
	if closeIdx < 0 {
		return -1, -1, pos
	}
	closeIdx += idx + 1
	if closeIdx+1 < len(text) && text[closeIdx+1] == marker {
		return -1, -1, closeIdx + 2
	}
	if marker == '_' && isIntraWord(text, idx, closeIdx) {
		return -1, -1, idx + 1
	}
	return idx, closeIdx, closeIdx + 1
}

// isIntraWord reports whether an opening '_' at openIdx (closing at closeIdx)
// is intra-word: both flanked by letters/digits, in which case it is not an
// emphasis delimiter per CommonMark.
func isIntraWord(text string, openIdx, closeIdx int) bool {
	if openIdx == 0 || closeIdx+1 >= len(text) {
		return false
	}
	return isAlphaNum(text[openIdx-1]) && isAlphaNum(text[closeIdx+1])
}

// isAlphaNum reports whether b is an ASCII letter or digit.
func isAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// renderInlineStrikethrough replaces ~~text~~ with strikethrough ANSI (gated
// by font styles).
func renderInlineStrikethrough(text string) string {
	if !strings.Contains(text, "~~") {
		return text
	}
	var buf []byte
	pos := 0
	for {
		content, start, end, ok := findPair(text, "~~", "~~", pos)
		if !ok {
			break
		}
		if buf == nil {
			buf = make([]byte, 0, len(text)+strings.Count(text, "~~")*4+32)
		}
		buf = append(buf, text[pos:start]...)
		buf = append(buf, ansi.StyleStrikethrough()...)
		buf = append(buf, content...)
		buf = append(buf, ansi.Reset...)
		pos = end
	}
	if buf == nil {
		return text
	}
	buf = append(buf, text[pos:]...)
	return string(buf)
}

// renderInlineLinks replaces [text](url) with underlined text.
func renderInlineLinks(text string, theme *Theme) string {
	if strings.IndexByte(text, '[') < 0 {
		return text
	}
	var buf []byte
	color := ""
	scanPos, emitPos := 0, 0
	for scanPos < len(text) {
		open, closeIdx, next := inlineLinkBounds(text, scanPos)
		if open < 0 {
			if next == scanPos {
				break
			}
			scanPos = next
			continue
		}
		if buf == nil {
			buf = make([]byte, 0, len(text)+strings.Count(text, "](")*32+32)
			color = inlineLinkColor(theme)
		}
		buf = append(buf, text[emitPos:open]...)
		buf = append(buf, ansi.StyleUnderline()...)
		buf = append(buf, color...)
		buf = append(buf, text[open+1:closeIdx]...)
		buf = append(buf, ansi.Reset...)
		emitPos = next
		scanPos = next
	}
	if buf == nil {
		return text
	}
	buf = append(buf, text[emitPos:]...)
	return string(buf)
}

func inlineLinkColor(theme *Theme) string {
	color := ansi.Fg(theme.ColorHex("user_msg"))
	if color == ansi.Fg("") || color == ansi.Fg("#888888") {
		return ansi.Fg("#58a6ff")
	}
	return color
}

// inlineLinkBounds locates the next [label](target) span at or after scanPos,
// skipping '[' bytes inside ANSI escapes. When open < 0, next advances past
// the non-link '[' to keep scanning, or equals scanPos to stop.
func inlineLinkBounds(text string, scanPos int) (open, close, next int) {
	bracketOpen := ansi.FindNextUnescaped(text, "[", scanPos)
	if bracketOpen < 0 {
		return -1, -1, scanPos
	}
	bracketClose := ansi.FindNextUnescaped(text, "]", bracketOpen+1)
	if bracketClose < 0 {
		return -1, -1, scanPos
	}
	if bracketClose+1 >= len(text) || text[bracketClose+1] != '(' {
		return -1, -1, bracketOpen + 1
	}
	parenClose := ansi.FindNextUnescaped(text, ")", bracketClose+2)
	if parenClose < 0 {
		return -1, -1, scanPos
	}
	return bracketOpen, bracketClose, parenClose + 1
}

// isASCIIPunct reports whether b is an ASCII punctuation character — the only
// characters CommonMark lets a backslash escape.
func isASCIIPunct(b byte) bool {
	return (b >= '!' && b <= '/') || (b >= ':' && b <= '@') ||
		(b >= '[' && b <= '`') || (b >= '{' && b <= '~')
}

// renderInlineEscapes removes CommonMark backslash escapes: a backslash is only
// an escape before ASCII punctuation. Before anything else (notably the path
// separators in C:\Users\me\file.go) it is a literal backslash, so the text is
// preserved byte-for-byte instead of losing every separator.
func renderInlineEscapes(text string) string {
	if strings.IndexByte(text, '\\') < 0 {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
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
