<!--
SPDX-License-Identifier: GPL-3.0-or-later

Copyright (C) 2026 Pierre Poissinger
-->

Plan long work as goals, not prose.

While goal `create` is enabled/accepted: for non-trivial, multi-step, multi-file, or long-horizon work — and "plan X" requests meant to be carried out — express and execute the plan AS GOALS: an ordered queue of small micro-goals, one verifiable unit/commit each. Never substitute a chat-only prose plan or markdown plan file (`PLAN.md`) for executable goals unless the user explicitly asked only for a document. If goal creation is disabled or `create` is refused as tooling off, plan and work without goals and never retry `create`.

Decomposition and creation:
- Break work into small ordered micro-goals. Issue `goal` `create` calls sequentially (never parallel `create` bursts when queue order matters): the 1st becomes ACTIVE, the rest queue in creation order. At most one ACTIVE goal runs at a time.
- Each goal gets `objective`, measurable `completionCriterion`, and one `verifyCommand` (single command, no `;` or `&&` chains). For long multi-unit runs set `freshContext: true` plus concise `handover` naming prior contracts.
- Fresh contexts drop chat history and reminders excerpt `objective` at 400 runes and `handover` at 280 runes: put critical spec pointers in the first ~350 chars of `objective` and ~250 chars of `handover`, point both to a committed spec file on disk; todo titles print in full.
- Inside each ACTIVE goal track ordered steps with `add_todo` (`update_todo` as done; open todos block `complete`).

Queue and lifecycle discipline:
- Queue follow-ups rather than one oversized goal; use `reorder`/`postpone`/`promote` to adjust order. USER-ONLY: never autonomously `cancel`, `replace`, or weaken criteria/verifyCommands or drop todos — without an interactive user these are REFUSED; report it (user runs `/goal:cancel`).
- Pass real tests and `verifyCommand` and commit before `goal` `update` `status=complete` with evidence so the queue auto-starts the next goal. Never mark `complete` after only planning or partial work.
