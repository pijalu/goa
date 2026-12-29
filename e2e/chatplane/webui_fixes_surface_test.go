// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

//go:build e2e

package chatplane

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Surface choice is a start-time parameter: no in-UI switching, no new tabs.
// ---------------------------------------------------------------------------

func TestWebUISurfaceHasNoRuntimeSwitchOrNewTabLinks(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "surface-fixed", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	assertNoSurfaceNavigation(t, p)
	assertNoNewTabAnchors(t, p)

	// A ?ui=blocks query against the chat server still boots the chat shell:
	// the surface is chosen by --server-ui, not by the URL.
	pQuery := openLiveChatPage(t, srv, sid, "ui=blocks")
	if !pQuery.evalBool(`document.body.dataset.plane === 'chat'`) {
		t.Fatalf("?ui=blocks switched the start-time chat surface: %s", pQuery.diag())
	}
	assertNoSurfaceNavigation(t, pQuery)
	assertNoNewTabAnchors(t, pQuery)
	_ = pQuery.close()

	// Legacy shells started with --server-ui blocks/cells carry neither a
	// back-to-chat link nor a new-tab anchor.
	for _, ui := range []string{"blocks", "cells"} {
		sLeg := newTestServer(t, serverSpec{label: "surface-" + ui, extraArgs: []string{"--server-ui", ui}})
		res, err := doHTTPRequest(sLeg.baseURL, http.MethodGet, sessionPath(serverSessionID(sLeg)), nil, nil, nil, 10*time.Second)
		if err != nil || res.Status != http.StatusOK {
			t.Fatalf("GET legacy %s shell status=%d err=%v", ui, res.Status, err)
		}
		html := string(res.Body)
		if !strings.Contains(html, `data-plane="`+ui+`"`) {
			t.Fatalf("--server-ui %s page is not the %s plane", ui, ui)
		}
		for _, bad := range []string{`id="chat-return"`, "data-chat-return", "Back to Chat", `target="_blank"`} {
			if strings.Contains(html, bad) {
				t.Fatalf("legacy %s shell carries removed navigation %q", ui, bad)
			}
		}
	}

	assertNoCSPOrErrors(t, p, "after surface checks")
	assertLoopbackOnly(t, p, "after surface checks")
}

// clickAndWait clicks an element expression and waits for condExpr to hold.
func clickAndWait(t *testing.T, p *page, elemExpr, what string, timeout time.Duration, condExpr string) {
	t.Helper()
	if err := clickExpr(p, elemExpr); err != nil {
		t.Fatalf("click %s: %v", what, err)
	}
	if err := p.waitFor(what, timeout, condExpr); err != nil {
		t.Fatalf("%s: %v (diag=%s)", what, err, p.diag())
	}
}

// assertNoSurfaceNavigation checks the chat shell exposes no surface switching:
// no header strip, no composer surface link, and no anchor pointing at another
// surface.
func assertNoSurfaceNavigation(t *testing.T, p *page) {
	t.Helper()
	got := p.evalStringOrEmpty(`(function(){
  var nav = document.querySelector('#gchat-topbar nav.gchat-surface-nav');
  var consoleLink = document.getElementById('gchat-console-link');
  var anchors = document.querySelectorAll('a[href]');
  var surfaceAnchors = 0;
  for (var i = 0; i < anchors.length; i++) {
    var href = anchors[i].getAttribute('href') || '';
    if (href.indexOf('ui=') >= 0 || href.indexOf('from=') >= 0) surfaceAnchors++;
  }
  return JSON.stringify({ nav: !!nav, consoleLink: !!consoleLink, surfaceAnchors: surfaceAnchors });
})()`)
	if got == "" {
		t.Fatal("surface navigation probe failed")
	}
	var rep struct {
		Nav            bool `json:"nav"`
		ConsoleLink    bool `json:"consoleLink"`
		SurfaceAnchors int  `json:"surfaceAnchors"`
	}
	if err := json.Unmarshal([]byte(got), &rep); err != nil {
		t.Fatalf("decode surface probe: %v (%s)", err, got)
	}
	if rep.Nav {
		t.Fatal("chat header still renders nav.gchat-surface-nav")
	}
	if rep.ConsoleLink {
		t.Fatal("composer still renders #gchat-console-link")
	}
	if rep.SurfaceAnchors > 0 {
		t.Fatalf("chat shell still links to other surfaces (%d anchors)", rep.SurfaceAnchors)
	}
}

