// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"fmt"
	"html/template"
	"math"
	"strings"

	"github.com/pijalu/goa/internal/webui/chat"
	"github.com/pijalu/goa/tui"
)

// chatWCAGTextFloor is the WCAG 2.1 AA contrast floor for normal text (4.5:1).
const chatWCAGTextFloor = 4.5

// chatBaseDarkVars and chatBaseLightVars are complete built-in palettes used as
// fallbacks for any token a custom tui.Theme does not define, so ChatThemePayload
// always emits the full non-partial set of --gchat-* variables.
var chatBaseDarkVars = map[string]string{
	"--gchat-bg":             "#0d1117",
	"--gchat-bg-elev":        "#161b22",
	"--gchat-sidebar-bg":     "#161b22",
	"--gchat-panel-bg":       "#161b22",
	"--gchat-header-bg":      "#161b22",
	"--gchat-fg":             "#c9d1d9",
	"--gchat-fg-muted":       "#8b949e",
	"--gchat-fg-subtle":      "#8b949e",
	"--gchat-border":         "#30363d",
	"--gchat-border-strong":  "#484f58",
	"--gchat-accent":         "#58a6ff",
	"--gchat-accent-bg":      "#1b2d45",
	"--gchat-accent-fg":      "#ffffff",
	"--gchat-link":           "#58a6ff",
	"--gchat-link-hover":     "#79b8ff",
	"--gchat-user-bg":        "#343541",
	"--gchat-user-fg":        "#ececec",
	"--gchat-assistant-bg":   "#0d1117",
	"--gchat-code-bg":        "#21262d",
	"--gchat-code-fg":        "#e6edf3",
	"--gchat-code-border":    "#30363d",
	"--gchat-selection-bg":   "#1f6feb",
	"--gchat-selection-fg":   "#ffffff",
	"--gchat-ok":             "#3fb950",
	"--gchat-ok-bg":          "#12261a",
	"--gchat-error":          "#f85149",
	"--gchat-error-bg":       "#2d1618",
	"--gchat-warning":        "#d29922",
	"--gchat-warning-bg":     "#2b2110",
	"--gchat-info":           "#58a6ff",
	"--gchat-info-bg":        "#162538",
	"--gchat-tool-bg":        "#161b22",
	"--gchat-tool-header-bg": "#1c2128",
	"--gchat-input-bg":       "#161b22",
	"--gchat-input-fg":       "#e6edf3",
	"--gchat-input-border":   "#30363d",
	"--gchat-modal-bg":       "#161b22",
	"--gchat-hover-bg":       "#1c2128",
	"--gchat-active-bg":      "#1b2d45",
	"--gchat-danger":         "#f85149",
	"--gchat-success":        "#3fb950",
}

var chatBaseLightVars = map[string]string{
	"--gchat-bg":             "#ffffff",
	"--gchat-bg-elev":        "#f6f8fa",
	"--gchat-sidebar-bg":     "#f6f8fa",
	"--gchat-panel-bg":       "#f6f8fa",
	"--gchat-header-bg":      "#ffffff",
	"--gchat-fg":             "#1f2328",
	"--gchat-fg-muted":       "#5b636d",
	"--gchat-fg-subtle":      "#5b636d",
	"--gchat-border":         "#d0d7de",
	"--gchat-border-strong":  "#a8b0b8",
	"--gchat-accent":         "#0969da",
	"--gchat-accent-bg":      "#ddf4ff",
	"--gchat-accent-fg":      "#ffffff",
	"--gchat-link":           "#0969da",
	"--gchat-link-hover":     "#0550ae",
	"--gchat-user-bg":        "#ddf4ff",
	"--gchat-user-fg":        "#1f2328",
	"--gchat-assistant-bg":   "#ffffff",
	"--gchat-code-bg":        "#f6f8fa",
	"--gchat-code-fg":        "#1f2328",
	"--gchat-code-border":    "#d0d7de",
	"--gchat-selection-bg":   "#0969da",
	"--gchat-selection-fg":   "#ffffff",
	"--gchat-ok":             "#1a7f37",
	"--gchat-ok-bg":          "#dcfce7",
	"--gchat-error":          "#cf222e",
	"--gchat-error-bg":       "#fee2e2",
	"--gchat-warning":        "#9a6700",
	"--gchat-warning-bg":     "#fef3c7",
	"--gchat-info":           "#0969da",
	"--gchat-info-bg":        "#ddf4ff",
	"--gchat-tool-bg":        "#f6f8fa",
	"--gchat-tool-header-bg": "#eef1f4",
	"--gchat-input-bg":       "#ffffff",
	"--gchat-input-fg":       "#1f2328",
	"--gchat-input-border":   "#d0d7de",
	"--gchat-modal-bg":       "#ffffff",
	"--gchat-hover-bg":       "#eef1f4",
	"--gchat-active-bg":      "#ddf4ff",
	"--gchat-danger":         "#cf222e",
	"--gchat-success":        "#1a7f37",
}

