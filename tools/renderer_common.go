// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package tools

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/pijalu/goa/internal"
	"github.com/pijalu/goa/internal/ansi"
	"github.com/pijalu/goa/internal/tuirender"
)

// previewLinesFromCtx returns the effective Summary line count for a tool
// body, preferring the configured value carried in ctx (tui.tools.preview_lines,
// default 10) and falling back to the renderer's own default when ctx does not
// carry one (headless/legacy callers, tests). This is the single chokepoint
// that makes tool output uniform across all tools regardless of their
// historical per-tool hardcodes.
func previewLinesFromCtx(ctx tuirender.RenderContext, rendererDefault int) int {
	if ctx.PreviewLines > 0 {
		return ctx.PreviewLines
	}
	if rendererDefault > 0 {
		return rendererDefault
	}
	return 10
}

// Display-column budgets for tool call header lines ("$ <command>"). A
// header is a single TUI row: when its content exceeds the terminal width the
// row is clipped mid-style, orphaning any trailing metadata. Renderers
// therefore truncate the call line to the budget supplied by the widget
// (ctx.Width) or, when the width is unknown, to defaultCallBudget.
const (
	// defaultCallBudget is the legacy fixed budget used when the renderer does
	// not know the terminal width (ctx.Width == 0).
	defaultCallBudget = 120
	// minCallBudget keeps very narrow terminals from truncating the call to
	// unreadability; beyond this the row clips at the terminal edge exactly as
	// it did before width-aware budgets existed.
	minCallBudget = 24
	// callEllipsis is appended to a truncated call line (3 columns).
	callEllipsis = "..."
)

// callDisplayBudget returns the display-column budget a call line should fit.
// ctx.Width is the widget-computed budget (terminal width minus chrome);
// 0 means unknown, falling back to the legacy fixed budget.
func callDisplayBudget(ctx tuirender.RenderContext) int {
	if ctx.Width <= 0 {
		return defaultCallBudget
	}
	if ctx.Width < minCallBudget {
		return minCallBudget
	}
	return ctx.Width
}

// truncateCallLine truncates line to the display-column budget from ctx,
// appending callEllipsis when truncation happened. ANSI-aware: styling codes
// are preserved and never counted.
func truncateCallLine(line string, ctx tuirender.RenderContext) string {
	max := callDisplayBudget(ctx)
	if ansi.Width(line) <= max {
		return line
	}
	return ansi.Truncate(line, max-len(callEllipsis)) + callEllipsis
}

// renderColor helpers produce ANSI-styled fragments. These are intentionally
// self-contained so tool renderers do not depend on the tui package.

func rToolTitle(text string) string {
	return ansi.Bold + ansi.Fg(themeHex("toolTitle")) + text + ansi.BoldReset + ansi.FgReset
}

func rBashPrompt(text string) string {
	return ansi.Bold + ansi.Fg(themeHex("bash_prompt")) + text + ansi.BoldReset + ansi.FgReset
}

// rToolOutput colors tool output for display. Content is sanitized first:
// tool output is untrusted (command output, file bytes, web pages) and a raw
// ESC byte reaching the terminal would be executed (erase line, set colors).
// Renderer-produced text is unaffected — Sanitize's fast path returns clean
// strings untouched.
func rToolOutput(text string) string {
	return ansi.Fg(themeHex("toolOutput")) + ansi.Sanitize(text) + ansi.FgReset
}

func rMuted(text string) string {
	return ansi.Fg(themeHex("system_msg")) + text + ansi.FgReset
}

func rWarning(text string) string {
	return ansi.Fg(themeHex("warning")) + text + ansi.FgReset
}

func rError(text string) string {
	return ansi.Fg(themeHex("error")) + text + ansi.FgReset
}

func rAccent(text string) string {
	return ansi.Fg(themeHex("token_prompt")) + text + ansi.FgReset
}

func rDiffAdded(text string) string {
	return ansi.Fg(themeHex("toolDiffAdded")) + text + ansi.FgReset
}

func rDiffRemoved(text string) string {
	return ansi.Fg(themeHex("toolDiffRemoved")) + text + ansi.FgReset
}

func rDiffContext(text string) string {
	return ansi.Fg(themeHex("toolDiffContext")) + text + ansi.FgReset
}

func rInverse(text string) string {
	return ansi.Reverse + text + ansi.ReverseReset
}

func themeHex(token string) string {
	if Themer != nil {
		if hex := Themer.ColorHex(token); hex != "" {
			return hex
		}
	}
	if hex, ok := defaultThemeColors[token]; ok {
		return hex
	}
	return "#888888"
}

