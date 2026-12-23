<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Closed: Orchestrator steering messages stuck in queue

**Status:** CLOSED — 2026-12-24 (`date +%F`).  
**Origin:** Moved from `bugs.md` (`# To fix`) — `## Orchestrator steering messages stuck in queue`. All ten micro-goals M1.1–M4.1 were marked `— **DONE**` and committed before archiving; final pre-archive and merged-tree verification passed before moving anything out of `bugs.md`.  
**Companion execution record:** [`bugs-execution-record.2026-12-24.md`](bugs-execution-record.2026-12-24.md) (`docs/archive/bugs-execution-record.2026-12-24.md`) — preserves `## Sequencing, micro-task goals and gates` (M1.1–M4.1 DONE entries, contracts, commit hashes, benchmark summaries) and the full final-verification evidence record.  
**Merged verification HEAD at sweep:** `66a7080be194594ed45be9b65e11269820aa45c2` (tree code identical to `0e6e670e` fix; `66a7080b` touched `bugs.md` only).

## Closure summary and fix commits

Wave 2 (M2.1 → M2.2 → M2.3) fixed canonical steering storage and routing, mid-turn `SteeringSource` drain with leftover requeue and UI bubble retirement, and verbatim typed steering through `SteerRuntime` with a live-run input/prompt gate. Two cross-wave follow-ups completed the delivery contract and were verified on the merged tree: `fe7b7a7d` (specialist reports completing during a steer-woken plain-answer turn are not stranded) and `0e6e670e` (late view subscription primes active `run_started`/`agent_started` baseline via `SubscribeReplay()` so `view.Active()` and `steer all` prompt are never lost to subscribe-after-fanout).

| Unit | Fix commit | `bugs.md` tracking commit | Primary change |
|---|---|---|---|
| M2.1 | `f3c7b2a80bf719acf3221e851b35eff1ed0e186e` (`f3c7b2a8`) | `13c81b7a2e359cc62beb73f1792e4afbf1b9643f` (`13c81b7a`) | Canonical single-destination coordinator steering (`h.Steering` when live else `r.orchSteer`), cap-1 `steerWake`, non-cancelling delegation-wait wake, no-drop/no-stale-skip `waitForUserAnswer`, `Runtime.ResolveSteerTarget`, typed `SteerRuntime`. |
| M2.2 | `d4e01622826654dd077525aa90309facdd0984c0` (`d4e01622`) | `4ab1365b2b0a2411001cdcd4ff906e26277696ef` (`4ab1365b`) | Mid-turn `SteeringSource` binding per handle (`agent.SetSteeringSource(handleSteeringSource)` for `Run`), leftover steering requeue on non-cancel failure, `EventAgentSteeringDrained` live-only event and `applyAgentSteeringDrained` `RemoveMatching` bubble pop + `[steer <role>] <text>` line once. |
| M2.3 | `729a1a3e5e513f537cf29ccde7035cb068cc9a9c` (`729a1a3e`) | `91b402bd56c1ba60b5b39d2927afc45cc3f4a382` (`91b402bd`) | `maybeSteerOrchestrator` verbatim typed delivery (`strings.TrimSpace` outer only, never slash key=value/comma parser), live runtime + active unfinished view gate, bubble added only after successful `SteerRuntime`, failure restore + flash, `SetTitle` equality short-circuit/render, live-run prompt gate, `docs/ORCHESTRATOR.md` `## Steering` rewrite. |
| Follow-up (M3.3 wave race) | `fe7b7a7d3b07ef3caed49aca5ce811f1ec213232` (`fe7b7a7d`) | `a2b4d919b7276045606f654fc61e411fa8437d04` (`a2b4d919`) | `afterPlainAnswerBoundary` also synthesizes when `pendingCompleted > resultsPromptCompleted` so specialist reports finishing during a steer-woken plain-answer turn are delivered instead of ending run silently. |
| Pre-archive race fix | `0e6e670e3c6a9ee95c26043587c7828ea02364bb` (`0e6e670e`) | `66a7080be194594ed45be9b65e11269820aa45c2` (`66a7080b`) | `Runtime.SubscribeReplay()` + `subscribeOrchViewEvents` in `drainOrchView` — primes active `run_started`/`agent_started` atomically under `subsMu` with live fanout so late view forwarder never misses bookend tabs / `view.Active()` / `steer all` title / steering live gate. |

### Validation highlights per unit

- **M2.1 (`f3c7b2a8`):** 5 orchestrator RED tests + 3 command routing RED tests observed on pre-fix code (double delivery, loop-inactive `orchSteer` buffering, 1s `DelegationWaitSteerWake` timeout, loop-inbox never drained, ask_user truncation/stale skip); GREEN under `-race` (`core/orchestrator` cov 86.8%, `core/commands` 70.6%, `help` 100%; downstream `internal/app` `-race` green). Quality tools separately: `go vet`/`staticcheck` exit 0, exact 30/26 pre-existing complexity sets.
- **M2.2 (`d4e01622`):** RED on pre-fix code for leftover requeue on success-not-cancel, leftover reaching next coordinator prompt, mid-turn drained-steering user history events and live consumption notification; new tests `-count=10 -race` green (<0.06s per leaf, zero sleeps); `verifyCommand` exit 0 (`internal/app` cov 69.8%, `core/orchestrator` 86.9%); exact 30/26 pre-existing complexity sets.
- **M2.3 (`729a1a3e`):** verbatim comma/`message=`/`id=` preservation, 5 live-run gate subtests and failure-handling subtests RED pre-fix then GREEN (`-count=20 -race` filmstrip test); `verifyCommand` exit 0 (`internal/app` 70.1%, `tui` 81.5%, `core/orchestrator` 86.9%); M2.3 real-PTY mock-SSE scenarios A–E on `bin/goa` with `tui.TermEmulator(45,153)` verified bubbles → mid-turn drain → `[steer <role>]` once, picker entry 2 coordinator (`┨ steer orchestrator ┠`), picker entry 3 specialist, slash `id=orchestrator` with picker `all`, `ask_mode` no-drop wakes, Alt+E restore, Esc drop/cancel with goa alive, post-run fall-through to main model (mock PID `95708` port `56405` `kill -9`, `goa` PIDs `95711`, `95962`, `96332`, `96565`, `96724` all `/quit` exit 0, 37 tool child PIDs gone, `survivors=[]` — full details verbatim below).
- **Pre-archive late-subscribe fix (`0e6e670e`):** found by final-verification coverage run `TestOrchestratorSteeringFilmstrip` failure (`viewAttached:false`, title ``); behavioral RED reproduced exact state on unmodified code, GREEN 20× `-race`, full gate `go test -count=1 -race -cover -timeout 600s ./...` exit 0 (93.60s), `core/orchestrator` coverage 84.3%→89.1% vs pre-M1.1 baseline.


## Final merged-tree real-PTY validation of steering delivery (item 5 sweep)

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
- [PASS] Post-Esc: orchestration cancelled (run_finished cancelled:true, executor outcome cancelled & non-zero stats before run_finished) and child gates gone — `events=1967 rf_idx=1966 exec_cancelled_fin_before_rf=2 nonzero_exec_stats_before_rf=[790, 780] remaining_hold_lines=[]`
- [PASS] Post-Esc: goa1 stays alive and TermEmulator shows no stuck bubble / alt+e / steer divider / spinner — `goa1_pid=12039 alive=True spinner=[] total_3J_before_quit=2 steady_3J=0 vis_tail='tor: ↑846 ↓214 TC:4                                                                                                 (mock-prov) mock-model [∞]\n44|  Executor: ↑1.2K ↓351 TC:6                                                                                                    (mock-prov) mock-model [∞]\n'`
- [PASS] Post-Esc: dropped bubble steering never delivered and 0 post-Esc orchestrator/specialist model turns — `esc_drop_user_msgs_total=0 post_esc_orch_exec_reqs=[]`
- [PASS] Post-Esc: crash.log append-preserved pre-seeded sentinel and has no panic:/SIGSEGV — `crash_bytes=1618 sentinel_prefix=True`
- [PASS] Post-Esc: editor accepts and clears input cleanly — `verified 'after-esc-still-alive' typed then cleared on TermEmulator`


## Process/port cleanup record for this closed plan (final sweep + unit PTY runs)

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

### `f3c7b2a8` (`f3c7b2a80bf719acf3221e851b35eff1ed0e186e`) — fix(orchestrator,commands): canonical steering storage, steerWake, ask_user no-drop & target routing

