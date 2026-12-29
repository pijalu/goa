//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"strconv"
	"testing"
	"time"
)

// TestModalContentChangesKeepChatScrollAndChromeDOM proves in real headless
// Chromium that once a modal is open, navigating /config selector pages, closing
// modals and handling tool.set acks render only modals (zero full G.ui.render and
// zero outside DOM rebuild or scroll movement), while a real mouse Tools switch
// toggle updates the switch and badge in place (preserving switch node identity
// and focus) even when the server also appends a non-modal status message to the
// chat stream behind the modal.
func TestModalContentChangesKeepChatScrollAndChromeDOM(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "modal-in-place", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")
	p.bringToFront()

	seedScrollableChatForModalTest(t, p)
	if err := p.typeInto("#gchat-input", "draft preserved across modal pages"); err != nil {
		t.Fatalf("type composer draft: %v", err)
	}
	openSettingsRootModal(t, p)
	saveModalOutsideRefsAndStartRenderLog(t, p)

	navigateConfigSubpage(t, p)
	assertModalOutsideRefsUnchanged(t, p, "after /config page navigation", true)
	shotConfig := captureShot(t, p, "modal-config-subpage-scrolled-up")
	t.Logf("config modal while chat scrolled up screenshot: %s", shotConfig)

	closeAllDialogsViaEscape(t, p)
	assertModalOutsideRefsUnchanged(t, p, "after closing config modal via Escape", true)

	openToolsPalette(t, p)
	assertModalOutsideRefsUnchanged(t, p, "after opening Tools palette", true)

	assertSynchronousToolSetAckModalOnly(t, p)
	assertModalOutsideRefsUnchanged(t, p, "after synchronous tool.set ack", true)

	toggleToolsSwitchWithRealMouse(t, p)
	assertModalOutsideRefsUnchanged(t, p, "after real-mouse Tools switch toggle", false)

	assertNoCSPOrErrors(t, p, "after modal-only updates")
}

func seedScrollableChatForModalTest(t *testing.T, p *page) {
	t.Helper()
	for i := 0; i < 6; i++ {
		sendPromptAndWaitText(t, p, "modal scroll filler message "+strconv.Itoa(i), "DEFAULT-MOCK-OK", 20*time.Second)
	}
	if err := p.setViewport(900, 420, false); err != nil {
		t.Fatalf("setViewport: %v", err)
	}
	if err := p.waitFor("chat scroller overflows", 5*time.Second,
		`(function(){ var s = document.getElementById('gchat-scroll'); return s && s.scrollHeight - s.clientHeight > 200; })()`); err != nil {
		t.Fatalf("chat scroller did not overflow: %v\ndiag=%s", err, p.diag())
	}
	if _, err := p.eval(`(function(){ var s = document.getElementById('gchat-scroll'); s.scrollTop = 30; return s.scrollTop; })()`); err != nil {
		t.Fatalf("scroll chat up: %v", err)
	}
	if err := p.waitFor("reader scrolled up away from bottom", 5*time.Second,
		`(function(){ var s = document.getElementById('gchat-scroll'); return GoaChat.ui.isStickToBottom() === false && s.scrollTop > 0 && s.scrollTop < s.scrollHeight - s.clientHeight - 80; })()`); err != nil {
		t.Fatalf("reader scroll-up state not reached: %v", err)
	}
}

const modalSessionIdleExpr = `(function(){
  var st = GoaChat.getState() || {};
  var s = st.status || {};
  return !s.busy && !s.command_busy && !s.commandBusy;
})()`

func openSettingsRootModal(t *testing.T, p *page) {
	t.Helper()
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("open cog menu: %v", err)
	}
	if err := clickExpr(p, `document.getElementById('gchat-config-open-cmd')`); err != nil {
		t.Fatalf("click /config item: %v", err)
	}
	if err := p.waitFor("Settings root selector open and idle", 15*time.Second,
		`(function(){
  var t = document.querySelector('dialog[open] .gchat-modal-title');
  if (!t || t.textContent !== 'Settings:') return false;
  if (!document.querySelector('dialog[open] .gchat-option-main[data-option-value="profile"]')) return false;
  return `+modalSessionIdleExpr+`;
})()`); err != nil {
		t.Fatalf("Settings root modal did not open and settle: %v\ndiag=%s", err, p.diag())
	}
	if p.evalBool(`GoaChat.ui.isStickToBottom() !== false`) {
		t.Fatalf("precondition: chat must not be in stick-to-bottom mode after opening /config")
	}
}

