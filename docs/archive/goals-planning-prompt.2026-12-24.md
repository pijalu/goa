<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Closed: Goals-enabled prompt does not direct model to plan long work using goals

**Status:** CLOSED — 2026-12-24 (`date +%F`).  
**Origin:** Moved from `bugs.md` (`# To fix`) — `## Goals-enabled prompt does not direct model to plan long work using goals`. All ten micro-goals M1.1–M4.1 were marked `— **DONE**` and committed before archiving; final pre-archive and merged-tree verification passed before moving anything out of `bugs.md`.  
**Companion execution record:** [`bugs-execution-record.2026-12-24.md`](bugs-execution-record.2026-12-24.md) (`docs/archive/bugs-execution-record.2026-12-24.md`) — preserves `## Sequencing, micro-task goals and gates` (M1.1–M4.1 DONE entries, contracts, commit hashes, benchmark summaries) and the full final-verification evidence record.  
**Merged verification HEAD at sweep:** `66a7080be194594ed45be9b65e11269820aa45c2` (tree code identical to `0e6e670e` fix; `66a7080b` touched `bugs.md` only).

## Closure summary and fix commit

- **Fix commit:** `26215b927745b7c97a3d48a787fc212e6c94c004` (`26215b9` / `26215b92`) — `feat(goal,prompts): direct model to plan long work as micro-goals (M4.1)`.
- **`bugs.md` tracking commit:** `46c8ccd5a22880e5719f2655510feb601cca8d17` (`46c8ccd5`) — `docs(bugs): mark M4.1 done at 26215b9` (marked item 10 `— **DONE**`).
- **Implementation summary:**
  - `prompts/goal/planning.md` + embedded `GoalPlanningGuidance()` (`//go:embed`, SPDX stripped via `embeddoc.ParseDocument`): directs model to plan long work as ordered micro-goals with `completionCriterion`/`verifyCommand`, `handover`/`freshContext` pointer limits (~350/~250 chars within 400/280 rune excerpts), sequential `create` queue order, `add_todo` inside active goal, USER-ONLY boundaries, verify+commit before `complete`, and self-qualifies on `create` tooling-off refusal (plan/work without goals, never retry `create`).
  - `GoalInjector.GoalsEnabled` (`nil`/`false` → legacy `""`; `true` → `GoalPlanningGuidance()` only when no active goal exists; `ActiveGoalProgress` unchanged). Wired live via `goalCreateGate` (`cfg.Tools.Enabled.Goal || opts.Goal`) into `initGoalSystem` (`subsystems.go`). Delivered through `persistGoalReminder` as one append-only `[goal]` `Role:User` message; `SystemPrompt` and prior history untouched.
  - `goal.md` compacted to 2708 bytes (2750 ceiling unraised) carrying the plan-as-goals clause while keeping all `TestGoalDescriptionGuard` / `TestGoalDescriptionAutonomyBoundary` strings/bans and create tooling-off rule.
  - `BuildDynamicGoalProgress` `Todos:none` hint (`core/goal/todos_none_hint.md`) self-qualified on goal creation being enabled/accepted and byte-stable; `BuildStaticGoalReminder` untouched. `docs/GOALS.md` documents planning long work as micro-goal queues.


## M4.1 recorded validation evidence (RED, tests, quality gates, real-PTY Runs 1–3 and cleanup)