// chatTokenSources maps --gchat-* variables to preferred tui.Theme tokens.
var chatTokenSources = map[string][]string{
	"--gchat-bg":             {"log_bg", "chat_bg"},
	"--gchat-bg-elev":        {"sidebar_bg"},
	"--gchat-sidebar-bg":     {"sidebar_bg"},
	"--gchat-panel-bg":       {"sidebar_bg", "goa_panel_bg"},
	"--gchat-header-bg":      {"sidebar_bg"},
	"--gchat-fg":             {"assistant_msg"},
	"--gchat-fg-muted":       {"toolOutput", "system_msg"},
	"--gchat-fg-subtle":      {"toolOutput", "system_msg"},
	"--gchat-border":         {"border_default", "separator"},
	"--gchat-accent":         {"heading_fg", "token_prompt"},
	"--gchat-link":           {"heading_fg", "token_prompt"},
	"--gchat-link-hover":     {"heading_fg", "token_prompt"},
	"--gchat-user-bg":        {"user_msg_bg"},
	"--gchat-user-fg":        {"user_msg"},
	"--gchat-assistant-bg":   {"log_bg", "chat_bg"},
	"--gchat-code-bg":        {"code_bg"},
	"--gchat-code-fg":        {"code_fg", "assistant_msg"},
	"--gchat-code-border":    {"border_default", "separator"},
	"--gchat-selection-bg":   {"selection_bg"},
	"--gchat-selection-fg":   {"selection_fg"},
	"--gchat-ok":             {"tool_success"},
	"--gchat-error":          {"tool_error", "error"},
	"--gchat-warning":        {"warning"},
	"--gchat-info":           {"heading_fg", "tool_running"},
	"--gchat-tool-bg":        {"sidebar_bg", "goa_panel_bg"},
	"--gchat-tool-header-bg": {"sidebar_bg"},
	"--gchat-input-bg":       {"input_bg"},
	"--gchat-input-fg":       {"assistant_msg"},
	"--gchat-input-border":   {"border_default", "separator"},
	"--gchat-modal-bg":       {"sidebar_bg", "input_bg"},
	"--gchat-danger":         {"tool_error", "error"},
	"--gchat-success":        {"tool_success"},
}

// ChatThemePayload builds a complete, non-partial ThemePayload from a TUI theme.
// Every --gchat-* color token is present as a 6-digit lowercase hex color, and
// text/background pairs satisfy the WCAG 4.5:1 contrast floor.
func ChatThemePayload(th *tui.Theme) chat.ThemePayload {
	mode := ThemeName(th)
	base := cloneStringMap(chatBaseDarkVars)
	if mode == "light" {
		base = cloneStringMap(chatBaseLightVars)
	}
	if th != nil {
		for cssVar, tokens := range chatTokenSources {
			if hex := firstThemeTokenHex(th, tokens); hex != "" {
				base[cssVar] = hex
			}
		}
	}
	deriveChatSurfaceTokens(base)
	base = EnsureContrastFloor(base)
	themeName := "goa-" + mode
	if th != nil && th.Name != "" {
		themeName = th.Name
	}
	return chat.ThemePayload{Mode: mode, ThemeName: themeName, Vars: base}
}