```text
fix(orchestrator,commands): canonical steering storage, steerWake, ask_user no-drop & target routing

Wave 2 M2.1 (bugs.md bug 1): canonical single-destination coordinator steering,
cap-1 steerWake wake channel with non-cancelling delegation-wait wake, no-drop
no-stale-skip waitForUserAnswer, and canonical target resolution / typed
SteerRuntime used by doSteer.

RED evidence captured on pre-fix code (saved in /tmp/m21-red/):
- r1_orchestrator.log:
  - TestRuntime_SteerOrchestrator_DeliveredExactlyOnce: text delivered twice
    across turns (count=2) and EventAgentSteered emitted twice (r.orchSteer + h.Steer).
  - TestRuntime_SteerOrchestrator_ReturnValueMatchesStorage: returned false while
    leaving len(r.orchSteer)=1 queued when loop inactive; appended to r.orchSteer
    (len=1) alongside live coordinator handle instead of single destination.
  - TestRuntime_DelegationWaitSteerWake: SteerOrchestrator and SteerAll failed to
    wake coordinator delegation wait (1s timeouts while specialist still blocked);
    SteerAgent non-wake control passed as expected.
  - TestRuntime_LoopDrainsInboxSteeringAfterDelegations: steering queued during
    delegation never reached next coordinator prompt (count=0, r.orchSteer len=1).
  - TestRuntime_WaitForUserAnswer_NoTruncateNoStaleSkip: pre-existing r.orchSteer
    entries auto-skipped ask_user; queued steering was truncated (r.orchSteer[:0])
    and dropped ("inbox-preserved" never delivered); mid-turn steer pre-skipped a
    later ask_user; second ask_user control passed.
- r1_commands.log:
  - TestDoSteer_CoordinatorTargetRoutingAndResume/orchestrator_literal and /orch_alias:
    steering delivered twice (count=2) via r.orchSteer + h.Steer.
  - /orchestrator_agent_id ("orchestrator-1"): fell into SteerAgent default branch,
    flashed "Steered orchestrator-1.\n" and did NOT resume ask_user (0.30s timeout).
- r2_orchestrator.log / r2_commands.log: symbol RED for steerWake / signalSteerWake
  and SteerRuntime / ResolveSteerTarget before implementation.
- r3_stale_wake.log (pre-fix of waitForUserAnswer stale wake drain):
  - TestRuntime_WaitForUserAnswer_DrainsStaleSteerWake: consuming an ask_user answer
    left len(steerWake)=1 stale token so next delegation wait woke spuriously
    (steered=true); loop exit also left 1 stale steerWake token.

Production changes:
- core/orchestrator/runtime.go: add loopMu-guarded userAnswerReady bool (one
  consumable early answer token for resume arriving between AskUser and
  waitForUserAnswer) and steerWake chan struct{} (cap 1, initialized in NewRuntime).
  Subscribe/closeBus/fanout untouched.
- core/orchestrator/runtime_steer.go:
  - Canonical single destination in SteerOrchestrator: live coordinator handle's
    h.Steering when liveCoordinatorHandle() != nil, else r.orchSteer only when
    loopActive (under orchSteerMu with lock order orchSteerMu -> loopMu), else
    returns false WITHOUT mutating queues. Returns true iff queued into a real
    destination. EventAgentSteered emitted once per accepted steer (immediately
    for handle storage, on drainOrchestratorSteering move for loop inbox).
  - signalSteerWake (non-blocking select-default send on cap-1 steerWake) and
    drainSteerWake (non-blocking receive) helpers.
  - SteerOrchestrator and SteerAll both signal steerWake and resumePendingUser()
    (closes & nils resumeCh under loopMu, sets userAnswerReady, clears pendingUser).
    SteerAgent unchanged: non-resume, no steerWake signal (pinned by unmodified
    TestRuntime_SteerAgent_BuffersWithoutResume).
  - ClearSteering clears live handles' Steering via h.ClearSteering(), clears
    r.orchSteer = nil and drains steerWake under orchSteerMu; nil-safe, idempotent,
    safe after Done() closes.
  - (*Runtime).ResolveSteerTarget(id) string maps ""/"all" -> "all",
    "orchestrator"/"orch"/configured entry role/live coordinator handle AgentID
    (e.g. "orchestrator-1") -> "orchestrator", otherwise returns id unchanged.
- core/orchestrator/runtime_loop.go:
  - runOrchestratorLoop extracted into steerLoopTurn and boundary helpers
    (gocognit 18 -> <=15; pre-existing runOrchestratorLoop gocognit warning gone);
    resetOrchestratorLoopState runs on every loop exit (including acquireRole
    failure) and resets loopActive/pendingUser/userAnswerReady/lastAction,
    close-and-nil resumeCh under loopMu, clears r.orchSteer and steerWake.
  - drainOrchestratorSteering(h) (nil-safe; swaps r.orchSteer under orchSteerMu,
    calls h.Steer + emits EventAgentSteered outside lock) called at every loop
    boundary: acquireRole (initial), steerLoopTurn pre-runTurn, afterAskUserBoundary
    post-waitForUserAnswer, afterDelegationBoundary after waitForDelegationsOrSteer
    before buildSpecialistResultsPrompt, and afterPlainAnswerBoundary (also keeps
    loop alive when steering is queued on h.Steering or specialists are still
    running after a steer-woken early plain answer, so no steering is orphaned).
  - waitForDelegationsOrSteer(ctx) (steered bool): selects on r.pendingDone (read
    under pendingMu), r.steerWake (steered=true, never cancels specialists or
    closes/replaces pendingDone) and ctx.Done() (steered=false). untrackPending
    atomically closes and nils pendingDone under pendingMu so re-wait reads fresh
    channel and never spins on a stale closed channel; ctx cancel still returns
    promptly while delegations remain tracked until worker cleanup untracks them.
  - waitForUserAnswer never truncates or discards steering and never auto-skips on
    queued messages. Consumes userAnswerReady once (early resume path) and drains
    stale steerWake token so next delegation wait cannot wake spuriously; otherwise
    sets pendingUser=true and blocks on resumeCh or ctx.Done(), with clearUserPause
    doing loopMu-guarded close-and-nil on resumeCh. AskUser resets userAnswerReady.
- core/commands/orchestrate.go:
  - ResolveSteerTarget(rt *orchestrator.Runtime, id string) string (nil-safe static
    aliases for nil rt, delegates to rt.ResolveSteerTarget otherwise).
  - SteerRuntime(rt *orchestrator.Runtime, in OrchestrateInput) (string, error):
    typed package function (no key=value re-parsing; in.Message byte-exact).
    Validates rt != nil and rt.Done() not closed (else error "no active orchestration
    to steer"); routes via ResolveSteerTarget:
    - "all": rt.SteerAll(in.Message), returns ("Broadcast steering to all agents:
      <msg>\n", nil)
    - "orchestrator": rt.SteerOrchestrator(in.Message) -> ("Steered orchestrator.\n",
      nil) on true, ("", errors.New("no orchestrator agent is live right now")) on
      false (surfaces false-return as error instead of misleading success flash)
    - specialist: rt.SteerAgent(in.ID, in.Message) -> ("Steered <id>.\n", nil) on
      true, ("", fmt.Errorf("no live agent with id %q", in.ID)) on false.
  - doSteer calls SteerRuntime, flashes returned message via flashStr on success,
    returns error on failure ("orchestrator-1" and "orch"/"orchestrator" now route
    to coordinator semantics and resume ask_user).
- Docs target names updated in docs/ORCHESTRATOR.md (## Steering explicit target
  bullets only) and core/commands/help/orchestrate.long.md prose (Examples and
  command signature untouched). Full ## Steering rewrite remains M2.3.

Test reconciliation with explicit rationale (no test weakened):
- core/orchestrator/steer_clear_m12_test.go: precondition updated for canonical
  single-destination (SteerOrchestrator writes handle queue, not r.orchSteer);
  explicitly seeds r.orchSteer too so ClearSteering inbox clearing is still tested,
  and verifies post-clear fresh SteerOrchestrator goes to the live handle queue.
- core/commands/orchestrate_cancel_goal_integration_test.go: pre-M2.1 assertion
  pinned SteerAll starvation (coordinator Run called exactly once before Esc). With
  working steerWake, pre-Esc SteerAll now wakes delegation wait and may start one
  pre-cancel steered coordinator turn before Esc. Assertions strengthened around
  deterministic hard-stop invariants: zero new coordinator turns after Done()
  (now == runsAtDone), bounded turns at Done (1 or 2), coordinator agent_finished
  count 1..2 all with outcome ok or cancelled (never crashed/blocked, never after
  run_finished), plus unchanged pool drain, pending, cancelled-goal, chrome, title,
  spinner, and editor assertions. Verified -count=10 -race.

Verification:
- verifyCommand: go test -count=1 -race -cover -timeout 240s ./core/orchestrator/... ./core/commands/... -> exit 0 (core/orchestrator 4.661s cov 86.8%, core/commands 10.547s cov 70.6%, core/commands/help 1.214s cov 100%).
- Unmodified tests pass: TestRuntime_SteerAgent_BuffersWithoutResume,
  TestOrchestratorViewForwarder_SteerPromptReflectsTarget,
  TestOrchestrateLongHelpExamplesAllParseThroughRouter,
  TestOrchestrateHelpAndDocsHaveNoStaleSyntaxOrTabsClaims (plus doc/demo checks).
- Downstream: go test -count=1 -race -timeout 300s ./internal/app/... -> exit 0 (68.551s).
- Docs/config suites: go test -count=1 -timeout 120s ./core/commands/ ./core/commands/help/ ./config/ -> exit 0.
- New tests: channel-based synchronization, zero time.Sleep, t.TempDir(), named func(*testing.T) subtests; all leaf subtests <=0.05s (<100ms), whole core/orchestrator package <5s; behavior-named files/tests/helpers (no milestone codes); no internal/agentic import in core/orchestrator; restoreSteeringToInput, runDelegateTurn cancelled bool / runtime_record.go, Subscribe/closeBus/fanout, run_snapshot.go, handle.go, SteerAgent non-resume untouched.
- Quality gates run separately (standalone commands):
  - go vet ./... -> exit 0, 0 findings.
  - staticcheck ./... -> exit 0, 0 findings.
  - gocognit -over 15 . -> 30 pre-existing lines (baseline 31: removed runOrchestratorLoop 18, 0 new on any changed/new function).
  - gocyclo -over 12 . -> 26 pre-existing lines (baseline 26, 0 new on any changed/new function).
- No servers, browser instances, or background processes started; git status clean apart from pre-existing untracked tmpdocdump/; internal/agentic/provider/models/api.json clean.
```

### `d4e01622` (`d4e01622826654dd077525aa90309facdd0984c0`) — fix(app,orchestrator): mid-turn SteeringSource binding, leftover requeue & drained-steering events