- RED before implementation: `TestGoalDescriptionPlanAsGoals` (missing `ordered micro-goals` / `not prose-only plans`), `TestBuildDynamicGoalProgress_NoTodosPlanDecomposition` failed on unmodified prod code; new API tests failed RED (0 `[goal]` planning guidance user messages on wire vs expected 1). All GREEN under `-race` (<100ms per test).
- `verifyCommand` (`go test -count=1 -race -cover -timeout 300s ./prompts/... ./core/goal/... ./core ./internal/agentic/... ./internal/app/... ./tools/... ./docs`) exit 0; `go vet`/`staticcheck` exit 0; exact 30 `gocognit` / 26 `gocyclo` pre-existing entries (0 new on changed functions).
- **M4.1 real-PTY Runs 1–3 (mock SSE raw request JSON + `tui.TermEmulator` 50x200 replay):**
  - **Run 1 (`tools.enabled.goal=true`):** guidance user msg count 1 in `req-1` and 1 in `req-2` (4 → 6 messages, exact prefix-preserving, `prompt_cache_key` preserved `goa_e7efb17ef491e758d791c8ac1ab888c74748d5e274165c38d77db2bafcb9`), system clean, `goal` tool desc (2670B) planning clause present. Markers `1111_first_reply_done` and `zzzz_second_reply_done` found in TermEmulator.
  - **Run 2 (startup `tools.enabled.goal=false`, toggled via `/tools:goal:on` and `/tools:goal:off`):** `req-1` guidance 0; after `/tools:goal:on` `req-2` guidance 1; after `/tools:goal:off` `req-3` total still 1 (append-only, no duplicate); history prefix-preserving; system clean in all; goal tool advertised `[true, true, false]`; `prompt_cache_key` `goa_524996d03e500a0cff43eae4f215c53d9b6bbf5cf0fdf8038d3c259e7cdd` on req1/2 and rotated to `goa_9931440cfb24952d453237a0b19e516fc34b3f649370905415228887829c` on req3 when `tools[]` changed (no key reuse across diverging histories). Markers `111_off_reply_a_done`, `zzz_on_reply_b_done`, `777_off_reply_c_done` verified.
  - **Run 3 (scripted `goal create` ALPHA `freshContext` then BETA then `goal list`):** pre-interrupt live snapshot while process alive (and model-visible `goal list` in `req-4`) showed 1 ACTIVE ALPHA (`M41RUN3_ALPHA`) + 1 queued BETA (`M41RUN3_BETA`) in creation order (`2026-12-23T23:14:00.143999+01:00` < `2026-12-23T23:14:00.270663+01:00`; durable `upcoming-goals.json` holds only BETA); 84 raw requests captured, system clean in all, same-key request chains strictly prefix-preserving, fresh-context begin rotated `prompt_cache_key` (`goa_a573cfb119d1e79fc1748343fbf5f3d474b9b01fcc53c9b12e5c1b02f1ac` → `goa_fbb09ecf7db85ea9ed304dba1b4d34ffce6599b5639213d3a0bde98a4ec6`); post-interrupt queue still has BETA. Markers `111_queued_both_done`, `M41RUN3_ALPHA`, `M41RUN3_BETA` verified.
  - **M4.1 Runs 1–3 exact stopped PIDs/ports and cleanup (from `pids_ports.json` / `m41_pty_results.json` and commit `26215b92`):**
    - Run 1: `goa` PID `6262`, `ptydrive` PID `6260`, mock PID `6259`, mock port `61325` — `ps -p` all empty (`ps_p_all_empty=true`), `pgrep` `goa` empty, port free (`port_free=true`).
    - Run 2: `goa` PID `6411`, `ptydrive` PID `6409`, mock PID `6408`, mock port `61332` — all `ps`/`pgrep`/port checks true.
    - Run 3: `goa` PID `6568`, `ptydrive` PID `6565`, mock PID `6563`, mock port `61340` — all `ps`/`pgrep`/port checks true.
    - All attempts `ps` empty (`all_attempts_ps_empty=true`), `pgrep -f` patterns `[g]oa-m41-1qKQit/goa`, `[g]oa-m41-1qKQit/ptydrive`, `[m]ock_sse.py`, `[e]mureplay_bin` all `[]`; all 8 ports (`61325`, `61332`, `61340`, `61182`, `61189`, `61128`, `61135`, `61111`) verified free (`ports_free` all `true`); earlier attempt `(goa, ptydrive, mock, port)` tuples `(99410,99408,99407,61182)`, `(99530,99528,99517,61189)`, `(94342,94340,94339,61128)`, `(94454,94452,94440,61135)`, `(93303,93301,93300,61111)` also verified dead/free after `kill -9` where needed. Scratch `$SCRATCH` removed after verification; no browser sessions opened.
  - Full verbatim M4.1 commit message below contains complete RED/verification details.


## Final merged-tree M4.1 fresh-session request-JSON check (item 5 final sweep)

### Fresh `tools.enabled.goal: true` no-goal session raw mock-SSE request JSON verification

- Fresh isolated project with `.goa/config.yaml` `tools: {enabled: {goal: true}}` (plus `goals.done_gate: off`, `verify_commands: false`, `judge: off`), fresh `GOA_HOME`/`HOME` config pointing at mock SSE on `127.0.0.1:52233`, real PTY with Kitty active (`goa` PID `15701`). No goal exists (`active_goal_events=0`; `goal` tool never called by mock replies).
- Turn 1 prompt `"Plan a 3-part refactor of auth"` → raw request body `req-1.json` (`messages` count 4, roles `['system', 'user', 'user', 'user']`):
  - Planning guidance appears **exactly 1 time** as `role:"user"` message(s) containing both `"[goal]"` and the full `prompts/goal/planning.md` body (`PLANNING` body strip SPDX comment).
  - `goal` tool `function.description` (length 2670) contains the exact planning clause `Plan long or multi-part work as ordered micro-goals (create with completionCriterion, verifyCommand, handover to a committed spec, add_todo inside each active goal), not prose-only plans.` (`planning_clause_present_t1=True`).
  - System prompt clean: no `role:"system"` message and no top-level `system` string contains `PLANNING` guidance or `"[goal]"` (`system_clean_both=True`).
- Turn 2 prompt `"also add tests"` → raw request body `req-2.json` (`messages` count 4 → 6):
  - Guidance still appears **1 time** (no duplicate reminder injected).
  - Strictly append-only prefix preserving: `messages2[:4]` canonical-JSON equal to all of `messages1` (`turn2_prefix_preserving=True`).
  - `goal` planning clause present (`True`), system prompt clean, and `prompt_cache_key` unchanged: `goa_6cd09fa6aebbbe06237ffc6d445fa4d8f953992975678a82b8602a26ff0b` (`goa_6cd09fa6aebbbe06237ffc6d445fa4d8f953992975678a82b8602a26ff0b`).
