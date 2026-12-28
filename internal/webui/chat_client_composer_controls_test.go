// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestComposerOmitsObsoleteCommandButton(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var doc = window.document, T = window.__t;
  if (doc.getElementById("gchat-command-btn")) return T.fail("obsolete command button must be removed");
  if (!doc.getElementById("gchat-input")) return T.fail("composer input must remain available for slash commands");
  // Persona moved to the sidebar status block next to autonomy (W3): it must
  // not live in the composer toolbar and keeps no visible label.
  var toolbar = doc.querySelector(".gchat-composer-toolbar");
  var persona = doc.getElementById("gchat-mode-select");
  if (!persona || persona.getAttribute("aria-label") !== "Persona") return T.fail("persona selector missing");
  if (toolbar && toolbar.contains(persona)) return T.fail("persona selector must not live in the composer toolbar");
  if (persona.closest(".gchat-persona") || doc.querySelector(".gchat-persona-label")) {
    return T.fail("persona selector must keep no labeled persona group");
  }
  if (doc.getElementById("gchat-busy-mode")) return T.fail("steering when-busy dropdown must be removed from the composer");
  var tools = doc.getElementById("gchat-tools-btn");
  var diag = doc.getElementById("gchat-diagnostics-btn");
  if (!tools || !tools.querySelector("svg") || !diag || !diag.querySelector("svg")) return T.fail("config and diagnostics must remain compact icon buttons");
  return T.ok();
  `)
}
