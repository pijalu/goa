//go:build e2e

// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package chatplane

import (
	"fmt"
	"testing"
	"time"
)

const configCogMenuOpenExpr = `(function(){
  var m = document.getElementById('gchat-config-menu');
  var b = document.getElementById('gchat-config-btn');
  return !!(m && !m.hidden && b && b.getAttribute('aria-expanded') === 'true');
})()`

const configCogMenuClosedExpr = `(function(){
  var m = document.getElementById('gchat-config-menu');
  var b = document.getElementById('gchat-config-btn');
  return !!(m && m.hidden && b && b.getAttribute('aria-expanded') === 'false');
})()`

// openConfigCogMenu opens the cog dropdown with a real mouse click on
// #gchat-config-btn (if not already open) and waits until it is visible.
func openConfigCogMenu(p *page) error {
	if !p.evalBool(configCogMenuOpenExpr) {
		if err := clickExpr(p, `document.getElementById('gchat-config-btn')`); err != nil {
			return fmt.Errorf("click #gchat-config-btn: %w", err)
		}
	}
	if err := p.waitFor("cog menu visible", 5*time.Second, configCogMenuOpenExpr); err != nil {
		return fmt.Errorf("cog menu did not become visible: %w", err)
	}
	return nil
}

// closeConfigCogMenu closes the cog dropdown with Escape (or trigger click
// fallback) and waits until hidden so overlays never intercept later clicks.
func closeConfigCogMenu(p *page) error {
	if !p.evalBool(configCogMenuClosedExpr) {
		if err := p.pressEscape(); err != nil {
			return fmt.Errorf("press Escape: %w", err)
		}
		if err := p.waitFor("cog menu hidden after Escape", 3*time.Second, configCogMenuClosedExpr); err != nil {
			if cerr := clickExpr(p, `document.getElementById('gchat-config-btn')`); cerr != nil {
				return fmt.Errorf("cog menu stayed open (%v) and trigger fallback click failed: %w", err, cerr)
			}
			if err2 := p.waitFor("cog menu hidden after trigger click", 3*time.Second, configCogMenuClosedExpr); err2 != nil {
				return fmt.Errorf("cog menu did not close: %w", err2)
			}
		}
	}
	return nil
}

