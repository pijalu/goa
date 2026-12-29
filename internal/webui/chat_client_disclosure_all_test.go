// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestCollapseExpandAllPreservesIndividualAndStreamingState(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, T = window.__t, doc = window.document;
  function details(id, selector) {
    var nodes = doc.querySelectorAll('#gchat-stream li[data-item-id="' + id + '"] ' + selector);
    return nodes.length ? nodes[0] : null;
  }
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  var btn = doc.getElementById("gchat-disclosure-toggle");
  if (!btn) return T.fail("collapse/expand-all control missing");
  upsert({ id: "m1", kind: "assistant", markdown: "", thinking: "reason", turn_id: "tm" });
  upsert({ id: "t1", kind: "tool", tool: { name: "read_file", status: "ok", output: "out" } });
  var reasoning = details("m1", "details.gchat-thinking"), tool = details("t1", "details.gchat-tool");
  if (!reasoning || !tool) return T.fail("applicable disclosures missing");
  btn.click();
  var wantName = "Collapse all cards and disclosures";
  if (!reasoning.open || !tool.open || btn.getAttribute("aria-label") !== wantName) {
    return T.fail("expand all did not expand both disclosure kinds (aria-label=" + btn.getAttribute("aria-label") + ")");
  }
  reasoning.open = false;
  upsert({ id: "m1", kind: "assistant", markdown: "", thinking: "reason updated", turn_id: "tm" });
  if (details("m1", "details.gchat-thinking").open) return T.fail("individual state lost on rebuild after expand-all");
  btn.click();
  if (details("m1", "details.gchat-thinking").open || details("t1", "details.gchat-tool").open) return T.fail("collapse all did not collapse disclosures");
  upsert({ id: "live", kind: "assistant", markdown: "", thinking: "stream", streaming: true, turn_id: "tl" });
  if (details("live", "details.gchat-thinking").open) return T.fail("streaming disclosure ignored collapse-all state");
  upsert({ id: "t2", kind: "tool", tool: { name: "write_file", status: "ok", output: "new" } });
  if (details("t2", "details.gchat-tool").open) return T.fail("new tool disclosure ignored collapse-all state");
  btn.click();
  if (!details("live", "details.gchat-thinking").open) return T.fail("expand all did not expand streaming disclosure");
  upsert({ id: "fresh", kind: "assistant", markdown: "", thinking: "fresh", turn_id: "tf" });
  if (!details("fresh", "details.gchat-thinking").open) return T.fail("new disclosure ignored expand-all state");
  upsert({ id: "live", kind: "assistant", markdown: "", thinking: "stream finished", streaming: false, turn_id: "tl" });
  if (!details("live", "details.gchat-thinking").open) return T.fail("global expanded state lost when streaming disclosure settled");
  return T.ok();
  `)
}
