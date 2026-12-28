// SPDX-License-Identifier: GPL-3.0-or-later
//
// Copyright (C) 2026 Pierre Poissinger

package webui

import "testing"

func TestGoalDetailsRenderAuthoritativeTodoStatuses(t *testing.T) {
	t.Parallel()
	h := newChatHarness(t)
	h.bootDriver()
	chatExpectModalJS(t, h, `
  var T = window.__t, doc = window.document;
  T.batch("goal.upsert", { goal: { goal_id: "g1", title: "Plan", status: "active", todos: [
    { title: "Finished", status: "done" },
    { title: "In progress", status: "in_progress" },
    { title: "Waiting", status: "pending" }
  ] } });
  var indicator = doc.getElementById("gchat-goal-indicator");
  if (!indicator) return T.fail("goal indicator missing");
  indicator.click();
  var rows = doc.querySelectorAll("#gchat-goal-details .gchat-goal-details-todos li");
  if (rows.length !== 3) return T.fail("expected three todo rows, got " + rows.length);
  var expected = ["done", "in_progress", "pending"];
  for (var i = 0; i < rows.length; i++) {
    if (rows[i].getAttribute("data-status") !== expected[i]) return T.fail("todo status not represented for row " + i);
    if (!rows[i].querySelector(".gchat-goal-todo-status")) return T.fail("todo status label missing for row " + i);
  }
  if (rows[0].className.indexOf("is-done") === -1) return T.fail("done todo must be styled completed");
  return T.ok();
  `)
}
