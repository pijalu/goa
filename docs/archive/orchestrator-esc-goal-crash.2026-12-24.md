<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Closed: Esc in orchestrator quits goa to shell instead of stopping work

**Status:** CLOSED — 2026-12-24 (`date +%F`).  
**Origin:** Moved from `bugs.md` (`# To fix`) — `## Esc in orchestrator quits goa to shell instead of stopping work` (plus M1.1 prerequisite plan and commit). All ten micro-goals M1.1–M4.1 were marked `— **DONE**` and committed before archiving; final pre-archive and merged-tree verification passed before moving anything out of `bugs.md`.  
**Companion execution record:** [`bugs-execution-record.2026-12-24.md`](bugs-execution-record.2026-12-24.md) (`docs/archive/bugs-execution-record.2026-12-24.md`) — preserves `## Sequencing, micro-task goals and gates` (M1.1–M4.1 DONE entries, contracts, commit hashes, benchmark summaries) and the full final-verification evidence record.  
**Merged verification HEAD at sweep:** `66a7080be194594ed45be9b65e11269820aa45c2` (tree code identical to `0e6e670e` fix; `66a7080b` touched `bugs.md` only).

## Closure summary and fix commits

Wave 1 (M1.1 → M1.2 → M1.3) fixed wrong-goal billing/completion/pause and nil-snapshot panics in goal binding (`M1.1`), cancel-first turn outcome classification and panic containment across delegate/fanout/launch paths (`M1.2`), and Esc steering-chrome/spinner cleanup, bounded cancel-drain persistence, idempotent terminal restore, panic terminal restore and O_APPEND crash log rotation (`M1.3`). Final merged-tree Kitty PTY validation re-ran multi-agent steering → picker steering → queued bubble with external cross-process goal pause and non-zero tokens → Kitty Esc press+release → clean exit.

| Unit | Fix commit | `bugs.md` tracking commit | Primary change |
|---|---|---|---|
| M1.1 | `8f785c4febd6a56043be316939fc46929957705d` (`8f785c4f`) | Same commit `8f785c4febd6a56043be316939fc46929957705d` (`bugs.md` `— **DONE**` entry + contracts committed inside fix commit `8f785c4f`, verified via `git log -S` on `bugs.md`; pre-M1.1 execution-spec baseline `e0c19ec0`) | ID-safe `GoalMode` `ByID` methods + `ErrNoGoal`/`ErrGoalIDMismatch`, nil-safe ID-scoped `goalModeBinder`, `BindGoalOptions{ResumeGoal bool}` variadic `BindGoalToRuntime`. |
| M1.2 | `c25708b1a9ddeeb460dc12c05faba2c42432442d` (`c25708b1`) | `2ace9e602e11e29218aa0ad351f990637e3abc6a` (`2ace9e60`) | `TurnPanicError` recovery, cancel-first `recordTurnOutcome` (best-effort token accrual on cancel), `DelegateAsync` once-only `agent_finished` + `untrackPending`/`pool.Release` defers + panic containment, `runFanout` worker recover, `Run` `closeDone` defer, `launch` recover + `<-rt.Done()` + `Active.Clear(rt)`, `ClearSteering`. |
| M1.3 | `85fdb1642a0eebff51dd98f7b581b3a4024d0edf` (`85fdb164`) | `b2b903d47f5b141c8cce04a9aa9e3cbb35626f8e` (`b2b903d4`) | `SteeringChrome` `RemoveOldest`/`RemoveMatching`/`Messages`, `restoreSteeringToInput(chat, altE)` (Alt+E restores queue+chrome to draft without auto-send; Esc drops main queue restore + clears chrome), `handleEscape` `cancelActiveOrchestrations` (`rt.Cancel()` + `rt.ClearSteering()`, `Done()` liveness check, once-only `orchStopping` banner), `finishOrchViewCleanup` / tracker `FailAll`, `drainPendingAfterCancel` (200ms) before `run_finished` on cancel, idempotent `ProcessTerminal.stopNow`/`TUI.Stop` + exact `F_GETFL`/`F_SETFL` nonblocking flag restore, `handleMainPanic` bounded restore + `OwnScreen()` fallback, `openCrashLog` O_APPEND 16 MiB rotation. |

### M1.1 explicit plan and commit record (required in this closed plan)

- **M1.1 fix commit:** `8f785c4febd6a56043be316939fc46929957705d` (`8f785c4f`) — `fix(goal,orchestrator): ID-safe GoalMode ByID methods and goalModeBinder (M1.1)`.
- **`bugs.md` plan/DONE provenance:** M1.1 `— **DONE**` entry, contracts, and `bugs.md` update were committed inside fix commit `8f785c4f` itself (`git log -S` on both the M1.1 heading and contract string returns `8f785c4febd6a56043be316939fc46929957705d` for `bugs.md`). Pre-M1.1 code baseline was `e0c19ec0c29f111161a25b5429a98bc5f4db3470` (execution-spec commit); repo merge base `b2332a9d951be3c9d2116bd9bb40fc590ecae8b9`. No separate `docs(bugs)` commit exists for M1.1 because `bugs.md` was committed together with the M1.1 fix (guideline `bugs.md` modifications committed with fix).
- **Scope and contracts delivered by M1.1:**
  - `core/goal`: `ErrNoGoal` (`"no active goal"`) and `ErrGoalIDMismatch` (`"active goal ID mismatch"`) sentinels wired into `requireState` and `CancelGoalByID` (legacy error strings preserved, `errors.Is` works); shared `recordTokenUsageLocked`, `pauseGoalLocked`, `resumeGoalLocked` helpers; atomic ID-scoped `RecordTokenUsageByID`, `PauseGoalByID` (preserves original pause reason on already-paused goal), `MarkCompleteByID`, `ResumeGoalByID`.
  - `goalModeBinder`: nil-safe and ID-scoped `RecordTokens` (never dereferences nil `snap`, returns `(false, nil)` on paused/cleared/mismatched goals); `Delete` via `CancelGoalByID` treating `ErrNoGoal`/`ErrGoalIDMismatch` as benign `nil`; `Complete`/`Block` via `MarkCompleteByID`/`PauseGoalByID` for non-managed goals and `Delete` for managed goals; `isManaged` guards nil receiver.
  - `BindGoalToRuntime(rt, mode, objective, name, goalID string, opts ...BindGoalOptions) error` with backward-compatible `BindGoalOptions{ResumeGoal bool}`: explicit resume (`/orchestrate:resume` in `doResume` and headless `--orchestrate` `startOrchestrate`) passes `ResumeGoal: true` to resume a paused adopted matching goal via `ResumeGoalByID`; non-resume adopt leaves paused goals paused. All callers and tests updated repo-wide.
  - RED before fix: panic at `orchestrator_goal_binder.go:103` on nil snapshot, wrong-goal billing/completion/pause, missing `ByID` methods/sentinels/`BindGoalOptions`. GREEN under `-race` in `core/goal`, `core/commands` and `internal/app` orchestrate tests; `verifyCommand` `go test -count=1 -race -cover -timeout 240s ./core/goal/... ./core/commands/...`.
  - Verbatim M1.1 micro-task plan + DONE entry from `## Sequencing` (`bugs.md`):

1. **M1.1 — ID-safe GoalMode + `goalModeBinder` (`freshContext: true`, todos for goal methods / binder / tests / commit):** — **DONE**
   - Scope: `core/goal/mode.go` (`recordTokenUsageLocked` extraction, `RecordTokenUsageByID`, `PauseGoalByID`, `MarkCompleteByID`, `ResumeGoalByID`, sentinel `ErrNoGoal`/`ErrGoalIDMismatch` on `requireState` & `CancelGoalByID` preserving exact error strings), `core/commands/orchestrator_goal_binder.go` (nil-safe, ID-scoped `RecordTokens`/`Delete`/`Complete`/`Block`), `BindGoalToRuntime` explicit `ResumeGoal` option on adopt path in `core/commands/orchestrate.go` (update all `BindGoalToRuntime` callers — grep repo-wide including server/WebUI — and tests), unit tests in `core/goal/mode_byid_test.go` and `orchestrator_goal_binder_test.go`.
   - `completionCriterion`: new tests failed RED on unmodified code for stated reasons (nil `snap` panic at line 103, wrong-goal billing/completion/pause); all pass with `-race`; `core/goal` and `core/commands` packages pass; committed separately.
   - `verifyCommand`: `go test -count=1 -race -cover -timeout 240s ./core/goal/... ./core/commands/...`
   - Contracts established (for M1.2+): `goal.ErrNoGoal` = `"no active goal"` (returned by `requireState` and `CancelGoalByID`), `goal.ErrGoalIDMismatch` = `"active goal ID mismatch"` (`CancelGoalByID`); `BindGoalToRuntime(rt, mode, objective, name, goalID string, opts ...BindGoalOptions) error` (`BindGoalOptions{ResumeGoal bool}` — `ResumeGoal: true` passed by `/orchestrate:resume` in `doResume` and headless `startOrchestrate`, resumes only paused matching adopted goal via `ResumeGoalByID`); `goalModeBinder` uses ID-scoped methods (`RecordTokenUsageByID`/`CancelGoalByID`/`MarkCompleteByID`/`PauseGoalByID`), so `RecordTokens` never panics on paused/cleared/mismatched goals and returns `(false, nil)` there, and `Delete` treats `ErrNoGoal`/`ErrGoalIDMismatch` as nil. Turn-outcome ordering in `runDelegateTurn`/`runTurnFinished` is still pre-fix until M1.2.


### M1.2 and M1.3 validation highlights

- **M1.2 (`c25708b1`):** 8 numbered RED repro groups on unmodified `e0c19ec0` code (cancel with non-zero stats + `RecordTokens` error/over-budget misreported as `blocked`/`crashed`, `TurnPanicError` panic escapes, `DelegateAsync` panic process death and store append panic, `runFanout` worker panics, `Done()` never closed on `GoalBinder.Complete` panic, `launch` background goroutine process death); GREEN under `-race` (`core/orchestrator` 84.3%→86.2%, `core/commands` 70.5%; downstream `internal/app` `-race` exit 0). Quality tools separate: `go vet`/`staticcheck` 0, exact 30/26 pre-existing complexity sets.
- **M1.3 (`85fdb164`):** concurrent `ProcessTerminal.Stop` RED data race + 8 Kitty pops, R1 behavioral RED suite, R2 compile-symbol RED, incident integration RED before `drainPendingAfterCancel` (0 executor `agent_finished`), PTY unit test `O_NONBLOCK` flag RED. Final `verifyCommand` exit 0 (74.04s). M1.3 real-PTY two-process validation (39 checks all PASS, TermEmulator filmstrip verified): mock server PID `67486` on `127.0.0.1:52332` (`kill -9`), wrapper `/bin/sh -i` PIDs `67487` and `67778` exited cleanly via `exit`; `goa1` PID `67526` stayed alive through Scenario 1 Esc, Scenario 2 cross-process pause and Esc, and idle Esc (`STOP_BANNER_COUNT` stayed 2), editor accepted `after esc`; `goa2` PID `67782` `/quit` exit 0; clean exit Kitty pop `\x1b[<u` count 1, `lflag` `0x4c3` before and after, shell `SHELL_CLEAN_CHECK` clean with zero `;1:3u`; Scenario 2 external `Paused after agent resume` written by `goa2` while `goa1` sleep `67673` alive and no `run_finished`; sleeps `67562` and `67673` killed by Esc; durable `events.jsonl` executor `agent_finished outcome:"cancelled"` and non-zero `agent_stats` before `run_finished cancelled:true`; `crash.log` O_APPEND sentinel prefix preserved and zero `panic:`/`SIGSEGV`. Earlier diagnostic PIDs also verified gone (`60935`, `60938`, `61013`, `61092`, `61164`, `62752`, `62753`, `62825`, `62929`, `63031`, `66267`, `66268`, `66270`, `66343`, `66422`, `66502`, `66504`, mock ports `52279`, `52296`, `52314` closed).


## Final merged-tree real-PTY Kitty Esc + external pause + non-zero tokens validation (item 5 combined sweep)

### Setup and provenance

- Repo `/Users/muaddib/dev/goa` (`main`) at `66a7080be194594ed45be9b65e11269820aa45c2` (contains all M1.1–M4.1 commits plus pre-archive fix `0e6e670e` and `66a7080b` `bugs.md` note; `git diff 0e6e670e 66a7080b --stat` = `bugs.md` only). Built fresh binary `/tmp/final_sweep/goa` from `./cmd/goa` (`sha256=cca12805020ecffe541d59602534aa9f038d6c7a6740cb28dce8058274705a3e`) and rebuilt `tui.TermEmulator` helper `/tmp/final_sweep/render_screen` against current repo `tui` (`replace github.com/pijalu/goa => /Users/muaddib/dev/goa`).
- Real PTYs via `os.openpty()` with wrapper `/bin/sh -i` session leader (`setsid` + `TIOCSCTTY`), `TIOCSWINSZ` 45x153 (`ROWS=45, COLS=153`), `TERM=xterm-kitty`, isolated `HOME`/`GOA_HOME` (parent home containing `.goa/config.yaml`) and isolated project dirs, mock OpenAI-completions SSE `ThreadingHTTPServer` servers on `127.0.0.1` recording every raw request body atomically to `req-N.json` with non-zero `usage` on every response.
- Kitty protocol active in every `goa` PTY: `\x1b[>7u` push observed, `\x1b[?u` query answered `\x1b[?7u` (`kitty_queries_answered=1` in all sessions), raw mode (`ICANON`/`ECHO` off) while running. Offline and checkpoint replay via `tui.NewTermEmulator(45, 153)` (`Process` on full cumulative PTY byte stream; `Visible(r)` + `Scrollback()`); filmstrips `.raw`/`.txt` saved under `/tmp/final_sweep_evidence/` and visually inspected.
- Result: **`overall_pass=True`, 43/43 sweep assertions PASS**, sequential sessions (never overlapping), `cleanup_report.json` all green.

### Interleaved-stream CPU vs normal single-stream `goa` (item 5 CPU check)

| Metric | Single-stream baseline (`goa` PID 10969, port 52200) | Multi-agent orchestration interleaved (`goa` PID 12039, port 52215) |
|---|---:|---:|
| Steady window wall time (s) | 10.005 | 10.005 |
| CPU-time % (`ps time=` delta / wall) | 39.18% | 59.07% |
| `ps %cpu` mean (1s samples) | 38.12% | 58.98% |
| Terminal output rate (KB/s) | 223.6 | 142.0 |
| Steady-window `\x1b[3J` count | 0 | 0 |
| Steady-window `\x1b[2J` count | 0 | 0 |

