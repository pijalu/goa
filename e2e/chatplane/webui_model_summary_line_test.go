//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"strings"
	"testing"
	"time"
)

type summaryLineReport struct {
	Missing         bool     `json:"missing"`
	SlotExists      bool     `json:"slotExists"`
	SummaryChildren int      `json:"summaryChildCount"`
	OnlyChildIsLine bool     `json:"onlyChildIsLine"`
	LineDisplay     string   `json:"lineDisplay"`
	LineDirection   string   `json:"lineDirection"`
	LineWrap        string   `json:"lineWrap"`
	LineWhiteSpace  string   `json:"lineWhiteSpace"`
	SummaryBg       string   `json:"summaryBg"`
	ProgDisplay     string   `json:"progDisplay"`
	InTopbar        bool     `json:"inTopbar"`
	UsageHidden     bool     `json:"usageHidden"`
	UsageText       string   `json:"usageText"`
	LineText        string   `json:"lineText"`
	LevelHidden     bool     `json:"levelHidden"`
	PctText         string   `json:"pctText"`
	ProgTone        string   `json:"progTone"`
	ProgMax         float64  `json:"progMax"`
	ProgValue       float64  `json:"progValue"`
	SummaryRect     *rectBox `json:"summaryRect"`
	LineRect        *rectBox `json:"lineRect"`
	ProvRect        *rectBox `json:"provRect"`
	NameRect        *rectBox `json:"nameRect"`
	UsageRect       *rectBox `json:"usageRect"`
	IndicatorRect   *rectBox `json:"indicatorRect"`
	ProgRect        *rectBox `json:"progRect"`
	PctRect         *rectBox `json:"pctRect"`
}

