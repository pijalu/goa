// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"strings"
	"testing"
	"unicode"
)

type cssDeclRule struct {
	selector string
	body     string
}

// compactCSS drops every whitespace rune so declaration checks never depend on
// formatting (`display: none` and `display:none` compare identically).
func compactCSS(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// cssRulesOf extracts (selector, declarations) pairs from stylesheet text.
// app.css's only nested @-rule is @keyframes blink; taking the text after the
// last '{' before each '}' yields only plain rules as matching candidates.
func cssRulesOf(raw string) []cssDeclRule {
	var rules []cssDeclRule
	for _, chunk := range strings.Split(raw, "}") {
		open := strings.LastIndex(chunk, "{")
		if open < 0 {
			continue
		}
		selector := compactCSS(chunk[:open])
		body := compactCSS(chunk[open+1:])
		if selector != "" {
			rules = append(rules, cssDeclRule{selector: selector, body: body})
		}
	}
	return rules
}

// matchingCSSRules returns rules whose selector contains every needle.
func matchingCSSRules(rules []cssDeclRule, needles ...string) []cssDeclRule {
	var out []cssDeclRule
	for _, r := range rules {
		all := true
		for _, n := range needles {
			if !strings.Contains(r.selector, n) {
				all = false
				break
			}
		}
		if all {
			out = append(out, r)
		}
	}
	return out
}

func ruleBodyHas(body, decl string) bool {
	return strings.Contains(body, decl)
}

func anyRuleBodyHas(rules []cssDeclRule, decl string) bool {
	for _, r := range rules {
		if ruleBodyHas(r.body, decl) {
			return true
		}
	}
	return false
}

func TestOverlayModeConversationHistoryRemainsInFlow(t *testing.T) {
	raw, err := assets.ReadFile("assets/app.css")
	if err != nil {
		t.Fatalf("read app.css: %v", err)
	}
	rules := cssRulesOf(string(raw))

	t.Run("base scroll container and band rules intact", func(t *testing.T) {
		screens := matchingCSSRules(rules, ".screen")
		if !anyRuleBodyHas(screens, "overflow-y:auto") {
			t.Fatal("app.css lost the .screen overflow-y:auto scroll container rule")
		}
		bands := matchingCSSRules(rules, `body[data-plane="blocks"]`, ".grid")
		if !anyRuleBodyHas(bands, "var(--chrome)") {
			t.Fatal("app.css lost the blocks-plane --chrome band height rule")
		}
	})

	t.Run("overlay mode never hides conversation blocks", func(t *testing.T) {
		hiddenChecks := []string{"display:none", "visibility:hidden", "height:0", "max-height:0", "opacity:0"}
		for _, target := range []string{"#blocks", ".blocks"} {
			rulesForTarget := matchingCSSRules(rules, "overlay-mode", target)
			for _, hidden := range hiddenChecks {
				if anyRuleBodyHas(rulesForTarget, hidden) {
					t.Errorf("overlay-mode rule for %q sets %s — conversation history must stay rendered and scrollable above the overlay grid", target, hidden)
				}
			}
		}
	})
}

func TestOverlayModeGridFlowsWithoutStickyPinning(t *testing.T) {
	raw, err := assets.ReadFile("assets/app.css")
	if err != nil {
		t.Fatalf("read app.css: %v", err)
	}
	rules := cssRulesOf(string(raw))

	baseGrid := matchingCSSRules(rules, ".grid")
	if !anyRuleBodyHas(baseGrid, "position:sticky") {
		t.Fatal("expected base .grid to use position:sticky so the overlay override is load-bearing")
	}

	overlayGrid := matchingCSSRules(rules, "overlay-mode", ".grid")
	if len(overlayGrid) == 0 {
		t.Fatal("app.css has no overlay-mode .grid rule")
	}
	if anyRuleBodyHas(overlayGrid, "height:auto") {
		t.Errorf("overlay-mode .grid must not override height to auto: the base --chrome band height sizes the compact overlay+chrome window, got %+v", overlayGrid)
	}
	if !anyRuleBodyHas(overlayGrid, "position:relative") {
		t.Errorf("overlay-mode .grid must set position:relative (in-flow, non-sticky, containing block for #caret), got %+v", overlayGrid)
	}
	if !anyRuleBodyHas(overlayGrid, "margin-top:auto") {
		t.Errorf("overlay-mode .grid must keep margin-top:auto in flow after #blocks, got %+v", overlayGrid)
	}
	if anyRuleBodyHas(overlayGrid, "position:sticky") {
		t.Errorf("overlay-mode .grid must not pin a sticky grid over conversation history, got %+v", overlayGrid)
	}
}
