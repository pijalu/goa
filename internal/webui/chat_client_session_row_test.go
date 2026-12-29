// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

// Sidebar session rows show a conversation preview instead of the session file
// stem, and hovering exposes the details the row has no room for: the session
// name, a longer preview, date, event/token counts and the models the session
// ran on (bugs.md item 12).

import (
	"testing"
)

// sessionRowTestSnapshotJS sends a chat.snapshot carrying two sessions: one
// with preview text, counts and models, one without preview text (row label
// must fall back to the session name).
const sessionRowTestSnapshotJS = `
  window.GoaChat.receiveEnvelope({
    v: 1, t: "chat.snapshot", epoch: "epoch_1", seq: 0,
    data: {
      session_id: "sess_live_1", epoch: "epoch_1", seq: 0,
      items: [], oldest_cursor: "curA",
      status: {}, model: {}, available_models: [], thinking_levels: [],
      mode: "normal", autonomy: "manual", active_goal: null,
      steering: [], followups: [], steer_targets: [{ name: "main", role: "main", status: "main" }],
      pending_interactions: [],
      sessions: [
        {
          name: "1798371000_abc123",
          first_message: "  Explain the   cache forensics\nmodule please  ",
          date_ms: 1798371000000,
          event_count: 42,
          token_total: 12345,
          models: ["deepseek-v4-1-flash", "glm-4.5-flash"],
          has_model_turn: true,
          active: true
        },
        {
          name: "1798370000_def456",
          date_ms: 1798370000000,
          event_count: 3,
          token_total: 10,
          active: false
        }
      ],
      branches: [], theme: { mode: "dark", vars: {} }, plugin_hotkeys: [], recent_modals: []
    }
  });
`

const sessionRowAssertJS = `
  var doc = window.document, T = window.__t;
  function row(name) {
    var bs = doc.querySelectorAll("#gchat-session-list button.gchat-session-open");
    for (var i = 0; i < bs.length; i++) {
      if (bs[i].getAttribute("data-session-name") === name) return bs[i];
    }
    return null;
  }

  var a = row("1798371000_abc123");
  if (!a) return T.fail("session row missing from sidebar list");
  var wantLabel = "Explain the cache forensics module please";
  if (String(a.textContent) !== wantLabel) {
    return T.fail("row label must be the trimmed preview, got " + JSON.stringify(String(a.textContent)));
  }
  if (String(a.textContent).indexOf("1798371000_abc123") >= 0) {
    return T.fail("row label must not be the session file stem");
  }
  if (a.getAttribute("aria-label") !== "Session " + wantLabel) {
    return T.fail("accessible name must carry the preview, got " + a.getAttribute("aria-label"));
  }

  var title = String(a.getAttribute("title") || "");
  var lines = title.split("\n");
  if (lines.length < 5) return T.fail("tooltip must be multi-line details, got " + JSON.stringify(title));
  if (lines[0] !== "1798371000_abc123") return T.fail("tooltip line 1 must be the session name, got " + JSON.stringify(lines[0]));
  if (lines[1] !== wantLabel) return T.fail("tooltip line 2 must be the preview, got " + JSON.stringify(lines[1]));
  if (!/^Date: \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(lines[2])) {
    return T.fail("tooltip must carry the session date, got " + JSON.stringify(lines[2]));
  }
  if (lines[3] !== "Events: 42 \u00b7 Tokens: 12345") {
    return T.fail("tooltip must carry events and tokens, got " + JSON.stringify(lines[3]));
  }
  if (lines[4] !== "Models: deepseek-v4-1-flash, glm-4.5-flash") {
    return T.fail("tooltip must list the session models, got " + JSON.stringify(lines[4]));
  }

  // The old muted meta line duplicated the preview; it must be gone.
  var metas = doc.querySelectorAll("#gchat-session-list .gchat-session-meta");
  if (metas.length !== 0) return T.fail("row must not keep the muted first_message meta line");

  // A session without preview text falls back to its name, with no Models line.
  var b = row("1798370000_def456");
  if (!b) return T.fail("preview-less session row missing");
  if (String(b.textContent) !== "1798370000_def456") {
    return T.fail("preview-less row must fall back to the session name, got " + JSON.stringify(String(b.textContent)));
  }
  var btitle = String(b.getAttribute("title") || "");
  if (btitle.indexOf("Models:") >= 0) return T.fail("preview-less row must not invent a models line: " + JSON.stringify(btitle));
  if (btitle.indexOf("Events: 3 \u00b7 Tokens: 10") < 0) {
    return T.fail("preview-less row tooltip must still carry counts, got " + JSON.stringify(btitle));
  }
  return T.ok();
`

func TestSessionRowsShowPreviewWithDetailedTooltip(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, sessionRowTestSnapshotJS+sessionRowAssertJS)
}