var defaultThemeColors = map[string]string{
	"toolTitle": "#ffffff", "bash_prompt": "#7dd3fc", "toolOutput": "#8b949e",
	"system_msg": "#8b949e", "warning": "#d29922", "error": "#f85149",
	"token_prompt": "#1f6feb", "toolDiffAdded": "#b5bd68", "toolDiffRemoved": "#cc6666",
	"toolDiffContext": "#808080",
}

// ThemeProvider is satisfied by tui.Theme so tool renderers can query theme
// colors without importing the tui package.
type ThemeProvider interface {
	ColorHex(name string) string
}

// Themer is the active theme provider. The tui package sets this at startup.
var Themer ThemeProvider

// shortenHome replaces the home directory prefix with ~ for display.
func shortenHome(path string) string {
	home, ok := internal.GoaHome()
	if !ok {
		return path
	}
	if strings.HasPrefix(path, home) {
		return "~" + path[len(home):]
	}
	return path
}

// formatPathRelativeToCwdOrAbsolute returns a path relative to cwd when
// possible, otherwise the absolute path.
func formatPathRelativeToCwdOrAbsolute(path, cwd string) string {
	if cwd == "" {
		return shortenHome(path)
	}
	rel, err := filepath.Rel(cwd, path)
	if err != nil || strings.HasPrefix(rel, "..") {
		return shortenHome(path)
	}
	return rel
}

// getLanguageFromPath returns a language identifier from a file extension.
func getLanguageFromPath(path string) string {
	ext := strings.TrimPrefix(filepath.Ext(path), ".")
	return extToLang[strings.ToLower(ext)]
}

var extToLang = map[string]string{
	"go": "go", "py": "python", "js": "javascript", "ts": "typescript",
	"tsx": "typescript", "jsx": "javascript", "json": "json", "yaml": "yaml",
	"yml": "yaml", "md": "markdown", "sh": "bash", "bash": "bash",
	"zsh": "bash", "fish": "fish", "dockerfile": "dockerfile", "makefile": "makefile",
	"c": "c", "h": "c", "cpp": "cpp", "hpp": "cpp", "cs": "csharp",
	"java": "java", "kt": "kotlin", "rs": "rust", "swift": "swift",
	"rb": "ruby", "php": "php", "sql": "sql", "html": "html", "css": "css",
	"scss": "scss", "xml": "xml", "toml": "toml", "lua": "lua", "vim": "vim",
}

// HighlightCode applies basic syntax coloring to a block of code based on the
// language. It is a thin wrapper around tui/markdown-style tokenizers to avoid
// importing the tui package from tools.
func HighlightCode(code, lang string) []string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	lines := strings.Split(code, "\n")
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = HighlightLine(line, lang)
	}
	return out
}

// HighlightLine applies basic syntax coloring to a single line. The line is
// sanitized first: it is usually untrusted file content, and raw control
// bytes would break both highlighting and the terminal.
func HighlightLine(line, lang string) string {
	line = ansi.Sanitize(line)
	switch lang {
	case "bash", "sh", "shell", "zsh":
		return highlightBash(line)
	case "go", "golang":
		return highlightGo(line)
	case "python", "py":
		return highlightPython(line)
	case "json":
		return highlightJSON(line)
	case "yaml", "yml":
		return highlightYAML(line)
	default:
		return line
	}
}

func highlightBash(line string) string {
	if idx := strings.IndexByte(line, '#'); idx >= 0 {
		comment := ansi.Faint + line[idx:] + ansi.BoldReset
		before := line[:idx]
		return before + comment
	}
	words := strings.Fields(line)
	if len(words) > 0 {
		cmdColor := ansi.Fg("#58a6ff")
		switch words[0] {
		case "cd", "go", "make", "ls", "cat", "echo", "git", "rm", "mv", "cp",
			"mkdir", "grep", "find", "docker", "npm", "yarn", "pnpm", "curl",
			"wget", "export", "source", "alias":
			return cmdColor + words[0] + ansi.FgReset + ansi.Fg("#8b949e") + " " + strings.Join(words[1:], " ") + ansi.FgReset
		}
	}
	return line
}

func highlightGo(line string) string {
	keywords := map[string]bool{
		"func": true, "if": true, "else": true, "for": true, "range": true,
		"return": true, "var": true, "const": true, "type": true, "struct": true,
		"interface": true, "map": true, "chan": true, "go": true, "defer": true,
		"select": true, "case": true, "switch": true, "break": true, "continue": true,
		"package": true, "import": true, "nil": true, "true": true, "false": true,
	}
	types := map[string]bool{
		"string": true, "int": true, "int8": true, "int16": true, "int32": true, "int64": true,
		"uint": true, "uint8": true, "uint16": true, "uint32": true, "uint64": true,
		"float32": true, "float64": true, "bool": true, "byte": true, "rune": true,
		"error": true, "any": true, "comparable": true,
	}
	c := &hlColors{
		kw: ansi.Fg("#d29922"), typ: ansi.Fg("#58a6ff"), fn: ansi.Fg("#3fb950"),
		str: ansi.Fg("#a5d6ff"), num: ansi.Fg("#79c0ff"), comm: ansi.Faint,
		reset: ansi.BoldReset + ansi.FgReset, fg: ansi.Fg("#8b949e"),
	}
	return tokenizeGo(line, keywords, types, c)
}

