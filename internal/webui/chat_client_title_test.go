// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"io/fs"
	"strings"
	"testing"
)

// TestChatShellTitlesGoaWithIcon pins the shell title ("goa" + gopher icon
// favicon) and the main-panel topbar wordmark: the top of the chat is the
// product name, lowercase, with the mascot (issue 9 — always visible, never
// inside the collapsible sidebar).
func TestChatShellTitlesGoaWithIcon(t *testing.T) {
	t.Parallel()
	shell := chatHTMLTemplateText
	if !strings.Contains(shell, "<title>goa</title>") {
		t.Errorf("chat.html must title the page \"goa\"")
	}
	if !strings.Contains(shell, `rel="icon"`) || !strings.Contains(shell, "goa-icon.png") {
		t.Errorf("chat.html must link the gopher favicon goa-icon.png")
	}

	ui, err := fs.ReadFile(chatStaticAssets, "assets/chat-ui.js")
	if err != nil {
		t.Fatalf("read chat-ui.js: %v", err)
	}
	js := string(ui)
	for _, needle := range []string{
		`"gchat-topbar-title"`,
		`"gchat-topbar-logo"`,
		`"/assets/goa-icon.png"`,
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("chat-ui.js topbar wordmark missing %q", needle)
		}
	}
}

// TestGoaIconAssetServed pins that the gopher icon is on the chat static
// allowlist, served as image/png, and hashed into the asset version so a new
// binary busts browser caches.
func TestGoaIconAssetServed(t *testing.T) {
	t.Parallel()
	data, ctype, ok := NewChatHTMLPage().Asset("goa-icon.png")
	if !ok {
		t.Fatalf("goa-icon.png must be served from the chat asset allowlist")
	}
	if ctype != "image/png" {
		t.Errorf("goa-icon.png content type = %q, want image/png", ctype)
	}
	if len(data) == 0 {
		t.Errorf("goa-icon.png must not be empty")
	}
	// PNG magic bytes.
	if len(data) < 8 || data[0] != 0x89 || data[1] != 'P' || data[2] != 'N' || data[3] != 'G' {
		t.Errorf("goa-icon.png is not a PNG file")
	}
	// The favicon must also be reachable through the page data FS the asset
	// version hashes over, so ?v= changes when the icon changes.
	if _, err := fs.ReadFile(chatStaticAssets, "assets/goa-icon.png"); err != nil {
		t.Errorf("goa-icon.png must live in the embedded assets FS: %v", err)
	}
}

// TestTopbarShowsLowercaseGoa drives the real scripts: the main-panel topbar
// carries the "goa" wordmark (lowercase) with the gopher logo img in front,
// and the sidebar no longer duplicates the brand.
func TestTopbarShowsLowercaseGoa(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  var title = doc.getElementById("gchat-topbar-title");
  if (!title) return T.fail("topbar title missing");
  var bar = doc.getElementById("gchat-topbar");
  if (!bar || !bar.contains(title)) return T.fail("wordmark must live in the main topbar");
  var sb = doc.getElementById("gchat-sidebar");
  if (sb && sb.contains(title)) return T.fail("wordmark must not live in the sidebar");
  if (title.textContent !== "goa") return T.fail("topbar wordmark must be lowercase goa, got " + JSON.stringify(title.textContent));
  var logo = title.querySelector("img.gchat-topbar-logo");
  if (!logo) return T.fail("gopher logo img missing");
  if (logo.getAttribute("src").indexOf("/assets/goa-icon.png") !== 0) return T.fail("logo must point at /assets/goa-icon.png, got " + logo.getAttribute("src"));
  if (logo.getAttribute("aria-hidden") !== "true") return T.fail("logo must be aria-hidden decorative");
  return T.ok();
  `)
}