- `tui.TermEmulator` replay filmstrips `M01` and `M02` visually verified: both prompts and reply markers `1111_m4_plan_reply_done` and `zzzz_m4_second_reply_done` on screen, followed by `__GOA_EXIT_CODE__=0` and clean `WRAPSH$ echo SHELL_CLEAN_CHECK` → `SHELL_CLEAN_CHECK` → `WRAPSH$` shell with zero `;1:3u`.
- Raw request JSON bodies preserved outside repo at `/tmp/final_sweep_evidence/m4_requests/turn1_req-1.json`, `/tmp/final_sweep_evidence/m4_requests/turn2_req-2.json` (and `persisted_runB/mock/`).


## Process/port cleanup record (final sweep + M4.1 Runs 1–3)

## Process shutdown, `kill -9` / `ps` / `pgrep` / port verification (exact stopped PIDs and ports)

- **Clean `/quit` exits (`goa` binaries — zero SIGKILL needed):** all four `goa` processes exited cleanly with exit code `0` (`__GOA_EXIT_CODE__=0` printed by wrapper shell and observed) and were gone from `ps` (`ps -p` empty, `goa_kill9_in_cleanup_pids=[]`): single-baseline `goa` PID `10969`, orchestration `goa1` PID `12039`, external-pause second `goa` PID `14957`, M4.1 session `goa` PID `15701`.
- **Mock SSE servers stopped with `kill -9` (SIGKILL) and reaped (`Popen.poll() == -9`):** mock PIDs `[10964, 11983, 15698]` — single mock PID `10964` on `127.0.0.1:52200`, orchestration mock PID `11983` on `127.0.0.1:52215`, M4.1 mock PID `15698` on `127.0.0.1:52233`. `was_alive_before_kill9=True` and `reaped_poll=-9` for all three.
- **PTY wrapper shells (`/bin/sh -i`) stopped with `kill -9` after clean `goa` exit proofs and shell checks, then reaped with blocking `waitpid`:** wrapper shell PIDs `[10967, 11984, 14934, 15699]` (all four reaped so zero zombie entries remained in `ps`).
- **Observed tool/child PIDs:** 31 non-goa/non-wrapper/non-mock child PIDs tracked ([10973, 11151, 13280, 13283, 13285, 13302, 13307, 13405, 13421, 13467, 13496, 13497, 13617, 13619, 13666, 13846, 14109, 14181, 14198, 14214, 14264, 14344, 14362, 14720, 14724, 14727, 14729, 14755, 14762, 14804, 15699]); all exited on gate release or were terminated by Esc cancel process-group teardown (`esc_hold` bash PIDs `[14264, 14720, 14724]` killed on Esc before cleanup ran) — zero extra SIGKILL needed on child PIDs (`child_kill9_pids=[]`, `process_groups_sigkilled=[]`).
- **Total tracked PIDs checked with `ps -p`:** 41 PIDs `[10964, 10967, 10969, 10973, 11151, 11983, 11984, 12039, 13280, 13283, 13285, 13302, 13307, 13405, 13421, 13467, 13496, 13497, 13617, 13619, 13666, 13846, 14109, 14181, 14198, 14214, 14264, 14344, 14362, 14720, 14724, 14727, 14729, 14755, 14762, 14804, 14934, 14957, 15698, 15699, 15701]` → `ps -p <all> -o pid=,stat=,args=` stdout completely empty (`ps_p_combined_output == ""`, `ps_p_all_empty=True`), verified both inside the harness before deleting scratch and again from an independent fresh shell after script exit (41 PIDs, `ps` stdout `''`).
- **`pgrep -f` checks all empty** (`pgrep_all_empty=True`, and repeated via `pgrep -fl` from a fresh shell → all `EMPTY`): patterns `/tmp/final_sweep/go[a]`, `/tmp/final_sweep/run[A-Z]/`, `mock_swee[p].py`, `render_scree[n]`, `esc_hol[d]_`.
- **Mock ports all closed:** `127.0.0.1:52200` (single), `127.0.0.1:52215` (orch), `127.0.0.1:52233` (m4) — TCP `connect_ex` returned `61` (`ECONNREFUSED`) and `SO_REUSEADDR` bind succeeded for all three (`ports_all_closed=True`); independent post-exit socket checks also returned `connect_ex=61`.
- **Scratch deletion ordering honored:** runtime scratch dirs `['/tmp/final_sweep/runSingle', '/tmp/final_sweep/runA', '/tmp/final_sweep/runB']` were deleted **only after** `ps -p`, `pgrep -f` and port-closure checks all passed (`scratch_deleted_after_ps_verification=True`). Persisted evidence kept outside the repository at `/tmp/final_sweep_evidence/` (`sweep_results.json`, `cleanup_report.json`, `filmstrip_*.raw/.txt`, `pty_*.raw`, `m4_requests/`, `persisted_run*`); scripts/binaries at `/tmp/final_sweep/` (no running processes).
- **No servers or browsers started:** only loopback mock SSE HTTP servers (all killed and verified closed) and PTY `goa` instances; zero `goa server` and zero Chrome/browser instances launched. A pre-existing unrelated host `goa` process (PID `35816`, started `Wed Dec 23 15:26:35 2026`, hours before validation, not under `/tmp/final_sweep`) was neither spawned nor touched by this task.


## Per-fix-commit recorded evidence (verbatim commit messages)

Each block below is the exact `git log -1 --format=%B` body of the listed commit, preserved verbatim so RED reproductions, test names, coverage, benchmarks, real-PTY PID/port records and cleanup proofs are never lost.