// ChatThemeVars returns the deterministic CSSVar list for ChatThemePayload.
func ChatThemeVars(th *tui.Theme) []CSSVar {
	return sortedChatThemeVars(ChatThemePayload(th).Vars)
}

// ChatThemeCSS renders the :root{...} block for the inline #gchat-theme style.
func ChatThemeCSS(th *tui.Theme) template.CSS {
	return cssVarsText(ChatThemeVars(th))
}

// ChatThemeCSSForPayload renders a ThemePayload's Vars as validated :root CSS.
func ChatThemeCSSForPayload(p chat.ThemePayload) template.CSS {
	return cssVarsText(sortedChatThemeVars(chat.FilterThemeVars(p.Vars)))
}

func firstThemeTokenHex(th *tui.Theme, tokens []string) string {
	for _, tok := range tokens {
		if h := normalizeHex(th.ColorHex(tok)); h != "" {
			return h
		}
	}
	return ""
}

func deriveChatSurfaceTokens(v map[string]string) {
	bg := v["--gchat-bg"]
	panel := v["--gchat-panel-bg"]
	fg := v["--gchat-fg"]
	v["--gchat-bg-elev"] = blendHex(bg, fg, 0.05)
	v["--gchat-tool-bg"] = blendHex(bg, fg, 0.05)
	v["--gchat-tool-header-bg"] = blendHex(bg, fg, 0.08)
	v["--gchat-hover-bg"] = blendHex(panel, fg, 0.08)
	v["--gchat-border-strong"] = blendHex(v["--gchat-border"], fg, 0.25)
	v["--gchat-accent-bg"] = blendHex(bg, v["--gchat-accent"], 0.16)
	v["--gchat-active-bg"] = blendHex(bg, v["--gchat-accent"], 0.2)
	v["--gchat-ok-bg"] = blendHex(bg, v["--gchat-ok"], 0.14)
	v["--gchat-error-bg"] = blendHex(bg, v["--gchat-error"], 0.14)
	v["--gchat-warning-bg"] = blendHex(bg, v["--gchat-warning"], 0.16)
	v["--gchat-info-bg"] = blendHex(bg, v["--gchat-info"], 0.14)
}

// contrastPair describes one foreground/background pair that must meet minRatio.
type contrastPair struct {
	fg       string
	bg       string
	minRatio float64
}