// assertNoNewTabAnchors checks no anchor in the chat shell opens a new tab.
func assertNoNewTabAnchors(t *testing.T, p *page) {
	t.Helper()
	if p.evalBool(`document.querySelectorAll('a[target]').length > 0`) {
		t.Fatalf("chat shell anchor opens a new tab: %s",
			p.evalStringOrEmpty(`(function(){ var a = document.querySelector('a[target]'); return a ? a.outerHTML : ''; })()`))
	}
}

// ---------------------------------------------------------------------------
// Fix 6 — browser CSP/console cleanliness across the new interactions.
// ---------------------------------------------------------------------------

func TestWebUIFix6CSPAndConsoleCleanAcrossNewControls(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix6-csp", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")
	assertNoCSPOrErrors(t, p, "initial chat load")

	cspThemeStep(t, p)
	cspToolsStep(t, p)
	cspReasoningStep(t, p)
	cspOrderStep(t, p)
	cspTerminalStep(t, p)

	assertLoopbackOnly(t, p, "after fix6 interactions")
}

// cspThemeStep changes the theme and asserts the report stayed clean.
func cspThemeStep(t *testing.T, p *page) {
	t.Helper()
	if err := setSelectValue(p, "#gchat-theme-select", "light"); err != nil {
		t.Fatalf("select light: %v", err)
	}
	if err := p.waitFor("light applied", 5*time.Second, `document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatal(err)
	}
	assertNoCSPOrErrors(t, p, "after theme change")
}

// cspToolsStep filters and toggles a tool, then closes the palette.
func cspToolsStep(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open tools: %v", err)
	}
	if err := p.waitFor("tools open", 10*time.Second, `!!document.getElementById('gchat-tools-list')`); err != nil {
		t.Fatal(err)
	}
	if err := p.typeInto("#gchat-tools-filter", "ba"); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("tools filtered", 5*time.Second, `document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length >= 1`); err != nil {
		t.Fatal(err)
	}
	assertNoCSPOrErrors(t, p, "after tools filter")
	if err := clickExpr(p, `document.querySelector('#gchat-tools-list li.gchat-tool-row button.gchat-switch')`); err != nil {
		t.Fatalf("toggle tool: %v", err)
	}
	if err := p.waitFor("tool toggle settled", 15*time.Second,
		`!document.querySelector('#gchat-tools-list li.gchat-tool-row[aria-busy="true"]')`); err != nil {
		t.Fatalf("tool toggle did not settle: %v", err)
	}
	assertNoCSPOrErrors(t, p, "after tools toggle")
	p.pressEscape()
	if err := p.waitFor("tools closed", 5*time.Second, `!document.querySelector('dialog[open]')`); err != nil {
		t.Fatal(err)
	}
	assertNoCSPOrErrors(t, p, "after tools close")
}

// cspReasoningStep streams reasoning, settles it, and expands the disclosure.
func cspReasoningStep(t *testing.T, p *page) {
	t.Helper()
	if err := p.typeInto("#gchat-input", "W5-REASON fix6 csp probe"); err != nil {
		t.Fatal(err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("reasoning active", 20*time.Second, `!!document.querySelector('details.gchat-reasoning-active')`); err != nil {
		t.Fatalf("no active reasoning during CSP probe: %v", err)
	}
	assertNoCSPOrErrors(t, p, "while reasoning streams")
	waitAssistantText(t, p, "REASON-REPLY-OK", 40*time.Second)
	if err := p.waitFor("reasoning settled", 20*time.Second, `!!document.querySelector('details.gchat-reasoning-settled')`); err != nil {
		t.Fatal(err)
	}
	clickAndWait(t, p, `document.querySelector('details.gchat-reasoning-settled summary')`,
		"reasoning expanded", 5*time.Second, `document.querySelector('details.gchat-reasoning-settled').open === true`)
	assertNoCSPOrErrors(t, p, "after reasoning expand")
}

// cspOrderStep runs a tool turn so the presentation reorder path executes.
func cspOrderStep(t *testing.T, p *page) {
	t.Helper()
	if err := p.typeInto("#gchat-input", "W5-ORDER fix6 order probe"); err != nil {
		t.Fatal(err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatal(err)
	}
	waitAssistantText(t, p, "ORDER-ANSWER-OK", 45*time.Second)
	order := probeOrder(p)
	if order.DOMAnswerIdx < 0 || order.DOMToolIdx < 0 || order.DOMAnswerIdx > order.DOMToolIdx {
		t.Fatalf("turn reorder did not hold during CSP probe: %+v", order)
	}
	assertNoCSPOrErrors(t, p, "after turn reorder")
}

// cspTerminalStep opens the legacy terminal (cells) plane on its own
// start-time cells server and asserts its report is clean too.
func cspTerminalStep(t *testing.T, p *page) {
	t.Helper()
	srvTerm := newTestServer(t, serverSpec{label: "fix6-csp-cells", extraArgs: []string{"--server-ui", "cells"}})
	pTerm := newBrowserPage(t, sessionURL(srvTerm.baseURL, serverSessionID(srvTerm), ""))
	if err := pTerm.waitFor("terminal loaded", 30*time.Second,
		`document.body.dataset.plane === 'cells' && document.getElementById('status') && document.getElementById('status').dataset.state === 'live'`); err != nil {
		t.Fatalf("terminal page not loaded: %v", err)
	}
	assertNoCSPOrErrors(t, pTerm, "terminal cells page")
	_ = pTerm.close()
	assertNoCSPOrErrors(t, p, "after terminal page")
}

// ---------------------------------------------------------------------------
// Fix 6 — hostile server payloads stay literal text in a real browser.
// ---------------------------------------------------------------------------

// hostilePayloads is the crafted metadata set fed through the real reducer:
// tool name/description/gate reason, item ids, turn id, Markdown and thinking.
type hostilePayloads struct {
	ToolName string
	Desc     string
	Gate     string
	ID       string
	Turn     string
	MD       string
	Thinking string
}

func newHostilePayloads() hostilePayloads {
	return hostilePayloads{
		ToolName: `<img src=x onerror="window.__xss=1">`,
		Desc:     `<svg onload="window.__xss=1">`,
		Gate:     `"><script>window.__xss=1</script>`,
		ID:       `id"><img src=x onerror="window.__xss=1">`,
		Turn:     `turn" onmouseover="window.__xss=1`,
		MD:       `Hi <img src=x onerror="window.__xss=1"> [bad](javascript:window.__xss=1)`,
		Thinking: `plan <script>window.__xss=1</script> [ok](https://ok.example/x)`,
	}
}