func setSelectValueRaw(p *page, sel, value string) error {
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

// setThemeSelectViaCogMenu drives the Theme <select> through its real home in
// the cog dropdown: open menu with real mouse on cog, set value + change event,
// then close menu so subsequent real-mouse clicks never hit an open overlay.
func setThemeSelectViaCogMenu(p *page, value string) error {
	if err := openConfigCogMenu(p); err != nil {
		return err
	}
	if err := setSelectValueRaw(p, "#gchat-theme-select", value); err != nil {
		_ = closeConfigCogMenu(p)
		return err
	}
	return closeConfigCogMenu(p)
}

func assertCogMenuDropdownGeometry(t *testing.T, p *page) {
	t.Helper()
	msg := p.evalStringOrEmpty(`(function(){
  var bar = document.getElementById('gchat-topbar');
  var m = document.getElementById('gchat-config-menu');
  if (!bar || !m || m.hidden) return 'menu missing or hidden';
  if (bar.contains(m)) return 'menu must not be inside #gchat-topbar';
  if (!document.querySelector('.gchat-main').contains(m)) return 'menu must live under .gchat-main';
  var br = bar.getBoundingClientRect();
  var mr = m.getBoundingClientRect();
  if (mr.width < 100 || mr.height < 60) return 'menu box too small: ' + mr.width + 'x' + mr.height;
  if (mr.top < br.bottom - 1) return 'menu overlaps topbar: menuTop=' + mr.top + ' barBottom=' + br.bottom;
  if (mr.left < 0 || mr.right > window.innerWidth + 1) return 'menu escapes viewport horizontally: ' + mr.left + '..' + mr.right;
  return '';
})()`)
	if msg != "" {
		t.Fatalf("cog menu geometry: %s", msg)
	}
}

func assertCogMenuConfigDialogFlow(t *testing.T, p *page, draft string) {
	t.Helper()
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("open cog menu: %v", err)
	}
	assertCogMenuDropdownGeometry(t, p)
	shotMenu := captureShot(t, p, "config-cog-menu-open")
	t.Logf("cog menu open screenshot: %s", shotMenu)

	if err := clickExpr(p, `document.getElementById('gchat-config-open-cmd')`); err != nil {
		t.Fatalf("click /config item: %v", err)
	}
	if err := p.waitFor("cog menu closed after /config click", 5*time.Second, configCogMenuClosedExpr); err != nil {
		t.Fatalf("cog menu did not close on /config click: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-input').value`); got != draft {
		t.Fatalf("composer draft changed after /config click: %q", got)
	}
	if err := p.waitFor("/config Settings selector modal", 15*time.Second,
		`!!document.querySelector('dialog[open] .gchat-option-main[data-option-value="profile"]') &&
		 !!document.querySelector('dialog[open] .gchat-option-main[data-option-value="model"]')`); err != nil {
		t.Fatalf("/config selector dialog did not open: %v\ndiag=%s", err, p.diag())
	}
	if msg := p.evalStringOrEmpty(`(function(){
  var d = document.querySelector('dialog[open]');
  if (!d) return 'dialog missing';
  var dels = d.querySelectorAll('button[aria-label^="Delete "]');
  if (dels.length !== 0) return 'unexpected Delete buttons on /config root: ' + dels.length;
  if (d.querySelector('button[aria-label="Add item"]')) return 'unexpected Add item button on /config root';
  return '';
})()`); msg != "" {
		t.Fatalf("/config Settings dialog must not show bogus delete/add controls: %s", msg)
	}
	shotDlg := captureShot(t, p, "config-cog-command-dialog")
	t.Logf("/config dialog screenshot: %s", shotDlg)
}

func assertCogMenuClosesAndKeepsDraft(t *testing.T, p *page, draft string) {
	t.Helper()
	p.pressEscape()
	if err := p.waitFor("/config dialog closed", 5*time.Second, `!document.querySelector('dialog[open]')`); err != nil {
		t.Fatalf("/config dialog did not close on Escape: %v", err)
	}
	if got := p.evalStringOrEmpty(`document.getElementById('gchat-input').value`); got != draft {
		t.Fatalf("composer draft lost after closing /config dialog: %q", got)
	}

	// Outside pointerdown on composer closes a freshly opened cog menu.
	if err := openConfigCogMenu(p); err != nil {
		t.Fatalf("reopen cog menu: %v", err)
	}
	if err := p.click("#gchat-input"); err != nil {
		t.Fatalf("click composer outside cog menu: %v", err)
	}
	if err := p.waitFor("cog menu closed by outside click", 5*time.Second, configCogMenuClosedExpr); err != nil {
		t.Fatalf("outside click did not close cog menu: %v", err)
	}
}

// TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft proves end to end in
// headless Chromium that the title-bar cog opens #gchat-config-menu outside the
// topbar, its /config item dispatches /config (opening the Settings selector
// dialog) without clearing the composer draft, and Escape/outside click close it.
func TestWebUIConfigCogMenuRunsConfigWithoutClearingDraft(t *testing.T) {
	srv := newTestServer(t, serverSpec{label: "config-cog", extraArgs: []string{"--server-ui", "chat"}})
	p := openLiveChatPage(t, srv, "", "")
	p.bringToFront()

	assertTitlebarIconsPaint(t, p)
	if !p.evalBool(`(function(){
  var bar = document.getElementById('gchat-topbar');
  var sb = document.getElementById('gchat-sidebar');
  return bar.contains(document.getElementById('gchat-config-btn')) &&
    bar.contains(document.getElementById('gchat-tools-btn')) &&
    bar.contains(document.getElementById('gchat-diagnostics-btn')) &&
    bar.querySelectorAll('select').length === 0 &&
    !sb.querySelector('.gchat-sidebar-controls-section') &&
    !!document.getElementById('gchat-status-bar').querySelector('#gchat-plugin-segments');
})()`) {
		t.Fatalf("topbar/sidebar chrome layout mismatch: %s", p.diag())
	}

	const draft = "keep this draft while running config"
	if err := p.typeInto("#gchat-input", draft); err != nil {
		t.Fatalf("typeInto draft: %v", err)
	}
	assertCogMenuConfigDialogFlow(t, p, draft)
	assertCogMenuClosesAndKeepsDraft(t, p, draft)
	assertNoCSPOrErrors(t, p, "after cog menu /config flow")
}