// chatContrastPairs lists WCAG floors enforced by EnsureContrastFloor. Two
// passes converge cross-surface pairs (e.g. fg appearing on both bg and panel).
var chatContrastPairs = []contrastPair{
	{"--gchat-fg", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-fg", "--gchat-panel-bg", chatWCAGTextFloor},
	{"--gchat-fg-muted", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-fg-muted", "--gchat-panel-bg", chatWCAGTextFloor},
	{"--gchat-fg-muted", "--gchat-tool-header-bg", chatWCAGTextFloor},
	{"--gchat-fg-subtle", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-user-fg", "--gchat-user-bg", chatWCAGTextFloor},
	{"--gchat-code-fg", "--gchat-code-bg", chatWCAGTextFloor},
	{"--gchat-input-fg", "--gchat-input-bg", chatWCAGTextFloor},
	{"--gchat-selection-fg", "--gchat-selection-bg", chatWCAGTextFloor},
	{"--gchat-link", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-link", "--gchat-panel-bg", chatWCAGTextFloor},
	{"--gchat-ok", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-ok", "--gchat-ok-bg", chatWCAGTextFloor},
	{"--gchat-error", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-error", "--gchat-error-bg", chatWCAGTextFloor},
	{"--gchat-warning", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-warning", "--gchat-warning-bg", chatWCAGTextFloor},
	{"--gchat-info", "--gchat-bg", chatWCAGTextFloor},
	{"--gchat-info", "--gchat-info-bg", chatWCAGTextFloor},
	{"--gchat-accent-fg", "--gchat-accent", chatWCAGTextFloor},
}

// EnsureContrastFloor returns a copy of vars completed with dark defaults for
// any missing key and adjusted so every text/surface pair meets WCAG contrast.
func EnsureContrastFloor(vars map[string]string) map[string]string {
	out := cloneStringMap(chatBaseDarkVars)
	for k, v := range vars {
		if strings.HasPrefix(k, "--gchat-") && normalizeHex(v) != "" {
			out[k] = normalizeHex(v)
		}
	}
	for pass := 0; pass < 2; pass++ {
		for _, cp := range chatContrastPairs {
			if cp.fg == "--gchat-accent-fg" {
				out[cp.fg] = bestButtonTextColor(out[cp.bg])
				continue
			}
			out[cp.fg] = ensureContrast(out[cp.fg], out[cp.bg], cp.minRatio)
		}
	}
	return out
}

func bestButtonTextColor(bg string) string {
	for _, cand := range []string{"#ffffff", "#000000"} {
		if contrastRatio(cand, bg) >= chatWCAGTextFloor {
			return cand
		}
	}
	if contrastRatio("#ffffff", bg) >= contrastRatio("#000000", bg) {
		return "#ffffff"
	}
	return "#000000"
}

// EnsureContrast adjusts fg until it has at least minRatio contrast on bg.
func EnsureContrast(fg, bg string, minRatio float64) string {
	return ensureContrast(fg, bg, minRatio)
}

// ensureContrast blends fg toward whichever extreme (#ffffff or #000000)
// reaches the higher contrast against bg until ratio >= minRatio.
func ensureContrast(fg, bg string, minRatio float64) string {
	nfg, nbg := normalizeHex(fg), normalizeHex(bg)
	if nfg == "" || nbg == "" {
		return nfg
	}
	if minRatio <= 1 {
		return nfg
	}
	if contrastRatio(nfg, nbg) >= minRatio {
		return nfg
	}
	target := "#ffffff"
	if contrastRatio("#000000", nbg) > contrastRatio("#ffffff", nbg) {
		target = "#000000"
	}
	if contrastRatio(target, nbg) < minRatio {
		return target
	}
	lo, hi := 0.0, 1.0
	for i := 0; i < 28; i++ {
		mid := (lo + hi) / 2
		if contrastRatio(blendHex(nfg, target, mid), nbg) >= minRatio {
			hi = mid
		} else {
			lo = mid
		}
	}
	cand := blendHex(nfg, target, hi)
	for i := 0; i < 20 && contrastRatio(cand, nbg) < minRatio; i++ {
		hi = math.Min(1, hi+0.01)
		cand = blendHex(nfg, target, hi)
	}
	return cand
}

func blendHex(a, b string, t float64) string {
	na, nb := normalizeHex(a), normalizeHex(b)
	if na == "" || nb == "" {
		return ""
	}
	ar, ag, ab := hexChannels(na)
	br, bgc, bb := hexChannels(nb)
	t = math.Max(0, math.Min(1, t))
	return fmt.Sprintf("#%02x%02x%02x",
		int(math.Round(float64(ar)+(float64(br)-float64(ar))*t)),
		int(math.Round(float64(ag)+(float64(bgc)-float64(ag))*t)),
		int(math.Round(float64(ab)+(float64(bb)-float64(ab))*t)))
}

func hexChannels(normHex string) (int, int, int) {
	r := hexByte(normHex[1], normHex[2])
	g := hexByte(normHex[3], normHex[4])
	b := hexByte(normHex[5], normHex[6])
	return r, g, b
}

func hexByte(hi, lo byte) int {
	return hexNibble(hi)*16 + hexNibble(lo)
}

func hexNibble(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return 0
	}
}

func relativeLuminance(hexColor string) float64 {
	h := normalizeHex(hexColor)
	if h == "" {
		return 0
	}
	r, g, b := hexChannels(h)
	return 0.2126*linearSRGB(float64(r)/255.0) +
		0.7152*linearSRGB(float64(g)/255.0) +
		0.0722*linearSRGB(float64(b)/255.0)
}

func linearSRGB(c float64) float64 {
	if c <= 0.03928 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func contrastRatio(a, b string) float64 {
	la, lb := relativeLuminance(a), relativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func cloneStringMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
