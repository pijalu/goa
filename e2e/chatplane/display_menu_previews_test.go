//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"testing"
	"time"
)

func TestDisplayMenuScopesPreviewsAndTickerInBrowser(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "display-menu-previews", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, serverSessionID(srv), "")

	injectDisplayPreviewFixture(t, p)
	assertDisplayMenuScopesInBrowser(t, p)
	assertDisplayPreviewCSSAndContent(t, p)
	assertDisplayTickerLifecycleInBrowser(t, p)
	assertDisplayMenuDismissalInBrowser(t, p)
	assertNoCSPOrErrors(t, p, "after display menu, preview and ticker interactions")
}

func injectDisplayPreviewFixture(t *testing.T, p *page) {
	t.Helper()
	res := p.evalStringOrEmpty(`(function(){
  var st = GoaChat.getState();
  if (!st || !st.epoch) return 'no-epoch';
  var longThink = 'Streamed thought chunk abcdefghijklmno '.repeat(30);
  var longCmd = 'echo segment-0123456789abcdef && '.repeat(20) + 'echo done';
  var items = [
    { id: 'dm-bash', kind: 'tool', tool: { name: 'bash', status: 'ok', args: JSON.stringify({command: 'ls -la /tmp && echo hello-from-preview'}), output: 'files' } },
    { id: 'dm-edit', kind: 'tool', tool: { name: 'edit', status: 'ok', args: JSON.stringify({path: 'internal/webui/assets/chat-ui.js'}), diff: [{kind:'add',text:'a'},{kind:'del',text:'b'},{kind:'del',text:'c'}] } },
    { id: 'dm-th', kind: 'thinking', thinking: 'Settled browser thought preview opening sentence for verification', turn_id: 'dm-turn-settled' },
    { id: 'dm-live-th', kind: 'thinking', thinking: longThink, streaming: true, turn_id: 'dm-turn-live' },
    { id: 'dm-live-th-2', kind: 'thinking', thinking: 'Merged second live thought segment tail marker', streaming: true, turn_id: 'dm-turn-live' },
    { id: 'dm-live-tool', kind: 'tool', tool: { name: 'bash', status: 'running', args: JSON.stringify({command: longCmd}), output: '' } }
  ];
  var ops = items.map(function(it){ return { op: 'message.upsert', data: { item: it } }; });
  GoaChat.receiveEnvelope({ v: 1, t: 'chat.events', epoch: st.epoch, seq: st.lastSeq + 1, ops: ops });
  return 'ok';
})()`)
	if res != "ok" {
		t.Fatalf("inject display preview fixture failed: %q (%s)", res, p.diag())
	}
	if err := p.waitFor("fixture disclosures rendered", 5*time.Second,
		`!!document.querySelector('li[data-item-id="dm-live-tool"] details.gchat-tool') && !!document.querySelector('li[data-item-id="dm-live-th"] details.gchat-thinking')`); err != nil {
		t.Fatalf("fixture not rendered: %v", err)
	}
	// dm-live-th and dm-live-th-2 share turn_id 'dm-turn-live' so they render as
	// ONE merged thinking card under dm-live-th (Goal 3 controls exercise merged cards).
	if !p.evalBool(`(function(){
			if (document.querySelector('li[data-item-id="dm-live-th-2"]')) return false;
			var li = document.querySelector('li[data-item-id="dm-live-th"]');
			var ds = li ? li.querySelectorAll('details.gchat-thinking') : [];
			var pre = ds.length === 1 ? ds[0].querySelector('pre') : null;
			return !!(pre && pre.textContent.indexOf('Streamed thought chunk') !== -1 && pre.textContent.indexOf('Merged second live thought segment tail marker') !== -1);
	})()`) {
		t.Fatalf("live thinking segments did not merge into one card with both segments: %s", p.diag())
	}
}

