// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import (
	"encoding/json"
	"strings"
	"testing"
)

// chatTestCID is a valid 32-hex client_id for reducer tests.
const chatTestCID = "ci_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const chatOtherCID = "ci_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func runReducerScripts(t *testing.T, h *chatClientHarness, table []struct {
	op     string
	name   string
	script string
}) {
	t.Helper()
	for _, tc := range table {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			msg := h.str(`(function () {
				var P = window.GoaChat.protocol;
				function J(v) { return JSON.stringify(v); }
				function hasIntent(list, type) {
					for (var i = 0; i < (list || []).length; i++) if (list[i] && list[i].type === type) return true;
					return false;
				}
				function intentsOfType(list, type) {
					var out = [];
					for (var i = 0; i < (list || []).length; i++) if (list[i] && list[i].type === type) out.push(list[i]);
					return out;
				}
				function hasOp(list, op) {
					for (var i = 0; i < (list || []).length; i++) if (list[i] && list[i].op === op) return true;
					return false;
				}
				function canon(st) {
					var o = {};
					Object.keys(st || {}).sort().forEach(function (k) {
						var v = st[k];
						if (v instanceof Map) {
							var pairs = [];
							v.forEach(function (val, key) { pairs.push([String(key), val]); });
							pairs.sort(function (a, b) { return a[0] < b[0] ? -1 : (a[0] > b[0] ? 1 : 0); });
							o[k] = { __map: pairs };
						} else {
							o[k] = v;
						}
					});
					return JSON.stringify(o);
				}
				function base() {
					var s = P.initialState({
						sessionId: "sess_1", clientId: "` + chatTestCID + `", role: "driver",
						connReadOnly: false, epoch: "ep1", snapshotLoaded: true
					});
					s.lastSeq = 0;
					s.items = [
						{ id: "10", kind: "user", markdown: "hello", client_request_id: "crq_keep", turn_id: "t1", created_at_ms: 100 },
						{ id: "20", kind: "assistant", markdown: "abc", thinking: "th", turn_id: "t1", streaming: true, created_at_ms: 200 },
						{ id: "30", kind: "tool", turn_id: "t1", tool: { tool_call_id: "tc1", name: "bash", status: "running", args: "{}", output: "out", turn_id: "t1" }, created_at_ms: 300 }
					];
					s.itemsByID = new Map(s.items.map(function (it) { return [String(it.id), it]; }));
					s.toolByCallID = new Map([["tc1", "30"]]);
					s.optimisticItems = [{ client_request_id: "crq_new", text: "opt text", action_id: "act_opt", optimisticID: "opt_1", status: "sending" }];
					s.status = { busy: false, stopping: true, notice: "old notice", thinking_level: "high" };
					return s;
				}
				function evBatch(seq, ops, epoch) {
					return { v: 1, t: "chat.events", epoch: epoch || "ep1", seq: seq, ops: ops };
				}
				var __check = function () {
` + tc.script + `
				};
				return __check();
			})()`)
			if msg != "" {
				t.Fatalf("reducer check failed: %s", msg)
			}
		})
	}
}