func saveModalOutsideRefsAndStartRenderLog(t *testing.T, p *page) {
	t.Helper()
	expr := `(function(){
  var G = window.GoaChat;
  var sc = document.getElementById('gchat-scroll');
  window.__modalFullRenderCount = 0;
  var origRender = G.ui.render;
  G.ui.render = function (c) {
    window.__modalFullRenderCount++;
    return origRender.apply(G.ui, arguments);
  };
  window.__modalSaved = {
    scrollTop: sc.scrollTop,
    streamOl: document.getElementById('gchat-stream'),
    streamLis: Array.prototype.slice.call(document.getElementById('gchat-stream').children),
    sessionLis: Array.prototype.slice.call(document.querySelectorAll('#gchat-session-list > li')),
    topKids: Array.prototype.slice.call(document.getElementById('gchat-topbar').childNodes),
    input: document.getElementById('gchat-input'),
    toolsListScrollTop: 0
  };
  return window.__modalSaved.streamLis.length > 0 && sc.scrollTop > 0;
})()`
	if !p.evalBool(expr) {
		t.Fatalf("failed to snapshot outside DOM refs while scrolled up")
	}
}

// assertModalOutsideRefsUnchanged checks that the conversation DOM, session rows
// (when requireModalOnly is true), topbar, composer draft, scroller position and
// stick-to-bottom mode were not touched by modal operations. Full renders may
// only occur when requireModalOnly is false and the server concurrently emitted
// a non-modal stream item.
func assertModalOutsideRefsUnchanged(t *testing.T, p *page, stage string, requireModalOnly bool) {
	t.Helper()
	time.Sleep(300 * time.Millisecond)
	expr := `(function(){
  var s = window.__modalSaved;
  if (!s) return 'no snapshot';
  if (` + strconv.FormatBool(requireModalOnly) + ` && window.__modalFullRenderCount !== 0) {
    return 'full G.ui.render ran ' + window.__modalFullRenderCount + ' time(s) during a modal-only phase';
  }
  var sc = document.getElementById('gchat-scroll');
  if (document.getElementById('gchat-stream') !== s.streamOl) return 'stream ol replaced';
  var lis = document.getElementById('gchat-stream').children;
  if (lis.length < s.streamLis.length) return 'stream li count shrank: ' + lis.length + ' < ' + s.streamLis.length;
  if (` + strconv.FormatBool(requireModalOnly) + ` && lis.length !== s.streamLis.length) return 'stream li count changed';
  for (var i = 0; i < s.streamLis.length; i++) {
    if (lis[i] !== s.streamLis[i]) return 'stream li node ' + i + ' rebuilt or moved';
  }
  var ses = document.querySelectorAll('#gchat-session-list > li');
  if (ses.length !== s.sessionLis.length) return 'session row count changed';
  if (` + strconv.FormatBool(requireModalOnly) + `) {
    for (var j = 0; j < s.sessionLis.length; j++) {
      if (ses[j] !== s.sessionLis[j]) return 'session row node ' + j + ' rebuilt';
    }
    var tk = document.getElementById('gchat-topbar').childNodes;
    if (tk.length !== s.topKids.length) return 'topbar child count changed';
    for (var k = 0; k < s.topKids.length; k++) {
      if (tk[k] !== s.topKids[k]) return 'topbar child ' + k + ' replaced';
    }
  }
  if (document.getElementById('gchat-input') !== s.input) return 'composer input node replaced';
  if (s.input.value !== 'draft preserved across modal pages') return 'composer draft changed to ' + JSON.stringify(s.input.value);
  if (Math.abs(sc.scrollTop - s.scrollTop) > 1) return 'chat scrollTop changed from ' + s.scrollTop + ' to ' + sc.scrollTop;
  if (GoaChat.ui.isStickToBottom()) return 'stick-to-bottom re-armed during modal update';
  return '';
})()`
	msg := p.evalStringOrEmpty(expr)
	if msg != "" {
		t.Fatalf("%s: %s\ndiag=%s", stage, msg, p.diag())
	}
}

