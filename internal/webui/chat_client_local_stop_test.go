// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

// TestLocalStopMarksLiveStateAndShowsStoppingFeedback pins that clicking Stop
// during a busy turn records stoppingLocal on the live controller state (not a
// stale pre-sendAction clone) and immediately reflects Stopping generation on
// the Stop button and the composer spinner status text.
func TestLocalStopMarksLiveStateAndShowsStoppingFeedback(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  T.batch("turn.started", { turn_id: "t_local_stop" });
  T.batch("status.changed", { busy: true, command_busy: true, command_busy_label: "Answering..." });
  if (G.getState().status.busy !== true) return T.fail("precondition: busy status");
  if (G.getState().stoppingLocal === true) return T.fail("precondition: stoppingLocal initially false");

  var aid = G.ui.requestStopTurn();
  if (!aid) return T.fail("requestStopTurn must return an action id");
  if (T.actionsOf("turn.cancel").length !== 1) return T.fail("expected 1 turn.cancel, got " + T.actionsOf("turn.cancel").length);
  if (G.getState().stoppingLocal !== true) return T.fail("live state stoppingLocal must be true after requestStopTurn");

  var stopB = doc.getElementById("gchat-stop");
  if (!stopB) return T.fail("stop button missing");
  if (stopB.getAttribute("aria-label") !== "Stopping generation") {
    return T.fail("Stop button aria-label must become Stopping generation, got " + stopB.getAttribute("aria-label"));
  }
  if (stopB.disabled !== true || stopB.getAttribute("aria-disabled") !== "true") {
    return T.fail("Stop button must be disabled while stopping is pending");
  }
  var txt = doc.getElementById("gchat-spinner-text");
  if (!txt || txt.textContent !== "Stopping…") {
    return T.fail("spinner text must show Stopping… during local stop, got " + (txt && txt.textContent));
  }

  // Repeated local stop requests while already stopping must not double-send.
  var second = G.ui.requestStopTurn();
  if (second || T.actionsOf("turn.cancel").length !== 1) {
    return T.fail("second requestStopTurn while stopping must be deduplicated");
  }

  // Turn finishes: stoppingLocal clears.
  T.batch("turn.finished", { turn_id: "t_local_stop", status: "cancelled" });
  T.batch("spinner.changed", { active: false, interval: 100, frames: ["◜"] });
  T.batch("status.changed", { busy: false, command_busy: false, stopping: false, command_busy_label: "" });
  G.ui.syncSendButtonState();
  if (G.getState().stoppingLocal === true) return T.fail("stoppingLocal must clear when turn ends");
  if (txt.textContent !== "") return T.fail("spinner text must clear after turn finishes, got " + txt.textContent);
  return T.ok();
  `)
}

// TestBusyComposerEscapeDedupsLocalStopCancel pins that pressing Escape on a
// busy focused composer sends one turn.cancel and sets live stoppingLocal so a
// second Escape before server status.stopping arrives does not send another.
func TestBusyComposerEscapeDedupsLocalStopCancel(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  var input = doc.getElementById("gchat-input");
  input.value = "";
  T.batch("turn.started", { turn_id: "t_esc_stop" });
  T.batch("status.changed", { busy: true, stopping: false });
  input.focus();
  if (doc.activeElement !== input) return T.fail("precondition: composer focused");

  var before = T.actionsOf("turn.cancel").length;
  var ev1 = T.key(input, "Escape");
  if (ev1.defaultPrevented !== true) return T.fail("busy composer Escape must preventDefault");
  if (T.actionsOf("turn.cancel").length !== before + 1) return T.fail("first Escape must send one turn.cancel");
  if (G.getState().stoppingLocal !== true) return T.fail("first Escape must set live stoppingLocal=true");

  T.key(input, "Escape");
  if (T.actionsOf("turn.cancel").length !== before + 1) {
    return T.fail("second Escape while stoppingLocal must not send another turn.cancel, got " + (T.actionsOf("turn.cancel").length - before));
  }
  return T.ok();
  `)
}