- Concurrent streaming verified: `max_concurrent_exec=2`, `active_exec_tags=[exec_alpha, exec_beta]` before window start; total concurrent executor stream overlap `19.215s` (mock streamed 910 non-repeating thinking + 140 non-repeating content chunks at 14ms per executor with hex phrases, loop detection never triggered). CPU ratio `orch / single` = **CPU-time 1.508x** and **`ps %cpu` 1.547x** — well inside the `<2x` 'near normal `goa`' target (compare M3.3 reference 1.69x).
- Scrollback wipes: `0` `\x1b[3J` and `0` `\x1b[2J` in the 10s steady interleaved streaming window and across the round-1 streaming phase (`streaming_phase_esc_3j=0`). Total `\x1b[3J` in the entire `goa1` PTY capture before `/quit` (`3666210` bytes) was `2`: the initial `goa` startup screen clear and one isolated deferred compositor scrollback re-sync (`drawWindowResetScrollback` via pre-existing `tui/compositor_frame.go` `handleMidTranscriptEdit` after overlay/window transition — pre-existing compositor code not touched by M1.2–M4.1; zero streaming wipe storm, zero wipes during Esc cancel).

### Steering delivery, picker coordinator steer, external pause + Esc, and clean exit results

- **`steer all` mid-turn (`┨ steer all ┠` default target):** typed `"steer-all-final-marker, message=keep"` while executor handles held inside real `bash` gate loops (`while [ ! -f GATE ]; do sleep 0.05; done`). Bubble `✎ steer-all-final-marker, message=keep` + `(alt+e to edit)` appeared on `TermEmulator` (`A02`).
  - Coordinator delivery (steer-woken `RunTurn` loop-boundary drain): coordinator mock request(s) `req-[5]` carried the exact text ending a `role:"user"` message as `[Steering] steer-all-final-marker, message=keep` — commas and `message=keep` byte-exact, never parsed as slash key=value.
  - Executor mid-turn delivery (`drainSteeringIntoHistory`): `exec_beta` first delivery in raw request `req-6.json` and `exec_alpha` in `req-7.json`, each standalone `role:"user"` with `content == "steer-all-final-marker, message=keep"` immediately after `role:"tool"` (predecessor `role=tool`), `counts_after=[1]` / `[1]` (exact-once across all later requests for each handle).
  - Bubble cleared on `TermEmulator` (`✎` and `alt+e to edit` absent, `A03`), `┨ steer all ┠` and `◈ [honest.yak]` remained live, drained line `[steer executor] steer-all-final-marker, message=keep` rendered once per specialist handle (`drained_lines_rendered=2`), `0` specialist receipts leaked while their gates were held.
- **Steer coordinator via picker (`Ctrl+X` `\x1b[120;5u` → `Steer target:` overlay → digit `2` = `SteerTargets()[1]`):** editor title changed to `┨ steer orchestrator ┠` (`A05`). Typed `orch-pick-final-marker, id=executor-2 message=keep` — bubble `✎ orch-pick-final-marker, id=executor-2 message=keep` + `(alt+e to edit)` shown under `┨ steer orchestrator ┠` (`A06`) with `0` receipts while coordinator gate 2 held. Opening only coordinator gate 2 delivered it verbatim as standalone `role:"user"` `content == "orch-pick-final-marker, id=executor-2 message=keep"` immediately after `role:"tool"` in coordinator raw request `req-8.json` (`pred_role=tool`, `counts_after=[1]` exact-once): `, id=executor-2 message=keep` was NOT hijacked to executor and NOT split on comma. Specialist receipts = `0` (`specialist_leak_reqs=[]`). Bubble cleared on `TermEmulator`, drained line `[steer orchestrator] orch-pick-final-marker, id=executor-2 message=keep` rendered exactly once (`drained_lines_rendered=1`, `A07`). Restored `all` via `Ctrl+X` + `1` → `┨ steer all ┠` (`A08`).
- **Queued bubble + external goal pause + non-zero tokens + Kitty Esc press/release:** all three handles held inside `esc_hold` `bash` gate loops (bash PIDs `[14264, 14720, 14724]`); durable `agent_stats` non-zero tokens persisted (`nonzero_agent_stats_pre_esc=[[10, 'orchestrator', 395, 95]]`), `run_finished` count 0. Queued `esc-drop-final-bubble-marker` (`all`): bubble + `(alt+e to edit)` + `┨ steer all ┠` on `TermEmulator` with 0 mock deliveries (`A09`). Second `goa` PID `14957` (wrapper `14934`) launched in the same project paused the goal via startup replay `NormalizeAfterReplay`, appending `goal.update` `status:"paused"`, `reason:"Paused after agent resume"`, `actor:"runtime"` to `.goa/goals/goal-events.jsonl` while first `goa` PID `12039` orchestration kept running (`run_finished=0`, gate PIDs alive, bubble still on screen `A09b`). Second `goa` exited cleanly via `/quit` exit code 0 (`ps` gone, Kitty pop 1, `lflag=0x4c3` restored, shell `WRAPSH$` clean, `B01`) and first `goa` remained running.
- Sent Kitty Esc press `ESC[27u` (`\x1b[27u`), 0.06s settle, then release `ESC[27;1:3u` (`\x1b[27;1:3u`):
  - Orchestration cancelled: `events.jsonl` recorded `run_finished` with `cancelled:true`, with **both** executor `agent_finished` (`outcome:"cancelled"`) and **non-zero executor `agent_stats`** persisted **before** `run_finished` (cancel drain grace verified on real PTY). All three `esc_hold` `bash` child processes terminated (`Error: context canceled` on `TermEmulator`); zero gate processes remained in `ps`.
  - `goa` stayed alive (PID alive after settle) and `TermEmulator` visible screen showed `⏹ orchestration stop requested (Esc)` (`STOP_BANNER_COUNT=1` after 1.2s settle), `■ orchestrator cancelled`, `■ executor cancelled` ×2, `■ orchestration honest.yak cancelled` (`A10` — visually inspected). **No** stuck `✎` bubble, **no** `(alt+e to edit)`, **no** `steer all`/`┨ steer` divider, **no** spinner glyphs (`spinner=[]`).
  - Dropped bubble steering was never delivered: `esc-drop-final-bubble-marker` appears in **0** `role:"user"` messages across all captured requests and **0** orchestrator/specialist model requests were sent after Esc.
  - `.goa/crash.log` (O_APPEND) preserved pre-seeded sentinel `PRIOR_INSTANCE_SENTINEL_FINAL_SWEEP` as exact byte prefix and contained no `panic:` or `SIGSEGV`. Editor accepted typed `after-esc-still-alive` and cleared it cleanly on `TermEmulator` (`A11`).
- **Clean exit and shell check (`/quit`):** `goa` exited with `__GOA_EXIT_CODE__=0`, exact PID gone from `ps` (`ps -p` empty), Kitty keyboard pop `\x1b[<u` count = 1 in exit slice, `termios` `lflag` exactly restored (`0x4c3` before and after). Wrapper shell then ran `echo SHELL_CLEAN_CHECK`: exact tail `'echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ '` with **zero** `;1:3u` or `27;1:3u` (`A12` and `B01` visually verified).
  - *Note on `/quit` vs `/exit`:* clean exit used `/quit` (`QuitCommand.Name() == "quit"`, `core/commands/session.go:117-131`). `QuitCommand.Aliases()` returns `[]string{}` (`session.go:120`); `/exit` only appears in `core/commands/help/quit.long.md` help text / user-configured `aliases:` support, not as a built-in alias. `bugs.md` item 5 and the goal completion criterion both specify a clean exit with shell prompt free of `;1:3u` (no literal `/exit` requirement). Pre-existing help text was left untouched in this final verification scope.

#### Full sweep assertions recorded (verbatim from `sweep_results.json`)

- [PASS] Single baseline: Kitty negotiated and raw mode active — `goa_pid=10969 push=True queries=1`
- [PASS] Single baseline: single stream request received and streaming — `req_count=1`
- [PASS] Single baseline: 10s steady window measured with zero CSI 3J/2J wipes — `win={'wall_s': 10.005, 'cpu_time_pct': 39.18, 'ps_cpu_mean': 38.12, 'ps_cpu_samples': 10, 'term_kb_s': 223.6, 'pty_bytes_window': 2291184, 'esc_3j_window': 0, 'esc_2j_window': 0, 'post_init_esc_3j': 0, 'post_init_esc_2j': 0, 'goa_pid': 10969, 'mock_port': 52200}`
- [PASS] Single baseline: goa exited via /quit code 0 and gone from ps — `goa_pid=10969 exitcode=0 ps_stat=''`
- [PASS] Single baseline: Kitty keyboard protocol popped on exit — `kitty_pop_count=1`
- [PASS] Single baseline: termios lflag restored exactly to pre-goa shell value — `lflag_before=0x4c3 lflag_after=0x4c3`
- [PASS] Single baseline: shell prompt clean with no ;1:3u leakage — `tail='echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ '`
- [PASS] Orch sweep: goa1 Kitty flags pushed, query answered, raw mode on — `goa1_pid=12039 push=True queries=1 lflag=0x43`
- [PASS] Orch sweep: 2 executors streaming concurrently in steady CPU window start — `active_exec_tags=['exec_alpha', 'exec_beta'] max_concurrent=2`
- [PASS] Orch sweep: interleaved streams CPU near normal single-stream goa (<2x ratio) and zero streaming CSI 3J wipes — `orch cpu_time=59.07% ps_mean=58.98% kb/s=142.0 vs single cpu_time=39.18% ps_mean=38.12% -> ratios cpu_time=1.508x ps=1.547x; steady 3J=0 streaming_phase 3J=0 startup_view_attach_3J=0 overlap_s=19.215`
- [PASS] Orch sweep: run events.jsonl created — `path=/tmp/final_sweep/runA/proj/.goa/orchestrator/run-1798066610750411000-5bfe2240/events.jsonl`
- [PASS] Orch sweep: initial target all (┨ steer all ┠), goal honest.yak bound, non-zero tokens persisted pre-steer — `nonzero_agent_stats_early=[(10, 'orchestrator', 395, 95)]`
- [PASS] Orch sweep (steer all): broadcast delivered to coordinator verbatim and bubble queued while specialist gates held — `coord_req_with_STEER_ALL=[(5, 'f none did.\n\n[Steering] steer-all-final-marker, message=keep')] spec_leak=[]`
- [PASS] Orch sweep (steer all): mid-turn exact standalone delivery to both specialists, drained lines once per handle, bubble cleared, goa alive — `spec_summary={'exec_alpha': {'first_req': 7, 'bash_done': 1, 'pred_role': 'tool', 'counts_after': [1]}, 'exec_beta': {'first_req': 6, 'bash_done': 1, 'pred_role': 'tool', 'counts_after': [1]}} drained_lines=2 vis_clean=True`
- [PASS] Orch sweep (picker): Ctrl+X + '2' selects coordinator (┨ steer orchestrator ┠) — `rows=['39|─────────────────────────────────────────────────────────────────┨ steer orchestrator ┠──────────────────────────────────────────────────────────────────']`
- [PASS] Orch sweep (picker): verbatim bubble with commas/id= queued, 0 receipts while coordinator gate 2 held — `bubble=True leaked=[]`
- [PASS] Orch sweep (picker): STEER_PICK delivered verbatim to coordinator (not hijacked/split), exact-once, drained line once, bubble cleared, 0 specialist receipts — `first_coord_req=8 pred=tool counts_after=[1] spec_leak=[] drained_lines=1`
- [PASS] Pre-Esc: non-zero agent_stats tokens persisted and run still active with live gate processes under all 3 handles — `nonzero_stats=[(10, 'orchestrator', 395, 95)] run_finished=0 esc_hold_pids=[14264, 14720, 14724]`
- [PASS] Pre-Esc: ESC_DROP bubble queued on TermEmulator with 0 mock deliveries — `leaked=[]`
- [PASS] External pause: goal paused 'Paused after agent resume' actor runtime while first orchestration + bubble still running — `goa1_alive=True hold_alive=True run_finished=0 bubble_still_up=True`
- [PASS] External-pause second goa: goa exited via /quit code 0 and gone from ps — `goa_pid=14957 exitcode=0 ps_stat=''`
- [PASS] External-pause second goa: Kitty keyboard protocol popped on exit — `kitty_pop_count=1`
- [PASS] External-pause second goa: termios lflag restored exactly to pre-goa shell value — `lflag_before=0x4c3 lflag_after=0x4c3`
- [PASS] External-pause second goa: shell prompt clean with no ;1:3u leakage — `tail='echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ '`
- [PASS] External pause: first goa orchestration survives second goa exit until Esc — `goa1_pid=12039 run_finished=0`
- [PASS] Post-Esc: orchestration cancelled (run_finished cancelled:true, executor outcome cancelled & non-zero stats before run_finished) and child gates gone — `events=1967 rf_idx=1966 exec_cancelled_fin_before_rf=2 nonzero_exec_stats_before_rf=[790, 780] remaining_hold_lines=[]`
- [PASS] Post-Esc: goa1 stays alive and TermEmulator shows no stuck bubble / alt+e / steer divider / spinner — `goa1_pid=12039 alive=True spinner=[] total_3J_before_quit=2 steady_3J=0 vis_tail='tor: ↑846 ↓214 TC:4                                                                                                 (mock-prov) mock-model [∞]\n44|  Executor: ↑1.2K ↓351 TC:6                                                                                                    (mock-prov) mock-model [∞]\n'`
- [PASS] Post-Esc: dropped bubble steering never delivered and 0 post-Esc orchestrator/specialist model turns — `esc_drop_user_msgs_total=0 post_esc_orch_exec_reqs=[]`
- [PASS] Post-Esc: crash.log append-preserved pre-seeded sentinel and has no panic:/SIGSEGV — `crash_bytes=1618 sentinel_prefix=True`
- [PASS] Post-Esc: editor accepts and clears input cleanly — `verified 'after-esc-still-alive' typed then cleared on TermEmulator`
- [PASS] Main orchestration goa: goa exited via /quit code 0 and gone from ps — `goa_pid=12039 exitcode=0 ps_stat=''`
- [PASS] Main orchestration goa: Kitty keyboard protocol popped on exit — `kitty_pop_count=1`
- [PASS] Main orchestration goa: termios lflag restored exactly to pre-goa shell value — `lflag_before=0x4c3 lflag_after=0x4c3`
- [PASS] Main orchestration goa: shell prompt clean with no ;1:3u leakage — `tail='echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ '`
- [PASS] M4.1 fresh session: Kitty negotiated, goal tool enabled in config, fresh no-goal store — `goa_pid=15701 push=True queries=1`
- [PASS] M4.1: captured raw request JSON for turn 1 main request — `candidates=[1]`
- [PASS] M4.1 turn 1: planning guidance once as user message + goal tool planning clause + clean system prompt — `req_n=1 guidance_user_count=1 desc_len=2670 planning_clause=True system_clean=True n_messages=4 prompt_cache_key=goa_6cd09fa6aebbbe06237ffc6d445fa4d8f953992975678a82b8602a26ff0b`
- [PASS] M4.1: captured raw request JSON for turn 2 main request — `candidates=[2]`
- [PASS] M4.1 turn 2: guidance still once, strict append-only prefix, planning clause in goal desc, clean system, same cache key — `g2=1 prefix_ok=True len 4->6 cache_key_same=True`
- [PASS] M4.1 fresh goal-enabled goa: goa exited via /quit code 0 and gone from ps — `goa_pid=15701 exitcode=0 ps_stat=''`
- [PASS] M4.1 fresh goal-enabled goa: Kitty keyboard protocol popped on exit — `kitty_pop_count=1`
- [PASS] M4.1 fresh goal-enabled goa: termios lflag restored exactly to pre-goa shell value — `lflag_before=0x4c3 lflag_after=0x4c3`
- [PASS] M4.1 fresh goal-enabled goa: shell prompt clean with no ;1:3u leakage — `tail='echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ '`