func highlightPython(line string) string {
	keywords := map[string]bool{
		"False": true, "None": true, "True": true, "and": true, "as": true,
		"assert": true, "async": true, "await": true, "break": true, "class": true,
		"continue": true, "def": true, "del": true, "elif": true, "else": true,
		"except": true, "finally": true, "for": true, "from": true, "global": true,
		"if": true, "import": true, "in": true, "is": true, "lambda": true,
		"nonlocal": true, "not": true, "or": true, "pass": true, "raise": true,
		"return": true, "try": true, "while": true, "with": true, "yield": true,
	}
	types := map[string]bool{
		"bool": true, "bytes": true, "dict": true, "float": true, "int": true,
		"list": true, "object": true, "set": true, "str": true, "tuple": true,
		"type": true, "abs": true, "all": true, "any": true, "enumerate": true,
		"len": true, "max": true, "min": true, "print": true, "range": true,
		"round": true, "sum": true, "zip": true,
	}
	c := &hlColors{
		kw: ansi.Fg("#d29922"), typ: ansi.Fg("#58a6ff"), fn: ansi.Fg("#3fb950"),
		str: ansi.Fg("#a5d6ff"), num: ansi.Fg("#79c0ff"), comm: ansi.Faint,
		reset: ansi.BoldReset + ansi.FgReset, fg: ansi.Fg("#8b949e"),
	}
	return tokenizePython(line, keywords, types, c)
}

func tokenizePython(line string, keywords, types map[string]bool, c *hlColors) string {
	var out strings.Builder
	i := 0
	for i < len(line) {
		if writePythonComment(line, &i, &out, c) {
			continue
		}
		if writePythonString(line, &i, &out, c) {
			continue
		}
		if writePythonNumber(line, &i, &out, c) {
			continue
		}
		if writePythonIdent(line, &i, &out, keywords, types, c) {
			continue
		}
		out.WriteByte(line[i])
		i++
	}
	if out.Len() == 0 {
		return line
	}
	return out.String()
}

func writePythonComment(line string, i *int, out *strings.Builder, c *hlColors) bool {
	if line[*i] == '#' {
		out.WriteString(c.comm + line[*i:] + c.reset)
		*i = len(line)
		return true
	}
	return false
}

func writePythonString(line string, i *int, out *strings.Builder, c *hlColors) bool {
	quote, width := pythonQuoteStyle(line, *i)
	if width == 0 {
		return false
	}
	start := *i
	*i += width
	for *i+width <= len(line) {
		sub := line[*i : *i+width]
		if sub == quote {
			*i += width
			break
		}
		if line[*i] == '\\' {
			*i++
			continue
		}
		*i++
	}
	out.WriteString(c.str + line[start:*i] + c.reset)
	return true
}

func pythonQuoteStyle(line string, i int) (string, int) {
	if i >= len(line) {
		return "", 0
	}
	var quote string
	switch line[i] {
	case '"':
		quote = "\""
	case '\'':
		quote = "'"
	default:
		return "", 0
	}
	if i+2 < len(line) && line[i:i+3] == quote+quote+quote {
		return quote + quote + quote, 3
	}
	return quote, 1
}

func writePythonNumber(line string, i *int, out *strings.Builder, c *hlColors) bool {
	if !isDigit(line[*i]) && line[*i] != '.' {
		return false
	}
	start := *i
	if base := pythonBasePrefix(line, i); base != "" {
		*i += 2
		for *i < len(line) && pythonBaseDigit(line[*i], base) {
			*i++
		}
	} else {
		for *i < len(line) && isPythonNumberChar(line[*i]) {
			*i++
		}
	}
	out.WriteString(c.num + line[start:*i] + c.reset)
	return true
}

func pythonBasePrefix(line string, i *int) string {
	if line[*i] != '0' || *i+1 >= len(line) {
		return ""
	}
	switch line[*i+1] {
	case 'x', 'X':
		return "x"
	case 'b', 'B':
		return "b"
	case 'o', 'O':
		return "o"
	default:
		return ""
	}
}