// injectScript builds the in-page script that pushes the hostile tools.changed
// and message.upsert ops through GoaChat.receiveEnvelope with the next expected
// sequence number, so the reducer applies them exactly like live ops.
func (h hostilePayloads) injectScript() string {
	return fmt.Sprintf(`(function(){
  var st = GoaChat.getState();
  if (!st || !st.epoch) return 'no-epoch';
  window.__xss = 0;
  var toolsOp = { op: 'tools.changed', data: { tools: [
    { name: %s, label: 'Hostile label', description: %s, enabled: true, available: true, restart_required: false },
    { name: 'gated', label: 'Gated', description: 'needs a provider', enabled: false, available: false, gate_reason: %s, restart_required: false }
  ] } };
  GoaChat.receiveEnvelope({ v: 1, t: 'chat.events', epoch: st.epoch, seq: st.lastSeq + 1, ops: [toolsOp] });
  st = GoaChat.getState();
  var msgOps = [
    { op: 'message.upsert', data: { item: {
      id: %s, kind: 'user', markdown: %s, turn_id: %s,
      created_at_ms: '<script>window.__xss=1</script>'
    } } },
    { op: 'message.upsert', data: { item: {
      id: %s, kind: 'assistant', markdown: 'hostile answer <script>window.__xss=1</script>',
      thinking: %s, turn_id: %s, streaming: false, created_at_ms: -5
    } } }
  ];
  GoaChat.receiveEnvelope({ v: 1, t: 'chat.events', epoch: st.epoch, seq: st.lastSeq + 1, ops: msgOps });
  return 'ok';
})()`,
		jsonString(h.ToolName), jsonString(h.Desc), jsonString(h.Gate),
		jsonString(h.ID), jsonString(h.MD), jsonString(h.Turn),
		jsonString(h.ID+"-a"), jsonString(h.Thinking), jsonString(h.Turn))
}

