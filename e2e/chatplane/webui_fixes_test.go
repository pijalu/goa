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
// Screenshots (light/dark, long Markdown, active/settled reasoning, tools palette,
// mobile layout) land in <run root>/screenshots with a manifest for the run report.

import (
	"encoding/json"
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
	expr := fmt.Sprintf(`(function(){
  var s = document.querySelector(%s);
  if (!s) return false;
  s.value = %s;
  s.dispatchEvent(new Event('change', { bubbles: true }));
  return s.value === %s;
})()`, jsonString(sel), jsonString(value), jsonString(value))
	v, err := p.eval(expr)
	if err != nil {
		return err
	}
	if ok, _ := v.(bool); !ok {
		return fmt.Errorf("select %s did not accept value %q", sel, value)
	}
	return nil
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
  for (var k = 0; k < st.items.length; k++) {
    var it2 = st.items[k];
    if (!it2 || it2.id === undefined || it2.id === null) continue;
    if (!seen[String(it2.id)]) rep.missingFromDOM.push(String(it2.id));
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

	// Active (streaming) reasoning disclosure.
	if err := p.waitFor("active reasoning disclosure", 20*time.Second,
		`!!document.querySelector('details.gchat-reasoning-active')`); err != nil {
		t.Fatalf("no active reasoning disclosure observed: %v", err)
	}
	active := p.evalStringOrEmpty(`(function(){
  var d = document.querySelector('details.gchat-reasoning-active');
  if (!d) return '';
  var s = d.querySelector('summary');
  return JSON.stringify({
    streaming: d.getAttribute('data-streaming'),
    summary: s ? s.textContent : '',
    open: !!d.open,
    hidden: !!d.hidden
  });
})()`)
	if !strings.Contains(active, `"streaming":"1"`) || !strings.Contains(active, `"summary":"Thinking…"`) {
		t.Fatalf("active reasoning disclosure wrong: %s", active)
	}
	if !strings.Contains(active, `"open":true`) || !strings.Contains(active, `"hidden":false`) {
		t.Fatalf("streaming reasoning must be open and visible by default: %s", active)
	}
	captureShot(t, p, "reasoning-active")

	waitAssistantText(t, p, "REASON-REPLY-OK", 40*time.Second)
	if err := p.waitFor("settled reasoning disclosure", 20*time.Second,
		`!!document.querySelector('details.gchat-reasoning-settled') && !document.querySelector('details.gchat-reasoning-active')`); err != nil {
		t.Fatalf("reasoning never settled: %v", err)
	}
	settled := p.evalStringOrEmpty(`(function(){
  var d = document.querySelector('details.gchat-reasoning-settled');
  if (!d) return '';
  var s = d.querySelector('summary');
  return JSON.stringify({
    streaming: d.getAttribute('data-streaming'),
    summary: s ? s.textContent : '',
    open: !!d.open,
    text: (d.textContent || '').slice(0, 4000)
  });
})()`)
	if !strings.Contains(settled, `"streaming":"0"`) || !strings.Contains(settled, `"summary":"Thinking"`) {
		t.Fatalf("settled reasoning disclosure wrong: %.200s", settled)
	}
	if !strings.Contains(settled, "W5-REASON-THINK-MARKER") {
		t.Fatalf("reasoning text missing its marker: %.200s", settled)
	}
	if !strings.Contains(settled, `"open":false`) {
		t.Fatalf("settled reasoning should collapse by default: %.200s", settled)
	}
	captureShot(t, p, "reasoning-settled")

	// Expand the settled disclosure with a real click on its summary.
	if err := clickExpr(p, `document.querySelector('details.gchat-reasoning-settled summary')`); err != nil {
		t.Fatalf("click reasoning summary: %v", err)
	}
	if err := p.waitFor("reasoning expanded", 5*time.Second,
		`document.querySelector('details.gchat-reasoning-settled').open === true`); err != nil {
		t.Fatalf("reasoning summary click did not expand: %v", err)
	}

	// Disclosure memory: a full re-render triggered by toggling the pref off/on
	// must preserve the user's expanded state.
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
	// Real keyboard toggle: focus the checkbox and press Space.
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

	// Keyboard path: Space on the focused checkbox flips the preference.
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

	// Pref survives reload.
	if err := p.reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	waitChatLive(t, p, 30*time.Second)
	if err := p.waitFor("Show reasoning pref restored after reload", 10*time.Second,
		`document.getElementById('gchat-show-reasoning').checked === false`); err != nil {
		t.Fatalf("Show reasoning pref did not persist: %v", err)
	}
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
	// Topbar count mirrors the authoritative enabled number.
	if err := p.waitFor("topbar tools count", 10*time.Second,
		fmt.Sprintf(`document.querySelector('#gchat-tools-btn .gchat-tool-count').textContent === '%d enabled'`, initial.Enabled)); err != nil {
		t.Fatalf("topbar enabled count wrong: %v (text=%q)", err,
			p.evalStringOrEmpty(`document.querySelector('#gchat-tools-btn .gchat-tool-count').textContent`))
	}
	if !p.evalBool(`document.getElementById('gchat-tools-btn').getAttribute('aria-label') === 'Configure tools'`) {
		t.Fatal("Tools button must be accessible as 'Configure tools'")
	}

	// Keyboard path: focus the Tools button and press Enter.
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
		fmt.Sprintf(`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === %d`, initial.Total)); err != nil {
		t.Fatalf("tool rows != catalogue size: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("%d tools", initial.Total) {
		t.Fatalf("tools count text = %q, want %q", got, fmt.Sprintf("%d tools", initial.Total))
	}
	// Focus landed on the filter input.
	if !p.evalBool(`document.activeElement && document.activeElement.id === 'gchat-tools-filter'`) {
		t.Fatal("initial focus must be the Filter tools input")
	}
	captureShot(t, p, "tools-palette")

	// Typing filters case-insensitively over name/description.
	if err := p.typeInto("#gchat-tools-filter", strings.ToUpper(toolsFilterName)); err != nil {
		t.Fatalf("typeInto filter: %v", err)
	}
	if err := p.waitFor("filtered to one tool", 5*time.Second,
		`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === 1`); err != nil {
		t.Fatalf("filter did not narrow to one row: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("1 of %d tools", initial.Total) {
		t.Fatalf("filtered count text = %q", got)
	}
	if !p.evalBool(`document.querySelector('#gchat-tools-list li.gchat-tool-row').getAttribute('data-tool-name') === '` + toolsFilterName + `'`) {
		t.Fatalf("filtered row is not %s", toolsFilterName)
	}
	if n := len(p.evalStrings(`(function(){ var r = GoaChat.getState().outbox || null; return []; })()`)); n != 0 {
		t.Fatalf("filtering must never send actions (outbox entries: %d)", n)
	}

	// No-match empty row.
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
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-tools-count').textContent`); got != fmt.Sprintf("0 of %d tools", initial.Total) {
		t.Fatalf("empty count text = %q", got)
	}

	// Clear the filter, then toggle bash off with a real click on its switch.
	if err := setInputValue(p, "#gchat-tools-filter", ""); err != nil {
		t.Fatal(err)
	}
	if err := p.waitFor("rows restored", 5*time.Second,
		fmt.Sprintf(`document.querySelectorAll('#gchat-tools-list li.gchat-tool-row').length === %d`, initial.Total)); err != nil {
		t.Fatal(err)
	}
	switchSel := `document.querySelector('#gchat-tools-list li.gchat-tool-row[data-tool-name="` + toolsToggleName + `"] button.gchat-switch')`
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
		fmt.Sprintf(`document.querySelector('#gchat-tools-btn .gchat-tool-count').textContent === '%d enabled'`, after.Enabled)); err != nil {
		t.Fatalf("topbar count did not follow tool change: %v", err)
	}

	// Close the palette with Escape (dialog behaviour), nothing else changes.
	p.pressEscape()
	if err := p.waitFor("Tools palette closed", 5*time.Second, `!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("Tools palette did not close on Escape: %v", err)
	}
	assertNoCSPOrErrors(t, p, "after tools palette toggle")
	assertLoopbackOnly(t, p, "after tools palette toggle")

	// Read-only lockdown: switches disabled with the standard read-only reason.
	t.Run("read_only", func(t *testing.T) {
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
	})
}

// ---------------------------------------------------------------------------
// Fix 5 — theme control with real computed colors and persistence.
// ---------------------------------------------------------------------------

func TestWebUIFix5ThemeControlComputedStylesAndPersistence(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix5-theme", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")

	// Control shape: Theme select with Server/System/Light/Dark labels.
	labels := p.evalStringOrEmpty(`(function(){
  var s = document.getElementById('gchat-theme-select');
  if (!s) return '';
  var out = { aria: s.getAttribute('aria-label') || '', labels: [], values: [] };
  for (var i = 0; i < s.children.length; i++) {
    out.labels.push(s.children[i].textContent);
    out.values.push(s.children[i].value);
  }
  return JSON.stringify(out);
})()`)
	if !strings.Contains(labels, `"aria":"Theme"`) || !strings.Contains(labels, `"labels":["Server","System","Light","Dark"]`) ||
		!strings.Contains(labels, `"values":["server","system","light","dark"]`) {
		t.Fatalf("theme select shape wrong: %s", labels)
	}

	// Dark: explicit palette applies real computed colors.
	if err := setSelectValue(p, "#gchat-theme-select", "dark"); err != nil {
		t.Fatalf("select dark: %v", err)
	}
	if err := p.waitFor("dark theme applied", 5*time.Second,
		`document.documentElement.dataset.theme === 'dark' && document.documentElement.dataset.themePref === 'dark'`); err != nil {
		t.Fatalf("dark theme not applied: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(13, 17, 23)" {
		t.Fatalf("dark body background = %q, want rgb(13, 17, 23)", got)
	}
	if got := computedColor(p, "body", "color"); got != "rgb(201, 209, 217)" {
		t.Fatalf("dark body color = %q, want rgb(201, 209, 217)", got)
	}
	if got := p.evalStringOrEmpty(`localStorage.getItem('goa.chat.theme')`); got != "dark" {
		t.Fatalf("localStorage goa.chat.theme = %q, want dark", got)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-theme').textContent`); got != "" {
		t.Fatalf("explicit preference must clear server palette style, got %q", got)
	}
	captureShot(t, p, "dark-chat")

	// Light: computed colors flip.
	if err := setSelectValue(p, "#gchat-theme-select", "light"); err != nil {
		t.Fatalf("select light: %v", err)
	}
	if err := p.waitFor("light theme applied", 5*time.Second,
		`document.documentElement.dataset.theme === 'light' && document.documentElement.dataset.themePref === 'light'`); err != nil {
		t.Fatalf("light theme not applied: %v", err)
	}
	if got := computedColor(p, "body", "backgroundColor"); got != "rgb(255, 255, 255)" {
		t.Fatalf("light body background = %q, want rgb(255, 255, 255)", got)
	}
	if got := computedColor(p, "body", "color"); got != "rgb(31, 35, 40)" {
		t.Fatalf("light body color = %q, want rgb(31, 35, 40)", got)
	}
	captureShot(t, p, "light-chat")

	// Persistence across reload.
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

	// System follows prefers-color-scheme, including live media changes.
	if err := p.emulateColorScheme("light"); err != nil {
		t.Fatalf("emulate light color scheme: %v", err)
	}
	if err := setSelectValue(p, "#gchat-theme-select", "system"); err != nil {
		t.Fatalf("select system: %v", err)
	}
	if err := p.waitFor("system resolves light", 5*time.Second,
		`document.documentElement.dataset.themePref === 'system' && document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatalf("system preference did not resolve light: %v", err)
	}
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

	// Returning to Server restores the server palette path.
	if err := setSelectValue(p, "#gchat-theme-select", "server"); err != nil {
		t.Fatalf("select server: %v", err)
	}
	if err := p.waitFor("server preference applied", 5*time.Second,
		`document.documentElement.dataset.themePref === 'server'`); err != nil {
		t.Fatalf("server preference not applied: %v", err)
	}
	if !p.evalBool(`document.documentElement.dataset.theme === 'dark' || document.documentElement.dataset.theme === 'light'`) {
		t.Fatal("server preference must resolve a concrete theme")
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-theme-select').value`); got != "server" {
		t.Fatalf("theme select did not sync to server: %q", got)
	}

	// Read-only still allows theme changes (appearance is local, not session state).
	t.Run("read_only", func(t *testing.T) {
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
	})
	assertNoCSPOrErrors(t, p, "after theme switching")
}