### `26215b92` (`26215b927745b7c97a3d48a787fc212e6c94c004`) — feat(goal,prompts): direct model to plan long work as micro-goals (M4.1)

```text
feat(goal,prompts): direct model to plan long work as micro-goals (M4.1)

Adds goals-enabled planning guidance injected when goal create is live-enabled
and no goal exists, plus a plan-as-goals clause in goal.md and a self-qualified
decomposition hint on the active-goal Todos:none progress block.

- prompts/goal/planning.md + GoalPlanningGuidance() (//go:embed, SPDX header
  stripped via embeddoc.ParseDocument): plans long work as ordered micro-goals
  with completionCriterion/verifyCommand, handover/freshContext pointer limits
  (~350/~250 chars within 400/280 rune excerpts), sequential create queue order,
  add_todo inside active goal, USER-ONLY boundaries, verify+commit before
  complete, and self-qualifies on create tooling-off refusal (plan/work without
  goals, never retry create).
- GoalInjector.GoalsEnabled (nil/false -> legacy "", true -> GoalPlanningGuidance
  only when no goal; ActiveGoalProgress unchanged). Wired live via goalCreateGate
  (cfg.Tools.Enabled.Goal || opts.Goal) into initGoalSystem in subsystems.go.
  Delivered through persistGoalReminder as one append-only [goal] Role:User
  message; SystemPrompt and prior history untouched.
- goal.md compacted to 2708 bytes (ceiling 2750 unraised) with plan-as-goals
  clause; all TestGoalDescriptionGuard and TestGoalDescriptionAutonomyBoundary
  strings/bans and create tooling-off rule preserved.
- BuildDynamicGoalProgress Todos:none hint (core/goal/todos_none_hint.md) is
  self-qualified on goal creation being enabled/accepted and byte-stable;
  BuildStaticGoalReminder untouched.
- docs/GOALS.md documents planning long work as micro-goal queues.

RED evidence (captured before implementation):
- Unmodified prod code: TestGoalDescriptionPlanAsGoals failed missing
  "ordered micro-goals" / "not prose-only plans";
  TestBuildDynamicGoalProgress_NoTodosPlanDecomposition failed missing
  goal create / completionCriterion / verifyCommand / enabled-when phrasing.
- New API stubs/unwired: TestGoalPlanningGuidance,
  TestGoalInjector_GoalsEnabledPlanningGuidance,
  TestGoalPlanningReminder_AppendOnlyUserDelivery and
  TestInitGoalSystem_LiveGateInjectsPlanningGuidance failed RED (injector returned
  "" and wire requests had 0 [goal] planning guidance user messages, want 1).
  All pass under -race (<100ms per test, named subtests, no sleeps).

Verification:
- verifyCommand exit 0 (go test -count=1 -race -cover -timeout 300s
  ./prompts/... ./core/goal/... ./core ./internal/agentic/... ./internal/app/...
  ./tools/... ./docs) including tools/schema_size_test.go and docs tests.
- Quality tools run separately: go vet ./... (exit 0), staticcheck ./... (exit 0),
  gocognit -over 15 . (30 pre-existing warnings only, 0 on changed/new funcs;
  examples: TestRuntimeCancel_OutcomesReportCancelledNotCrashed
  core/orchestrator/cancellation_test.go:20 cognit 62,
  TestOrchestrateTemplateCompletions
  core/commands/orchestrate_template_input_test.go:334 cognit 53,
  assertOverlayFrameBox internal/app/orchestrator_browser_filmstrip_test.go:112
  cognit 37, runDoctorConsole internal/app/doctor_cli.go:39 cognit 22),
  gocyclo -over 12 . (26 pre-existing warnings only, 0 on changed/new funcs;
  examples: assertOverlayFrameBox
  internal/app/orchestrator_browser_filmstrip_test.go:112 cyclo 34,
  TestAgentStreamStampsSessionIDFallback
  internal/agentic/agent_sessionid_test.go:60 cyclo 15,
  (*App).handleChatEvent internal/app/events_control.go:173 cyclo 13).
- Real-PTY mock-SSE Runs 1-3 on raw captured request JSON (127.0.0.1):
  Run 1 (tools.enabled.goal=true): guidance user msg count 1 in req-1 and 1 in
  req-2 (4 -> 6 messages, exact prefix-preserving, prompt_cache_key preserved
  goa_e7efb17ef491e758d791c8ac1ab888c74748d5e274165c38d77db2bafcb9), system clean,
  goal tool desc (2670B) has planning clause.
  Run 2 (startup tools.enabled.goal=false): req-1 guidance 0; after /tools:goal:on
  req-2 guidance 1; after /tools:goal:off req-3 total still 1 (append-only, no
  duplicate appended), history prefix-preserving, system clean in all, goal tool
  advertised [true,true,false]; cache keys
  goa_524996d03e500a0cff43eae4f215c53d9b6bbf5cf0fdf8038d3c259e7cdd (req1/2) and
  goa_9931440cfb24952d453237a0b19e516fc34b3f649370905415228887829c (req3 rotated
  when tools[] changed; no key reused across diverging history).
  Run 3 (scripted goal create ALPHA freshContext then BETA then goal list): live
  pre-interrupt snapshot while process alive (and model-visible goal list in req-4)
  shows 1 ACTIVE ALPHA + 1 queued BETA in creation order (ALPHA 23:14:00.143999
  < BETA 23:14:00.270663; durable upcoming-goals.json holds only BETA); 84 raw
  requests captured, system clean in all, same-key request chains strictly
  prefix-preserving, fresh-context begin rotated prompt_cache_key (initial
  goa_a573cfb119d1e79fc1748343fbf5f3d474b9b01fcc53c9b12e5c1b02f1ac -> fresh
  goa_fbb09ecf7db85ea9ed304dba1b4d34ffce6599b5639213d3a0bde98a4ec6).
  tui.TermEmulator (50x200) confirmed markers on all three runs.
  Cleanup: kill -9 and ps/pgrep/port-bind verified for all runs. Final Run 1-3
  stopped PIDs/ports: Run 1 goa 6262, ptydrive 6260, mock 6259, port 61325;
  Run 2 goa 6411, ptydrive 6409, mock 6408, port 61332; Run 3 goa 6568,
  ptydrive 6565, mock 6563, port 61340. Earlier attempt PIDs/ports also verified
  dead/free: (99410,99408,99407,61182), (99530,99528,99517,61189),
  (94342,94340,94339,61128), (94454,94452,94440,61135), (93303,93301,93300,61111).
  $SCRATCH removed after verification; no browser sessions opened.
```


