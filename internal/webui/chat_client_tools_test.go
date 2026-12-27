// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"slices"
	"sort"
	"testing"

	"github.com/pijalu/goa/internal/webui/chat"
)

// TestChatClientProtocolKindsMatchGoCatalogs pins the browser-side closed
// protocol catalogs to the authoritative Go tables: one action kind added on
// one side only must fail here.
func TestChatClientProtocolKindsMatchGoCatalogs(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)

	var jsActions []string
	h.jsonInto("window.GoaChat.protocol.ACTION_KINDS", &jsActions)
	if len(jsActions) != 18 {
		t.Fatalf("ACTION_KINDS must be the closed 18-kind catalog, got %d: %v", len(jsActions), jsActions)
	}
	seenActions := make(map[string]bool, len(jsActions))
	for _, k := range jsActions {
		if seenActions[k] {
			t.Fatalf("ACTION_KINDS contains duplicate %q", k)
		}
		seenActions[k] = true
	}
	sortedJS := append([]string(nil), jsActions...)
	sort.Strings(sortedJS)
	wantActions := chat.AllowedActionKinds()
	if !slices.Equal(sortedJS, wantActions) {
		t.Fatalf("ACTION_KINDS drifted from chat.AllowedActionKinds():\n js=%v\n go=%v", sortedJS, wantActions)
	}
	if !slices.Contains(jsActions, "tool.set") {
		t.Fatalf("ACTION_KINDS must include tool.set: %v", jsActions)
	}

	var jsOps []string
	h.jsonInto("window.GoaChat.protocol.OP_NAMES", &jsOps)
	if len(jsOps) != 26 {
		t.Fatalf("OP_NAMES must be the closed 26-op catalog, got %d: %v", len(jsOps), jsOps)
	}
	seenOps := make(map[string]bool, len(jsOps))
	for _, name := range jsOps {
		if seenOps[name] {
			t.Fatalf("OP_NAMES contains duplicate %q", name)
		}
		seenOps[name] = true
	}
	sortedOps := append([]string(nil), jsOps...)
	sort.Strings(sortedOps)
	wantOps := []string{
		chat.OpMessageUpsert, chat.OpMessageAppend, chat.OpMessageRemove, chat.OpHistoryReset,
		chat.OpToolUpsert, chat.OpToolAppend, chat.OpTurnStarted, chat.OpTurnFinished,
		chat.OpGoalUpsert, chat.OpOrchestrationUpsert, chat.OpSteeringChanged, chat.OpFollowupsChanged,
		chat.OpModelChanged, chat.OpModeChanged, chat.OpStatusChanged, chat.OpThemeChanged,
		chat.OpInteractionRequested, chat.OpInteractionUpdated, chat.OpInteractionResolved,
		chat.OpComposerPrefill, chat.OpComposerRestoreSteer, chat.OpCompletionInvalidate,
		chat.OpSessionsChanged, chat.OpToolsChanged, chat.OpUIModal, chat.OpNotice,
	}
	if len(wantOps) != 26 {
		t.Fatalf("Go op catalog must list 26 names, got %d", len(wantOps))
	}
	sort.Strings(wantOps)
	if !slices.Equal(sortedOps, wantOps) {
		t.Fatalf("OP_NAMES drifted from the Go op constants:\n js=%v\n go=%v", sortedOps, wantOps)
	}
	if !slices.Contains(jsOps, "tools.changed") {
		t.Fatalf("OP_NAMES must include tools.changed: %v", jsOps)
	}

	var ctrlOps []string
	h.jsonInto("window.GoaChat.protocol.CTRL_OPS", &ctrlOps)
	sort.Strings(ctrlOps)
	wantCtrl := []string{"composer.prefill", "notice", "status.changed"}
	if !slices.Equal(ctrlOps, wantCtrl) {
		t.Fatalf("CTRL_OP_ALLOWLIST drifted: got %v want %v", ctrlOps, wantCtrl)
	}
}