```text
fix(app,orchestrator): mid-turn SteeringSource binding, leftover requeue & drained-steering events

Wave 2 M2.2 (bugs.md bug 1): mid-turn steering delivery through agentic's
SteeringSource for coordinator and specialist roles, pooled-agent per-Run
source isolation, non-cancel specialist leftover steering requeue to the
coordinator loop inbox, and live-only drained-steering consumption events
that clear the matching pending bubble and render/persist once.

RED evidence captured on unmodified production code (only the two inert
EventAgentSteeringDrained / EvAgentSteeringDrained enum constants added so
tests compile; logs saved in /tmp/m22-red/):

- red_core_leftover.confirmed.log:
  - TestRunDelegateTurn_LeftoverSteeringRequeuedOnSuccessNotCancel/
    non_cancel_requeues_leftovers_once: specialist handle still held
    [late steer one late steer two], coordinator inbox r.orchSteer was [],
    steerWake tokens = 0, drainOrchestratorSteering moved [] and emitted 0
    EventAgentSteered (want 2; pre-turn "early steer" not duplicated).
  - /non_cancel_crash_still_requeues_leftover: coordinator inbox [] (want
    [crash leftover steer]) even though runDelegateTurn returned non-nil err
    and emitted outcome crashed.
  - TestRuntime_LeftoverDelegateSteeringReachesNextCoordinatorPrompt: next
    coordinator Run prompt contained "late window steer" 0 times (want 1);
    loop itself terminated cleanly.
  - Cancel paths (run error and nil run error) and loop-inactive control
    subtests PASSED pre-fix as expected (no requeue on cancel / inactive loop).

- red_app_steering.confirmed.log:
  - TestOrchestratorAdapter_MidTurnSteeringWovenIntoProviderRequest/
    coordinator_role and /specialist_role: round-2 request messages tail had
    role=tool_result (last msg before steering missing) instead of a user
    message "focus on github" — mid-turn steering never drained into history
    (no SteeringSource bound); pre-turn [Steering] pre-turn note was present.
  - TestOrchestratorAdapter_ForwardsSteeringDrainedUserContent/
    user_steering_drained_forwarded_once_before_assistant_filter: live
    EventAgentSteeringDrained count = 0, want 1 (user steering_drained
    EventContent dropped by applyContent's assistant-only filter). Other
    user/assistant control cases passed pre-fix.
  - TestOrchestratorAdapter_PooledAgentSteeringSourceScopedPerTurn/
    reused_pool_agent_binds_only_current_handle_and_unbinds_after_run:
    round-2 tail was role=tool_result instead of user "h2 mid-turn steer".
  - TestHandleOrchViewEvent_SteeringDrainedClearsBubbleAndRendersOnce:
    applyOrch failed "event agent_steering_drained not translatable";
    unmatched direct handleOrchViewEvent test rendered "slash-steered text
    with no bubble" 0 times (want 1); translateOrchEvent returned ok=false
    for EventAgentSteeringDrained.

Production changes:

- internal/app/orchestrator_adapter.go:
  - handleSteeringSource{q *core.SteeringQueue} implements agentic's
    SteeringSource (Drain() []string over h.Steering.Flush(), nil-safe).
  - newHandle's h.Run closure binds
    agent.SetSteeringSource(handleSteeringSource{q: h.Steering}) before
    agent.Run and defers agent.SetSteeringSource(nil), so every Run (success,
    error, or cancellation) scopes the source strictly to its own handle's
    queue and pooled agents never leak a stale source between runs/agents.
  - applyOutputEvent detects isUserSteeringDrainedEvent(ev) (Role == User,
    Text != "", Metadata["steering_drained"] == "true" via existing
    isSteeringDrained helper) inside case agentic.EventContent BEFORE
    applyContent's assistant-role filter; forwards once via
    rt.RecordAgentSteeringDrained(h, ev.Text) and returns without touching
    applyContent (never appends to h.Message or emits EventAgentMessage).
    Note: metadata key verified from internal/agentic (metaSteeringDrained is
    unexported in agentic, isSteeringDrained already keys on "steering_drained").

- core/orchestrator/runtime.go, runtime_record.go, runtime_steer.go:
  - (*Runtime).RecordAgentSteeringDrained(h, text) emits live-only
    EventAgentSteeringDrained ("agent_steering_drained") via r.emitLive only
    (bus + Subscribe fanout, never r.emit / durable store), with RunID set
    when present, Payload{"text": text}; nil/empty-safe. emitLive itself and
    Subscribe / closeBus / fanout lifecycle are UNTOUCHED.
  - runDelegateTurnTracked calls requeueLeftoverDelegateSteering(ctx, h,
    cancelled) after r.emitAgentFinishedOnce and before `if retErr != nil`
    return, reusing M1.2's cancelled bool (plus ctx.Err() guard for cancel
    with nil runErr) and never altering cancel-first outcome selection or
    agent_finished ordering. Runs BEFORE pool.Release / untrackPending on
    async paths (inside runDelegateTurnTracked ahead of LIFO defers).
  - (*Runtime).bufferCoordinatorSteering(msgs ...string) bool (beside
    bufferLoopSteer; target resolution / SteerOrchestrator / waitForUserAnswer
    untouched) appends to r.orchSteer only while loopActive under orchSteerMu
    -> loopMu lock order, unlocks before non-blocking signalSteerWake() so
    delegation/plain-answer waits wake and drainOrchestratorSteering moves
    items into coordinator h.Steering once (one EventAgentSteered per item).
    run_snapshot.go UNTOUCHED.

- internal/app/orch_view_source.go, orchestrator_view_forwarder.go,
  tui/orchestrator/event.go:
  - translateOrchEvent maps orchestrator.EventAgentSteeringDrained ->
    orchpanel.EvAgentSteeringDrained (carrying AgentID, Role, Payload["text"]).
    translateOrchEvent and orchLogText split into small helpers (activity
    branches extracted to translateOrchActivityEvent / orchLogActivityText)
    keeping gocyclo <= 12 on both changed functions, behavior unchanged.
  - handleOrchViewEvent routes EvAgentSteeringDrained to
    applyAgentSteeringDrained (persistOrchViewEvent still runs once at the
    top of handleOrchViewEvent). applyAgentSteeringDrained removes MATCHING
    entry via steeringChrome.RemoveMatching(ne.Text) (never pops an
    unrelated oldest bubble when several are queued, and never removes a
    fallback bubble for unmatched text), ends the agent's current stream
    segment (agentStreamState.endSegment(), same mechanism as tool-call
    segment splits so rendered history stays reconciled without duplication
    and post-steering chunks render AFTER the steering line), and adds one
    AddUserMessage("[steer <role>] <text>") line plus RequestRender.
  - orchLogText returns "[steer] <text>" (empty for empty text) for
    EvAgentSteeringDrained so persistOrchViewEvent writes one System-tagged
    session entry; EvAgentSteered stays "" in orchLogText (enqueue is not
    double-logged into session JSONL).

- Docs: extended docs/ORCHESTRATOR.md ## Steering with subsections
  "Mid-turn delivery and leftover requeue" and "Consumption events, pending
  bubble and persistence" describing mid-turn SteeringSource delivery,
  disjoint RunTurn pre-run flush, non-cancel leftover requeue, live-only
  consumption events, RemoveMatching chrome cleanup, segment-split single
  user line render, and System-tagged session persistence. Full ## Steering
  rewrite for M2.3 (live-run input gate, title reset, Alt+E/Esc) remains M2.3.

Test reconciliation with explicit rationale (no existing test changed):
- Zero existing test files or assertions modified. Only two inert constant
  declarations added to existing const blocks (EventAgentSteeringDrained in
  core/orchestrator/store.go, EvAgentSteeringDrained in tui/orchestrator/
  event.go) so behavioral assertions compiled and failed RED before logic.

Verification:
- New tests observed RED pre-fix (above) and GREEN post-fix under -race;
  repeated -count=10 -race with 0 failures/races and every new test/subtest
  <= 0.06s (<100ms). Named func(*testing.T) subtests, channel/timeout sync,
  zero time.Sleep in new tests, t.TempDir() for filesystem stores,
  behavior-named files/tests/helpers (no milestone codes).
- verifyCommand: go test -count=1 -race -cover -timeout 300s ./internal/app/... ./core/orchestrator/... -> exit 0 (internal/app 66.614s cov 69.8%, core/orchestrator 4.588s cov 86.9%).
- Additional -race suites: ./tui/orchestrator/... and ./core/commands/... -> exit 0.
- Docs/config suites: go test -count=1 -timeout 120s ./core/commands/ ./core/commands/help/ ./config/ -> exit 0 (orchestrate_docs_syntax_test.go green).
- Boundaries respected: run_snapshot.go, restoreSteeringToInput,
  maybeSteerOrchestrator, updateOrchInputPrompt, editor SetTitle,
  Subscribe/closeBus/fanout lifecycle, M2.1 target resolution and
  waitForUserAnswer all untouched; internal/agentic/provider/models/api.json clean.
- Quality gates run separately (standalone commands):
  - go vet ./... -> exit 0, 0 findings.
  - staticcheck ./... -> exit 0, 0 findings.
  - gocognit -over 15 . -> identical 30 pre-existing lines as pre-edit baseline (0 new on changed/new functions).
  - gocyclo -over 12 . -> identical 26 pre-existing lines as pre-edit baseline (0 new on changed/new functions).
- No servers, browser instances, or background processes started; tmpdocdump/ left untracked and uncommitted.
```

### `729a1a3e` (`729a1a3e5e513f537cf29ccde7035cb068cc9a9c`) — fix(app,tui): verbatim typed orchestrator steering, live-run prompt gate & steering docs (M2.3)