// assertModelSummarySingleLineLayout verifies in a real headless browser that
// model detail + usage stats + context meter render on one horizontal line
// (dark and light themes, screenshots persisted), the floating context slot
// above #gchat-scroll is gone, and <progress> tones paint via accent-color.
func assertModelSummarySingleLineLayout(t *testing.T, p *page) {
	t.Helper()
	p.bringToFront()
	if err := p.typeInto("#gchat-input", "W5-LAZY status bar meter probe"); err != nil {
		t.Fatalf("type meter probe prompt: %v", err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("submit meter probe prompt: %v", err)
	}
	waitAssistantText(t, p, "LAZY-REPLY-OK", 40*time.Second)
	if err := p.waitFor("usage stats and context meter populated", 10*time.Second,
		`!document.getElementById('gchat-usage-line').hidden && document.getElementById('gchat-context-progress').max > 0`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}

	assertProgressToneAccentColors(t, p)
	assertUnknownWindowMeterInBrowser(t, p)

	for _, theme := range []string{"dark", "light"} {
		if err := setSelectValue(p, "#gchat-theme-select", theme); err != nil {
			t.Fatalf("select %s theme: %v", theme, err)
		}
		if err := p.waitFor(theme+" theme applied", 5*time.Second,
			`document.documentElement.dataset.theme === `+jsonString(theme)); err != nil {
			t.Fatalf("%v\ndiag=%s", err, p.diag())
		}
		rep := measureSummaryLine(t, p)
		checkSummaryLineGeometry(t, theme, rep)
		shot := captureShot(t, p, "model-summary-single-line-"+theme)
		t.Logf("summary line %s: summaryH=%.1f lineH=%.1f prog=%.1fx%.1f value=%.0f max=%.0f tone=%s pct=%q usage=%q shot=%s",
			theme, rep.SummaryRect.H, rep.LineRect.H, rep.ProgRect.W, rep.ProgRect.H, rep.ProgValue, rep.ProgMax, rep.ProgTone, rep.PctText, rep.UsageText, shot)
	}
	assertNoCSPOrErrors(t, p, "after model summary dark/light screenshots")
}

func measureSummaryLine(t *testing.T, p *page) summaryLineReport {
	t.Helper()
	var rep summaryLineReport
	err := p.evalInto(`(function(){
    var doc = document;
    function rect(id) {
      var el = doc.getElementById(id);
      if (!el) return null;
      var r = el.getBoundingClientRect();
      return { x: r.left, y: r.top, w: r.width, h: r.height };
    }
    var summary = doc.getElementById('gchat-model-summary');
    var line = doc.getElementById('gchat-model-line');
    if (!summary || !line) return { missing: true };
    var lcs = window.getComputedStyle(line);
    var scs = window.getComputedStyle(summary);
    var prog = doc.getElementById('gchat-context-progress');
    var pcs = prog ? window.getComputedStyle(prog) : null;
    var usage = doc.getElementById('gchat-usage-line');
    var level = doc.getElementById('gchat-model-line-level');
    var pct = doc.getElementById('gchat-context-text');
    var indicator = doc.getElementById('gchat-context-indicator');
    var top = doc.getElementById('gchat-topbar');
    return {
      missing: false,
      slotExists: !!doc.getElementById('gchat-context-chat-slot'),
      summaryChildCount: summary.children.length,
      onlyChildIsLine: summary.children.length === 1 && summary.children[0] === line,
      lineDisplay: lcs.display,
      lineDirection: lcs.flexDirection,
      lineWrap: lcs.flexWrap,
      lineWhiteSpace: lcs.whiteSpace,
      summaryBg: scs.backgroundColor,
      progDisplay: pcs ? pcs.display : '',
      inTopbar: !!(top && indicator && top.contains(indicator)),
      usageHidden: usage ? usage.hidden : true,
      usageText: usage ? usage.textContent : '',
      lineText: line.textContent,
      levelHidden: level ? level.hidden : false,
      pctText: pct ? pct.textContent : '',
      progTone: prog ? (prog.getAttribute('data-tone') || '') : '',
      progMax: prog ? Number(prog.max) : 0,
      progValue: prog ? Number(prog.value) : 0,
      summaryRect: rect('gchat-model-summary'),
     lineRect: rect('gchat-model-line'),
     provRect: rect('gchat-model-line-provider'),
     nameRect: rect('gchat-model-line-name'),
      usageRect: rect('gchat-usage-line'),
      indicatorRect: rect('gchat-context-indicator'),
      progRect: rect('gchat-context-progress'),
      pctRect: rect('gchat-context-text')
    };
  })()`, &rep)
	if err != nil {
		t.Fatalf("measure summary line: %v", err)
	}
	return rep
}

type namedBoolCheck struct {
	name string
	ok   bool
}

func checkSummaryLineGeometry(t *testing.T, theme string, r summaryLineReport) {
	t.Helper()
	if r.Missing || r.LineRect == nil {
		t.Fatalf("%s: missing summary line rects: %+v", theme, r)
	}
	checks := append(summaryStyleChecks(r), summaryLayoutChecks(r)...)
	for _, c := range checks {
		if !c.ok {
			t.Fatalf("%s: check %q failed: %+v", theme, c.name, r)
		}
	}
}

func summaryLineFlexOK(r summaryLineReport) bool {
	displayOK := r.LineDisplay == "flex" || r.LineDisplay == "inline-flex"
	return displayOK && r.LineDirection == "row" && r.LineWrap == "nowrap" && r.LineWhiteSpace == "nowrap"
}

func summaryStyleChecks(r summaryLineReport) []namedBoolCheck {
	pctEndsOK := len(r.PctText) > 0 && strings.HasSuffix(r.PctText, "%")
	return []namedBoolCheck{
		{"no floating context-chat-slot", !r.SlotExists},
		{"summary has single child which is model line", r.SummaryChildren == 1 && r.OnlyChildIsLine},
		{"model line is flex row nowrap", summaryLineFlexOK(r)},
		{"model summary is flat transparent (no card background)", r.SummaryBg == "rgba(0, 0, 0, 0)" || r.SummaryBg == "transparent"},
		{"context indicator not in topbar", !r.InTopbar},
		{"progress is not display:flex", r.ProgDisplay != "flex"},
		{"usage line visible with figures", !r.UsageHidden && len(r.UsageText) > 0},
		{"pct text rendered", pctEndsOK},
	}
}

func summaryLayoutChecks(r summaryLineReport) []namedBoolCheck {
	lineCY := 0.0
	if r.LineRect != nil {
		lineCY = r.LineRect.Y + r.LineRect.H/2
	}
	progSizeOK := r.ProgRect != nil && r.ProgRect.W >= 58 && r.ProgRect.W <= 70 && r.ProgRect.H >= 4 && r.ProgRect.H <= 10
	summaryHOK := r.SummaryRect != nil && r.SummaryRect.H > 0 && r.SummaryRect.H < 28
	provGapOK := r.ProvRect != nil && r.NameRect != nil && r.NameRect.X-r.ProvRect.X-r.ProvRect.W >= 2
	return []namedBoolCheck{
		{"progress ~64x6 size", progSizeOK},
		{"provider and model name not glued together (visual gap >=2px)", provGapOK},
		{"progress has non-zero context value from real turn", r.ProgMax > 0 && r.ProgValue > 0},
		{"model name on line", centerOnLine(r.NameRect, lineCY)},
		{"usage stats on same line", centerOnLine(r.UsageRect, lineCY)},
		{"context indicator on same line", centerOnLine(r.IndicatorRect, lineCY)},
		{"progress bar on same line", centerOnLine(r.ProgRect, lineCY)},
		{"pct text on same line", centerOnLine(r.PctRect, lineCY)},
		{"summary is one compact line tall (<28px)", summaryHOK},
		{"no bullet-off suffix on line", !strings.Contains(r.LineText, "• off")},
	}
}

func centerOnLine(b *rectBox, lineCY float64) bool {
	if b == nil || b.W <= 0 || b.H <= 0 {
		return false
	}
	d := (b.Y + b.H/2) - lineCY
	if d < 0 {
		d = -d
	}
	return d < 4
}

// assertUnknownWindowMeterInBrowser drives client state through a real
// render with context_max_tokens=0 in Chromium, checks the meter renders '?'
// over an empty bar, captures it, and restores the live state.
func assertUnknownWindowMeterInBrowser(t *testing.T, p *page) {
	t.Helper()
	ok, err := p.eval(`(function(){
    var st = GoaChat.getState();
    var s = st.status || (st.status = {});
    window.__savedMeter = { cur: s.context_tokens, max: s.context_max_tokens };
    s.context_tokens = 8000;
    s.context_max_tokens = 0;
    GoaChat.ui.render();
    var prog = document.getElementById('gchat-context-progress');
    var pct = document.getElementById('gchat-context-text');
    return prog.value === 0 && pct.textContent === '?' && prog.getAttribute('data-tone') === 'normal';
  })()`)
	if err != nil || ok != true {
		t.Fatalf("unknown-window meter did not render empty bar + '?': ok=%v err=%v", ok, err)
	}
	captureShot(t, p, "context-meter-unknown-window")
	ok2, err2 := p.eval(`(function(){
    var s = GoaChat.getState().status;
    s.context_tokens = window.__savedMeter.cur;
    s.context_max_tokens = window.__savedMeter.max;
    delete window.__savedMeter;
    GoaChat.ui.render();
    var prog = document.getElementById('gchat-context-progress');
    var pct = document.getElementById('gchat-context-text');
    return prog.value > 0 && /%$/.test(pct.textContent);
  })()`)
	if err2 != nil || ok2 != true {
		t.Fatalf("restoring known-window meter failed: ok=%v err=%v", ok2, err2)
	}
}

// assertProgressToneAccentColors checks that data-tone warn/critical selectors
// on <progress> resolve to distinct accent colors, then restores the attribute.
func assertProgressToneAccentColors(t *testing.T, p *page) {
	t.Helper()
	var tones struct {
		Normal   string `json:"normal"`
		Warn     string `json:"warn"`
		Critical string `json:"critical"`
	}
	if err := p.evalInto(`(function(){
    var prog = document.getElementById('gchat-context-progress');
    var orig = prog.getAttribute('data-tone');
    var out = {};
    prog.setAttribute('data-tone', 'normal');
    out.normal = window.getComputedStyle(prog).accentColor;
    prog.setAttribute('data-tone', 'warn');
    out.warn = window.getComputedStyle(prog).accentColor;
    prog.setAttribute('data-tone', 'critical');
    out.critical = window.getComputedStyle(prog).accentColor;
    if (orig === null) prog.removeAttribute('data-tone'); else prog.setAttribute('data-tone', orig);
    return out;
  })()`, &tones); err != nil {
		t.Fatalf("probe progress accent colors: %v", err)
	}
	if tones.Normal == "" || tones.Warn == "" || tones.Critical == "" {
		t.Fatalf("progress accent-color must be non-empty for all tones, got %+v", tones)
	}
	if tones.Normal == tones.Warn || tones.Normal == tones.Critical || tones.Warn == tones.Critical {
		t.Fatalf("progress accent-color must differ across normal/warn/critical, got %+v", tones)
	}
}