func TestReducer25OpsTable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)

	table := []struct {
		op     string
		name   string
		script string
	}{
		{
			op:   "message.upsert",
			name: "1 message.upsert insert numeric order and prune optimistic",
			script: `
				var s = base();
				var before = canon(s);
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "message.upsert", data: { item: { id: "15", kind: "user", markdown: "mid", client_request_id: "crq_new", created_at_ms: 150 } } }]), { nowMs: 1000 });
				if (canon(s) !== before) return "input state mutated: " + before + " vs " + canon(s);
				if (r.state.items.length !== 4) return "expected 4 items got " + r.state.items.length;
				if (String(r.state.items[1].id) !== "15") return "numeric order not respected: " + J(r.state.items.map(function(i){return i.id;}));
				if (r.state.itemsByID.size !== 4 || r.state.itemsByID.get("15").markdown !== "mid") return "itemsByID not updated";
				if (r.state.optimisticItems.length !== 0) return "matching client_request_id optimistic item not pruned";
				// index_hint respected on brand-new id.
				var s2 = base();
				var r2 = P.reduceEnvelope(s2, evBatch(1, [{ op: "message.upsert", data: { item: { id: "99", kind: "user", markdown: "hint" }, index_hint: 1 } }]), { nowMs: 1001 });
				if (String(r2.state.items[1].id) !== "99") return "index_hint not respected: " + J(r2.state.items.map(function(i){return i.id;}));
				return "";
			`,
		},
		{
			op:   "message.upsert",
			name: "1b message.upsert replace existing in place",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "message.upsert", data: { item: { id: "20", kind: "assistant", markdown: "NEW", thinking: "abc", turn_id: "t1" }, index_hint: 0 } }]), { nowMs: 1 });
				if (r.state.items.length !== 3) return "upsert duplicated existing item";
				if (r.state.items[1].markdown !== "NEW") return "existing item not replaced at current position";
				if (r.state.itemsByID.get("20").markdown !== "NEW") return "itemsByID stale";
				return "";
			`,
		},
		{
			op:   "message.append",
			name: "2 message.append markdown and thinking",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [
					{ op: "message.append", data: { item_id: "20", from: 3, text: "def" } },
					{ op: "message.append", data: { item_id: "20", field: "thinking", from: 2, text: "!" } }
				]), { nowMs: 2 });
				var it = r.state.itemsByID.get("20");
				if (it.markdown !== "abcdef" || it.thinking !== "th!") return "append mismatch: " + J(it);
				if (s.itemsByID.get("20").markdown !== "abc") return "input item mutated in place";
				return "";
			`,
		},
		{
			op:   "message.append",
			name: "2b message.append from mismatch triggers resync without corrupting",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "message.append", data: { item_id: "20", from: 99, text: "BAD" } }]), { nowMs: 2 });
				if (r.state.itemsByID.get("20").markdown !== "abc") return "mismatch append corrupted item";
				if (!hasIntent(r.intents, "send_resync")) return "mismatch append did not emit send_resync: " + J(r.intents);
				if (r.state.lastSeq !== 1) return "lastSeq must still advance after append mismatch";
				return "";
			`,
		},
		{
			op:   "message.remove",
			name: "3 message.remove leaves optimistic items",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "message.remove", data: { item_ids: ["10", "30"] } }]), { nowMs: 3 });
				if (r.state.items.length !== 1 || String(r.state.items[0].id) !== "20") return "remove failed: " + J(r.state.items);
				if (r.state.itemsByID.has("10") || r.state.toolByCallID.has("tc1")) return "index maps not cleaned on remove";
				if (r.state.optimisticItems.length !== 1) return "message.remove must never remove optimistic bubbles";
				return "";
			`,
		},
		{
			op:   "history.reset",
			name: "4 history.reset replaces window and cursor",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "history.reset", data: { reason: "compact", items: [{ id: "50", kind: "system", markdown: "compact summary" }], oldest_cursor: "cur50" } }]), { nowMs: 4 });
				if (r.state.items.length !== 1 || r.state.oldestCursor !== "cur50") return "history.reset state mismatch";
				if (r.state.itemsByID.size !== 1 || r.state.toolByCallID.size !== 0) return "history.reset maps not rebuilt";
				if (!hasIntent(r.intents, "history_reset")) return "missing history_reset intent";
				return "";
			`,
		},
		{
			op:   "tool.upsert",
			name: "5 tool.upsert existing preserves item fields",
			script: `
				var s = base();
				s.items[2].meta = { keep: "yes" };
				s.itemsByID.set("30", s.items[2]);
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "tool.upsert", data: { item_id: "30", tool: { tool_call_id: "tc1", name: "bash", status: "ok", args: "{}", output: "done" } } }]), { nowMs: 5 });
				var it = r.state.itemsByID.get("30");
				if (it.kind !== "tool" || it.tool.output !== "done" || it.tool.status !== "ok") return "tool.upsert failed: " + J(it);
				if (!it.meta || it.meta.keep !== "yes") return "tool.upsert touched unrelated fields";
				return "";
			`,
		},
		{
			op:   "tool.append",
			name: "6 tool.append args and output via toolByCallID",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [
					{ op: "tool.append", data: { tool_call_id: "tc1", field: "args", from: 2, text: '"a"' } },
					{ op: "tool.append", data: { tool_call_id: "tc1", field: "output", from: 3, text: "!" } }
				]), { nowMs: 6 });
				var tool = r.state.itemsByID.get("30").tool;
				if (tool.output !== "out!" || tool.args !== '{}"a"') return "tool.append failed: " + J(tool);
				// Now mismatch on args: wrong from.
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "tool.append", data: { tool_call_id: "tc1", field: "args", from: 999, text: "xx" } }]), { nowMs: 7 });
				if (!hasIntent(r2.intents, "send_resync")) return "tool.append mismatch should emit resync";
				return "";
			`,
		},
		{
			op:   "tool.upsert",
			name: "5b tool.upsert new item numeric position and created_at_ms",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "tool.upsert", data: { item_id: "25", tool: { tool_call_id: "tc9", name: "read", status: "running", args: "", output: "" } } }]), { nowMs: 4242 });
				var ids = r.state.items.map(function (i) { return String(i.id); });
				if (J(ids) !== J(["10", "20", "25", "30"])) return "tool.upsert numeric insertion wrong: " + J(ids);
				var nt = r.state.itemsByID.get("25");
				if (nt.kind !== "tool" || nt.created_at_ms !== 4242 || r.state.toolByCallID.get("tc9") !== "25") return "new tool item fields wrong";
				return "";
			`,
		},
		{
			op:   "turn.started",
			name: "7 turn.started sets busy and never fabricates bubble",
			script: `
				var s = base();
				s.status.busy = false; s.status.stopping = true;
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "turn.started", data: { turn_id: "t2", started_at_ms: 500 } }]), { nowMs: 7 });
				if (r.state.status.busy !== true || r.state.status.stopping !== false) return "turn.started status wrong";
				if (r.state.items.length !== 3) return "turn.started fabricated an item";
				return "";
			`,
		},
		{
			op:   "turn.finished",
			name: "8 turn.finished cancelled/error and tool cancellation",
			script: `
				var s = base();
				s.status.busy = true; s.status.stopping = true;
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "turn.finished", data: { turn_id: "t1", status: "cancelled", finished_at_ms: 600 } }]), { nowMs: 8 });
				if (r.state.status.busy !== false || r.state.status.stopping !== false) return "turn.finished busy not cleared";
				if (r.state.itemsByID.get("20").streaming !== false) return "streaming flag not cleared on turn.finished";
				if (r.state.itemsByID.get("30").tool.status !== "cancelled") return "running tool not marked cancelled";
				var s2 = base();
				var r2 = P.reduceEnvelope(s2, evBatch(1, [{ op: "turn.finished", data: { turn_id: "t1", status: "error", error_text: "provider failed", finished_at_ms: 601 } }]), { nowMs: 9 });
				if (r2.state.status.notice !== "provider failed") return "turn.finished error_text not set in status.notice";
				return "";
			`,
		},
		{
			op:   "goal.upsert",
			name: "9 goal.upsert card map activeGoal inline items and complete clear",
			script: `
				var s = base();
				s.items.push({ id: "35", kind: "goal", goal: { goal_id: "g1", title: "old", status: "active" } });
				s.itemsByID = new Map(s.items.map(function (it) { return [String(it.id), it]; }));
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "goal.upsert", data: { goal: { goal_id: "g1", title: "Ship it", status: "active", todos: [{ title: "x", done: false }] } } }]), { nowMs: 10 });
				if (r.state.goalCardsByID["g1"].title !== "Ship it") return "goalCardsByID not updated";
				if (!r.state.activeGoal || r.state.activeGoal.goal_id !== "g1") return "activeGoal not set for active goal";
				if (r.state.items.length !== 4) return "goal.upsert duplicated items";
				var inline = r.state.items.filter(function (it) { return it.kind === "goal"; })[0];
				if (inline.goal.title !== "Ship it") return "inline goal item not updated";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "goal.upsert", data: { goal: { goal_id: "g1", title: "Ship it", status: "complete" } } }]), { nowMs: 11 });
				if (r2.state.activeGoal !== null) return "completed goal should clear activeGoal when no other active";
				return "";
			`,
		},
		{
			op:   "orchestration.upsert",
			name: "10 orchestration.upsert steerTargets recompute and inline card",
			script: `
				var s = base();
				s.items.push({ id: "36", kind: "orchestration", orchestration: { run_id: "run1", status: "running", agents: [] } });
				s.itemsByID = new Map(s.items.map(function (it) { return [String(it.id), it]; }));
				var card = { run_id: "run1", kind: "team", status: "running", agents: [
					{ name: "alpha", role: "coder", status: "running" },
					{ name: "beta", role: "reviewer", status: "queued" },
					{ name: "alpha", role: "coder", status: "running" }
				] };
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "orchestration.upsert", data: { card: card } }]), { nowMs: 12 });
				if (!r.state.orchestrationCards["run1"]) return "orchestrationCards missing run1";
				if (r.state.steerTargets[0].name !== "main") return "main must be first steer target";
				if (r.state.steerTargets.length !== 3) return "expected main+alpha+beta unique names got " + J(r.state.steerTargets);
				var oi = r.state.items.filter(function (it) { return it.kind === "orchestration"; })[0];
				if (!oi.orchestration.agents || oi.orchestration.agents.length !== 3) return "inline orchestration item not updated";
				return "";
			`,
		},
		{
			op:   "steer_targets.changed",
			name: "11b steer_targets.changed replaces the target list",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "steer_targets.changed", data: { targets: [
					{ name: "main", role: "main", status: "main" },
					{ name: "all", role: "all", status: "running" },
					{ name: "coder-1", role: "coder", status: "running" }
				] } }]), { nowMs: 131 });
				if (r.state.steerTargets.length !== 3) return "targets not replaced: " + J(r.state.steerTargets);
				if (r.state.steerTargets[2].name !== "coder-1" || r.state.steerTargets[2].role !== "coder") return "target row not mapped";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "steer_targets.changed", data: { targets: [{ name: "main", role: "main", status: "main" }] } }]), { nowMs: 132 });
				if (r2.state.steerTargets.length !== 1 || r2.state.steerTargets[0].name !== "main") return "targets must be replaced completely";
				var r3 = P.reduceEnvelope(r2.state, evBatch(3, [{ op: "steer_targets.changed", data: {} }]), { nowMs: 133 });
				if (!Array.isArray(r3.state.steerTargets) || r3.state.steerTargets.length !== 1) return "absent target list must not clear targets";
				return "";
			`,
		},
		{
			op:   "steering.changed",
			name: "11 steering.changed replaces both arrays",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "steering.changed", data: { items: [{ index: 0, text: "s1" }], followups: [{ index: 0, text: "f1" }] } }]), { nowMs: 13 });
				if (r.state.steering.length !== 1 || r.state.steering[0].text !== "s1") return "steering not replaced";
				if (r.state.followups.length !== 1 || r.state.followups[0].text !== "f1") return "followups not replaced";
				return "";
			`,
		},
		{
			op:   "followups.changed",
			name: "12 followups.changed only touches followups",
			script: `
				var s = base();
				s.steering = [{ index: 0, text: "keep steer" }];
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "followups.changed", data: { items: [{ index: 0, text: "f2" }] } }]), { nowMs: 14 });
				if (r.state.followups.length !== 1 || r.state.followups[0].text !== "f2") return "followups not replaced";
				if (r.state.steering.length !== 1 || r.state.steering[0].text !== "keep steer") return "steering must be untouched";
				return "";
			`,
		},
		{
			op:   "model.changed",
			name: "13 model.changed sets model, thinking levels and available models",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "model.changed", data: { model: { provider: "anthropic", id: "claude-x" }, thinking_levels: ["low", "medium", "high"], available_models: [{ provider: "anthropic", model: "claude-x", label: "Claude X" }, { provider: "anthropic", model: "claude-y", label: "Claude Y" }] } }]), { nowMs: 15 });
				if (!r.state.model || r.state.model.id !== "claude-x") return "model not updated";
				if (r.state.thinkingLevels.length !== 3) return "thinkingLevels not updated";
				if (!r.state.availableModels || r.state.availableModels.length !== 2 || r.state.availableModels[1].model !== "claude-y") return "availableModels not replaced";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "model.changed", data: { model: { provider: "anthropic", id: "claude-y" } } }]), { nowMs: 16 });
				if (r2.state.availableModels.length !== 2) return "absent available_models must preserve the list";
				return "";
			`,
		},
		{
			op:   "mode.changed",
			name: "14 mode.changed sets mode and autonomy",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "mode.changed", data: { mode: "plan", autonomy: "auto" } }]), { nowMs: 16 });
				if (r.state.mode !== "plan" || r.state.autonomy !== "auto") return "mode/autonomy not updated";
				return "";
			`,
		},
		{
			op:   "status.changed",
			name: "15 status.changed merges non-null fields and never latches connReadOnly outside ctrl",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "status.changed", data: { busy: true, context_tokens: 500, notice: null, read_only: true } }]), { nowMs: 17 });
				if (r.state.status.busy !== true || r.state.status.context_tokens !== 500) return "status fields not merged";
				if (r.state.status.notice !== "old notice") return "null status field must be skipped";
				if (r.state.status.read_only !== true) return "status.read_only must merge from chat.events";
				if (r.state.connReadOnly !== false) return "chat.events status.changed must not modify connReadOnly";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "status.changed", data: { notice: "" } }]), { nowMs: 18 });
				if (r2.state.status.notice !== "") return "explicit empty string must clear nullable status field";
				return "";
			`,
		},
		{
			op:   "theme.changed",
			name: "16 theme.changed wraps theme payload",
			script: `
				var s = base();
				var th = { mode: "light", vars: { "--gchat-bg": "#ffffff" } };
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "theme.changed", data: { theme: th } }]), { nowMs: 19 });
				if (!r.state.theme || r.state.theme.mode !== "light" || r.state.theme.vars["--gchat-bg"] !== "#ffffff") return "theme.changed failed";
				if (!hasIntent(r.intents, "theme_changed")) return "theme_changed intent missing";
				return "";
			`,
		},
		{
			op:   "spinner.changed",
			name: "16b spinner.changed mirrors definition and tolerates junk data",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "spinner.changed", data: { active: true, interval: 90, frames: ["◜", "◠", "◝", "◞"] } }]), { nowMs: 18 });
				if (!r.state.spinner || r.state.spinner.active !== true || r.state.spinner.interval !== 90) return "spinner.changed mirror failed: " + J(r.state.spinner);
				if (r.state.spinner.frames.join("|") !== "◜|◠|◝|◞") return "spinner frames wrong: " + J(r.state.spinner.frames);
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "spinner.changed", data: { active: false } }]), { nowMs: 19 });
				if (!r2.state.spinner || r2.state.spinner.active !== false) return "spinner deactivation must keep the entry";
				if (r2.state.spinner.frames.length !== 0 || r2.state.spinner.interval !== 0) return "inactive spinner must drop frames/interval";
				// applyOpInPlace coerces non-object op data to {} before the
				// case runs, so junk yields an inert inactive spinner entry.
				var r3 = P.reduceEnvelope(r2.state, evBatch(3, [{ op: "spinner.changed", data: "junk" }]), { nowMs: 20 });
				if (!r3.state.spinner || r3.state.spinner.active !== false || r3.state.spinner.frames.length !== 0) return "malformed spinner.changed data must yield an inert inactive entry: " + J(r3.state.spinner);
				var r4 = P.reduceEnvelope(r3.state, evBatch(4, [{ op: "spinner.changed", data: { active: true, interval: 16, frames: ["x"] } }]), { nowMs: 21 });
				if (!r4.state.spinner || r4.state.spinner.frames[0] !== "x") return "spinner must re-arm after junk";
				return "";
			`,
		},
		{
			op:   "interaction.requested",
			name: "17 interaction.requested dedups version and computes visibility",
			script: `
				var s = base();
				var iv = { request_id: "req1", version: 2, kind: "confirm", title: "Confirm?", scope: "client", origin_client_id: "` + chatOtherCID + `" };
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "interaction.requested", data: { interaction: iv } }]), { nowMs: 20 });
				if (!r.state.pendingInteractions.has("req1")) return "pendingInteractions missing req1";
				var reqIntents = intentsOfType(r.intents, "interaction_requested");
				if (reqIntents.length !== 1 || reqIntents[0].visible !== false) return "ScopeClient other origin must be visible:false in intent";
				var dup = { request_id: "req1", version: 2, kind: "confirm", title: "Changed", scope: "client", origin_client_id: "` + chatOtherCID + `" };
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "interaction.requested", data: { interaction: dup } }]), { nowMs: 21 });
				if (r2.state.pendingInteractions.get("req1").title !== "Confirm?") return "same-version duplicate must be ignored";
				return "";
			`,
		},
		{
			op:   "interaction.updated",
			name: "18 interaction.updated version gate and mode field",
			script: `
				var s = base();
				s.pendingInteractions.set("req1", { request_id: "req1", version: 3, kind: "selector", scope: "session", options: [] });
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "interaction.updated", data: { interaction: { request_id: "req1", version: 3, kind: "selector", scope: "session", title: "old v3" } } }]), { nowMs: 22 });
				if (r.state.pendingInteractions.get("req1").title === "old v3") return "equal version must be ignored in updated";
				var r2 = P.reduceEnvelope(s, evBatch(1, [{ op: "interaction.updated", data: { interaction: { request_id: "req1", version: 4, kind: "selector", scope: "session", title: "v4" }, mode: "set" } }]), { nowMs: 23 });
				if (r2.state.pendingInteractions.get("req1").version !== 4) return "higher version must replace";
				var u = intentsOfType(r2.intents, "interaction_updated")[0];
				if (!u || u.mode !== "set" || u.visible !== true) return "interaction_updated intent mode/visible wrong: " + J(u);
				return "";
			`,
		},
		{
			op:   "interaction.resolved",
			name: "19 interaction.resolved removes entry and clears non-sensitive draft intent",
			script: `
				var s = base();
				s.pendingInteractions.set("req1", { request_id: "req1", version: 1, kind: "prompt", sensitive: false });
				s.pendingInteractions.set("reqS", { request_id: "reqS", version: 1, kind: "prompt", sensitive: true });
				var r = P.reduceEnvelope(s, evBatch(1, [
					{ op: "interaction.resolved", data: { request_id: "req1", reason: "answered", value: "yes" } },
					{ op: "interaction.resolved", data: { request_id: "reqS", reason: "answered", restore_draft: true } }
				]), { nowMs: 24 });
				if (r.state.pendingInteractions.size !== 0) return "resolved interactions not deleted from Map";
				var ir = intentsOfType(r.intents, "interaction_resolved");
				if (ir.length !== 2 || !ir[0].data || ir[0].data.value !== "yes") return "interaction_resolved intents missing data payload";
				var cd = intentsOfType(r.intents, "clear_draft");
				if (cd.length !== 1 || cd[0].request_id !== "req1") return "clear_draft should only emit for non-sensitive";
				return "";
			`,
		},
		{
			op:   "composer.prefill",
			name: "20 composer.prefill emits intent and skips when read-only",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "composer.prefill", data: { text: "/model ", mode: "replace" } }]), { nowMs: 25 });
				var pi = intentsOfType(r.intents, "composer_prefill");
				if (pi.length !== 1 || pi[0].text !== "/model " || pi[0].mode !== "replace") return "composer_prefill intent wrong: " + J(r.intents);
				var sRO = base();
				sRO.connReadOnly = true;
				var r2 = P.reduceEnvelope(sRO, evBatch(1, [{ op: "composer.prefill", data: { text: "x", mode: "append" } }]), { nowMs: 26 });
				if (hasIntent(r2.intents, "composer_prefill")) return "read-only client must skip composer.prefill";
				// Mode default replace when omitted.
				var r3 = P.reduceEnvelope(s, evBatch(1, [{ op: "composer.prefill", data: { text: "plain" } }]), { nowMs: 27 });
				if (intentsOfType(r3.intents, "composer_prefill")[0].mode !== "replace") return "default prefill mode must be replace";
				return "";
			`,
		},
		{
			op:   "composer.restore_steering",
			name: "21 composer.restore_steering token dedup FIFO <=64 and read-only skip",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "composer.restore_steering", data: { text: "steer back", restore_token: "tok1" }, target_client_id: "` + chatTestCID + `" }]), { nowMs: 28 });
				if (!hasIntent(r.intents, "composer_restore_steering")) return "first restore_steering must emit intent";
				if (r.state.appliedRestoreTokens.indexOf("tok1") < 0) return "token not recorded in appliedRestoreTokens";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "composer.restore_steering", data: { text: "steer back", restore_token: "tok1" } }]), { nowMs: 29 });
				if (hasIntent(r2.intents, "composer_restore_steering")) return "duplicate restore_token must be suppressed";
				var st = r2.state;
				for (var i = 0; i < 70; i++) {
					st = P.reduceEnvelope(st, evBatch(10 + i, [{ op: "composer.restore_steering", data: { text: "t" + i, restore_token: "cap_" + i } }]), { nowMs: 30 + i }).state;
				}
				if (st.appliedRestoreTokens.length > 64) return "appliedRestoreTokens exceeded 64 FIFO bound";
				var sRO = base(); sRO.role = "viewer";
				var r3 = P.reduceEnvelope(sRO, evBatch(1, [{ op: "composer.restore_steering", data: { text: "nope", restore_token: "tkR" } }]), { nowMs: 99 });
				if (hasIntent(r3.intents, "composer_restore_steering")) return "read-only viewer must skip restore_steering";
				return "";
			`,
		},
		{
			op:   "completion.invalidate",
			name: "22 completion.invalidate bumps generation and closes popup",
			script: `
				var s = base();
				s.completionOpen = true; s.completionItems = [{ value: "/x" }]; s.completionGeneration = 5;
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "completion.invalidate", data: { reason: "model changed" } }]), { nowMs: 30 });
				if (r.state.completionGeneration !== 6 || r.state.completionOpen !== false || r.state.completionItems.length !== 0) return "completion.invalidate state wrong";
				if (!hasIntent(r.intents, "close_popups")) return "close_popups intent missing";
				return "";
			`,
		},
		{
			op:   "plugin_segments.changed",
			name: "plugin quota segment update reaches client state",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "plugin_segments.changed", data: { segments: [{ id: "quota", text: "[5h:42%]", priority: 10 }] } }]), { nowMs: 31 });
				if (r.state.pluginSegments.length !== 1 || r.state.pluginSegments[0].text !== "[5h:42%]") return "plugin segment missing from state";
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "plugin_segments.changed", data: { segments: [] } }]), { nowMs: 32 });
				if (r2.state.pluginSegments.length !== 0) return "empty plugin segment update did not clear state";
				return "";
			`,
		},
		{
			op:   "sessions.changed",
			name: "23 sessions.changed replaces sessions and fills active flag",
			script: `
				var s = base();
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "sessions.changed", data: { sessions: [{ name: "sess_1", title: "A" }, { name: "other", title: "B" }] } }]), { nowMs: 31 });
				if (r.state.sessions.length !== 2) return "sessions not replaced";
				if (r.state.sessions[0].active !== true || r.state.sessions[1].active !== false) return "active computed from sessionId wrong";
				return "";
			`,
		},
		{
			op:   "ui.modal",
			name: "24 ui.modal validates modal_id and caps queue/dismissed/seen",
			script: `
				var s = base();
				var sDismiss = base();
				sDismiss.dismissedModals = ["0123456789abcdef"];
				var rD = P.reduceEnvelope(sDismiss, evBatch(1, [{ op: "ui.modal", data: { modal_id: "0123456789abcdef", kind: "info", title: "X", content: "Y" } }]), { nowMs: 32 });
				if (rD.state.uiModalQueue.length !== 0) return "dismissed modal_id must be ignored";
				var rBad = P.reduceEnvelope(s, evBatch(1, [{ op: "ui.modal", data: { modal_id: "short", kind: "info", title: "X", content: "Y" } }]), { nowMs: 33 });
				if (rBad.state.uiModalQueue.length !== 0) return "invalid modal_id must be ignored";
				// Fill queue to 16 with distinct hex modal ids, 17th drops newest and toasts.
				var st = s;
				for (var i = 0; i < 17; i++) {
					var mid = (i < 16 ? i.toString(16).padStart(16, "0") : "ffffffffffffffff");
					st = P.reduceEnvelope(st, evBatch(i + 1, [{ op: "ui.modal", data: { modal_id: mid, kind: "output", title: "M" + i, content: "body", format: "plain" } }]), { nowMs: 40 + i }).state;
				}
				if (st.uiModalQueue.length !== 16) return "uiModalQueue must cap at 16, got " + st.uiModalQueue.length;
				if (st.toasts.length < 1) return "full uiModalQueue must emit drop-newest toast";
				if (st.seenModalIDs.length !== 17) return "seenModalIDs must record seen ids";
				return "";
			`,
		},
		{
			op:   "notice",
			name: "25 notice toast level clean text and max 4 trimming oldest non-sticky",
			script: `
				var s = base();
				s.toasts = [
					{ level: "info", text: "sticky-keep", sticky: true, createdAtMS: 1, tid: 1 },
					{ level: "info", text: "nonsticky-old", sticky: false, createdAtMS: 2, tid: 2 },
					{ level: "info", text: "sticky-2", sticky: true, createdAtMS: 3, tid: 3 },
					{ level: "warning", text: "sticky-3", sticky: true, createdAtMS: 4, tid: 4 }
				];
				s.toastSeq = 4;
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "notice", data: { level: "bogus-level", text: "hi\u001b[31mRED\u001b[0m" + String.fromCharCode(7), sticky: false } }]), { nowMs: 999 });
				if (r.state.toasts.length !== 4) return "toasts must trim to <=4";
				var texts = r.state.toasts.map(function (t) { return t.text; });
				if (texts.indexOf("nonsticky-old") >= 0) return "oldest non-sticky toast should be evicted first";
				if (texts.indexOf("sticky-keep") < 0) return "sticky toast should be preserved";
				var last = r.state.toasts[r.state.toasts.length - 1];
				if (last.level !== "info" || last.createdAtMS !== 999 || last.text.indexOf("RED") < 0 || last.text.indexOf("\u001b") >= 0) {
					return "notice toast level/createdAtMS/clean text wrong: " + J(last);
				}
				return "";
			`,
		},
		{
			op:   "tools.changed",
			name: "26 tools.changed replaces complete catalogue and copies the list",
			script: `
				var s = base();
				s.tools = [{ name: "agent", label: "Agent", enabled: false }];
				var before = canon(s);
				var rawTools = [
					{ name: "agent", label: "Agent", description: "Spawn a sub-agent", enabled: true, available: true, restart_required: false },
					{ name: "generate_image", label: "Generate Image", enabled: true, available: false, gate_reason: "no provider", restart_required: false }
				];
				var r = P.reduceEnvelope(s, evBatch(1, [{ op: "tools.changed", data: { tools: rawTools } }]), { nowMs: 40 });
				if (canon(s) !== before) return "input state mutated";
				if (r.state.tools === rawTools) return "tools.changed must copy the array, not alias op data";
				if (r.state.tools.length !== 2 || r.state.tools[1].name !== "generate_image" || r.state.tools[1].gate_reason !== "no provider") {
					return "tools.changed did not replace the catalogue: " + J(r.state.tools);
				}
				if (r.state.model !== null || r.state.sessions.length !== 0) return "tools.changed must not disturb other state";
				if (!hasIntent(r.intents, "tools_changed")) return "tools_changed intent missing";
				// A second op is a complete replacement, never an append.
				var r2 = P.reduceEnvelope(r.state, evBatch(2, [{ op: "tools.changed", data: { tools: [{ name: "mcp", label: "MCP", enabled: true, available: true }] } }]), { nowMs: 41 });
				if (r2.state.tools.length !== 1 || r2.state.tools[0].name !== "mcp") return "second tools.changed must replace completely: " + J(r2.state.tools);
				// Absent/null list means "no tools", and stays an array.
				var r3 = P.reduceEnvelope(r2.state, evBatch(3, [{ op: "tools.changed", data: {} }]), { nowMs: 42 });
				if (!Array.isArray(r3.state.tools) || r3.state.tools.length !== 0) return "absent tools list must yield empty array";
				// Viewers still see the read model (not a mutation).
				var sRO = base(); sRO.role = "viewer"; sRO.connReadOnly = true;
				var r4 = P.reduceEnvelope(sRO, evBatch(1, [{ op: "tools.changed", data: { tools: r.state.tools } }]), { nowMs: 43 });
				if (r4.state.tools.length !== 2) return "read-only viewer must still receive tools.changed";
				return "";
			`,
		},
	}

	// Verify all 29 catalog op names are covered (some have extra sub-case rows).
	covered := make(map[string]bool)
	for _, row := range table {
		covered[row.op] = true
	}
	var opNames []string
	h.jsonInto("window.GoaChat.protocol.OP_NAMES", &opNames)
	if len(opNames) != 29 || len(covered) != 29 {
		t.Fatalf("expected coverage of all 29 distinct ops (catalog=%d covered=%d)", len(opNames), len(covered))
	}
	for _, name := range opNames {
		if !covered[name] {
			t.Errorf("op %q is not covered by TestReducer25OpsTable", name)
		}
	}
	runReducerScripts(t, h, table)
}