// reportScript builds the probe that reports created elements, executed
// scripts, unsafe attributes and whether each hostile value stayed literal.
func (h hostilePayloads) reportScript() string {
	return fmt.Sprintf(`(function(){
  var rep = { elements: 0, xss: window.__xss || 0, badAttrs: [], literalName: false, literalDesc: false, literalGate: false, literalMD: false, literalThink: false };
  var doc = document;
  rep.elements = doc.querySelectorAll('#gchat-stream script, #gchat-stream img, #gchat-stream svg, #gchat-tools-list script, #gchat-tools-list img, #gchat-tools-list svg').length;
  var rows = doc.querySelectorAll('#gchat-tools-list li.gchat-tool-row');
  for (var i = 0; i < rows.length; i++) {
    var n = rows[i].getAttribute('data-tool-name') || '';
    if (n === %s) {
      var code = rows[i].querySelector('code.gchat-tool-name');
      var desc = rows[i].querySelector('p.gchat-tool-desc');
      rep.literalName = !!code && code.textContent === %s;
      rep.literalDesc = !!desc && desc.textContent === %s;
    }
    if (n === 'gated') {
      var gate = rows[i].querySelector('span.gchat-tool-gate');
      rep.literalGate = !!gate && gate.textContent === %s;
    }
  }
  var lis = doc.querySelectorAll('#gchat-stream li[data-item-id]');
  for (var j = 0; j < lis.length; j++) {
    var id = lis[j].getAttribute('data-item-id');
    if (id === %s) rep.literalMD = (lis[j].textContent || '').indexOf('Hi <img src=x onerror="window.__xss=1">') >= 0;
    if (id === %s) rep.literalThink = (lis[j].textContent || '').indexOf('plan <script>window.__xss=1</script>') >= 0;
  }
  var all = doc.querySelectorAll('*');
  for (var k = 0; k < all.length; k++) {
    var el = all[k];
    for (var a = 0; a < el.attributes.length; a++) {
      var an = String(el.attributes[a].name || '').toLowerCase();
      if (an.indexOf('on') === 0 || an === 'style') rep.badAttrs.push(el.tagName + ':' + an);
      if (an === 'href' || an === 'src') {
        var v = String(el.attributes[a].value || '').replace(/[\x00-\x20]/g, '').toLowerCase();
        if (v.indexOf('javascript:') === 0 || v.indexOf('data:text/html') === 0) rep.badAttrs.push(el.tagName + ':' + an + '=' + v);
      }
    }
    if (el.getAttribute('target') === '_blank') {
      var rel = el.getAttribute('rel') || '';
      if (rel.indexOf('noopener') < 0 || rel.indexOf('noreferrer') < 0) rep.badAttrs.push(el.tagName + ':target-rel');
    }
  }
  return JSON.stringify(rep);
})()`,
		jsonString(h.ToolName), jsonString(h.ToolName), jsonString(h.Desc), jsonString(h.Gate),
		jsonString(h.ID), jsonString(h.ID+"-a"))
}

