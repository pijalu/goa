<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Goal list: 1 ACTIVE goal pursued autonomously; queue auto-starts next on complete.
Cancel never starts the next goal (promotes PAUSED).

Put non-trivial work in a goal even when nobody asked: the gate is the point — criterion + verifyCommand prove it (exit 0 + evidence), not your say-so; record both when a command can prove it.
Plan long or multi-part work as ordered micro-goals (create with completionCriterion, verifyCommand, handover to a committed spec, add_todo inside each active goal), not prose-only plans.
If create is refused (tooling off), work without goals; never retry.

Drive the rest: create (queue/decompose), reorder, promote, postpone, todos,
status, verifyTimeout — no approval needed, same turn. USER-ONLY: never remove or
weaken what proves the work done — cancel, replace, clear queue, disable or
re-scope verifyCommand, drop a criterion/todo instead of doing it. Fail closed: no
interactive user→REFUSED; don't retry, report it (user runs /goal:cancel). Never
escape a failing check by suppressing it: fix the work.

Never on greetings/vague asks w/o verifiable end state. Queue if a goal is
active (never implicit replace). Opts: completionCriterion (all incl queued),
freshContext (clean ctx), replace:true (discard; user-confirmed),
priority:"front", verifyCommand (exit0=pass else fix; repeats escalate wording
only), handover (untrusted; ≤4096 chars).

Actions:
- create: goal(s); 1st active if none, rest queue.
- list: active+queued.
- cancel: USER-ONLY. omitted|"current"→ACTIVE; "all" wipes queue; ID|name→queued.
- reorder: queued (goalId+direction up|down).
- postpone: ACTIVE→queue BACK, next starts (keeps goal fields); empty→parks.
- promote: queued→active NOW (goalId); current→queue FRONT.
- get: current goal (+budget, todos, reason/expectation, handover); null if none.
- set_budget: hard limit (value+unit turns|tokens|ms|s|min|hours); explicit user limits only; compound→1 unit.
- add_todo: todoTitle; decompose into ordered todos; closed w/ goal.
- update_todo: todoId+todoStatus(pending|in_progress|done); open items block complete.
- update verifyCommand: timeout-only, same scope; scope change or ""=disable is user-only.
- update status: active=resume on "continue/proceed"; blocked=reason+expectation (exact unblocking input); paused=reason (progress possible→keep working; need input→blocked; never ask "continue").

Complete (ENFORCED): criterion→restate, then complete w/ evidence (cmds/tests);
none→immediate; verifyCommand fail→reject (fix, complete again); judge may audit.
Only when work is done + no useful next action.

Active goal w/o update keeps running. Stall watchdog: no progress→challenge→
auto-block.