func TestReduceEnvelopeSeqAndTargetContinuity(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	msg := h.str(`(function () {
		var P = window.GoaChat.protocol;
		var CID = "` + chatTestCID + `";
		var OTHER = "` + chatOtherCID + `";
		var s = P.initialState({ sessionId: "s1", clientId: CID });

		// chat.hello_ack establishes epoch, role, token.
		var ha = P.reduceEnvelope(s, {
			v: 1, t: "chat.hello_ack", epoch: "ep1",
			data: { protocol_version: 1, session_id: "s1", epoch: "ep1", server_seq: 0, client_id: CID, client_token: "tok_A", role: "driver", read_only: false, resumed: false }
		}, { nowMs: 10 });
		s = ha.state;
		if (s.epoch !== "ep1" || s.clientToken !== "tok_A" || s.role !== "driver" || s.connReadOnly !== false) return "hello_ack state wrong: " + JSON.stringify({ e: s.epoch, role: s.role });
		var persist = ha.intents.filter(function (i) { return i.type === "persist_session_client_id"; });
		if (persist.length !== 1 || persist[0].client_id !== CID) return "hello_ack must emit persist_session_client_id";

		// Snapshot at seq=0 is valid (rotation baseline uses seq=0).
		var snap = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 0, data: {
			session_id: "s1", epoch: "ep1", seq: 0,
			items: [{ id: "1", kind: "system", markdown: "base" }], status: {}, model: {}, theme: {}
		} }, { nowMs: 11 });
		s = snap.state;
		if (!s.snapshotLoaded || s.lastSeq !== 0 || s.items.length !== 1) return "initial snapshot seq=0 failed";

		// Pre-snapshot parking: fresh state without snapshotLoaded parks events until snapshot drains.
		var fresh = P.initialState({ sessionId: "s1", clientId: CID, epoch: "ep1" });
		var pf1 = P.reduceEnvelope(fresh, { v: 1, t: "chat.events", epoch: "ep1", seq: 1, ops: [{ op: "message.upsert", data: { item: { id: "1", kind: "user", markdown: "one" } } }] }, { nowMs: 12 });
		if (pf1.state.gapBuf.size !== 1 || pf1.state.lastSeq !== 0 || pf1.state.snapshotLoaded) return "pre-snapshot chat.events must park in gapBuf";
		var pfSnap = P.reduceEnvelope(pf1.state, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 0, data: {
			session_id: "s1", epoch: "ep1", seq: 0, items: [], status: {}, model: {}, theme: {}
		} }, { nowMs: 13 });
		if (pfSnap.state.lastSeq !== 1 || pfSnap.state.gapBuf.size !== 0 || !pfSnap.state.itemsByID.has("1")) return "snapshot must drain parked pre-snapshot gapBuf";

		// Contiguous seq 1 with targeted op to other client (skipped state, advances seq) and to self (applied).
		var b1 = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "ep1", seq: 1, ops: [
			{ op: "composer.prefill", target_client_id: OTHER, data: { text: "NOT FOR ME", mode: "replace" } },
			{ op: "message.upsert", data: { item: { id: "2", kind: "assistant", markdown: "m2", turn_id: "t1" } } }
		] }, { nowMs: 14 });
		s = b1.state;
		if (s.lastSeq !== 1) return "batch seq 1 must set lastSeq=1";
		if (b1.intents.some(function (i) { return i.type === "composer_prefill"; })) return "other-target composer.prefill must not emit intent";

		// Duplicates <= lastSeq ignored without allocating new state.
		var dup = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "ep1", seq: 1, ops: [] }, { nowMs: 15 });
		if (dup.state !== s || dup.intents.length !== 0) return "duplicate seq must be no-op returning same state";

		// Stale epoch chat.events ignored and counted.
		var stale = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "old_epoch", seq: 2, ops: [] }, { nowMs: 16 });
		if (stale.state.lastSeq !== 1 || stale.state.staleEpochDropped !== s.staleEpochDropped + 1 || stale.intents.length !== 0) {
			return "stale epoch chat.events handling wrong";
		}

		// Park gap seq 4 and 5 (missing 2 and 3).
		var g4 = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "ep1", seq: 4, ops: [{ op: "message.upsert", data: { item: { id: "4", kind: "user", markdown: "four" } } }] }, { nowMs: 17 });
		var g5 = P.reduceEnvelope(g4.state, { v: 1, t: "chat.events", epoch: "ep1", seq: 5, ops: [{ op: "message.upsert", data: { item: { id: "5", kind: "user", markdown: "five" } } }] }, { nowMs: 18 });
		s = g5.state;
		if (s.lastSeq !== 1 || s.gapBuf.size !== 2 || !s.gapBuf.has(4) || !s.gapBuf.has(5)) return "gap parking failed";
		if (!hasResync(g5.intents, false) || !g5.intents.some(function (i) { return i.type === "ensure_gap_timer"; })) return "gap must emit throttled send_resync and ensure_gap_timer";

		// seq 2 arrives alone: lastSeq=2, 4 and 5 still parked.
		var a2 = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "ep1", seq: 2, ops: [{ op: "message.upsert", data: { item: { id: "2b", kind: "user", markdown: "two-b" } } }] }, { nowMs: 19 });
		if (a2.state.lastSeq !== 2 || a2.state.gapBuf.size !== 2) return "partial gap fill should not over-advance lastSeq";

		// seq 3 arrives: applies 3 then drains buffered 4 and 5 in order.
		var a3 = P.reduceEnvelope(a2.state, { v: 1, t: "chat.events", epoch: "ep1", seq: 3, ops: [{ op: "message.upsert", data: { item: { id: "3", kind: "user", markdown: "three" } } }] }, { nowMs: 20 });
		s = a3.state;
		if (s.lastSeq !== 5 || s.gapBuf.size !== 0) return "contiguous drain failed lastSeq=" + s.lastSeq + " gapBuf=" + s.gapBuf.size;
		if (!s.itemsByID.has("3") || !s.itemsByID.has("4") || !s.itemsByID.has("5")) return "drained items missing";
		var seqPos = [s.items.findIndex(function (i) { return i.id === "3"; }), s.items.findIndex(function (i) { return i.id === "4"; }), s.items.findIndex(function (i) { return i.id === "5"; })];
		if (!(seqPos[0] < seqPos[1] && seqPos[1] < seqPos[2])) return "drained items applied out of order: " + seqPos.join(",");
		if (!a3.intents.some(function (i) { return i.type === "cancel_gap_timer"; })) return "empty gapBuf should cancel gap timer";

		// Gap buffer overflow beyond 64 -> force_snapshot resync.
		var bigState = s;
		for (var q = 20; q < 84; q++) {
			bigState = P.reduceEnvelope(bigState, { v: 1, t: "chat.events", epoch: "ep1", seq: q, ops: [] }, { nowMs: 30 + q }).state;
		}
		if (bigState.gapBuf.size !== 64) return "expected gapBuf capped at 64 got " + bigState.gapBuf.size;
		var over = P.reduceEnvelope(bigState, { v: 1, t: "chat.events", epoch: "ep1", seq: 84, ops: [] }, { nowMs: 200 });
		if (!over.intents.some(function (i) { return i.type === "send_resync" && i.forceSnapshot === true; })) {
			return "overflowing gapBuf must emit forceSnapshot resync";
		}

		// Version mismatch -> fatal unsupported_version intent without mutating state.
		var vs = P.reduceEnvelope(s, { v: 2, t: "chat.events", epoch: "ep1", seq: 6, ops: [] }, { nowMs: 201 });
		if (vs.state !== s) return "version mismatch must not mutate state";
		if (!vs.intents.some(function (i) { return i.type === "fatal_alert" && i.code === "unsupported_version"; })) return "version mismatch must emit fatal unsupported_version alert";

		// Unknown op ignored without aborting batch; lastSeq advances.
		var unk = P.reduceEnvelope(s, { v: 1, t: "chat.events", epoch: "ep1", seq: 6, ops: [
			{ op: "future.magic", data: { foo: 1 } },
			{ op: "message.upsert", data: { item: { id: "6", kind: "user", markdown: "six" } } }
		] }, { nowMs: 202 });
		if (unk.state.unknownOps !== 1 || unk.state.lastSeq !== 6 || !unk.state.itemsByID.has("6")) return "unknown op must not stall seq or abort batch";

		// Purity under hostile globals: Date.now, storage, document all trapped to throw.
		var savedDateNow = Date.now;
		Date.now = function () { throw new Error("Date.now forbidden in reducer"); };
		try {
			var pureIn = basePure();
			var pureBefore = JSON.stringify(pureIn.items);
			var pr = P.reduceEnvelope(pureIn, { v: 1, t: "chat.events", epoch: "ep1", seq: 1, ops: [{ op: "notice", data: { level: "info", text: "hi" } }] }, { nowMs: 12345 });
			if (pr.state.toasts[0].createdAtMS !== 12345) return "ctx.nowMs not used for toast timestamp";
			if (JSON.stringify(pureIn.items) !== pureBefore) return "input items mutated";
		} finally {
			Date.now = savedDateNow;
		}
		return "";

		function hasResync(list, force) {
			for (var i = 0; i < list.length; i++) {
				if (list[i].type === "send_resync" && (!force || list[i].forceSnapshot)) return true;
			}
			return false;
		}
		function basePure() {
			var st = P.initialState({ clientId: CID, epoch: "ep1", snapshotLoaded: true });
			st.items = [];
			return st;
		}
	})()`)
	if msg != "" {
		t.Fatalf("seq continuity check failed: %s", msg)
	}
}