// assertHostileReport decodes and asserts the hostile-payload probe result.
func assertHostileReport(t *testing.T, p *page, report string) {
	t.Helper()
	if report == "" {
		t.Fatalf("hostile probe failed (diag=%s)", p.diag())
	}
	var hr struct {
		Elements     int      `json:"elements"`
		XSS          int      `json:"xss"`
		BadAttrs     []string `json:"badAttrs"`
		LiteralName  bool     `json:"literalName"`
		LiteralDesc  bool     `json:"literalDesc"`
		LiteralGate  bool     `json:"literalGate"`
		LiteralMD    bool     `json:"literalMD"`
		LiteralThink bool     `json:"literalThink"`
	}
	if err := jsonUnmarshalString(report, &hr); err != nil {
		t.Fatalf("decode hostile probe: %v (%s)", err, report)
	}
	if hr.Elements != 0 {
		t.Fatalf("hostile payloads created %d element(s): %s", hr.Elements, report)
	}
	if hr.XSS != 0 {
		t.Fatalf("hostile payload executed script (window.__xss=%d)", hr.XSS)
	}
	if len(hr.BadAttrs) > 0 {
		t.Fatalf("policy-blocked or unsafe attributes present: %v", hr.BadAttrs)
	}
	for _, literal := range []struct {
		name string
		ok   bool
	}{
		{"tool name", hr.LiteralName}, {"description", hr.LiteralDesc}, {"gate reason", hr.LiteralGate},
		{"markdown", hr.LiteralMD}, {"thinking", hr.LiteralThink},
	} {
		if !literal.ok {
			t.Fatalf("hostile %s not literal text: %s", literal.name, report)
		}
	}
}

func TestWebUIFix6HostilePayloadsStayLiteralInBrowser(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix6-hostile", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	hp := newHostilePayloads()
	if got := p.evalStringOrEmpty(hp.injectScript()); got != "ok" {
		t.Fatalf("hostile injection failed: %s (diag=%s)", got, p.diag())
	}

	// Tools palette renders every hostile field as literal text.
	if err := clickExpr(p, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open tools: %v", err)
	}
	if err := p.waitFor("hostile tool row rendered", 10*time.Second,
		`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === 2`); err != nil {
		t.Fatalf("hostile tool rows not rendered: %v", err)
	}
	assertHostileReport(t, p, p.evalStringOrEmpty(hp.reportScript()))

	// Invalid numeric timestamps must not render a <time> element.
	if p.evalBool(`document.querySelectorAll('#gchat-stream time').length > 0`) {
		t.Fatal("invalid timestamps rendered a <time> element")
	}
	// No network requests were triggered by hostile metadata.
	assertNoCSPOrErrors(t, p, "after hostile payloads")
	assertLoopbackOnly(t, p, "after hostile payloads")
}

// ---------------------------------------------------------------------------
// Long Markdown + mobile layout screenshots.
// ---------------------------------------------------------------------------

func TestWebUIFixLongMarkdownAndMobileLayout(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix-md-mobile", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	if err := p.setViewport(1280, 900, false); err != nil {
		t.Fatalf("setViewport desktop: %v", err)
	}
	sendPromptAndWaitText(t, p, "W5-MD-XSS long markdown layout probe", "STREAM-DONE-MARKER", 45*time.Second)
	if err := p.waitFor("markdown stream rendered", 10*time.Second,
		`document.querySelectorAll('#gchat-stream .gchat-code-block').length >= 2 && !!document.querySelector('#gchat-stream .gchat-md h2')`); err != nil {
		t.Fatalf("long markdown did not render: %v", err)
	}
	assertNoCSPOrErrors(t, p, "after long markdown")
	assertLoopbackOnly(t, p, "after long markdown")
	captureShot(t, p, "long-markdown")

	// Mobile: 390x844 phone viewport. The topbar wraps instead of overflowing.
	if err := p.setViewport(390, 844, true); err != nil {
		t.Fatalf("setViewport mobile: %v", err)
	}
	if err := p.waitFor("mobile layout applied", 10*time.Second,
		`window.innerWidth <= 420 && document.querySelectorAll('#gchat-topbar select').length === 0 && !!document.getElementById('gchat-status-bar') && !!document.getElementById('gchat-config-btn')`); err != nil {
		t.Fatalf("mobile viewport did not apply: %v", err)
	}
	assertMobileTopbarLayout(t, p)
	captureShot(t, p, "mobile-chat")

	assertMobileToolsDialog(t, p)
	assertNoCSPOrErrors(t, p, "after mobile layout")
}