## Original item from `bugs.md` (verbatim)

The section below is reproduced byte-for-byte from `bugs.md` at `66a7080be194594ed45be9b65e11269820aa45c2` before reduction (including Observed/Expected, root-cause context, related defects, fix plan, test approach and validation steps):

## Goals-enabled prompt does not direct model to plan long work using goals

- **Observed:** With goals enabled (`tools.enabled.goal: true`, the default), Goa never tells the model that planning long, multi-part, or multi-phase work should be done **using goals** — decomposing the plan into ordered micro-goals with `completionCriterion`, `verifyCommand`, `handover` (and `freshContext` per unit where appropriate), queueing them one ACTIVE goal at a time, and tracking intra-goal steps with `add_todo`. In practice the model plans in prose in chat, writes markdown plan files (`PLAN.md`), or creates one oversized goal and improvises — so goal gates, `verifyCommand` enforcement, and queue auto-continuation never govern the plan as a whole. Observed directly in this session: asked to "plan the complete plan using goals", planning details were drafted in chat before goal creation, and goal reminders truncated long objectives/handoffs in fresh contexts.
- **Expected:** When goals are enabled (goal `create` accepted: live `tools.enabled.goal`/`opts.Goal` flag on, or a goal already exists), model-facing prompt text explicitly directs the model to **plan long/non-trivial work using goals**: represent the plan as ordered micro-goals (each with measurable `completionCriterion`, single `verifyCommand`, self-contained spec pointer + `handover`, ordered `add_todo` steps inside each active goal) executed sequentially through the goal queue rather than prose-only plans or un-enforced chat checklists. When goal creation is disabled (`create` would be refused as tooling off), guidance must NOT push goal creation (injection gated off and text self-qualifying on `create` availability) so the model never enters create-refused loops.

### Context & root cause