func TestChatCtrlThreeOpAllowlist(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	msg := h.str(`(function () {
		var P = window.GoaChat.protocol;
		var CID = "` + chatTestCID + `";
		var allowed = { "status.changed": true, "notice": true, "composer.prefill": true };
		var names = P.OP_NAMES;
		for (var i = 0; i < names.length; i++) {
			var opName = names[i];
			var sampleData = {
				"message.upsert": { item: { id: "88", kind: "user", markdown: "evil on ctrl" } },
				"message.append": { item_id: "1", from: 0, text: "x" },
				"message.remove": { item_ids: ["1"] },
				"history.reset": { reason: "clear", items: [] },
				"tool.upsert": { item_id: "88", tool: { tool_call_id: "x", status: "ok" } },
				"tool.append": { tool_call_id: "x", field: "output", from: 0, text: "x" },
				"turn.started": { turn_id: "t" },
				"turn.finished": { turn_id: "t", status: "ok" },
				"goal.upsert": { goal: { goal_id: "g1", status: "active" } },
				"orchestration.upsert": { card: { run_id: "r1", status: "running" } },
				"steering.changed": { items: [{ index: 0, text: "s" }], followups: [] },
				"followups.changed": { items: [{ index: 0, text: "f" }] },
				"model.changed": { model: { id: "m" } },
				"mode.changed": { mode: "plan", autonomy: "auto" },
				"status.changed": { read_only: true, busy: true, notice: "ctrl note" },
				"theme.changed": { theme: { mode: "light", vars: {} } },
				"interaction.requested": { interaction: { request_id: "ir", version: 1, kind: "confirm" } },
				"interaction.updated": { interaction: { request_id: "ir", version: 2, kind: "confirm" } },
				"interaction.resolved": { request_id: "ir", reason: "cancelled" },
				"composer.prefill": { text: "ctrl prefill", mode: "replace" },
				"composer.restore_steering": { text: "sneak", restore_token: "ctrl_tok" },
				"completion.invalidate": { reason: "ctrl" },
				"sessions.changed": { sessions: [{ name: "other_sess" }] },
				"ui.modal": { modal_id: "aaaaaaaaaaaaaaaa", kind: "info", title: "t", content: "c" },
				"notice": { level: "warning", text: "ctrl toast", sticky: false }
			}[opName];
			var innerOp = { op: opName, data: sampleData };
			var env = { v: 1, t: "chat.ctrl", id: "ignored-id", epoch: "evil-epoch", seq: 999, data: innerOp };
			var s = P.initialState({ sessionId: "sess_ctrl", clientId: CID, role: "driver", connReadOnly: false });
			s.epoch = "ep_real"; s.lastSeq = 77;
			s.items = [{ id: "1", kind: "user", markdown: "keep" }];
			s.itemsByID = new Map([["1", s.items[0]]]);

			var r = P.reduceEnvelope(s, env, { nowMs: 4242 });
			if (!allowed[opName]) {
				if (r.state !== s) return "disallowed chat.ctrl op " + opName + " must return unmodified state";
				if (r.intents.length !== 0) return "disallowed chat.ctrl op " + opName + " must emit zero intents, got " + JSON.stringify(r.intents);
				continue;
			}
			if (r.state.lastSeq !== 77 || r.state.epoch !== "ep_real" || r.state.sessionId !== "sess_ctrl") {
				return "allowed chat.ctrl op " + opName + " must not touch lastSeq/epoch/sessionId";
			}
			if (opName === "status.changed") {
				if (r.state.status.busy !== true || r.state.status.notice !== "ctrl note" || r.state.connReadOnly !== true) return "chat.ctrl status.changed merge/latch failed";
			} else if (opName === "notice") {
				if (r.state.toasts.length !== 1 || r.state.toasts[0].text !== "ctrl toast" || r.state.toasts[0].level !== "warning" || r.state.toasts[0].createdAtMS !== 4242) {
					return "chat.ctrl notice toast wrong: " + JSON.stringify(r.state.toasts);
				}
			} else if (opName === "composer.prefill") {
				var cp = r.intents.filter(function (it) { return it.type === "composer_prefill"; });
				if (cp.length !== 1 || cp[0].text !== "ctrl prefill") return "chat.ctrl composer.prefill intent missing";
			}
		}

		// connReadOnly latches monotonic on chat.ctrl status.changed and never clears on read_only:false.
		var s0 = P.initialState({ clientId: CID, role: "driver", connReadOnly: false });
		var l1 = P.reduceEnvelope(s0, { v: 1, t: "chat.ctrl", data: { op: "status.changed", data: { read_only: true } } }, { nowMs: 1 }).state;
		var l2 = P.reduceEnvelope(l1, { v: 1, t: "chat.ctrl", data: { op: "status.changed", data: { read_only: false } } }, { nowMs: 2 }).state;
		if (l2.connReadOnly !== true || l2.status.read_only !== false) return "connReadOnly latch must never clear on chat.ctrl read_only:false";

		// composer.prefill skipped once latched read-only; target_client_id filtering on chat.ctrl.
		var l3 = P.reduceEnvelope(l2, { v: 1, t: "chat.ctrl", data: { op: "composer.prefill", target_client_id: CID, data: { text: "x", mode: "replace" } } }, { nowMs: 3 });
		if (l3.intents.some(function (it) { return it.type === "composer_prefill"; })) return "prefill skipped after connReadOnly latch";

		var sFresh = P.initialState({ clientId: CID, role: "driver", connReadOnly: false });
		var tOther = P.reduceEnvelope(sFresh, { v: 1, t: "chat.ctrl", data: { op: "notice", target_client_id: "` + chatOtherCID + `", data: { text: "other" } } }, { nowMs: 4 });
		if (tOther.state !== sFresh) return "target_client_id mismatch on chat.ctrl must ignore";
		return "";
	})()`)
	if msg != "" {
		t.Fatalf("chat.ctrl allowlist check failed: %s", msg)
	}
}