// TestChatClientSnapshotCarriesToolsCatalog proves the snapshot reducer owns
// the complete tool catalogue: copy (never alias), authoritative replace on
// resync, and unknown/absent list degrades to an empty array.
func TestChatClientSnapshotCarriesToolsCatalog(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)

	msg := h.str(`(function () {
		var P = window.GoaChat.protocol;
		function snapData(tools) {
			return {
				session_id: "s1", epoch: "ep1", seq: 0,
				items: [], status: {}, model: {}, theme: { mode: "dark", vars: {} },
				steer_targets: [{ name: "main", role: "main", status: "main" }],
				tools: tools
			};
		}
		var s = P.initialState({ sessionId: "s1", clientId: "` + chatTestCID + `", epoch: "ep1" });
		if (!Array.isArray(s.tools) || s.tools.length !== 0) {
			return "initialState must seed tools as an empty array";
		}

		var rawTools = [
			{ name: "agent", label: "Agent", description: "Spawn a sub-agent", enabled: false, available: false, restart_required: false },
			{ name: "generate_image", label: "Generate Image", description: "Create images", enabled: true, available: false, gate_reason: "no provider", restart_required: false }
		];
		var r = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 0, data: snapData(rawTools) }, { nowMs: 5 });
		if (r.state.tools === rawTools) return "snapshot must copy tools instead of aliasing the envelope payload";
		if (!Array.isArray(r.state.tools) || r.state.tools.length !== 2) return "snapshot tools missing: " + JSON.stringify(r.state.tools);
		if (r.state.tools[1].name !== "generate_image" || r.state.tools[1].gate_reason !== "no provider" || r.state.tools[1].enabled !== true) {
			return "snapshot tools entries not preserved: " + JSON.stringify(r.state.tools);
		}

		// Resync is an authoritative replacement in both directions, never a merge.
		var r2 = P.reduceEnvelope(r.state, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 1, data: snapData([{ name: "mcp", label: "MCP", enabled: true, available: true }]) }, { nowMs: 6 });
		if (r2.state.tools.length !== 1 || r2.state.tools[0].name !== "mcp") {
			return "resync snapshot must replace the complete tool catalog: " + JSON.stringify(r2.state.tools);
		}
		var r3 = P.reduceEnvelope(r2.state, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 2, data: snapData([
			{ name: "a", label: "A", enabled: true, available: true },
			{ name: "b", label: "B", enabled: false, available: false },
			{ name: "c", label: "C", enabled: true, available: true }
		]) }, { nowMs: 7 });
		if (r3.state.tools.length !== 3) return "resync snapshot must grow the tool catalog: " + JSON.stringify(r3.state.tools);

		// Absent or malformed list must not retain a stale catalogue.
		var r4 = P.reduceEnvelope(r3.state, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 3, data: snapData(undefined) }, { nowMs: 8 });
		if (!Array.isArray(r4.state.tools) || r4.state.tools.length !== 0) {
			return "absent snapshot tools must clear the catalog: " + JSON.stringify(r4.state.tools);
		}
		var r5 = P.reduceEnvelope(r3.state, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 3, data: snapData("oops") }, { nowMs: 8 });
		if (!Array.isArray(r5.state.tools) || r5.state.tools.length !== 0) {
			return "non-array snapshot tools must clear the catalog: " + JSON.stringify(r5.state.tools);
		}

		// A tools.changed op after a snapshot keeps the difference authoritative.
		var r6 = P.reduceEnvelope(r3.state, {
			v: 1, t: "chat.events", epoch: "ep1", seq: 3,
			ops: [{ op: "tools.changed", data: { tools: [{ name: "x", label: "X", enabled: true, available: true }] } }]
		}, { nowMs: 9 });
		if (r6.state.tools.length !== 1 || r6.state.tools[0].name !== "x") {
			return "tools.changed after snapshot must replace the catalog: " + JSON.stringify(r6.state.tools);
		}
		if (r6.state.items.length !== 0 || !r6.state.model) return "tools.changed must not disturb snapshot state";
		return "";
	})()`)
	if msg != "" {
		t.Fatalf("snapshot tools catalog check failed: %s", msg)
	}
}

// TestChatClientToolsChangedNotifiesUiHook proves a tools.changed op updates
// the reducer state and forwards the authoritative list to the UI hook once
// per event, in both driver and read-only viewer roles.
func TestChatClientToolsChangedNotifiesUiHook(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()

	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, U = G.ui;
  var calls = [];
  var orig = U.onToolsChanged;
  U.onToolsChanged = function (list) { calls.push((list || []).map(function (t) { return t.name; })); };
  try {
    T.batch("tools.changed", { tools: [
      { name: "agent", label: "Agent", enabled: false, available: false, restart_required: false },
      { name: "generate_image", label: "Generate Image", enabled: true, available: false, gate_reason: "no provider", restart_required: false }
    ] });
    if (calls.length !== 1) return T.fail("onToolsChanged must fire once per tools.changed, got " + calls.length);
    if (calls[0].join(",") !== "agent,generate_image") return T.fail("hook received wrong names: " + calls[0].join(","));
    if (G.getState().tools.length !== 2) return T.fail("state.tools not updated after tools.changed");

    // A second op replaces the complete list and fires once more.
    T.batch("tools.changed", { tools: [{ name: "mcp", label: "MCP", enabled: true, available: true }] });
    if (calls.length !== 2) return T.fail("second tools.changed must fire the hook once, got " + calls.length);
    if (calls[1].join(",") !== "mcp") return T.fail("second hook call wrong: " + calls[1].join(","));
    if (G.getState().tools.length !== 1 || G.getState().tools[0].name !== "mcp") {
      return T.fail("second tools.changed must replace the list: " + JSON.stringify(G.getState().tools));
    }

    // Absent list degrades to an empty catalog, still notifying the UI.
    T.batch("tools.changed", {});
    if (calls.length !== 3) return T.fail("empty tools.changed must fire the hook once, got " + calls.length);
    if (!Array.isArray(G.getState().tools) || G.getState().tools.length !== 0) {
      return T.fail("empty tools.changed must clear the catalog: " + JSON.stringify(G.getState().tools));
    }
  } finally {
    U.onToolsChanged = orig;
  }

  // A read-only viewer still receives the read model update (never a mutation).
  var st = G.getState();
  window.GoaChat.receiveEnvelope({
    v: 1, t: "chat.hello_ack", epoch: st.epoch,
    data: {
      protocol_version: 1, session_id: st.sessionId, epoch: st.epoch, server_seq: st.lastSeq,
      client_id: st.clientId, client_token: "***", role: "viewer", read_only: true, resumed: true
    }
  });
  var seen = [];
  U.onToolsChanged = function (list) { seen.push((list || []).length); };
  try {
    T.batch("tools.changed", { tools: [{ name: "agent", label: "Agent", enabled: true, available: true }] });
  } finally {
    U.onToolsChanged = orig;
  }
  if (seen.length !== 1 || seen[0] !== 1) return T.fail("read-only viewer must still receive tools.changed, got " + JSON.stringify(seen));
  if (G.getState().tools.length !== 1 || G.getState().tools[0].name !== "agent") return T.fail("read-only viewer state.tools not updated");
  return T.ok();
`)
}
