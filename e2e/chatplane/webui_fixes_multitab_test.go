//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

// Fix 1 (plan §3, "Multi-tab integration: toggle in TUI/tab A and assert tab B's
// row and enabled count update without reload"). The protocol-level convergence
// is proven in internal/app (TestChatActionsSetToolConvergesAcrossClients) and
// the palette convergence hook in goja (TestToolsModalConvergesFromExternalChange);
// this test proves the same contract in two real headless browser tabs: tab A
// drives the switch through the palette, tab B — without reloading — follows
// through the authoritative tools.changed op, and the reverse direction works too.

import (
	"fmt"
	"testing"
	"time"
)

// mtToolsEnabled reports the authoritative enabled state of the toggle tool as
// seen by one tab.
func mtToolsEnabled(p *page) bool {
	return p.evalBool(`(function(){
  var st = GoaChat.getState();
  var tools = st.tools || [];
  for (var i = 0; i < tools.length; i++) {
    if (tools[i].name === '` + toolsToggleName + `') return tools[i].enabled === true;
  }
  return false;
})()`)
}

// mtOpenToolsPalette opens the Tools palette in a tab with a real click.
func mtOpenToolsPalette(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open Tools palette: %v", err)
	}
	if err := p.waitFor("tools palette rows", 10*time.Second,
		`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length > 0`); err != nil {
		t.Fatalf("tools palette rows missing: %v", err)
	}
}

// mtWaitTabConverged asserts one tab reflects the authoritative enabled state in
// its palette switch and in the topbar enabled count, without a reload.
func mtWaitTabConverged(t *testing.T, p *page, wantEnabled bool, wantCount int, label string) {
	t.Helper()
	want := "false"
	if wantEnabled {
		want = "true"
	}
	switchSel := toolsSwitchSelector(toolsToggleName)
	if err := p.waitFor(label+": authoritative state", 15*time.Second,
		fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  var tools = st.tools || [];
  for (var i = 0; i < tools.length; i++) {
    if (tools[i].name === '`+toolsToggleName+`') return tools[i].enabled === %t;
  }
  return false;
})()`, wantEnabled)); err != nil {
		t.Fatalf("%s: authoritative state did not converge: %v", label, err)
	}
	if err := p.waitFor(label+": palette switch", 10*time.Second,
		`(function(){ var s = `+switchSel+`; return !!s && s.getAttribute('aria-checked') === '`+want+`'; })()`); err != nil {
		t.Fatalf("%s: palette switch did not follow: %v", label, err)
	}
	if err := p.waitFor(label+": topbar enabled count", 10*time.Second,
		fmt.Sprintf(`(function(){
  var btn = document.getElementById('gchat-tools-btn');
  var badge = btn ? btn.querySelector('.gchat-tool-count') : null;
  if (!badge) return false;
  var title = String(btn.getAttribute('title') || '');
  return badge.textContent === '%d' && title.indexOf('%d enabled') >= 0;
})()`, wantCount, wantCount)); err != nil {
		t.Fatalf("%s: topbar enabled count did not follow: %v (text=%q)", label, err,
			p.evalStringOrEmpty(`document.querySelector('#gchat-tools-btn .gchat-tool-count').textContent`))
	}
	// The page object itself is proof of no reload: a navigation would have
	// wiped this marker and the live connection status.
	if got := p.evalStringOrEmpty(`String(window.__mtNoReload || '')`); got != "keep" {
		t.Fatalf("%s: tab reloaded instead of converging live (marker=%q)", label, got)
	}
	if !p.evalBool(`GoaChat.getState().connStatus === 'live'`) {
		t.Fatalf("%s: connection not live after cross-tab update", label)
	}
}

// mtClickToolsSwitch clicks the toggle tool's switch in one tab and waits for
// its own authoritative state to flip.
func mtClickToolsSwitch(t *testing.T, p *page, wantEnabled bool, label string) {
	t.Helper()
	if err := clickExpr(p, toolsSwitchSelector(toolsToggleName)); err != nil {
		t.Fatalf("%s: click tools switch: %v", label, err)
	}
	if err := p.waitFor(label+": own state flipped", 15*time.Second,
		fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  var tools = st.tools || [];
  for (var i = 0; i < tools.length; i++) {
    if (tools[i].name === '`+toolsToggleName+`') return tools[i].enabled === %t;
  }
  return false;
})()`, wantEnabled)); err != nil {
		t.Fatalf("%s: tool.set did not converge: %v", label, err)
	}
}

// Two tabs on one session: a palette toggle in tab A reaches tab B's row and
// enabled count with no reload, and the reverse direction converges as well.
func TestWebUIFix1ToolsConvergeAcrossTabs(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t, serverSpec{label: "fix1-multitab", extraArgs: []string{"--server-ui", "chat"}})
	pA := openLiveChatPage(t, srv, "", "")
	pB := openLiveChatPage(t, srv, "", "")

	cidA := pA.evalStringOrEmpty(`GoaChat.getState().clientId`)
	cidB := pB.evalStringOrEmpty(`GoaChat.getState().clientId`)
	if cidA == "" || cidB == "" || cidA == cidB {
		t.Fatalf("tabs must have distinct clientIds: %q vs %q", cidA, cidB)
	}
	for i, p := range []*page{pA, pB} {
		if !p.evalBool(`GoaChat.getState().role === 'driver' && !GoaChat.effectiveReadOnly()`) {
			t.Fatalf("tab %d expected an interactive driver: %s", i+1, p.diag())
		}
		if _, err := p.eval(`(function(){ window.__mtNoReload = 'keep'; return true; })()`); err != nil {
			t.Fatalf("tab %d marker: %v", i+1, err)
		}
	}

	initial := probeToolsState(pA)
	if initial.Total < 2 {
		t.Fatalf("expected a populated tools catalogue, got %d (%v)", initial.Total, initial.Names)
	}
	if !initial.McpOn {
		t.Fatalf("expected %s to start enabled in this fixture: %v", toolsToggleName, initial.Names)
	}
	if other := probeToolsState(pB); other.Enabled != initial.Enabled || !other.McpOn {
		t.Fatalf("tabs disagree before any change: A=%+v B=%+v", initial, other)
	}

	mtOpenToolsPalette(t, pA)
	mtOpenToolsPalette(t, pB)

	// Direction 1: tab A turns the tool off; tab B's row and count follow.
	pA.bringToFront()
	mtClickToolsSwitch(t, pA, false, "tab A off")
	mtWaitTabConverged(t, pA, false, initial.Enabled-1, "tab A off")
	mtWaitTabConverged(t, pB, false, initial.Enabled-1, "tab B sees off")

	// Direction 2: tab B turns it back on; tab A follows without a reload.
	pB.bringToFront()
	mtClickToolsSwitch(t, pB, true, "tab B on")
	mtWaitTabConverged(t, pB, true, initial.Enabled, "tab B on")
	mtWaitTabConverged(t, pA, true, initial.Enabled, "tab A sees on")

	if mtToolsEnabled(pA) != mtToolsEnabled(pB) {
		t.Fatalf("tabs disagree after round trip: A=%v B=%v", mtToolsEnabled(pA), mtToolsEnabled(pB))
	}
	assertNoCSPOrErrors(t, pA, "multi-tab tools tab A")
	assertNoCSPOrErrors(t, pB, "multi-tab tools tab B")
	assertLoopbackOnly(t, pA, "multi-tab tools tab A")
	assertLoopbackOnly(t, pB, "multi-tab tools tab B")
}
