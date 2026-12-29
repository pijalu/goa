// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestTopMenuSetsToolAndThinkingCollapseIndependently(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var G = window.GoaChat, U = G.ui, T = window.__t, doc = window.document;
  var bar = doc.getElementById("gchat-topbar");
  var main = doc.querySelector(".gchat-main");
  var btn = doc.getElementById("gchat-display-menu-btn");
  if (!btn || !bar.contains(btn)) return T.fail("#gchat-display-menu-btn must live in #gchat-topbar");
  if (String(btn.className || "").indexOf("gchat-icon-btn") === -1 &&
      !(btn.parentNode && String(btn.parentNode.className || "").indexOf("gchat-topbar-group") !== -1)) {
    return T.fail("display menu button must live in the topbar icon group");
  }
  if (btn.getAttribute("type") !== "button") return T.fail("display menu button must be type=button");
  if (btn.getAttribute("aria-haspopup") !== "true") return T.fail("display menu button aria-haspopup must be true");
  if (btn.getAttribute("aria-expanded") !== "false") return T.fail("display menu button must start aria-expanded=false");
  if (btn.getAttribute("aria-controls") !== "gchat-display-menu") return T.fail("display menu button aria-controls mismatch");
  if (!btn.querySelector("svg")) return T.fail("display menu button must render an inline svg icon");
  if (bar.querySelectorAll("select").length !== 0) return T.fail("#gchat-topbar must not contain <select>");

  var menu = doc.getElementById("gchat-display-menu");
  if (!menu) return T.fail("missing #gchat-display-menu");
  if (bar.contains(menu) || menu.parentNode !== main) return T.fail("#gchat-display-menu must mount directly under .gchat-main outside #gchat-topbar");
  if (menu.hidden !== true) return T.fail("#gchat-display-menu must start hidden");

  var disc = doc.getElementById("gchat-disclosure-toggle");
  if (!disc || !menu.contains(disc)) return T.fail("#gchat-disclosure-toggle must live inside #gchat-display-menu");
  if (!disc.querySelector("svg.gchat-icon")) return T.fail("#gchat-disclosure-toggle must keep its inline svg icon");
  if (disc.getAttribute("aria-label") !== "Expand all cards and disclosures") {
    return T.fail("#gchat-disclosure-toggle initial aria-label changed: " + disc.getAttribute("aria-label"));
  }

  var toolSel = doc.getElementById("gchat-tool-state-select");
  var thinkSel = doc.getElementById("gchat-thinking-state-select");
  if (!toolSel || !menu.contains(toolSel) || !thinkSel || !menu.contains(thinkSel)) {
    return T.fail("scope state selects missing from #gchat-display-menu");
  }
  function checkOptions(sel, label) {
    var opts = sel.querySelectorAll("option");
    if (opts.length !== 2) return label + " select must have exactly two options";
    if (opts[0].value !== "expanded" || opts[0].textContent !== "Expanded") return label + " first option must be Expanded/expanded";
    if (opts[1].value !== "collapsed" || opts[1].textContent !== "Collapsed") return label + " second option must be Collapsed/collapsed";
    if (sel.hidden) return label + " select must not be hidden itself";
    return null;
  }
  var optErr = checkOptions(toolSel, "tool") || checkOptions(thinkSel, "thinking");
  if (optErr) return T.fail(optErr);

  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function detOf(id, sel) {
    var li = doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    return li ? li.querySelector(sel) : null;
  }
  function allOpen(sel, want) {
    var list = doc.querySelectorAll("#gchat-stream " + sel);
    if (!list.length) return sel + " list unexpectedly empty";
    for (var i = 0; i < list.length; i++) {
      if (list[i].open !== want) return sel + "[" + i + "] open=" + list[i].open + " want " + want;
    }
    return null;
  }
  function setSelect(sel, value) {
    sel.value = value;
    sel.dispatchEvent(new window.Event("change", { bubbles: true }));
  }
  function actionButton(label) {
    var bs = menu.querySelectorAll("button");
    for (var i = 0; i < bs.length; i++) if ((bs[i].textContent || "") === label) return bs[i];
    return null;
  }

  upsert({ id: "t1", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"ls"}', output: "a" } });
  upsert({ id: "t2", kind: "tool", tool: { name: "read", status: "ok", args: '{}', output: "b" } });
  upsert({ id: "th1", kind: "thinking", thinking: "first thought", streaming: false, turn_id: "turn-a" });
  upsert({ id: "m1", kind: "assistant", markdown: "answer", thinking: "reasoning one", streaming: false, turn_id: "turn-b" });

  var liIds = ["t1", "t2", "th1", "m1"];
  var liBefore = {};
  for (var liIdx = 0; liIdx < liIds.length; liIdx++) {
    liBefore[liIds[liIdx]] = doc.querySelector('#gchat-stream li[data-item-id="' + liIds[liIdx] + '"]');
    if (!liBefore[liIds[liIdx]]) return T.fail("missing initial li for " + liIds[liIdx]);
  }
  if (!detOf("t1", "details.gchat-tool").open || detOf("th1", "details.gchat-thinking").open) {
    return T.fail("unexpected built-in defaults (tool open, settled thinking collapsed)");
  }

  btn.click();
  if (menu.hidden !== false || btn.getAttribute("aria-expanded") !== "true") {
    return T.fail("clicking display menu button must open menu and set aria-expanded=true");
  }

  // Expand thinking only: tools stay expanded, thinking opens, future thinking expanded.
  setSelect(thinkSel, "expanded");
  var err = allOpen("details.gchat-thinking", true) || allOpen("details.gchat-tool", true);
  if (err) return T.fail("thinking expand scope wrong: " + err);

  // Collapse tools only: thinking stays expanded, tool disclosureState updated, future tools collapsed.
  setSelect(toolSel, "collapsed");
  err = allOpen("details.gchat-tool", false) || allOpen("details.gchat-thinking", true);
  if (err) return T.fail("tool collapse scope wrong: " + err);
  for (var k = 0; k < liIds.length; k++) {
    var liNow = doc.querySelector('#gchat-stream li[data-item-id="' + liIds[k] + '"]');
    if (liNow !== liBefore[liIds[k]]) return T.fail("scope select replaced <li> for " + liIds[k]);
  }
  // Trigger a rebuild of t1 to prove disclosureState was updated too.
  upsert({ id: "t1", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"ls -la"}', output: "changed" } });
  if (detOf("t1", "details.gchat-tool").open !== false) return T.fail("tool disclosureState not persisted after tool scope collapse");
  upsert({ id: "t_future", kind: "tool", tool: { name: "bash", status: "running", args: '{"command":"sleep 5"}' } });
  if (detOf("t_future", "details.gchat-tool").open !== false) return T.fail("future tool ignored tool collapsed default");

  // Collapse thinking only (covers both :activity and :reasoning keys + future items).
  setSelect(thinkSel, "collapsed");
  err = allOpen("details.gchat-thinking", false) || allOpen("details.gchat-tool", false);
  if (err) return T.fail("thinking collapse scope wrong: " + err);
  upsert({ id: "th_future", kind: "thinking", thinking: "future activity", streaming: false, turn_id: "turn-c" });
  upsert({ id: "m_future", kind: "assistant", markdown: "future reply", thinking: "future reasoning", streaming: false, turn_id: "turn-d" });
  if (detOf("th_future", "details.gchat-thinking").open !== false || detOf("m_future", "details.gchat-thinking").open !== false) {
    return T.fail("future thinking items ignored thinking collapsed default");
  }
  setSelect(thinkSel, "expanded");
  upsert({ id: "th_future2", kind: "thinking", thinking: "future activity two", streaming: false, turn_id: "turn-e" });
  upsert({ id: "m_future2", kind: "assistant", markdown: "future reply 2", thinking: "future reasoning 2", streaming: false, turn_id: "turn-f" });
  if (detOf("th_future2", "details.gchat-thinking").open !== true || detOf("m_future2", "details.gchat-thinking").open !== true) {
    return T.fail("future settled thinking items ignored thinking expanded default");
  }

  // Explicit Expand all / Collapse all buttons + select sync.
  var expandBtn = actionButton("Expand all");
  var collapseBtn = actionButton("Collapse all");
  if (!expandBtn || !collapseBtn) return T.fail("menu missing Expand all / Collapse all buttons");
  setSelect(toolSel, "collapsed");
  expandBtn.click();
  err = allOpen("details.gchat-tool, details.gchat-thinking", true);
  if (err) return T.fail("Expand all failed: " + err);
  if (toolSel.value !== "expanded" || thinkSel.value !== "expanded") return T.fail("Expand all did not sync selects");
  setSelect(thinkSel, "expanded");
  collapseBtn.click();
  err = allOpen("details.gchat-tool, details.gchat-thinking", false);
  if (err) return T.fail("Collapse all failed: " + err);
  if (toolSel.value !== "collapsed" || thinkSel.value !== "collapsed") return T.fail("Collapse all did not sync selects");
  upsert({ id: "t_after_all", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"pwd"}' } });
  if (detOf("t_after_all", "details.gchat-tool").open !== false) return T.fail("Collapse all scope default not applied to future tool");

  // #gchat-disclosure-toggle keeps setDisclosuresExpanded click behavior.
  disc.click();
  if (disc.getAttribute("aria-label") !== "Collapse all cards and disclosures" || !disc.querySelector("svg")) {
    return T.fail("#gchat-disclosure-toggle click did not expand all with updated aria-label/icon");
  }
  err = allOpen("details.gchat-tool, details.gchat-thinking", true);
  if (err) return T.fail("disclosure toggle expand all failed: " + err);
  if (toolSel.value !== "expanded" || thinkSel.value !== "expanded") return T.fail("disclosure toggle did not sync selects");
  disc.click();
  if (disc.getAttribute("aria-label") !== "Expand all cards and disclosures") return T.fail("second disclosure toggle click must collapse all");
  err = allOpen("details.gchat-tool, details.gchat-thinking", false);
  if (err) return T.fail("disclosure toggle collapse all failed: " + err);

  // Dismissal: inside pointerdown stays open, Escape closes + focuses button, outside pointerdown closes.
  menu.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  toolSel.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  if (menu.hidden !== false) return T.fail("pointerdown inside display menu must not close it");
  T.batch("turn.started", { turn_id: "t_disp_menu" });
  toolSel.focus();
  T.key(toolSel, "Escape");
  if (menu.hidden !== true || btn.getAttribute("aria-expanded") !== "false") return T.fail("Escape must close display menu");
  if (doc.activeElement !== btn) return T.fail("Escape closing display menu must return focus to display button");
  if (T.actionsOf("turn.cancel").length !== 0) return T.fail("Escape closing display menu must not cancel turn");

  btn.click();
  if (menu.hidden !== false) return T.fail("display menu must reopen");
  var input = doc.getElementById("gchat-input");
  input.dispatchEvent(new window.Event("pointerdown", { bubbles: true }));
  if (menu.hidden !== true || btn.getAttribute("aria-expanded") !== "false") {
    return T.fail("outside pointerdown must close display menu");
  }
  if (U.setDisclosureScopeOpen) {
    U.setDisclosureScopeOpen("tool", true);
    err = allOpen("details.gchat-tool", true);
    if (err) return T.fail("setDisclosureScopeOpen(tool,true) failed: " + err);
  } else {
    return T.fail("G.ui.setDisclosureScopeOpen must be exported");
  }
  for (var l = 0; l < liIds.length; l++) {
    if (doc.querySelector('#gchat-stream li[data-item-id="' + liIds[l] + '"]') !== liBefore[liIds[l]]) {
      return T.fail("setDisclosureScopeOpen rebuilt <li> for " + liIds[l]);
    }
  }
  return T.ok();
  `)
}

func TestManualDisclosureToggleSyncsStateAndScopeSelects(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  function upsert(item) { T.batch("message.upsert", { item: item }); }
  function toolDet(id) {
    var li = doc.querySelector('#gchat-stream li[data-item-id="' + id + '"]');
    return li ? li.querySelector("details.gchat-tool") : null;
  }
  upsert({ id: "mt1", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"echo 1"}', output: "1" } });
  upsert({ id: "mt2", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"echo 2"}', output: "2" } });
  var d1 = toolDet("mt1"), d2 = toolDet("mt2");
  if (!d1 || !d2 || !d1.open || !d2.open) return T.fail("tool disclosures should start open");

  d1.querySelector("summary").click();
  if (d1.open !== false) return T.fail("summary click must toggle details closed");
  upsert({ id: "mt1", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"echo 1"}', output: "updated" } });
  if (toolDet("mt1").open !== false) return T.fail("manual summary toggle lost from disclosureState on rebuild");

  // toggle event path also records open state and updates select once all match.
  d2.open = false;
  d2.dispatchEvent(new window.Event("toggle", { bubbles: false }));
  var sel = doc.getElementById("gchat-tool-state-select");
  if (!sel || sel.value !== "collapsed") return T.fail("tool select must read collapsed once all tools manually closed, got " + (sel && sel.value));
  upsert({ id: "mt2", kind: "tool", tool: { name: "bash", status: "ok", args: '{"command":"echo 2"}', output: "updated2" } });
  if (toolDet("mt2").open !== false) return T.fail("manual toggle event lost from disclosureState on rebuild");

  d1 = toolDet("mt1");
  d2 = toolDet("mt2");
  d1.querySelector("summary").click();
  if (!toolDet("mt1").open) return T.fail("second summary click must reopen details");
  toolDet("mt2").querySelector("summary").click();
  if (!toolDet("mt2").open || sel.value !== "expanded") return T.fail("select must read expanded once all tools manually reopened");
  return T.ok();
  `)
}