func assertDisplayMenuScopesInBrowser(t *testing.T, p *page) {
	t.Helper()
	if !p.evalBool(`(function(){
  var bar = document.getElementById('gchat-topbar');
  var main = document.querySelector('.gchat-main');
  var b = document.getElementById('gchat-display-menu-btn');
  var m = document.getElementById('gchat-display-menu');
  return !!(b && bar.contains(b) && m && !bar.contains(m) && m.parentNode === main && m.hidden &&
    b.getAttribute('aria-haspopup') === 'true' && b.getAttribute('aria-controls') === 'gchat-display-menu' &&
    bar.querySelectorAll('select').length === 0);
})()`) {
		t.Fatalf("display menu DOM contract violated: %s", p.diag())
	}
	if err := clickExpr(p, `document.getElementById('gchat-display-menu-btn')`); err != nil {
		t.Fatalf("click display menu button: %v", err)
	}
	if !p.evalBool(`(function(){
  var m = document.getElementById('gchat-display-menu');
  return !m.hidden && m.getBoundingClientRect().width > 0 &&
    document.getElementById('gchat-display-menu-btn').getAttribute('aria-expanded') === 'true' &&
    !!document.getElementById('gchat-disclosure-toggle').querySelector('svg');
})()`) {
		t.Fatal("display menu did not open visibly with disclosure toggle inside")
	}
	if err := setSelectValueRaw(p, "#gchat-thinking-state-select", "expanded"); err != nil {
		t.Fatalf("expand thinking select: %v", err)
	}
	if err := setSelectValueRaw(p, "#gchat-tool-state-select", "collapsed"); err != nil {
		t.Fatalf("collapse tool select: %v", err)
	}
	if !p.evalBool(`(function(){
  window.__dispLiRefs = Array.prototype.slice.call(document.querySelectorAll('#gchat-stream li'));
  return Array.prototype.every.call(document.querySelectorAll('details.gchat-tool'), function(d){ return !d.open; }) &&
    Array.prototype.every.call(document.querySelectorAll('details.gchat-thinking'), function(d){ return d.open; });
})()`) {
		t.Fatal("tool collapse scope must collapse tools while leaving expanded thinking open")
	}
	if err := setSelectValueRaw(p, "#gchat-thinking-state-select", "collapsed"); err != nil {
		t.Fatalf("collapse thinking select: %v", err)
	}
	if !p.evalBool(`(function(){
  var now = Array.prototype.slice.call(document.querySelectorAll('#gchat-stream li'));
  var same = now.length === window.__dispLiRefs.length && now.every(function(n, i){ return n === window.__dispLiRefs[i]; });
  return same && Array.prototype.every.call(document.querySelectorAll('details.gchat-thinking'), function(d){ return !d.open; });
})()`) {
		t.Fatal("thinking collapse scope must collapse thinking in place without replacing <li> nodes")
	}
	captureShot(t, p, "display-menu-collapsed-previews")
}

func assertDisplayPreviewCSSAndContent(t *testing.T, p *page) {
	t.Helper()
	report := p.evalStringOrEmpty(`(function(){
  function prevOf(id) {
    var li = document.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    var d = li && li.querySelector('details');
    var pr = d && d.querySelector('summary .gchat-preview');
    if (!d || !pr) return null;
    return { open: d.open, disp: getComputedStyle(pr).display, w: pr.getBoundingClientRect().width, text: pr.textContent };
  }
  var bash = prevOf('dm-bash'), edit = prevOf('dm-edit'), th = prevOf('dm-th');
  if (!bash || !edit || !th) return 'missing preview nodes';
  if (bash.open || bash.disp === 'none' || bash.w <= 0 || bash.text.indexOf('ls -la /tmp') !== 0) return 'bash preview bad: ' + JSON.stringify(bash);
  if (edit.text.indexOf('chat-ui.js') === -1 || edit.text.indexOf('+1/-2') === -1) return 'edit preview bad: ' + JSON.stringify(edit);
  if (th.open || th.disp === 'none' || th.w <= 0 || th.text.indexOf('Settled browser thought preview') !== 0) return 'thinking preview bad: ' + JSON.stringify(th);
  GoaChat.ui.setDisclosureScopeOpen('thinking', true);
  var thOpen = prevOf('dm-th');
  GoaChat.ui.setDisclosureScopeOpen('thinking', false);
  if (thOpen.disp !== 'none') return 'expanded details must hide .gchat-preview via CSS, got ' + JSON.stringify(thOpen);
  return 'ok';
})()`)
	if report != "ok" {
		t.Fatalf("preview CSS/content assertion failed: %s", report)
	}
}