## Process/port cleanup record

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

### `8f785c4f` (`8f785c4febd6a56043be316939fc46929957705d`) — fix(goal,orchestrator): ID-safe GoalMode ByID methods and goalModeBinder (M1.1)

```text
fix(goal,orchestrator): ID-safe GoalMode ByID methods and goalModeBinder (M1.1)

- core/goal: add ErrNoGoal and ErrGoalIDMismatch sentinels wired into
  requireState and CancelGoalByID with legacy error strings preserved
  (errors.Is works).
- core/goal: extract recordTokenUsageLocked, pauseGoalLocked, resumeGoalLocked
  shared helpers and add atomic ID-scoped RecordTokenUsageByID, PauseGoalByID
  (preserves original pause reason on already-paused goal), MarkCompleteByID,
  ResumeGoalByID. Existing public methods keep exact behavior.
- goalModeBinder: nil-safe and ID-scoped RecordTokens (never derefs nil snap),
  Delete via CancelGoalByID treating ErrNoGoal/ErrGoalIDMismatch as benign nil,
  Complete/Block via MarkCompleteByID/PauseGoalByID for non-managed goals and
  Delete for managed goals; isManaged guards nil receiver.
- BindGoalToRuntime: backward-compatible variadic BindGoalOptions{ResumeGoal
  bool}; explicit resume (/orchestrate:resume and headless --orchestrate) passes
  ResumeGoal: true to resume a paused adopted goal via ResumeGoalByID while
  non-resume adopt leaves paused goals paused.
- Docs: update docs/ORCHESTRATOR.md Goal binding lifecycle/accounting contract;
  track bugs.md and record M1.1 completion + contracts for M1.2.

RED observed pre-fix (panic at orchestrator_goal_binder.go:103, wrong-goal
billing/completion/pause, missing ByID methods/sentinels/BindGoalOptions);
GREEN under -race in core/goal, core/commands, and internal/app orchestrate tests.
```

### `c25708b1` (`c25708b1a9ddeeb460dc12c05faba2c42432442d`) — fix(orchestrator,commands): cancel-first turn outcomes and goroutine panic containment (M1.2)

```text
fix(orchestrator,commands): cancel-first turn outcomes and goroutine panic containment (M1.2)

Bugs.md bug 3 Wave 1 / micro-goal M1.2 (builds on M1.1 commit 8f785c4f).

Changes:
- core/orchestrator/handle.go: add exported TurnPanicError{Role, AgentID,
  Value, Stack} with concise Error() ("agent turn panic (<role>/<id>): <val>")
  and Unwrap() for error panic values. AgentHandle.RunTurn now has named return
  (err error) and a defer around h.Run converting panics one-shot into
  *TurnPanicError while log.Printf tees the full debug.Stack() to crash log.
- core/orchestrator/runtime_record.go + runtime_loop.go (runTurnFinished only):
  shared isTurnCancelled + Runtime.recordTurnOutcome + accrueCancelledTokensBestEffort
  eliminate runDelegateTurn/runTurnFinished ordering drift. Cancellation is
  classified BEFORE budget/gerr/over: cancelled turns still attempt best-effort
  token accrual (ignoring over-budget and gerr for outcome selection, logging
  gerr) and finish AgentCancelled / outcome:"cancelled" (wrapped
  context.Canceled, no DELEGATION FAILED). Non-cancel over/gerr keep exact
  budget-blocked outcomes. Precedence rule: *TurnPanicError is ALWAYS a defect
  yielding AgentCrashed / outcome:"crashed", even when ctx was already
  cancelled during unwind; normal context.Canceled yields cancelled.
  runDelegateTurn keeps clean local `cancelled` bool in runDelegateTurnTracked
  for M2.2 reuse. runTurnFinished / runOrchestratorLoop steering and
  waitForUserAnswer untouched.
- core/orchestrator/runtime_record.go DelegateAsync: per-turn atomic.Bool
  `finished` marked in emitAgentFinishedOnce BEFORE r.emit so outer recover
  never double-emits agent_finished. Goroutine defers in LIFO order:
  defer untrackPending(h.ID) (runs last), defer pool.Release(h) (runs after
  inner recover), and inner runDelegateTurnProtected recover (runs first on
  panic) logging stack + emitting AgentCrashed / outcome:"crashed" ("worker
  panic: ...") once if not already emitted, with guarded emit so it never
  re-panics. untrackPending/pool.Release run on every exit.
- core/orchestrator/runtime.go: Run defers closeDone/Stop/closeBus (all
  idempotent; closeDone already sync.Once-guarded) so Done() and bus are closed
  and sink drained on normal, early-return, and panic exits (LIFO after cancel
  cleanup so <-Done() implies bus closed and sink drained). runFanout workers
  wrapped by runFanoutRole outer recover logging stack and recording error into
  firstErr via CompareAndSwap so one bad worker never kills process or hangs
  WaitGroup. Subscribe/closeBus/fanout sub-channel map semantics untouched.
- core/commands/orchestrate.go launch: goroutine now runs runLaunched with
  defer c.Active.Clear(rt), guaranteed <-rt.Done() after runLaunchedRuntime
  returns, and runLaunchedRuntime outer recover (logs stack + calls rt.Cancel())
  so a panic escaping rt.Run never kills goa and never hangs cleanup. doSteer,
  watchActivity, BindGoalToRuntime untouched.
- core/orchestrator/runtime_steer.go: minimal nil-safe AgentHandle.ClearSteering()
  (Steering.Flush()) and Runtime.ClearSteering() (live pool handles' queues +
  r.orchSteer = nil under orchSteerMu). steerWake extension left to M2.1.

Scope boundaries respected: durableSink.loop's own goroutine store.Append is
outside DelegateAsync's worker recover (emit sink goroutine belongs to M3.3);
Subscribe/fanout sub-channel map/closeBus function bodies unchanged (M3.3);
SteeringChrome/handleEscape/restoreSteeringToInput/crash_log.go untouched (M1.3).
docs/ORCHESTRATOR.md already documents cancelled outcome semantics at lines
1080-1085 (code now conforms; Esc ClearSteering doc text owned by M1.3).

RED evidence observed on unmodified production code (HEAD e0c19ec0, M1.1):
1. runDelegateTurn cancel with non-zero stats (50 tokens) + RecordTokens
   (true, err): FAIL turn err = "goal token accounting: budget store error",
   handle status = "crashed", agent_finished outcome = "blocked"; over=true
   (nil err): outcome = "blocked", status = "crashed", err = "aggregate token
   budget exhausted". Non-cancel over/gerr control cases passed pre-fix.
2. runTurnFinished cancel + RecordTokens (true, err) and over=true: same RED
   (outcome "blocked", status "crashed", non-context.Canceled errors), delta
   accrual assertion.
3. Full fanout Run + non-zero executor tokens (40+10) + RecordTokens error +
   rt.Cancel(): RED "Run err = goal token accounting: budget store error, want
   context.Canceled", "executor status = crashed, want cancelled", executor
   agent_finished outcome:blocked, "finalizeGoal Block reason = run failed:
   goal token accounting: budget store error, want cancelled by user".
4. TurnPanicError / panic-vs-cancel precedence: RunTurn on unmodified code let
   panic escape handle.go:238 ("panic: delegate panic during cancel unwind",
   "panic: runTurnFinished panic during cancel"). New-symbol tests failed RED
   compile on unmodified code: undefined: TurnPanicError, h.ClearSteering
   undefined, rt.ClearSteering undefined.
5. DelegateAsync panic containment RED (each run individually, background
   goroutine panics killed test process on pre-fix code):
   - h.Run panic: "panic: executor kaboom" at handle.go:238 via
     runtime_record.go:166/:164 (DelegateAsync.func1) — no untrackPending.
   - Outer bookkeeping RecordTokens panic: "panic: record tokens boom" at
     runtime_record.go:214 via runtime_record.go:166/:164.
   - Terminal EventAgentFinished store.Append panic (synchronous store with nil
     sink): "panic: store append panic on agent_finished" at runtime.go:169 via
     runtime_record.go:244, :166, :164.
6. runFanout panic RED (unrecovered worker goroutine panics):
   - worker bookkeeping panic: "panic: fanout coder accrual boom" at
     runtime.go:348/:346.
   - handle h.Run panic: "panic: coder kaboom" at handle.go:238 via
     runtime.go:348/:346.
7. closeDone on Run panic (GoalBinder.Complete panicking in finalizeGoal inside
   Run): Run unwound via test-side recover and Done() never closed — RED "Done()
   not closed after Run panic (waiters on rt.Done() would hang)" after 200ms
   guard. (Concurrent closeDone idempotency passed pre-fix via existing doneOnce.)
8. launch panic RED: "panic: launch complete boom" from GoalBinder.Complete in
   Runtime.Run (runtime.go:290) on launch background goroutine killed test
   process (exit 1). Normal launch cleanup/replacement semantics passed pre-fix.

GREEN validation:
- go test -count=1 -race -cover -timeout 180s ./core/orchestrator/... ./core/commands/...
  exit 0 (orchestrator coverage 84.3% -> 86.2%, commands 70.5%).
- Downstream go test -count=1 -race -timeout 300s ./internal/app/... exit 0.
- All new tests pass with -race and report 0.00s elapsed (<100ms); zero
  time.Sleep, t.TempDir() for FS, named func(*testing.T) subtests (no inline
  t.Run closures), no existing tests modified/skipped.
- Quality tools run separately (never chained):
  - go vet ./...: exit 0 (0 warnings).
  - staticcheck ./...: exit 0 (0 warnings).
  - gocognit -over 15 .: 31 pre-existing warnings, identical function set to
    pre-M1.2 baseline (0 new). Unrelated pre-existing in touched files:
    (*Runtime).runOrchestratorLoop core/orchestrator/runtime_loop.go:16 cognit=18
    (untouched function, steering loop owned by M2.1).
  - gocyclo -over 12 .: 26 pre-existing warnings, identical function set to
    pre-M1.2 baseline (0 new; no warnings on any changed files).
- Untouched/out of scope: api.json clean; tmpdocdump/ untouched/untracked.
```

### `85fdb164` (`85fdb1642a0eebff51dd98f7b581b3a4024d0edf`) — fix(tui,app,orchestrator): Esc cancel UX/chrome cleanup, bounded panic terminal restore, crash log append (M1.3)