1. **Tool schema description is the only always-present goal text and omits plan-as-goals doctrine.** The `goal` tool is always registered in `toolRegistry` (`internal/app/subsystems.go:391-399`, `registerGoalTools` in `internal/app/subsystems_goal.go:360`); `tools.enabled.goal` (`goalCreateGate`, `internal/app/subsystems_goal.go:314-316`) gates only autonomous `create` via `createAllowed` (`subsystems_goal.go:383-386`: `createFlagOn() || manager.Mode.GetGoal().Goal != nil`). Description comes from embedded `prompts/goal/goal.md` via `prompts/goal/descriptions.go:GoalDescription()`. Lines 10-13 say "Put non-trivial work in a goal even when nobody asked: the gate is the point" and lines 22-26 cover queueing options, but nothing says **planning itself** should be expressed and executed as a goal queue with per-goal criteria/verifyCommands and per-goal todos instead of prose plans or `PLAN.md` checklists. Line 22 ("Never on greetings/vague asks w/o verifiable end state") can further push models to answer "plan X" with prose only.
2. **Zero goal reminders exist at planning time (goals enabled, no active goal yet).** `GoalInjector.ActiveGoalReminder()` (`core/goal_injection_wrapper.go:21-34`) returns `""` when `result.Goal == nil`. `Agent.persistGoalReminder` (`internal/agentic/agent_turn_lifecycle.go:501-524`) skips empty reminders and otherwise appends `[goal]\n...` as a `Role: User` history message once per distinct static reminder (dedup via `a.lastPersistedGoalReminder`) — never touching `SystemPrompt` or earlier messages. So at the exact moment the model decides how to plan (no goal exists yet), it receives **no goal guidance in messages at all**, only the tool schema description.
3. **Active-goal reminders teach single-goal iteration, not multi-goal plan decomposition.** `BuildStaticGoalReminder` (`core/goal/injection.go:11-78`) covers one active goal's turn loop and completion rules; `BuildDynamicGoalProgress` (`core/goal/injection.go:90-111`) `Todos: none` hint says "For multi-step work, decompose it into ordered todos with the goal tool's add_todo action" — only intra-goal todos, never decomposing a long plan into queued micro-goals via `goal create`. Also these reminder strings are hardcoded Go literals: **new prompt text must live in `//go:embed` Markdown files** per project Key Conventions ("All prompts embedded via `//go:embed` Markdown files — no hardcoded prompt text").
4. **Fresh-context truncation & budget constraints that prompt text and plans must respect:**
   - `prompts/goal/descriptions_test.go` `TestGoalDescriptionGuard` enforces `1000 <= len(GoalDescription()) <= 2750` (body currently ~2.65 KB — only ~100 chars headroom!) and required keywords `create`, `update`, `complete`, `blocked`, `expectation`, `verifyCommand`, `add_todo`, `update_todo`, `postpone`, `promote`. `TestGoalDescriptionAutonomyBoundary` pins `"no approval needed"`, `"USER-ONLY"`, `"REFUSED"`, `"/goal:cancel"`, `"suppressing"`, `"non-trivial work in a goal"`, `"prove it"` and forbids `"fails→auto-block"` and `"- cancel: rm goal"`. `tools/schema_size_test.go` also checks tool schema size.
   - `GoalDriver.runTurn` (`core/goal_driver.go:405-418`) runs `FreshContext: true` goals via `RunFresh(ctx, ContinuationPrompt, begin=true)` on the **first driver turn after the creating turn ends**. `agentManagerRunner.RunFresh` (`internal/app/subsystems_goal.go:286-300`) calls `agent.SetHistory(nil)` (wipes conversation to system prompt), `ResetConversationID()` (new provider cache key — satisfies Hard Rule 7), and `agent.Run`. The model then sees `ContinuationPrompt` plus `persistGoalReminder` output built by `BuildStaticGoalReminder` + `BuildDynamicGoalProgress` (`core/goal/injection.go`), which **truncate** `Objective` to **400 runes** (`ExcerptObjectiveLen`), `CompletionCriterion`/`VerifyCommand`/`Handoff` to **280 runes** (`ExcerptFieldLen`) (`core/goal/serialize.go:27-32`) — while `todoSummaryLine` (`core/goal/todo.go:44-67`) prints **full todo titles** (`it.Title`, untruncated). Done-gate verification uses the full stored criterion/verifyCommand (`core/goal/gate.go`), not the truncated excerpts. Consequence: any instruction that must survive a fresh-context reset belongs in a committed spec file on disk (`bugs.md` sections), inside the first ~380 runes of `objective` / ~250 runes of `handover` as a pointer to that spec, and in full **todo titles** (`add_todo` before the creating turn ends for already-active goals; as step 1 of `bugs.md` spec for queued goals).

### Fix plan

1. **New embedded planning prompt `prompts/goal/planning.md`** (with SPDX HTML header matching `goal.md`) + exported `GoalPlanningGuidance() string` in `prompts/goal/descriptions.go` (`//go:embed planning.md`, parsed via `embeddoc.ParseDocument` so SPDX/HTML comments are stripped, same pattern as `GoalDescription()`). Keep body dense (~1200–2000 chars) and cover:
   - **Self-qualifying precondition:** applies while goal `create` is enabled/accepted; if `create` is refused as tooling off, plan/work without goals and never retry `create`.
   - **Plan using goals, not prose:** for non-trivial, multi-step, multi-file, or long-horizon work (and any "plan X" / "plan the complete plan" request meant to be carried out), express and execute the plan **as goals** — never substitute a chat-only plan, todo prose list, or markdown plan file for executable goals unless the user explicitly asked only for a written document.
   - **Decomposition & goal creation mechanics:** break work into small ordered micro-goals (one verifiable unit/commit each); create with `goal` `create` (first becomes ACTIVE, rest queue in creation order — never parallel `create` bursts when queue order matters; issue sequentially); each goal gets `objective` (put critical pointers in first ~350 chars and point to a committed spec on disk for full detail — reminder excerpts objective at 400 runes and handover at 280 runes), measurable `completionCriterion`, single `verifyCommand` (one command, no `;`/`&&` chains), `freshContext: true` + concise `handover` naming prior contracts for long multi-unit runs. Use `add_todo` inside each ACTIVE goal for ordered steps sharing its context (`update_todo` as done; open todos block `complete`).
   - **Queue & lifecycle discipline:** at most one ACTIVE goal at a time; sequential execution when files overlap (`reorder`/`postpone`/`promote` for order — never autonomously `cancel`, `replace`, or weaken criteria/verifyCommands, which are USER-ONLY); each goal runs its real tests/gates and commits before calling `goal update status=complete` with concrete evidence so the queue auto-starts the next goal. Never mark `complete` after only planning or partial work.