func assertDisplayTickerLifecycleInBrowser(t *testing.T, p *page) {
	t.Helper()
	p.evalStringOrEmpty(`(function(){
  var s = document.querySelector('li[data-item-id="dm-live-th"] summary .gchat-preview');
  var c = document.querySelector('li[data-item-id="dm-live-tool"] summary .gchat-preview');
  window.__tickStart = s ? s.textContent : '';
  window.__tickToolStart = c ? c.textContent : '';
  return 'ok';
})()`)
	if err := p.waitFor("collapsed streaming thinking preview ticks", 5*time.Second,
		`(function(){ var s = document.querySelector('li[data-item-id="dm-live-th"] summary .gchat-preview'); return !!s && s.textContent !== window.__tickStart; })()`); err != nil {
		t.Fatalf("thinking preview did not tick: %v (%s)", err, p.diag())
	}
	if err := p.waitFor("collapsed streaming tool preview ticks", 5*time.Second,
		`(function(){ var s = document.querySelector('li[data-item-id="dm-live-tool"] summary .gchat-preview'); return !!s && s.textContent !== window.__tickToolStart; })()`); err != nil {
		t.Fatalf("tool preview did not tick: %v (%s)", err, p.diag())
	}
	if err := clickExpr(p, `document.querySelector('li[data-item-id="dm-live-th"] summary')`); err != nil {
		t.Fatalf("click live thinking summary to expand: %v", err)
	}
	if err := p.waitFor("thinking expanded", 5*time.Second,
		`document.querySelector('li[data-item-id="dm-live-th"] details').open === true`); err != nil {
		t.Fatal(err)
	}
	p.evalStringOrEmpty(`window.__expandedTickStop = document.querySelector('li[data-item-id="dm-live-th"] summary .gchat-preview').textContent`)
	time.Sleep(600 * time.Millisecond)
	if !p.evalBool(`(function(){
  var s = document.querySelector('li[data-item-id="dm-live-th"] summary .gchat-preview');
  return getComputedStyle(s).display === 'none' && s.textContent === window.__expandedTickStop;
})()`) {
		t.Fatal("expanded thinking preview must hide via CSS and stop ticking")
	}
}

func assertDisplayMenuDismissalInBrowser(t *testing.T, p *page) {
	t.Helper()
	p.evalStringOrEmpty(`(function(){ var m = document.getElementById('gchat-display-menu'); if (m.hidden) document.getElementById('gchat-display-menu-btn').click(); document.getElementById('gchat-tool-state-select').focus(); return 'ok'; })()`)
	p.pressEscape()
	if err := p.waitFor("display menu closed by Escape", 5*time.Second,
		`document.getElementById('gchat-display-menu').hidden === true && document.getElementById('gchat-display-menu-btn').getAttribute('aria-expanded') === 'false'`); err != nil {
		t.Fatalf("Escape did not close display menu: %v", err)
	}
	if err := clickExpr(p, `document.getElementById('gchat-display-menu-btn')`); err != nil {
		t.Fatalf("reopen display menu: %v", err)
	}
	if err := clickExpr(p, `document.getElementById('gchat-input')`); err != nil {
		t.Fatalf("outside click: %v", err)
	}
	if !p.evalBool(`document.getElementById('gchat-display-menu').hidden === true`) {
		t.Fatal("outside real-mouse click did not close display menu")
	}
}