```text
fix(tui,app,orchestrator): Esc cancel UX/chrome cleanup, bounded panic terminal restore, crash log append (M1.3)

Wave 1 final unit (M1.3, per bugs.md): incident integration test with real
GoalMode + goalModeBinder, Esc steering-chrome/UX/spinner cleanup, idempotent
terminal shutdown and bounded main-panic emergency restore, and append-only
crash log with 16 MiB rotation. Also adds guideline 7 to bugs.md requiring
behavior-named files/tests/helpers rather than milestone codes.

Production changes:
- tui/steering_chrome.go: Messages() (defensive copy), RemoveOldest() bool,
  RemoveMatching(text) bool (pure FIFO match, false when absent; fallback
  composed by caller), nil-safe Clear/HasPending.
- internal/app/submithandler_input.go: final restoreSteeringToInput(chat, altE).
  altE=true (Alt+E handleEditSteering): main queue sq.Flush() texts merged and
  multiset-deduped with steeringChrome.Messages() via mergeSteeringTexts,
  appended to non-blank draft with "\n\n" (never auto-sent). altE=false (Esc):
  main queue texts only. Both defer unconditional steeringChrome.Clear()
  (nil-safe on subs/steeringChrome/agentMgr/sq). Wave 2 must not rewrite it.
- internal/app/tui.go: handleEscape calls restoreSteeringToInput(subs.chat,
  false) and cancelActiveOrchestrations(), which calls rt.Cancel() +
  rt.ClearSteering(), checks runtime liveness via rt.Done() (orchRuntimeRunning),
  tracks App.orchStopping via atomic Swap(stopping) and flashes
  "⏹ orchestration stop requested (Esc)" only when stopping && !alreadyStopping
  (once per stop; no flash on finished/idle runtimes). createTUIComponents
  registers engine.Stop via registerEmergencyTerminalRestore.
- internal/app/orchestrator_view_forwarder.go + internal/app/agent_streams.go:
  finishOrchViewCleanup clears orchStopping, marks agentStreams run finished,
  clears statusMsg spinner and input title (when pendingInput == nil) and
  requests render; drainOrchView drains sub after src.Done() before applying
  finish cleanup; agentStreamRegistry end/markRunFinished call tracker.FailAll()
  outside the mutex and gate late chunks so spinner/title cannot resurrect.
- core/orchestrator/runtime.go + runtime_record.go: on cancelled runs after
  topology switch and BEFORE EventRunFinished/finalizeGoal/closeBus, run
  drainPendingAfterCancel(cancelDrainGraceTimeout = 200ms) so executor
  agent_stats and agent_finished outcome:"cancelled" reach the bus and durable
  events.jsonl before run_finished and close.
- tui/terminal.go: ProcessTerminal.stopOnce -> stopNow and TUI.Stop stopOnce for
  idempotency; close t.done BEFORE drainInput(1000, 50).
- tui/terminal_drain_unix.go: drainInputNonBlocking saves exact origFlags via
  unix.FcntlInt(F_GETFL), ORs in O_NONBLOCK, and restores exact origFlags via
  deferred F_SETFL (fixes SetNonblock(fd, false) clobbering runtime-poller
  O_NONBLOCK on pipe stdin).
- internal/app/app.go: defer handleShutdown() directly on main goroutine so
  recover() runs on the panicking frame; handleMainPanic(rec, restore, exit,
  timeout) writes stack directly to crash log (bypassing async tee drain),
  runs bounded panic restore (defaultMainPanicRestoreTimeout = 500ms) with
  recover inside the restore goroutine, emits last-resort screen fallback
  (Kitty pop \x1b[<u, modifyOtherKeys off, bracketed-paste off, SGR reset,
  cursor show) to /dev/tty only if tui.OwnsScreen(), flushes stderr tee, exits 1.
- internal/app/crash_log.go: openCrashLog(path, maxBytes) with
  defaultCrashLogMaxBytes = 16 << 20 uses O_CREATE|O_WRONLY|O_APPEND and rotates
  to path.1 when size strictly exceeds maxBytes.

Tests added (all behavior-named; zero milestone codes in Go files):
- core/commands/orchestrate_cancel_goal_integration_test.go: exact incident
  repro with real GoalMode + goalModeBinder, external pause
  "Paused after agent resume", non-zero executor tokens, steering bubble,
  Kitty press ESC[27u and release ESC[27;1:3u. Asserts rt.Done() closed,
  engine.Stopped() NOT closed, outcome:"cancelled" and cancelled:true run
  finish, executor agent_finished/agent_stats persisted before run_finished,
  chrome/title/spinner cleared, editor still works. Subtests for goal
  lifecycle after cancel: "pause" (managed goal cleared via Delete),
  "clear" (not resurrected), "replace" (unrelated otherGoalID still active).
- core/orchestrator/cancel_drain_test.go: ordering of executor
  agent_finished outcome:"cancelled" and non-zero agent_stats before
  EventRunFinished on cancel.
- tui: steering_chrome_queue_test.go, terminal_stop_idempotent_test.go,
  terminal_drain_flags_test.go, clean_shell_restore_test.go (real PTY wrapper
  shell + TUI exit with TermEmulator filmstrip, termios restored, shell echo).
- internal/app: escape_steering_ux_test.go, restore_steering_input_test.go,
  orchestrate_escape_goal_crash_test.go, panic_terminal_restore_test.go,
  crash_log_preservation_test.go, crash_log_rotation_test.go.

RED evidence captured before fixes (logs in /tmp/m13-red/ outside repo):
- ProcessTerminal.Stop concurrent RED: race detector DATA RACE at
  tui/terminal.go:531 and Kitty pop \x1b[<u emitted 8x (want 1).
- R1 behavioral RED (r1_internal_app.log, r1_tui.log, r1_crash_log.log):
  Alt+E chrome restore/dedup failure; Esc non-AltE chrome left when main queue
  empty; runtime handle steering left len 1; Esc on finished runtime flashed
  once; repeated Esc flashed twice; applySourceFinished left "steer all" title;
  drainOrchView exited on src.Done() with unread events (view finished=false);
  late chunks resurrected spinner/title; TestSetupCrashLog_AppendsPriorStack
  lost prior stack (O_TRUNC).
- R2 compile-symbol RED (r2_tui_steering.log, r2_internal_app.log): undefined
  Messages/RemoveOldest/RemoveMatching/handleMainPanic/mainPanicExit/
  openCrashLog/defaultCrashLogMaxBytes and 2-arg restoreSteeringToInput.
- Incident integration test RED before drainPendingAfterCancel:
  "executor agent_finished total=0" on all subtests and missing non-zero
  executor agent_stats on clear/replace; GREEN after 200ms cancel drain.
- PTY unit test exposed drainInputNonBlocking clearing O_NONBLOCK; fixed via
  F_GETFL/F_SETFL and pinned by TestDrainInputNonBlockingPreservesFdFlags.

Verification gates (all green):
- verifyCommand: go test -count=1 -race -cover -timeout 300s ./internal/app/...
  ./core/goal/... ./core/commands/... ./core/orchestrator/... ./tui/... exited 0
  (74.04s): internal/app 68.36s cov 69.6%, core/goal 1.24s cov 89.8%,
  core/commands 10.74s cov 70.5% (help 100%), core/orchestrator 4.42s cov 86.2%,
  tui 18.04s cov 81.5% (agentctx 95.1%, goal 92.1%, orchestrator 88.7%).
- Doc/package suites: go test -count=1 -timeout 120s ./core/commands/ ./config/
  exited 0 (core/commands 6.451s, config 4.962s — includes doc syntax/markdown
  and orchestrator doc semantics locks).
- Quality tools run separately: go vet ./... exit 0 (0 findings);
  staticcheck ./... exit 0 (0 findings); gocognit -over 15 . = 31 lines (exact
  pre-existing baseline 31, 0 on changed/new functions); gocyclo -over 12 . =
  26 lines (exact pre-existing baseline 26, 0 on changed/new functions).

Real-PTY two-process validation (bug 3 Scenarios 1 and 2; artifacts in
/tmp/goa-esc-pty.BaOMaD outside repo, validation_report.json result PASS with
all 39 checks ok, TermEmulator filmstrip PNG visually verified):
- Setup: TERM=xterm-kitty, 153x45 TIOCSWINSZ, isolated HOME/GOA_HOME, mock
  openai-completions SSE server PID 67486 on 127.0.0.1:52332 (only port opened
  by validation; no goa server and no browser started). Interactive wrapper
  shell /bin/sh -i PIDs 67487 (goa1) and 67778 (goa2) kept controlling tty alive.
- goa1 PID 67526 stayed alive through Scenario 1 Esc, Scenario 2 cross-process
  pause and Esc, and an idle Esc (STOP_BANNER_COUNT stayed 2 before and after
  idle Esc), and editor accepted typed text after Esc ("after esc" visible at
  row 40). Clean exit used /quit (QuitCommand Name()=="quit", Aliases()==nil;
  /exit is not a registered command, allowed by bugs.md clean-exit rule) with
  __GOA_EXIT_CODE__=0.
- Kitty keyboard protocol: push \x1b[>7u seen and query \x1b[?7u answered
  (kitty_queries_answered=1); post-/quit exit byte slice contained exactly one
  Kitty pop \x1b[<u (count==1); clean shell segment was
  'echo SHELL_CLEAN_CHECK\r\nSHELL_CLEAN_CHECK\r\nWRAPSH$ ' with zero
  ';1:3u' or '27;1:3u'; termios after exit exactly equalled pre-goa shell
  tcgetattr(slave) (shell_before_lflag=0x4c3 after_lflag=0x4c3 exact_equal=True).
- Scenario 2 cross-process pause: second real goa PID 67782 ran initGoalSystem
  -> GoalMode.Replay -> NormalizeAfterReplay and appended
  {"type":"goal.update","status":"paused","reason":"Paused after agent resume",
  "actor":"runtime"} to goal-events.jsonl while goa1's sleep 30 (PID 67673)
  remained alive and no run_finished existed. goa1 remained alive, post-pause
  Esc cancelled cleanly with outcome "cancelled"; goa2 /quit exit code 0.
- Durable events.jsonl: non-zero orchestrator agent_stats (500 in / 60 out)
  before Esc; on cancel executor agent_stats tokens_in:180, tokens_out:32 and
  executor agent_finished outcome:"cancelled" both recorded before
  run_finished cancelled:true ok:false (Scenario 1 15 events, Scenario 2 17
  events). Scenario 1 sleep 30 PID 67562 and Scenario 2 sleep 30 PID 67673
  were both killed by cancel process-group teardown.
- Crash log preservation (O_APPEND, default path .goa/crash.log): pre-seeded
  sentinel PRIOR_INSTANCE_SENTINEL_LINE_BEFORE_ANY_GOA preserved as strict byte
  prefix before goa2 start (3090B before, 3689B after goa2 start + /quit,
  prefix_preserved=True); zero panic:/SIGSEGV entries in crash.log.
- Process/port cleanup (verified via ps -p and pgrep -f returning empty and
  port closed): mock server PID 67486 (127.0.0.1:52332) stopped (kill -9 in
  finally); wrapper shells PIDs 67487 and 67778 exited cleanly via exit; goa1
  PID 67526 exited 0 via /quit; goa2 PID 67782 exited 0 via /quit; sleep 30 PIDs
  67562 and 67673 killed on Esc. Also verified earlier diagnostic run PIDs all
  gone: 60935, 60938, 61013, 61092, 61164, 62752, 62753, 62825, 62929, 63031,
  66267, 66268, 66270, 66343, 66422, 66502, 66504 (mock ports 52279, 52296,
  52314 closed with mock PIDs 60935, 62752, 66267). No survivors left running.
- Boundaries respected: doSteer/maybeSteerOrchestrator body, SteerRuntime,
  SteeringSource binding, watchActivity/Subscribe/closeBus, segment rotation,
  quota/store batching, and orch_tabs.go/updateOrchInputPrompt untouched.
  internal/agentic/provider/models/api.json clean; tmpdocdump/ not staged.
```


## Original item from `bugs.md` (verbatim)

The section below is reproduced byte-for-byte from `bugs.md` at `66a7080be194594ed45be9b65e11269820aa45c2` before reduction (including Observed/Expected, root-cause context, related defects, fix plan, test approach and validation steps):

## Esc in orchestrator quits goa to shell instead of stopping work

- **Observed:** Pressing `esc` during an active orchestration (e.g. while an executor is running a `bash` tool call and a steering message is queued in the `steer all` box) terminates `goa` and returns to the shell prompt instead of stopping orchestration work. Leftover TUI chrome (executor status bar, goal bar, queued steering input box, `steer all` divider) remains on screen and a stray `;1:3u` sequence (CSI u / Kitty keyboard protocol release or leftover escape bytes) is printed into the shell input line:
  ```
  ⣾ executor tool calling: bash
  ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ◈ [honest.yak] Review documentation to ensure correctness / ease to understand
  ─────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────
  ┌───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┐
  │ ✎ focus on the website hosted on github │
  │ (alt+e to edit) │
  └───────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────────┘
  ──────────────────────────────────────────────────────────────────────┨ steer all ┠──────────────────────────────────────────────────────────────────────
  muaddib  ~  dev  goa   main  1+  2⚑  USAGE  %  ;1:3u
  ```
- **Expected:** Pressing `esc` during orchestration cancels/stops all in-flight orchestrator/executor work (and clears or preserves the queued steering input per normal steering-cancel semantics) without exiting `goa`. Terminal keyboard modes (Kitty CSI u / modifyOtherKeys) and cursor/rendering state must be cleanly restored on normal exit so no escape sequences leak into the shell.

### Context & root cause

**What `Esc` itself does (rules out "Esc called `TUI.Stop()`"):**
- `inp.OnEscape` calls `App.handleEscape` (`internal/app/tui.go:211-252`, handler body `:254-305`). `handleEscape` cancels pending input, `commandCancel`, `agentMgr.CancelTurn`, `goalDriver.Stop()`, `foregroundOrch.Cancel()`, and calls `rt.Cancel()` on `subs.orchActive.Get()`. It **never calls `TUI.Stop()`** (`tui/tui.go:819-848`).
- Kitty keyboard release events (`:3`) are dropped in `handleKey` before routing (`isKeyRelease` `tui/keys.go:110-122`, `tui/tui_keys.go:26-40`), so `ESC[27;1:3u` (Esc release) cannot trigger a second `OnEscape`.
- **Proof cancellation started normally:** `events.jsonl` has `run_finished` seq 1754 at `15:29:12.884` with `{"cancelled": true, "ok": false}` — emitted by `Runtime.Run` (`core/orchestrator/runtime.go:232-297`) after `rt.Cancel()` cancelled `runCtx`. `goa` died **after** clean cancellation began, from an unrecovered panic on a background delegate goroutine.

**Complete forensic timeline of the real incident (`.goa/` artifacts, read-only):**

- `.goa/orchestrator/run-1798035837575420000-d0a9cba1/events.jsonl`:
  - Seq 1 `run_started` `2026-12-23T15:23:57.584+01:00`: `name:"honest.yak"`, `goal_id:"goal-1798035837583989000-d648413db3d1cd8a"`, objective `"Review documentation to ensure correctness / ease to understand"`, roles `orchestrator` (`kimi-code` xhigh) and `executor` (`deepseek-v4-1-flash` opencode-go xhigh).
  - `executor-2` started seq 717 at `15:25:22.908` (`DelegateAsync`); last tool result seq 1753 at `15:29:10.941` (matches frozen `⣾ executor tool calling: bash` status). `executor-2` **never emitted `agent_finished`** — `runDelegateTurn` died at line 214 before reaching any `EventAgentFinished` emit (`:216`, `:221`, `:229`, `:238`, `:244`).
  - Seq 1754 `run_finished` at `15:29:12.884` `{"cancelled": true, "ok": false}`; seq 1755 `agent_stats` after it.
- `.goa/goals/goal-events.jsonl`:
  - `15:23:57.583988` `goal.create` `honest.yak` `managedBy:"orchestrator"`, `freshContext:false`.
  - `15:25:26.015579` `goal.update` `tokensUsed:38057` — turn 1 token accrual succeeded because goal was `GoalActive` then.
  - **`15:26:35.638990` `goal.update` `status:"paused"`, `reason:"Paused after agent resume"`, `actor:"runtime"`** — an external agent resume (another `goa` session/process operating on the same project `.goa` goal state) paused `honest.yak` mid-run. `GoalMode` is single-goal-per-project state (`m.state`); the orchestrator run kept running against its cached `b.goalID` while the shared `GoalMode` state was now paused (or replaced).
  - `15:29:12.884064` `goal.clear` — coincides with `run_finished` (`15:29:12.884`): cancel finalization `Run` → `finalizeGoal(ok=false, ...)` (`core/orchestrator/runtime_delegate.go:113-127`) → `goalModeBinder.Block` → `isManaged()` true → `Delete` → `b.mode.CancelGoal` (`orchestrator_goal_binder.go:83-92,118-121`).
- `.goa/crash.log` (panic stack around `15:29:12`; later lines in same file are from a subsequent `goa` run at 15:31–15:33 because `setupCrashLog` opens with `O_TRUNC` and multiple instances tee to the same `.goa/crash.log`):
  ```
  panic: runtime error: invalid memory address or nil pointer dereference
  [signal SIGSEGV: segmentation violation code=0x2 addr=0x108 ...]
  goroutine 1719 [running]:
  core/commands.(*goalModeBinder).RecordTokens(...) core/commands/orchestrator_goal_binder.go:103
  core/orchestrator.(*Runtime).accrueGoalTokens(...) core/orchestrator/runtime_delegate.go:108
  core/orchestrator.(*Runtime).runDelegateTurn(...) core/orchestrator/runtime_record.go:214
  core/orchestrator.(*Runtime).DelegateAsync.func1() core/orchestrator/runtime_record.go:166
  ```