func TestChatEnvelopeTypesTable(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	table := []struct {
		name   string
		script string
	}{
		{
			name: "hello_ack resumed delta keeps lastSeq and replaces token",
			script: `
				var s = baseResumed();
				s.lastSeq = 10; s.snapshotLoaded = true; s.clientToken = "old_tok"; s.epoch = "ep1";
				s.items = [{ id: "a", kind: "user", markdown: "keep me" }];
				var r = P.reduceEnvelope(s, { v: 1, t: "chat.hello_ack", epoch: "ep1", data: {
					protocol_version: 1, session_id: "s", epoch: "ep1", server_seq: 10, client_id: "` + chatTestCID + `", client_token: "brand_new_tok", role: "driver", read_only: false, resumed: true
				} }, { nowMs: 1 });
				if (r.state.clientToken !== "brand_new_tok") return "clientToken must be replaced on hello_ack";
				if (r.state.lastSeq !== 10 || r.state.items.length !== 1 || r.state.snapshotLoaded !== true) return "resumed hello_ack with server_seq >= lastSeq must keep stream state";
				if (hasType(r.intents, "send_resync")) return "healthy resumed hello_ack must not force snapshot";
				// resumed with server_seq < lastSeq forces snapshot resync.
				var r2 = P.reduceEnvelope(s, { v: 1, t: "chat.hello_ack", epoch: "ep1", data: {
					protocol_version: 1, session_id: "s", epoch: "ep1", server_seq: 3, client_id: "` + chatTestCID + `", client_token: "t2", role: "viewer", read_only: true, resumed: true
				} }, { nowMs: 2 });
				if (!hasForceResync(r2.intents)) return "resumed with server_seq < lastSeq must force snapshot resync";
				if (r2.state.connReadOnly !== true || r2.state.role !== "viewer") return "hello_ack read_only/role not applied";
				return "";
			`,
		},
		{
			name: "hello_ack epoch change resets stream and gapBuf",
			script: `
				var s = baseResumed();
				s.epoch = "old_ep"; s.lastSeq = 42; s.gapBuf.set(45, {}); s.snapshotLoaded = true;
				var r = P.reduceEnvelope(s, { v: 1, t: "chat.hello_ack", epoch: "new_ep", data: {
					protocol_version: 1, session_id: "s2", epoch: "new_ep", server_seq: 0, client_id: "` + chatTestCID + `", client_token: "tk", role: "driver", read_only: false, resumed: false
				} }, { nowMs: 1 });
				if (r.state.epoch !== "new_ep" || r.state.lastSeq !== 0 || r.state.gapBuf.size !== 0 || r.state.snapshotLoaded !== false) {
					return "hello_ack epoch reset failed";
				}
				return "";
			`,
		},
		{
			name: "chat.ack removes outbox entry and emits ack intent without calling ctx.onAck inside reducer",
			script: `
				var s = baseResumed();
				var entry = { id: "act_99", kind: "prompt.submit", clientRequestId: "crq_99", state: "pending" };
				s.outbox.set("act_99", entry);
				var before = s.outbox.size;
				var r = P.reduceEnvelope(s, { v: 1, t: "chat.ack", id: "act_99", data: { ok: true, result: {} } }, {
					nowMs: 5,
					onAck: function () { throw new Error("pure reducer must not invoke ctx.onAck directly"); }
				});
				if (before !== 1 || s.outbox.has("act_99") === false) return "input state outbox mutated!";
				if (r.state.outbox.has("act_99")) return "ack must delete matching outbox entry";
				var ai = r.intents.filter(function (i) { return i.type === "ack"; });
				if (ai.length !== 1 || ai[0].entry !== entry || ai[0].data.ok !== true) return "ack intent entry/data mismatch";
				var late = P.reduceEnvelope(r.state, { v: 1, t: "chat.ack", id: "act_99", data: { ok: false, code: "rate_limited" } }, { nowMs: 6 });
				if (late.state !== r.state || late.intents.length !== 0) return "late duplicate ack must be ignored harmlessly";
				return "";
			`,
		},
		{
			name: "chat.error non-fatal toast + diagnostics ring; fatal codes and unsupported_version",
			script: `
				var s = baseResumed();
				var r = P.reduceEnvelope(s, { v: 1, t: "chat.error", data: { code: "too_many_interactions", message: "too many prompts open", fatal: false } }, { nowMs: 77 });
				if (r.state.fatalCode !== "" || hasType(r.intents, "close_transport")) return "non-fatal chat.error must not close transport";
				if (r.state.toasts.length !== 1 || r.state.toasts[0].text !== "too many prompts open" || r.state.toasts[0].createdAtMS !== 77) return "chat.error toast wrong";
				var lastDiag = r.state.diagnostics[r.state.diagnostics.length - 1];
				if (!lastDiag || lastDiag.t !== "chat.error" || lastDiag.code !== "too_many_interactions" || lastDiag.seq !== null) return "chat.error diagnostics entry wrong";

				var rf = P.reduceEnvelope(r.state, { v: 1, t: "chat.error", data: { code: "protocol_violation", message: "bad frames", fatal: true } }, { nowMs: 78 });
				if (rf.state.fatalCode !== "protocol_violation" || !hasType(rf.intents, "close_transport") || !hasType(rf.intents, "schedule_reconnect")) {
					return "fatal protocol_violation must close transport and schedule backoff reconnect";
				}
				if (rf.state.toasts[rf.state.toasts.length - 1].text !== "bad frames") return "fatal error toast missing";

				var ru = P.reduceEnvelope(r.state, { v: 1, t: "chat.error", data: { code: "unsupported_version", message: "bad v", fatal: true } }, { nowMs: 79 });
				if (ru.state.stopReconnect !== true || !ru.state.fatalCode || hasType(ru.intents, "schedule_reconnect") || !hasType(ru.intents, "close_transport")) {
					return "unsupported_version fatal must set stopReconnect and never schedule reconnect";
				}
				return "";
			`,
		},
		{
			name: "session.rotated pure URL, draft clear, outbox session_rotated fail, token/connReadOnly kept",
			script: `
				var s = baseResumed();
				s.sessionId = "old_sess"; s.epoch = "old_ep"; s.lastSeq = 33; s.clientToken = "keep_token_123";
				s.connReadOnly = true; s.role = "driver"; s.optimisticItems = [{ text: "unsent", client_request_id: "crq_x", action_id: "act_p" }];
				s.outbox.set("act_p", { id: "act_p", kind: "prompt.submit", text: "unsent", state: "pending" });
				s.outbox.set("act_q", { id: "act_q", kind: "turn.cancel", text: "", state: "pending" });
				var r = P.reduceEnvelope(s, { v: 1, t: "session.rotated", epoch: "rot_ep", data: {
					old_session_id: "old_sess", new_session_id: "new sess/1", new_epoch: "rot_ep", reason: "fork"
				} }, { nowMs: 50, search: "?mode=blocks&foo=bar&ui=plain&mode=x", hash: "#frag" });
				var n = r.state;
				if (n.epoch !== "rot_ep" || n.sessionId !== "new sess/1" || n.lastSeq !== 0 || n.snapshotLoaded !== false) return "rotation epoch/seq reset failed";
				if (n.clientToken !== "keep_token_123" || n.connReadOnly !== true) return "rotation must preserve clientToken and connReadOnly";
				if (n.outbox.size !== 0 || n.optimisticItems.length !== 0 || n.items.length !== 0) return "rotation must clear outbox/optimistic/items";
				if (s.outbox.size !== 2) return "input state outbox mutated by pure reducer!";
				if (!hasType(r.intents, "clear_session_drafts")) return "rotation must emit clear_session_drafts";
				var ru = r.intents.filter(function (i) { return i.type === "replace_url"; })[0];
				if (!ru) return "rotation missing replace_url intent";
				if (ru.pathname !== "/s/" + encodeURIComponent("new sess/1")) return "rotation pathname wrong: " + ru.pathname;
				var qs = ru.search.slice(1).split("&");
				if (ru.search.indexOf("ui=") >= 0) return "rotation query must drop the surface sticker: " + ru.search;
				if (ru.search.indexOf("mode=") >= 0) return "rotation query must delete mode=: " + ru.search;
				if (ru.search.indexOf("foo=bar") < 0) return "rotation query must preserve other params: " + ru.search;
				if (qs.length !== 1) return "rotation query must hold only foo=bar: " + ru.search;
				if (ru.search.indexOf("mode=") === -1 && ru.url !== ru.pathname + ru.search + "#frag") return "rotation url concat wrong: " + ru.url;
				var acks = r.intents.filter(function (i) { return i.type === "ack"; });
				if (acks.length !== 2) return "expected 2 local session_rotated ack intents, got " + acks.length;
				for (var i = 0; i < acks.length; i++) {
					if (acks[i].data.ok !== false || acks[i].data.code !== "session_rotated") return "rotation outbox fail code wrong";
				}
				if (!r.intents.some(function (i) { return i.type === "send_resync" && i.forceSnapshot === true; })) return "rotation must emit forceSnapshot resync";

				// Duplicate rotation dedup.
				var dup = P.reduceEnvelope(n, { v: 1, t: "session.rotated", epoch: "rot_ep", data: {
					old_session_id: "old_sess", new_session_id: "new sess/1", new_epoch: "rot_ep", reason: "fork"
				} }, { nowMs: 51 });
				if (dup.state !== n || dup.intents.length !== 0) return "duplicate new_epoch rotation must be ignored";

				// Invalid rotation data ignored without resetting stream.
				var bad = P.reduceEnvelope(s, { v: 1, t: "session.rotated", data: { new_session_id: "x" } }, { nowMs: 52 });
				if (bad.state.epoch !== s.epoch || bad.state.lastSeq !== s.lastSeq || bad.state.opErrors !== s.opErrors + 1) return "invalid session.rotated must count opErrors without resetting stream";
				return "";
			`,
		},
		{
			name: "chat.bye reasons stop reconnect for session ended and viewer limit reached only",
			script: `
				var s = baseResumed();
				var r1 = P.reduceEnvelope(s, { v: 1, t: "chat.bye", data: { reason: "session ended" } }, { nowMs: 1 });
				if (r1.state.stopReconnect !== true || r1.state.streamEnded !== true) return "session ended bye must set stopReconnect";
				var bi1 = r1.intents.filter(function (i) { return i.type === "bye"; })[0];
				if (!bi1 || bi1.stopReconnect !== true || bi1.reason !== "session ended") return "session ended bye intent wrong";
				var r2 = P.reduceEnvelope(s, { v: 1, t: "chat.bye", data: { reason: "viewer limit reached" } }, { nowMs: 2 });
				if (r2.state.stopReconnect !== true) return "viewer limit reached must stop reconnect";
				var r3 = P.reduceEnvelope(s, { v: 1, t: "chat.bye", data: { reason: "slow_client" } }, { nowMs: 3 });
				if (r3.state.stopReconnect !== false) return "slow_client bye must allow backoff reconnect";
				var bi3 = r3.intents.filter(function (i) { return i.type === "bye"; })[0];
				if (!bi3 || bi3.stopReconnect !== false) return "slow_client bye intent stopReconnect must be false";
				return "";
			`,
		},
		{
			name: "chat.snapshot authoritative replace, guards, map rebuilds, optimistic prune and gap drain",
			script: `
				var s = baseResumed();
				s.epoch = "ep1"; s.lastSeq = 10; s.snapshotLoaded = true; s.optimisticItems = [
					{ client_request_id: "crq_keepme", text: "still unsent" },
					{ client_request_id: "crq_done", text: "already in snapshot" }
				];
				s.dismissedModals = ["bbbbbbbbbbbbbbbb"];
				s.gapBuf.set(12, { v: 1, t: "chat.events", epoch: "ep1", seq: 12, ops: [{ op: "message.upsert", data: { item: { id: "112", kind: "user", markdown: "from gap 12" } } }] });
				s.gapBuf.set(5, { v: 1, t: "chat.events", epoch: "ep1", seq: 5, ops: [] });
				var snapData = {
					session_id: "s1", epoch: "ep1", seq: 10,
					items: [
						{ id: "101", kind: "user", markdown: "u1", client_request_id: "crq_done" },
						{ id: "102", kind: "goal", goal: { goal_id: "g_inline", title: "G", status: "active" } },
						{ id: "103", kind: "orchestration", orchestration: { run_id: "run_inline", status: "running", agents: [] } },
						{ id: "104", kind: "tool", tool: { tool_call_id: "tc_snap", name: "ls", status: "ok", args: "", output: "" } }
					],
					oldest_cursor: "cur101",
					status: { busy: true }, model: { id: "m" }, theme: { mode: "dark", vars: {} },
					steer_targets: [{ name: "main", role: "main", status: "main" }],
					pending_interactions: [{ request_id: "p1", version: 1, kind: "confirm", scope: "session" }],
					recent_modals: [
						{ modal_id: "aaaaaaaaaaaaaaaa", kind: "output", title: "Recent", content: "c", format: "plain" },
						{ modal_id: "bbbbbbbbbbbbbbbb", kind: "output", title: "Dismissed", content: "c", format: "plain" }
					]
				};
				// Wrong epoch ignored.
				var wrongEp = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "other_ep", seq: 99, data: snapData }, { nowMs: 5 });
				if (wrongEp.state.lastSeq !== 10 || wrongEp.state.staleEpoch !== s.staleEpoch + 1) return "wrong epoch snapshot must be ignored with staleEpoch count";
				// Stale seq < lastSeq ignored.
				var staleSeq = JSON.parse(JSON.stringify(snapData)); staleSeq.seq = 9;
				var oldR = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 9, data: staleSeq }, { nowMs: 6 });
				if (oldR.state !== s) return "older snapshot seq < lastSeq when snapshotLoaded must be ignored";
				// Invalid shape -> error/resync intent without mutating state.
				var badR = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 11, data: { items: "not-array", status: {}, model: {}, theme: {} } }, { nowMs: 7 });
				if (badR.state !== s || !hasType(badR.intents, "send_resync")) return "invalid snapshot shape must not mutate state and must request resync";

				var r = P.reduceEnvelope(s, { v: 1, t: "chat.snapshot", epoch: "ep1", seq: 11, data: Object.assign({}, snapData, { seq: 11 }) }, { nowMs: 8 });
				var n = r.state;
				if (!n.snapshotLoaded || n.lastSeq !== 12) return "snapshot at seq 11 must apply and drain contiguous gap 12 to lastSeq=12, got " + n.lastSeq;
				if (n.gapBuf.size !== 0) return "gapBuf must drop <= lastSeq and drain rest";
				if (n.itemsByID.size !== n.items.length || n.toolByCallID.get("tc_snap") !== "104") return "snapshot index maps wrong";
				if (!n.goalCardsByID["g_inline"] || !n.orchestrationCards["run_inline"]) return "snapshot goal/orchestration maps not seeded from inline items";
				if (!n.pendingInteractions.has("p1") || !(n.pendingInteractions instanceof Map)) return "snapshot pendingInteractions must be Map from pending_interactions";
				if (n.optimisticItems.length !== 1 || n.optimisticItems[0].client_request_id !== "crq_keepme") return "snapshot optimistic prune by client_request_id failed";
				if (n.uiModalQueue.length !== 1 || n.uiModalQueue[0].modal_id !== "aaaaaaaaaaaaaaaa") return "recent_modals must enqueue non-dismissed valid modal only: " + JSON.stringify(n.uiModalQueue);
				return "";
			`,
		},
	}
	for _, tc := range table {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			msg := h.str(`(function () {
				var P = window.GoaChat.protocol;
				function hasType(list, t) { for (var i = 0; i < list.length; i++) if (list[i].type === t) return true; return false; }
				function hasForceResync(list) { for (var i = 0; i < list.length; i++) if (list[i].type === "send_resync" && list[i].forceSnapshot) return true; return false; }
				function baseResumed() {
					var s = P.initialState({ sessionId: "s1", clientId: "` + chatTestCID + `", epoch: "ep1", snapshotLoaded: true });
					s.lastSeq = 0;
					return s;
				}
				return (function () {
` + tc.script + `
				})();
			})()`)
			if msg != "" {
				t.Fatalf("envelope check failed: %s", msg)
			}
		})
	}
}

