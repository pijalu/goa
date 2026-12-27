//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"encoding/json"
	"testing"
	"time"
)

// TestWebUIModelSelectListsConfiguredModelsAndSwitches drives bugs.md item 9 in
// a real headless browser: the fixture configures two models, so the topbar
// Model select must list both from the seed model.changed op, and picking the
// second must send model.select and settle on the switched model.
func TestWebUIModelSelectListsConfiguredModelsAndSwitches(t *testing.T) {
	srv := newTestServer(t, serverSpec{
		label:     "model-select",
		extraArgs: []string{"--server-ui", "chat"},
		extraModels: []map[string]any{{
			"id": "mock-chat-2", "provider": "mock", "model": "mock-chat-2",
			"name": "Mock Chat Two", "thinking_level": "off",
		}},
	})
	p := openLiveChatPage(t, srv, "", "")

	if err := p.waitFor("model select lists both configured models", 10*time.Second,
		`(function(){ var s = document.getElementById('gchat-model-select'); return !!s && s.querySelectorAll('option').length === 2; })()`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}

	assertModelSelectShape(t, p)

	// Switch to the second configured model through the real select control.
	if _, err := p.eval(`(function(){
  var s = document.getElementById('gchat-model-select');
  s.value = 'mock-chat-2';
  s.dispatchEvent(new Event('change', { bubbles: true }));
  return true;
})()`); err != nil {
		t.Fatalf("drive model select: %v", err)
	}
	if err := p.waitFor("model switch applied", 10*time.Second,
		`(function(){
  var st = GoaChat.getState();
  var s = document.getElementById('gchat-model-select');
  return !!(st && st.model && st.model.model === 'mock-chat-2' && s && s.value === 'mock-chat-2');
})()`); err != nil {
		t.Fatalf("model switch did not settle on mock-chat-2: %v\ndiag=%s", err, p.diag())
	}

	if !p.evalBool(`(window.__w5 && window.__w5.sent || []).some(function(s){ return s && s.kind === 'model.select'; })`) {
		t.Fatalf("browser sent no model.select action: %s",
			p.evalStringOrEmpty(`JSON.stringify((window.__w5 && window.__w5.sent) || [])`))
	}
	if n := p.evalStringOrEmpty(`(function(){
  var all = (window.__w5 && window.__w5.sent) || [], n = 0;
  for (var i = 0; i < all.length; i++) if (all[i] && all[i].kind === 'model.select') n++;
  return String(n);
})()`); n != "1" {
		t.Fatalf("model.select sent %q times, want 1", n)
	}

	// The switched model.changed op still carries the full configured catalogue.
	if !p.evalBool(`(function(){
  var st = GoaChat.getState();
  var s = document.getElementById('gchat-model-select');
  return !!(st && Array.isArray(st.availableModels) && st.availableModels.length === 2 &&
    s && s.querySelectorAll('option').length === 2 && s.value === 'mock-chat-2');
})()`) {
		t.Fatalf("post-switch model select lost configured models: %s",
			p.evalStringOrEmpty(`(function(){ var st = GoaChat.getState(); var s = document.getElementById('gchat-model-select'); return JSON.stringify({ avail: st && st.availableModels, value: s && s.value, opts: s ? s.querySelectorAll('option').length : -1 }); })()`))
	}

	assertNoCSPOrErrors(t, p, "after model select switch")
	assertLoopbackOnly(t, p, "after model select switch")
}

// assertModelSelectShape proves the Model select renders exactly the two
// configured models in config order, with the configured label and the first
// model selected, decoded from the live DOM.
func assertModelSelectShape(t *testing.T, p *page) {
	t.Helper()
	shape := p.evalStringOrEmpty(`(function(){
  var s = document.getElementById('gchat-model-select');
  var opts = s.querySelectorAll('option');
  var out = [];
  for (var i = 0; i < opts.length; i++) out.push({ value: opts[i].value, label: opts[i].textContent });
  return JSON.stringify({ value: s.value, options: out });
})()`)
	var got struct {
		Value   string `json:"value"`
		Options []struct {
			Value string `json:"value"`
			Label string `json:"label"`
		} `json:"options"`
	}
	if err := json.Unmarshal([]byte(shape), &got); err != nil {
		t.Fatalf("decode model select shape: %v (%s)", err, shape)
	}
	if len(got.Options) != 2 {
		t.Fatalf("model select options = %+v, want 2 configured models", got.Options)
	}
	if got.Options[0].Value != "mock-chat" || got.Options[1].Value != "mock-chat-2" {
		t.Fatalf("model select values = %+v, want mock-chat then mock-chat-2", got.Options)
	}
	if got.Options[1].Label != "Mock Chat Two" {
		t.Fatalf("model select second label = %q, want %q", got.Options[1].Label, "Mock Chat Two")
	}
	if got.Value != "mock-chat" {
		t.Fatalf("model select initial value = %q, want %q", got.Value, "mock-chat")
	}
}