**Exact causal chain (proven end to end):**

1. Goal `honest.yak` was paused externally at `15:26:35` → `GoalMode.state.status` is `GoalPaused` (and/or goal later cleared at `15:29:12.884`).
2. User pressed Esc (`ESC[27u`). `handleEscape` ran `rt.Cancel()`. Coordinator run loop honoured cancellation and emitted `run_finished cancelled:true` at `15:29:12.884` and ran `finalizeGoal` (`goal.clear` at `15:29:12.884064`).
3. `executor-2`'s `h.RunTurn` unblocked from `ctx.Done()` in its `DelegateAsync` goroutine (`runtime_record.go:166`) and entered `runDelegateTurn` (`runtime_record.go:208`). That function calls `r.accrueGoalTokens(snap.TokensIn + snap.TokensOut)` at **line 214 before checking `runErr != nil` / `isContextCancelled(ctx, runErr)` at line 226**. Because `executor` had non-zero token stats (`snap.TokensIn + snap.TokensOut > 0`), `accrueGoalTokens` proceeded (`runtime_delegate.go:99-108`, taking `r.goalCallMu` and calling `gb.RecordTokens(tokens)`). `r.goalCallMu` only serializes `RecordTokens` against `finalizeGoal` — it does **not** make `GoalMode` active again.
4. `goalModeBinder.RecordTokens` (`core/commands/orchestrator_goal_binder.go:95-104`) called `b.mode.RecordTokenUsage(delta)` which returns `(nil, nil)` whenever `m.state == nil || m.state.status != GoalActive` (`core/goal/mode.go:664-670`). `RecordTokens` checked `err != nil` (err is nil!) and then **dereferenced `snap.Budget.OverBudget` at line 103 with `snap == nil`** → SIGSEGV at field offset `0x108`.
5. Panic occurred on background goroutine 1719 spawned by `DelegateAsync.func1` (`runtime_record.go:164-168`), which has **no `recover()`** and registers **only `defer r.pool.Release(h)` — not `defer r.untrackPending(h.ID)`**. `handleShutdown`'s `recover` (`internal/app/app.go:667-680`) is deferred only on the **main goroutine** (`internal/app/launch.go:23`) and cannot catch panics on other goroutines.
6. Go runtime fatal panic path terminated the whole process immediately (`exit(2)`-equivalent runtime fatal exit). Deferred cleanup on main goroutine never ran: **`TUI.Stop()` (`tui/tui.go:819-848`) and `ProcessTerminal.Stop()` (`tui/terminal.go:501-591`) never executed** — Kitty keyboard push `\x1b[>7u` (flags 7: disambiguate 1 + event types 2 + alternate keys 4, pushed by `ProcessTerminal.queryKitty` `tui/terminal.go:177-182`) was never popped (`\x1b[<u`), terminal modes/cursor restore skipped. Stderr was teed through `tui.OwnsScreen` (`internal/app/crash_log.go:42-66`), so panic output was written to `.goa/crash.log` rather than the screen.
7. Screen stayed frozen on the last rendered frame (`⣾ executor tool calling: bash`, goal bubble, un-cleared `✎ focus...` `SteeringChrome` bubble from bug 1, `┨ steer all ┠` divider); shell reset termios and drew its prompt; terminal still had Kitty event-types mode active, so key release emitted `ESC[27;1:3u` — ZLE consumed/bound part of the sequence (`ESC[27` prefix) leaving `;1:3u` typed on the shell line.
8. Had the process somehow survived the panic, `r.untrackPending(h.ID)` at the end of `DelegateAsync.func1` (`runtime_record.go:167`) was skipped due to panic → `r.pending` entry leaked → `pendingDone` would never close → coordinator's `WaitForDelegationsContext` would deadlock until run ctx cancel. Pool slot was released only because `pool.Release(h)` was deferred (`handle.go`/`pool.go:184-196`).

**Why existing escape tests pass today:** `internal/app/ui_escape_orchestrator_test.go`, `orchestrate_escape_test.go`, `orchestrate_escape_filmstrip_test.go` and `core/orchestrator/cancellation_test.go` run with **no goal binder** (`r.goal == nil`) or **zero token stats** (`accrueGoalTokens` returns early when `tokens <= 0` at `runtime_delegate.go:103`) and never pause/clear the goal mid-run. `orchestrator_goal_binder_test.go` never tests `RecordTokens` on a paused/cleared/replaced goal.

### Related defects found

All to be fixed under guideline #2:

