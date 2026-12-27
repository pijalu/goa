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
	if err := p.click("#gchat-input"); err != nil {
		t.Fatalf("click composer: %v", err)
	}
	if err := p.insertText("/model"); err != nil {
		t.Fatalf("insertText /model: %v", err)
	}
	if err := p.waitFor("composer holds /model", 5*time.Second,
		`document.getElementById('gchat-input').value === '/model'`); err != nil {
		t.Fatal(err)
	}

	// 2. Press Enter like a user. The first Enter accepts the slash-completion
	//    popup when it is open; the next Enter submits the composer line.
	submitted := false
	for attempt := 0; attempt < 3 && !submitted; attempt++ {
		if err := p.pressEnter(); err != nil {
			t.Fatalf("press Enter (%d): %v", attempt, err)
		}
		time.Sleep(400 * time.Millisecond)
		submitted = p.evalBool(`!!document.querySelector('dialog[open] .gchat-option-main')`)
	}

	// 3. The model selector modal must be open with real options.
	if !submitted {
		t.Fatalf("submitting /model did not open the model selector modal: diag=%s", p.diag())
	}
	if err := p.waitFor("model selector modal with options", 10*time.Second,
		`(function(){
  var d = document.querySelector('dialog[open]');
  if (!d) return false;
  var opts = d.querySelectorAll('.gchat-option-main');
  return opts.length > 0;
})()`); err != nil {
		t.Fatalf("model selector modal did not render options: %v\ndiag=%s", err, p.diag())
	}

	// 4. The pending interaction must be a selector whose title names the model.
	kind := firstPendingKind(p)
	if kind != "selector" {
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

	// 5. Nothing was sent to the agent: no completion request, no user message
	//    carrying the slash line, no optimistic bubble.
	time.Sleep(500 * time.Millisecond)
	if after := env.mock.completionRequests(); after != beforeCompletions {
		t.Fatalf("agent received %d completion request(s) after /model, want 0", after-beforeCompletions)
	}
	if p.evalBool(`(function(){
  var st = GoaChat.getState();
  if (!st) return false;
  if (Array.isArray(st.optimisticItems) && st.optimisticItems.length > 0) return true;
  var items = Array.isArray(st.items) ? st.items : [];
  for (var i = 0; i < items.length; i++) {
    var it = items[i] || {};
    if (it.kind === 'user' && typeof it.text === 'string' && it.text.indexOf('/model') >= 0) return true;
  }
  return false;
})()`) {
		t.Fatalf("/model leaked to the agent transcript (diag=%s)", p.diag())
	}

	// 6. Escape closes the selector and leaves the composer usable.
	p.pressEscape()
	if err := p.waitFor("selector modal closed on Escape", 5*time.Second,
		`!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("selector modal did not close on Escape: %v", err)
	}
}