func navigateConfigSubpage(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.querySelector('dialog[open] .gchat-option-main[data-option-value="profile"]')`); err != nil {
		t.Fatalf("click profile option: %v", err)
	}
	wantExpr := `(function(){
  var t = document.querySelector('dialog[open] .gchat-modal-title');
  var opts = document.querySelectorAll('dialog[open] .gchat-option-main');
  return !!t && t.textContent !== 'Settings:' && opts.length > 0 && ` + modalSessionIdleExpr + `;
})()`
	if err := p.waitFor("config sub-page title/options updated", 10*time.Second, wantExpr); err != nil {
		t.Fatalf("config sub-page did not render: %v\ndiag=%s", err, p.diag())
	}
}

func closeAllDialogsViaEscape(t *testing.T, p *page) {
	t.Helper()
	for i := 0; i < 6; i++ {
		if !p.evalBool(`!!document.querySelector('dialog[open]')`) {
			return
		}
		if err := p.pressEscape(); err != nil {
			t.Fatalf("press Escape: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if p.evalBool(`!!document.querySelector('dialog[open]')`) {
		t.Fatalf("dialogs did not close after Escape presses: %s", p.diag())
	}
}

func openToolsPalette(t *testing.T, p *page) {
	t.Helper()
	if err := clickExpr(p, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open Tools palette: %v", err)
	}
	if err := p.waitFor("Tools palette open", 5*time.Second, `!!document.getElementById('gchat-tools-list') && !!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("Tools palette did not open: %v", err)
	}
}

func assertSynchronousToolSetAckModalOnly(t *testing.T, p *page) {
	t.Helper()
	okExpr := `(function(){
  var G = window.GoaChat;
  var before = window.__modalFullRenderCount;
  var s = window.__modalSaved;
  var list = document.getElementById('gchat-tools-list');
  var st0 = list.scrollTop;
  var sw0 = list.querySelector('li.gchat-tool-row button.gchat-switch');
  if (sw0) sw0.focus();
  var aid = G.sendAction('tool.set', { name: '` + toolsToggleName + `', enabled: true });
  if (!aid) return false;
  G.receiveEnvelope({ v: 1, t: 'chat.ack', id: aid, data: { ok: true, result: { name: '` + toolsToggleName + `' } } });
  return window.__modalFullRenderCount === before && list.scrollTop === st0 &&
    sw0 && document.activeElement === sw0 && s.scrollTop === document.getElementById('gchat-scroll').scrollTop;
})()`
	if !p.evalBool(okExpr) {
		t.Fatalf("synchronous tool.set ack must render modals only and preserve focus/scroll: %s", p.diag())
	}
}

func toggleToolsSwitchWithRealMouse(t *testing.T, p *page) {
	t.Helper()
	switchSel := `document.querySelector('#gchat-tools-list li.gchat-tool-row[data-tool-name="` + toolsToggleName + `"] button.gchat-switch')`
	if err := p.waitFor("Tools switch visible", 5*time.Second, `!!`+switchSel); err != nil {
		t.Fatalf("Tools switch missing: %v", err)
	}
	p.evalBool(`(function(){
  var sw = ` + switchSel + `;
  var list = document.getElementById('gchat-tools-list');
  sw.focus();
  window.__savedSwitch = sw;
  window.__savedRow = sw.closest('li');
  window.__savedToolsScrollTop = list.scrollTop;
  return true;
})()`)
	if err := clickExpr(p, switchSel); err != nil {
		t.Fatalf("click Tools switch: %v", err)
	}
	if err := p.waitFor("tool switch toggled off authoritatively", 15*time.Second,
		`(function(){
  var sw = `+switchSel+`;
  return sw && sw.getAttribute('aria-checked') === 'false' && !sw.closest('li').getAttribute('aria-busy');
})()`); err != nil {
		t.Fatalf("tool toggle did not converge: %v\ndiag=%s", err, p.diag())
	}
	sameExpr := `(function(){
  var sw = ` + switchSel + `;
  var list = document.getElementById('gchat-tools-list');
  return sw === window.__savedSwitch && sw.closest('li') === window.__savedRow &&
    document.activeElement === sw && list.scrollTop === window.__savedToolsScrollTop;
})()`
	if !p.evalBool(sameExpr) {
		t.Fatalf("Tools switch/li identity, focus or list scrollTop lost during toggle: %s", p.diag())
	}
}
