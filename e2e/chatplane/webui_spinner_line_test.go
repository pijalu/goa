//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"testing"
	"time"
)

type spinnerLineReport struct {
	Missing            bool    `json:"missing"`
	StatusBarFirst     bool    `json:"statusBarFirst"`
	DirectlyAboveInput bool    `json:"directlyAboveInput"`
	Frame              string  `json:"frame"`
	Text               string  `json:"text"`
	FrameInServerSet   bool    `json:"frameInServerSet"`
	InSidebar          bool    `json:"inSidebar"`
	PillExists         bool    `json:"pillExists"`
	LineH              float64 `json:"lineH"`
	LineTop            float64 `json:"lineTop"`
	LineBottom         float64 `json:"lineBottom"`
	ComposerTop        float64 `json:"composerTop"`
	StatusBarBottom    float64 `json:"statusBarBottom"`
	LineFont           string  `json:"lineFont"`
	LineWhiteSpace     string  `json:"lineWhiteSpace"`
	LineColor          string  `json:"lineColor"`
}

func measureSpinnerLine(p *page) spinnerLineReport {
	var rep spinnerLineReport
	_ = p.evalInto(`(function(){
  var line = document.getElementById('gchat-spinner-line');
  if (!line) return { missing: true };
  var region = document.getElementById('gchat-composer-region');
  var bar = document.getElementById('gchat-status-bar');
  var comp = document.getElementById('gchat-composer');
  var sp = document.getElementById('gchat-status-spinner');
  var tx = document.getElementById('gchat-spinner-text');
  var sb = document.getElementById('gchat-sidebar');
  var st = (window.GoaChat && GoaChat.getState()) || {};
  var frames = (st.spinner && st.spinner.frames) || [];
  var cs = getComputedStyle(line);
  var lr = line.getBoundingClientRect();
  var cr = comp ? comp.getBoundingClientRect() : { top: 0 };
  var br = bar ? bar.getBoundingClientRect() : { bottom: 0 };
  return {
    missing: false,
    statusBarFirst: !!(bar && region && region.children[0] === bar),
    directlyAboveInput: !!(comp && line.parentNode === region && line.nextElementSibling === comp),
    frame: sp ? sp.textContent : '',
    text: tx ? tx.textContent : '',
    frameInServerSet: !!(sp && sp.textContent && frames.indexOf(sp.textContent) >= 0),
    inSidebar: !!(sb && sb.contains(sp)),
    pillExists: !!document.getElementById('gchat-status-pill'),
    lineH: lr.height,
    lineTop: lr.top,
    lineBottom: lr.bottom,
    composerTop: cr.top,
    statusBarBottom: br.bottom,
    lineFont: cs.fontFamily,
    lineWhiteSpace: cs.whiteSpace,
    lineColor: cs.color
  };
})()`, &rep)
	return rep
}

func assertSpinnerLineGeometry(t *testing.T, label string, rep spinnerLineReport) {
	t.Helper()
	if rep.Missing {
		t.Fatalf("%s: #gchat-spinner-line missing", label)
	}
	if !rep.StatusBarFirst || !rep.DirectlyAboveInput {
		t.Fatalf("%s: placement wrong: statusBarFirst=%v directlyAboveInput=%v", label, rep.StatusBarFirst, rep.DirectlyAboveInput)
	}
	if rep.InSidebar || rep.PillExists {
		t.Fatalf("%s: sidebar spinner=%v or pill present=%v", label, rep.InSidebar, rep.PillExists)
	}
	if rep.LineH < 18 || rep.LineH > 22 {
		t.Fatalf("%s: spinner line height = %.1f, want ~20px", label, rep.LineH)
	}
	if rep.StatusBarBottom > rep.LineTop+1 {
		t.Fatalf("%s: spinner line overlaps status bar: barBottom=%.1f lineTop=%.1f", label, rep.StatusBarBottom, rep.LineTop)
	}
	if rep.LineBottom > rep.ComposerTop+1 || rep.ComposerTop-rep.LineBottom > 24 {
		t.Fatalf("%s: spinner line not directly above composer: lineBottom=%.1f composerTop=%.1f", label, rep.LineBottom, rep.ComposerTop)
	}
}

func assertComposerStableAcrossTurns(t *testing.T, idleBefore, busy, idleAfter spinnerLineReport) {
	t.Helper()
	for _, pair := range []struct {
		name string
		a, b float64
	}{{"idle->busy", idleBefore.ComposerTop, busy.ComposerTop}, {"busy->idle", busy.ComposerTop, idleAfter.ComposerTop}} {
		diff := pair.a - pair.b
		if diff < 0 {
			diff = -diff
		}
		if diff > 1 {
			t.Fatalf("composer input jumped %s: composerTop %.1f -> %.1f", pair.name, pair.a, pair.b)
		}
	}
}

func TestWebUISpinnerLineAboveComposerDuringTurn(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "spinner-line", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")
	p.bringToFront()

	idleBefore := measureSpinnerLine(p)
	assertSpinnerLineGeometry(t, "idle before turn", idleBefore)
	if idleBefore.Frame != "" || idleBefore.Text != "" {
		t.Fatalf("idle spinner line must be blank, got frame=%q text=%q", idleBefore.Frame, idleBefore.Text)
	}

	if err := p.typeInto("#gchat-input", "W5-SLOW spinner placement probe"); err != nil {
		t.Fatalf("typeInto composer: %v", err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter: %v", err)
	}
	if err := p.waitFor("spinner frame and status text active above composer", 15*time.Second,
		`(function(){
  var s = document.getElementById('gchat-status-spinner');
  var x = document.getElementById('gchat-spinner-text');
  return !!s && s.textContent !== '' && !!x && x.textContent !== '';
})()`); err != nil {
		t.Fatalf("spinner did not become active: %v\n%s", err, p.diag())
	}

	busy := measureSpinnerLine(p)
	assertSpinnerLineGeometry(t, "busy during turn", busy)
	if !busy.FrameInServerSet {
		t.Fatalf("spinner frame %q is not one of the server's exact frames", busy.Frame)
	}
	shotBusy := captureShot(t, p, "spinner-line-busy")
	t.Logf("busy spinner line: frame=%q text=%q h=%.1f top=%.1f bottom=%.1f composerTop=%.1f color=%s font=%s shot=%s",
		busy.Frame, busy.Text, busy.LineH, busy.LineTop, busy.LineBottom, busy.ComposerTop, busy.LineColor, busy.LineFont, shotBusy)

	// Click Stop with real mouse to settle the turn, then confirm blank reserved line.
	if err := p.click("#gchat-stop"); err != nil {
		t.Fatalf("click Stop: %v", err)
	}
	if err := p.waitFor("spinner line idle after stop", 15*time.Second,
		`(function(){
  var s = document.getElementById('gchat-status-spinner');
  var x = document.getElementById('gchat-spinner-text');
  return !!s && s.textContent === '' && !!x && x.textContent === '' && !(GoaChat.getState().status || {}).busy;
})()`); err != nil {
		t.Fatalf("spinner line did not clear after stop: %v\n%s", err, p.diag())
	}
	idleAfter := measureSpinnerLine(p)
	assertSpinnerLineGeometry(t, "idle after stop", idleAfter)
	assertComposerStableAcrossTurns(t, idleBefore, busy, idleAfter)
	shotIdle := captureShot(t, p, "spinner-line-idle")
	t.Logf("idle spinner line: h=%.1f composerTop=%.1f shot=%s", idleAfter.LineH, idleAfter.ComposerTop, shotIdle)

	assertNoCSPOrErrors(t, p, "after spinner line checks")
}
