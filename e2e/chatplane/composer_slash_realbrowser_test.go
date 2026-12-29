//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later

package chatplane

import (
	"strings"
	"testing"
	"time"
)

// TestComposerSlashModelRealKeysOpensSelector is the real-browser regression
// test for the WebUI composer slash-routing bug: typing `/model` into
// #gchat-input with real keystrokes and submitting must dispatch command.run,
// which opens the model selector modal (an interaction.requested selector) —
// the text must never reach the agent as a prompt.submit.
//
// Not parallel: it compares the shared mock LLM's request counter before and
// after the submit, so no other test may drive completions during its window.
func TestComposerSlashModelRealKeysOpensSelector(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "composer-slash-model", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, serverSessionID(srv), "")
	p.bringToFront()

	beforeCompletions := env.mock.completionRequests()

	// 1. Real keyboard input into the composer.
	typeIntoComposer(t, p, "/model")

	// 2. Press Enter like a user until the slash command ran and opened its
	//    selector modal.
	if !pressEnterUntilSelectorModalOpens(t, p) {
		t.Fatalf("submitting /model did not open the model selector modal: diag=%s", p.diag())
	}

	// 3. The model selector modal is open with real options and a title naming
	//    the model.
	assertModelSelectorModal(t, p)

	// 4. Nothing was sent to the agent: no completion request, no user message
	//    carrying the slash line, no optimistic bubble.
	time.Sleep(500 * time.Millisecond)
	if after := env.mock.completionRequests(); after != beforeCompletions {
		t.Fatalf("agent received %d completion request(s) after /model, want 0", after-beforeCompletions)
	}
	assertNoUserTurnCarries(t, p, "/model")

	// 5. Escape closes the selector and leaves the composer usable.
	p.pressEscape()
	if err := p.waitFor("selector modal closed on Escape", 5*time.Second,
		`!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("selector modal did not close on Escape: %v", err)
	}
}

// typeIntoComposer focuses the chat composer and inserts line with real
// keyboard input, then waits until the composer holds it.
func typeIntoComposer(t *testing.T, p *page, line string) {
	t.Helper()
	if err := p.click("#gchat-input"); err != nil {
		t.Fatalf("click composer: %v", err)
	}
	if err := p.insertText(line); err != nil {
		t.Fatalf("insertText %s: %v", line, err)
	}
	if err := p.waitFor("composer holds "+line, 5*time.Second,
		`document.getElementById('gchat-input').value === `+jsonString(line)); err != nil {
		t.Fatal(err)
	}
}

// pressEnterUntilSelectorModalOpens presses Enter like a user: the first Enter
// accepts the slash-completion popup when it is open, the next submits the
// composer line. Reports whether a selector modal ended up open.
func pressEnterUntilSelectorModalOpens(t *testing.T, p *page) bool {
	t.Helper()
	opened := false
	for attempt := 0; attempt < 3 && !opened; attempt++ {
		if err := p.pressEnter(); err != nil {
			t.Fatalf("press Enter (%d): %v", attempt, err)
		}
		time.Sleep(400 * time.Millisecond)
		opened = p.evalBool(`!!document.querySelector('dialog[open] .gchat-option-main')`)
	}
	return opened
}

// assertModelSelectorModal proves the open modal is a selector carrying
// options and a title that names the model.
func assertModelSelectorModal(t *testing.T, p *page) {
	t.Helper()
	if err := p.waitFor("model selector modal with options", 10*time.Second,
		`(function(){
  var d = document.querySelector('dialog[open]');
  if (!d) return false;
  var opts = d.querySelectorAll('.gchat-option-main');
  return opts.length > 0;
})()`); err != nil {
		t.Fatalf("model selector modal did not render options: %v\ndiag=%s", err, p.diag())
	}
	if kind := firstPendingKind(p); kind != "selector" {
		t.Fatalf("pending interaction kind = %q, want selector (diag=%s)", kind, p.diag())
	}
	title := p.evalStringOrEmpty(`(function(){ var m = GoaChat.getState().pendingInteractions; var v = Array.from(m.values()); return v.length && v[0] ? (v[0].title || '') : ''; })()`)
	if !strings.Contains(strings.ToLower(title), "model") {
		t.Fatalf("selector title = %q, want it to mention the model", title)
	}
	optCount, _ := p.eval(`document.querySelectorAll('dialog[open] .gchat-option-main').length`)
	if n, _ := optCount.(float64); n < 1 {
		t.Fatalf("selector modal has no options, got %v", optCount)
	}
}

// systemItemHas builds a JS predicate: some rendered chat item (system/command
// kind) carries needle in its markdown.
func systemItemHas(needle string) string {
	return `(function(){
  var st = GoaChat.getState();
  if (!st || !Array.isArray(st.items)) return false;
  for (var i = 0; i < st.items.length; i++) {
    var it = st.items[i] || {};
    if ((it.kind === 'system' || it.kind === 'command') &&
        typeof it.markdown === 'string' && it.markdown.indexOf(` + jsonString(needle) + `) >= 0) return true;
  }
  return false;
})()`
}

// submitSlashLineInComposer types line into the live composer with real
// keyboard input and presses Enter like a user: a first Enter may accept the
// slash-completion popup, the next one submits the line. Returns whether the
// command echoed into the transcript (`> line` system item), which proves the
// composer dispatched command.run rather than a prompt.
func submitSlashLineInComposer(t *testing.T, p *page, line string) bool {
	t.Helper()
	if err := p.typeInto("#gchat-input", line); err != nil {
		t.Fatalf("typeInto composer: %v", err)
	}
	if err := p.waitFor("composer holds the slash line", 5*time.Second,
		`document.getElementById('gchat-input').value === `+jsonString(line)); err != nil {
		t.Fatal(err)
	}
	echoNeedle := "> " + line
	dispatched := false
	for attempt := 0; attempt < 3 && !dispatched; attempt++ {
		if err := p.pressEnter(); err != nil {
			t.Fatalf("press Enter (%d): %v", attempt, err)
		}
		time.Sleep(400 * time.Millisecond)
		dispatched = p.evalBool(systemItemHas(echoNeedle))
	}
	return dispatched
}

// assertModelSawNoTraffic fails when the mock LLM received any completion
// request (and hence any user prompt) in the window that started at
// beforeCompletions / beforeLog.
func assertModelSawNoTraffic(t *testing.T, beforeCompletions, beforeLog int, line string) {
	t.Helper()
	prompts := loggedUserTexts(env.mock.logSince(beforeLog))
	if after := env.mock.completionRequests(); after != beforeCompletions {
		t.Fatalf("agent received %d completion request(s) after %q, want 0 (prompts=%q)",
			after-beforeCompletions, line, prompts)
	}
	if len(prompts) != 0 {
		t.Fatalf("model received %d prompt(s) after %q: %q", len(prompts), line, prompts)
	}
}

// assertNoUserTurnCarries reports whether the transcript holds a user turn (or
// an optimistic bubble) carrying line.
func assertNoUserTurnCarries(t *testing.T, p *page, line string) {
	t.Helper()
	leaked := p.evalBool(`(function(){
  var st = GoaChat.getState();
  if (!st) return false;
  if (Array.isArray(st.optimisticItems) && st.optimisticItems.length > 0) return true;
  var items = Array.isArray(st.items) ? st.items : [];
  for (var i = 0; i < items.length; i++) {
    var it = items[i] || {};
    if (it.kind !== 'user') continue;
    var txt = (typeof it.markdown === 'string' ? it.markdown : '') + '' +
              (typeof it.text === 'string' ? it.text : '');
    if (txt.indexOf(` + jsonString(line) + `) >= 0) return true;
  }
  return false;
})()`)
	if leaked {
		t.Fatalf("%q leaked into the transcript as a user turn (diag=%s)", line, p.diag())
	}
}

// assertPlainPromptReachedModel checks that the plain prompt was delivered to
// the mock LLM and that no completion request in the window carried the slash
// line.
func assertPlainPromptReachedModel(t *testing.T, beforeCompletions, beforeLog int, plain, line string) {
	t.Helper()
	if after := env.mock.completionRequests(); after <= beforeCompletions {
		t.Fatalf("plain prompt %q produced no completion request (before=%d after=%d)",
			plain, beforeCompletions, after)
	}
	prompts := loggedUserTexts(env.mock.logSince(beforeLog))
	sawPlain := false
	for _, pr := range prompts {
		if strings.Contains(pr, line) {
			t.Fatalf("a completion request carried the slash line %q: %q", line, pr)
		}
		if strings.Contains(pr, plain) {
			sawPlain = true
		}
	}
	if !sawPlain {
		t.Fatalf("no logged completion request carried the plain prompt %q: %q", plain, prompts)
	}
}

// TestComposerSlashSessionNeverReachesModel is the headless-browser regression
// test for the composer slash-routing bug: a slash command typed into the live
// composer must never be forwarded to the model as a prompt, while the plain
// prompt that follows is still submitted normally.
//
// Not parallel: it compares the shared mock LLM's request counter and request
// log slice before and after, so no other test may drive completions inside
// its window.
func TestComposerSlashSessionNeverReachesModel(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "composer-slash-nomodel", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, serverSessionID(srv), "")
	p.bringToFront()

	const slashLine = "/session:list"
	beforeCompletions := env.mock.completionRequests()
	beforeLog := env.mock.logSize()

	// 1. Real keyboard input of the slash command, submitted like a user.
	dispatched := submitSlashLineInComposer(t, p, slashLine)

	// 2. Nothing reached the model: no completion request at all, hence none
	//    carrying the slash text.
	time.Sleep(500 * time.Millisecond)
	assertModelSawNoTraffic(t, beforeCompletions, beforeLog, slashLine)

	// 3. The line really ran as a command: its echo and its output are in the
	//    transcript (proves the composer dispatched command.run, not a prompt).
	if !dispatched {
		t.Fatalf("submitting %q did not echo as a command (diag=%s)\nitems=%s", slashLine, p.diag(),
			p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().items)`))
	}
	if err := p.waitFor("command output rendered", 10*time.Second,
		`(function(){ return `+systemItemHas("No saved sessions found.")+` || `+systemItemHas("Available sessions:")+`; })()`); err != nil {
		t.Fatalf("slash command produced no output in the transcript: %v\ndiag=%s", err, p.diag())
	}

	// 4. The slash line is not in the transcript as a user turn, and no
	//    optimistic user bubble was created for it.
	assertNoUserTurnCarries(t, p, slashLine)

	// 5. A plain follow-up prompt is still submitted and answered normally, and
	//    it is the only traffic the model got — with no request carrying the
	//    slash text anywhere in the window.
	plain := "AFTER-SLASH-PLAIN-PROMPT-" + randHex16()[:8]
	sendPromptAndWaitText(t, p, plain, "DEFAULT-MOCK-OK", 30*time.Second)
	assertPlainPromptReachedModel(t, beforeCompletions, beforeLog, plain, slashLine)
}