```text
fix(app,tui): verbatim typed orchestrator steering, live-run prompt gate & steering docs (M2.3)

Wave 2 M2.3 (bugs.md bug 1): rewrite maybeSteerOrchestrator to gate on a live
runtime + active unfinished view and deliver user input verbatim through
commands.SteerRuntime (no comma split, no message=/id= key=value corruption),
add pending bubble only after a successful SteerRuntime, restore original
editor text + flash error + no bubble on failure, and fall through to normal
prompt submission with a prompt-title reset once the run is no longer live.
updateOrchInputPrompt now also requires running rt (Done open) and !Finished()
plus holder-clear reset; Editor.SetTitle short-circuits unchanged normalized
titles and requests render on change. M1.3 restoreSteeringToInput / handleEscape
left unchanged; full docs/ORCHESTRATOR.md ## Steering rewritten to match
actual behavior.

RED evidence captured on unmodified production code before Steps 3-4:

- tui (tui/editor_set_title_test.go, TestEditor_SetTitle_EqualityShortCircuit):
  - changed_title_requests_render RED: "SetTitle with a changed title must request a render"
  - clear_requests_render_and_nil_TUI_safe RED: "clearing a non-empty title must request a render"
  - unchanged_normalized_title_skips_render passed pre-fix (baseline control)

- internal/app (orchestrator_steering_submit_test.go + forwarder/prompt fixtures):
  - TestMaybeSteerOrchestrator_VerbatimTypedDelivery (all 3 subtests RED):
    - broadcast_preserves_commas_and_key=value_text: queues got ["=ignore docs"], want exact ["focus on website, message=ignore docs, objective=bad = value"] (comma split + message= parse corruption)
    - specialist_target_not_hijacked_by_id=_in_text: specialist queue [] (id=orchestrator-1 in text hijacked target), want exact ["focus on api, id=orchestrator-1, message=wrong, id2=x=y, objective=z"]
    - bubble_text_matches_drained_text_trimming: chrome had ["  focus on ui, message=literal = 1  "] vs queue ["=literal = 1"] (untrimmed bubble wouldn't match trimmed drain)
  - TestMaybeSteerOrchestrator_LiveRunGate (all 5 subtests RED):
    - nil runtime in holder / closed Done() rt / Finished() view: maybeSteerOrchestrator returned true, added bubble, left editor title "steer all" (want false + empty reset title)
    - post-run_prompt_with_commas_reaches_main_model (Done closed / holder cleared): "main model never received post-run prompt (swallowed)"
  - TestMaybeSteerOrchestrator_FailureHandling (both subtests RED):
    - unknown specialist "missing-agent-9": editor text "" (want restored original text), bubble added (want none), missing error flash `no live agent with id "missing-agent-9"`
    - unavailable coordinator: bubble added, editor text lost, missing coordinator error flash
  - TestUpdateOrchInputPrompt_LiveRunGate (all 4 subtests RED): nil holder, nil rt, closed Done() rt, Finished() view all left "steer all" title instead of "".

Production changes:
- internal/app/submithandler_input.go: liveOrchRuntime (orchActive.Get) + orchRuntimeRunning (rt != nil && Done open) + agentView Active && !Finished gate. Non-live path calls a.updateOrchInputPrompt() + requestSteerRender and returns false so normal prompts (incl. commas) flow to main model. Live path calls commands.SteerRuntime(rt, OrchestrateInput{ID: target, Message: strings.TrimSpace(text)}) directly BEFORE chrome.Add (TrimSpace outer only so bubble matches agentic trimmed drained text; interior commas/message=/id= byte-exact). On SteerRuntime error, restoreFailedOrchSteer restores exact original `text` to editor, focuses editor, flashes "⚡ " + err.Error(), adds NO bubble and returns true.
- internal/app/orch_tabs.go: liveOrchRuntime(subs) helper; updateOrchInputPrompt requires v != nil && v.Active() && !v.Finished() && orchRuntimeRunning(liveOrchRuntime(a.subs)).
- internal/app/orchestrator_view_forwarder.go: on orchActive.Notify() with holder Get() == nil, run a.updateOrchInputPrompt on command loop so stale steer divider resets on holder clear.
- tui/editor.go: SetTitle equality short-circuit on normalized title (skip work and render when unchanged); when normalized title changes, update and call e.tui.RequestRender() (nil-TUI safe).
- docs/ORCHESTRATOR.md: full ## Steering rewrite covering typed interactive targets & verbatim text vs slash parser comma-splitting caveat, live-run input/prompt gate, mid-turn SteeringSource weave vs pre-turn RunTurn prompt flush and bubble clearing semantics, leftover requeue, Alt+E vs Esc contract. core/commands/orchestrate_docs_syntax_test.go untouched and green.
- Tests: tui/editor_set_title_test.go, internal/app/orchestrator_steering_submit_test.go, internal/app/orchestrator_steering_filmstrip_test.go (TermEmulator/filmstrip checks for steering bubble, mid-turn drain once, Alt+E restore to editor with live run, Esc drop/cancel with goa alive and chrome clear, post-run divider/title reset); updated orchestrator_view_forwarder_test.go and escape_steering_ux_test.go fixtures to attach live runtimes and assert post-finish empty title.

Gates (all run, real outputs):
- verifyCommand `go test -count=1 -race -cover -timeout 300s ./internal/app/... ./tui/... ./core/commands/... ./core/orchestrator/...` exit 0 (internal/app 67.251s cov 70.1%, tui 18.017s cov 81.5%, tui/agentctx 95.1%, tui/background 92.3%, tui/goal 92.1%, tui/imagegen 94.0%, tui/orchestrator 88.7%, core/commands 70.6%, core/commands/help 100.0%, core/orchestrator 86.9%).
- New test runtimes measured (`-v`): unit tests 0.00s, TestOrchestratorSteeringFilmstrip 0.04s (all subtests <100ms); filmstrip test also repeated -count=20 -race green earlier.
- 4 quality tools run as separate invocations: `go vet ./...` exit 0; `staticcheck ./...` exit 0; `gocognit -over 15 .` = exact 30 pre-existing baseline entries (0 in changed files; gocognit on all changed files exit 0 empty); `gocyclo -over 12 .` = exact 26 pre-existing baseline entries (0 in changed files; gocyclo on all changed files exit 0 empty).

Real-PTY mock-SSE validation (real bin/goa built from ./cmd/goa on os.openpty, TERM=xterm-kitty, Kitty flags 7 via CSI ?u reply, tui.TermEmulator(45,153) via emutool live snapshots plus filmreplay committed CSI 2026l frame replay; Python ThreadingHTTPServer OpenAI SSE mock on 127.0.0.1:56405 PID 95708. For A/B/D mid-turn bubble assertions, controllable bash gate commands `while [ ! -f GATE ]; do sleep 0.05; done` hold each handle inside a tool round (not polling SteeringSource) until Python opens ONLY the target gate, so bubble->drain ordering is observed deterministically on committed PTY frames rather than racing drain coalescing):
- Scenario A (goa PID 95711, default `all`): `"focus on the website hosted on github"` typed mid-turn behind both gates: bubble on screen while 0 mock requests contained text; opened ONLY coordinator gate -> committed bubble frame seq 20 -> drained frame seq 21 (`[steer orchestrator] focus on the website hosted on github` once, no bubble in seq 21 or any checked subsequent committed frame or live screen); mid-turn weave in zzmock-orch req idx 7 round 3 (`role:"tool"` immediately before user message `content == exact text`), exact-once in all subsequent coordinator requests, 0 specialist deliveries while specialist gate stayed closed. Clean `/quit`, extra_killed=[], survivors=[].
- Scenario B (goa PID 95962):
  - B1 Ctrl+X picker entry 2 (`SteerTargets()[1]` = orchestrator-1; title `┨ steer orchestrator ┠`): `"orch-pick-steer, id=executor-2 message=nope"` (verbatim text containing `id=executor-2` NOT hijacked): bubble frames seq 25..26 -> drained seq 27 (`[steer orchestrator] ...` once), mid-turn weave to zzmock-orch req idx 27 round 4, 0 specialist receipts, exact-once after.
  - B2 Ctrl+X picker entry 3 (executor-2; title `┨ steer executor ┠`): `"spec-pick-steer, message=only-exec"` bubble seq 44..45 together with `┨ steer executor ┠` -> drained seq 46 (`[steer executor] ...` once), mid-turn weave to zzmock-exec req idx 34 round 8, 0 coordinator receipts, exact-once after.
  - B3 picker restored to `all` + slash `/orchestrate:steer:id=orchestrator,message=slash-orch-B-marker-42`: mid-turn weave in zzmock-orch req idx 39 round 10, 0 specialist receipts (even with picker on all), 0 bubble frames.
  - Clean `/quit`, extra_killed=[], survivors=[].
- Scenario C (goa PID 96332, ask_mode): Q1-choose-db parked in waitForUserAnswer (0 new coordinator requests in 0.65s quiet window after post-ask round); C1 default `all` `"answer-all-1-postgres"` woke loop at coordinator req idx 53 -> Q2-choose-region parked (idx 55); C2 slash `id=orchestrator,message=answer-orch-2-eu` woke at idx 56 -> Q3-choose-cache parked; C3 Ctrl+X picker orchestrator-1 AgentID entry `"answer-pick-3-redis, message=keep"` woke at idx 59 -> Q4-final-confirm parked (last idx 61, 0 stale-wake auto-skips). m2/m3 had 0 specialist receipts; each text exact-once in all subsequent coordinator user messages; `┨ steer ...` divider stayed live through all pauses. Clean `/quit`, survivors=[].
- Scenario D (goa PID 96565): run finished (`┨ steer` divider gone), submitted `"normal follow-up prompt, message=keep"` -> zzmock-main req idx 70 contained exact standalone user message `text == prompt` (Goa appends its trailing sticky-skill user message separately; user_occ==1), MAIN_AGENT_REPLY_OK rendered, 0 steering bubbles across all 3 post-submit committed frames, 0 orchestrator/specialist receipts, no `┨ steer` reappearance. Clean `/quit`, survivors=[].
- Scenario E (goa PID 96724, long_sleep with bash sleep 30 child PIDs 96796 and 96797): queued bubble `"alt-e restore text, message=keep"` -> Alt+E (`ESC[101;3u`) restored text to editor and cleared bubble while run stayed live (`┨ steer all ┠` present, sleep 30 still running, 0 deliveries); re-queued via Enter plus second bubble `"second-esc-drop-msg, id=never"` -> Esc (`ESC[27u` then `ESC[27;1:3u`) cleared bubbles and `┨ steer` divider, goa stayed running, sleep 30 processes terminated, 0 post-Esc deliveries of dropped steering in orchestrator/specialist requests (post_esc_orch_exec_requests=0), editor accepted `"alive-after-esc"`, clean `/quit`. survivors=[], extra_killed=[].

Process cleanup & ps/pgrep verification (before scratch removal):
- Mock SSE server PID 95708 on 127.0.0.1:56405 stopped with kill -9 (SIGKILL); `mock_alive_after=false`; `connect_ex("127.0.0.1", 56405)` after cleanup != 0 (`mock_port_still_open=false`).
- goa PIDs 95711, 95962, 96332, 96565, 96724 ALL exited cleanly via `/quit` (`exited_cleanly=True` for all 5, `extra_killed=[]` for all 5 — zero SIGKILL needed on any goa).
- emutool TermEmulator helper PIDs 95712, 95963, 96333, 96566, 96725 all exited cleanly on stdin close.
- 37 observed tool child PIDs (bash/sleep) all terminated without SIGKILL escalation (`survivors=[]` in every scenario).
- `ps -axo pid,stat,command` cross-check over all 43 tracked PIDs (mock + goa + emutool + tool children) -> 0 alive non-zombie. `pgrep -fl bin/goa`, `pgrep -fl emutool`, `pgrep -fl mock_server.py`, `pgrep -fl filmreplay` -> all empty.
- Scratch dirs /tmp/goa-m23-pty.bkireC and /tmp/m23-red and scratch logs removed after `ps` verification.
```

### `fe7b7a7d` (`fe7b7a7d3b07ef3caed49aca5ce811f1ec213232`) — fix(orchestrator): deliver specialist reports completed during steer-woken plain-answer turn

```text
fix(orchestrator): deliver specialist reports completed during steer-woken plain-answer turn

Under coalesced RecordAgentMessage, a specialist can finish and untrack while a
steer-woken plain-answer coordinator turn is still running. When that turn ends,
afterPlainAnswerBoundary saw hasPendingDelegations()==false and no queued
steering, so it returned "" and ended the run without a synthesis turn carrying
the newly completed specialist report (flaky
TestRuntime_DelegationWaitSteerWake/steer_orchestrator_wakes_without_cancelling_specialist).

Track pendingCompleted (bumped in untrackPending under pendingMu) and snapshot
resultsPromptCompleted in buildSpecialistResultsPrompt before collecting
outputs; afterPlainAnswerBoundary now also runs a synthesis turn when
pendingCompleted > resultsPromptCompleted. Added deterministic channel-driven
regression test TestRuntime_PlainAnswerDeliversCompletionFinishedDuringTurn
(observed RED on pre-fix code, GREEN with -race, 0.00s leaves).
```

### `0e6e670e` (`0e6e670e3c6a9ee95c26043587c7828ea02364bb`) — fix(orchestrator,app): prime view subscriptions with active lifecycle baseline

```text
fix(orchestrator,app): prime view subscriptions with active lifecycle baseline

Root cause (found during Final verification item 3 quality-gate coverage run):
`doNew`/`doResume` call `c.Active.Set(rt)` (signalling `orchActive.Notify()`)
before `c.launch` starts `rt.Run` in a goroutine. `runOrchestratorViewForwarder`
wakes on `Notify()`, runs `attachOrchView(src)` and only subscribes inside
`drainOrchView` (`src.Subscribe()`). Under CPU contention (surfaced as a 3s
timeout in `TestOrchestratorSteeringFilmstrip/Kitty_Esc_press_and_release_
cancels_run,_clears_chrome,_goa_alive` during a parallel `-covermode=count`
coverage run, state `{title: editorText: chromePending:false viewAttached:false
viewFinished:false orchStopping:false}`), `rt.Run` fans out `run_started` and
`agent_started` before `src.Subscribe()` registers `sub` in `r.subs`.
`fanout` only sends to registered `r.subs` channels, so `drainOrchView` never
receives those lifecycle events:
- `MultiAgentView` never calls `handleSourceStarted`/`handleAgentStarted`, so
  `ensureBookendTabs()` never runs -> `len(v.tabs)==0` -> `view.Active()` false
  permanently (`handleAgentStats`/`upsertRow` never create tabs).
- `updateOrchInputPrompt` therefore never sets `"steer all"` title, and the
  `maybeSteerOrchestrator` live gate (`!agentView.Active()`) rejects steering so
  typed orchestrator steering falls through to the main agent.
- Agent rows/`SteerTargets()` and `agentStreamRegistry` stream state for
  already-started agents are missing.

Fix:
- `core/orchestrator/runtime.go`: `fanout` (already holding `r.subsMu`) also
  maintains a tiny lifecycle baseline (`subRunStarted` while run active,
  `subActiveStart` holding one latest `agent_started` per currently active
  `AgentID`, removed on `agent_finished`, cleared on `run_finished`/`run_started`).
  New `Runtime.SubscribeReplay()` acquires `subsMu`, enqueues that baseline into
  a fresh buffered channel (`cap 64+len(base)`) and appends the channel to
  `r.subs` inside the SAME `subsMu` critical section shared with `fanout` before
  releasing the lock. Returns an already-closed channel after `closeBus` without
  touching `r.subs`. Lock order `emitMu -> subsMu` unchanged (`subsMu` leaf).
  Plain `Subscribe()` is unchanged (zero impact on `watchActivity` or existing
  callers). Because `fanout` is serialized and holds `subsMu`, each baseline
  event is delivered exactly once and every later live event arrives after
  baseline with no gaps, no duplicates and no send-on-closed race.
- `internal/app/orchestrator_view_forwarder.go`: `drainOrchView` subscribes via
  `subscribeOrchViewEvents(src)` which uses optional `SubscribeReplay()` when
  implemented (`*orchestrator.Runtime`) and falls back to `src.Subscribe()`
  for test fakes (`orchEventSource` unchanged). `attachOrchView` still enqueues
  its state reset on the command loop FIFO before `drainOrchView` enqueues any
  replayed/live events.
- `docs/ORCHESTRATOR.md`: documented `SubscribeReplay` baseline and lifecycle.

Tests (new files named after behavior, no milestone codes; channel-driven, no
sleeps for synchronization, t.TempDir() FS, -timeout always passed):
- RED on unmodified production code (`go test -count=1 -race -timeout 60s -run
  TestOrchestratorViewLateSubscriptionRestoresSteerViewAndPrompt -v
  ./internal/app`):
  `orchestrator_view_late_subscribe_test.go:68: timed out waiting for
  late-subscribed view active with steer prompt;
  state={title: editorText: chromePending:false viewAttached:false
  viewFinished:false orchStopping:false}` — exact reproduction of the
  observed failure state.
- Compile RED on `core/orchestrator` for missing `rt.SubscribeReplay`.
- GREEN after fix (`-race`):
  - `TestOrchestratorViewLateSubscriptionRestoresSteerViewAndPrompt` proves a
    late `attachOrchView`+`drainOrchView` after `run_started`/`agent_started`
    already fanned out (coordinator parked in channel-gated tool) restores
    `view.Active()`, `"steer all"` title, `SteerTargets()` `[all, <orchID>]`
    and non-nil coordinator stream state; `-count=20 -race` green (0.00s leaf).
  - `core/orchestrator/subscription_replay_test.go`:
    `TestRuntime_SubscribeReplayPrimesActiveLifecycleInOrder` (primes active
    baseline in order, dedupes repeated active starts, excludes already-finished
    agents, live tail after baseline without duplicates, removes finished
    agents for subsequent replay subscribers, `Unsubscribe` closes & removes),
    `TestRuntime_SubscribeReplayAfterRunFinishedNotPrimed`,
    `TestRuntime_SubscribeReplayAfterCloseBusReturnsClosedChannel`,
    `TestRuntime_SubscribeReplayConcurrentFanoutStrictOrder` (16 concurrent
    subscribers x 20 subscribe/unsubscribe cycles vs 200 interleaved starts/
    messages/finishes — zero duplicate tokens, strictly increasing live
    message tokens, run_started before baseline agent_started); `-count=20
    -race` green (0.00s leaf), `-count=5 -race` re-green after helper split.
- Touched package suites green:
  - `go test -count=1 -race -cover -timeout 300s ./core/orchestrator/...
    ./core/commands/... ./core` -> core/orchestrator cov 89.1% (was 88.8%),
    core/commands 70.7%, core 76.9%.
  - `go test -count=1 -race -cover -timeout 300s ./internal/app/... ./tui/...`
    -> internal/app 76.893s cov 71.4%, tui 18.019s cov 81.5%, tui/orchestrator 88.7%.
  - `go test -count=1 -covermode=atomic -coverprofile=... -timeout 600s
    ./internal/... ./config/... ./core/... ./tools/... ./tui/... ./prompts/...`
    -> exit 0 (31.24s, internal/app 18.183s cov 71.8%, 0 failures — same mode
    that previously exposed the race).
  - `go test -count=1 -race -timeout 120s ./docs ./core/commands` -> exit 0.
- Full gate: `go test -count=1 -race -cover -timeout 600s ./...` exit 0 (93.60s).

Coverage vs pre-M1.1 baseline `e0c19ec0` (measured in temporary detached worktree
`/tmp/final_base_wt` with identical `go test -count=1 -race -cover` flags):
  internal/app   69.1% -> 71.4%  (+2.3pp)
  core           76.8% -> 76.9%  (+0.1pp)
  core/commands  70.5% -> 70.7%  (+0.2pp)
  core/goal      89.8% -> 89.8%  (0.0pp)
  core/orchestrator 84.3% -> 89.1% (+4.8pp)
  prompts/goal   75.0% -> 75.0%  (0.0pp)
  tui            80.1% -> 81.5%  (+1.4pp, meets >=70% target)
  tui/orchestrator 88.7% -> 88.7% (0.0pp)
  config         86.1% -> 86.1%  (0.0pp, meets >=85% target)
  tools          84.3% -> 84.3%  (0.0pp, meets >=80% target)
Zero package coverage regression. Stated aspirational targets not met
pre-existently (unchanged scope, improved or equal vs baseline): internal
subtree 77.34% / internal root pkg 82.59% / internal/app 71.4% vs >=90%;
core root pkg 76.84% / core subtree 75.34% vs >=80% (tui >=70%, config >=85%,
tools >=80% all met: tools root 84.30% / subtree 84.67%). Baseline worktree
removed via `git worktree remove` + `git worktree prune`; only main worktree
remains.

Quality gates (each run separately, never chained with ; or &&):
- `go vet ./...` -> exit 0 (empty).
- `staticcheck ./...` -> exit 0 (empty).
- `gocognit -over 15 .` -> exact 30 pre-existing entries (same set as pre-M1.1
  `e0c19ec0`; AST-verified all 30 functions byte-identical to `e0c19ec0`, 0 on
  changed/new functions; direct `gocognit -over 15` on all changed/new files
  exit 0 empty). Note: test-only extractor `listfuncs` helper applied.
- `gocyclo -over 12 .` -> exact 26 pre-existing entries (AST-verified all 26
  functions byte-identical to `e0c19ec0`, 0 on changed/new functions; direct
  `gocyclo -over 12` on all changed/new files exit 0 empty). Initial test
  helper `assertReplayHandoffIntegrity` (gocognit 16) was split into small
  helpers so final changed/new functions are all <=15/<=12.
```


## Original item from `bugs.md` (verbatim)

The section below is reproduced byte-for-byte from `bugs.md` at `66a7080be194594ed45be9b65e11269820aa45c2` before reduction (including Observed/Expected, root-cause context, related defects, fix plan, test approach and validation steps):

## Orchestrator steering messages stuck in queue

- **Observed:** Sending a steering message to the orchestrator does not work. The message stays in the queue and is never delivered/sent to the model.
- **Expected:** A steering message sent to the orchestrator is drained from the queue and delivered to the model at the next steering boundary, interrupting or guiding the ongoing turn as normal steering does.

### Context & root cause

**Incident evidence (read-only forensic artifacts on disk — do not modify `.goa/`):**
Run `.goa/orchestrator/run-1798035837575420000-d0a9cba1/events.jsonl` (`honest.yak`, goal `goal-1798035837583989000-d648413db3d1cd8a`, started `2026-12-23T15:23:57.584+01:00`, coordinator role `orchestrator` on `kimi-code`, specialist role `executor` on `deepseek-v4-1-flash` via `opencode-go`):

- `orchestrator-1` turn 1 ran from seq 2 (`15:24:04`) to seq 743 (`15:25:26`, `outcome:"ok"`). Its answer did not reflect the steering.
- Seq 353 at `15:24:33.207` logged `agent_steered` with `agent_id:"orchestrator-1"` and payload `{"from":"broadcast","text":"focus on the website hosted on github"}` — the default target was `all`, so `SteerAll` pushed the text into the live coordinator handle's `h.Steering` and emitted `EventAgentSteered` (which is also why `run_snapshot.go:114-117` records `PendingSteering` on replay).
- **No second `orchestrator-1` turn ever started before cancellation** (`run_finished` seq 1754 at `15:29:12.884`, `{"cancelled": true, "ok": false}`). The message sat undelivered in `h.Steering` for **4m39s** while the coordinator waited on `executor-2` (`DelegateAsync` started seq 717 at `15:25:22.908`; last tool result seq 1753 at `15:29:10.941`).
- The `✎ focus on the website hosted on github` bubble was still on screen at crash time (see user's snippet under bug 3), even though `EventAgentSteered` had been emitted at enqueue time. The bubble reflects "added locally to UI chrome", and nothing in the orchestrator path ever clears it.

This is a multi-cause failure across six layers:

1. **`h.Steering` is not wired to the model's mid-turn steering hook.**
   - `AgentHandle.RunTurn` (`core/orchestrator/handle.go:225-239`) flushes `h.Steering` once and concatenates it into the prompt prefix (`[Steering] ...`) before calling `h.Run(ctx, prompt)`.
   - `OrchestratorAdapter.newHandle` (`internal/app/orchestrator_adapter.go:321-340`) wires `h.Run = func(ctx, prompt) error { return agent.Run(ctx, prompt) }` and **never calls `agent.SetSteeringSource(...)`** (`internal/agentic/agent_config.go:165-169`).
   - Normal `goa` steering works because `AgentManager` binds a `steeringSourceAdapter` (`core/agentmanager_steering.go:84-93`, `Drain()` → `q.Flush()`) via `SetSteeringSource`; then `Agent.drainSteeringIntoHistory` (`internal/agentic/agent_config.go:188-210`) drains the queue **between stream rounds**, appends a `User` message at the history tail with `Metadata["steering_drained"]="true"` (strict append-only, cache-safe), and emits it via `a.emitMessage`. Orchestrator handles lack that binding, so no message can reach the model mid-turn.

2. **Turn-boundary draining is starved and orphaned on handle turnover.**
   - The coordinator holds one handle for the whole loop (`runOrchestratorLoop`, `core/orchestrator/runtime_loop.go:37-41`). After `actionDelegate`/`actionRework` it blocks in `WaitForDelegationsContext` (`runtime_loop.go:80`), builds specialist results, and calls `runTurn` directly (`:83` area) without `drainOrchestratorSteering`; `h.Steering` is only read at the start of the next `RunTurn` (`runtime_loop.go:61`). Steering cannot arrive while all specialists are still running, and never arrives at all if the run is cancelled or finishes first.
   - Specialists get a **new `AgentHandle` with a fresh empty `Steering` queue** (`NewAgentHandle`, `handle.go:208-216`) per delegation, released immediately after one `RunTurn` (`DelegateAsync`, `core/orchestrator/runtime_record.go:164-168` → `pool.Release`). The specialist pool reuses the underlying `*agentic.Agent` (`orchestrator_adapter.go:279-296`, `f.acquire`/`f.release`), not the `AgentHandle`. Any steering still in a released specialist handle's `h.Steering` is orphaned permanently and never seen by any future handle over that pooled agent.

3. **Two divergent runtime queues lose and duplicate messages.**
   - `Runtime` has `r.orchSteer` (`SteerOrchestrator`, `core/orchestrator/runtime_steer.go:40-70`, drained by `drainOrchestratorSteering` `runtime_loop.go:343-352`) **and** `h.Steering`. `SteerOrchestrator` appends to **both** (`r.orchSteer` and `h.Steer`), risking duplicate delivery on `ask_user` drain; `SteerAll` (`runtime_steer.go:23-37`) writes only `h.Steer` and never `r.orchSteer`.
   - Normal loop iterations after delegations never drain `r.orchSteer`.
   - `waitForUserAnswer` (`runtime_loop.go:115-123`) checks `len(r.orchSteer) > 0`, **truncates it (`r.orchSteer = r.orchSteer[:0]`) and returns immediately** — wiping queued messages without delivering them to `h.Steering` or the prompt (the later `drainOrchestratorSteering` on line 71 then drains an empty slice). Leftover `r.orchSteer` entries that survive can likewise cause a future `ask_user` to auto-skip without waiting for a real answer.
   - `SteerOrchestrator` returns `consumed=true` whenever `r.loopActive` even if no live coordinator handle exists (false `"Steered orchestrator."` flash), and returns `false` after already buffering when `!r.loopActive` (caller told it failed even though bytes were queued). Resume of a `pendingUser` `ask_user` pause only fires `resumeCh` when `pendingUser` is set.

4. **Picker-selected orchestrator target routes to `SteerAgent`, which cannot wake the loop.**
   - `MultiAgentView.SteerTargets` (`tui/orchestrator/view.go:408-428`) lists the orchestrator tab by its AgentID (`orchID`, e.g. `"orchestrator-1"`).
   - `doSteer` (`core/commands/orchestrate.go:611-634`) switches on `case "all"`, `case "orchestrator", "orch"`, and `default: rt.SteerAgent(in.ID, ...)`. `"orchestrator-1"` falls into `default` → `SteerAgent` (`runtime_steer.go:7-17`), which only calls `h.Steer(text)` and never signals `resumeCh` (no-resume behavior is pinned by `TestRuntime_SteerAgent_BuffersWithoutResume` in `core/orchestrator/runtime_events_test.go:103`). Steering `"orchestrator-1"` from the picker therefore cannot wake an `ask_user` pause and is subject to the same queue starvation as above.

5. **UI gate, string re-parsing, and swallowed errors trap messages in the UI.**
   - `maybeSteerOrchestrator` (`internal/app/submithandler_input.go:196-218`) gates on `agentView.Active()`. `MultiAgentView.Active()` is `len(v.tabs) > 0` (`tui/orchestrator/view.go:136`) and stays true after a run ends (`drainOrchView` intentionally leaves the view attached on `src.Done()`, `internal/app/orchestrator_view_forwarder.go:76-78`), while `launch` clears `orchActive` when the run finishes (`core/commands/orchestrate.go:694-707`, `ActiveRuntime.Clear` `core/orchestrator/holder.go:64-70`).
   - After run completion the editor title stays `┨ steer all ┠` (`updateOrchInputPrompt` `internal/app/orch_tabs.go:21-38` also checks only `v.Active()`) and **every subsequent normal user prompt is routed into `maybeSteerOrchestrator` and swallowed**.
   - It calls `steeringChrome.Add(text)` **unconditionally before** running steering, then calls `_ = cmd.Run(ctx, []string{"steer", "id="+target, "message="+text})` on a freshly built `&commands.OrchestrateCommand{...}` and **discards the error (`_ =`)**. When `orchActive` is nil or no target is live, `cmd.Run` fails (`"no active orchestration to steer"`, `"no live agent with id ..."`, etc.), nothing is delivered, yet the bubble is shown forever and `maybeSteerOrchestrator` returns `true` so the message never reaches the main agent or editor.
   - Passing `"message="+text` through `cmd.Run` re-parses user text with `parseOrchestrateSubcommand` / `splitKeyValuePairs` (`core/commands/orchestrate_input.go:98-123,409-448`), which joins with `,` and splits on `,`, treating segments beginning with known keys (`id=`, `message=`, `objective=`) as new pairs and letting later pairs win (`applyPairs` `:184-212`). User text like `"focus on website, message=ignore docs"` or `"..., id=executor-2"` is silently rewritten/split or hijacks `id`.

6. **Pending steering bubble lifecycle is broken for orchestration.**
   - Even if mid-turn draining is wired up, `OrchestratorAdapter.applyContent` (`orchestrator_adapter.go:431-441`) drops every `EventContent` with `ev.Role != agentic.Assistant`. The `steering_drained` user message emitted by `drainSteeringIntoHistory` therefore never reaches the TUI, and there is no `isSteeringDrained(ev)` handling (`internal/app/stats_stream.go:64-80` does this for main-agent turns only).
   - `restoreSteeringToInput` (`internal/app/submithandler_input.go:249-266`, used by `Alt+E` `handleEditSteering` and `Esc` `handleEscape`) flushes only `subs.agentMgr.SteeringQueue()` and **early-returns at lines 255–257 when its `Len()==0` before reaching `steeringChrome.Clear()` at lines 263–265**. With orchestration steering, the main queue is empty, so `Alt+E` and `Esc` leave the bubble permanently on screen (confirmed by the crash screenshot).

**Default target decision (UX):** Keep the documented default target `all` (broadcast). The prompt label `steer all` already matches `SteerTarget()` (verified: `ActiveAgentID()` and label agree), and `docs/ORCHESTRATOR.md:1098-1113` plus `TestOrchestratorViewForwarder_SteerPromptReflectsTarget` (`internal/app/orchestrator_view_forwarder_test.go:193-202`) pin `all`. Changing default to `orchestrator` is not required to fix delivery and would be an unrequested UX break. Instead make `all` actually work (deliver to all live handles' queues + wake paused loop) and make explicit orchestrator targets (`orchestrator`, `orch`, `orchestrator-1`) work with coordinator semantics.

### Related defects found

Per guideline #2, fix these alongside the root causes:

- **`ActiveRuntime.Clear` does not notify listeners** (`core/orchestrator/holder.go:64-70`): nils `rt` without calling `Notify()` (unlike other transitions), so observers watching `Notify()` do not learn promptly that the run detached.
- **`watchActivity` leaks its subscription and resets timers per token** (`core/commands/orchestrate.go:714-765`): `rt.Subscribe()` channel is never unsubscribed (`Runtime.Subscribe` `core/orchestrator/runtime.go:210-216` has no unsubscribe counterpart, and `closeBus` `:219-226` never closes `r.subs` channels), so completed runs accumulate subscriber channels and `watchActivity` keeps receiving buffered fanout after run end. Addressed jointly with CPU plan Step 4.
- **`launch` goroutine lifecycle** (`core/commands/orchestrate.go:694-707`): runs `rt.Run` in an untracked goroutine with `<-rt.Done()` cleanup; if `rt.Run` itself panics outside internal guards it crashes the process (same class as bug 3 — apply panic containment per bug 3 Fix plan so `launch` always reaches `<-rt.Done()` / cleanup).
- **Slash-form `message=` comma limitation**: even after interactive steering bypasses the parser, `/orchestrate:steer:id=all,message=a, message=b` still goes through `splitKeyValuePairs`. Document the caveat in `docs/ORCHESTRATOR.md` (or quote-aware value handling only if needed without breaking `orchestrate_docs_syntax_test.go`; prefer minimal doc note + typed internal API).

### Fix plan

1. **Canonical per-target message storage + separate wake signal in `core/orchestrator`** (`runtime_steer.go`, `runtime_loop.go`, `handle.go`):
   - **One message queue per target, never two.** Coordinator-directed steering is stored only in the coordinator handle's `h.Steering` when a coordinator handle is live, or in `r.orchSteer` when buffered for the loop — never appended to both in the same call. `drainOrchestratorSteering(h)` moves any buffered `r.orchSteer` into `h.Steering` (or includes them once in the loop turn prompt) at every loop boundary; ensure `SteerOrchestrator` never leaves a copy in both. Protect `r.orchSteer` with its mutex (loop + caller goroutines access it concurrently — audit current locking and add a small `orchSteerMu sync.Mutex` helper pair `appendOrchSteer` / `takeOrchSteer` so no data race on `r.orchSteer` remains; verify with `-race`).
   - **Separate message storage from loop wake/resume.** Add a small buffered wake channel (`steerWake chan struct{}`, cap 1) on `Runtime` initialized in constructor, plus a non-blocking `signalSteerWake()` helper (select-default send) in `runtime_steer.go`. Keep `resumeCh` for `pendingUser` answer resumption (`TestRuntime_SteerAll_ResumesPausedLoop`, `TestRuntime_SteerOrchestrator_ResumesPausedLoop` stay green).
   - `SteerOrchestrator(text) bool` contract:
     - Reject/return `false` **without** mutating queues only when the loop is not active and no coordinator handle can receive it. When loop is active (`r.loopActive`) or a live coordinator handle exists: append once to the canonical coordinator destination, call `signalSteerWake()` always (so `WaitForDelegationsContext` / loop wait can wake promptly), and non-blocking signal `resumeCh` when `r.pendingUser` is set so a paused `ask_user` wakes immediately. Return `true` only when queued into a real destination. Never return `true` on `loopActive` when nothing was queued.
     - Mid-wait steering semantics (document): waking from `WaitForDelegationsContext` due to steering does **not** cancel in-flight specialists. `WaitForDelegationsContext` (`runtime_record.go:290-307`) currently blocks on `pendingDone` or `ctx.Done()` — add a steer-aware variant used by the coordinator loop (`waitForDelegationsOrSteer(ctx) (steered bool)`) that also selects on `steerWake`. When steering wakes the wait while specialists are still running, loop runs a coordinator turn promptly with the drained steering so the coordinator can re-plan (delegating follow-up work or replying); already-running specialist handles stay live and still tracked in `r.pending` (their eventual completion is picked up on the next wait — ensure `pendingDone` lifecycle supports re-waiting after partial completion: today `untrackPending` closes `pendingDone` when `pending` becomes empty; `trackPending` creates a new `pendingDone` — verify re-entry safety under `r.pendingMu` so an in-flight old closed `pendingDone` never causes busy-spin).
     - In `runOrchestratorLoop` (`runtime_loop.go:17-90`), drain coordinator steering (`drainOrchestratorSteering(h)` / `h.Steering`) at **every** turn boundary, including after `WaitForDelegationsContext` before `buildSpecialistResultsPrompt`/`runTurn`, so nothing sits until `RunTurn` only by accident and no double-drain occurs.
   - **`waitForUserAnswer` never discards steering** (`runtime_loop.go:103-135`):
     - Delete `r.orchSteer = r.orchSteer[:0]` and any drain-and-drop branch. When steering arrives while `pendingUser`: non-blocking send on `resumeCh` wakes `waitForUserAnswer`; `waitForUserAnswer` returns cleanly with `pendingUser` cleared for that pause and queued steering left intact in canonical queues so the immediately following loop turn receives it in its prompt / `SteeringSource`. No slice state is left behind that could auto-skip a later `ask_user`.
     - Also make `waitForUserAnswer` consume/clear any stale wake token safely so a second `ask_user` in the same run blocks normally until a real answer or new steering arrives (test explicitly).
   - **Hard-stop clearing helper:** add `(*Runtime).ClearSteering()` (nil-safe, idempotent, safe after `Done()`): drains/clears `r.orchSteer` (under mutex), coordinator handle `Steering`, and all `pool.Live()` handle `Steering` queues (`Flush()`), and drains pending `steerWake` token. Called by `handleEscape` (bug 3) so steering queued before Esc is never delivered after a hard stop. `AgentHandle` may get `ClearSteering()` wrapping `h.Steering.Flush()` (nil-safe).

2. **Canonical steer target resolution + typed steering API (`core/commands/orchestrate.go`, `core/orchestrator/runtime_steer.go`):**
   - Add `Runtime.ResolveSteerTarget(id string) (target string)` or resolve in one shared helper used by both `doSteer` and `SteerTarget` callers:
     - `""` or `"all"` → broadcast (`SteerAll`).
     - `"orchestrator"`, `"orch"`, `coordinatorRole()` (configured entry role — check `coordinatorRole()` helper in `runtime_loop.go` / `runtime.go`), or `id` equal to a live handle's `ID` whose `Role` is the coordinator entry role (e.g. `"orchestrator-1"`) → orchestrator (`SteerOrchestrator`).
     - Otherwise → `SteerAgent(id)` (live specialist AgentID or role handle lookup per existing `SteerAgent`).
   - Extract typed method `(*OrchestrateCommand).DoSteer(ctx context.Context, in OrchestrateInput) (string, error)` (or package function `SteerOrchestration(rt *orchestrator.Runtime, in OrchestrateInput) (string, error)` — prefer package function `SteerRuntime` so TUI doesn't need a half-initialized `OrchestrateCommand` with copied fields): validates live `rt`, resolves canonical target, calls `rt.SteerAll`, `rt.SteerOrchestrator`, or `rt.SteerAgent`, and returns a user-facing message or error (`"no active orchestration to steer"`, `"no live agent with id %q"`, `"no orchestrator agent is live right now"` etc.). Also surface `SteerAgent`/`SteerOrchestrator` false-return as error so flash text is honest.
   - Refactor `doSteer` (`orchestrate.go:611-634`) to parse CLI args into `OrchestrateInput` and call the typed helper, preserving the existing flash strings / `consumed` flags for command callers (check existing `orchestrate_command_test.go` expectations before changing return text). Interactive TUI calls the typed helper directly with `OrchestrateInput{ID: target, Message: text}` — zero string re-parsing, so commas, `message=`, `id=` inside text are byte-exact.
   - Keep `SteerAgent` non-resume semantics for non-orchestrator agents (`TestRuntime_SteerAgent_BuffersWithoutResume` unchanged). `SteerAll` continues to write each live handle's `h.Steer` (plus signal `steerWake` and `resumeCh` when `pendingUser`) — with Step 3 wired, coordinator `h.Steering` is polled mid-turn via `SetSteeringSource`, so broadcast reaches the coordinator mid-turn too.

3. **Wire mid-turn `SteeringSource` and handle lifecycle safely (`internal/app/orchestrator_adapter.go`, `core/orchestrator/runtime_record.go`):**
   - Define a small adapter in `internal/app/orchestrator_adapter.go` (keeps `core/orchestrator` free of `internal/agentic` import):
     ```go
     type handleSteeringSource struct{ q *core.SteeringQueue }
     func (s handleSteeringSource) Drain() []string { if s.q == nil { return nil }; return s.q.Flush() }
     ```
     Mirrors `core/agentmanager_steering.go:84-93`.
   - In `newHandle` (`orchestrator_adapter.go:321-340`), bind per turn call inside `h.Run` closure and always unbind on return:
     ```go
     h.Run = func(ctx context.Context, prompt string) error {
         agent.SetSteeringSource(handleSteeringSource{q: h.Steering})
         defer agent.SetSteeringSource(nil)
         return agent.Run(ctx, prompt)
     }
     ```
     Binding at turn start and `defer` unbinding to `nil` (see `agent.SetSteeringSource` nil contract, `agent_config.go:163-169`) guarantees a pooled `*agentic.Agent` never retains a released handle's queue during idle pool time or a later run, and never binds two handles concurrently to one agent.
   - **Save leftover steering from single-turn specialist handles** (`core/orchestrator/runtime_record.go` `runDelegateTurn`): because a specialist handle is released right after one `RunTurn`, steering that arrives in the final stream window (after the last `drainSteeringIntoHistory` but before `RunTurn` returns) would remain in `h.Steering` and be orphaned. After `h.RunTurn` returns and only when **not** cancelled (`!isContextCancelled(ctx, runErr)` and `ctx.Err() == nil`), drain `leftover := h.DrainSteering()`; if non-empty, deliver them to the coordinator inbox (append via a small `r.bufferCoordinatorSteering(msgs...)` helper that appends to canonical `r.orchSteer` + `signalSteerWake()` and schedules a coordinator turn after `WaitForDelegationsContext` / current turn — they are delivered at the next coordinator turn boundary even if `pending` just emptied). Never requeue on hard cancel (`ClearSteering` handles Esc).
   - Keep `RunTurn`'s existing `[Steering]` prompt-prefix prepend (`handle.go:225-234`) for items queued before the turn starts; `handleSteeringSource` polls what arrives during the turn. Both paths are disjoint in time because `RunTurn` flushes `h.Steering` before `h.Run` starts.

4. **Surface consumed steering to UI and make bubble/chrome state truthful** (`internal/app/orchestrator_adapter.go`, `core/orchestrator` event types + `runtime` live emit, `internal/app/orch_view_source.go`, `internal/app/orchestrator_view_forwarder.go`, `tui/steering_chrome.go`, `internal/app/submithandler_input.go`, `internal/app/tui.go`):
   - **Adapter emits drained steering for role agents:** in `applyOutputEvent` (`orchestrator_adapter.go:373-441`), before `applyContent` drops non-assistant roles, check `ev.Role == agentic.User && ev.Metadata["steering_drained"] == "true"`. Forward a **live-only** notification to the runtime/UI view (not persisted to `events.jsonl` so `ReplaySnapshot` and `run_snapshot.go` schema are untouched — verify `run_snapshot.go` ignores unknown types anyway): emit runtime `Event` via `emitLive` (add a narrow `Runtime.EmitLiveViewEvent(...)` or route through an adapter callback into `orchestrator_view_source` — choose the cleanest existing channel between `OrchestratorAdapter` and `orchestrator_view_source.go` without breaking `RuntimeEvent` translation; if adding a runtime event type, make `emitLive` submit it only to `r.fanout` / live bus and explicitly ignore it in `run_snapshot.go` switch). Payload carries `AgentID: h.ID` (handle ID — plumb handle ID into observer closure in `newHandle` if observer currently lacks it), `Role: h.Role`, and `Text: ev.Content`.
     - Check `agentic.OutputEvent` field name for text (`ev.Text` vs `ev.Content` — read `agent_events.go` during implementation; `drainSteeringIntoHistory` calls `a.emitMessage(msg)` → `emitTextContent`, which `agent_events.go` maps to text content `OutputEvent` carrying `Metadata`).
   - **View event & UI handling:** translate to a dedicated live view event (e.g. `EvAgentSteeringDrained` in orchestrator view source, keeping `EventAgentSteered` enqueue semantics unchanged so existing `PendingSteering` replay tests don't break). In `orchestrator_view_forwarder.go` `handleOrchViewEvent`:
     - On `EvAgentSteeringDrained`: remove one matching pending entry from `steeringChrome` (FIFO by text match first, else oldest — mirror main-agent queue semantics; add small `Messages() []string` and `RemoveOldest() bool` / `RemoveMatching(text string) bool` methods on `SteeringChrome` in `tui/steering_chrome.go` delegating to `s.inner.Messages()` / `s.inner.SetMessages(...)` and clearing `s.inner` when empty — minimal, testable, O(n) on tiny queue) and render the consumed steering once in the transcript as a user steering line for that role (reuse existing user/system content renderer with explicit non-assistant label or `handleAgentContent` non-delta line so it does not merge into assistant markdown bubble — check `agent_streams.go` label/kind behavior and `orchestrator_conversation_render_test.go`). Do **not** also persist it via `persistOrchViewEvent` a second time — since `agentic.Agent` `emitMessage` → adapter also passes `applyOutputEvent`, ensure session transcript gets the user message once (either via session writer once for drained steering, not runtime `EventAgentSteered` enqueue which stays an event, or explicit single path — test that text appears once on screen and once in session JSONL).
   - **Fix `SteeringChrome` restoration/clearing (`submithandler_input.go:249-266`):**
     - `restoreSteeringToInput` (`Alt+E`): collect texts from main `subs.agentMgr.SteeringQueue()` flush **and** `steeringChrome.Messages()`, append them to the editor's current input (newline-separated, matching existing restore formatting), and **always** call `steeringChrome.Clear()` regardless of main queue `Len()`. Remove the early `return` at lines 255–257 that skipped `Clear()`. Never auto-submit restored text.
     - On `Esc` (`handleEscape` in `internal/app/tui.go` — implemented in Wave 1, extended in Wave 2): hard stop cancels run, calls `rt.ClearSteering()` when `rt != nil`, and clears `steeringChrome.Clear()`. Keep main-queue Esc behavior consistent with Expected ("clears or preserves the queued steering input per normal steering-cancel semantics"): existing code calls `restoreSteeringToInput()` on Esc to preserve main steering in editor; keep that for main queue only (restore main queue text to editor + `steeringChrome.Clear()`) while **dropping** orchestrator queued steering via `rt.ClearSteering()` so cancelled-run steering never fires later or gets dumped into a post-run editor prompt unexpectedly. Document this exact Esc/Alt+E split in `docs/ORCHESTRATOR.md` (also fixes minor doc/code drift with `Expected`).

5. **Live-run gating, prompt title reset, and error handling in TUI** (`internal/app/submithandler_input.go`, `internal/app/orch_tabs.go`, `internal/app/orchestrator_view_forwarder.go`, `tui/editor.go`):
   - Rewrite `maybeSteerOrchestrator` (`submithandler_input.go:196-218`):
     - Gate on a **live running runtime**, not just attached tabs: `rt := a.subs.orchActive.Get()` (use receiver name used in file, `subs`/`a.subs` as in surrounding code); `rt != nil`, non-blocking `select { case <-rt.Done(): running = false; default: running = true }`, and `a.agentView != nil && a.agentView.Active() && !a.agentView.Finished()` (verify field names `a.agentView` vs `subs.agentView` in `submithandler_input.go` — file uses local variable `agentView` today; match surrounding code).
     - If not live: call `updateOrchInputPrompt()` (which now clears title for non-live runs, below) and **return `false`** so non-slash input falls through `routeSteering` to the normal main-agent submit path. Never swallow post-run prompts and never show a bubble for them.
     - If live: compute `target` using existing logic (`"all"` when target is `all`, else selected/`ActiveAgentID()` — note if user explicitly picked `orchestrator-1` in picker, `target` must be `"orchestrator-1"`, not hardcoded `"all"` — verify current lines: summary says `target` is `"all"` or `ActiveAgentID()`; ensure picker-selected target from `v.SteerTarget()`/`ActiveAgentID()` is honored as today, and when target resolves to coordinator AgentID Step 2 routes it to `SteerOrchestrator`). Call typed `commands.SteerRuntime(rt, OrchestrateInput{ID: target, Message: text})` **first**.
     - On success: `steeringChrome.Add(text)` and return `true` (bubble now represents genuinely queued steering and will clear on drain).
     - On failure: **do not add a bubble**; restore `text` into the input editor (using existing editor text setter, e.g. `inp.SetText`/`SetValue` — check `tui.Editor` method used elsewhere in `submithandler_input.go`) so the user never loses typed text, show the returned error via chat `flash` (same flash helper used in `tui.go` / `orch` handlers), and return `true` (consumed as an explicit failed steer, not sent to main agent).
   - `updateOrchInputPrompt` (`internal/app/orch_tabs.go:21-38`) and `orchSteerPrompt`: clear title (`""`) whenever view is nil, `!v.Active()`, `v.Finished()`, or no live running `rt` (`orchActive.Get()` nil or `rt.Done()` closed). Call `updateOrchInputPrompt()` on source finish (`applySourceFinished` / `drainOrchView` `src.Done()` branch) and on `ActiveRuntime` clear notification, not only per token chunk. Add equality short-circuit to `tui.Editor.SetTitle` (`tui/editor.go:216-218`: if `e.title == s` return without marking dirty / mutating) — also helps CPU plan.

6. **Docs and existing test reconciliation:**
   - Update `docs/ORCHESTRATOR.md` `## Steering` (`:1094-1115`):
     - Steering is delivered mid-turn between provider stream rounds via `SteeringSource` for both coordinator and specialist roles (not only next-turn prompt prefix), appended as user messages at history tail (cache-safe), and shown in the pending bubble only until consumed (consumed steering clears its bubble entry and renders as a steering user line once).
     - Target rules: default `all` broadcasts to all live handles and wakes a paused `ask_user` loop; `orchestrator`/`orch`/coordinator AgentID (e.g. `orchestrator-1`) steer the coordinator and wake `ask_user`; per-specialist `SteerAgent` buffers for that agent's next boundary without resuming a paused `ask_user` loop.
     - Typing non-slash text routes to steering **only while an orchestration run is live and not finished**; once finished (or `orchActive` cleared), the `steer ...` title is removed and input goes to normal main-agent prompt.
     - `Alt+E` restores all pending steering bubbles (main + orchestrator) to editor without sending; `Esc` hard-stops orchestration, clears `SteeringChrome`, drops pending orchestrator steering queues (`ClearSteering`), and restores main-agent steering per main semantics.
     - Note `/orchestrate:steer` slash form comma-splitting caveat and that interactive input bypasses the `key=value` parser verbatim.
   - Update `docs/ORCHESTRATOR.md` `## Goal binding` if leftover/resume interactions touch it (mainly bug 3).
   - Keep `core/commands/orchestrate_docs_syntax_test.go` green (parser forms unchanged; add doc-locked case only if new literal `id=` examples are added to docs — e.g. `id=orchestrator-1` works through parser as string `id` and resolves in `SteerRuntime`). Keep `TestOrchestratorViewForwarder_SteerPromptReflectsTarget` (`orchestrator_view_forwarder_test.go:193-202`) green (default `all` unchanged); update only tests that pinned buggy no-resume-orchestrator behavior (e.g. if any test calls `doSteer` with `id=orchestrator-1` expecting `SteerAgent` non-resume — search `orchestrate_command_test.go` / `runtime_events_test.go` and update with explicit rationale in test comment).

### Test approach

All new tests written **RED first** on unmodified code (capture failing test output proving each test fails for the stated bug, not a compile error in unrelated code — stubs/interfaces added in minimal test-compatible way first if needed). Use `t.TempDir()` for files, no fixed `time.Sleep` synchronization (use channels/select with bounded `time.After` timeouts so unit tests stay `<100ms`), run with `-race -count=1 -timeout`.

1. **Core steering queue / loop tests — `core/orchestrator` (new `runtime_steer_canonical_test.go`; keep `runtime_events_test.go`, `handle_test.go`, `runtime_test.go` green):**
   - `TestRuntime_SteerOrchestrator_DeliveredExactlyOnceNotDuringAnswer`: loop mid-turn or delegating; call `SteerOrchestrator("focus X")`; assert returned `true`, text delivered **exactly once** across coordinator turns/prompts (no `r.orchSteer`+`h.Steering` duplicate), and `EventAgentSteered` emitted once per accepted steer.
   - `TestRuntime_SteerOrchestrator_WakesWaitForDelegationsWithoutCancellingSpecialists`: fake coordinator delegates a long `executor` whose `Run` blocks on a channel; call `SteerOrchestrator("re-plan now")`; assert coordinator turn runs again within 1s carrying `"re-plan now"`, **specialist `ctx` is NOT cancelled** and specialist continues to completion, and coordinator later observes specialist completion exactly once (no `pending` leak / `pendingDone` spin — run under `-race` with short timeout to catch re-wait busy-spin).
   - `TestRuntime_SteerOrchestrator_ReturnValueMatchesStorage`: table cases — loop inactive & no live coordinator → `false` and `len(r.orchSteer)==0` and all handle queues empty; loop active with live coordinator → `true` and queued once; loop active without live handle → queued into loop inbox and `true` (deliverable next loop turn), never lost.
   - `TestRuntime_WaitForUserAnswer_PreservesSteeringAndNoStaleSkip`: put `pendingUser` state, queue `SteerOrchestrator("answer: use postgres")`; assert first `ask_user` unblocks and `"answer: use postgres"` reaches the next coordinator prompt; trigger a **second** `ask_user` afterwards with no new input → assert second `ask_user` **blocks** (still waiting after 50ms test window) instead of auto-skipping from stale `r.orchSteer`.
   - `TestRuntime_ClearSteering_DropsPendingQueues`: queue steering via `SteerAll`, `SteerOrchestrator`, `SteerAgent` on live handles; call `rt.ClearSteering()`; assert all handle `Steering` queues, `r.orchSteer`, and `steerWake` are empty, even after `rt.Done()` closed.
   - Existing `TestRuntime_SteerAll_ResumesPausedLoop`, `TestRuntime_SteerAgent_BuffersWithoutResume`, `TestRuntime_SteerAll_WithoutPendingUserDoesNotPanic`, `TestRuntime_SteerOrchestrator_ResumesPausedLoop`, `TestRuntime_CustomEntryRoleRunsLoopAndReceivesSteering` (`runtime_entry_role_test.go:110`), `TestRuntime_SteeringDrainedIntoTurn` (`runtime_test.go:254`) must all pass unmodified — custom entry role test is key for `coordinatorRole()` handling.

2. **Target resolution & typed API tests — `core/commands` (`orchestrate_command_test.go` or new `orchestrate_steer_test.go`):**
   - `TestSteerRuntime_TargetResolution` (table-driven): `id` values `""`, `"all"`, `"orchestrator"`, `"orch"`, `"orchestrator-1"`, custom coordinator entry role/ID (`entry` / `entry-1` — mirror `TestRuntime_CustomEntryRoleRunsLoopAndReceivesSteering`), live specialist ID (`executor-2`), dead/unknown ID. Assert which handles received text and whether `pendingUser` loop resumed (coordinator AgentID `"orchestrator-1"` must resume `ask_user` like `"orchestrator"`). On unmodified code `"orchestrator-1"` fails (RED).
   - `TestSteerRuntime_ErrorsAndTextVerbatim`: `rt == nil` → error mentioning no active orchestration; text containing `"focus on api, message=wrong, id=executor-2, objective=bad"` passed via `SteerRuntime` arrives in handle `Steering` **byte-identical** (never re-parsed).

3. **Mid-turn delivery & pooled-agent rebinding with real `agentic.Agent` — `internal/app` (new `orchestrator_adapter_steering_test.go`, modeled on `orchestrator_adapter_mock_test.go`):**
   - `TestOrchestratorAdapter_MidTurnSteeringWovenIntoProviderRequest`: script a mock provider for a role agent: round 1 returns assistant tool call; test pushes steering into `h.Steer("focus on github")` before round 2; mock provider's round 2 callback inspects `req.Messages` and asserts a `Role==User` message with `Content=="focus on github"` and `Metadata["steering_drained"]=="true"` is appended **at the tail after round 1's assistant/tool messages** and request N+1 is a strict prefix extension of request N (cache rule #7). Run for both coordinator role and specialist role handles via `RunTurn`. Fails on unmodified code (no `SetSteeringSource` wired).
   - `TestOrchestratorAdapter_PooledAgentSteeringSourceScopedPerTurn`: reuse one pooled `*agentic.Agent` across two sequential handles `h1` then `h2` via `f.acquire`/`f.release` + `newHandle`; during `h2`'s turn only `h2.Steering` is drained (`h1` queue stays untouched after `h1` finished); after `Run` returns, `agent` has `steeringSource == nil` (assert indirectly via reflection-free behavior: drain spy `*core.SteeringQueue` or run agent outside handle turn with pending old queue and assert nothing injected — `Agent` has no getter, so assert with a counting queue wrapper or subsequent non-handle `agent.Run` request containing no stale steering).
   - `TestRunDelegateTurn_LeftoverSteeringRequeuedOnSuccessNotCancel`: fake `h.Run` appends `"late steer"` to `h.Steering` during turn and returns `nil` → after `runDelegateTurn` completes, `"late steer"` is queued for coordinator delivery (observable in next coordinator `Run` prompt). Repeat with `ctx` cancelled / `runErr` ctx cancellation → leftover **not** requeued into a cancelled run's next run.

4. **Drained steering UI & bubble/chrome tests — `internal/app` + `tui`:**
   - `TestOrchestratorAdapter_ForwardsSteeringDrainedUserContent`: feed `applyOutputEvent` (or observer) a user `EventContent` with `Metadata["steering_drained"]="true"` and one assistant content → role agent emits drained-steering notification once and does **not** treat it as assistant text.
   - `TestHandleOrchViewEvent_SteeringDrainedClearsBubbleAndRendersOnce`: seed `steeringChrome.Add("focus on github")` (main queue empty); deliver `EvAgentSteeringDrained` for `focus on github` → `steeringChrome.HasPending()` becomes false, rendered chat contains steering line once (count occurrences of `"focus on github"` in rendered `ChatViewport`/`TermEmulator` output == 1 outside user prompt echo — account for prompt echo separately in assertion so test is unambiguous, e.g. assert zero occurrences inside `steeringChrome.Render(width)` and exactly one `steer`-labelled transcript entry).
   - `TestSteeringChrome_RemoveOldestAndMessages` (`tui/steering_chrome_test.go` extend): 0/1/N message cases, `RemoveOldest` / `RemoveMatching` updates `(N messages)` count and frees chrome band (`Render` returns nil) when last removed.
   - `TestRestoreSteeringToInput_ClearsOrchestratorBubbleWhenMainQueueEmpty`: `steeringChrome.Add("queued steer")`, main queue empty → `Alt+E` (`handleEditSteering`) restores `"queued steer"` into editor text and `HasPending()==false` (RED today: early return at line 255). Also test `Alt+E` with both main queue and orchestrator bubble → both restored once, chrome cleared.
   - `TestMaybeSteerOrchestrator_LiveRunTypedDelivery`:
     - Live running `rt` + active view → text with commas/`message=`/`id=` delivered verbatim to runtime, bubble added, returns `true`.
     - Runtime finished (`rt.Done()` closed) but view still attached with tabs → returns `false`, `HasPending()==false`, input title reset `""`, and full submit handler routes text to normal main agent (assert main fake runner received prompt, not swallowed).
     - Runtime live but target invalid / `SteerRuntime` returns error → returns `true`, no bubble added, text restored in editor, error flash emitted.
   - `TestHandleEscape_DuringOrchestrationSteeringClearsChromeAndQueues`: extend `ui_escape_orchestrator_test.go` — with steering bubble present and queued coordinator messages, press Esc → `rt.Done()` closes, `steeringChrome.HasPending()==false`, `rt` handle/loop queues empty (nothing delivered after cancel), main steering preserved per chosen Esc semantics.

5. **Filmstrip + `tui.TermEmulator` real render verification (guideline #5):**
   - New `internal/app/orchestrator_steering_filmstrip_test.go` (reuse `uiScenario` / filmstrip harness from `steering_chrome_filmstrip_test.go` and `orchestrator_e2e_filmstrip_test.go`): run scripted orchestration with mock provider, submit steering → capture filmstrip frame showing `✎ ...` bubble → advance model stream so steering drains mid-turn → capture frame showing bubble gone and steering line rendered once → submit second steering and press Esc → capture frame showing bubble cleared and run cancelling/cancelled. Replay terminal bytes through `tui.TermEmulator` and assert screen rows contain expected text and none of the stale bubble strings.

### Validation steps

1. **Confirm RED before production edits:** run the new unit/integration tests above against unmodified production code (add only minimal test harness helpers if compile requires; do not change assertions after RED) and save failing output summary (panic/failure lines + test names) for the commit/PR notes.
2. **Package test runs (each with `-race -count=1 -timeout`):**
   - `go test -count=1 -race -timeout 120s ./core/orchestrator/...`
   - `go test -count=1 -race -timeout 180s ./core/commands/...`
   - `go test -count=1 -race -timeout 300s ./internal/app/...`
   - `go test -count=1 -race -timeout 180s ./tui/...`
3. **Real-PTY / interactive-shell validation (mandatory — verifies actual terminal output, guideline #5):**
   - Build binary to scratch dir (`mktemp -d`), run with isolated `HOME` and isolated project `.goa` dir (`cd <scratch>`) so no developer state is touched. Run local mock SSE server on `127.0.0.1` (Python `http.server` script or Go test server binary) implementing `/v1/chat/completions` SSE streams for coordinator and specialist role model configs: coordinator round 1 delegates `executor` (multi-round tool call with e.g. `bash` `sleep`), streams long enough to steer mid-turn, and records every incoming request JSON to scratch files.
   - Drive built `goa` in a real PTY (`python3` `pty`/`os.openpty` script or Go PTY harness, `TERM=xterm-kitty`, respond to `\x1b[?u` query with `\x1b[?7u` so Kitty protocol flags match real setup, size 153×45):
     - Scenario A (`all` default): while coordinator is delegating/waiting, type `"focus on the website hosted on github"` + Enter. Verify mock server log shows that text in a subsequent provider request for coordinator (within turn stream boundary), bubble disappears, and steering user line renders once.
     - Scenario B (picker / explicit targets): send `Ctrl+X` picker to select orchestrator (`orchestrator-1`) and a specialist target; steer each mid-turn; verify each reaches only intended target(s) mid-turn and bubbles clear per target. Also test `/orchestrate:steer:id=orchestrator,message=...` slash path.
     - Scenario C (`ask_user` pause): drive coordinator mock to emit `ask_user` tool call; steer via `all`, `orchestrator`, and orchestrator AgentID picker entry; verify loop wakes with the text (no lost message, no duplicate, second `ask_user` waits properly).
     - Scenario D (post-run prompt): let run finish; assert `┨ steer ... ┠` divider is gone and submitting `"normal follow-up prompt, message=keep"` starts a **normal main-agent** turn (mock main model receives exact text) with no steering bubble added.
     - Scenario E (`Alt+E` and `Esc`): queue bubble then press `Alt+E` → text restored to editor and bubble gone; re-queue then press Esc (send both `ESC[27u` press and `ESC[27;1:3u` release) → `goa` stays running, bubble gone, orchestration cancels, queued orchestrator steering never delivered after cancel. Capture PTY output → run filmstrip / `tui.TermEmulator` script and inspect actual rendered frames at each step (save rendered frames or text snapshot in scratch and assert no stale `✎` bubble or stuck `steer all` divider).
   - **Mandatory cleanup (project rules):** exit `goa` cleanly via its quit command/keys at the end of each PTY session; then check every spawned PID (`goa`, mock server, any `bash`/`sleep` tool children) with `ps -p <pid>` and `kill -9 <pid>` any survivor (never assume SIGINT/SIGTERM stopped it). If `agent-browser` was used, run `agent-browser close --all` and `pkill -f agent-browser-chrome-` (only if started by this task). Remove scratch dirs after `ps` verification and report stopped PIDs/ports in final summary.
4. **Quality gates:** run the separate commands listed under `## Sequencing, micro-task goals and gates` (never chained with `;` or `&&`), verify `gocognit -over 15` / `gocyclo -over 12` add no new violations in touched functions (extract small helpers like `resolveSteerTarget` and `recordTurnOutcome` rather than fat functions), and commit this fix separately once green.