2. **Inject planning guidance when goals are enabled and no goal exists yet, via existing cache-safe append-only user-message channel:**
   - Add optional `GoalsEnabled func() bool` field to `core.GoalInjector` (`core/goal_injection_wrapper.go`). `nil` preserves current behavior (`""` when no goal) so existing unit tests/back-compat callers are unaffected. When `Mode.GetGoal().Goal == nil` and `GoalsEnabled != nil && GoalsEnabled()` → return `promptgoal.GoalPlanningGuidance()` (import `github.com/pijalu/goa/prompts/goal` in package `core` — verify no import cycle: `prompts/goal` imports only `embed` + `internal/embeddoc`). `ActiveGoalProgress()` stays `""` when no goal.
   - Wire `GoalsEnabled` in `internal/app/subsystems_goal.go` (`initGoalSystem`, line ~69, where `GoalInjector` is constructed at `&core.GoalInjector{Mode: manager.Mode}`) to a **live** closure matching `goalCreateGate`: `func() bool { return cfg.Tools.Enabled.Goal || opts.Goal }` — pass the live gate func into `initGoalSystem` (or pass `goalCreateGate(cfg, opts)` from `subsystems.go:390` call site) so `opts.Goal`, config, and in-session `/tools:goal:on|off` toggles all take effect immediately without reconstruction (mirror `goalCreateGate` live-read semantics documented at `subsystems_goal.go:308-316`).
   - **Cache & history safety:** rely on `persistGoalReminder` (`agent_turn_lifecycle.go:507-516`) which appends `[goal]\n...` once per distinct static reminder as `Role: User` and never touches `SystemPrompt` or prior messages — satisfies append-only Hard Rule 7 and provider prompt caching. Because turning the flag off makes `ActiveGoalReminder()` return `""` (and persisted history is never rewritten), the guidance text itself must self-qualify ("While goal `create` is enabled/accepted... if `create` is refused as tooling off, work without goals and never retry").
3. **Compact `prompts/goal/goal.md` to state plan-as-goals rule within 2750-char guard:**
   - Measure current `len(GoalDescription())` in a test/log first. Free ~200–350 chars by tightening non-pinned filler sentences (e.g. verbose Opts/Actions wording) **without** removing any `TestGoalDescriptionGuard` required keyword, any `TestGoalDescriptionAutonomyBoundary` pinned string (`"no approval needed"`, `"USER-ONLY"`, `"REFUSED"`, `"/goal:cancel"`, `"suppressing"`, `"non-trivial work in a goal"`, `"prove it"`), or the `"If create is refused (tooling off), work without goals; never retry"` rule and its meaning.
   - Add concise clause near line 10 ("Put non-trivial work in a goal..."): long or multi-part plans are executed as ordered micro-goals (`create` with `completionCriterion` + `verifyCommand` + `handover` pointing to committed spec, `add_todo` inside each active goal), not prose-only plans. Keep `1000 <= len(d) <= 2750` — **never raise the 2750 ceiling in `descriptions_test.go` to make it pass**. Run `tools/schema_size_test.go` to confirm schema size budget still passes.
4. **Active-goal dynamic progress hint (`core/goal/injection.go` `BuildDynamicGoalProgress`):** in the `Todos: none` branch, mention both levels concisely and self-qualified on `create` availability: track this goal's steps with `add_todo`; for long multi-phase plans, queue follow-up micro-goals via `goal create` (when goal creation is enabled/accepted) each with `completionCriterion`/`verifyCommand` rather than one oversized goal or prose plan. Keep byte-stable for unchanged snapshot. Do NOT grow `BuildStaticGoalReminder` with unconditional goal-creation instructions (active goal may exist while flag is off).
5. **Docs:** update `docs/GOALS.md` (embedded and served as `goa://GOALS` via `docs/docs.go`) with a short subsection explaining goals-enabled planning guidance: model is instructed to plan/execute long work as micro-goal queues with criteria/verifyCommands and per-goal todos; guidance is injected once as an append-only user message only when no goal exists and goal creation is enabled (`tools.enabled.goal`/`opts.Goal`), and `goal` tool description carries the same rule. Update any docs tests if pinned content checks exist.

### Test approach

Write tests FIRST, run against unmodified production code to capture RED failures (compile failures on missing symbols count only if at least behavioral failures on existing symbols also captured — e.g. `GoalDescription()` missing planning text fails RED immediately before implementation; `GoalInjector` with new field tested via reflection-free test after minimal field stub or compile+behavior split with recorded output). Keep unit tests `<100ms`, pure Go (no sleeps, `t.TempDir()` where needed), named `func(*testing.T)` subtests (complexity ≤15 gocognit / ≤12 gocyclo per func).

1. `prompts/goal` tests (`prompts/goal/planning_test.go` or extend `descriptions_test.go` without weakening existing guards):
   - `GoalPlanningGuidance()` non-empty, no `SPDX`, `Copyright (C)`, or `<!--`, contains planning-via-goals doctrine and keywords `create`, `completionCriterion`, `verifyCommand`, `handover`, `add_todo`, `ACTIVE` (or active), `queue`/`reorder`, and self-qualification on `create` refused/disabled/tooling off.
   - `GoalDescription()` contains planning-as-goals wording (pin a stable phrase added to `goal.md`) AND existing `TestGoalDescriptionGuard` (`1000..2750`, keywords) and `TestGoalDescriptionAutonomyBoundary` pass unmodified.