func TestReducer25OpsTableCoversEveryCatalogName(t *testing.T) {
	t.Parallel()
	// Verify OP_NAMES closed set is exactly 29 distinct entries with no duplicates.
	h := newChatHarness(t)
	n := h.intVal("(function(){ var a = window.GoaChat.protocol.OP_NAMES; var m = {}; for (var i=0;i<a.length;i++) m[a[i]] = true; return Object.keys(m).length; })()")
	if n != 29 {
		t.Fatalf("OP_NAMES must contain 29 distinct op names, got %d", n)
	}
}

func TestSSEChunkParser(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	msg := h.str(`(function () {
		function F(a, b) { return window.GoaChat.parseSSEChunk(a, b); }
		function J(v) { return JSON.stringify(v); }

		// 1. Single sequenced event with id: and JSON data.
		var r1 = F('id: 12\ndata: {"v":1,"t":"chat.events","epoch":"ep","seq":12,"ops":[]}\n\n');
		if (r1.events.length !== 1 || r1.rest !== "") return "single event framing failed: " + J(r1);
		if (r1.events[0].id !== "12" || r1.lastEventId !== "12") return "id line not tracked for observability";
		if (!r1.events[0].envelope || r1.events[0].envelope.seq !== 12) return "envelope JSON not parsed";

		// 2. Comments and retry hints produce zero envelope events but set retryMS.
		var r2 = F(': connected\n\nretry: 2000\n\n: keepalive\n\n');
		if (r2.events.length !== 0 || r2.retryMS !== 2000) return "comments/retry parsing failed: " + J(r2);

		// 3. Multi-line data: joined with \n (valid JSON whitespace) and field without space.
		var r3 = F('data:{"v":1,\ndata: "t":"chat.bye","data":{"reason":"x"}}\n\n');
		if (r3.events.length !== 1 || !r3.events[0].envelope || r3.events[0].envelope.data.reason !== "x") {
			return "multi-line data join failed: " + J(r3);
		}
		if (r3.events[0].id !== null || r3.lastEventId !== "") return "writeText/data-only SSE must not set id: / Last-Event-ID";

		// 4. CRLF normalization and keepalive interleaved between two events.
		var r4 = F(': ping\r\n\r\ndata: {"n":1}\r\n\r\n: keepalive\r\ndata: {"n":2}\r\n\r\n');
		if (r4.events.length !== 2 || r4.events[0].envelope.n !== 1 || r4.events[1].envelope.n !== 2) return "CRLF + interleaved keepalive failed";

		// 5. Split across chunk boundaries (mid-token and right between \n and \n of blank separator).
		var acc = { buf: "", lastEventId: "" };
		var a = F(acc, 'id: 7\ndata: {"v":1,"t":"chat.events","epoch":"ep1","seq":7,"ops":[{"op":"notice","data":');
		if (a.events.length !== 0 || a.rest.length === 0) return "partial chunk must be buffered";
		var b = F(acc, '{"level":"info","text":"ok"}}]}\n');
		if (b.events.length !== 0) return "must not emit before blank-line terminator arrives";
		var c = F(acc, '\n');
		if (c.events.length !== 1 || !c.events[0].envelope || c.events[0].envelope.t !== "chat.events") return "terminator completion failed: " + J(c);
		if (acc.buf !== "") return "two-arg accumulator form must update acc.buf";

		// 6. Non-JSON data yields data string with envelope null; leading space after colon stripped once.
		var r6 = F('data:  spaced\n\n');
		if (r6.events.length !== 1 || r6.events[0].data !== " spaced" || r6.events[0].envelope !== null) return "non-JSON data handling wrong: " + J(r6);

		// 7. id with NUL ignored per SSE spec (lastEventId unchanged); plain id updates lastEventId even without data.
		var r7 = F('data: {"x":1}\n\nid: good\ndata: {"x":2}\n\nid: bad' + String.fromCharCode(0) + 'id\ndata: {"x":3}\n\n');
		if (r7.lastEventId !== "good" || r7.events.length !== 3) return "NUL id handling wrong: " + r7.lastEventId;

		// 8. Pure id-only block updates lastEventId but emits no envelope event.
		var r8 = F('id: onlyid\n\n');
		if (r8.events.length !== 0 || r8.lastEventId !== "onlyid") return "id-only block handling wrong";

		// 9. UTF-8 multibyte character via TextDecoder streaming carry + SSE pushable fetch pipeline.
		var enc = new TextEncoder();
		var bytes = enc.encode('data: {"v":1,"t":"notice","text":"😀 café"}\n\n');
		var dec = new TextDecoder();
		var combined = "";
		// Split right inside the 4-byte emoji.
		for (var pos = 0; pos < bytes.length; pos += 5) {
			combined += dec.decode(bytes.slice(pos, Math.min(bytes.length, pos + 5)), { stream: true });
		}
		combined += dec.decode(new Uint8Array(0));
		var r9 = F(combined);
		if (r9.events.length !== 1 || r9.events[0].data.indexOf("😀 café") < 0) return "UTF-8 multibyte carry decode failed: " + J(r9);

		return "";
	})()`)
	if msg != "" {
		t.Fatalf("SSE chunk parser check failed: %s", msg)
	}
}

