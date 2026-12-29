//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

// TestWebUIModelSelectListsConfiguredModelsAndSwitches drives the shipped model
// control — the status-bar model summary button opening the model picker — in a
// real headless browser with real mouse clicks. The fixture configures two
// models; the picker must list both from the seed model.changed op, staging a
// row must not send model.select until confirmed, and confirming must switch
// the session model and summary text to the second model.
func TestWebUIModelSelectListsConfiguredModelsAndSwitches(t *testing.T) {
	srv := newTestServer(t, serverSpec{
		label:     "model-select",
		extraArgs: []string{"--server-ui", "chat"},
		extraModels: []map[string]any{{
			"id": "mock-chat-2", "provider": "mock", "model": "mock-chat-2",
			"name": "Mock Chat Two", "thinking_level": "off", "context_window": 20000,
		}},
	})
	p := openLiveChatPage(t, srv, "", "")
	p.bringToFront()

	waitSummaryModel(t, p, "mock-chat")
	openModelPickerViaSummary(t, p)
	assertPickerListsModels(t, p, "mock-chat")
	captureShot(t, p, "model-picker-initial")

	stagePickerModel(t, p, "mock-chat-2")
	if n := sentModelSelectCount(p); n != 0 {
		t.Fatalf("staging a picker row sent model.select %d times, want 0", n)
	}

	confirmPickerSelection(t, p)
	waitSummaryModel(t, p, "mock-chat-2")
	if n := sentModelSelectCount(p); n != 1 {
		t.Fatalf("confirm sent model.select %d times, want 1: %s", n,
			p.evalStringOrEmpty(`JSON.stringify((window.__w5 && window.__w5.sent) || [])`))
	}
	if !p.evalBool(`(function(){
    var st = GoaChat.getState();
    return !!(st && Array.isArray(st.availableModels) && st.availableModels.length === 2);
  })()`) {
		t.Fatalf("post-switch catalogue lost configured models: %s",
			p.evalStringOrEmpty(`JSON.stringify(GoaChat.getState().availableModels)`))
	}

	// Reopening after the switch still lists both models with the new model active.
	openModelPickerViaSummary(t, p)
	assertPickerListsModels(t, p, "mock-chat-2")
	if err := p.click("dialog.gchat-modal[open] .gchat-picker-cancel"); err != nil {
		t.Fatalf("cancel picker: %v", err)
	}
	if err := p.waitFor("picker closed after cancel", 5*time.Second,
		`!document.querySelector('dialog.gchat-modal[open]')`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
	if n := sentModelSelectCount(p); n != 1 {
		t.Fatalf("cancel sent an extra model.select: count=%d", n)
	}
	captureShot(t, p, "model-summary-after-switch")

	assertModelSummarySingleLineLayout(t, p)

	assertNoCSPOrErrors(t, p, "after model summary picker switch")
	assertLoopbackOnly(t, p, "after model summary picker switch")
}

func waitSummaryModel(t *testing.T, p *page, modelID string) {
	t.Helper()
	p.bringToFront()
	expr := `(function(){
    var btn = document.getElementById('gchat-model-summary');
    var line = document.getElementById('gchat-model-line');
    return !!(btn && line && line.textContent.indexOf(` + jsonString(modelID) + `) !== -1);
  })()`
	if err := p.waitFor("model summary shows "+modelID, 15*time.Second, expr); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
}

func openModelPickerViaSummary(t *testing.T, p *page) {
	t.Helper()
	if err := p.click("#gchat-model-summary"); err != nil {
		t.Fatalf("click model summary button: %v", err)
	}
	if err := p.waitFor("model picker open with rows", 10*time.Second,
		`!!document.querySelector('dialog.gchat-modal[open] #gchat-picker-list .gchat-picker-item')`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
}

// assertPickerListsModels checks the decoded picker rows: exactly the two
// configured models in config order with labels/providers, and only activeID
// carrying the active check.
func assertPickerListsModels(t *testing.T, p *page, activeID string) {
	t.Helper()
	shape := p.evalStringOrEmpty(`(function(){
    var rows = document.querySelectorAll('dialog.gchat-modal[open] #gchat-picker-list .gchat-picker-item');
    var out = [];
    for (var i = 0; i < rows.length; i++) {
      var name = rows[i].querySelector('.gchat-picker-item-name');
      out.push({
        model: rows[i].getAttribute('data-model'),
        provider: rows[i].getAttribute('data-provider'),
        label: name ? name.textContent : '',
        active: rows[i].classList.contains('is-active') && rows[i].getAttribute('aria-selected') === 'true'
      });
    }
    return JSON.stringify(out);
  })()`)
	var rows []struct {
		Model    string `json:"model"`
		Provider string `json:"provider"`
		Label    string `json:"label"`
		Active   bool   `json:"active"`
	}
	if err := json.Unmarshal([]byte(shape), &rows); err != nil {
		t.Fatalf("decode picker rows: %v (%s)", err, shape)
	}
	if len(rows) != 2 {
		t.Fatalf("picker rows = %+v, want 2 configured models", rows)
	}
	if rows[0].Model != "mock-chat" || rows[1].Model != "mock-chat-2" {
		t.Fatalf("picker model order = %q, %q, want mock-chat then mock-chat-2", rows[0].Model, rows[1].Model)
	}
	if rows[1].Label != "Mock Chat Two" || rows[0].Provider != "mock" || rows[1].Provider != "mock" {
		t.Fatalf("picker labels/providers wrong: %+v", rows)
	}
	activeCount := 0
	for _, r := range rows {
		if r.Active {
			activeCount++
			if r.Model != activeID {
				t.Fatalf("active picker row = %q, want %q (%+v)", r.Model, activeID, rows)
			}
		}
	}
	if activeCount != 1 {
		t.Fatalf("picker must mark exactly one active row, got %d (%+v)", activeCount, rows)
	}
}

func stagePickerModel(t *testing.T, p *page, modelID string) {
	t.Helper()
	if err := p.click(`#gchat-picker-list .gchat-picker-item[data-model="` + modelID + `"]`); err != nil {
		t.Fatalf("click picker row %s: %v", modelID, err)
	}
	expr := `(function(){
    var r = document.querySelector('#gchat-picker-list .gchat-picker-item[data-model="` + modelID + `"]');
    return !!(r && r.classList.contains('is-active'));
  })()`
	if err := p.waitFor("picker row staged "+modelID, 5*time.Second, expr); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
}

func confirmPickerSelection(t *testing.T, p *page) {
	t.Helper()
	if err := p.click("dialog.gchat-modal[open] .gchat-picker-confirm"); err != nil {
		t.Fatalf("click picker confirm: %v", err)
	}
	if err := p.waitFor("picker closed after confirm", 10*time.Second,
		`!document.querySelector('dialog.gchat-modal[open]')`); err != nil {
		t.Fatalf("%v\ndiag=%s", err, p.diag())
	}
}

func sentModelSelectCount(p *page) int {
	n, err := strconv.Atoi(p.evalStringOrEmpty(`(function(){
    var all = (window.__w5 && window.__w5.sent) || [], n = 0;
    for (var i = 0; i < all.length; i++) if (all[i] && all[i].kind === 'model.select') n++;
    return String(n);
  })()`))
	if err != nil {
		return -1
	}
	return n
}