func pythonBaseDigit(b byte, base string) bool {
	switch base {
	case "x":
		return isDigit(b) || isHexDigit(b)
	case "b":
		return b == '0' || b == '1'
	case "o":
		return b >= '0' && b <= '7'
	}
	return false
}

func isPythonNumberChar(b byte) bool {
	return isDigit(b) || b == '.' || b == 'e' || b == 'E' || b == '+' || b == '-'
}

func writePythonIdent(line string, i *int, out *strings.Builder, keywords, types map[string]bool, c *hlColors) bool {
	if !isIdentStart(line[*i]) {
		return false
	}
	start := *i
	for *i < len(line) && isIdentChar(line[*i]) {
		*i++
	}
	ident := line[start:*i]
	colored := ident
	if keywords[ident] {
		colored = c.kw + ident + c.reset
	} else if types[ident] {
		colored = c.typ + ident + c.reset
	} else if *i < len(line) && line[*i] == '(' {
		colored = c.fn + ident + c.reset
	}
	out.WriteString(colored)
	return true
}

func highlightJSON(line string) string { return line }
func highlightYAML(line string) string { return line }

type hlColors struct {
	kw, typ, fn, str, num, comm, reset, fg string
}

func tokenizeGo(line string, keywords, types map[string]bool, c *hlColors) string {
	var out strings.Builder
	i := 0
	for i < len(line) {
		if writeGoComment(line, &i, &out, c) {
			continue
		}
		if writeGoString(line, &i, &out, c) {
			continue
		}
		if writeGoNumber(line, &i, &out, c) {
			continue
		}
		if writeGoIdent(line, &i, &out, keywords, types, c) {
			continue
		}
		out.WriteByte(line[i])
		i++
	}
	if out.Len() == 0 {
		return line
	}
	return out.String()
}

func writeGoComment(line string, i *int, out *strings.Builder, c *hlColors) bool {
	if *i+1 < len(line) && line[*i] == '/' && line[*i+1] == '/' {
		out.WriteString(c.comm + line[*i:] + c.reset)
		*i = len(line)
		return true
	}
	return false
}

func writeGoString(line string, i *int, out *strings.Builder, c *hlColors) bool {
	var delim byte
	switch line[*i] {
	case '"':
		delim = '"'
	case '`':
		delim = '`'
	default:
		return false
	}
	start := *i
	*i++
	for *i < len(line) {
		if line[*i] == '\\' && *i+1 < len(line) {
			*i += 2
			continue
		}
		if line[*i] == delim {
			*i++
			break
		}
		*i++
	}
	out.WriteString(c.str + line[start:*i] + c.reset)
	return true
}

func writeGoNumber(line string, i *int, out *strings.Builder, c *hlColors) bool {
	if !isDigit(line[*i]) {
		return false
	}
	start := *i
	for *i < len(line) && (isDigit(line[*i]) || line[*i] == '.' || line[*i] == 'x' || isHexDigit(line[*i])) {
		*i++
	}
	out.WriteString(c.num + line[start:*i] + c.reset)
	return true
}

func writeGoIdent(line string, i *int, out *strings.Builder, keywords, types map[string]bool, c *hlColors) bool {
	if !isIdentStart(line[*i]) {
		return false
	}
	start := *i
	for *i < len(line) && isIdentChar(line[*i]) {
		*i++
	}
	ident := line[start:*i]
	colored := ident
	if keywords[ident] {
		colored = c.kw + ident + c.reset
	} else if types[ident] {
		colored = c.typ + ident + c.reset
	} else if *i < len(line) && line[*i] == '(' {
		colored = c.fn + ident + c.reset
	}
	out.WriteString(colored)
	return true
}

func isDigit(b byte) bool    { return b >= '0' && b <= '9' }
func isHexDigit(b byte) bool { return isDigit(b) || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F') }
func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}
func isIdentChar(b byte) bool {
	return isIdentStart(b) || isDigit(b)
}

// keyHint returns a styled keybinding hint.
func keyHint(keys, action string) string {
	return ansi.Fg(themeHex("toolOutput")) + keys + ansi.FgReset + rMuted(" "+action)
}

// expandHint returns the standard "... (N more lines, <key> to expand)" hint.
func expandHint(hiddenCount int, key string) string {
	if hiddenCount <= 0 {
		return ""
	}
	return rMuted(fmt.Sprintf("… %d more lines (%s to expand)", hiddenCount, key))
}

// KeyExpandLabel is the user-facing label for the shared collapse/expand key.
const KeyExpandLabel = "shift+←"

// trimTrailingEmptyLines removes empty lines from the end of a slice.
func trimTrailingEmptyLines(lines []string) []string {
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return lines[:end]
}