// mobileLayoutReport is the in-page measurement of the narrow-width topbar.
type mobileLayoutReport struct {
	DocScrollW float64 `json:"docScrollW"`
	WinW       float64 `json:"winW"`
	BarW       float64 `json:"barW"`
	BarRight   float64 `json:"barRight"`
	Ctrls      int     `json:"ctrls"`
	CtrlsFit   bool    `json:"ctrlsFit"`
}

// assertMobileTopbarLayout asserts the header neither overflows the viewport nor
// clips its controls at phone width.
func assertMobileTopbarLayout(t *testing.T, p *page) {
	t.Helper()
	overflow := p.evalStringOrEmpty(`(function(){
  var bar = document.getElementById('gchat-topbar');
  var br = bar.getBoundingClientRect();
  var ctrls = bar.querySelectorAll('select, button, input');
  var ctrlsFit = ctrls.length > 0;
  for (var i = 0; i < ctrls.length; i++) {
    var r = ctrls[i].getBoundingClientRect();
    if (r.width > 0 && (r.left < -1 || r.right > window.innerWidth + 1)) ctrlsFit = false;
  }
  return JSON.stringify({
    docScrollW: document.documentElement.scrollWidth,
    winW: window.innerWidth,
    barW: Math.round(br.width),
    barRight: Math.round(br.right),
    ctrls: ctrls.length,
    ctrlsFit: ctrlsFit
  });
})()`)
	if overflow == "" {
		t.Fatal("mobile overflow probe failed")
	}
	var mo mobileLayoutReport
	if err := jsonUnmarshalString(overflow, &mo); err != nil {
		t.Fatalf("decode mobile probe: %v (%s)", err, overflow)
	}
	if mo.DocScrollW > mo.WinW+1 {
		t.Fatalf("mobile layout overflows horizontally: scrollWidth=%v innerWidth=%v", mo.DocScrollW, mo.WinW)
	}
	if mo.BarRight > mo.WinW+1 {
		t.Fatalf("topbar escapes the viewport at mobile width: %s", overflow)
	}
	if mo.Ctrls == 0 || !mo.CtrlsFit {
		t.Fatalf("topbar controls clipped at mobile width: %s", overflow)
	}
}

// assertMobileToolsDialog asserts the Tools palette fits the phone viewport.
func assertMobileToolsDialog(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open tools on mobile: %v", err)
	}
	if err := p.waitFor("tools open on mobile", 10*time.Second, `!!document.getElementById('gchat-tools-list')`); err != nil {
		t.Fatal(err)
	}
	fits := p.evalBool(`(function(){
  var d = document.querySelector('dialog[open]');
  if (!d) return false;
  var r = d.getBoundingClientRect();
  return r.left >= -1 && r.right <= window.innerWidth + 1;
})()`)
	if !fits {
		t.Fatalf("tools dialog does not fit mobile viewport: %s", p.evalStringOrEmpty(`(function(){ var d = document.querySelector('dialog[open]'); var r = d.getBoundingClientRect(); return JSON.stringify({ l: r.left, r: r.right, w: window.innerWidth }); })()`))
	}
	captureShot(t, p, "mobile-tools")
	p.pressEscape()
	_ = p.waitFor("tools closed on mobile", 5*time.Second, `!document.querySelector('dialog[open]')`)
}

// jsonUnmarshalString decodes a JSON string produced by an in-page probe.
func jsonUnmarshalString(s string, out any) error {
	return json.Unmarshal([]byte(s), out)
}
