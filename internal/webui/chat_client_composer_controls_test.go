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
  var persona = doc.getElementById("gchat-mode-select");
  var toolbar = doc.querySelector(".gchat-composer-toolbar");
  if (!persona || persona.getAttribute("aria-label") !== "Persona" || !toolbar || !toolbar.contains(persona)) return T.fail("persona selector must live in composer toolbar");
  var personaWrap = persona.closest(".gchat-persona");
  if (!personaWrap || !toolbar.contains(personaWrap)) return T.fail("persona selector must sit in a labeled persona group");
  var personaLabel = personaWrap.querySelector(".gchat-persona-label");
  if (!personaLabel || personaLabel.textContent !== "Persona") return T.fail("persona group must show a visible Persona label");
  if (doc.getElementById("gchat-busy-mode")) return T.fail("steering when-busy dropdown must be removed from the composer");
  var tools = doc.getElementById("gchat-tools-btn");
  var diag = doc.getElementById("gchat-diagnostics-btn");
  if (!tools || !tools.querySelector("svg") || !diag || !diag.querySelector("svg")) return T.fail("config and diagnostics must remain compact icon buttons");
  return T.ok();
  `)
}