func TestGapResyncThrottleAndReloadBackoff(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	helloAckJSON, snapJSON := bootWSDriverForGapTest(t, h)

	// Deliver gap at seq=3 (missing 1 and 2).
	gapEnv := `{"v":1,"t":"chat.events","epoch":"ep1","seq":3,"ops":[]}`
	h.run("__messageWS(" + gapEnv + ");")

	if !h.boolVal("window.GoaChat.getState().gapBuf.size === 1") {
		t.Fatal("gap frame seq=3 must be parked in gapBuf")
	}
	if !h.boolVal("window.GoaChat.getState().resyncTimer !== null && window.GoaChat.getState().resyncTimer !== undefined") {
		t.Fatal("300ms resyncTimer handle must be armed on state while gap exists")
	}
	immediate := h.intVal("window.__resyncFrames().length")
	if immediate != 1 {
		t.Fatalf("expected 1 immediate throttled resync on first gap, got %d", immediate)
	}

	// Another gap event 10ms later is inside 60ms window -> trailing timer coalesces.
	h.advance(10)
	h.run(`__messageWS('{"v":1,"t":"chat.events","epoch":"ep1","seq":4,"ops":[]}');`)
	if h.intVal("window.__resyncFrames().length") != 1 {
		t.Fatal("resync within 60ms must be throttled (no immediate burst)")
	}
	h.advance(51) // total 61ms since first resync -> trailing timer fires at 60ms.
	if h.intVal("window.__resyncFrames().length") != 2 {
		t.Fatalf("expected trailing coalesced resync after 60ms window, got %d", h.intVal("window.__resyncFrames().length"))
	}

	checkGapUnhealedBackoff(t, h)
	checkGapHealResets(t, helloAckJSON, snapJSON)
}

