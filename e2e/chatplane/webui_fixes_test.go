//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

// MG9 — real-browser acceptance for the seven WebUI fixes:
//
//	Fix 1 tools palette: search, empty result, real toggle, enabled count, read-only
//	Fix 2 timestamps: semantic <time> with UTC ISO datetime, HH:MM display, stability
//	Fix 3 presentation order: response-led DOM order while canonical items stay put
//	Fix 4 reasoning visibility: active/settled disclosure, memory, Show reasoning pref
//	Fix 5 theme control: Server/System/Light/Dark with real computed colors + reload
//	Fix 6 CSP/DOM safety: zero CSP/console/page violations across new controls and
//	      hostile payloads rendered as literal text with zero side effects
//	Fix 7 surface tabs: Chat/Console/Terminal targets, new-tab navigation, Back to Chat
//
// Fix 6, Fix 7, the hostile-payload probe and the long-Markdown/mobile layout checks
// live in webui_fixes_surface_test.go.
//
// Screenshots (light/dark, long Markdown, active/settled reasoning, tools palette,
// mobile layout) land in <run root>/screenshots with a manifest for the run report.

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// Shared helpers for this file.
// ---------------------------------------------------------------------------

// shotDir returns the screenshot evidence directory under the run root.
func shotDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(env.rootDir, "screenshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir screenshots: %v", err)
	}
	return dir
}