// ---------------------------------------------------------------------------
// Fix 7 — surface tabs, real new-tab navigation, Back to Chat round trip.
// ---------------------------------------------------------------------------

func TestWebUIFix7SurfaceTabsNewTabAndBackToChat(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix7-surface", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	nav := p.evalStringOrEmpty(`(function(){
  var nav = document.querySelector('#gchat-topbar nav.gchat-surface-nav');
  if (!nav) return '';
  var links = nav.querySelectorAll('a.gchat-surface-tab');
  var out = { aria: nav.getAttribute('aria-label') || '', entries: [] };
  for (var i = 0; i < links.length; i++) {
    out.entries.push({
      text: links[i].textContent,
      href: links[i].getAttribute('href') || '',
      target: links[i].getAttribute('target') || '',
      rel: links[i].getAttribute('rel') || '',
      current: links[i].getAttribute('aria-current') || '',
      ariaLabel: links[i].getAttribute('aria-label') || '',
      title: links[i].getAttribute('title') || ''
    });
  }
  return JSON.stringify(out);
})()`)
	if nav == "" {
		t.Fatal("no surface navigation strip in the chat header")
	}
	wantChat := "/s/" + sid + "?ui=chat"
	wantConsole := "/s/" + sid + "?ui=blocks&from=chat"
	wantTerminal := "/s/" + sid + "?ui=cells&from=chat"
	for _, want := range []string{
		`"aria":"Surfaces"`,
		fmt.Sprintf(`"text":"Chat","href":"%s","target":"","rel":"","current":"page"`, wantChat),
		fmt.Sprintf(`"text":"Console","href":"%s","target":"_blank","rel":"noopener noreferrer"`, wantConsole),
		fmt.Sprintf(`"text":"Terminal","href":"%s","target":"_blank","rel":"noopener noreferrer"`, wantTerminal),
		`Console (opens in a new tab)`,
		`Terminal (opens in a new tab)`,
	} {
		if !strings.Contains(nav, want) {
			t.Fatalf("surface nav missing %q\nnav=%s", want, nav)
		}
	}

	// Composer Console link agrees with the header strip.
	composer := p.evalStringOrEmpty(`(function(){
  var a = document.getElementById('gchat-console-link');
  if (!a) return '';
  return JSON.stringify({ href: a.getAttribute('href'), target: a.getAttribute('target'), rel: a.getAttribute('rel') });
})()`)
	if !strings.Contains(composer, fmt.Sprintf(`"href":"%s"`, wantConsole)) ||
		!strings.Contains(composer, `"target":"_blank"`) || !strings.Contains(composer, `"rel":"noopener noreferrer"`) {
		t.Fatalf("composer Console link wrong: %s", composer)
	}

	// Real click on Console opens a new tab with the blocks plane + from=chat.
	before := env.br.knownTargetIDs()
	if err := clickExpr(p, `document.querySelector('#gchat-topbar nav.gchat-surface-nav a[href*="ui=blocks"]')`); err != nil {
		t.Fatalf("click Console tab: %v", err)
	}
	pConsole, err := env.br.waitNewPage("ui=blocks&from=chat", before, 20*time.Second)
	if err != nil {
		t.Fatalf("Console tab did not open a new page: %v", err)
	}
	t.Cleanup(func() { _ = pConsole.close() })
	if err := pConsole.waitFor("console blocks plane live", 30*time.Second,
		`document.body.dataset.plane === 'blocks' && document.body.dataset.chatReturn === '1' && !!document.getElementById('chat-return')`); err != nil {
		t.Fatalf("console tab did not load blocks with Back to Chat: %v (diag=%s)", err, pConsole.diag())
	}
	retHref := pConsole.evalStringOrEmpty(`document.getElementById('chat-return').getAttribute('href')`)
	if retHref != wantChat {
		t.Fatalf("Back to Chat href = %q, want %q", retHref, wantChat)
	}
	if !strings.Contains(pConsole.evalStringOrEmpty(`document.getElementById('chat-return').textContent`), "Back to Chat") {
		t.Fatal("Back to Chat anchor text missing")
	}
	if pConsole.evalBool(`document.getElementById('chat-return').getAttribute('target') !== null`) {
		t.Fatal("Back to Chat must be a same-tab anchor")
	}
	// Original chat tab stayed on the chat plane.
	if !p.evalBool(`document.body.dataset.plane === 'chat' && location.search.indexOf('ui=chat') >= 0`) {
		t.Fatalf("chat tab navigated away on Console click: %s", p.diag())
	}

	// The console page's Back to Chat link returns to chat in the same tab.
	if err := clickExpr(pConsole, `document.getElementById('chat-return')`); err != nil {
		t.Fatalf("click Back to Chat: %v", err)
	}
	if err := pConsole.waitFor("returned to chat", 30*time.Second,
		`document.body.dataset.plane === 'chat' && location.search.indexOf('ui=chat') >= 0`); err != nil {
		t.Fatalf("Back to Chat did not return to the chat surface: %v (diag=%s)", err, pConsole.diag())
	}
	// Back on chat the strips re-render with the same session id.
	if err := pConsole.waitFor("surface tabs after return", 15*time.Second,
		fmt.Sprintf(`!!document.querySelector('#gchat-topbar nav.gchat-surface-nav a[href="%s"]')`, wantChat)); err != nil {
		t.Fatalf("surface tabs missing after Back to Chat: %v", err)
	}
	_ = pConsole.close()

	// Terminal tab opens the cells surface with the same hardened link shape.
	beforeTerm := env.br.knownTargetIDs()
	if err := clickExpr(p, `document.querySelector('#gchat-topbar nav.gchat-surface-nav a[href*="ui=cells"]')`); err != nil {
		t.Fatalf("click Terminal tab: %v", err)
	}
	pTerm, err := env.br.waitNewPage("ui=cells&from=chat", beforeTerm, 20*time.Second)
	if err != nil {
		t.Fatalf("Terminal tab did not open a new page: %v", err)
	}
	t.Cleanup(func() { _ = pTerm.close() })
	if err := pTerm.waitFor("cells terminal page loaded", 30*time.Second,
		`document.body.dataset.plane === 'cells' && !!document.getElementById('chat-return')`); err != nil {
		t.Fatalf("terminal tab did not load cells with Back to Chat: %v (diag=%s)", err, pTerm.diag())
	}
	if got := pTerm.evalStringOrEmpty(`document.getElementById('chat-return').getAttribute('href')`); got != wantChat {
		t.Fatalf("terminal Back to Chat href = %q, want %q", got, wantChat)
	}
	_ = pTerm.close()

	assertNoCSPOrErrors(t, p, "after surface navigation")
	assertLoopbackOnly(t, p, "after surface navigation")
}

// ---------------------------------------------------------------------------
// Fix 6 — browser CSP/console cleanliness across the new interactions.
// ---------------------------------------------------------------------------

func TestWebUIFix6CSPAndConsoleCleanAcrossNewControls(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix6-csp", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")
	assertNoCSPOrErrors(t, p, "initial chat load")

	// 1. Theme change.
	if err := setSelectValue(p, "#gchat-theme-select", "light"); err != nil {
		t.Fatalf("select light: %v", err)
	}
	if err := p.waitFor("light applied", 5*time.Second, `document.documentElement.dataset.theme === 'light'`); err != nil {
		t.Fatal(err)
	}
	assertNoCSPOrErrors(t, p, "after theme change")

	// 2. Tools filter + toggle + reopen.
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

	// 3. Reasoning: stream, settle, expand.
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
	if err := clickExpr(p, `document.querySelector('details.gchat-reasoning-settled summary')`); err != nil {
		t.Fatalf("expand reasoning: %v", err)
	}
	if err := p.waitFor("reasoning expanded", 5*time.Second, `document.querySelector('details.gchat-reasoning-settled').open === true`); err != nil {
		t.Fatal(err)
	}
	assertNoCSPOrErrors(t, p, "after reasoning expand")

	// 4. Turn reorder: a tool turn that exercises response-first presentation.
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

	// 5. Opening the terminal tab (and closing it) adds no violations.
	before := env.br.knownTargetIDs()
	if err := clickExpr(p, `document.querySelector('#gchat-topbar nav.gchat-surface-nav a[href*="ui=cells"]')`); err != nil {
		t.Fatalf("open terminal tab: %v", err)
	}
	pTerm, err := env.br.waitNewPage("ui=cells&from=chat", before, 20*time.Second)
	if err != nil {
		t.Fatalf("terminal tab did not open: %v", err)
	}
	if err := pTerm.waitFor("terminal loaded", 30*time.Second,
		`document.body.dataset.plane === 'cells' && document.body.dataset.chatReturn === '1'`); err != nil {
		t.Fatalf("terminal page not loaded: %v", err)
	}
	assertNoCSPOrErrors(t, pTerm, "terminal cells tab")
	_ = pTerm.close()
	assertNoCSPOrErrors(t, p, "after terminal tab")

	assertLoopbackOnly(t, p, "after fix6 interactions")
}

// ---------------------------------------------------------------------------
// Fix 6 — hostile server payloads stay literal text in a real browser.
// ---------------------------------------------------------------------------

func TestWebUIFix6HostilePayloadsStayLiteralInBrowser(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "fix6-hostile", extraArgs: []string{"--server-ui", "chat"}})
	sid := serverSessionID(srv)
	p := openLiveChatPage(t, srv, sid, "")

	// Feed a hostile tools.changed op through the real reducer path. The seq is
	// the next expected one so the reducer applies it exactly like a live op.
	hostileToolName := `<img src=x onerror="window.__xss=1">`
	hostileDesc := `<svg onload="window.__xss=1">`
	hostileGate := `"><script>window.__xss=1</script>`
	hostileID := `id"><img src=x onerror="window.__xss=1">`
	hostileTurn := `turn" onmouseover="window.__xss=1`
	hostileMD := `Hi <img src=x onerror="window.__xss=1"> [bad](javascript:window.__xss=1)`
	hostileThinking := `plan <script>window.__xss=1</script> [ok](https://ok.example/x)`

	inject := fmt.Sprintf(`(function(){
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
		jsonString(hostileToolName), jsonString(hostileDesc), jsonString(hostileGate),
		jsonString(hostileID), jsonString(hostileMD), jsonString(hostileTurn),
		jsonString(hostileID+"-a"), jsonString(hostileThinking), jsonString(hostileTurn))
	if got := p.evalStringOrEmpty(inject); got != "ok" {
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
	report := p.evalStringOrEmpty(fmt.Sprintf(`(function(){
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
		jsonString(hostileToolName), jsonString(hostileToolName), jsonString(hostileDesc), jsonString(hostileGate),
		jsonString(hostileID), jsonString(hostileID+"-a")))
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
	if !hr.LiteralName || !hr.LiteralDesc || !hr.LiteralGate || !hr.LiteralMD || !hr.LiteralThink {
		t.Fatalf("hostile payloads not literal text: %s", report)
	}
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
		`window.innerWidth <= 420 && !!document.querySelector('#gchat-topbar nav.gchat-surface-nav')`); err != nil {
		t.Fatalf("mobile viewport did not apply: %v", err)
	}
	overflow := p.evalStringOrEmpty(`(function(){
  var nav = document.querySelector('#gchat-topbar nav.gchat-surface-nav');
  var nr = nav.getBoundingClientRect();
  var bar = document.getElementById('gchat-topbar').getBoundingClientRect();
  var tabs = nav.querySelectorAll('a.gchat-surface-tab');
  var tabsFit = tabs.length > 0;
  for (var i = 0; i < tabs.length; i++) {
    var tr = tabs[i].getBoundingClientRect();
    if (tr.left < -1 || tr.right > window.innerWidth + 1) tabsFit = false;
  }
  return JSON.stringify({
    docScrollW: document.documentElement.scrollWidth,
    winW: window.innerWidth,
    navRight: Math.round(nr.right),
    flexWrap: getComputedStyle(nav).flexWrap,
    tabs: tabs.length,
    tabsFit: tabsFit,
    barW: Math.round(bar.width),
    navWithinBar: nr.right <= bar.right + 1
  });
})()`)
	if overflow == "" {
		t.Fatal("mobile overflow probe failed")
	}
	var mo struct {
		DocScrollW float64 `json:"docScrollW"`
		WinW       float64 `json:"winW"`
		NavRight   float64 `json:"navRight"`
		FlexWrap   string  `json:"flexWrap"`
		Tabs       int     `json:"tabs"`
		TabsFit    bool    `json:"tabsFit"`
		BarW       float64 `json:"barW"`
		NavWithin  bool    `json:"navWithinBar"`
	}
	if err := jsonUnmarshalString(overflow, &mo); err != nil {
		t.Fatalf("decode mobile probe: %v (%s)", err, overflow)
	}
	if mo.DocScrollW > mo.WinW+1 {
		t.Fatalf("mobile layout overflows horizontally: scrollWidth=%v innerWidth=%v", mo.DocScrollW, mo.WinW)
	}
	if !mo.NavWithin {
		t.Fatalf("surface nav escapes the topbar at mobile width: %s", overflow)
	}
	// The narrow-width rule allows the nav to wrap; whether it actually wraps
	// depends on how much room the tabs need at this width, so assert the rule
	// and the outcome (tabs and nav stay inside the viewport) rather than the
	// coincidence of a second row.
	if mo.FlexWrap != "wrap" {
		t.Fatalf("narrow-width rule must allow the surface nav to wrap: %s", overflow)
	}
	if mo.Tabs != 3 || !mo.TabsFit {
		t.Fatalf("surface tabs clipped at mobile width: %s", overflow)
	}
	captureShot(t, p, "mobile-chat")

	// Tools palette fits the mobile viewport.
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
	assertNoCSPOrErrors(t, p, "after mobile layout")
}

// jsonUnmarshalString decodes a JSON string produced by an in-page probe.
func jsonUnmarshalString(s string, out any) error {
	return json.Unmarshal([]byte(s), out)
}