2. `core` `GoalInjector` tests (`core/goal_injection_wrapper_test.go` or new `core/goal_injection_planning_test.go`):
   - No goal + `GoalsEnabled` returning true → `ActiveGoalReminder()` == `GoalPlanningGuidance()` (non-empty), `ActiveGoalProgress()` == `""`, repeated calls byte-identical.
   - No goal + `GoalsEnabled` false → `ActiveGoalReminder()` == `""`; `GoalsEnabled` nil → `""` (back-compat).
   - Live closure toggle (`enabled` bool flipped between calls, no mutex race under `-race` — use `atomic.Bool` in test) flips `ActiveGoalReminder()` immediately.
   - Active goal present → `ActiveGoalReminder()` returns active static reminder (`BuildStaticGoalReminder` behavior preserved, existing assertions green).
3. Agent injection integration test (`internal/agentic` test using `GoalStateProvider` wired to `core.GoalInjector` via adapter, or existing pattern in `internal/agentic/agent_goal_test.go` + `core`/`internal/app` integration): with `GoalsEnabled` true and no goal, first turn appends `[goal]` planning guidance once as `Role: User` message; `SystemPrompt` and `Role: System` messages contain no goal text (extend/reuse `assertGoalSystemClean` pattern in `internal/agentic/goal_context_test.go` — never weaken it); second turn does NOT append duplicate static reminder and request messages are a strict prefix-preserving append of turn 1. With `GoalsEnabled` false, no `[goal]` planning message is appended.
4. `internal/app` wiring tests: live gate from `initGoalSystem` (or helper constructing the `GoalInjector` — extract small helper if `initGoalSystem` isn't directly testable without heavy deps, e.g. `newGoalInjector(mode, goalsEnabled func() bool)` / wire live closure directly and test via `initGoalSystem` with `t.TempDir()` projectDir and `cfg.Tools.Enabled.Goal` true vs false and live mutation). Update any existing `internal/app` test that assumed zero `[goal]` messages at startup with `tools.enabled.goal: true` to assert the new expected guidance (update with rationale in commit, never delete coverage).
5. `core/goal` `BuildDynamicGoalProgress` test for updated `Todos: none` decomposition line (mentions `add_todo` + `goal create` with `completionCriterion`/`verifyCommand` self-qualified on creation enabled, byte-identical for identical snapshot).
6. Full targeted suites with `-race -cover` (single command, no `-run` filter in final verify) and `docs` tests if present.

### Validation steps

1. Quality tools run **separately** (never `;` or `&&`): `go vet ./...`, `staticcheck ./...`, `gocognit -over 15 .`, `gocyclo -over 12 .` — zero new violations on changed functions; list unrelated pre-existing ones.
2. Real model-visible request validation with local mock SSE server + interactive `goa` on a real PTY (guideline #5 — verify actual payload sent to model, not just unit strings):
   - Build `goa` into `$SCRATCH/goa` (`mktemp -d` outside repo or repo-ignored scratch cleaned afterwards). Run a small local mock SSE HTTP server on `127.0.0.1:<port>` that records every raw request JSON body to `$SCRATCH/req-N.json` and returns a minimal valid SSE assistant text completion (and for run 3, scripted `goal` tool calls).
   - **Run 1 (`tools.enabled.goal: true`, default):** start interactive `goa` in PTY inside `$SCRATCH/proj` configured to use mock server (`OPENAI_BASE_URL`/`OPENAI_API_KEY` or provider config — check repo e2e tests for exact env/config override convention before running). Send `"Plan a 3-part refactor of auth"` and let mock return plain text. Assert in captured `req-1.json`: (a) `messages` contains a user message with `[goal]` planning guidance including `completionCriterion`, `verifyCommand`, `add_todo`; (b) `tools` `goal` function description contains the planning-as-goals clause; (c) `system` prompt content does not contain the planning guidance block. Send a second user message `"also add tests"`; assert `req-2.json` `messages` starts with an exact prefix-preserving superset of `req-1.json` messages (append-only, no rewrite) and `[goal]` static planning guidance was NOT appended a second time.
   - **Run 2 (`tools.enabled.goal: false` from startup, no goal):** fresh `goa` with `tools.enabled.goal: false` (project/home config override). Send planning prompt → assert captured `req-1.json` `messages` has NO pre-goal `[goal]` planning guidance message. (Tool description self-qualifies on `create` refusal.) In-session toggle check (`/tools:goal:on` then `/tools:goal:off` or `/config:set tools.enabled.goal true`): assert live gate flips injection for a fresh no-goal session / subsequent state without restart (verify persisted append-only behavior matches documented self-qualification).
   - **Run 3 (scripted goal creation end-to-end via mock tool calls):** mock SSE returns tool-call responses for `goal` `create` (goal 1) then `goal` `create` (goal 2, queued) and then stops/completes or user interrupts cleanly → assert `.goa` goal state / `goal list` shows 1 ACTIVE + 1 queued in creation order and captured requests remain append-only with rotated/preserved cache ID rules (no `prompt_cache_key` reuse across diverging histories).
   - Run `tui.TermEmulator` or inspect raw PTY output filmstrip confirming UI stays healthy and shows goal creation/status cleanly (guideline #5).
   - **Mandatory cleanup:** `kill -9` (SIGINT/SIGTERM may be ignored per project notes) every `goa` PID, mock server PID, PTY wrapper shell PID, and child processes started; verify `ps -p <pids>` empty and `pgrep -f "$SCRATCH/goa"` returns nothing before removing `$SCRATCH`; close any browser sessions only if this task opened them; report exact stopped PIDs and ports in final summary.