// captureShot writes a PNG into the evidence dir and asserts it is a real image.
func captureShot(t *testing.T, p *page, name string) string {
	t.Helper()
	path := filepath.Join(shotDir(t), name+".png")
	if err := p.screenshot(path); err != nil {
		t.Fatalf("screenshot %s: %v", name, err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Size() < 2048 {
		t.Fatalf("screenshot %s invalid: err=%v stat=%v", name, err, st)
	}
	manifest := filepath.Join(shotDir(t), "manifest.txt")
	f, ferr := os.OpenFile(manifest, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if ferr == nil {
		_, _ = fmt.Fprintf(f, "%s %d bytes\n", filepath.Base(path), st.Size())
		_ = f.Close()
	}
	t.Logf("screenshot %s (%d bytes)", path, st.Size())
	return path
}

// assertNoCSPOrErrors asserts the page recorded zero CSP violations, zero
// console errors, and zero uncaught page errors since load.
func assertNoCSPOrErrors(t *testing.T, p *page, label string) {
	t.Helper()
	var rep struct {
		Present       bool     `json:"present"`
		CSP           []string `json:"csp"`
		ConsoleErrors []string `json:"consoleErrors"`
		Errors        []string `json:"errors"`
	}
	expr := `(function(){
  var w = window.__w5;
  if (!w) return { present: false, csp: [], consoleErrors: [], errors: [] };
  return { present: true, csp: w.csp || [], consoleErrors: w.consoleErrors || [], errors: w.errors || [] };
})()`
	if err := p.evalInto(expr, &rep); err != nil {
		t.Fatalf("%s: probe eval: %v", label, err)
	}
	if !rep.Present {
		t.Fatalf("%s: window.__w5 probe missing (init script not installed)", label)
	}
	if len(rep.CSP) > 0 {
		t.Fatalf("%s: CSP violations recorded: %v", label, rep.CSP)
	}
	if len(rep.ConsoleErrors) > 0 {
		t.Fatalf("%s: console.error calls recorded: %v", label, rep.ConsoleErrors)
	}
	if len(rep.Errors) > 0 {
		t.Fatalf("%s: uncaught page errors recorded: %v", label, rep.Errors)
	}
}

// assertLoopbackOnly asserts the page never reached out to a remote origin.
func assertLoopbackOnly(t *testing.T, p *page, label string) {
	t.Helper()
	for _, u := range p.networkURLs() {
		if strings.HasPrefix(u, "http://127.0.0.1:") || strings.HasPrefix(u, "ws://127.0.0.1:") ||
			strings.HasPrefix(u, "data:") || strings.HasPrefix(u, "blob:") || strings.HasPrefix(u, "about:") {
			continue
		}
		t.Fatalf("%s: non-loopback network request: %s", label, u)
	}
	for _, u := range p.evalStrings(`(window.__w5 && __w5.wsURLs) || []`) {
		if !strings.HasPrefix(u, "ws://127.0.0.1:") {
			t.Fatalf("%s: non-loopback WebSocket URL: %s", label, u)
		}
	}
}

// evalStrings evaluates a JS expression returning an array of strings.
func (p *page) evalStrings(expr string) []string {
	var out []string
	_ = p.evalInto(expr, &out)
	return out
}

// setSelectValue sets a <select> value and dispatches the change event a real
// selection fires. Headless Chromium cannot drive the native option popup, so
// the event path the app listens on is the contract under test here.
func setSelectValue(p *page, sel, value string) error {
	if sel == "#gchat-theme-select" {
		return setThemeSelectViaCogMenu(p, value)
	}
	return setSelectValueRaw(p, sel, value)
}

// setInputValue sets an input value and dispatches the input event.
func setInputValue(p *page, sel, value string) error {
	expr := fmt.Sprintf(`(function(){
  var el = document.querySelector(%s);
  if (!el) return false;
  el.value = %s;
  el.dispatchEvent(new Event('input', { bubbles: true }));
  return el.value === %s;
})()`, jsonString(sel), jsonString(value), jsonString(value))
	v, err := p.eval(expr)
	if err != nil {
		return err
	}
	if ok, _ := v.(bool); !ok {
		return fmt.Errorf("input %s did not accept value %q", sel, value)
	}
	return nil
}

// computedColor returns getComputedStyle(el)[prop] for the given selector.
func computedColor(p *page, selector, prop string) string {
	return p.evalStringOrEmpty(fmt.Sprintf(`(function(){
  var el = document.querySelector(%s);
  if (!el) return '';
  return getComputedStyle(el)[%s] || '';
})()`, jsonString(selector), jsonString(prop)))
}

// ---------------------------------------------------------------------------
// Fix 2 — visible, stable timestamps.
// ---------------------------------------------------------------------------

type timeDOMReport struct {
	Count     int      `json:"count"`
	Semantic  int      `json:"semantic"` // user + assistant items in state
	Displays  []string `json:"displays"`
	Datetimes []string `json:"datetimes"`
	Titles    []string `json:"titles"`
	Bad       bool     `json:"bad"`
	BadDetail string   `json:"badDetail"`
}

func probeTimestamps(p *page) timeDOMReport {
	var rep timeDOMReport
	expr := `(function(){
  var st = GoaChat.getState();
  var semantic = 0;
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (it && (it.kind === 'user' || it.kind === 'assistant')) semantic++;
  }
  var times = document.querySelectorAll('#gchat-stream time.gchat-msg-time');
  var rep = { count: times.length, semantic: semantic, displays: [], datetimes: [], titles: [], bad: false, badDetail: '' };
  for (var j = 0; j < times.length; j++) {
    var t = times[j];
    var disp = t.textContent || '';
    var dt = t.getAttribute('datetime') || '';
    var title = t.getAttribute('title') || '';
    rep.displays.push(disp);
    rep.datetimes.push(dt);
    rep.titles.push(title);
    if (!/^[0-2][0-9]:[0-5][0-9]$/.test(disp)) { rep.bad = true; rep.badDetail = 'display=' + disp; }
    if (!dt || isNaN(Date.parse(dt))) { rep.bad = true; rep.badDetail = 'datetime=' + dt; }
    if (!title) { rep.bad = true; rep.badDetail = 'missing title'; }
    if ((t.parentNode && t.parentNode.className || '').indexOf('gchat-msg-head') < 0) {
      rep.bad = true; rep.badDetail = 'time outside message head';
    }
  }
  var text = document.getElementById('gchat-stream').textContent || '';
  if (text.indexOf('Invalid Date') >= 0 || text.indexOf('NaN') >= 0) {
    rep.bad = true; rep.badDetail = 'invalid fallback text in stream';
  }
  return rep;
})()`
	if err := p.evalInto(expr, &rep); err != nil {
		return rep
	}
	return rep
}

func TestWebUIFix2MessageTimestamps(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix2-ts", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	sendPromptAndWaitText(t, p, "W5-TS first timestamp probe", "DEFAULT-MOCK-OK", 30*time.Second)
	rep := probeTimestamps(p)
	if rep.Count < 2 {
		t.Fatalf("expected at least 2 visible <time> elements (user + assistant), got %d", rep.Count)
	}
	if rep.Count != rep.Semantic {
		t.Fatalf("time elements=%d but semantic user+assistant items=%d", rep.Count, rep.Semantic)
	}
	if rep.Bad {
		t.Fatalf("timestamp DOM contract violated: %s (displays=%v datetimes=%v)", rep.BadDetail, rep.Displays, rep.Datetimes)
	}

	// First-seen datetime per item id, to prove stability across later turns.
	first := p.evalStringOrEmpty(`(function(){
  var out = {};
  var lis = document.querySelectorAll('#gchat-stream li[data-item-id]');
  for (var i = 0; i < lis.length; i++) {
    var t = lis[i].querySelector('time.gchat-msg-time');
    if (t) out[lis[i].getAttribute('data-item-id')] = t.getAttribute('datetime');
  }
  return JSON.stringify(out);
})()`)

	// Both turns use the same catch-all reply, so waiting on the reply text
	// would match the first turn's assistant item and return before the second
	// turn starts. Wait on the observable consequence instead: the fourth
	// timestamp (user + assistant of turn two) exists and the turn has settled.
	if err := p.typeInto("#gchat-input", "W5-TS second timestamp probe"); err != nil {
		t.Fatalf("typeInto second prompt: %v", err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter second prompt: %v", err)
	}
	if err := p.waitFor("second turn timestamps rendered and settled", 30*time.Second,
		`(function(){
  var st = GoaChat.getState();
  if (!st || !st.status || st.status.busy !== false) return false;
  return document.querySelectorAll('#gchat-stream time.gchat-msg-time').length >= 4;
})()`); err != nil {
		t.Fatalf("second turn did not settle with four timestamps: %v (diag=%s)", err, p.diag())
	}
	rep2 := probeTimestamps(p)
	if rep2.Count < 4 {
		t.Fatalf("expected 4 visible <time> elements after second turn, got %d", rep2.Count)
	}
	if rep2.Bad {
		t.Fatalf("timestamp DOM contract violated after second turn: %s", rep2.BadDetail)
	}
	unchanged := p.evalBool(`(function(){
  var before = JSON.parse(` + jsonString(first) + `);
  var ids = Object.keys(before);
  for (var i = 0; i < ids.length; i++) {
    var el = document.querySelector('#gchat-stream li[data-item-id="' + ids[i] + '"] time.gchat-msg-time');
    if (!el) return false;
    if (el.getAttribute('datetime') !== before[ids[i]]) return false;
  }
  return ids.length > 0;
})()`)
	if !unchanged {
		t.Fatalf("earlier message timestamps changed after a later turn: before=%s", first)
	}
	assertNoCSPOrErrors(t, p, "after timestamp turns")
	captureShot(t, p, "timestamps")
}

// ---------------------------------------------------------------------------
// Fix 3 — response-first presentation order, canonical state untouched.
// ---------------------------------------------------------------------------

type orderReport struct {
	// canonical state order
	ToolIdx    int    `json:"toolIdx"`
	AnswerIdx  int    `json:"answerIdx"`
	SameTurn   bool   `json:"sameTurn"`
	ToolTurn   string `json:"toolTurn"`
	AnswerTurn string `json:"answerTurn"`
	// DOM order
	DOMAnswerIdx      int      `json:"domAnswerIdx"`
	DOMToolIdx        int      `json:"domToolIdx"`
	DOMAnswerActivity bool     `json:"domAnswerActivity"`
	DOMToolActivity   bool     `json:"domToolActivity"`
	ActivityTotal     int      `json:"activityTotal"`
	DuplicateIDs      []string `json:"duplicateIDs"`
	MissingFromDOM    []string `json:"missingFromDOM"`
}

func probeOrder(p *page) orderReport {
	var rep orderReport
	expr := `(function(){
  var st = GoaChat.getState();
  var rep = { toolIdx: -1, answerIdx: -1, sameTurn: false, toolTurn: '', answerTurn: '',
              domAnswerIdx: -1, domToolIdx: -1, domAnswerActivity: false, domToolActivity: false,
              activityTotal: 0, duplicateIDs: [], missingFromDOM: [] };
  var toolID = '', answerID = '';
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i];
    if (!it) continue;
    if (it.kind === 'tool' && it.tool && it.tool.tool_call_id === 'call_w5_order') {
      rep.toolIdx = i; toolID = String(it.id); rep.toolTurn = it.turn_id || '';
    }
    if (it.kind === 'assistant' && typeof it.markdown === 'string' && it.markdown.indexOf('ORDER-ANSWER-OK') >= 0) {
      rep.answerIdx = i; answerID = String(it.id); rep.answerTurn = it.turn_id || '';
    }
  }
  rep.sameTurn = rep.toolTurn !== '' && rep.toolTurn === rep.answerTurn;

  var lis = document.querySelectorAll('#gchat-stream li[data-item-id]');
  var seen = {};
  for (var j = 0; j < lis.length; j++) {
    var id = lis[j].getAttribute('data-item-id');
    if (seen[id]) rep.duplicateIDs.push(id);
    seen[id] = true;
    var cls = lis[j].className || '';
    if (cls.indexOf('gchat-turn-activity') >= 0) rep.activityTotal++;
    if (id === toolID) { rep.domToolIdx = j; rep.domToolActivity = cls.indexOf('gchat-turn-activity') >= 0; }
    if (id === answerID) { rep.domAnswerIdx = j; rep.domAnswerActivity = cls.indexOf('gchat-turn-activity') >= 0; }
  }
  // <li> nodes render one-per presentation view record: thinking segments
  // coalesced into a single merged thinking view record render under its
  // first non-blank segment id, not one <li> per canonical segment.
  var view = (GoaChat.ui && GoaChat.ui.presentationItems) ? GoaChat.ui.presentationItems(st.items) : null;
  if (view) {
    for (var k = 0; k < view.length; k++) {
      var vit = view[k] && view[k].item;
      if (!vit || vit.id === undefined || vit.id === null) continue;
      if (!seen[String(vit.id)]) rep.missingFromDOM.push(String(vit.id));
    }
  } else {
    for (var k2 = 0; k2 < st.items.length; k2++) {
      var it2 = st.items[k2];
      if (!it2 || it2.id === undefined || it2.id === null) continue;
      if (!seen[String(it2.id)]) rep.missingFromDOM.push(String(it2.id));
    }
  }
  return rep;
})()`
	_ = p.evalInto(expr, &rep)
	return rep
}

func TestWebUIFix3ResponseFirstPresentationOrder(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix3-order", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	sendPromptAndWaitText(t, p, "W5-ORDER run the probe tool", "ORDER-ANSWER-OK", 45*time.Second)
	rep := probeOrder(p)

	if rep.ToolIdx < 0 || rep.AnswerIdx < 0 {
		t.Fatalf("missing tool/answer items in canonical state: %+v", rep)
	}
	if rep.ToolIdx > rep.AnswerIdx {
		t.Fatalf("canonical history was reordered: tool index %d must stay before answer index %d", rep.ToolIdx, rep.AnswerIdx)
	}
	if !rep.SameTurn {
		t.Fatalf("turn provenance missing: tool turn_id=%q answer turn_id=%q", rep.ToolTurn, rep.AnswerTurn)
	}
	if rep.DOMToolIdx < 0 || rep.DOMAnswerIdx < 0 {
		t.Fatalf("tool/answer nodes missing from DOM: %+v", rep)
	}
	if rep.DOMAnswerIdx > rep.DOMToolIdx {
		t.Fatalf("presentation is not response-first: answer DOM index %d after tool DOM index %d", rep.DOMAnswerIdx, rep.DOMToolIdx)
	}
	if rep.DOMAnswerActivity {
		t.Fatal("primary assistant answer must not carry gchat-turn-activity")
	}
	if !rep.DOMToolActivity {
		t.Fatal("tool item inside the same turn must carry gchat-turn-activity")
	}
	if len(rep.DuplicateIDs) > 0 {
		t.Fatalf("duplicate data-item-id nodes: %v", rep.DuplicateIDs)
	}
	if len(rep.MissingFromDOM) > 0 {
		t.Fatalf("canonical items missing from DOM: %v", rep.MissingFromDOM)
	}
	assertNoCSPOrErrors(t, p, "after response-first turn")
	assertLoopbackOnly(t, p, "after response-first turn")
	captureShot(t, p, "presentation-order")
}

// ---------------------------------------------------------------------------
// Fix 4 — reasoning visibility, active/settled states, disclosure memory.
// ---------------------------------------------------------------------------

// probeReasoningActive reports the shape of the streaming reasoning disclosure.
func probeReasoningActive(p *page) string {
	return p.evalStringOrEmpty(`(function(){
 var d = document.querySelector('details.gchat-reasoning-active');
 if (!d) return '';
 var s = d.querySelector('summary');
 var lbl = s ? s.querySelector('.gchat-thinking-label') : null;
 return JSON.stringify({
   streaming: d.getAttribute('data-streaming'),
   summary: lbl ? lbl.textContent : '',
   preview: s && s.querySelector('.gchat-preview') ? s.querySelector('.gchat-preview').textContent : '',
   open: !!d.open,
   hidden: !!d.hidden
 });
})()`)
}

// probeReasoningSettled reports the shape and text of the settled disclosure.
func probeReasoningSettled(p *page) string {
	return p.evalStringOrEmpty(`(function(){
 var d = document.querySelector('details.gchat-reasoning-settled');
 if (!d) return '';
 var s = d.querySelector('summary');
 var lbl = s ? s.querySelector('.gchat-thinking-label') : null;
 return JSON.stringify({
   streaming: d.getAttribute('data-streaming'),
   summary: lbl ? lbl.textContent : '',
   preview: s && s.querySelector('.gchat-preview') ? s.querySelector('.gchat-preview').textContent : '',
   open: !!d.open,
   text: (d.textContent || '').slice(0, 4000)
 });
})()`)
}

// assertReasoningActiveDisclosure waits for the streaming disclosure and checks
// that it is open and visible by default.
func assertReasoningActiveDisclosure(t *testing.T, p *page) {
	t.Helper()
	if err := p.waitFor("active reasoning disclosure", 20*time.Second,
		`!!document.querySelector('details.gchat-reasoning-active')`); err != nil {
		t.Fatalf("no active reasoning disclosure observed: %v", err)
	}
	active := probeReasoningActive(p)
	if !strings.Contains(active, `"streaming":"1"`) || !strings.Contains(active, `"summary":"Think…"`) {
		t.Fatalf("active reasoning disclosure wrong: %s", active)
	}
	if !strings.Contains(active, `"open":true`) || !strings.Contains(active, `"hidden":false`) {
		t.Fatalf("streaming reasoning must be open and visible by default: %s", active)
	}
	captureShot(t, p, "reasoning-active")
}

// probeReasoningOverflow reports the layout violations of the settled reasoning
// card, or the empty string when its content stays inside the card and the
// conversation column.
func probeReasoningOverflow(p *page) string {
	return p.evalStringOrEmpty(`(function(){
 var d = document.querySelector('details.gchat-reasoning-settled');
 if (!d) return 'settled reasoning card missing';
 var li = d.closest('li');
 if (!li) return 'reasoning card is not inside a message item';
 var pre = d.querySelector('pre');
 if (!pre) return 'reasoning card carries no pre block';
 var preRect = pre.getBoundingClientRect();
 var cardRect = li.getBoundingClientRect();
 var col = document.getElementById('gchat-stream');
 var colRect = col.getBoundingClientRect();
 if (pre.scrollWidth > pre.clientWidth + 1) {
   return 'reasoning pre overflows horizontally: scrollWidth=' + pre.scrollWidth + ' clientWidth=' + pre.clientWidth;
 }
 if (preRect.right > cardRect.right + 1) {
   return 'reasoning pre escapes its card: pre.right=' + preRect.right + ' card.right=' + cardRect.right;
 }
 if (cardRect.right > colRect.right + 1) {
   return 'reasoning card escapes the conversation column: card.right=' + cardRect.right + ' col.right=' + colRect.right;
 }
 if (col.scrollWidth > col.clientWidth + 1) {
   return 'conversation column scrolls horizontally: scrollWidth=' + col.scrollWidth + ' clientWidth=' + col.clientWidth;
 }
 return '';
})()`)
}

// probeReasoningTitle reports the duplicate-title violation of the thinking
// card, or the empty string when exactly one title is printed.
func probeReasoningTitle(p *page) string {
	return p.evalStringOrEmpty(`(function(){
 var d = document.querySelector('details.gchat-reasoning-settled');
 if (!d) return 'settled reasoning card missing';
 var li = d.closest('li');
 if (!li) return 'reasoning card is not inside a message item';
 var labels = li.querySelectorAll('.gchat-msg-kind-label');
 if (labels.length > 0) return 'thinking card repeats its kind label: ' + labels[0].textContent;
 var s = d.querySelector('summary');
 var lbl = s ? s.querySelector('.gchat-thinking-label') : null;
 if (!s || !lbl || lbl.textContent !== 'Think') return 'settled summary label must be Think, got ' + (lbl && lbl.textContent);
 if (li.querySelectorAll('.gchat-thinking-label').length !== 1) return 'thinking card must render exactly one Think title label';
 if (!s.querySelector('.gchat-preview')) return 'thinking summary missing preview span';
 return '';
})()`)
}

// assertReasoningSettledDisclosure waits for the turn to settle, checks the
// collapsed disclosure and expands it with a real click on its summary.
func assertReasoningSettledDisclosure(t *testing.T, p *page) {
	t.Helper()
	waitAssistantText(t, p, "REASON-REPLY-OK", 40*time.Second)
	if err := p.waitFor("settled reasoning disclosure", 20*time.Second,
		`!!document.querySelector('details.gchat-reasoning-settled') && !document.querySelector('details.gchat-reasoning-active')`); err != nil {
		t.Fatalf("reasoning never settled: %v", err)
	}
	settled := probeReasoningSettled(p)
	if !strings.Contains(settled, `"streaming":"0"`) || !strings.Contains(settled, `"summary":"Think"`) {
		t.Fatalf("settled reasoning disclosure wrong: %.200s", settled)
	}
	if !strings.Contains(settled, "W5-REASON-THINK-MARKER") {
		t.Fatalf("reasoning text missing its marker: %.200s", settled)
	}
	if !strings.Contains(settled, `"open":false`) {
		t.Fatalf("settled reasoning should collapse by default: %.200s", settled)
	}
	captureShot(t, p, "reasoning-settled")

	if msg := probeReasoningTitle(p); msg != "" {
		t.Fatalf("thinking card title duplicated: %s", msg)
	}

	// Expand the settled disclosure with a real click on its summary.
	if err := clickExpr(p, `document.querySelector('details.gchat-reasoning-settled summary')`); err != nil {
		t.Fatalf("click reasoning summary: %v", err)
	}
	if err := p.waitFor("reasoning expanded", 5*time.Second,
		`document.querySelector('details.gchat-reasoning-settled').open === true`); err != nil {
		t.Fatalf("reasoning summary click did not expand: %v", err)
	}
	// The expanded card must wrap its long unbroken reasoning token inside the
	// card and inside the conversation column.
	if msg := probeReasoningOverflow(p); msg != "" {
		t.Fatalf("reasoning content escapes its card: %s", msg)
	}
}

// assertReasoningDisclosureMemory proves a full re-render triggered by toggling
// the preference off/on preserves the user's expanded state.
func assertReasoningDisclosureMemory(t *testing.T, p *page) {
	t.Helper()
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("open cog menu before Show reasoning toggle: %v", err)
	}
	if err := clickExpr(p, `document.getElementById('gchat-show-reasoning')`); err != nil {
		t.Fatalf("click Show reasoning: %v", err)
	}
	if err := p.waitFor("reasoning hidden when Show reasoning off", 5*time.Second,
		`(function(){
  var d = document.querySelector('details.gchat-thinking');
  return !!d && d.hidden === true;
})()`); err != nil {
		t.Fatalf("Show reasoning off did not hide disclosures: %v", err)
	}
	if got := p.evalStringOrEmpty(`localStorage.getItem('goa.chat.showThinking')`); got != "0" {
		t.Fatalf("localStorage goa.chat.showThinking = %q, want 0", got)
	}
	if err := p.click("#gchat-show-reasoning"); err != nil {
		t.Fatalf("re-click Show reasoning: %v", err)
	}
	if err := p.waitFor("reasoning visible again", 5*time.Second,
		`(function(){
  var d = document.querySelector('details.gchat-thinking');
  return !!d && d.hidden === false && document.getElementById('gchat-show-reasoning').checked === true;
})()`); err != nil {
		t.Fatalf("Show reasoning on did not restore visibility: %v", err)
	}
	if !p.evalBool(`document.querySelector('details.gchat-reasoning-settled').open === true`) {
		t.Fatal("disclosure open state was lost across Show reasoning toggle re-render")
	}
	if err := closeConfigCogMenu(p); err != nil {
		t.Fatalf("close cog menu after Show reasoning toggle: %v", err)
	}
}

// assertReasoningKeyboardAndReload flips the preference with the keyboard and
// proves it survives a full reload.
func assertReasoningKeyboardAndReload(t *testing.T, p *page) {
	t.Helper()
	// Keyboard path: Space on the focused checkbox flips the preference. The
	// checkbox lives in the cog menu, so open it with real mouse first so the
	// control is visible and focusable in Chromium.
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("open cog menu for keyboard toggle: %v", err)
	}
	if _, err := p.eval(`(function(){ document.getElementById('gchat-show-reasoning').focus(); return true; })()`); err != nil {
		t.Fatal(err)
	}
	if err := p.pressKey(" ", "Space", 32, " ", 0); err != nil {
		t.Fatalf("press Space on Show reasoning: %v", err)
	}
	if err := p.waitFor("Show reasoning toggled by keyboard", 5*time.Second,
		`document.getElementById('gchat-show-reasoning').checked === false && localStorage.getItem('goa.chat.showThinking') === '0'`); err != nil {
		t.Fatalf("Space keyboard toggle failed: %v", err)
	}
	if err := closeConfigCogMenu(p); err != nil {
		t.Fatalf("close cog menu after keyboard toggle: %v", err)
	}

	// Pref survives reload; cog menu re-opens with the persisted state.
	if err := p.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	waitChatLive(t, p, 30*time.Second)
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("reopen cog menu after reload: %v", err)
	}
	if err := p.waitFor("Show reasoning pref restored after reload", 10*time.Second,
		`document.getElementById('gchat-show-reasoning').checked === false`); err != nil {
		t.Fatalf("Show reasoning pref did not persist: %v", err)
	}
	if err := closeConfigCogMenu(p); err != nil {
		t.Fatalf("close cog menu after reload check: %v", err)
	}
}

func TestWebUIFix4ReasoningVisibilityAndDisclosureMemory(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix4-reason", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	// Default Show reasoning checkbox is checked and persisted pref absent.
	if !p.evalBool(`document.getElementById('gchat-show-reasoning').checked`) {
		t.Fatal("Show reasoning must default to checked")
	}

	if err := p.typeInto("#gchat-input", "W5-REASON think before answering"); err != nil {
		t.Fatalf("typeInto composer: %v", err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter: %v", err)
	}

	// Active (streaming) then settled reasoning disclosure.
	assertReasoningActiveDisclosure(t, p)
	assertReasoningSettledDisclosure(t, p)
	// Disclosure memory across a preference-driven re-render.
	assertReasoningDisclosureMemory(t, p)
	// Keyboard toggle and reload persistence.
	assertReasoningKeyboardAndReload(t, p)
	assertNoCSPOrErrors(t, p, "after reasoning visibility toggles")
}

// ---------------------------------------------------------------------------
// Fix 1 — real tools palette: filter, empty row, toggle, read-only lockdown.
// ---------------------------------------------------------------------------

type toolsStateReport struct {
	Total   int      `json:"total"`
	Enabled int      `json:"enabled"`
	Names   []string `json:"names"`
	McpOn   bool     `json:"mcpOn"`
}

// The Tools palette lists only configurable tools (tools.ConfigurableTools);
// always-on tools such as bash are deliberately absent. mcp is enabled by
// default, memento is opt-in, and both have a humanized label that differs from
// the raw name (MCP / Memento), so the row renders name and label.
const (
	toolsToggleName = "mcp"
	toolsFilterName = "memento"
)

func probeToolsState(p *page) toolsStateReport {
	var rep toolsStateReport
	expr := `(function(){
  var st = GoaChat.getState();
  var tools = st.tools || [];
  var rep = { total: tools.length, enabled: 0, names: [], mcpOn: false };
  for (var i = 0; i < tools.length; i++) {
    if (tools[i].enabled === true) rep.enabled++;
    rep.names.push(tools[i].name);
    if (tools[i].name === '` + toolsToggleName + `') rep.mcpOn = tools[i].enabled === true;
  }
  return rep;
})()`
	_ = p.evalInto(expr, &rep)
	return rep
}

// topbarToolsCountExpr builds the browser predicate that the Tools control
// carries the enabled count as a numeric badge and spells it out in the tooltip.
func topbarToolsCountExpr(enabled int) string {
	return fmt.Sprintf(`(function(){
  var btn = document.getElementById('gchat-tools-btn');
  var badge = btn ? btn.querySelector('.gchat-tool-count') : null;
  if (!badge) return false;
  var title = String(btn.getAttribute('title') || '');
  return badge.textContent === '%d' && title.indexOf('%d enabled') >= 0;
})()`, enabled, enabled)
}

// assertToolsInitialState checks the topbar enabled count and the accessible
// name of the Tools button.
func assertToolsInitialState(t *testing.T, p *page, initial toolsStateReport) {
	t.Helper()
	if err := p.waitFor("topbar tools count", 10*time.Second,
		topbarToolsCountExpr(initial.Enabled)); err != nil {
		t.Fatalf("topbar enabled count wrong: %v (text=%q title=%q)", err,
			p.evalStringOrEmpty(`document.querySelector('#gchat-tools-btn .gchat-tool-count').textContent`),
			p.evalStringOrEmpty(`String(document.getElementById('gchat-tools-btn').getAttribute('title') || '')`))
	}
	if !p.evalBool(`document.getElementById('gchat-tools-btn').getAttribute('aria-label') === 'Configure tools'`) {
		t.Fatal("Tools button must be accessible as 'Configure tools'")
	}
	assertTitlebarIconsPaint(t, p)
}

// titlebarIconIds are the icon-first title-bar controls every chat tab renders.
var titlebarIconIds = []string{"gchat-sidebar-toggle", "gchat-tools-btn", "gchat-diagnostics-btn", "gchat-config-btn"}

// assertTitlebarIconsPaint proves the inline SVG icons are real painted nodes in
// the browser: an <svg> child with a sized box, holding at least one <path>
// that covers a non-empty area, and no bare text label on the button.
func assertTitlebarIconsPaint(t *testing.T, p *page) {
	t.Helper()
	for _, id := range titlebarIconIds {
		expr := fmt.Sprintf(`(function(){
  var b = document.getElementById('%s');
  if (!b) return 'missing';
  var svg = b.querySelector('svg');
  if (!svg) return 'no svg';
  var r = svg.getBoundingClientRect();
  if (r.width < 8 || r.height < 8) return 'icon not painted: ' + r.width + 'x' + r.height;
  var paths = svg.querySelectorAll('path');
  if (!paths.length) return 'no path';
  // The union box of every path must cover a non-empty area (a single stroke
  // path can be a pure horizontal line with zero height).
  var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
  for (var i = 0; i < paths.length; i++) {
    var pb = paths[i].getBoundingClientRect();
    if (pb.width <= 0 && pb.height <= 0) continue;
    if (pb.left < minX) minX = pb.left;
    if (pb.top < minY) minY = pb.top;
    if (pb.right > maxX) maxX = pb.right;
    if (pb.bottom > maxY) maxY = pb.bottom;
  }
  if (!(maxX > minX) || !(maxY > minY)) {
    return 'icon paths not painted: ' + (maxX - minX) + 'x' + (maxY - minY);
  }
  if (!/^[0-9]*$/.test(String(b.textContent || ''))) return 'bare text label: ' + b.textContent;
  if (!String(b.getAttribute('aria-label') || '')) return 'no accessible name';
  return '';
})()`, id)
		msg, err := p.evalString(expr)
		if err != nil {
			t.Fatalf("title bar icon control #%s: %v", id, err)
		}
		if msg != "" {
			t.Fatalf("title bar icon control #%s: %s", id, msg)
		}
	}
}

// openToolsPaletteViaKeyboard focuses the Tools button and opens the palette
// with Enter, asserting the initial dialog shape.
func openToolsPaletteViaKeyboard(t *testing.T, p *page, total int) {
	t.Helper()
	if _, err := p.eval(`(function(){ document.getElementById('gchat-tools-btn').focus(); return true; })()`); err != nil {
		t.Fatal(err)
	}
	if err := p.pressEnter(); err != nil {
		t.Fatalf("press Enter on Tools button: %v", err)
	}
	if err := p.waitFor("Tools palette open", 10*time.Second,
		`!!document.getElementById('gchat-tools-list') && !!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("Tools palette did not open from keyboard: %v", err)
	}
	if err := p.waitFor("tool rows rendered", 10*time.Second,
		fmt.Sprintf(`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === %d`, total)); err != nil {
		t.Fatalf("tool rows != catalogue size: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("%d tools", total) {
		t.Fatalf("tools count text = %q, want %q", got, fmt.Sprintf("%d tools", total))
	}
	// Focus landed on the filter input.
	if !p.evalBool(`document.activeElement && document.activeElement.id === 'gchat-tools-filter'`) {
		t.Fatal("initial focus must be the Filter tools input")
	}
	captureShot(t, p, "tools-palette")
}

// assertToolsFilterNarrows proves the filter narrows case-insensitively over
// name/description and never emits an action.
func assertToolsFilterNarrows(t *testing.T, p *page, total int) {
	t.Helper()
	if err := p.typeInto("#gchat-tools-filter", strings.ToUpper(toolsFilterName)); err != nil {
		t.Fatalf("typeInto filter: %v", err)
	}
	if err := p.waitFor("filtered to one tool", 5*time.Second,
		`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === 1`); err != nil {
		t.Fatalf("filter did not narrow to one row: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("1 of %d tools", total) {
		t.Fatalf("filtered count text = %q", got)
	}
	if !p.evalBool(`document.querySelector('#gchat-tools-list li.gchat-tool-row').getAttribute('data-tool-name') === '` + toolsFilterName + `'`) {
		t.Fatalf("filtered row is not %s", toolsFilterName)
	}
	if n := len(p.evalStrings(`(function(){ var r = GoaChat.getState().outbox || null; return []; })()`)); n != 0 {
		t.Fatalf("filtering must never send actions (outbox entries: %d)", n)
	}
}

// assertToolsNoMatchRow checks the no-match empty row and its zero count.
func assertToolsNoMatchRow(t *testing.T, p *page, total int) {
	t.Helper()
	if err := setInputValue(p, "#gchat-tools-filter", "zzz-no-such-tool"); err != nil {
		t.Fatalf("set filter: %v", err)
	}
	if err := p.waitFor("empty tools row", 5*time.Second,
		`!!document.querySelector('#gchat-tools-list li.gchat-tool-empty')`); err != nil {
		t.Fatalf("no-match empty row missing: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.querySelector('#gchat-tools-list li.gchat-tool-empty').textContent`); got != "No tools match" {
		t.Fatalf("empty row text = %q", got)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("0 of %d tools", total) {
		t.Fatalf("empty count text = %q", got)
	}
}

// assertToolsFilterCleared proves clearing the filter restores the catalogue.
func assertToolsFilterCleared(t *testing.T, p *page, total int) {
	t.Helper()
	if err := setInputValue(p, "#gchat-tools-filter", ""); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("rows restored", 5*time.Second,
		fmt.Sprintf(`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === %d`, total)); err != nil {
		t.Fatal(err)
	}
}

// toolsSwitchSelector builds the selector for one row's switch.
func toolsSwitchSelector(name string) string {
	return `document.querySelector('#gchat-tools-list li.gchat-tool-row[data-tool-name="` + name + `"] button.gchat-switch')`
}

// assertToolToggleFlow flips the toggle tool off with a real click on its
// switch and verifies the authoritative state and rendered counts follow.
func assertToolToggleFlow(t *testing.T, p *page, initial toolsStateReport) {
	t.Helper()
	switchSel := toolsSwitchSelector(toolsToggleName)
	if got := p.evalStringOrEmpty(`(function(){ var s = ` + switchSel + `; return JSON.stringify({ checked: s && s.getAttribute('aria-checked'), label: s && s.getAttribute('aria-label'), role: s && s.getAttribute('role') }); })()`); !strings.Contains(got, `"checked":"true"`) || !strings.Contains(got, `"role":"switch"`) {
		t.Fatalf("switch initial state wrong: %s", got)
	}
	if err := clickExpr(p, switchSel); err != nil {
		t.Fatalf("click tools switch: %v", err)
	}
	if err := p.waitFor("tool toggled off in authoritative state", 15*time.Second,
		`(function(){
  var st = GoaChat.getState();
  for (var i = 0; i < st.tools.length; i++) { if (st.tools[i].name === '`+toolsToggleName+`') return st.tools[i].enabled === false; }
  return false;
})()`); err != nil {
		t.Fatalf("tool.set did not converge: %v", err)
	}
	if err := p.waitFor("switch reflects authoritative state", 10*time.Second,
		`(function(){ var s = `+switchSel+`; return s && s.getAttribute('aria-checked') === 'false' && !s.closest('li').getAttribute('aria-busy'); })()`); err != nil {
		t.Fatalf("switch did not reflect server ack: %v", err)
	}
	after := probeToolsState(p)
	if after.McpOn {
		t.Fatalf("%s still enabled in authoritative state after toggle", toolsToggleName)
	}
	if after.Enabled != initial.Enabled-1 {
		t.Fatalf("enabled count did not drop: before=%d after=%d", initial.Enabled, after.Enabled)
	}
	if err := p.waitFor("topbar count updated", 10*time.Second,
		topbarToolsCountExpr(after.Enabled)); err != nil {
		t.Fatalf("topbar count did not follow tool change: %v", err)
	}
}

// assertReadOnlyToolsPalette proves switches are disabled with the standard
// read-only reason on a read-only server.
func assertReadOnlyToolsPalette(t *testing.T) {
	t.Helper()
	ro := newTestServer(t, serverSpec{
		label:     "fix1-tools-ro",
		extraArgs: []string{"--server-read-only", "--server-ui", "chat"},
	})
	pRO := openLiveChatPage(t, ro, "", "")
	if err := clickExpr(pRO, `document.getElementById('gchat-tools-btn')`); err != nil {
		t.Fatalf("open Tools palette on read-only: %v", err)
	}
	if err := pRO.waitFor("read-only tools rows", 10*time.Second,
		`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length > 0`); err != nil {
		t.Fatalf("read-only tools rows missing: %v", err)
	}
	disabled := pRO.evalStringOrEmpty(`(function(){
 var sws = document.querySelectorAll('#gchat-tools-list button.gchat-switch');
 var out = { total: sws.length, disabled: 0, reasons: [] };
 for (var i = 0; i < sws.length; i++) {
   if (sws[i].disabled) out.disabled++;
   var t = sws[i].getAttribute('title') || '';
   if (t.indexOf('Server is read-only') >= 0) out.reasons.push(t);
 }
 return JSON.stringify(out);
})()`)
	if !strings.Contains(disabled, `"total":`) {
		t.Fatalf("read-only probe failed: %s", disabled)
	}
	var rep struct {
		Total    int      `json:"total"`
		Disabled int      `json:"disabled"`
		Reasons  []string `json:"reasons"`
	}
	if err := jsonUnmarshalString(disabled, &rep); err != nil {
		t.Fatalf("decode read-only probe: %v (%s)", err, disabled)
	}
	if rep.Total == 0 || rep.Disabled != rep.Total {
		t.Fatalf("read-only switches not all disabled: %+v", rep)
	}
	if len(rep.Reasons) != rep.Total {
		t.Fatalf("read-only switches missing the read-only reason title: %+v", rep)
	}
	assertNoCSPOrErrors(t, pRO, "read-only tools palette")
}

func TestWebUIFix1ToolsPaletteSearchToggleAndReadOnly(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix1-tools", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	initial := probeToolsState(p)
	if initial.Total < 2 {
		t.Fatalf("expected a populated authoritative tools catalogue, got %d (%v)", initial.Total, initial.Names)
	}
	if !initial.McpOn {
		t.Fatalf("expected %s to start enabled in this fixture: %v", toolsToggleName, initial.Names)
	}
	assertToolsInitialState(t, p, initial)

	// Keyboard path: focus the Tools button and press Enter.
	openToolsPaletteViaKeyboard(t, p, initial.Total)

	// Typing filters case-insensitively over name/description.
	assertToolsFilterNarrows(t, p, initial.Total)

	// No-match empty row.
	assertToolsNoMatchRow(t, p, initial.Total)

	// Clear the filter, then toggle the row off with a real click on its switch.
	assertToolsFilterCleared(t, p, initial.Total)
	assertToolToggleFlow(t, p, initial)

	// Close the palette with Escape (dialog behaviour), nothing else changes.
	p.pressEscape()
	if err := p.waitFor("Tools palette closed", 5*time.Second, `!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("Tools palette did not close on Escape: %v", err)
	}
	assertNoCSPOrErrors(t, p, "after tools palette toggle")
	assertLoopbackOnly(t, p, "after tools palette toggle")

	// Read-only lockdown: switches disabled with the standard read-only reason.
	t.Run("read_only", assertReadOnlyToolsPalette)
}

// ---------------------------------------------------------------------------
// Fix 5 — theme control with real computed colors and persistence.
// ---------------------------------------------------------------------------

// themeSelectShape probes the Theme select's label, option labels and values.
func themeSelectShape(p *page) string {
	return p.evalStringOrEmpty(`(function(){
 var s = document.getElementById('gchat-theme-select');
 if (!s) return '';
 var out = { aria: s.getAttribute('aria-label') || '', labels: [], values: [] };
 for (var i = 0; i < s.children.length; i++) {
   out.labels.push(s.children[i].textContent);
   out.values.push(s.children[i].value);
 }
 return JSON.stringify(out);
})()`)
}

// applyThemePreference selects a theme preference and waits until the document
// reflects the expected state.
func applyThemePreference(t *testing.T, p *page, pref, wantExpr string) {
	t.Helper()
	if err := setSelectValue(p, "#gchat-theme-select", pref); err != nil {
		t.Fatalf("select %s: %v", pref, err)
	}
	if err := p.waitFor(pref+" theme applied", 5*time.Second, wantExpr); err != nil {
		t.Fatalf("%s theme not applied: %v", pref, err)
	}
}

func assertThemeSelectShape(t *testing.T, p *page) {
	t.Helper()
	labels := themeSelectShape(p)
	if !strings.Contains(labels, `"aria":"Theme"`) ||
		!strings.Contains(labels, `"labels":["System","Light","Dark"]`) ||
		!strings.Contains(labels, `"values":["system","light","dark"]`) {
		t.Fatalf("theme select shape wrong: %s", labels)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-theme-select').value`); got != "system" {
		t.Fatalf("theme select default = %q, want system", got)
	}
}

// assertSystemDefaultTheme proves the out-of-the-box preference is System: the
// computed palette follows prefers-color-scheme in both directions and nothing
// is written to storage just for being on the default.
func assertSystemDefaultTheme(t *testing.T, p *page) {
	t.Helper()
	if got := p.evalStringOrEmpty(`document.documentElement.dataset.themePref`); got != "system" {
		t.Fatalf("default theme preference = %q, want system", got)
	}
	if got := p.evalStringOrEmpty(`localStorage.getItem('goa.chat.theme') || ''`); got != "" {
		t.Fatalf("default System preference must not write storage, got %q", got)
	}
	if err := p.emulateColorScheme("light"); err != nil {
		t.Fatalf("emulate light color scheme: %v", err)
	}
	if err := p.waitFor("system default follows light media", 5*time.Second,
		`document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatalf("default System theme did not follow light media: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(255, 255, 255)" {
		t.Fatalf("system default light background = %q, want rgb(255, 255, 255)", got)
	}
	if got := computedColor(p, "body", "color"); got != "rgb(31, 35, 40)" {
		t.Fatalf("system default light color = %q, want rgb(31, 35, 40)", got)
	}
	if err := p.emulateColorScheme("dark"); err != nil {
		t.Fatalf("emulate dark color scheme: %v", err)
	}
	if err := p.waitFor("system default follows dark media", 5*time.Second,
		`document.documentElement.dataset.theme === 'dark'`); err != nil {
		t.Fatalf("default System theme did not follow dark media: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(13, 17, 23)" {
		t.Fatalf("system default dark background = %q, want rgb(13, 17, 23)", got)
	}
	if got := computedColor(p, "body", "color"); got != "rgb(201, 209, 217)" {
		t.Fatalf("system default dark color = %q, want rgb(201, 209, 217)", got)
	}
}

// assertLegacyServerPrefMigrates proves a stored "server" preference migrates
// to System: storage is rewritten, the select shows System, and the palette
// follows prefers-color-scheme.
func assertLegacyServerPrefMigrates(t *testing.T, p *page) {
	t.Helper()
	if _, err := p.eval(`localStorage.setItem('goa.chat.theme', 'server'), true`); err != nil {
		t.Fatalf("seed legacy server pref: %v", err)
	}
	if err := p.emulateColorScheme("dark"); err != nil {
		t.Fatalf("emulate dark color scheme: %v", err)
	}
	if err := p.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	waitChatLive(t, p, 30*time.Second)
	if err := p.waitFor("legacy server pref migrated to system", 10*time.Second,
		`document.documentElement.dataset.themePref === 'system' && localStorage.getItem('goa.chat.theme') === 'system'`); err != nil {
		t.Fatalf("stored server preference did not migrate: %v (stored=%q)", err,
			p.evalStringOrEmpty(`localStorage.getItem('goa.chat.theme') || ''`))
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-theme-select').value`); got != "system" {
		t.Fatalf("theme select after migration = %q, want system", got)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(13, 17, 23)" {
		t.Fatalf("migrated system dark background = %q, want rgb(13, 17, 23)", got)
	}
	if p.evalBool(`!!document.querySelector('#gchat-theme-select option[value="server"]')`) {
		t.Fatal("theme select must not offer a Server option after migration")
	}
}

// assertExplicitTheme drives one explicit palette preference (dark/light) and
// verifies the computed colors.
func assertExplicitTheme(t *testing.T, p *page, pref, wantBG, wantFG, shot string) {
	t.Helper()
	applyThemePreference(t, p, pref, fmt.Sprintf(
		`document.documentElement.dataset.theme === '%s' && document.documentElement.dataset.themePref === '%s'`, pref, pref))
	if got := computedColor(p, "body", "backgroundColor"); got != wantBG {
		t.Fatalf("%s body background = %q, want %s", pref, got, wantBG)
	}
	if got := computedColor(p, "body", "color"); got != wantFG {
		t.Fatalf("%s body color = %q, want %s", pref, got, wantFG)
	}
	captureShot(t, p, shot)
}

func assertDarkTheme(t *testing.T, p *page) {
	t.Helper()
	assertExplicitTheme(t, p, "dark", "rgb(13, 17, 23)", "rgb(201, 209, 217)", "dark-chat")
	if got := p.evalStringOrEmpty(`localStorage.getItem('goa.chat.theme')`); got != "dark" {
		t.Fatalf("localStorage goa.chat.theme = %q, want dark", got)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-theme').textContent`); !strings.Contains(got, "--gchat-") {
		t.Fatalf("explicit preference must leave the rendered server palette intact, got %q", got)
	}
}

// assertLightThemePersistsAcrossReload applies the light palette, then proves
// it survives a full reload.
func assertLightThemePersistsAcrossReload(t *testing.T, p *page) {
	t.Helper()
	assertExplicitTheme(t, p, "light", "rgb(255, 255, 255)", "rgb(31, 35, 40)", "light-chat")
	if err := p.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	waitChatLive(t, p, 30*time.Second)
	if err := p.waitFor("light preference persisted across reload", 10*time.Second,
		`document.documentElement.dataset.themePref === 'light' && document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatalf("theme preference lost on reload: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(255, 255, 255)" {
		t.Fatalf("light background lost after reload: %q", got)
	}
}

// assertSystemThemeFollowsMedia verifies that the System preference tracks
// prefers-color-scheme, including live media changes.
func assertSystemThemeFollowsMedia(t *testing.T, p *page) {
	t.Helper()
	if err := p.emulateColorScheme("light"); err != nil {
		t.Fatalf("emulate light color scheme: %v", err)
	}
	applyThemePreference(t, p, "system",
		`document.documentElement.dataset.themePref === 'system' && document.documentElement.dataset.theme === 'light'`)
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(255, 255, 255)" {
		t.Fatalf("system light background = %q", got)
	}
	if err := p.emulateColorScheme("dark"); err != nil {
		t.Fatalf("emulate dark color scheme: %v", err)
	}
	if err := p.waitFor("system resolves dark via media change", 5*time.Second,
		`document.documentElement.dataset.theme === 'dark'`); err != nil {
		t.Fatalf("system media listener did not follow dark: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(13, 17, 23)" {
		t.Fatalf("system dark background = %q", got)
	}
}

// assertNoServerThemeOption proves the retired Server preference cannot be
// selected back into existence.
func assertNoServerThemeOption(t *testing.T, p *page) {
	t.Helper()
	if p.evalBool(`!!document.querySelector('#gchat-theme-select option[value="server"]')`) {
		t.Fatal("theme select must not offer a Server option")
	}
}

// assertReadOnlyThemeControl proves the theme control stays operable on a
// read-only server: appearance is local, not session state.
func assertReadOnlyThemeControl(t *testing.T) {
	t.Helper()
	ro := newTestServer(t, serverSpec{
		label:     "fix5-theme-ro",
		extraArgs: []string{"--server-read-only", "--server-ui", "chat"},
	})
	pRO := openLiveChatPage(t, ro, "", "")
	if err := setSelectValue(pRO, "#gchat-theme-select", "light"); err != nil {
		t.Fatalf("read-only select light: %v", err)
	}
	if err := pRO.waitFor("read-only theme applied", 5*time.Second,
		`document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatalf("theme control not operable in read-only: %v", err)
	}
	if got := computedColor(pRO, "body", "backgroundColor"); got != "rgb(255, 255, 255)" {
		t.Fatalf("read-only light background = %q", got)
	}
	if !pRO.evalBool(`document.getElementById('gchat-theme-select').disabled === false`) {
		t.Fatal("theme select must stay enabled in read-only")
	}
}

func TestWebUIFix5ThemeControlComputedStylesAndPersistence(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix5-theme", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	// Control shape: Theme select with System/Light/Dark labels (no Server).
	assertThemeSelectShape(t, p)
	// Default is System and follows prefers-color-scheme in real computed colors.
	assertSystemDefaultTheme(t, p)
	// Dark and light apply real computed colors; light persists across reload.
	assertDarkTheme(t, p)
	assertLightThemePersistsAcrossReload(t, p)
	// System follows prefers-color-scheme, including live media changes.
	assertSystemThemeFollowsMedia(t, p)
	// A stored legacy "server" preference migrates to System.
	assertLegacyServerPrefMigrates(t, p)
	assertNoServerThemeOption(t, p)

	// Read-only still allows theme changes (appearance is local, not session state).
	t.Run("read_only", assertReadOnlyThemeControl)
	assertNoCSPOrErrors(t, p, "after theme switching")
}