1. **Cancel-time accounting overrides cancelled outcome (`outcome:"blocked"`, `AgentCrashed` status):** even if `RecordTokens` returned an error or `overBudget=true` instead of panicking, `runDelegateTurn` lines 214–224 check `accrueGoalTokens` **before** `isContextCancelled` at `:227` — setting `h.Stats.SetStatus(AgentCrashed)` and emitting `EventAgentFinished` with `"outcome":"blocked"` for a turn that was **cancelled by user Esc** (no `DELEGATION FAILED` because that's in the later `runErr` branch, but wrong status/outcome nonetheless — contradicting `docs/ORCHESTRATOR.md:1077-1085`). Same ordering problem in coordinator `runTurnFinished` (`core/orchestrator/runtime_loop.go:383-427`): `accrueGoalTokens` at `:397` runs before `runErr`/`isContextCancelled` at `:410`, so accrual error/budget block on a cancelled coordinator turn can mark it failed/blocked instead of `AgentCancelled`.
2. **`goalModeBinder` ignores `b.goalID` on active-goal mutations (`core/commands/orchestrator_goal_binder.go`, `core/goal/mode.go`):**
   - `RecordTokens` (`:95-104`) calls unscoped `RecordTokenUsage` — if active goal in `GoalMode` was replaced by a different goal (user ran `/goal` or another session created one), orchestration bills tokens to **and can budget-block** the unrelated goal (`snap.GoalID` is `string` on `GoalSnapshot`, `core/goal/model.go:79`).
   - `Complete` (`:106-116`) non-managed branch calls `b.mode.MarkComplete` (`mode.go:407-411`) which completes **whatever goal is currently `GoalActive`** with no `b.goalID` check (and silently returns `(nil,nil)` when paused — leaving a non-managed paused goal uncompleted on success).
   - `Block` (`:118-128`) non-managed branch calls `b.mode.PauseActiveGoal` (`mode.go:283`) which pauses **whatever goal is currently active**, even an unrelated user goal, regardless of `b.goalID`.
   - `Delete` (`:83-93`) checks `g.GoalID == b.goalID` via `GetGoal()` and then calls `CancelGoal()` in a **separate lock acquisition** — TOCTOU race if another goroutine/process swaps `GoalMode` state between the two calls. `GoalMode.CancelGoalByID` (`core/goal/mode.go:363-374`) already exists and checks `state.goalID == goalID` atomically under `m.mu`.
   - `MarkComplete` / `PauseGoal` / `ResumeGoal` (`mode.go:255`, `:306`, `:407`) have **no `ByID` variants**; adding `ByID` methods inside `core/goal` is required for atomic ID-safe operations (doing check-then-act outside `GoalMode` cannot close the race).
3. **`BindGoalToRuntime` adopt path doesn't define paused-goal policy** (`core/commands/orchestrate.go:675-692`, `NewGoalBinderForID`): adopting `snap.GoalID` on resume when goal is paused (`status:"paused"`, e.g. `"Paused after agent resume"`) leaves it paused so `RecordTokenUsage` silently no-ops (`mode.go:668`) for the entire resumed run — user sees goal bound (`GoalBound()==true`) yet goal token budget never advances. Needs explicit, documented behavior.
4. **Other orchestrator goroutines lack panic containment:**
   - `runFanout` worker goroutines (`core/orchestrator/runtime.go:344-355`) — a panic inside a fanout/pipeline/hub role worker kills `goa` identically.
   - `launch` goroutine in `core/commands/orchestrate.go:694-707` runs `rt.Run(runCtx, objective)` — panic inside `rt.Run` (outside internal fanout handling) also kills `goa` and skips `<-rt.Done()` / `c.Active.Clear(rt)`. Wrap `rt.Run` body with `recover` containment that records crash log stack and still triggers cleanup (`closeDone` via internal `Run` defer if panic inside `Run`, plus outer `defer c.Active.Clear(rt)` in `launch`).
   - Also audit `DelegateAsync` sub-goroutines elsewhere (`pipeline`/`hub` if they spawn bare `go` per agent — check `grep -n "go func" core/orchestrator/*.go` during execution and apply shared safe-goroutine wrapper or `recover` helper consistently, not copy-paste).
   - Note `internal/app/panic_restart.go` `runWithPanicRestart` is **not** suitable for one-shot delegate turns: its restart loop semantics would re-run side-effecting turns. Use one-shot panic→error conversion.
5. **`handleEscape` hygiene (`internal/app/tui.go:254-305`):**
   - Sets `orchStopping = true` whenever `subs.orchActive.Get() != nil` even if `rt` already finished (`rt.Done()` closed, `ActiveRuntime.Clear` not yet run) → pressing Esc on an idle/finished view flashes `"⏹ orchestration stop requested (Esc)"` spuriously and sets stopping state on a dead run.
   - Calls `restoreSteeringToInput` which early-returns on empty main queue before `steeringChrome.Clear()` → `✎` orchestrator bubble survives Esc and stays on screen after cancel (seen in user screenshot).
   - Status/tool spinner (`statusMsg.Show("⣾ executor tool calling: bash")`) stays up if process dies; even on clean cancel ensure terminal status replaces spinner once `agent_finished outcome:"cancelled"` / `run_finished` are processed (late `agent_stats` after `run_finished` must not re-show running status).
6. **Catastrophic exit does not restore terminal keyboard modes; crash log evidence clobbered:**
   - `handleShutdown` (`internal/app/app.go:667-680`) recovers main-goroutine panics and exits without an emergency terminal restore hook that reliably runs Kitty pop / cursor show even if TUI's own `Stop` path is wedged.
   - `setupCrashLog` (`internal/app/crash_log.go:42-66`) opens `.goa/crash.log` with `O_CREATE|O_WRONLY|O_TRUNC`: starting a second `goa` in the same repo (or restarting after a crash) **truncates and overwrites the previous crash stack** — directly observed in the real `.goa/crash.log` (panic stack followed by 15:31–15:33 startup logs). Also multiple concurrent instances interleave `log` writes into one file.

### Fix plan

1. **ID-scoped, nil-safe `GoalMode` + `goalModeBinder` (`core/goal/mode.go`, `core/commands/orchestrator_goal_binder.go`, sentinel errors in `core/goal`):**
   - In `core/goal/mode.go`, extract small lock-held helpers from existing methods so no persistence logic is duplicated and existing public methods delegate to them (keeps gocognit/gocyclo unchanged or lower):
     - Extract `recordTokenUsageLocked(state *goalStage, delta int) *GoalSnapshot` from `RecordTokenUsage` body (`mode.go:671+` after the nil/status/delta guard). `RecordTokenUsage` keeps exact behavior (`(nil,nil)` when `state == nil || state.status != GoalActive`), delegating to locked helper.
     - Add atomic ID-scoped methods under `m.mu` next to `CancelGoalByID` (`mode.go:363-374`):
       - `RecordTokenUsageByID(goalID string, delta int) (*GoalSnapshot, error)`: lock `m.mu`; if `m.state == nil || m.state.goalID != goalID || m.state.status != GoalActive || delta <= 0` return `(nil, nil)`; else return locked helper. **Never** returns `(nil, err)` for inactive/mismatched goal — inactivity is normal during external pause/clear/cancel.
       - `PauseGoalByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error)`: lock `m.mu`; if `m.state == nil || m.state.goalID != goalID` return `(nil, nil)`; if `state.status == GoalPaused` return snapshot, nil (idempotent — preserves existing external pause reason like `"Paused after agent resume"` rather than overwriting it with run's cancel reason!); if `state.status != GoalActive` return `(nil, nil)`; else apply existing pause transition via extracted `pauseGoalLocked` shared with `PauseGoal` (keep `PauseGoal`'s existing error return contract for non-active caller state unchanged).
       - `MarkCompleteByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error)`: lock `m.mu`; if `m.state == nil || m.state.goalID != goalID || m.state.status != GoalActive` return `(nil, nil)`; else `m.markCompleteLocked(input, actor)` (existing helper `mode.go:414` already nil-safe).
       - `ResumeGoalByID(goalID string, input GoalReasonInput, actor GoalActor) (*GoalSnapshot, error)`: lock `m.mu`; if `m.state == nil || m.state.goalID != goalID` return `(nil, nil)`; if `state.status == GoalActive` return snapshot, nil (idempotent); if `state.status != GoalPaused` return `(nil, nil)`; else run existing `ResumeGoal` body extracted as `resumeGoalLocked` (check `ResumeGoal` at `mode.go:306` for verify/budget preconditions — reuse exact locked body so resume semantics identical).
     - Define exported sentinel errors in `core/goal` if not already present: `ErrNoGoal` (wrap in `requireState` with `%w` so `errors.Is` works and error text stays unchanged) and `ErrGoalIDMismatch` (`fmt.Errorf("%w", ErrGoalIDMismatch)` in `CancelGoalByID` with existing message `"active goal ID mismatch"` preserved by wrapping `fmt.Errorf("%w: active goal ID mismatch", ErrGoalIDMismatch)` — check `mode_test.go` asserting exact `err.Error()` strings before choosing format; if tests assert exact string, use `errors.New` sentinel with the exact string `"active goal ID mismatch"` and return it directly so both `err.Error()` and `errors.Is` match!). Check `requireState` error string and tests the same way.
     - Keep `CancelGoalByID` existing signature/behavior (`mode.go:363-374`) — make its two error returns the exported sentinels (matching existing strings) so `errors.Is` works with zero string comparison.
   - Update `goalModeBinder` (`orchestrator_goal_binder.go:75-128`):
     - `RecordTokens(delta)`:
       ```go
       if b == nil || b.mode == nil || b.goalID == "" || delta <= 0 {
           return false, nil
       }
       snap, err := b.mode.RecordTokenUsageByID(b.goalID, delta)
       if err != nil {
           return false, err
       }
       if snap == nil {
           return false, nil
       }
       return snap.Budget.OverBudget, nil
       ```
       Never treat goal paused/cleared/mismatched as over-budget or error.
     - `Delete(reason)`: if `b == nil || b.mode == nil || b.goalID == ""` return nil; call `b.mode.CancelGoalByID(b.goalID, goal.GoalActorRuntime)`; if `errors.Is(err, goal.ErrNoGoal) || errors.Is(err, goal.ErrGoalIDMismatch)` return nil (benign: goal already cleared/paused-and-replaced externally); else return `err`. Removes TOCTOU check-then-act and never cancels an unrelated goal.
     - `isManaged()` keep for `Complete`/`Block` policy choice (managed goals get cleared on terminal run per existing product design), but guard `b == nil` too. Note `isManaged()` also reads `GetGoal()` unlocked-check then acts — after refactor `Delete`/`Complete`/`Block` are all ID-atomic inside `GoalMode`, so even a race in `isManaged()` only chooses between two ID-safe operations on `b.goalID` and can never touch a different goal. Even better: make `Complete`/`Block` branch inside `GoalMode` by reading `ManagedBy` under lock or tolerate both ID-safe outcomes — simplest is fine since both branches are ID-scoped now.
     - `Complete(reason)`: if `b.isManaged()` → `b.Delete(reason)`; else call `b.mode.MarkCompleteByID(b.goalID, ..., goal.GoalActorRuntime)` (never touches unrelated active goal, nil-safe). Guard `b == nil || b.mode == nil` first.
     - `Block(reason)`: if `b.isManaged()` → `b.Delete(reason)` (unchanged managed-goal semantics: managed goal cleared on abort/cancel as today — matches `goal.clear` on Esc; non-managed bound goal paused if active); else `b.mode.PauseGoalByID(b.goalID, ..., goal.GoalActorRuntime)` (if already externally paused, leaves it paused with original reason and returns nil — no error, no overwrite).
   - **Explicit adopt-paused-goal policy (`BindGoalToRuntime` / `NewGoalBinderForID` in `core/commands/orchestrate.go:675-692`):**
     - During any run, token accrual tolerates paused/inactive goal gracefully (never crashes, never blocks run, never auto-unpauses behind user's back).
     - On **explicit run resume** (`/orchestrate:resume` or `--orchestrate` resume path passing `snap.GoalID` with a resume indicator — add optional parameter or small options struct `BindGoalOptions{AdoptGoalID string; ResumeGoal bool}` replacing/expanding `BindGoalToRuntime` signature — check all callers with grep `BindGoalToRuntime` across repo including WebUI (`internal/webui` or wherever server subsystems call it) and update all call sites cleanly): when `ResumeGoal == true` and adopting existing goal, call `mode.ResumeGoalByID(goalID, GoalReasonInput{Reason: strPtr("Resumed with orchestration")}, goal.GoalActorRuntime)` which resumes it **only if** it is currently `GoalPaused` and ID matches. New runs (`CreateWithName`) already create a fresh active goal. Document in `docs/ORCHESTRATOR.md` `## Goal binding` and update `BindGoalToRuntime` doc comment and existing callers/tests.

2. **Cancellation-first turn outcome + safe panic containment (`core/orchestrator/handle.go`, `runtime_record.go`, `runtime_loop.go`, `runtime.go`, `core/commands/orchestrate.go`):**
   - **Shared turn outcome helper to eliminate `runDelegateTurn` / `runTurnFinished` drift:**
     - After `runErr := h.RunTurn(ctx, task)` and emitting `EventAgentStats` (`snap` snapshot already taken at `runtime_record.go:211-212`), determine cancellation **first**:
       - If `isContextCancelled(ctx, runErr)` (or `ctx.Err() != nil && runErr != nil` per existing helper semantics — use `isContextCancelled` exactly as line 227 does so behavior matches tests): still call `r.accrueGoalTokens(snap.TokensIn + snap.TokensOut)` **best-effort** (tokens were really consumed; with Step 1 `RecordTokens` never panics and returns `(false,nil)` on inactive/paused/cleared goal), but **ignore `over` and `gerr`** for outcome selection on cancelled turns (log `gerr` via debug/log if non-nil, never change outcome). Then set `h.Stats.SetStatus(AgentCancelled)` and emit `EventAgentFinished` `{"outcome":"cancelled","reason":"stopped by user"}` once, return wrapped `context.Canceled` exactly as current line 231 does.
       - Apply identical rule in `runTurnFinished` (`runtime_loop.go:383-427`): cancellation check and `AgentCancelled` / `outcome:"cancelled"` happen **before** budget-block (`over`/`gerr`) outcome handling and before `AgentCrashed` classification; budget `over`/`gerr` only applies to non-cancelled turns. Keep `outcome` strings (`"cancelled"`, `"ok"`, `"blocked"`, `"crashed"`) unchanged so `orch_view_source.go`, `run_snapshot.go` and `docs/ORCHESTRATOR.md` mappings stay valid. Ensure cancelled runs still don't call `setLastMessage("DELEGATION FAILED ...")` and don't resume coordinator after cancel (verify loop checks `ctx.Err()` before next `runTurn` after `WaitForDelegationsContext` — in `runOrchestratorLoop` after `waitForDelegations` returns on `ctx.Done()`, loop exits cleanly; test this explicitly).
     - Extract a tiny shared method on `Runtime`, e.g. `accrueGoalTokensBestEffort(ctx context.Context, h *AgentHandle, cancelled bool) (overBudget bool, err error)` or `finishTurnAccounting(ctx, snap) (over bool, err error)` so `runDelegateTurn` and `runTurnFinished` both call it and stay small/clean under gocognit/gocyclo limits. Simpler concrete shape:
       1. If cancelled → call `_, _ = r.accrueGoalTokens(...)` (best-effort) and emit cancelled outcome via existing branch.
       2. Else → call `accrueGoalTokens` with existing budget block behavior (non-cancelled `over`/`gerr` unchanged, preserving existing budget tests).
       This is minimal and keeps both functions under complexity budget.
   - **One-shot panic→error conversion inside `AgentHandle.RunTurn` (`core/orchestrator/handle.go:225-239`):**
     - Change `func (h *AgentHandle) RunTurn(ctx context.Context, basePrompt string) (err error)` with a `defer` right before calling `h.Run`:
       ```go
       defer func() {
           if rec := recover(); rec != nil {
               err = &TurnPanicError{Value: rec, Stack: debug.Stack()}
           }
       }()
       ```
       (Define `TurnPanicError` in `core/orchestrator` with `Error() string` including role/id and `rec` message and `Unwrap` when `rec` is `error` so existing `errors.Is`/`errors.As` work; include truncated stack in crash log via `log.Printf` or `Runtime` error log rather than dumping full stack into `EventAgentFinished` UI payload — keep UI `error` field concise `"agent turn panic: <msg>"` and write full stack trace with `debug.Stack()` to `log.Printf` which tees to `.goa/crash.log`.)
     - Placing `recover` around `h.Run` inside `RunTurn` means **every** caller (`runDelegateTurn`, `runTurnFinished`, fanout/pipeline/hub stage runners — grep `.RunTurn(` to confirm all go through `RunTurn`; any direct `h.Run(` calls outside `RunTurn` should be switched to `RunTurn` or given same wrapper) converts model/tool/provider panics into ordinary `runErr` and executes the normal single `EventAgentFinished` / pool release / stats bookkeeping path **exactly once**. Because `err` is non-nil `TurnPanicError`, `isContextCancelled` is false unless ctx was already cancelled (`isContextCancelled(ctx, err)` checks ctx — verify helper definition: if it returns true whenever `ctx.Err() != nil` even for panic err, prefer explicit panic check `!errors.As(runErr, &panErr)` before cancelled branch OR let cancelled-when-ctx-cancelled win only when panic occurred during cancel unwind? Decision: a real panic is a defect and should surface `AgentCrashed` unless panic is `context.Canceled` — safest deterministic rule: `TurnPanicError` always yields `AgentCrashed`/`outcome:"crashed"` unless ctx cancelled AND error is not `TurnPanicError`, so panics are never silently swallowed as user cancels. State this explicitly in code comment and test it).
   - **Outer last-resort goroutine net for non-`h.Run` bookkeeping panics + guaranteed cleanup (`core/orchestrator/runtime_record.go` `DelegateAsync`, `runtime.go` `runFanout`, `core/commands/orchestrate.go` `launch`):**
     - `DelegateAsync.func1`:
       - Use per-turn `finished := &atomic.Bool{}` (or pass a completion tracker set right before `runDelegateTurn` emits terminal `EventAgentFinished` — add a small `emitAgentFinishedOnce` / set `turnEmitted` atomic flag in `runDelegateTurn` just before emitting terminal `EventAgentFinished`) so outer recover never emits a second `agent_finished` for a turn that already finished cleanly.
       - Defer order (LIFO — write in this source order):
         ```go
         go func() {
             defer r.untrackPending(h.ID) // runs last: pendingDone closes after terminal state settled
             defer r.pool.Release(h)      // runs after recover
             defer r.recoverAsyncWorker(h, finished.Load) // runs first on panic
             defer func() { /* mark worker done */ }()
             _, _ = r.runDelegateTurn(runCtx, h, prompt) // sets finished=true just before emitting EventAgentFinished
         }()
         ```
         Cleaner: wrap `runDelegateTurn` invocation inside a small `func() { defer recover... }()` closure inside goroutine that calls `runDelegateTurn`, and register `defer r.pool.Release(h)` + `defer r.untrackPending(h.ID)` outside that closure. Then inner recover always runs on panic (calls `recoverDelegateWorker(h, alreadyFinished)`), unwinds inner closure, then outer defers release pool and untrack pending deterministically regardless of where panic happened. `recoverDelegateWorker` logs `debug.Stack()`, and if `!alreadyFinished` sets `AgentCrashed` and emits `EventAgentFinished` `outcome:"crashed"` with `"worker panic: ..."` once. Never re-panic.
     - `runFanout` workers (`core/orchestrator/runtime.go:344-355`) and any other bare `go` role runners found by grep: wrap worker body with a small generic helper in `core/orchestrator` (`runProtected(fn func())` or `runWorkerProtected(h *AgentHandle, fn func())`) that `defer recover()` logs stack and records error/crash result for that worker so one bad role never kills the process and fanout still completes with error result rather than deadlocking on `WaitGroup`/channel.
     - `launch` in `core/commands/orchestrate.go:694-707`: run `rt.Run(runCtx, objective)` inside a closure with `defer recover()` (log stack; call `rt.Cancel()` on panic so run context/subs torn down) and outer `defer c.Active.Clear(rt)` after `<-rt.Done()` semantics preserved (wait `<-rt.Done()` after `Run` returns; if panic prevented `Run` internal `closeDone` defer — `Run` has its own defers for `closeDone`? Verify `Run` defers in `runtime.go:232-297` and ensure `closeDone` is deferred in `Run` so any panic inside `Run` still closes `Done()` before propagating to `launch` recover — if `closeDone` is not currently deferred in `Run`, defer `closeDone` in `Run` with `sync.Once` guard so `Done()` is guaranteed closed on every exit path). That guarantees `<-rt.Done()` in `launch` can never hang.

3. **Goal binder interface & tests compatibility check (`core/orchestrator/runtime_delegate.go`):**
   - `r.goal` is interface with `RecordTokens(int) (bool, error)`, `Complete(string) error`, `Block(string) error`, `Delete(string) error` (confirm exact interface definition around `runtime_delegate.go:80-95`). Keep its signature unchanged — `RecordTokens` returns `(false, nil)` when goal paused/inactive, so no `core/orchestrator` interface churn or mock regeneration needed. `accrueGoalTokens` (`runtime_delegate.go:99-109`) keeps `goalMu`/`goalCallMu` locking and `tokens <= 0` guard.

4. **`handleEscape` correctness, chrome cleanup, and spinner teardown (`internal/app/tui.go`, `internal/app/submithandler_input.go`, `internal/app/orchestrator_view_forwarder.go`):**
   - Add small helper `orchRuntimeRunning(rt *orchestrator.Runtime) bool`: returns false for nil `rt`, otherwise non-blocking `select { case <-rt.Done(): return false; default: return true }`.
   - In `handleEscape` (`internal/app/tui.go:254-305`):
     - Compute `rt := subs.orchActive.Get()`, `rtWasRunning := orchRuntimeRunning(rt)` before calling `rt.Cancel()`. Also compute `fgRunning := foregroundOrch != nil && foregroundOrch.Running()` (`multiagent/foreground_orchestrator.go:291`) before `foregroundOrch.Cancel()`.
     - Call `rt.Cancel()` whenever `rt != nil` (idempotent — verify `Runtime.Cancel` safe after run finish in `runtime*.go`; check `Cancel` implementation and guard with `sync.Once` if not already idempotent).
     - Only set `orchStopping = true` and flash `"⏹ orchestration stop requested (Esc)"` when `rtWasRunning || fgRunning` (and avoid re-flashing identical stop message on repeated Esc presses while already `orchStopping` and still stopping — show once per stop episode; clear `orchStopping` when `run_finished` / `applySourceFinished` processes cancellation so next future run's Esc flashes normally — check where `orchStopping` is currently reset and make sure both finish and reset paths clear it).
     - **Clear orchestrator steering on hard stop:** if `rt != nil` call `rt.ClearSteering()` (implemented in Step 2 or Wave 1 minimal version on `Runtime` clearing all handle queues + `r.orchSteer` — coordinate with Wave 2 to keep method stable) and call `steeringChrome.Clear()` unconditionally in `handleEscape` (or inside `restoreSteeringToInput` — see next bullet). Keep main steering semantics per Expected: preserve existing `restoreSteeringToInput` call for main `agentMgr.SteeringQueue()` text → editor, with chrome cleared at end so no orphaned bubble remains (`Alt+E` and `Esc` both end with chrome matching remaining pending main queue — since main queue was flushed into editor, chrome is empty; if product wants bubble kept when text stays queued on Esc, choose one consistent contract and document it: chosen contract below).
     - **Chosen Esc / `Alt+E` steering contract (explicit and consistent with Expected's "clears or preserves the queued steering input per normal steering-cancel semantics"):** `Alt+E` ("edit steering") moves all pending steering texts (main queue + orchestrator bubbles) back into the input editor for editing and clears `SteeringChrome` (nothing auto-sent). `Esc` ("hard stop") cancels turns/run, restores main-agent queued steering into editor (existing behavior — user doesn't lose typed text) and clears `SteeringChrome` (`Clear()`), and **discards** orchestrator runtime steering queues via `rt.ClearSteering()` (orchestrator is stopped and its steering targets cancelled turns). Update `docs/ORCHESTRATOR.md` to state this explicitly. Note: Wave 1 implements `Clear()` unconditionally and `rt.ClearSteering()` on Esc; Wave 2 extends `restoreSteeringToInput` for `Alt+E` to also pull `steeringChrome.Messages()` texts into editor. To avoid Waves 1 and 2 fighting over `restoreSteeringToInput`, Wave 1 adds the `Messages()`/`Clear()` methods on `SteeringChrome` and sets final `Alt+E` behavior immediately if small — simplest: put `SteeringChrome.Messages()`/`RemoveOldest()` and final `restoreSteeringToInput` implementation in **Wave 1** (it is small and self-contained), and Wave 2 only consumes `steering_drained` events to pop bubbles. Explicitly record this file-ownership assignment in Sequencing.
   - Spinner/tool status cleanup on cancel (`internal/app/orchestrator_view_forwarder.go`, `internal/app/agent_streams.go`):
     - On `applySourceFinished` (or `src.Done()` branch of `drainOrchView` when `src.Done()` closes after `run_finished` — note `src.Done()` is `rt.Done()` or source wrapper done; verify when `src.Done()` closes relative to `run_finished` fanout and whether view events still drain after `src.Done()` closes — `drainOrchView` leaves view attached on `src.Done()` and keeps reading `sub` until sub closes, so ensure status clear runs on `EvRunFinished`/`EvSourceFinished` view event **after** preceding events have been applied, not prematurely on `src.Done()` if events still queued on `sub`).
     - In `handleAgentThinking`/`handleAgentContent`/`statusMsg.Show` path, do not re-display `" thinking..."` / `" answering..."` for an agent handle once `agent_finished` (`endAgentStream`) was received for that run turn (track finished handles for the run or let `endAgentStream` set status only if other active agents remain and run not finished). Clear `statusMsg` (`Clear`/`Hide` method on `tui/status.go` — check method name) on `run_finished` view event so `⣾ executor tool calling: bash` cannot linger after cancel. Ensure running `bash` tool subprocess itself is killed via context cancellation (`ptyMgr.Cleanup()` and `stopBackgroundProcesses` already called in `handleEscape` — verify tool `bash` execution context inherits `runCtx` and kills child process group on cancel; test with real `sleep 30` child in PTY validation to prove no orphan `sleep` survives Esc).

5. **Defense-in-depth emergency terminal restore on catastrophic exit (`internal/app/app.go`, `tui/tui.go`, `tui/terminal.go`):**
   - `handleShutdown` (`internal/app/app.go:667-680`) runs on main-goroutine panic (cannot intercept Go runtime fatal goroutine panic exit — Steps 1–2 are the actual fix). Still make main-panic exit leave terminal clean:
     - Register an emergency restore callback once `App` creates its `TUI` engine (`tuiEngine`) — closure calls `engine.Stop()` (and `ProcessTerminal` restore via `engine.Stop()` which owns terminal stop — check `TUI.Stop` calls `term.Stop` in `tui/tui.go:819-848`).
     - Ensure `TUI.Stop()` and `ProcessTerminal.Stop()` are idempotent / `sync.Once`-guarded (read both functions; add `stopOnce` if absent so deferred normal stop + emergency stop never double-pop Kitty stack or double-close `done`).
     - In `handleShutdown`, before `flushStderrTee()` / `os.Exit`, invoke restore closure in a bounded goroutine: `done := make(chan struct{}); go func(){ defer close(done); defer func(){ _ = recover() }(); restoreFn() }()` then `select { case <-done: case <-time.After(500 * time.Millisecond): }` so a wedged TUI loop cannot hang crash exit forever. Also emit minimal SGR reset + cursor show (`\x1b[0m\x1b[?25h`) directly to `/dev/tty` or stderr fd only if screen still owned (`tui.OwnsScreen` state) and Kitty pop via `ProcessTerminal.Stop` path — rely on `ProcessTerminal.Stop()` existing sequence for Kitty/modifyOtherKeys pop rather than inventing parallel escape strings, and add `\x1b[?25h` cursor show as final safety line before termios restore inside `ProcessTerminal.Stop` if not already present.
     - Refactor recover body into testable `handleMainPanic(rec any)` helper taking injected `restore func()` and `exit func(int)` (production passes real restore and `os.Exit`) so unit test can invoke it directly without killing `go test`.

6. **Preserve crash log across restarts (`internal/app/crash_log.go:42-66`):**
   - Change `os.OpenFile` flags from `O_CREATE|O_WRONLY|O_TRUNC` to `O_CREATE|O_WRONLY|O_APPEND` so a second concurrent `goa` or post-crash restart never erases an earlier crash stack.
   - Before opening, if file size exceeds e.g. 16 MiB, rename to `crash.log.1` (best-effort `os.Remove(crashLogPath+".1")` then `os.Rename` — scoped single file rename in `.goa/`, no destructive recursive commands) so log size stays bounded across crashes.
   - Keep stderr tee gated on `tui.OwnsScreen` unchanged so normal TUI screen never gets raw stderr bytes.
   - Update any `internal/app` crash log tests asserting truncation (grep `crash.log` / `setupCrashLog` in tests) to assert append + size rotation with `t.TempDir()`.

7. **Docs updates (`docs/ORCHESTRATOR.md`):**
   - `## Stopping with Esc` (`:1057-1085`): add bullets — Esc never exits `goa`; it cancels coordinator loop, in-flight `DelegateAsync` specialists, tool subprocesses, background tasks and PTYs, waits/lets `run_finished` and `agent_finished outcome:"cancelled"` render terminal cancelled lines, clears pending steering bubble chrome and drops queued orchestrator steering (`ClearSteering`), and pressing Esc again after run finished is a normal idle Esc (no spurious orchestration stop flash). Even if the goal was externally paused mid-run or token accounting fails, cancellation still completes with `cancelled` outcome and `goa` stays alive.
   - `## Goal binding` (`:1117-1140`): update accounting/lifecycle paragraph — token accrual and goal transitions are scoped by bound `goalID` (`RecordTokenUsageByID` etc.), never bill or pause/complete an unrelated active goal; if goal becomes non-active (e.g. paused externally by another session's resume with `"Paused after agent resume"`, or cleared during cancel), token accrual skips without error and never blocks/crashes turns or overrides cancellation; managed goals are cleared on run abort/cancel (`Block` → `Delete` → `CancelGoalByID`) as before, non-managed goals are paused only if still active (`PauseGoalByID`, preserving pre-existing pause reason); on `/orchestrate:resume` adopting a paused goal, goal is explicitly resumed by ID (`ResumeGoalByID`).

### Test approach

RED-first mandatory: write and run tests on unmodified production code to prove they reproduce the actual failures (`panic: runtime error: invalid memory address` at `orchestrator_goal_binder.go:103`, wrong `Agent` goal mutation, wrong `blocked` outcome on cancel, leaked `pending`, chrome surviving Esc, truncated crash log). Unit tests `<100ms` where pure (integration cancel tests bounded ≤1s via channel `select`, no arbitrary sleeps), `-race -count=1`, `t.TempDir()` for all filesystem paths (including any goal store / crash log path — add small path parameter/helper to `setupCrashLog` if currently hardcodes `.goa/crash.log` via cwd so tests never write repo `.goa/`).

1. **`core/goal` ID-scoped method tests (`core/goal/mode_byid_test.go` new; keep `mode.go` existing tests green):**
   - Table-driven tests for `RecordTokenUsageByID`, `MarkCompleteByID`, `PauseGoalByID`, `ResumeGoalByID`, `CancelGoalByID`:
     - nil goal (`state == nil`), wrong `goalID` (another goal active), matching ID + `GoalActive`, matching ID + `GoalPaused` (for Record/Complete/Pause → `(nil,nil)` no-op, no panic, no status change; for Resume → active; for CancelByID → per existing `CancelGoalByID` semantics), matching ID + terminal/cleared status.
     - `PauseGoalByID` on already-paused goal preserves original `terminalReason` (`"Paused after agent resume"`) and actor (returns snapshot without overwriting).
     - Concurrent `RecordTokenUsageByID` from 20 goroutines while another goroutine calls `PauseGoalByID` and `CreateGoal` (`-race`): final `tokensUsed` equals exact sum accrued only while `goalID` matched and `GoalActive`, never negative, no lost updates.

2. **`goalModeBinder` tests (`core/commands/orchestrator_goal_binder_test.go` extend):**
   - `TestGoalModeBinder_RecordTokensPausedGoalNoPanic` — create goal via binder (`CreateWithName`), verify `RecordTokens(50)` works while active, then externally pause via `mode.PauseGoal(goal.GoalReasonInput{Reason: &reason}, goal.GoalActorRuntime)` with reason `"Paused after agent resume"`, then `RecordTokens(100)`:
     - **RED on current code:** panics at `orchestrator_goal_binder.go:103` (`go test` fails with SIGSEGV stack matching incident).
     - **GREEN:** returns `(false, nil)`, no panic, goal status still `GoalPaused`, `tokensUsed` unchanged by the 100 delta.
     - Repeat after clearing goal (`CancelGoalByID`) → `(false, nil)`.
   - `TestGoalModeBinder_RecordTokensWrongActiveGoal` — binder bound to `goalA`; create active `goalB` (`Replace: true`); `RecordTokens(200)` → returns `(false, nil)` and `goalB` `tokensUsed` stays 0 (**RED today:** bills `goalB` 200 tokens).
   - `TestGoalModeBinder_CompleteAndBlockNeverTouchUnrelatedGoal` — non-managed binder (`b.goalID = goalA`, `goalA` not managed-by-orchestrator or create with `ManagedBy` different/empty via `mode.CreateGoal` directly) with `goalB` active: `b.Complete("ok")` must not complete `goalB` (`goalB` still active) and `b.Block("stop")` must not pause `goalB` (**RED today:** `Complete` completes `goalB`, `Block` pauses `goalB`). Also managed binder `Delete`/`Complete`/`Block` only ever affect `b.goalID`, and under concurrent `goalB` replacement no cross-goal cancel occurs (`-race`).
   - `TestGoalModeBinder_AdoptResumePolicy` (test `BindGoalToRuntime` with resume option or `NewGoalBinderForID` + explicit resume helper in `core/commands/orchestrate_test.go`): paused existing goal resumed via `ResumeGoalByID` on explicit run resume; unrelated active goal untouched; adopting without resume flag leaves paused goal paused while `RecordTokens` stays safe no-op.

3. **Cancel-with-non-zero-tokens integration test using REAL `GoalMode` + `goalModeBinder` — placed in `package commands` (`core/commands/orchestrate_cancel_goal_integration_test.go` new, avoids `core/orchestrator` → `core/commands` import cycle):**
   - Build real `orchestrator.Runtime` via existing test runtime helper in `core/commands` (inspect `orchestrate_test.go` / `orchestrate_cancel_label_test.go` for how tests construct `rt` with mock handles / `pool` and `BindGoalToRuntime` — reuse exact test factory pattern so `h.Run`, `h.Stats`, `pool`, `DelegateAsync` are real production code paths).
   - Scenario A (external pause before Esc — exact incident):
     - Bind real `goalModeBinder` to `rt` via `BindGoalToRuntime` (goal active).
     - Coordinator mock handle `Run` emits one `DelegateAsync` delegation of `executor` (or call runtime's delegation entry point directly if hub topology configured — use real hub loop with coordinator mock `Run` returning delegate action / or drive `DelegateAsync` concurrently with `rt.Run` — mirror existing `cancellation_test.go` structure for reliable determinism).
     - `executor` mock `Run` sets non-zero `h.Stats` (`h.Stats` lock-protected fields `TokensIn`/`TokensOut` — use exported method or `h.Stats.mu` inside same package? `commands` package cannot touch unexported `AgentStats.mu`; use exported stats add method e.g. `h.Stats.AddTokens(...)` — grep `func (s *AgentStats)` in `handle.go` for mutator name, or call `h.Stats` mutator used by adapter tests so `TokensIn+TokensOut > 0` — plus emit `EventAgentToolCall` like `bash` so crash screenshot state is realistic), then signals `started` channel and blocks on `<-ctx.Done()` returning `ctx.Err()`.
     - Pause goal externally: `mode.PauseGoal(..., reason="Paused after agent resume")`.
     - Call `rt.Cancel()` (simulating Esc). Assert within bounded `select` (`time.After(2*time.Second)` outer guard, expect `<50ms`):
       - test process does **not** panic (RED today: SIGSEGV at `orchestrator_goal_binder.go:103`),
       - `rt.Done()` closed (`<-rt.Done()` returns),
       - captured runtime events include `EventRunFinished` with `cancelled:true, ok:false` and `executor` `EventAgentFinished` with `outcome:"cancelled"` — **zero** `agent_finished` with `outcome:"blocked"` or `"crashed"` for `executor`, no `DELEGATION FAILED` in `lastMessage`, and coordinator does **not** start another `Run` after cancel (`atomic.Int32` count of coordinator runs unchanged after cancel),
       - `pool.Counts()` shows 0 live/pending handles and all `pending` entries untracked (`WaitForDelegationsContext` returns cleanly).
   - Scenario B (active goal cleared by cancel finalization racing delegate unwind): do not pre-pause goal; loop **50 iterations** in one test with non-zero `TokensIn/TokensOut` and `executor` `Run` returning `ctx.Err()` on cancel → every iteration finishes without panic, `outcome:"cancelled"`, goal cleared once cleanly, `-race` clean (catches `finalizeGoal` `goal.clear` racing `RecordTokens` at 15:29:12.884).
   - Scenario C (`RecordTokens` returns error / over-budget while `ctx` cancelled): stub binder returning `(true, errors.New("budget store error"))` on `RecordTokens` when ctx already cancelled → turn still finishes with `outcome:"cancelled"` and `AgentCancelled` (RED on current code: `outcome:"blocked"` + `AgentCrashed`). Also non-cancelled `over=true` still returns budget-exhausted `blocked` so budget enforcement isn't weakened.

4. **Panic containment & pending-tracking tests (`core/orchestrator` — `cancellation_test.go` / `delegate_test.go` / new `panic_containment_test.go`):**
   - `TestAgentHandle_RunTurnPanicReturnsError`: `h.Run` panics `"kaboom"` → `RunTurn` returns non-nil `*TurnPanicError` containing `"kaboom"` (RED today: panic escapes test and fails/crashes test process — run RED individually to capture trace).
   - `TestRuntime_DelegateAsyncPanicSurvivesAndUntracks`: fake `executor` `h.Run` panics on turn; run delegation through `DelegateAsync`/`Runtime`; assert:
     - process survives; `rt.Run` completes (or coordinator receives failure and finishes cleanly),
     - `executor` emits `EventAgentFinished` `outcome:"crashed"` **exactly once** (`atomic.Int32` counter == 1 — also on outer bookkeeping panic path),
     - `h.Stats` status `AgentCrashed`,
     - `r.pool.Counts()` live count returns to 0 and `WaitForDelegationsContext(ctx)` returns within 1s (**no leaked `pending` entry** — fails on any path where `untrackPending` was skipped).
   - `TestRuntime_DelegateAsyncOuterBookkeepingPanicStillUntracksAndFinishesOnce`: inject panic after normal finish (e.g. test hook / fake goal binder `Complete` or event sink panic — inject via fake `EventStore.Append` or fake `GoalBinder` invoked after `runDelegateTurn`? `runDelegateTurn` calls `accrueGoalTokens` before `EventAgentFinished` — a panicking fake `GoalBinder.RecordTokens` inside `accrueGoalTokens` on non-cancelled turn exercises outer recover before `agent_finished`, and fake store `Append` panicking on `EventAgentFinished` exercises after/during terminal emit — test both, assert `alreadyFinished`/once-guard keeps `agent_finished` emission count ≤1 for already-marked and `untrackPending` + `pool.Release` always run, process survives). Also verify `EventStore` panic on durable write path in `emit` doesn't kill process if store wrapper is in emit goroutine — scope assertions to where containment is implemented (document which boundaries are protected).
   - `TestRuntime_RunFanoutPanicDoesNotKillProcess`: fanout/pipeline role `h.Run` panics on one of N branches → run completes with non-fatal failure/crashed status for that branch, other branches complete normally, `rt.Done()` closes, pool counts 0.
   - `TestRuntime_CloseDoneOnRunPanic`: inject panic inside coordinator loop body / hook → `rt.Done()` still closes (`closeDone` deferred with `sync.Once`), `launch` `<-rt.Done()` cleanup and `Active.Clear` run.
   - Cancelled vs panic precedence: `h.Run` panics after `ctx` cancelled → assert `TurnPanicError` still yields `outcome:"crashed"` (defect visibility), while normal `context.Canceled` error yields `outcome:"cancelled"`.

5. **Full `internal/app` incident reproduction with Kitty press + release (`internal/app/ui_escape_orchestrator_test.go` extend or new `internal/app/orchestrate_escape_goal_crash_test.go`):**
   - Reuse `uiScenario` / engine harness from `ui_escape_orchestrator_test.go` and `orchestrate_escape_test.go` (read those helpers first so test matches real input plumbing: `engine.RunLoops()` or direct `handleKey` — use real key routing so Kitty release path `isKeyRelease` also tested).
   - Wire real `GoalMode` + `goalModeBinder` into orchestrator runtime factory used by `App` (if `newHandle`/`OrchestrateCommand` constructs its own `GoalBinder` via `BindGoalToRuntime`, inject `GoalMode` into command context the same way production TUI does — `docs/ORCHESTRATOR.md:1119` says TUI has `GoalMode != nil` and auto-binds fresh goal on `/orchestrate`; use production binding path!).
   - Executor fake `h.Run` sets non-zero `TokensIn/TokensOut` via stats mutator, emits bash tool running status, blocks on `ctx.Done()`. Pause goal externally (`gm.PauseGoal` with `"Paused after agent resume"`). Queue a steering text so `steeringChrome.Add(...)` bubble is on screen (or submit steering text through input so real `maybeSteerOrchestrator` path exercised once Wave 2 lands — in Wave 1 call `Add` or runtime `SteerAll` + bubble as today to reproduce exact screenshot).
   - Inject Kitty Esc **press** `"\x1b[27u"` then **release** `"\x1b[27;1:3u"` into engine terminal input (enable Kitty mode in fake terminal response as `ProcessTerminal.queryKitty` does, or feed byte sequences directly to `engine` input parser — verify parser emits `OnEscape` once for press and zero for release).
   - Assert:
     - `rt.Done()` closes within 1s; `run_finished` `cancelled:true` emitted; executor `agent_finished` `outcome:"cancelled"`;
     - **`engine.Stopped()` (`tui/tui.go:856` returns `<-chan struct{}`) is NOT closed** after generous 300ms post-cancel settle window — proves `goa` stays alive (RED on buggy code: test binary crashes with SIGSEGV; also assert directly no panic and engine alive);
     - `steeringChrome.HasPending() == false` and `steeringChrome.Render(width)` returns zero rows; `steer all` title cleared (`updateOrchInputPrompt` clears once run finished/cancelled — aligns with Wave 2 prompt reset; if Wave 1 lands first, clear title on run finished/cancelled in `applySourceFinished` in Wave 1 and Wave 2 generalizes it — note shared ownership explicitly in Sequencing so Wave 1 owns clearing on finish/cancel);
     - stop flash `"⏹ orchestration stop requested (Esc)"` appears **exactly once** (second Esc after run finished adds **no** new orchestration stop flash and does not set `orchStopping`);
     - status spinner no longer showing `"executor tool calling"` / `"thinking..."` after cancel settles;
     - typing a new character / command into input still works (editor content updates, `OnSubmit` can fire a normal main turn with fake main agent) — proves TUI event loop healthy post-Esc.

6. **Terminal restore, `TUI.Stop` idempotency, and crash log tests:**
   - `tui` tests: calling `TUI.Stop()` twice and `ProcessTerminal.Stop()` twice (with mock tty fd / pipe pty) is safe — `done` closed once (no `close of closed channel` panic), Kitty pop sequence `\x1b[<u` and termios restore written **exactly once** (count `\x1b[<u` in captured tty output). Guard `tui/tui.go:819-848` / `tui/terminal.go:501-591` with `sync.Once` where needed to make this pass (check existing `tui` tests already calling `Stop` multiple times).
   - `handleMainPanic` unit test (`internal/app` — injected `restore func()` and `exit func(int)`): `recoverMain` invoked with `rec = "boom"` runs `restore` before `exit`, even if `restore` panics or blocks forever (test blocking `restore` → bounded 500ms timeout path still calls `exit` — keep test fast by injecting timeout duration e.g. 10ms in test).
   - `crash_log` tests (`internal/app/crash_log_test.go` or existing file found by grep — use `t.TempDir()` and inject path): pre-populate `crash.log` with `"PRIOR PANIC STACK\n"`, call `setupCrashLog` (or extracted `openCrashLog(path)`) for a second simulated instance → file still contains `"PRIOR PANIC STACK\n"` and new writes appended (**RED today:** `O_TRUNC` erases prior content); pre-populate >size-limit (make limit injectable constant or pass maxBytes param) → rotated to `crash.log.1` and fresh log starts clean; `tui.OwnsScreen` tee behavior unchanged.

7. **Filmstrip + `tui.TermEmulator` real screen verification (guideline #5):**
   - Extend `internal/app/orchestrate_escape_filmstrip_test.go` (or add scenario in new crash test file using filmstrip harness) for exact user screenshot setup: prefill chat above chrome, set executor bash tool running status, goal bubble `◈ [honest.yak] Review documentation...`, `steeringChrome.Add("focus on the website hosted on github")` (plus real `SteerAll` enqueue so runtime queue non-empty), `┨ steer all ┠` divider. Pause bound goal with non-zero tokens. Feed Kitty Esc press+release `ESC[27u` + `ESC[27;1:3u`.
   - Advance engine frames until `rt.Done()` closed + render settled; capture filmstrip frames and replay raw terminal output through `tui.TermEmulator`.
   - Assert on `TermEmulator` rendered screen:
     - cancelled outcome visible (e.g. `executor` cancelled / run cancelled summary per actual `EventAgentFinished` `outcome:"cancelled"` renderer — use exact expected string observed from renderer, don't hardcode guess before reading renderer), `run` status cancelled;
     - no leftover `✎ focus on the website hosted on github` bubble and no `(alt+e to edit)` line on screen;
     - no stuck `⣾ executor tool calling: bash` spinner after settle;
     - no `steer all` divider lingering on idle input (`┨ steer all ┠` replaced by normal prompt title);
     - no `panic:` / `goroutine` stack text on screen;
     - input editor still editable (type `"after esc"` and assert appears at prompt in `TermEmulator`).

### Validation steps

1. **RED confirmation on unmodified production code:** run new tests and capture the exact failure signatures:
   - `orchestrator_goal_binder.go:103` SIGSEGV in `TestGoalModeBinder_RecordTokensPausedGoalNoPanic` and the `core/commands` real-binder Esc cancel integration test;
   - `internal/app` full incident reproduction terminating test binary or failing `engine.Stopped()` / bubble / flash assertions;
   - wrong-goal billing/mutation tests failing by billing/pausing `goalB`;
   - `O_TRUNC` crash log test losing `PRIOR PANIC STACK`.
   Run the SIGSEGV-red tests one package invocation at a time (panic aborts that `go test` process — expected on RED) and record output to scratch file for commit message evidence.

2. **Package test commands (each with `-race -count=1 -timeout`):**
   - `go test -count=1 -race -timeout 120s ./core/goal/...`
   - `go test -count=1 -race -timeout 120s ./core/orchestrator/...`
   - `go test -count=1 -race -timeout 180s ./core/commands/...`
   - `go test -count=1 -race -timeout 300s ./internal/app/...`
   - `go test -count=1 -race -timeout 180s ./tui/...`

3. **Real-PTY end-to-end validation (real Kitty keyboard modes + real shell line — guideline #5):**
   - Build `goa` into `SCRATCH=$(mktemp -d)` via `go build -o "$SCRATCH/goa" ./cmd/goa`. Run inside an isolated scratch **project dir** (`$SCRATCH/proj` with its own `.goa/`) and isolated `HOME=$SCRATCH/home` so developer's real `.goa/goals`, `.goa/orchestrator`, `.goa/crash.log`, and shell prompt are never touched. Write role model config pointing at local mock SSE server on `127.0.0.1:<port>` with non-zero `usage` (`prompt_tokens`, `completion_tokens`) in final SSE chunk so `TokensIn+TokensOut > 0` on cancel (verify `delta > 0` by confirming mock request usage or checking runtime `agent_stats` shows non-zero tokens — `agent_stats` event was emitted at `runtime_record.go:212` before line 214 crash, so inspect `$SCRATCH/proj/.goa/orchestrator/*/events.jsonl` for non-zero `TokensIn`/`TokensOut` on `executor` before/after Esc!).
   - Start built `goa` in a real PTY (`python3` `os.openpty()` harness running child in new session with controlling tty via `pty.fork()` so `/dev/tty` and termios behave exactly like real terminal, `TERM=xterm-kitty`, window size `153×45` via `TIOCSWINSZ`). Respond to terminal queries (`\x1b[?u` Kitty query → `\x1b[?7u`, cursor position report queries if issued — reuse existing PTY test script pattern if repo has one; grep `os.openpty` / `pty` in `scripts/` or `internal/` for existing harness). Also verify child pushed Kitty flags (`\x1b[>7u` seen in PTY output).
   - Mock SSE behavior: coordinator emits a delegation to `executor` (or run `/orchestrate:...` direct delegate/hub topology via real command string supported by parser — check `/orchestrate` direct topology syntax in `docs/ORCHESTRATOR.md` so executor runs immediately); `executor` streams thinking/content tokens (with non-zero usage chunks), then emits `bash` tool call running `sleep 30` (long-running real subprocess) so `goa` is genuinely in tool execution state, then mock holds stream until context cancelled (close SSE body on client disconnect).
   - Scenario 1 (goal active, non-zero tokens): once executor is mid-`bash` and non-zero tokens accrued, send Kitty Esc press `b"\x1b[27u"` **and** release `b"\x1b[27;1:3u"` to PTY master. Wait up to 3s → verify:
     - child `goa` PID still alive (`ps -p <pid> -o pid=,stat=,comm=`),
     - `.goa/crash.log` in `$SCRATCH/proj` has **no** `panic:` or `SIGSEGV`,
     - `sleep 30` child process is gone (check `pgrep -P` process tree or `ps` for the specific `sleep 30` PID — record its PID from `ps` tree before Esc so we verify exact child killed),
     - run `events.jsonl` records `run_finished` `cancelled:true` and executor `agent_finished` `outcome:"cancelled"`.
   - Scenario 2 (exact incident — cross-process external goal pause): start orchestration again with goal bound; while executor running with non-zero tokens, start a **second** `goa` instance in the same `$SCRATCH/proj` (separate PTY) and use its real goal pause/resume path (or trigger the exact `"Paused after agent resume"` code path — find what emits reason `"Paused after agent resume"` in `core/` via grep and invoke that real path in second process so reason string matches production behavior!) to pause the goal mid-run; verify `goal-events.jsonl` records `status:"paused"` while first `goa` orchestration keeps running. Then send `ESC[27u` + `ESC[27;1:3u` to first `goa` PTY → verify first `goa` PID **stays alive**, orchestration cancels cleanly, no panic in `.goa/crash.log` (with `O_APPEND` fix, also verify first crash log lines are not wiped by second instance starting).
   - Then send Esc again on first `goa` (now idle/finished) → verify no new orchestration stop banner appears and `goa` stays alive. Send clean exit command (`/exit` or `/quit` — check registered quit command in `core/commands`) → `goa` exits normally with code 0.
   - After child exit, parent PTY harness takes over (or spawn shell after child in wrapper) and writes `echo SHELL_CLEAN_CHECK` + Enter to PTY master → read PTY output and assert:
     - `SHELL_CLEAN_CHECK` echoed cleanly with **no `;1:3u`**, no `27;1:3u`, no stray CSI fragments on the shell input line,
     - Kitty pop `\x1b[<u` present in PTY byte stream on normal exit (and termios restored).
   - Save full raw PTY byte capture to `$SCRATCH/pty.log` and run a `tui.TermEmulator` replay check (small Go script or test flag under `internal/app` reading capture, or python `pyte` if installed — prefer repo's own `tui.TermEmulator` via a small `go run` script in `$SCRATCH` importing `github.com/pijalu/goa/tui` with module root as workdir so emulator matches goa semantics) and produce filmstrip frames of (a) pre-Esc active orchestration + bubble, (b) post-Esc cancelled state still inside `goa` (no frozen `⣾`, no `✎` bubble, editor usable), (c) clean shell line without `;1:3u`. Visually verify filmstrip via interactive shell/image inspection (guideline #5).
   - **Mandatory process cleanup (project rules — never leave processes running):**
     - Explicitly kill and verify every process started: mock SSE server, both `goa` instances (even after `/exit`, check `ps -p` — remember project note that long-running `goa` modes may ignore SIGINT/SIGTERM, use `kill -9 <pid>` if still alive), wrapper shell processes, and any leftover `sleep 30` / tool child PIDs. Verify with `ps -p <pid1>,<pid2>,...` returning empty and `pgrep -f "$SCRATCH/goa"` returning nothing.
     - Close any browser sessions if opened during validation (`agent-browser close --all` and `pkill -f agent-browser-chrome-` — only when this task started them).
     - Remove scratch dirs only after `ps` confirms all processes stopped. In final task summary report exact PIDs and ports stopped and confirm `ps` clean.

4. **Quality gates & commits:** run quality tools **separately** (no `;` or `&&`) per `## Sequencing, micro-task goals and gates`; confirm no new `gocognit`/`gocyclo` violations; commit Wave 1 fixes with clear descriptive commit message(s) only after all tests and real-PTY validation pass.