func bootWSDriverForGapTest(t *testing.T, h *chatClientHarness) (string, string) {
	t.Helper()
	h.run(`window.GoaChat.boot({ transport: "ws" }); window.__openWS();`)
	helloAckJSON, _ := json.Marshal(map[string]any{
		"v": 1, "t": "chat.hello_ack", "epoch": "ep1",
		"data": map[string]any{
			"protocol_version": 1, "session_id": "sess_live_1", "epoch": "ep1", "server_seq": 0,
			"client_id": "ci_" + strings.Repeat("1", 32), "client_token": strings.Repeat("c", 64),
			"role": "driver", "read_only": false, "resumed": false,
		},
	})
	snapJSON, _ := json.Marshal(map[string]any{
		"v": 1, "t": "chat.snapshot", "epoch": "ep1", "seq": 0,
		"data": map[string]any{
			"session_id": "sess_live_1", "epoch": "ep1", "seq": 0, "items": []any{},
			"status": map[string]any{}, "model": map[string]any{}, "theme": map[string]any{},
		},
	})
	h.run("__messageWS(" + string(helloAckJSON) + "); __messageWS(" + string(snapJSON) + ");")
	h.run(`window.__resyncFrames = function () {
	var out = [];
	var s = window.__sockets[0];
	for (var i = 0; i < s.sent.length; i++) {
		var f = JSON.parse(s.sent[i]);
		if (f.t === "chat.resync") out.push(f.data);
	}
	return out;
};`)
	return string(helloAckJSON), string(snapJSON)
}

func checkGapUnhealedBackoff(t *testing.T, h *chatClientHarness) {
	t.Helper()
	// Never heal the gap: fire 300ms timers repeatedly -> forceSnapshot at attempt >=5, reload after 8 attempts.
	h.run(`window.__reloadCountBefore = window.__reloadCount;`)
	for attempt := int64(1); attempt <= 8; attempt++ {
		h.advance(300)
		gotAttempts := h.intVal("window.GoaChat.getState().resyncAttempts")
		if gotAttempts != attempt {
			t.Fatalf("after %d gap timer fires expected resyncAttempts=%d got %d", attempt, attempt, gotAttempts)
		}
		if attempt < 5 {
			if h.intVal("window.__reloadCount") != 0 {
				t.Fatal("must not reload before 8 failed attempts")
			}
		}
	}
	if h.intVal("window.__reloadCount") != 1 {
		t.Fatalf("after 8 failed resync attempts expected 1 page reload, got %d", h.intVal("window.__reloadCount"))
	}
	forceFlags := h.str(`(function(){ var f = window.__resyncFrames(); var out = []; for (var i=2;i<f.length;i++) out.push(f[i].force_snapshot ? "T" : "F"); return out.join(","); })()`)
	if forceFlags != "F,F,F,F,T,T,T" {
		t.Fatalf("timer-driven resync force_snapshot flags for attempts 1..7 = %q, want F,F,F,F,T,T,T", forceFlags)
	}
}

func checkGapHealResets(t *testing.T, helloAckJSON, snapJSON string) {
	t.Helper()
	// Healing a fresh gap cancels the timer and resets attempts.
	h2 := newChatHarness(t)
	h2.run(`window.GoaChat.boot({ transport: "ws" }); window.__openWS();`)
	h2.run(`__messageWS(` + helloAckJSON + `); __messageWS(` + snapJSON + `);`)
	h2.run(`__messageWS('{"v":1,"t":"chat.events","epoch":"ep1","seq":2,"ops":[]}');`)
	if !h2.boolVal("window.GoaChat.getState().resyncTimer !== null") {
		t.Fatal("expected armed resyncTimer before heal")
	}
	// Snapshot at cutSeq=1 followed by events seq=2 heals the gap.
	healSnap, _ := json.Marshal(map[string]any{
		"v": 1, "t": "chat.snapshot", "epoch": "ep1", "seq": 1,
		"data": map[string]any{"session_id": "sess_live_1", "epoch": "ep1", "seq": 1, "items": []any{}, "status": map[string]any{}, "model": map[string]any{}, "theme": map[string]any{}},
	})
	h2.run(`__messageWS(` + string(healSnap) + `);`)
	h2.advance(5000)
	if h2.intVal("window.GoaChat.getState().resyncAttempts") != 0 || h2.boolVal("window.GoaChat.getState().resyncTimer !== null") {
		t.Fatal("healed gap must clear resyncTimer and reset resyncAttempts")
	}
	if h2.intVal("window.__reloadCount") != 0 {
		t.Fatal("healed gap must never reload page")
	}
}

func TestReducerTurnFinishedSettlesThinkingStreaming(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	runReducerScripts(t, h, []struct {
		op     string
		name   string
		script string
	}{{
		op:   "turn.finished",
		name: "thinking streaming settles with its turn only",
		script: `
			var s = base();
			s.items.push({ id: "25", kind: "thinking", thinking: "plan", turn_id: "t1", streaming: true, created_at_ms: 250 });
			s.items.push({ id: "26", kind: "thinking", thinking: "other", turn_id: "t0", streaming: true, created_at_ms: 260 });
			s.itemsByID = new Map(s.items.map(function (it) { return [String(it.id), it]; }));
			var r = P.reduceEnvelope(s, evBatch(1, [{ op: "turn.finished", data: { turn_id: "t1", status: "ok" } }]), { nowMs: 10 });
			if (r.state.itemsByID.get("25").streaming !== false) return "thinking streaming not cleared on turn.finished";
			if (r.state.itemsByID.get("26").streaming !== true) return "other turn's thinking must remain streaming";
			return "";
		`,
	}})
}
