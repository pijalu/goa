<!-- SPDX-License-Identifier: GPL-3.0-or-later -->
<!-- Copyright (C) 2026 Pierre Poissinger -->

# Closed: High CPU usage in orchestrator mode

**Status:** CLOSED — 2026-12-24 (`date +%F`).  
**Origin:** Moved from `bugs.md` (`# To fix`) — `## High CPU usage in orchestrator mode`. All ten micro-goals M1.1–M4.1 were marked `— **DONE**` and committed before archiving; final pre-archive and merged-tree verification passed before moving anything out of `bugs.md`.  
**Companion execution record:** [`bugs-execution-record.2026-12-24.md`](bugs-execution-record.2026-12-24.md) (`docs/archive/bugs-execution-record.2026-12-24.md`) — preserves `## Sequencing, micro-task goals and gates` (M1.1–M4.1 DONE entries, contracts, commit hashes, benchmark summaries) and the full final-verification evidence record.  
**Merged verification HEAD at sweep:** `66a7080be194594ed45be9b65e11269820aa45c2` (tree code identical to `0e6e670e` fix; `66a7080b` touched `bugs.md` only).

## Closure summary and fix commits

Wave 3 (M3.1 → M3.2 → M3.3 plus steer-wake completion follow-up `fe7b7a7d`) eliminated the primary mid-transcript full reset storm, secondary per-chunk quota/chrome/status/persistence overhead, durable store write storms and subscription/fanout lifecycle leaks. Verified with `-benchtime=3s` benchmarks and real-PTY `ps` measurements at each wave and again on the merged final tree in the combined Kitty PTY sweep.

| Unit | Fix commit | `bugs.md` tracking commit | Primary change |
|---|---|---|---|
| M3.1 | `6fd07baa29fd30942fce7ecfd420692f2089db8c` (`6fd07baa`) | `243fa30e3531130a018f46363197a4df660c16c2` (`243fa30e`) | Tail-only open segment rotation & O(1) `LastEntry()` identity-checked updates in `ChatViewport` (5 O(1) helpers); stops `growthAboveWindow` / `handleMidTranscriptEdit` per-chunk full resets (`0` samples in `handleMidTranscriptEdit`/`drawWindowResetScrollback` CPU profile after fix). |
| M3.2 | `0ba4f178efc1b54aa3ff8a686d4f8556c261e5c7` (`0ba4f178`) | `5d9f67aa8b2a83ce8a4a0bf59c427fed17eaad1e` (`5d9f67aa`) | Quota cache last-good on failure + non-blocking refresh, throttled footer/title/status chrome, O(1) tail-chunk persistence aggregation, `statusMsg` scoped to active set. |
| M3.3 | `710c44ecd88fcb9947f939306f59b3790ab64776` (`710c44ec`) | `13386cb64933db155be7194c37ca812ca2382c42` (`13386cb6`) | Durable store `bufio` batching with bounded flush, coalesced stream fanout, `Unsubscribe`/`closeBus` subscription lifecycle, `watchActivity` lifecycle bounds, sink goroutine panic containment. |
| Follow-up | `fe7b7a7d3b07ef3caed49aca5ce811f1ec213232` (`fe7b7a7d`) | `a2b4d919b7276045606f654fc61e411fa8437d04` (`a2b4d919`) | `pendingCompleted`/`resultsPromptCompleted` accounting so coalesced `RecordAgentMessage` + steer-woken plain-answer turn never drops completed specialist report (fixes flaky steer-wake race). |

### Benchmark progression (BenchmarkOrchestratorInterleavedStream, `-benchtime=3s`, Apple M4 Pro)

| Scenario | Metric | Pre-M3.1 baseline (`bugs.md`) | After M3.1 (`6fd07baa`) | After M3.2 (`0ba4f178`) | Final M3.3 (`710c44ec`) | Target |
|---|---|---:|---:|---:|---:|---:|
| `single_80` | `cpu_pct` / `term_kb_s` / `esc_3j` | 10.85 / 236.5 / 0 | 10.73 / 237.5 / 0 | 9.932 / 238.0 / 0 (`-count=3` median 9.92 / 238.1) | 9.547 / 231.8 / 0 | normal single unchanged, `esc_3j` 0 |
| `agents2_80` | `cpu_pct` / `term_kb_s` / `esc_3j` | 28.02 / 2227 / 16.0 | 13.22 / 145.1 / 0 | 12.17 / 142.4 / 0 (`-count=3` median 12.26 / 142.1) | 11.81 / 142.5 / 0 | `cpu_pct <25%`, `term_kb_s <500`, `esc_3j=0` — all met |
| `agents3_180` | `cpu_pct` / `term_kb_s` / `esc_3j` | 73.15 / 7810 / 61.0 | 15.59 / 175.3 / 0 | 14.45 / 174.4 / 0 (`-count=3` median 14.71 / 174.5) | 13.99 / 174.4 / 0 | `cpu_pct <30%`, `term_kb_s <800`, `esc_3j=0` — all met |

- CPU profile before → after M3.1: `handleMidTranscriptEdit` cumulative `2.42s` (`44.81%` of process CPU, with `drawWindowResetScrollback` `1.40s` / `25.93%` and `Scene.compose` `1.02s` / `18.89%`) → `0` samples (`0.00%`, well under `<5%` target); `drawWindowResetScrollback` `0` samples.
- Real-PTY end-to-end CPU progression (`ps -o %cpu=,time=` sampled every 1s over 10s steady window + CPU-time delta):
  - Before Wave 3 (`91b402bd`) → after M3.1 (`6fd07baa` measurement before M3.2): `before-orch` PID `84660` port `58162` `ps %cpu` `109.86` (`cpuTimePct` 109.97, `2379.4 KB/s`, `340` `\x1b[3J` post-init / `259` steady) → `after-orch` PID `86427` port `58182` `ps %cpu` `79.87` (`cpuTimePct` 80.96, `146.7 KB/s`, `0` `\x1b[3J`); `before-single` PID `83910` port `58154` `46.70`, `after-single` PID `85609` port `58174` `48.07`. (Smoke PIDs `66946` killed with SIGKILL after first-run wizard layout mistake, `72215`/`76386` clean `/quit` exit 0 — all `ps`/`pgrep`/ports verified and recorded in `6fd07baa`.)
  - Final M3.3 (`710c44ec`) four runs (all clean `/quit` exit 0, ports closed): `before-single` PID `22308` port `59236` `ps %cpu` `46.60` / `cpuTimePct` `47.29` / `193.1 KB/s` / `3J=0`; `before-orch` PID `22931` port `59246` `ps %cpu` `110.03` / `cpuTimePct` `111.55` / `2392.6 KB/s` / steady `3J=259` post-init `3J=335`; `after-single` PID `23756` port `59257` `ps %cpu` `45.85` / `cpuTimePct` `46.88` / `195.2 KB/s` / `3J=0`; `after-orch` PID `24378` port `59264` `ps %cpu` `77.43` / `cpuTimePct` `79.26` / `139.4 KB/s` / `3J=0`. Ratio `after-orch / after-single` = `1.69x` (`ps %cpu`) and `1.69x` (CPU-time) — `<2x` target met; `before-orch → after-orch` `ps %cpu` reduced `-29.6%`, PTY bytes `37.20 MB → 2.12 MB` (`17.6x` reduction), harvested rows `152,776 → 5,760` (`26.5x`), `ScrollbackGeneration` changes `4,492 → 0`, all 910/910 + 140/140 stream tokens present with `0` order/label/mixed-row violations.


## Final merged-tree real-PTY CPU & streaming check (item 5 combined sweep)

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
- [PASS] Orch sweep: interleaved streams CPU near normal single-stream goa (<2x ratio) and zero streaming CSI 3J wipes — `orch cpu_time=59.07% ps_mean=58.98% kb/s=142.0 vs single cpu_time=39.18% ps_mean=38.12% -> ratios cpu_time=1.508x ps=1.547x; steady 3J=0 streaming_phase 3J=0 startup_view_attach_3J=0 overlap_s=19.215`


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

### `6fd07baa` (`6fd07baa29fd30942fce7ecfd420692f2089db8c`) — fix(app,tui): tail-only open segment rotation and identity-safe last-entry updates (M3.1)

```text
fix(app,tui): tail-only open segment rotation and identity-safe last-entry updates (M3.1)

Wave 3 M3.1 (bugs.md bug 2, fix plan commit 3a): eliminate the mid-transcript
thinking/content block rewrites that forced the compositor into handleMidTranscriptEdit
and repeated CSI 3J / CSI 2J scrollback wipes during concurrent multi-agent streams.
Stream segments may now update in place ONLY while they are still the shared
ChatViewport's last entry. When another agent's block, a tool widget, or a system /
steering / question / task-start row sits below an agent's last segment, the incoming
chunk closes that segment and opens a fresh tail block (chronological append-only
rotation), never scanning by label and never mutating a buried row.

Production changes:
- tui/chat_viewport_messages.go: add 5 O(1) identity-checked helpers, pure additions:
  - LastEntry() *MessageEntry (nil-safe when empty; doc notes pointer invalidation
    across slice-reallocating Append — persistent callers retain View).
  - IsLastEntry(e *MessageEntry) bool (pointer equality against last slot).
  - IsLastView(v Component) bool (compares cv.entries[last].View == v; stable across
    Append reallocations).
  - UpdateLastAgentThinking(e, label, text) bool and UpdateLastAgentContent(e, label,
    text) bool: update in place only when IsLastEntry(e) AND e.Data.Type matches
    ConsoleThinkingBlock / ConsoleAgentMessage respectively (label arg accepted for
    signature symmetry with legacy helpers, never used for lookup). Return false with
    zero side effects on Model/View/generation otherwise. Existing UpdateAgentThinking,
    UpdateAgentContent, updateEntryInCache, patchRunningToolWidgets left byte-identical
    to HEAD (preserves tool height and waiting-widget contracts).
- internal/app/agent_streams.go:
  - tailStreamTracker{owner, kind, view} on agentStreamRegistry (at most one global
    open tail segment across all agents). Tracked by tui.Component View identity, not
    *MessageEntry pointers and not labels.
  - Registry helpers under r.mu: endSegment(s) (calls clearTailForLocked(s) + s.endSegment),
    endOpenTailSegments() (closes whichever stream's segment currently sits at the
    shared tail before a non-segment row is appended), canContinueTail(chat, owner,
    kind, view) (matches r.tail owner/kind/view AND chat.IsLastView(view)),
    setTail(owner, kind, view). r.end(agentID) and markRunFinished() clear r.tail under
    lock (M1.3 FailAll / runFinished / spinner and status clearing unchanged).
  - handleAgentThinking / handleAgentContent continue in place only via
    canContinueTail + updateLastAgentThinking / updateLastAgentContent (synchronous
    LastEntry() check with last.View == state.thinkView / contentView); otherwise
    openThinkingSegment / openContentSegment closes the previous segment and appends
    a fresh tail block. Thinking updates check state.kind == ConsoleThinkingBlock.
  - reconcileAgentContent divergent branch (reconcileDivergentAgentContent +
    divergentTailText): never mutates a buried entry. Computes the current segment's
    tail from text/segStart (preferring the last occurrence of state.content so earlier
    segments are never duplicated); if state.contentView is still the last entry,
    updates it in place, seals rendered=text and ends segment; otherwise ends segment
    and appends `final` via AddAgentContent at tail. Exact-prefix / suffix-already-shown
    / empty-rendered cases unchanged.
  - handleAgentToolCall and handleAgentToolResult call reg.endOpenTailSegments() before
    touching tool widgets so no open thinking/content segment stays attached above a
    tool row (label-collision safe: matching by stream identity and View, never label).
- internal/app/orchestrator_view_forwarder.go: narrow hooks call
  a.subs.agentStreams.endOpenTailSegments() (nil-receiver safe) immediately before
  non-segment transcript appends in applyAgentSteeringDrained (Wave 2 chrome
  RemoveMatching + single `[steer <label>] <text>` user line preserved verbatim),
  displayOrchestratorQuestion ("[orchestrator asks] ..."), and applyAgentStarted
  ("↳ <role> ← <task>" system row). M1.3 finish/title/spinner cleanup untouched.
- orch_view_source.go IsDelta left unchanged (optional alignment intentionally skipped
  to keep all dedup/replay contracts byte-identical).
- HARD GUARDS RESPECTED: tui/compositor_frame.go (scrollOffUnstable, watermark,
  drawWindowResetScrollback) NOT modified; zero changes to any existing tui/*_test.go
  file; updateEntryInCache and patchRunningToolWidgets unchanged. No M3.2 quota/footer/
  status throttling or M3.3 fanout/store/subscription changes.

Test reconciliation rationale (intentional, only non-tui test adjusted):
- internal/app/orchestrator_conversation_render_test.go
  TestOrchestratorConversation_TwoAgentsConcurrentThinking previously asserted that
  interleaved a1,b1,a2,b2 thinking events collapse into one `a1a2` block for coder and
  one `b1b2` block for reviewer — which is ONLY achievable by mutating coder's buried
  block while reviewer's block is last (the exact mid-transcript edit triggering CSI 3J
  storms). Updated to assert the M3.1 tail-only contract explicitly: per-label block
  texts coderTexts == ["a1","a2"] and reviewerTexts == ["b1","b2"], exact chronological
  thinking order ["a1","b1","a2","b2"], and exactly 2 distinct thinking headers per
  agent. Comment explains close-and-reopen vs per-chunk un-interleaved behavior.

New tests:
- tui/chat_viewport_last_entry_identity_test.go: TestChatViewport_LastEntryIdentity
  (6 named subtests run via t.Run(name, fn)): LastEntry nil on empty / pointer to last;
  IsLastEntry identity vs non-last vs nil; IsLastView across slice-reallocating Append
  (stale *MessageEntry fails IsLastEntry while retained View still resolves via
  IsLastView); UpdateLastAgentThinking / UpdateLastAgentContent update only last entry
  of matching type and refuse buried entries, wrong-type last entries, and nil entries
  without mutating Model/View/text/generation; legacy UpdateAgentThinking /
  UpdateAgentContent still compatible. All 6 pass under -race (~0.00s).
- internal/app/orchestrator_stream_compositor_test.go:
  - TestOrchestratorStream_InterleavedTailOnlyCompositor: 8 named subtests
    (thinking|content × 2|3 agents × 153x45|80x24) on real Compositor + engine.RunLoops
    20ms render ticker, 300 mixed CJK/emoji/ANSI/markdown prefill rows, 300 stream events
    interleaved in bursts across agents with tool-call appends every 50 events. Asserts:
    post-initial \x1b[3J == 0, \x1b[2J == 0, post-initial bytes < 10x single-stream
    baseline AND < 1<<20 (1 MB) absolute threshold; >=8 blocks per agent, exact per-label
    string-join equals concatenation of that agent's chunks (zero loss/dup/reorder),
    zero foreign-agent tokens in any block; TermEmulator (full post-initial output fed
    uncapped, ScrollbackBase()==0) contains every token of every agent and shows the
    final token on visible screen. Tool stimulus note: interleaved tool appends use
    partial-JSON IsDelta=true EvAgentToolCall events (unique CallID, incomplete JSON →
    argsComplete=false so widgets are not async-patched and never grow a wall-clock
    `waiting` row 10ms later — keeping test heights deterministic without sleeps while
    still exercising real handleAgentToolCall tail closure). Complete-args tool add
    mid-stream is covered by TestOrchestratorStream_ToolAppendBetweenSameAgentChunks.
  - Additional tests: ParallelSameLabelAgents (two streams given same label "coder"
    in tracker map must not merge/corrupt), ToolAppendBetweenSameAgentChunks,
    ReconcileDivergentBuriedSegment, ReconcileDivergentTailInPlace,
    AskUserBetweenChunksStartsNewTailBlock, SecondAgentStartLineBetweenChunks,
    SteeringDrainedBetweenChunksPreservesWave2 (chrome bubble removal + single
    [steer <label>] line + new tail block after drain).
- internal/app/orchestrator_stream_bench_test.go: BenchmarkOrchestratorInterleavedStream
  (single_80, agents2_80, agents3_180; 153x45, 33ms ticker, 3s wall window, 300 prefill
  rows, Getrusage CPU delta + bytes -> b.ReportMetric cpu_pct, term_kb_s, esc_3j_count).
  Body moved verbatim into runStreamBenchCase helper to keep gocognit <=15.

RED evidence (captured on clean HEAD 91b402bd in a detached git worktree before fix):
- tui: TestChatViewport_LastEntryIdentity failed to compile on HEAD:
  `cv.LastEntry undefined (type *ChatViewport has no field or method LastEntry)`,
  `cv.IsLastEntry undefined`, `cv.IsLastView undefined`.
- internal/app (pre-fix production code, RED):
  TestOrchestratorStream_InterleavedTailOnlyCompositor failed ALL 8 subtests on HEAD:
  - thinking_2_agents_153x45: bytes=495043 single=129960 ratio=3.81x wipes3J=3  clears2J=3
  - thinking_2_agents_80x24:  bytes=929627 single=199746 ratio=4.65x wipes3J=13 clears2J=13
  - thinking_3_agents_153x45: bytes=1149508 single=129960 ratio=8.85x wipes3J=10 clears2J=10
  - thinking_3_agents_80x24:  bytes=1014639 single=199746 ratio=5.08x wipes3J=14 clears2J=14
  - content_2_agents_153x45:  bytes=490495 single=127287 ratio=3.85x wipes3J=3  clears2J=3
  - content_2_agents_80x24:   bytes=953683 single=59905  ratio=15.92x wipes3J=13 clears2J=13
  - content_3_agents_153x45:  bytes=1138677 single=127287 ratio=8.95x wipes3J=10 clears2J=10
  - content_3_agents_80x24:   bytes=1036633 single=59905  ratio=17.30x wipes3J=14 clears2J=14
  (3 agents @153x45 and 80x24 and content 3 agents @80x24 exceeded 1 MB; all 8 had >0 wipes.)
  Also RED on HEAD:
  - TestOrchestratorStream_ParallelSameLabelAgents: two agents sharing label "coder"
    merged/corrupted blocks and lost tokens (`token "orch-c1-t27" ... missing or
    corrupted in terminal scrollback/screen`, live tail token `orch-c1-t29` missing).
  - TestOrchestratorStream_ReconcileDivergentBuriedSegment: buried A draft overwritten
    (`count=0`, replaced in place via label scan).
  - TestOrchestratorStream_AskUserBetweenChunksStartsNewTailBlock: thinking merged into
    1 block across `[orchestrator asks]` row.
  - TestOrchestratorStream_SecondAgentStartLineBetweenChunks: thinking merged into 1
    block across second agent's `↳ ... ← ...` task row.
  Compat controls that PASSED on HEAD also pass post-fix:
  ToolAppendBetweenSameAgentChunks, ReconcileDivergentTailInPlace,
  SteeringDrainedBetweenChunksPreservesWave2.

GREEN evidence (post-fix):
- All 8 InterleavedTailOnlyCompositor subtests: wipes3J=0 clears2J=0 everywhere; exact
  block concatenations, no foreign tokens, TermEmulator complete with ScrollbackBase()==0.
  Post-initial bytes (identical across -count=10 non-race and -count=10 -race runs):
  - thinking 2 agents 153x45: 119783 vs single 129960 (0.92x)
  - thinking 2 agents 80x24:   60103 vs single 199746 (0.30x)
  - thinking 3 agents 153x45: 120303 vs single 129960 (0.93x)
  - thinking 3 agents 80x24:   60103 vs single 199746 (0.30x)
  - content  2 agents 153x45: 107212 vs single 127287 (0.84x)
  - content  2 agents 80x24:   57633 vs single 59905  (0.96x)
  - content  3 agents 153x45: 107820 vs single 127287 (0.85x)
  - content  3 agents 80x24:   57485 vs single 59905  (0.96x)
- Repeated -count=10 non-race and -count=10 -race: 80/80 subtest passes each run of 10,
  0 wipes/clears. Max non-race leaf subtest duration 0.08s (others 0.03–0.05s, <100ms).
- Existing tool contracts untouched and green: TestUI_QueuedToolsShowWaiting,
  TestUI_MixedToolBatchShowsActualExecutionStates, chat_viewport_tool_height_test.go,
  tool_offscreen_resync_test.go.

Benchmark before/after (BenchmarkOrchestratorInterleavedStream, `-benchtime=3s -count=1`,
n=3 per sub-bench, Apple M4 Pro; baseline measured on pre-change code before Step 4 fix):
- single_80:   cpu_pct 10.85 -> 10.73, term_kb_s 236.5 -> 237.5, esc_3j_count 0 -> 0
               (ns/op 1080506833 -> 1076897458)
- agents2_80:  cpu_pct 28.02 -> 13.22 (<25% TARGET MET), term_kb_s 2227 -> 145.1
               (<500 KB/s TARGET MET), esc_3j_count 16.00 -> 0 (ns/op 1077657125 -> 1079322750)
- agents3_180: cpu_pct 73.15 -> 15.59 (<30% TARGET MET), term_kb_s 7810 -> 175.3
               (<800 KB/s TARGET MET), esc_3j_count 61.00 -> 0 (ns/op 1079697931 -> 1081983583)

CPU profile (`-cpuprofile`, inspected via `go tool pprof -top` / `-peek`):
- Before (cpu-before.prof): Total samples = 5.40s; handleMidTranscriptEdit cumulative
  2.42s = 44.81% of process CPU (children: drawWindowResetScrollback 1.40s = 57.85% of it
  / 25.93% of total, Scene.compose 1.02s = 42.15% / 18.89% of total).
- After (cpu-after.prof): Duration 20.23s, Total samples = 2.51s (12.41%);
  handleMidTranscriptEdit 0 samples (0.00% << 5% target) and drawWindowResetScrollback
  0 samples (absent from profile; `pprof -peek` reports no matches).

Real-PTY end-to-end CPU comparison (bug 2 Validation step 3, measured BEFORE M3.2):
Setup: pre-change `goa-before` and post-fix `goa-after` built from ./cmd/goa; real PTYs
153x45, TERM=xterm-kitty with Kitty CSI ?u query answered (\x1b[?7u), isolated HOME /
GOA_HOME (parent home containing .goa/config.yaml) and scratch project dir; local mock
SSE HTTP server bound on 127.0.0.1:0 inside the PTY driver process (creack/pty). Mode
`single`: wire-main streams 910 reasoning_content (`main-t%04d`) + 140 content
(`main-body-%04d`) chunks at 14ms. Mode `orch`: real `/orchestrate:new:objective=...,
template=ptyhub` hub run (template ptyhub topology=hub entry_role=orchestrator) — wire-coord
turn 1 streams 20 thinking chunks + two parallel `delegate` tool_calls (`new_agent:true`,
tasks TASKTAG=alpha / TASKTAG=beta) so real Runtime + OrchestratorAdapter + DelegateAsync
spawn 2 genuinely concurrent executors (observed maxActiveExec=2) whose wire-exec turns
stream 910 `exA-t`/`exB-t` reasoning chunks + 140 body chunks each at 14ms (~71 chunks/s
per executor). Non-periodic varied words + hash hex per chunk avoid stream-loop detector.
External `ps -o %cpu=,time= -p <pid>` sampled every 1s across a 10s steady-state window;
CPU also computed from `ps time=` CPU-time delta over wall window. Full unbounded PTY
byte stream captured to .raw and replayed offline through tui.TermEmulator(45,153) with
13 saved 45-row filmstrip frames (initial-draw, steady-01s..10s, stream-end-pre-quit,
post-quit) in /tmp/m31-work/filmstrip-<label>.txt.

Sequential clean 4-run results (run strictly one at a time, never overlapping):
- before-single: PID 83910, mock port 58154 | cpuTimePct=47.38, ps %cpu mean=46.70,
  190.4 KB/s, steady \x1b[3J=0, post-init \x1b[3J=0 / \x1b[2J=0, bytes=2771101
- before-orch:   PID 84660, mock port 58162 | cpuTimePct=109.97, ps %cpu mean=109.86,
  2379.4 KB/s, steady \x1b[3J=259, post-init \x1b[3J=340 / \x1b[2J=340, bytes=37682680
- after-single:  PID 85609, mock port 58174 | cpuTimePct=47.98, ps %cpu mean=48.07,
  193.2 KB/s, steady \x1b[3J=0, post-init \x1b[3J=0 / \x1b[2J=0, bytes=2793542
- after-orch:    PID 86427, mock port 58182 | cpuTimePct=80.96, ps %cpu mean=79.87,
  146.7 KB/s, steady \x1b[3J=0, post-init \x1b[3J=0 / \x1b[2J=0, bytes=2223527
  (maxActiveExec=2, modelCounts wire-coord=3 wire-exec=2, errors=0)

Targets & 3a improvement:
- after-orch post-initial and steady \x1b[3J count = 0 (and \x1b[2J = 0) — no CSI 3J storm.
- after-orch CPU vs normal single-stream after-single measured identically: ps %cpu
  79.87 / 48.07 = 1.66x, CPU-time 80.96 / 47.98 = 1.69x — BOTH within ~2x target.
- 3a improvement on real PTY orchestrator (before-orch -> after-orch): post-init \x1b[3J
  340 -> 0 (steady 259 -> 0); \x1b[2J 340 -> 0; PTY output rate 2379.4 -> 146.7 KB/s
  (16.2x reduction, even below single-stream 193.2 KB/s); total post-init bytes
  37.68 MB -> 2.22 MB (16.9x reduction); ps %cpu mean 109.86% -> 79.87% (CPU-time
  109.97% -> 80.96%).
- TermEmulator full-uncapped replay coherence (absolute-index harvest via ScrollbackBase
  + ScrollbackGeneration across TermEmulator's internal 2000-row scrollback ring, so no
  scrolled-off rows are dropped by the harness and input bytes are never capped):
  - after-orch: 6352 scrollback rows harvested + 45 visible rows; ScrollbackGeneration
    changes after initial draw = 0; final ScrollbackBase=4369 (ring evictions, not wipes).
    All 910/910 `exA-t` and 910/910 `exB-t` thinking tokens AND 140/140 `exA-body` and
    140/140 `exB-body` tokens present, 0 order violations (strictly increasing per
    agent/kind sequence), 0 label-attribution violations, 0 cross-agent mixed rows.
    Pre-quit visible chrome clean: `steer all` divider gone, spinner/"thinking..."/
    "answering..." status cleared, input dividers and `(mock)` footer present, boxes
    `■ executor ok` / `■ orchestrator ok` and `⚡ ■ orchestration ... finished` shown.
  - after-single: all 910/910 `main-t` + 140/140 `main-body` tokens present, 0 order
    violations, clean footer (`(mock) wire-main • medium`), dividers present, spinner
    and steering prompt cleared.
  - Contrast before-orch: TermEmulator ScrollbackGeneration changed on thousands of
    8KB slices (repeated CSI 3J wipes; 340 literal \x1b[3J in raw stream) and saved
    filmstrip frames show screen dominated by rewritten buried exB block while exA
    thinking was repeatedly overwritten/missing from the live tail — fixed by M3.1.
  - Saved filmstrip frames inspected (guideline #5): after-orch steady frames show crisp
    alternating tail-only blocks `▾ executor thinking...` (exB-t...) and
    `▾ executor·2 thinking...` (exA-t...) in strict chronological append order with
    clean `┨ steer all ┠` mid-run chrome and clean post-run chrome.
  - Pre-existing coordinator turn-2 synthesis note (unchanged at HEAD, also observed on
    goa-before): after coordinator turn 1 `EvAgentFinished` removes coordinator stream
    state (reg.end) and hub emits `↻ orchestrator · turn 2` system marker without a new
    coordinator `EvAgentStarted`, so coordinator turn-2 `content` chunks find
    `reg.get(agentID)==nil` in both HEAD and M3.1; non-delta `translateAgentMessage`
    behavior also unchanged. Neither is an M3.1 regression; executor streams, token
    completeness, tail ordering, and chrome all verified clean above.

Process cleanup & ps/pgrep/port/scratch verification (all 4 clean PTY runs):
- goa child PIDs 83910 (before-single), 84660 (before-orch), 85609 (after-single), 86427
  (after-orch) ALL exited cleanly via `/quit` + Enter (exited_cleanly=true, exit_code=0,
  killed_with_kill_9=false — 5s SIGKILL escalation fallback was armed but not needed).
- `ps -p <pid>` fails for every child PID (ps_gone=true); exact-arg0 scan in `ps -axo
  pid=,args=` found 0 processes for each binary (pgrep_gone=true); global `ps`/`pgrep`
  check for goa-before/goa-after/ptycpu/m31-pty returned 0 leftovers after all runs.
- Mock SSE servers were in-process `net/http` servers in the driver (no separate mock
  child PID to leak); each `Server.Close()` ran and TCP dial to mock ports 58154, 58162,
  58174, 58182 afterwards failed (mock_port_closed=true for all 4).
- Every isolated `m31-pty-<label>-*` scratch root (HOME + .goa + proj) was removed ONLY
  AFTER process death and port closure (scratch_deleted=true for all 4); post-run
  `find /tmp <TMPDIR> -maxdepth 1 -name 'm31-pty-*'` returned empty.
- Exploratory smoke PTY runs prior to the 4 clean runs (all stopped and verified gone,
  ports closed, scratch deleted, global ps/pgrep clean before the clean 4):
  - smoke PID 66946 (mock port 58075): home-dir layout mistake hit first-run wizard;
    /quit not processed -> escalated via kill -9 (killed_with_kill_9=true), ps/pgrep/port
    verified dead, scratch deleted.
  - smoke2 PID 72215 (mock port 58095): clean `/quit` exit 0, kill -9 not needed.
  - smoke3 PID 76386 (mock port 58112): clean `/quit` exit 0, kill -9 not needed.

Gates (all run, real outputs):
- verifyCommand `go test -count=1 -race -cover -timeout 300s ./internal/app/... ./tui/...`
  exit 0: internal/app 73.904s cov 70.5%, tui 17.673s cov 81.5%, tui/agentctx 95.7%,
  tui/background 92.3%, tui/goal 92.1%, tui/imagegen 94.0%, tui/orchestrator 88.7%
  (annotate/swarm 0% no-test packages as on HEAD).
- Targeted bug 2 suites (-count=1 -race): `go test -count=1 -race -timeout 180s ./tui/ -run
  'Compositor|Scrollback|Watermark|Stream|Scrolloff|Status|Editor'` ok 7.109s;
  `go test -count=1 -race -timeout 180s ./core/orchestrator/...` ok 4.611s;
  `go test -count=1 -race -timeout 180s ./core/... -run 'Session|Store'` all ok;
  `go test -count=1 -race -timeout 240s ./core/commands/...` ok 10.347s.
- 4 quality tools run as separate invocations (never chained with `;` or `&&`):
  `go vet ./...` exit 0 (empty); `staticcheck ./...` exit 0 (empty);
  `gocognit -over 15 .` = exact 30 pre-existing baseline entries (exact sorted set match
  to pre-change baseline, 0 new); `gocyclo -over 12 .` = exact 26 pre-existing baseline
  entries (exact sorted set match, 0 new). Individually on all 7 changed/new files both
  `gocognit -over 15` and `gocyclo -over 12` report 0 findings (satisfies <=15/12 and
  TUI <=18/12 budgets).
```

### `0ba4f178` (`0ba4f178efc1b54aa3ff8a686d4f8556c261e5c7`) — fix(app,tui): eliminate secondary per-chunk quota/chrome/status/persistence overhead (M3.2)

```text
fix(app,tui): eliminate secondary per-chunk quota/chrome/status/persistence overhead (M3.2)

Wave 3 M3.2 (bugs.md bug 2 "High CPU usage in orchestrator mode", fix plan items
2 and 3, commit unit 3b): remove the remaining per-token commandLoop overhead
once M3.1 eliminated the compositor scrollback-reset storm. Token chunks no
longer trigger per-chunk goja quota renders, footer/prompt rebuilds, alternating
status label logs, or synchronous per-token session JSONL writes.

Production changes:
- internal/app/orch_quota.go: orchQuotaStatusCache is now a TTL-cached,
  injectable per-provider quota cache (SOLID: renderer closure + clock func +
  pure row formatting separate).
  - New fields: byProv map[string]quotaCacheEntry{text, expiresAt}, render
    func(string) (string, bool), now func() time.Time, ttl time.Duration,
    ui *plugins.UIBridge. Production assembly sets ttl = defaultOrchQuotaTTL
    (5s) in subsystems_assembly.go.
  - Only ok=true renders (including authoritative empty "") are cached with
    expiresAt = now + ttl; lookups within TTL return the cached string without
    entering goja (RenderProviderStatus). Rendering runs OUTSIDE c.mu.
  - ok=false (busy goja frame / skipped render) is never cached and never
    extends the TTL: it returns the last-good string and retries on the next
    lookup. ttl <= 0 (zero value, e.g. TestOrchQuotaStatusCache_LastGoodSemantics
    `var c` and testSubsystems default) disables TTL caching and preserves pure
    last-good semantics.
  - forProviderFresh bypasses TTL freshness (used by pushPluginSegments so
    explicit plugin segment refresh ticks always refresh quota immediately,
    keeping TestPushPluginSegments_RefreshesOrchestrationRowQuota and
    TestOrchestratorFooter_FilmstripLayoutBranchQuotaSpinner green unmodified).
  - reset() clears entries; replacing the non-nil UIBridge invalidates byProv.
- internal/app/orch_tabs.go:
  - orchNow() (injectable via App.orchChromeNow) and orchChromeRefreshDue(kind,
    isDelta, now, last, interval): EvAgentThinking / EvAgentMessage and
    partial (IsDelta) EvAgentToolCall refresh chrome only when
    now.Sub(last) >= liveStatsInterval (200ms); stats, lifecycle, full tool
    calls, and all other events refresh immediately (and first call after
    attach always refreshes via zero last timestamp).
  - updateOrchChromeForEvent(ne) refreshes updateOrchInputPrompt +
    updateOrchFooterStats under that throttle; updateOrchFooterForEvent(ne)
    refreshes only the footer (used after finishOrchViewCleanup so the
    "steer all" title is never restored post-run). attachOrchView seeds
    orchLastChromeBuild after its initial immediate prompt/footer update.
  - Existing updateOrchFooterStats() and buildOrchFooterRow(r) signatures kept
    and delegate to updateOrchFooterStatsWithQuota(forceQuota) /
    buildOrchFooterRowMode(r, forceQuota).
- internal/app/orchestrator_view_forwarder.go:
  - applyOrchViewSourceEvent calls updateOrchFooterForEvent(ne) in the
    finished branch (after finishOrchViewCleanup) and updateOrchChromeForEvent(ne)
    in the live branch instead of unconditional updateOrchInputPrompt +
    updateOrchFooterStats per event.
  - drainOrchView `case ev, ok := <-sub:` guard: on !ok sets `sub = nil` (nil
    channel blocks forever in select — zero busy-spin on closed channels), and
    calls finishOrchViewCleanup + returns ONLY if src.Done() is already closed
    (orchSourceDone). Otherwise it keeps waiting on done / src.Done() without
    premature detach, premature markRunFinished, or clearing live spinner/title
    while the run is still active. When src.Done() closes, the existing
    drainPendingOrchEvents + finishOrchViewCleanup path runs (drainPendingOrchEvents
    also has an `ev, ok` guard). Unclosed-channel behavior (M1.3/M2.x) unchanged.
  - runOrchestratorViewForwarder defers a.stopOrchSessionPersister() so app
    forwarder teardown flushes and joins the persister.
  - persistOrchViewEvent now enqueues into a.getOrchSessionPersister().record(ne)
    (non-blocking on commandLoop) instead of calling store.WriteEvent per token.
    orchLogText / orchLogActivityText / truncateOrchLog are byte-identical.
- internal/app/orch_session_persist.go (new): forwarder-local orchSessionPersister
  worker (single background goroutine owning WriteEvent calls; never calls
  statusMsg or touches TUI state).
  - record (mutex-held only for in-memory append under a short p.mu, never
    across disk/WriteEvent) coalesces thinking and content per AgentID into
    per-agent buffers (orchPersistAgent{tag, thinking, pending, flushed}).
    Signals a cap-1 wake channel non-blockingly.
  - JSONL schema unchanged: agentic.OutputEvent{Type: EventContent, Role:
    agentic.System, Text: "[<tag>] <body>"} with tag = ne.Role else ne.AgentID —
    identical wrapping to pre-M3.2 persistOrchViewEvent. System role is skipped
    by EventsToHistory (no main-agent context poisoning) and replayed into the
    visible transcript on resume.
  - Thinking is persisted as coherent aggregated `[tag] (thinking) <text>`
    blocks on segment close (agent/tool/steer/lifecycle boundaries), 32 KiB
    size cap (defaultOrchPersistMaxSegment), periodic 2s partial flush
    (defaultOrchPersistFlushInterval), or Stop — never 1-token fragments.
    Leading whitespace prefix is trimmed consistently on the aggregated block
    (`strings.TrimLeft(s, " \t\r\n")`, never per chunk and never trailing so
    token/word boundary spaces are never eaten); inner thinking text is never
    silently dropped.
  - Guaranteed vs non-critical delivery: tool calls, tool results, lifecycle,
    steering, questions, and assistant content/final text are critical=true and
    NEVER dropped. Above softMaxQueue (defaultOrchPersistSoftMaxQueue = 1024)
    pending unwritten items, only non-critical thinking blocks are dropped and
    counted (DroppedCount()) — enqueue never blocks on disk.
  - Chronological order preserved: flushBoundaryLocked flushes an agent's open
    thinking and pending content before enqueueing that agent's non-segment
    critical line (tool/steer/lifecycle); EvSourceStarted flushes all and
    starts fresh turn state; EvSourceFinished flushes all.
  - Exact final assistant text once: on EvAgentFinished, thinking is flushed,
    owedFinishContent(ne.Text, flushed, pending) computes the remaining
    unwritten content from authoritative ne.Text (AgentHandle.Message(), reset
    per turn) mirroring reconcileAgentContent's rendered bookkeeping
    (empty-full -> pending; rendered=="" -> full; HasSuffix(full, rendered) ->
    pending; HasPrefix(full, rendered) -> pending + suffix; divergent ->
    divergentTailText from pending). It is enqueued critical=true (even across
    partial-flush splits) and agent state is deleted before the unchanged
    orchLogText `— agent finished (<status>) —` lifecycle line.
  - run() loop: wake -> drainQueue (pops one item under p.mu, calls
    p.writer.WriteEvent OUTSIDE p.mu), ticker (2s) -> flushAndDrain (flush open
    segments then drainQueue), stopCh -> flushAndDrain + return. Stop() is
    idempotent via sync.Once (sets closed under lock, closes stopCh, wg.Wait()).
  - App wiring: getOrchSessionPersister() (guarded by App.orchPersistMu) lazily
    creates/reuses a persister for a.orchSessionWriter (test seam) else
    a.subs.sessionStore; stopOrchSessionPersister() detaches under lock and
    calls p.Stop() outside the lock. When writer is *core.SessionStore it
    registers cs.SetBeforeCloseHook(p.Stop).
- core/sessionstore.go — minimal additive hook ONLY (sessionWriter and WriteEvent
  byte-identical — justify touching file per handover guard): existing tests
  TestOrchestrate_SubAgentWorkPersisted and testSteeringDrainedMatchingBubbleOnce
  call handleOrchViewEvent (or test helper) then store.Close() immediately with
  no persister handle and assert persisted JSONL lines unmodified. Without a
  pre-close flush hook, Close()/StartSession() would close/nil s.writer while
  background persister items are still queued and lose them.
  - Added `beforeClose func()` field, `SetBeforeCloseHook(fn func())`, and
    `runBeforeCloseHook()` (reads under s.mu, invokes OUTSIDE s.mu).
  - Called first in StartSession, StartSessionWithID, Close, SaveCurrent BEFORE
    acquiring s.mu and closing/replacing the writer. At hook time sessionWriter.run
    is still alive and draining sw.ch, so p.Stop() flushes all remaining queue
    items via store.WriteEvent into sw.ch and joins the worker; then Close()
    closes sw (drainAndClose drains all 256-cap buffer + flushes bufio.Writer to
    disk) and nils s.writer. After Stop(), record() is a no-op (closed flag), so
    post-close events never enqueue into a closed persister.

Why tui/editor.go is NOT changed: Wave 2 already added the `SetTitle` equality
guard at tui/editor.go:222 (`s == e.title` early return). Verified untouched;
combined with updateOrchChromeForEvent throttling and unchanged updateOrchInputPrompt,
prompt title is neither rebuilt nor written per token chunk.

- internal/app/agent_streams.go: active-agent-set status tracking on
  agentStreamRegistry (statusActive map[string]string, statusOrder []string,
  statusText string, all guarded by r.mu and cleared in markRunFinished):
  - showStreamActivity(agentID, suffix) records "<label> <suffix>" via
    noteStatus (which refuses runFinished, finished[agentID], or missing stream
    state — M1.3 guard intact) and calls showAgentStreamStatus(text) ONLY when
    text != "" and (changed || !statusMsg.IsVisible()). IsVisible() is read
    outside r.mu; chat/tail logic never runs under r.mu.
  - pickStatusLocked chooses deterministically from statusOrder (earliest-joined
    active agent), preferring tool-calling agents ("tool calling: ..." prefix)
    so a running tool name stays visible and stable during interleaved thinking
    instead of alternating labels on every token.
  - endAgentStream runs reg.end(agentID) then endStatusAgent(agentID): when the
    active set becomes empty it clears statusMsg; otherwise it updates to the
    next active agent's label only when changed (via showAgentStreamStatus which
    retains the isRunFinished() early-return guard). M3.1 tail-only segment
    logic (tailStreamTracker, canContinueTail, endSegment, endOpenTailSegments,
    reconcileAgentContent, openThinkingSegment/openContentSegment) is unchanged
    apart from replacing the four per-chunk showAgentStreamStatus call sites in
    handleAgentThinking/handleAgentContent with showStreamActivity.
- tui/status.go: StatusMsg keeps its pre-existing Show equality guard
  (`if s.text == text && s.spinning { return }` — zero onFrameChange / dirtying on
  identical text) and adds bounded logging via logStatus(format, args...) with
  injectable `now func() time.Time` and `logf func(string, ...any)` (nil-safe
  defaults time.Now / log.Printf): at most one log line per statusLogMinInterval
  (1s) per StatusMsg instance, including `sessionEnded` Show rejections and
  Clear/SessionEnd (Clear also only logs when non-empty or spinning so redundant
  Clears are silent). Spinner, notifyFrame, notifySpinState, sessionEnded, and
  SessionEnd->Clear behavior unchanged.
- internal/app/app.go & subsystems_assembly.go: added orchChromeNow,
  orchLastChromeBuild, orchPersistMu, orchPersister, orchSessionWriter fields on
  App; pushPluginSegments uses updateOrchFooterStatsWithQuota(true); assembled
  subsystems initialize orchQuota with ttl: defaultOrchQuotaTTL.
- docs/ORCHESTRATOR.md: updated `### Footer during orchestration` (TTL quota
  cache, fresh refresh ticks, per-event chrome/status throttling) and added
  `### Session transcript persistence during orchestration` (schema, `[tag]
  (thinking)` block format, flush boundaries, soft-bound non-critical drop
  policy, guaranteed critical/final-text delivery, SetBeforeCloseHook rationale);
  updated steering persistence cross-reference. `sessionWriter` and WriteEvent
  contracts unchanged.

HARD GUARDS RESPECTED:
- sessionWriter and SessionStore.WriteEvent byte-identical; zero changes to any
  pre-existing *_test.go file (sessionstore_test.go, orchestrator_conversation_render_test.go,
  steering/dedup tests, resume tests all pass UNMODIFIED).
- tui/editor.go, tui/compositor_frame.go, compositor guards, M3.1 tail-segment
  invariants, M1.3 finish-clears-status/title, and Wave 2 steering bubble/line
  contracts preserved.
- Scope kept strictly M3.2: NO M3.3 FileEventStore bufio batching, durable sink
  changes, fanout coalescing, Unsubscribe/closeBus, or watchActivity edits.

New tests (all with named `func(*testing.T)` subtests via t.Run(name, fn), no
time.Sleep synchronization, channels/select timeout guards, <100ms per unit test):
- tui/status_log_throttle_test.go:
  TestStatusMsg_LogRateLimitAndEquality (same-text idempotence control, 200
  alternating labels rate-limited <=2 logs & <=1/sec window, 50 sessionEnded
  calls <=1 log), TestStatusMsg_LogRateLimitFakeClock (fake clock advance past
  1s allows next log; duplicate Clear silent).
- internal/app/orch_quota_ttl_test.go:
  TestOrchQuotaStatusCache_TTLFakeClock (4 named subtests: 500 chunks at fixed
  fake clock -> 1 render call via cache and 0 additional renders via
  app.buildOrchFooterRow; per-provider isolation and TTL expiry refresh;
  last-good on ok=false without TTL extension + authoritative empty clear;
  forProviderFresh bypass, reset(), UIBridge change invalidation).
- internal/app/orchestrator_per_chunk_overhead_test.go:
  - TestOrchForwarder_ChunkEventsDoNotRebuildFooterPerChunk: 200 thinking chunks
    -> O(1) quota renders (0 after initial), EvAgentStats/lifecycle -> immediate
    footer refresh.
  - TestDrainOrchView_ClosedSubChannelNoPrematureDetach: closes sub channel
    while src.Done() open -> drainOrchView still alive, run NOT marked finished
    and statusMsg NOT cleared; closing src.Done() -> cleanup runs and drain
    exits via channel join (no sleeps).
  - TestOrchSessionPersistence_AggregatesThinkingAndPersistsFinalTextOnce:
    500 thinking chunks + segmented content around tool call + finish + run
    finish -> real store.Close(), strict per-line JSON unmarshal, 1..5 coherent
    (thinking) lines whose concatenation equals exact 6000-byte thinking input,
    exact assistant segment once, zero sub-agent text in EventsToHistory.
  - TestAgentStreams_ActiveSetStatusNoAlternatingThrash: 200 interleaved
    thinking chunks across two agents -> 1 distinct status string and <=2
    onFrameChange calls; tool status selection stable; endAgentStream switches
    to remaining active agent or clears when last finishes; M1.3 runFinished
    late-chunk guard holds.
- internal/app/orch_session_persist_test.go:
  - TestOrchSessionPersister_BlockedWriterNeverBlocksHandlerCaller:
    parkedSessionWriter channel-parks inside first WriteEvent (caller waits on
    <-w.entered, proving writer is genuinely parked on release channel); then
    1,000 thinking + 1,000 message chunks + tool calls/results + agent_finished
    (FINAL_REPLY_MARKER_42) + source_finished run on caller goroutine and
    complete within 500ms time.After WITHOUT closing w.release; only after
    caller completion is w.unblock() called and p.Stop() joined, verifying
    guaranteed critical/final content delivered and marker count == 1. ZERO
    sleeps anywhere.
  - TestOrchSessionPersister_SegmentAggregationPartialFlushAndGuaranteedDelivery
    (5 named subtests): Stop idempotent open-segment flush; periodic partial
    flush via short flushInterval + writer notify channel; 32KiB-configured
    size cap flush (maxSegment=50, 1h ticker so only size triggers); soft-bound
    overflow drops only non-critical thinking (DroppedCount() > 0) while
    critical items all arrive once; real core.SessionStore with
    SetBeforeCloseHook(p.Stop) + store.Close() -> strict JSONL lines + final
    text once.
  - TestOrchForwarder_FooterThrottleIntervalFakeClock: fake orchChromeNow clock
    advances 199ms -> 0 rebuilds, +2ms past 200ms liveStatsInterval -> exactly 1
    rebuild, further chunks inside next window -> 0 rebuilds (no sleeps).
  - TestOrchSessionPersister_OwedFinishContentReconciliation and
    TestOrchSessionPersister_ThinkingTrimAndSegmentOrder: reconciliation
    table (partial/full flush, empty full, divergent suffix no-repeat, pending
    location) and leading-whitespace prefix trim + thinking-before-tool
    chronological order.

RED evidence (captured on unmodified production code at HEAD 243fa30e before
fix; raw logs in /tmp/m32-red/):
1. Runtime RED (existing production code):
   - ./tui TestStatusMsg_LogRateLimitAndEquality (tui-batch1.log):
     * alternating_labels_rate_limited_log: `StatusMsg Show log lines for 200
       alternating chunks = 200, want <= 2 (rate-limited <=1/sec)`
     * session_ended_ignored_logs_bounded: `sessionEnded Show log lines for 50
       late calls = 50, want <= 1 (rate-limited)`
     (same_text_no_frame_change_or_log equality-guard control PASSED on HEAD.)
   - ./internal/app (app-batch1.log):
     * TestOrchForwarder_ChunkEventsDoNotRebuildFooterPerChunk: `footer quota
       renders during 500 thinking chunks = 500, want O(1) (<= 5)`
     * TestDrainOrchView_ClosedSubChannelNoPrematureDetach: `drainOrchView
       returned prematurely on closed sub before src.Done() closed`
     * TestOrchSessionPersistence_AggregatesThinkingAndPersistsFinalTextOnce:
       `persisted (thinking) lines = 500, want aggregated O(1) blocks (1..5), not
       500 per-token fragments` and `assistant segment "Hello orchestrated
       world!" found 0 times across JSONL events, want exactly 1`
     * TestAgentStreams_ActiveSetStatusNoAlternatingThrash: `distinct status
       texts during 200 interleaved thinking chunks = 2 (map[coder thinking...:true
       coder·2 thinking...:true]), want 1` and `onFrameChange calls during 200
       interleaved chunks = 200, want <= 2`
2. Compile RED for new seams (before adding struct fields):
   - tui-batch2.log: `sm.now undefined`, `sm.logf undefined` on *tui.StatusMsg.
   - app-batch2.log: `unknown field ttl/now/render in struct literal of type
     orchQuotaStatusCache` on pre-fix orchQuotaStatusCache.
3. Edge-case RED caught during implementation hardening (persist-edge.log):
   - owedFinishContent duplicated already-flushed text when divergent
     agent_finished full ended with rendered (`full="Summary: Hello world",
     flushed="Hello world", pending=""` returned `"Summary: Hello world"` instead
     of `""`) -> fixed by mirroring reconcileAgentContent rendered bookkeeping.
   - `(thinking)` body carried untrimmed leading newlines (`"\n\nplanning..."`)
     -> fixed by trimming aggregated block's leading whitespace prefix only.
   Both green post-fix; full exact 6000-byte thinking preservation test also
   green (verifying trailing/block-boundary spaces never trimmed away).

GREEN evidence (post-fix):
- verifyCommand `go test -count=1 -race -cover -timeout 300s ./internal/app/... ./tui/... ./core`
  exit 0 (run twice including once on final code):
  internal/app 76.465s cov 71.3%, tui 17.993s cov 81.5%, tui/agentctx 95.1%,
  tui/background 92.3%, tui/goal 92.1%, tui/imagegen 94.0%, tui/orchestrator 88.7%,
  core 7.757s cov 76.8% (annotate/swarm 0% no-test packages as on HEAD).
- All new tests green under -race (unit leaf times 0.00s–0.02s, all <100ms), and
  -count=10 non-race runs of all new test functions pass 10/10 with 0.00s leaf
  durations and zero flakes.
- Existing tests green UNMODIFIED (zero *_test.go diffs on pre-existing files):
  - ./core SessionStore / Session / Resume / StartSession tests all PASS.
  - internal/app TestOrchestratorConversation_* (5 tests), TestOrchestrate_*
    resume/provenance tests (orchestrate_snapshot_resume_test.go) PASS.
  - orchestrate_docs_syntax_test.go tests (LongHelpExamples, ErrorAndCaveatClaims,
    HelpAndDocsHaveNoStaleSyntaxOrTabsClaims, DemoScript, DemoHTML) PASS.
  - testSteeringDrainedMatchingBubbleOnce / TestOrchestrate_SubAgentWorkPersisted
    (store.Close() without explicit persister handle) PASS via SetBeforeCloseHook.
  - M3.1 compositor tests (InterleavedTailOnlyCompositor all 8 subtests, etc.),
    M1.3/Wave 2 steering and spinner cleanup tests all PASS under -race.
- Bug 2 Validation targeted suites (-count=1 -race) all exit 0:
  ./tui -run 'Compositor|Scrollback|Watermark|Stream|Scrolloff|Status|Editor'
  (7.078s); ./core/orchestrator/... (4.621s); ./core/commands/... (10.409s);
  ./core/... -run 'Session|Store' (all subpackages ok).

Benchmark before/after (BenchmarkOrchestratorInterleavedStream,
`go test ./internal/app -run '^$' -bench 'BenchmarkOrchestratorInterleavedStream' -benchtime=3s -count=...`,
Apple M4 Pro, goos darwin arm64; M3.1 values from commit 6fd07baa):
- `-count=1` single sample vs M3.1:
  - single_80:   cpu_pct 10.73 -> 9.932,  term_kb_s 237.5 -> 238.0, esc_3j_count 0 -> 0
  - agents2_80:  cpu_pct 13.22 -> 12.17 (<25%), term_kb_s 145.1 -> 142.4 (<500), esc_3j_count 0 -> 0
  - agents3_180: cpu_pct 15.59 -> 14.45 (<30%), term_kb_s 175.3 -> 174.4 (<800), esc_3j_count 0 -> 0
- `-count=3` (3 samples per case; median vs M3.1):
  - single_80:   cpu_pct samples 9.801 / 9.922 / 10.05 (median 9.92 vs 10.73, improved);
                 term_kb_s samples 241.3 / 231.9 / 238.1 (median 238.1 vs 237.5, unchanged within 0.25% noise);
                 esc_3j_count 0 -> 0 all samples; ns/op 1078242125–1079745028.
  - agents2_80:  cpu_pct samples 12.05 / 12.51 / 12.26 (median 12.26 vs 13.22, improved ~7%);
                 term_kb_s samples 142.5 / 142.0 / 142.1 (median 142.1 vs 145.1, improved);
                 esc_3j_count 0 -> 0 all samples; ns/op 1076630875–1080067806.
  - agents3_180: cpu_pct samples 14.78 / 14.71 / 14.65 (median 14.71 vs 15.59, improved ~6%);
                 term_kb_s samples 174.5 / 174.4 / 174.5 (median 174.5 vs 175.3, improved);
                 esc_3j_count 0 -> 0 all samples; ns/op 1078764764–1081808903.
  cpu_pct improved on every scenario and term_kb_s / esc_3j unchanged or improved,
  meeting "metrics unchanged or improved vs M3.1" and all bug 2 CPU/KB/s targets.

Quality gates (4 tools run as separate standalone invocations, never chained with
`;` or `&&`):
- `go vet ./...`: exit 0 (no output). (Caught one sync.Mutex copy in our new test
  during development — fixed via field-by-field assignment before final run.)
- `staticcheck ./...`: exit 0 (no output).
- `gocognit -over 15 .`: exit 1 due solely to the exact 30 pre-existing baseline
  entries (sorted set diff against pre-M3.2 /tmp/m32_gocognit_base.txt is empty:
  exact 30==30 match, 0 new findings, 0 findings on any changed/new file).
- `gocyclo -over 12 .`: exit 1 due solely to the exact 26 pre-existing baseline
  entries (sorted set diff against /tmp/m32_gocyclo_base.txt is empty: exact
  26==26 match, 0 new findings, 0 findings on any changed/new file).
  Pre-existing warnings recorded unchanged from baseline (not introduced here):
  e.g. TestRuntimeCancel_OutcomesReportCancelledNotCrashed (gocognit 62,
  core/orchestrator/cancellation_test.go:20), TestOrchestrateTemplateCompletions
  (gocognit 53, core/commands/orchestrate_template_input_test.go:334),
  assertOverlayFrameBox (gocognit 37 / gocyclo 34,
  internal/app/orchestrator_browser_filmstrip_test.go:112).

No servers, PTY wrappers, browser sessions, or background processes were started
by M3.2 verification (`go test` exited cleanly; pgrep/ps verified in closure).
`bugs.md` is marked DONE with commit hash, contracts, and Execution status update
in the immediately following `docs(bugs)` commit per the M1.2–M3.1 pattern.
```

### `710c44ec` (`710c44ecd88fcb9947f939306f59b3790ab64776`) — fix(orchestrator,commands): batch store writes, coalesce stream fanout & close subscription lifecycle (M3.3)

```text
fix(orchestrator,commands): batch store writes, coalesce stream fanout & close subscription lifecycle (M3.3)

Wave 3 M3.3 (bugs.md bug 2 fix plan item 4 / commit 3c): eliminate per-token
store write syscalls, coalesce thinking/message fanout per handle, and fix
runtime subscriber and activity-watcher subscription leaks so stream bursts
never overflow subscriber buffers, reorder around tool/lifecycle events, or
leave dangling subscriptions. Builds on M1.2 teardown/recover contracts,
M2.2 live-only events, and M2.3 launch without touching runDelegateTurn* lines.

Production changes:
- core/orchestrator/store.go:
  - FileEventStore wraps its open output in a 32 KiB bufio.Writer stored on a
    per-path sharedStore core (mu, seq, bw, closer) held in a process-wide
    registry of weak.Pointer entries (weak stdlib) keyed by filepath.Clean(path),
    swept opportunistically when >64 entries. Two handles for the same run log
    share one mutex, one monotonic Seq counter, and one buffer, so concurrent
    handles never duplicate/interleave seq numbers or hide each other's tail.
    Weak registry references never pin store state or open fds (os.File
    finalizer reclaims unreferenced files; ulimit -n stays untouched).
  - Append stamps Seq under st.mu in the same critical section as bw.Write
    (file line order == seq order), keeps JSONL line schema 100% unchanged.
  - Flush() keeps its void signature (flusher interface { Flush() } still
    matches *FileEventStore and existing test stores) and writes bw.Flush()
    to the OS fd (no fsync, matching prior durability semantics).
  - Close() flushes bw first then closes closer, nils both, returns
    errors.Join(flushErr, closeErr); idempotent, and a later Append lazily
    reopens and continues monotonic st.seq.
  - Replay() calls Flush() before opening/scanning the file, then advances
    st.seq to max observed Seq under st.mu; fresh handles and ReplaySnapshot
    never miss unflushed appends and never read half-written lines.
- core/orchestrator/run_provenance.go: persistRunStarted flushes the store
  (via flusher assertion) right after appending run_started so run_started
  is physically on fd before live fanout and before any agent turn (preserves
  synchronous run_started durability assertion in runtime_test.go).
- core/orchestrator/runtime_goal.go: Runtime.Stop() is idempotent and ordered:
  stopCoalescer() -> sink.close() (existing durableSink.close drains s.ch via
  drainAll and calls s.flush.Flush() before <-s.done closes) -> closes r.store
  when it implements io.Closer (store Close also flushes). durableSink loop
  and drain logic untouched; Resume's sink.close + store swap unaffected.
- core/orchestrator/stream_coalesce.go (new): per-handle streamCoalescer with
  one background goroutine and one time.Ticker per Runtime.
  - Defaults: window 20ms, maxBytes 2 KiB per handle (adjacent same EventType
    and Role segments merge by concatenating Payload["text"] into FIFO segment
    queues keyed by handle AgentID, never label). 20ms window keeps first and
    steady inter-flush gaps well under 30ms input / 50ms inactivity periods.
  - Strict pre-nonchunk ordering: beforeEvent (for r.emit) and beforeLiveEvent
    (for r.emitLive) drain pending chunks for evt.AgentID (or all handles
    sorted when AgentID == "") via the chunk emitter (r.emitDirect = durable
    sink + live fanout) and then invoke the non-chunk emitter (r.emitDirect or
    r.emitLiveDirect) while holding emitMu. Coalesced text therefore never
    appears after a tool call/result, stats, agent_finished, run_finished, or
    steering-drained event, and M2.2 live-only non-chunk events (tool input
    deltas, EmitLiveStats, EventAgentSteeringDrained) still bypass persistence.
  - Lock order: emitMu -> mu (mu never held while calling emit); always defer
    mutex unlocks so panics (e.g. panic stores) never wedge coalescer locks.
  - agent_finished deletes lastEmit and removes pending and marks the handle
    closed in coalescer bookkeeping (cleared on agent_started and on stop) so
    late post-finish straggler chunks pass straight through immediately and
    maps stay bounded. stop() is idempotent (stopOnce + closed stopCh), sets
    stopped, flushes all remaining pending chunks, clears pending/lastEmit/
    closed maps under mu, and blocks on <-c.done until the ticker goroutine
    has exited (ticker.Stop deferred). Post-stop add passes chunks straight
    through c.emit without restarting a goroutine or dropping text.
- core/orchestrator/runtime.go and runtime_record.go:
  - Split emit into non-reentrant leaf helpers emitDirect and emitLiveDirect.
    r.emit delegates to coalescer.beforeEvent(evt, r.emitDirect) (nil-safe
    fallback to emitDirect for struct-literal Runtimes); r.emitLive delegates
    to coalescer.beforeLiveEvent(evt, r.emitLiveDirect). Only RecordAgentMessage
    and RecordAgentThinking in runtime_record.go now call r.recordChunk(evt)
    (which calls coalescer.add); runDelegateTurn and every other line of
    runtime_record.go are untouched. r.emit itself remains immediate
    (non-chunk semantics with pre-flush), so direct non-chunk r.emit callers
    are never buffered.
  - NewRuntime constructs r then r.coalescer = newStreamCoalescer(20ms, 2048,
    r.emitDirect).
  - Run teardown: registers defer r.stopCoalescer() after defer r.closeBus()
    (so on early return/panic LIFO runs cancel cleanup -> stopCoalescer ->
    closeBus -> Stop -> closeDone) and calls r.stopCoalescer() on the normal
    path immediately before emitting run_finished. closeBus/Stop/closeDone
    stay idempotent and closeDone stays guarded by doneOnce (M1.2 guarantee);
    runFanout panic recover untouched.
  - Subscriptions: renamed subMu -> subsMu (field subs []chan Event unchanged).
    fanout holds subsMu across non-blocking select-default sends. Subscribe
    appends under subsMu unless r.closed is already set, in which case it
    returns an already-closed channel that is never registered. Unsubscribe
    (idempotent, nil-safe, safe before/after closeBus) finds ch in r.subs,
    removes it, and closes it while holding subsMu; not-found is a no-op.
    SubscriberCount returns len(r.subs) under subsMu. closeBus (under r.emitMu
    for final-fanout serialization) swaps r.closed once, closes r.bus, then
    under subsMu closes every remaining sub channel and clears r.subs to nil.
    No lock is ever held across blocking operations, so send-on-closed-channel
    is impossible and Unsubscribe/closeBus cannot deadlock.
- core/commands/orchestrate.go:
  - runContextWithActivityTimeout drops time.AfterFunc(maxTimeout, cancel)
    (eliminates dangling timer callbacks after cancel) and starts
    watchActivity(ctx, cancel, rt, events, activityTimeout, deadline).
  - watchActivity defers cancel() first and rt.Unsubscribe(events) second
    (LIFO -> Unsubscribe runs BEFORE cancel, so observing <-ctx.Done() implies
    the subscription is already removed from r.subs and events is closed).
    Tracks lastActivity in atomic.Int64 unix-nanos (one atomic store per event,
    zero timer Stop/drain/Reset syscalls per token), uses one time.Timer for
    the absolute deadline and one single time.Ticker at activityTickInterval
    (timeout/4 clamped to [1ms, 5s] — floor 1ms supports 40-60ms test/user
    sub-second budgets promptly; typical 2m budget uses 30s -> 5s cap).
    Selects on ctx.Done, maxTimer.C, ticker.C (checks activityDeadlineReached:
    now.After(deadline) || now.UnixNano()-last >= timeout), and _, ok := <-events
    (returns immediately on !ok — never spins on a closed sub channel and never
    blocks waiting on rt.Done()). Replaces old timer-reset activityDeadlineReached
    signature (no external/test callers remained; verified by grep).
- core/orchestrator/holder.go: ActiveRuntime.Clear clears a.rt only when
  non-nil and == rt, releases a.mu, and then calls signalNotify() outside the
  lock (shared with Set). Stale or repeated Clear calls emit no spurious
  Notify tokens; re-entrant listeners calling a.Get() from Notify never deadlock.
- internal/app/orchestrator_view_forwarder.go: comment-only update on
  drainOrchView noting closeBus closes Subscribe channels after final fanout;
  M3.2 drainOrchView ok-guard logic unchanged (verified full internal/app
  suite green under -race).
- docs/ORCHESTRATOR.md: documented store buffering/Flush/Close/Replay and
  Stop flush-before-close ordering, stream coalescing window/size and strict
  pre-nonchunk + live-only rules, Subscribe/Unsubscribe/SubscriberCount/
  closeBus contract, watchActivity lifecycle, and ActiveRuntime.Clear Notify
  semantics; updated defaults.activity_timeout row wording.

Pre-existing test reconciliations (minimal, coverage strengthened or preserved;
never weakened to make green):
- core/orchestrator/runtime_blocking_test.go (slowStore +
  TestRuntime_EmitDoesNotBlockOnSlowStore): kept the `elapsed <= 200ms`
  non-blocking timing assertion 100% unchanged. slowStore records appended
  text fragments alongside types. Replaced the 5s `time.Sleep(5ms)` poll on
  `store.count == 20` (which assumed uncoalesced 1 Append per chunk) with a
  synchronous `rt.Stop()` (channel join of sink writer — removes sleeps and
  cuts test time to ~50ms instead of 1s) and assert BOTH that concatenated
  persisted text equals the exact 20 `"x"` bytes (zero lost data — stronger
  than Append count) AND `store.count.Load() < 20` (coalescing actually
  reduced store Appends). TestRuntime_EmitPreservesOrder and
  TestRuntime_EmitDoesNotBlockWhenSinkSaturated pass unmodified.
- core/orchestrator/turn_outcome_m12_test.go (m12DrainSub) and
  core/orchestrator/runtime_test.go (countStats): added mandatory
  `ev, ok := <-ch` / `if !ok { return ... }` guards. Now that closeBus closes
  subscriber channels, a closed channel is permanently ready in a select
  with default and would otherwise spin forever appending zero-value Events.
  All buffered events are still collected before closure, so returned slices
  are identical.

New tests (all named after behavior, named func(*testing.T) subtests, no
sleeps for synchronization — channels/tickers with timeout guards):
- store_batching_test.go: write-spy batching (<=5 underlying Writes per 5
  batches of 20 appends, 0 before Flush), Close flush-before-close + idempotent
  Close + reopen after Close (via concurrent/replay tests), 8x125 concurrent
  Append + concurrent Flush -> 1000 valid JSON lines in exact seq 1..1000 order,
  cross-instance fresh handle Replay and ListRuns seeing unflushed appends,
  ReplaySnapshot DeepEqual against in-memory unbatched store + snake_case JSONL
  schema check, parked-writer durableSink Stop with 500 queued tail events
  (501 lines on fd at store Close, Flush before Close, exact seq/idx on Replay),
  and Runtime.Stop flush-before-close (301 lines at Close, single idempotent
  store Close across two Stop calls).
- stream_coalesce_test.go: real 20ms ticker window flush with exact concat,
  deterministic 64B size-threshold flush (0 below cap, 2 merged batches after
  two threshold crossings, counter reset verified), strict pre-nonchunk and
  pre-live-only ordering + t1t2/m1 FIFO segment order + h1 map cleanup on
  agent_finished, concurrent ticker/add before agent_finished never emitting
  thinking after finish, and idempotent stop joining goroutine via c.done,
  clearing maps, draining `"first-tail1"` and passing post-stop chunks through.
- fanout_coalesce_test.go: 500 thinking chunks <20 events and <64 total sub
  events with exact text before tool call and agent_finished; cross-type
  `[th-one, msg-one, th-two, msg-two]` order exact; 5 rapid Greek chunks
  flushed by time window alone into <5 events with exact concat; live-only
  tool delta / steering-drained ordering and per-handle isolation plus late
  post-finish pass-through; full Run with 200 message + 120 thinking chunks
  verifying ReplaySnapshot text/tokens/status/finished vs uncoalesced reference,
  <20 durable message records, <20 live thinking events before finish, and
  closed sub channel after Run teardown.
- subscription_close_test.go + subscription_unsubscribe_test.go: closeBus
  closes all subs after final fanout, leaves r.subs empty, idempotent,
  Subscribe after closeBus closed & unregistered, Run teardown delivers
  thinking/message before run_finished and closes subs before Done(),
  concurrent Subscribe/emitLive/closeBus stress leaving 0 open channels;
  Unsubscribe delivers buffered then closes, idempotent/nil-safe around
  closeBus and late Subscribe, and 8+4+2+1 goroutine Unsubscribe/emit/closeBus
  stress under -race with 0 send-on-closed panics and empty subs.
- watch_activity_timeout_test.go + watch_activity_lifecycle_test.go: stall
  unsubscribes BEFORE cancel (observed via <-ctx.Done() implying subs==0 and
  events closed); maxTimeout 50ms enforced under 2ms tool-delta flood; launch
  normal completion and 60ms activity-timeout cancel both leave 0 subscribers;
  direct closed-sub ok guard exits within 500ms with rt.Done() still open;
  atomic lastActivity extends life past 30ms timeout during 6ms-period events
  then cancels on stall (~70ms leaf); concurrent emit + cancel race-free.
- holder_test.go: Clear notifies a re-entrant listener that calls a.Get()
  (proves Notify sent outside a.mu) and sees nil runtime; stale Clear does
  not clear or notify; matching Clear notifies once and is idempotent.

RED evidence (observed before production implementation on HEAD 5d9f67aa):
- Behavioral RED on unmodified store/coalescing/subscription/holder/watchActivity
  logic (store.go given minimal non-buffering writer seam s.out.Write per Append
  preserving 1-syscall-per-Append behavior; saved seam diff):
  - store: `batch 0..4 wrote 20 times before Flush, want 0 (buffered)` and
    `Flush produced 0 writes`; `underlying Write calls = 100 for 100 appends
    across 5 flushes, want <= 5 (unbatched is 100)`; Close `underlying writes
    before Flush/Close = 3, want 0` and `Close flush produced 3 total writes`.
  - Runtime.Stop: `store Close calls = 0 (closed=false), want exactly 1`,
    `closed store without flushing sink first`, `lines on fd at store Close = 0,
    want 301`.
  - coalescing: `thinking events delivered to subscriber = 64 for 500 chunks,
    want >0 and < 20` (64-slot sub overflow dropped tool/finish and 2144 of
    2390 text chars: `got 246 chars want 2390 chars`); `received 5 thinking
    events for 5 rapid chunks via time window, want < 5`; `durable agent_message
    records = 200 for 200 chunks, want >0 and < 20`; `sub channel not closed by
    Run teardown`.
  - holder: `ActiveRuntime.Clear did not signal Notify outside lock`,
    `Clear of matching runtime did not signal Notify`.
  - closeBus: `closeBus did not close all subscriber channels (sub1 closed=false,
    sub2 closed=false)`, `len(r.subs) = 2 after closeBus, want 0`,
    `Subscribe() after closeBus returned an open channel`, `Run teardown did
    not close Subscribe() channel` / `len(r.subs) after Run = 1, want 0`, and
    post-stress `len(r.subs) after concurrent closeBus = 900, want 0` with
    `900 Subscribe channels were still open after closeBus, want 0`.
  - commands: `runtime subscribers after watchActivity exit = 1, want 0 (leaked
    subscription)`; launch normal and activity-timeout cancel both
    `runtime subscribers still 1 after launch activity watcher exit, want 0`.
  - Compile RED captured on new symbols: `undefined: newStreamCoalescer`,
    `rt.SubscriberCount undefined`, `rt.Unsubscribe undefined` in
    core/orchestrator and `watchActivity` arity mismatch + `SubscriberCount`
    undefined in core/commands.
- Honest test-bring-up notes (test-only bugs caught by compiler/run and fixed in
  new tests before final GREEN, never touching assertions to hide bugs):
  - watch_activity_lifecycle_test.go initially called unexported orchestrator
    methods (rt.closeBus / rt.emitLive) from package commands and had an unused
    ctx variable; switched to exported rt.Unsubscribe(events) (closes sub
    channel while rt.Done() open — tests the same ok-guard contract from
    commands) and live-only rt.RecordAgentToolCall(..., isDelta=true).
  - stream_coalesce_test.go size-threshold test originally mixed a leading-edge
    pass-through assumption for "lead" with merged-buffering expectation in
    the strict-order test; unified design is pure window/size buffering and
    size-threshold test now asserts exact 5-chunk (60B) no-flush boundary and
    two deterministic 72B size flushes.
  - subscription_unsubscribe_test.go asserted "second" from sub2 without first
    reading sub2's copy of the earlier "buffered" event; fixed to drain
    "buffered" then verify "second" (asserts stronger FIFO on sub2 too).

GREEN verification (final committed code):
- verifyCommand `go test -count=1 -race -cover -timeout 240s ./core/orchestrator/...
  ./core/commands/... ./core` -> exit 0: core/orchestrator 3.892s cov 88.7%,
  core/commands 10.820s cov 70.7%, core/commands/help 1.107s cov 100.0%,
  core 7.644s cov 76.8%.
- New unit tests: all leaf subtests <100ms under -race (orchestrator max 0.07s,
  commands watchActivity max 0.07s, most 0.00-0.04s); -count=5 -race repeat
  runs pass 5/5 in both packages.
- Bug 2 validation step 2 and blast-radius suites (-count=1 -race) all exit 0:
  ./tui -run 'Compositor|Scrollback|Watermark|Stream|Scrolloff|Status|Editor'
  (7.066s); ./tui/orchestrator/... (2.166s); ./core/orchestrator/...;
  ./core/... -run 'Session|Store' (all subpackages ok); full ./internal/app/...
  (74.219s, exit 0). Doc-locked suites `go test -count=1 -timeout 120s
  ./core/commands/ ./config/` exit 0 (6.776s / 5.073s) after docs edit.
- BenchmarkOrchestratorInterleavedStream on final build (`-benchtime=3s -count=1`,
  Apple M4 Pro; note benchmark drives forwarder/engine directly, not Runtime
  coalescer): single_80 cpu_pct 9.547, term_kb_s 231.8, esc_3j 0; agents2_80
  cpu_pct 11.81 (<25%), term_kb_s 142.5 (<500), esc_3j 0; agents3_180 cpu_pct
  13.99 (<30%), term_kb_s 174.4 (<800), esc_3j 0 — consistent with / slightly
  better than M3.2 (9.932/238.0, 12.17/142.4, 14.45/174.4).

Real-PTY end-to-end CPU comparison (bug 2 Validation step 3, M3.3 Step 6):
- Setup: `goa-before` built from detached `git worktree` at pre-Wave-3 commit
  `91b402bd` and `goa-after` built from final M3.1+M3.2+M3.3 working tree
  (`./cmd/goa`, -trimpath). Reused M3.1's identical PTY harness (`ptycpu`, copied
  to /tmp/m33-work/ptycpu with m33-pty scratch prefix): real PTYs 153x45,
  TERM=xterm-kitty with Kitty CSI ?u answered (`\x1b[?7u`), isolated HOME /
  GOA_HOME (parent home with `.goa/config.yaml`) and scratch project dir,
  in-process mock SSE HTTP server on 127.0.0.1:0 inside driver process.
  Mode `single`: wire-main streams 910 `main-t%04d` reasoning chunks + 140
  `main-body-%04d` content chunks at 14ms. Mode `orch`: real
  `/orchestrate:new:objective=...,template=ptyhub` hub run — wire-coord turn 1
  streams 20 thinking chunks + 2 parallel `delegate` tool_calls (`new_agent:true`,
  tasks TASKTAG=alpha / TASKTAG=beta) spawning 2 genuinely concurrent executors
  (observed maxActiveExec=2 on all 4 orch/single runs: 2 for orch) whose
  wire-exec turns stream 910 `exA-t`/`exB-t` + 140 body chunks each at 14ms.
  Non-periodic varied phrases + hash hex avoid stream-loop detector.
- External `ps -o %cpu=,time= -p <pid>` sampled every 1s over 10s steady window
  + `ps time=` CPU-time delta over wall window; full unbounded PTY stream saved
  to .raw and replayed offline through tui.TermEmulator(45,153) with 13 saved
  45-row filmstrip frames per run (/tmp/m33-work/filmstrip-<label>.txt).
- Four runs executed strictly SEQUENTIALLY (never overlapping), one at a time:
  - before-single (91b402bd): PID 22308, mock port 59236 | cpuTimePct=47.29,
    ps %cpu mean=46.60, 193.1 KB/s steady, steady \x1b[3J=0, post-init \x1b[3J=0
    / \x1b[2J=0, post-init bytes=2,800,808, modelCounts wire-main=1.
  - before-orch   (91b402bd): PID 22931, mock port 59246 | cpuTimePct=111.55,
    ps %cpu mean=110.03, 2392.6 KB/s steady, steady \x1b[3J=259, post-init
    \x1b[3J=335 / \x1b[2J=335, post-init bytes=37,200,205, maxActiveExec=2,
    modelCounts wire-coord=3 wire-exec=2.
  - after-single  (M3.3):     PID 23756, mock port 59257 | cpuTimePct=46.88,
    ps %cpu mean=45.85, 195.2 KB/s steady, steady \x1b[3J=0, post-init \x1b[3J=0
    / \x1b[2J=0, post-init bytes=2,841,698, modelCounts wire-main=1.
  - after-orch    (M3.3):     PID 24378, mock port 59264 | cpuTimePct=79.26,
    ps %cpu mean=77.43, 139.4 KB/s steady, steady \x1b[3J=0, post-init
    \x1b[3J=0 / \x1b[2J=0, post-init bytes=2,118,624, maxActiveExec=2,
    modelCounts wire-coord=3 wire-exec=2, errors=0 on all 4 runs.
- Orchestrator improvements (before-orch -> after-orch) and targets:
  - ps %cpu mean 110.03% -> 77.43% (-29.6%); CPU-time % 111.55% -> 79.26% (-28.9%).
  - Steady terminal output 2392.6 -> 139.4 KB/s (17.2x reduction); total
    post-init PTY bytes 37.20 MB -> 2.12 MB (17.6x reduction).
  - CSI \x1b[3J wipes post-init 335 -> 0 (steady 259 -> 0); CSI \x1b[2J 335 -> 0.
  - after-orch CPU vs normal single-stream after-single measured identically:
    ps %cpu 77.43 / 45.85 = 1.69x, CPU-time 79.26 / 46.88 = 1.69x — BOTH within
    ~2x target. Normal single-stream CPU unchanged (46.60% -> 45.85%).
- TermEmulator full-uncapped absolute-index harvest (tracking ScrollbackBase
  across ring evictions without dropping scrolled-off rows) and filmstrips:
  - after-orch: harvested 5,760 rows (vs before-orch 152,776 rows — 26.5x fewer),
    ScrollbackGeneration changes after initial draw = 0 (vs before-orch 4,492),
    all 910/910 exA-t, 910/910 exB-t, 140/140 exA-body and 140/140 exB-body
    tokens present, order_violations = 0 (before-orch: 710), label_violations
    = 0 (before-orch: 124,909), mixed_rows = 0 (0 cross-agent rows).
    after-single: all 910/910 main-t and 140/140 main-body tokens present,
    0 order violations, gen drops 0, clean footer/spinner/title.
  - Filmstrip frames visually inspected (guideline #5): steady-05s shows crisp
    strictly alternating tail-only thinking blocks (`▾ executor·2 thinking...`
    exA-t0420/exA-t0421 merged per line, `▾ executor thinking...` exB-t0422 ...)
    with coalesced multi-token lines, clean live status `⬢ executor thinking...`,
    `┨ steer all ┠` divider, and `(mock)` footer with live token stats.
    stream-end-pre-quit shows complete body tokens through exA-body-0139 /
    exB-body-0139, `■ executor ok` x2, `⚡ ■ orchestration bold.pike finished`,
    clean dividers, spinner and `steer all` cleared, footer
    `(mock) m31-coord • medium` / `(mock) m31-exec • medium`.
  - Pre-existing coordinator synthesis rendering note (unchanged from M3.1,
    identical on 91b402bd): `synth_found=false` in final-ring-only counter on
    both before-orch and after-orch with identical `wire-coord=3` modelCounts
    (M3.1 contract fact (c): later hub coordinator turns emit `↻ orchestrator`
    marker without new EvAgentStarted so `reg.get` is nil for those content
    chunks); executor streams, completeness, ordering, labels, and chrome all
    verified clean above.

Process/port/scratch/worktree cleanup (project rules: never trust SIGINT/SIGTERM):
- Clean exit attempted via `/quit` + Enter first with armed 5s SIGKILL fallback
  (kill -9 path never uses SIGINT/SIGTERM). All 4 goa child PIDs exited cleanly
  via `/quit`: 22308 (before-single), 22931 (before-orch), 23756 (after-single),
  24378 (after-orch) — exited_cleanly=true, exit_code=0, killed_with_kill_9=false
  (SIGKILL escalation armed for each, not needed).
- Per-driver post-exit checks on all 4: `ps -p <pid>` fails (ps_gone=true), exact
  argv0 scan in `ps -axo pid=,args=` finds 0 processes for each binary
  (pgrep_gone=true), mock `http.Server` Shutdown+Close completed and TCP dial
  to mock port fails (mock_port_closed=true). Mock servers ran in-process in
  ptycpu driver — no separate mock child PID left to stop.
- External shell verification after all runs: `ps -axo pid=,args=` grep for
  goa-before / goa-after / ptycpu / m33-pty = 0 matches; `pgrep -f
  '/tmp/m33-work/goa-'` = 0 matches; `nc -z` TCP checks to ports 59236, 59246,
  59257, 59264 all fail (all 4 closed); `ls -d /tmp/m33-pty-*` = none (each
  m33-pty-<label>-* scratch root deleted ONLY after process death and port
  closure verified: scratch_deleted=true for all 4).
- Detached baseline worktree `/tmp/m33-work/wt-91b402bd` removed via
  `git worktree remove` and `git worktree prune`; `git worktree list` contains
  only main worktree `/Users/muaddib/dev/goa`. No browser sessions or goa
  server processes were started.

Quality gates (4 tools run as 4 separate standalone commands, never chained
with `;` or `&&`):
- `go vet ./...`: exit 0 (no output).
- `staticcheck ./...`: exit 0 (no output).
- `gocognit -over 15 .`: exit 1 due solely to exact 30 pre-existing baseline
  entries (sorted set diff against pre-M3.3 baseline: exact 30==30 match,
  0 new, 0 missing, 0 findings on any changed/new function — verified by
  direct `gocognit -over 15` on all 19 changed/new .go files returning 0).
- `gocyclo -over 12 .`: exit 1 due solely to exact 26 pre-existing baseline
  entries (sorted set diff against baseline: exact 26==26 match, 0 new,
  0 missing, 0 findings on any changed/new function — direct `gocyclo -over 12`
  on all 19 changed/new .go files also returns 0).

`bugs.md` DONE marking, contracts, and Execution status are committed
separately in the immediately following `docs(bugs)` commit per M1.2–M3.2 pattern.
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


## Original item from `bugs.md` (verbatim)

The section below is reproduced byte-for-byte from `bugs.md` at `66a7080be194594ed45be9b65e11269820aa45c2` before reduction (including Observed/Expected, root-cause context, related defects, fix plan, test approach and validation steps):

## High CPU usage in orchestrator mode

- **Observed:** Running `goa` as an orchestrator consumes significantly more CPU than normal `goa` sessions, even outside of active model/tool work.
- **Expected:** Orchestrator idle/background CPU usage should be comparable to a normal `goa` session, with no busy-looping or excessive polling/tick/render overhead.

### Context & root cause

**Measured baseline vs interleaved streaming (real `tui.TUI` `engine.RunLoops()`, `probeTerm` 153×45, 300 prefilled system messages, events fed through production `App.handleOrchViewEvent` via `a.apply`, process CPU from `syscall.Getrusage(RUSAGE_SELF)`, terminal output bytes counted atomically):**

| Scenario | Process CPU | Terminal bytes/s | Notes |
| --- | --- | --- | --- |
| Idle attached orchestrator view (no stream) | **0.2%** | ~0 KB/s | No idle busy-loop in TUI engine itself |
| Running `bash` tool widget, spinner on, no token stream | **3.0%** | 4.9 KB/s | Spinner/tool live strip only |
| Normal main-agent thinking stream (80 events/s) | **13.3%** | **221.5 KB/s** | Baseline normal `goa` |
| Orchestrator 1 agent thinking stream (80 events/s) | **12.4–13.8%** | ~200 KB/s | Comparable to normal `goa` |
| Orchestrator **2 interleaved** agent thinking streams (80 events/s) | **57.5%** (up to **100.1%** with larger state) | **3,812 KB/s** (up to **8,031 KB/s**) | ~4–8× normal CPU, ~17–36× terminal bytes |
| Orchestrator **3 interleaved** agent streams (180 events/s total) | **88.9%** | **7,511 KB/s** | ~7.5 MB/s to terminal at ~30 fps |

Also note: (a) an attached view after run end is cheap on its own (0.2% CPU — rejects the hypothesis of a post-run timer spin; `Active()` staying true is a steering-routing bug, not an idle CPU spin), (b) pooled specialist agents can fire occasional background `idle_summarize` model work via 300s `time.AfterFunc` timers after release (`internal/app/orchestrator_adapter.go:304-317` — minor contributor, not the multi-MB/s storm), and (c) CPU of the external terminal emulator (kitty/Ghostty/tmux) processing `\x1b[2J\x1b[H\x1b[3J` plus megabytes of row redraws at 30 Hz is **additional** system CPU on top of `goa`'s own process CPU. Clarification of Observed wording: orchestration streaming overlaps tool/model work (interleaved specialist thinking/content), so the user experiences high CPU "during orchestration" whenever ≥2 roles emit tokens interleaved; once streaming stops, the compositor storm stops.

**`pprof` CPU profile of the 3-agent 180 events/s run:**
- `tui.(*Compositor).Render`: **87.86%** cumulative.
- `handleMidTranscriptEdit`: **85.94%** cumulative.
- `ansi.Width` / `visibleWidth`: **85.62%**; `uniseg.StepString`: **74.12%**.
- `drawWindowResetScrollback`: **43.45%**; `Scene.compose`: **43.45%**.
- `go tool pprof -list handleMidTranscriptEdit`: all **2.69s** cumulative sits on `tui/compositor_frame.go:195` (`scene.compose(0)`, 1.33s) and `:196` (`drawWindowResetScrollback`, 1.36s) inside the `scrollOffUnstable` branch (`:189-196`).

**Mechanism of the full-scrollback-reset storm (primary cause):**

1. All role agents stream into **one shared `ChatViewport`** (`internal/app/orchestrator_view_forwarder.go:97-119` `handleOrchViewEvent` → `handleAgentThinking` / `handleAgentContent` in `internal/app/agent_streams.go:217-283` with `isDelta=true`). Each agent has a persistent stream entry in `agentStreamRegistry` (`state.thinking` / `state.content` builders and `thinkView` / `contentView` handles keyed by `agentID`).
2. `ChatViewport.UpdateAgentThinking` / `UpdateAgentContent` (`tui/chat_viewport_messages.go:268-325`) find their target via `lastAgentEntryIndex(label, ...)` (`:312-325`), which scans for the **last entry with that label — not the last entry of the viewport**. Once another agent's block, a tool-call widget, or a lifecycle system line has been appended below agent A's block, agent A's next chunk mutates an **older, non-last entry** (`e.dirty = true`, `cv.generation++`).
3. Growing a non-last transcript entry shifts every row below it downward (both visible-window rows and off-screen rows). Two consequences compound:
   - `ChatViewport.rebuildFrame` fast path `updateLastEntry` (`tui/chat_viewport.go:360-377`) requires `len(dirty) == 1 && dirty[0] == len(cv.entries)-1`. Non-last mutations fail that check → `fullRebuild` (`:512-544`) on every frame.
   - In `handleMidTranscriptEdit` (`tui/compositor_frame.go:159-230`), shifted row positions in the off-screen range trip `scrollOffUnstable` (`:189`, implemented at `:461-480` using `scrollRowShifted` `:485-499` against `curIndex`). The buried-growth fast path `growthAboveWindow` (`:173`) requires the visible window rows to be **unchanged** (`windowUnchanged`); during interleaved multi-agent streaming the bottom agent block and tool widgets are also growing/changing, so `windowUnchanged` is false. It therefore falls into `scrollOffUnstable` at `:189-196`: `scene.compose(0)` + `drawWindowResetScrollback` (`:292+`).
4. `drawWindowResetScrollback` emits **`\x1b[2J\x1b[H\x1b[3J`** (clear screen + **clear terminal scrollback**) and re-emits the entire transcript off-screen rows through `writeRowText` / `truncateToWidth` / `ansi.Width` (`uniseg` grapheme segmentation). Doing that up to **30 times per second** (33ms `frameInterval`, `tui/tui.go:471-613`) is what produces 3.8–8.0 MB/s of terminal bytes, 74–85% CPU in width/scrollback code, and forces the user's terminal emulator to erase and rebuild its scrollback buffer continuously (extra external CPU + flicker risk). The compositor's `scrollOffUnstable` guard is a **safety mechanism protecting against duplicated/garbled terminal scrollback** — it must **not** be deleted or weakened (Hard Rule 1). The bug is the app feeding it mid-transcript growth on every frame.

**Secondary per-chunk overhead on `commandLoop` (dominates residual CPU/syscall/JS cost once compositor storm is fixed):**

- **Per-token UI chrome + goja JS calls:** `drainOrchView` (`internal/app/orchestrator_view_forwarder.go:70-92`) calls `updateOrchInputPrompt()` and `updateOrchFooterStats()` on **every** event including every thinking token chunk. `updateOrchFooterStats` → `buildOrchFooterRow` (`internal/app/orch_tabs.go:115-127`) → `orchQuotaForProvider` (`internal/app/orch_quota.go:27-42`) → `ui.RenderProviderStatus("quota", pid)` → `plugins/bridge_extended_surface.go:78-92` **goja `tryEnterFrame` + JS call per footer row per token chunk** on `commandLoop`. `Editor.SetTitle` (`tui/editor.go:216-218`) writes unconditionally without comparing current title, dirtying editor layout every chunk.
- **Per-token blocking session JSONL writes on `commandLoop`:** `persistOrchViewEvent` (`orchestrator_view_forwarder.go:136-186`, `orchLogText` `:158-186`) calls `store.WriteEvent` for every `EvAgentMessage` and every `EvAgentThinking` chunk (persisting `"(thinking) " + chunk` fragments as system `OutputEvent`s) synchronously on `commandLoop`. `core/sessionstore.go:56-137` `sessionWriter.Write` pushes onto a bounded channel (`ch` cap 256, `sw.ch <- ev` blocks caller when full) and its writer goroutine runs `json.Marshal` + `bw.Flush()` **disk syscall per event**. Bursts above 256 events or slow disk stall `commandLoop` directly.
- **Per-token unbuffered durable store syscalls + fanout:** `RecordAgentMessage` / `RecordAgentThinking` (`core/orchestrator/runtime_record.go:47-64`) call `r.emit` per chunk → `FileEventStore.Append` (`core/orchestrator/store.go:118-139`) does `json.Marshal` + unbuffered `s.f.Write` per event (`Flush` is a no-op at `:145` even though `durableSink` batches up to 128 events and calls `Flush()` at `durable_sink.go:93-130`), plus per-chunk non-blocking fanout over `r.subs` (`runtime.go:194-203`).
- **Status label thrash + log file writes per chunk:** `handleAgentThinking` / `handleAgentContent` call `statusMsg.Show(state.label + " thinking...")` / `" answering..."` on every chunk. Interleaved agents alternate labels, so `StatusMsg.Show` (`tui/status.go:121-154`) sees a changed string every chunk and writes `log.Printf("[StatusMsg] Show(...)")` to `.goa/crash.log` plus fires `onFrameChange` → `chat.InvalidateRunningToolWidgets()` (`internal/app/tui.go` `finalizeTUI` ~`:383-388`).
- **Activity watcher timer churn + leaked subscriptions:** `watchActivity` (`core/commands/orchestrate.go:714-765`) runs `timer.Stop`/drain/`timer.Reset` on **every** subscribed runtime event (every token chunk) and subscribes via `rt.Subscribe()` without ever unsubscribing (`r.subs` in `core/orchestrator/runtime.go:210-226` only grows and channels are never closed). `drainOrchView` also uses `case ev := <-sub:` (`orchestrator_view_forwarder.go:80`) without `ok` — if subscriber channels are ever closed (needed for clean unsubscribe), that pattern would spin hot on zero values unless guarded.
- **Pool background work (minor, bounded):** releasing a specialist returns the `*agentic.Agent` to the idle pool where a 300s `idle_summarize` `time.AfterFunc` can still schedule background summarization (`orchestrator_adapter.go:304-317`). Keep on radar; not a steady CPU loop.

### Related defects found

- **`reconcileAgentContent` divergent branch mutates buried entries mid-transcript** (`internal/app/agent_streams.go:184-193`): when accumulated content diverges from `state.content.String()` it calls `a.subs.chat.UpdateAgentContent` on the old entry even if other entries were appended below — same `fullRebuild` + `scrollOffUnstable` trigger at turn end/reconcile time.
- **Label-keyed update collision risk:** `lastAgentEntryIndex(label, ...)` (`tui/chat_viewport_messages.go:312-325`) matches by label string rather than tracked entry identity; two concurrent agents sharing a role label (parallel `delegate(coder)` fanout, `handle.go:198-201` explicitly notes parallel same-role delegations exist) can update each other's blocks or interleave text into one label's last block.
- **Post-finish status spinner resurrection (shared with bug 3):** `run_finished` and `agent_stats` / late chunks can arrive close together (incident seq 1754 `run_finished` followed by seq 1755 `agent_stats`; crash screen froze with `⣾ executor tool calling: bash`); per-chunk status updates after `src.Done()` can re-show `thinking...` / `answering...` or keep tool spinner active instead of terminal status. Ensure open segment status updates stop once agent/source finishes.
- **`Runtime.Subscribe` has no `Unsubscribe` and `closeBus` never closes subscriber channels** (`core/orchestrator/runtime.go:210-226`): channel leak per `watchActivity` / TUI watcher / probe per run, and `fanout` iterates stale subs forever.
- **Minor translation hygiene:** `translateAgentMessage` / `translateAgentThinking` (`internal/app/orch_view_source.go:71-85`) omit `IsDelta` while `handleOrchViewEvent` hardcodes `true` (`orchestrator_view_forwarder.go`). Today that hardcode is why text accumulates (verified by probe — `IsDelta` omission is **not** a text-truncation bug). Align them cleanly (`IsDelta: true` in live translator + pass `ne.IsDelta`) only together with tests proving non-delta/snapshot paths are unaffected.

### Fix plan

Guiding rule: **measure baseline first, fix the app-side non-tail streaming pattern (primary cause), then measure again before each secondary step.** Do not weaken `tui` compositor anti-duplication guards (`scrollOffUnstable`, `scrollRowShifted`, watermarks, `drawWindowResetScrollback`) — they are correct defenses; fix `internal/app` stream handling so normal multi-agent streaming never triggers them.

1. **Primary fix — strictly tail-append open stream segments in shared chat** (`internal/app/agent_streams.go`, `tui/chat_viewport_messages.go`, `internal/app/orchestrator_view_forwarder.go`):
   - **Track segment identity and last-entry position, never label-scan for mutation.** Add to `tui/chat_viewport_messages.go` small O(1) identity/position-safe methods rather than scanning all labels on every token:
     - Track the concrete entry pointer/token when a stream block is created (inspect `AddAgentThinkingBlock` / `AddAgentContent` return values — they return or create the entry/view handle stored in `state.thinkView` / `state.contentView`; use that identity). Expose `func (cv *ChatViewport) IsLastEntry(e *ChatEntry) bool` (or equivalent entry type — match `cv.entries` element type in `tui/chat_viewport.go`) and `func (cv *ChatViewport) UpdateLastAgentThinking(e *ChatEntry, label, text string) bool` / `UpdateLastAgentContent(...)` that verify `len(cv.entries) > 0 && cv.entries[len(cv.entries)-1] == e` (O(1)) before setting `e.dirty = true; cv.generation++` and return `false` otherwise so caller opens a new tail block instead of touching a buried entry. Keep existing `UpdateAgentThinking`/`UpdateAgentContent` signatures working for external callers, or route them through identity check if callers pass tracked views — do not break existing callers' tests (`go test ./tui/...` must stay green).
   - **Enforce tail-only growth invariant in `agentStreamRegistry`:** maintain a small stream tracker (either on `agentStreamRegistry` as `tailOwner string` + `tailKind streamSegmentKind` + `tailEntry` pointer, or a small `tailStreamTracker` struct with `beginOrContinue(...)`, `endOpen()` methods — keeps `handleAgentThinking`/`handleAgentContent` gocognit ≤15/gocyclo ≤12):
     - Before mutating an open `thinking` or `content` segment for `agentID`: check both (a) this is the same open segment owner & kind (no other agent block and no other segment kind opened after it in shared chat) and (b) `cv.IsLastEntry(trackedEntry)` is true (nothing — tool widget, system line, lifecycle status, reconciliation block — has been appended below it).
     - If either check fails: close the old logical segment (`state.endSegment()` without rewriting the old bubble's rows) and open a **new** thinking/content block at the bottom (`AddAgentThinkingBlock` / `AddAgentContent` — use the exact add methods currently used when `state.thinkView`/`contentView` is nil) with fresh builder + tracked entry. New rows therefore **only ever append at the tail** of `cv.entries`.
   - **Break open segments before appending non-stream transcript entries:** in `handleOrchViewEvent` (`orchestrator_view_forwarder.go:97-119`), when an event appends a non-segment transcript row (tool call widget add, tool result append line, lifecycle/system status line added to `ChatViewport`), call the registry helper to mark current tail segment(s) closed (`endOpenTailSegments()` — without deleting existing entries or clearing registry `content` accumulation needed for final result). In-place updates to an existing tool widget that do not change row positions above (`e.dirty` on last widget only) are fine; any row-count change happens strictly at the bottom. Closing logical segment on interleaving produces natural chat flow `agent A text → agent B text → tool call → agent A text (new block)` and keeps mid-turn coherence (`agent_streams` builders may reset per visual segment while `handle` `h.msg` accumulation in `core/orchestrator` remains untouched — verify `h.AppendMessage` path in adapter does not depend on `agentStreamRegistry` builders; `h.msg` is accumulated in `AgentHandle.AppendMessage`, separate from UI builders, so final delegation answers are unaffected).
   - **Fix `reconcileAgentContent` divergent branch** (`agent_streams.go:184-193`): only update in place via identity-checked last-entry update when segment is still last entry; otherwise close old segment and append a reconciliation continuation block at the tail with the missing/full reconciled text so no buried entry row count changes. Keep non-divergent path fast and idempotent (existing `orchestrator_content_dedup_test.go` must pass).
   - **Stop status/stream updates after finish:** when `endAgentStream(agentID)` runs (agent finished) or `applySourceFinished` runs, clear `statusMsg` spinner when no other agent is actively streaming (`statusMsg` has clear/hide method — check `tui/status.go` for `Clear`/`Hide`/`SetText("")` and use existing method), and ensure late chunks arriving after `agent_finished` for that handle open clean segments without resurrecting a stale "thinking..." label after run end.
   - **Expected compositor behavior after Step 1:** steady pure streaming mutates only the last entry (`len(dirty)==1 && dirty[0]==len-1`) → `updateLastEntry` fast path + compositor `renderDiff`; tool/system appends only append rows at bottom → normal append path. `scrollOffUnstable` stays intact for genuine mid-transcript edits (user edits, resize, history reconciliation) and simply stops firing on multi-agent token streams. Alternative design (separate per-agent chat viewports via `agentRegistry` T5 tabs) considered and rejected: simplified UI intentionally removed tabs and shows one conversation; tail-append segment rotation preserves current single-chat UX with smaller blast radius.

2. **Secondary UI overhead — eliminate per-token goja calls, title churn, and status log spam** (`internal/app/orchestrator_view_forwarder.go`, `internal/app/orch_quota.go`, `internal/app/orch_tabs.go`, `tui/editor.go`, `internal/app/agent_streams.go`, `tui/status.go`):
   - `tui/editor.go` `SetTitle`: return immediately if `s == e.title` (plus verify no dirty flag needed when unchanged). Also in `orchestrator_view_forwarder.go` compute target title cheaply and call `SetTitle` only when changed; drive `updateOrchFooterStats()` from `EvAgentStats` / lifecycle / run events (token stats already throttled via `AgentHandle.EmitLiveStats` and `statsEmitUnix` in `core/orchestrator/handle.go:193-196`) or throttle footer rebuilds to the existing `liveStatsInterval` (~200ms) instead of running on every `EvAgentThinking`/`EvAgentMessage` chunk.
   - `internal/app/orch_quota.go`: inject quota-string lookup behind a small function field/interface on the quota helper struct (`type orchQuotaResolver struct { render func(string, string) string; mu sync.Mutex; cache map[string]quotaCacheEntry; ttl time.Duration }` or minimal closure cache with `sync.Mutex`) caching `RenderProviderStatus("quota", pid)` result per provider ID with short TTL (e.g. 5s, reset on provider/config change) so goja (`plugins/bridge_extended_surface.go:78-92`) is never entered per token chunk on `commandLoop`. Keep pure row-formatting logic separate from cache/JS lookup for unit testing (SOLID).
   - `internal/app/agent_streams.go` status updates: maintain an `activeLabels` set (or single current status label updated at most once per 200ms tick / on set membership change) instead of alternating `statusMsg.Show(label + " thinking...")` on every chunk across agents — only call `Show` when the chosen status text actually changes. In `tui/status.go:121-154` gate the `log.Printf("[StatusMsg] Show(...)")` line so repeated text changes are rate-limited (e.g. at most once per second per message instance) or log only spinner start/stop — keeps crash log useful without writing per token. Ensure `StatusMsg.Show` already no-ops `onFrameChange` when text is identical (verify in `tui/status.go`; add equality guard if missing).
   - `internal/app/orchestrator_view_forwarder.go` `drainOrchView`: use `case ev, ok := <-sub:` and on `!ok` exit the subscription loop cleanly (`return` after clearing state if appropriate — coordinate with bug 1/3 view-finish behavior so closed subscriber channel after `closeBus` does not prematurely detach while `Done()` still needs handling: select on `sub`, `src.Done()`, and `stop` channel explicitly).

3. **Decouple session transcript persistence from per-token `commandLoop` writes** (`internal/app/orchestrator_view_forwarder.go` `persistOrchViewEvent` / `orchLogText`; `core/sessionstore.go` only if an async enqueue helper belongs there):
   - Stop writing per-token `"(thinking) "` fragments as individual system `OutputEvent`s to session JSONL. Instead accumulate live thinking/text deltas per `(agentID, kind)` segment in a small bounded coalescer in forwarder (keyed map with mutex or confined to one goroutine — note `handleOrchViewEvent` runs on `commandLoop` today, while `drainOrchView` calls `a.apply` on `commandLoop` via `commandLoop` handoff; verify threading in `orchestrator_view_forwarder.go` before choosing mutex vs single-goroutine ownership — use mutex on coalescer so safe regardless).
   - Persist complete segments on segment close / tool call / agent finish / run finish, and flush in-progress segments periodically (e.g. every 2s or when accumulated text exceeds 32 KiB) so a crash loses at most ~2s of partial text while normal runs persist complete text. Hand completed `OutputEvent` batches to the session writer via a **non-blocking or bounded-async enqueue** that never blocks `commandLoop` on disk: preferred SOLID approach is a tiny background `orchSessionPersister` worker owning its own FIFO slice + wake channel (buffered channel cap e.g. 256 + mutex-protected pending queue with soft bound and drop-counter metric/log for overflow rather than blocking UI; flush `store.WriteEvent` from worker goroutine). Never drop tool calls, tool results, lifecycle events, or final assistant text (enqueue critical events with guaranteed delivery queue — only thinking logs are coalescible). On `EvSourceFinished` / forwarder stop, flush pending batches before closing writer handle if owned by app shutdown.
   - Keep event schema (`OutputEvent` system role lines format for persisted segments) compatible with session resume (`core/sessionstore.go` `WriteEvent` `:251-273` and resume loader) — check how session resume renders system `"(thinking)"` lines: aggregate flushed thinking into coherent `(thinking)` blocks (trim whitespace prefixes consistently) instead of thousands of 1-token `"(thinking) "` fragments, or omit thinking fragments from session JSONL and persist assistant messages/tool calls only if session resume tests show thinking fragments are noise — **decide by checking `sessionstore` tests and resume rendering first**; recommended: persist aggregated thinking blocks on segment close and final assistant text once, never per-token fragments. Grep docs (`docs/ORCHESTRATOR.md`, `docs/SESSION*`) for `(thinking)` references and update any documented format plus tests asserting per-chunk session lines.

4. **Durable event batching, live fanout coalescing, and subscription lifecycle** (`core/orchestrator/store.go`, `core/orchestrator/durable_sink.go` only if flush contract needs check, `core/orchestrator/runtime.go`, `core/orchestrator/runtime_record.go`, `core/orchestrator/holder.go`, `core/commands/orchestrate.go`):
   - **`FileEventStore` buffered writes flushed on `Flush()` and `Close()`** (`store.go:118-145`):
     - Wrap `s.f` in `bufio.NewWriter(s.f)` protected by the store's existing mutex (verify struct fields in `store.go`; add `bw *bufio.Writer` and keep `mu` around `Append` and `Flush` and `Close` so `Append` vs `Flush` cannot interleave bytes mid-line).
     - `Append` marshals to a byte slice, appends `'\n'`, writes to `bw` (check write error and return it). `Flush() error` calls `bw.Flush()` (writes batched bytes to OS file descriptor in one or few `write` syscalls — no `fsync` needed per batch since current code never fsyncs either and OS page cache durability semantics stay identical). `Close()` calls `bw.Flush()` before `s.f.Close()`.
     - Verify `durableSink` (`durable_sink.go:93-130`) calls `Flush()` after each batch and on `Stop()`/drain — ensure `Runtime.Run` teardown (`runtime.go:232-297`) drains/stops durable sink (`Stop` closes sink — verify `Stop` flushes remaining queued events before closing store; read `durable_sink.go` `Stop` before relying on it, add flush-before-close in `Stop` if not already guaranteed). Result: disk write syscalls drop from 1-per-token to 1-per-batch, while `.goa/orchestrator/<run>/events.jsonl` line schema and `ReplaySnapshot` compatibility (`run_snapshot.go`) stay **100% unchanged**.
   - **Coalesce token-chunk fanout for live UI to frame rate (~30 Hz) without reordering lifecycle events** (`runtime_record.go:47-64` or a small `streamCoalescer` in new file `core/orchestrator/stream_coalesce.go`):
     - Rather than `emit`ing every 2–5 character token chunk to durable sink + `subs` separately, coalesce `EventAgentThinking` and `EventAgentMessage` per `(handleID, type)` over a short window (~25–33ms ticker per active handle stream or flush on size threshold 2 KiB / non-chunk event) by concatenating `Text` and emitting **one combined `Event` through `r.emit`** (so both durable store and live subscribers get the coalesced event — `Text` concatenation is associative and identical on `ReplaySnapshot`, which concatenates `agent_message`/`agent_thinking` text; verify `EventAgentThinking`/`EventAgentMessage` payloads carry text in the field `ReplaySnapshot` reads — inspect `RecordAgentThinking`/`RecordAgentMessage` payload keys before concatenating, and preserve `IsDelta` flag semantics expected by consumers: `orch_view_source.go` translates both to view events; since `handleOrchViewEvent` treats deltas as append, coalesced text appended once equals N small appends).
     - **Ordering guarantee:** before emitting any non-coalesced event for a handle (tool call, tool result, stats, `agent_finished`, steering drained, etc.), synchronously flush that handle's pending coalesced chunks first so `agent_message` chunks always appear before `agent_finished` and tool messages never overtake earlier text. Ensure per-handle stream state map is cleaned on `agent_finished` and on `Run` exit (flush all remaining then stop tickers; zero goroutine leaks — test with goroutine count / explicit `done` channel wait).
     - Keep `EventAgentMessage` non-chunk/whole-message callers (if `RecordAgentMessage` is also called with complete non-delta text — check callers/flags in `runtime_record.go` and `handle.go`; if `IsDelta` flag exists on payload, only coalesce deltas and pass through non-delta events immediately after flush).
   - **Subscription lifecycle (`runtime.go` `Subscribe`/`Unsubscribe`/`closeBus`/`fanout`):**
     - Add `func (r *Runtime) Unsubscribe(ch <-chan Event)` (match `Event`/`chan RuntimeEvent` actual type in `runtime.go`) that removes channel from `r.subs` under `r.subsMu` and closes it while holding `r.subsMu`. `fanout` (`:194-203`) must hold the same `r.subsMu` (or RLock for non-blocking send while `Unsubscribe` takes write lock to remove+close — classic safe pattern: hold `mu` during non-blocking select-default sends so channel cannot close mid-send) so `Unsubscribe` and `closeBus` can never race into `send on closed channel`.
     - In `closeBus` (`:219-226`), after final `run_finished` has been fanned out, close and clear all `r.subs` channels under `r.subsMu` so consumers doing `case ev, ok := <-sub:` terminate cleanly without leaks.
     - Update `watchActivity` (`core/commands/orchestrate.go:714-765`) to `sub := rt.Subscribe()` + `defer rt.Unsubscribe(sub)` and select `ev, ok := <-sub` (on `!ok` check run done / return rather than spin). Also handle `drainOrchView` `sub` closure safely (see Step 2).
     - Coalesce `watchActivity` timer resets: record `lastActivity` atomic timestamp on events (cheap atomic store, no timer syscall per token) and run a single `time.Ticker` at `timeout/4` (bounded min 1s, max 5s — or fixed 1s tick for typical timeout) checking `time.Since(lastActivity) >= timeout` to trigger `cancel`. This eliminates per-token `timer.Stop`/`drain`/`Reset` syscalls and makes `activityDeadlineReached` race-free via atomics (`lastActivity` atomic int64 unix-nano). Check existing `runContextWithActivityTimeout`/`activityDeadlineReached` unit tests (`core/commands` tests) and update them to test behavior via deadlines, not internal timer structure.
   - **`ActiveRuntime.Clear` notification (`core/orchestrator/holder.go:64-70`):** after clearing `h.rt` under lock, invoke `Notify()` listeners outside the lock (match how `Set`/other mutators notify in `holder.go` so no deadlock/re-entrant lock) so footer/prompt/`maybeSteerOrchestrator` observers update immediately when run detaches.

### Test approach

1. **Compositor black-box regression tests (RED first — these fail on unmodified code with thousands of `\x1b[3J` resets and MB of output):**
   - New `internal/app/orchestrator_stream_compositor_test.go` driving real `ChatViewport` + `Compositor` + `tui.TUI` render loop (or direct compositor render loop used by `tui/compositor_*_test.go` harnesses — reuse `tui` test helpers pattern without importing internal test-only symbols across packages; if harness lives in package `tui` tests, write the compositor-level black-box test in `tui` or run `App` handlers with real engine in `internal/app` like probe did — probe already proved `engine.RunLoops()` + `a.apply` works in `internal/app` package tests, so use that exact setup with **unbounded byte capture + `tui.TermEmulator`**):
     - Prefill `ChatViewport` with 300 realistic markdown/ANSI lines (include wide CJK characters and emoji so `ansi.Width`/`uniseg` row math is genuinely exercised) at terminal sizes 153×45 and 80×24.
     - Feed interleaved `EvAgentThinking`, `EvAgentMessage`, tool-call add, and lifecycle events from **2 agents (A, B alternating)** and from **3 agents (A, B, C)** through production `App.handleOrchViewEvent` (via `a.apply` / `engine` command loop as production does), letting 33ms frames render naturally (or driving deterministic `RequestRender` + frame advance so test runs `<100ms` deterministically — prefer driving frame ticks explicitly via test render hook / compositor render calls synchronously so no wall-clock sleeps and `<100ms` runtime, plus one real `RunLoops()` benchmark for timing measurement).
     - **Assertions on real terminal byte stream (black box, never weakened):**
       - Count `\x1b[3J` (scrollback erase) and `\x1b[2J` occurrences after initial setup frame: **must be `0`** across 200+ interleaved multi-agent chunks. On unmodified code this fails immediately with dozens/hundreds of `\x1b[3J` resets (RED).
       - Terminal output byte count stays bounded: for 300 short delta chunks across 2–3 agents on prefilled transcript, total emitted bytes `< 10×` the byte count of a single-agent 300-chunk stream with the same total text bytes (and `< 1 MB` absolute). On unmodified code (multi-MB) this fails hard (RED).
       - `tui.TermEmulator` fed the actual emitted bytes (no byte cap — call `emu.Process` on each emitted chunk or grow buffer unbounded; never cap buffer at 16MB like temporary probe did) shows all three agents' expected marker sequences (`orch-a-line-N`, `orch-b-line-N`, etc.) present and uncorrupted in screen/scrollback (check via terminal emulator scrollback API or feed chunks that fit within scrollback lines / verify all tail blocks + per-agent unique sentinel lines at known positions appear with expected content; assert no interleaved token corruption within each block, e.g. every emitted block's text matches that agent's clean subsequence of tokens).
       - Parallel same-role labels test (`agentID` `"coder-1"` and `"coder-2"` both label `"coder"`): assert each block's text belongs to its own `agentID` (catches `lastAgentEntryIndex(label)` collision bug).
       - Mid-stream tool widget append between two chunks of same agent: assert second chunk starts a new tail block and zero `\x1b[3J` emitted; `reconcileAgentContent` divergent update after another agent appended below produces zero `\x1b[3J` and preserves earlier block text.
   - **All existing `tui` compositor guard tests must pass unmodified** (explicitly run and never edit assertions to make green): `compositor_scrolloff_toggle_test.go`, `compositor_midwindow_growth_dup_test.go`, `compositor_scrollback_growth_test.go`, `compositor_streaming_growth_dup_test.go`, `compositor_steady_scroll_dup_test.go`, `compositor_blip_scrollback_test.go`, `compositor_watermark_dip_test.go`, `compositor_watermark` tests, `compositor_filmstrip_regression_test.go`, `compositor_resize_emulator_test.go`. These prove the safety guards still protect genuine mid-transcript edits.

2. **Per-chunk overhead unit tests (RED first):**
   - **Quota goja cache (`internal/app/orch_quota_test.go` new or extend):** inject counting fake `render` func into quota resolver; call footer build with 500 simulated token-chunk triggers across same provider → `render` call count `<= 2` (first + at most refresh), never 500; different provider IDs cached separately; TTL expiry refreshes (inject fake clock func so no `time.Sleep`).
   - **`Editor.SetTitle` no-op (`tui` editor test):** set same title twice; second call does not dirty/invalidate editor (assert via render output unchanged / dirty flag helper used in existing editor tests — find `editor` tests in `tui/` and match pattern).
   - **`drainOrchView` footer/prompt throttling:** feed 200 `EvAgentThinking` events → `updateOrchFooterStats` build / quota lookup invoked O(1) (throttled interval or stats-only events), while lifecycle event (`EvAgentStarted`/`EvSourceFinished`) updates footer immediately.
   - **`StatusMsg` log/thrash (`tui/status` test + `agent_streams` test):** alternate agent labels 200 times with fake logger/time source → log lines bounded (≤1/sec window) and once label stabilized `onFrameChange` not called for duplicate string; after `endAgentStream` for last active agent `statusMsg` no longer shows `" thinking..."`.
   - **Session persister non-blocking (`internal/app`):** fake `store` whose `WriteEvent` blocks on a test-controlled channel; feed 1,000 thinking/message chunks through forwarder handler on caller goroutine → handler returns promptly (assert caller goroutine completes within 500ms timeout without releasing fake disk block — would deadlock on unmodified `store.WriteEvent` synchronous path if channel full; also test `sessionWriter` 256-full case via slow store); then unblock fake writer, trigger finish/flush, read resulting `t.TempDir()` JSONL and assert every line parses as valid JSON (`json.Unmarshal` per line), final assistant text equals full concatenation exactly once, and ordering is preserved.
   - **`FileEventStore` buffered writer (`core/orchestrator/store_test.go` extend):**
     - Append 1,000 events concurrently from 8 goroutines → `Flush()` then read file: exactly 1,000 newline-delimited valid JSON events, monotonic seq numbers (verify seq assignment happens under same lock as buffer write so `seq` order in file matches line order — check `store.go` seq assignment location during implementation!). On unmodified code unbuffered per-append writes pass line test too, so also assert **write-syscall batching behavior** via wrapped `io.Writer` spy counting `Write` calls on `bufio.Writer` (inject or construct store with writer hook in package-internal test: `Append` ×100 → underlying writer `Write` count stays `<= 5` after explicit `Flush` boundaries, and `0` unflushed writes beyond buffer size until `Flush()`/`Close()` is called). Unmodified `FileEventStore` fails this batching test (RED: 100 writes, `Flush` no-op).
     - `Close()` with unflushed partial buffer flushes all appended lines; `ReplaySnapshot` over persisted `events.jsonl` reconstructs identical `Messages`/`PendingSteering`/goal state as unbatched version.
   - **Fanout coalescer (`core/orchestrator/stream_coalesce_test.go` new):**
     - Feed 500 thinking chunks within one window + interleave a non-chunk `agent_tool_call` or `agent_finished` → subscriber receives fewer events (e.g. `< 20` thinking events for 500 chunks), concatenated thinking `Text` across subscriber events equals exact input string, and every thinking chunk appears **before** the tool call / `agent_finished` event that followed it.
     - `ReplaySnapshot` on durable events emitted by coalescer reconstructs the exact same assistant message/thinking text as uncoalesced input (use `run_snapshot.go` `ReplaySnapshot` directly).
     - Goroutine/ticker cleanup: after stream end / `Run` exit, coalescer internal maps empty and background flush goroutines stopped (join via `done` channel, no lingering tickers).
   - **Subscription lifecycle & `watchActivity` (`core/orchestrator/runtime` test + `core/commands` activity timeout test):**
     - Stress `Subscribe`/`Unsubscribe` + concurrent `emitLive`/`fanout` from multiple goroutines under `-race` → zero `send on closed channel`, zero data races, `Unsubscribe` closes channel (`<-ch` returns `ok==false` after draining), `closeBus` closes all remaining subscriber channels after delivering `run_finished`, `len(r.subs)` returns to 0 (inspect in package `orchestrator` internal test).
     - `watchActivity` test: burst of 1,000 events → internal timer reset count / last-activity updates atomic (behavioral assertion: run still times out at ~`timeout` after events stop — keep test timeout window small e.g. 150ms so test `<100ms`–`200ms`, use injected clock where existing helper supports it), and `defer rt.Unsubscribe` leaves `r.subs` unchanged after `launch` activity watcher exits.
   - **`ActiveRuntime.Clear` notification test (`core/orchestrator/holder_test.go`):** register `Notify()` callback, call `Set` then `Clear`, assert callback fired for `Clear` and `Get()` returns nil.

3. **CPU benchmark / measurement probe (repeatable evidence, not flaky CI threshold):**
   - Add Go benchmark `BenchmarkOrchestratorInterleavedStream` in `internal/app` (runs `engine.RunLoops()` with real 33ms render ticker or fixed-frame loop, 2 and 3 agents @80 and @180 events/s over 3s wall window) recording `syscall.Getrusage(RUSAGE_SELF)` CPU delta and terminal bytes, emitted via `b.ReportMetric` (`cpu_pct`, `term_kb_s`) so `go test -bench` prints machine-independent metrics without failing CI on noisy load.
   - Acceptance targets after fixes:
     - 2 interleaved agents @80 events/s: `< 25%` process CPU (vs 57.5–100.1% before) and `< 500 KB/s` terminal output (vs 3.8–8.0 MB/s before).
     - 3 interleaved agents @180 events/s: `< 30%` process CPU (vs 88.9% before) and `< 800 KB/s` terminal output (vs 7.5 MB/s before).
     - `pprof -list handleMidTranscriptEdit` share `< 5%` of process CPU during interleaved streaming (vs 85.94% before).

### Validation steps

1. **Record before/after measurements:** run new benchmark + targeted compositor byte-count tests on unmodified code first (capture baseline numbers and RED failures); after Step 1 record intermediate numbers before starting Steps 2–4 so each optimization's effect is isolated. Keep benchmark/profile artifacts in scratch (`mktemp -d`), not committed into repo root.
2. **Targeted and package tests (each with `-race -count=1 -timeout`):**
   - `go test -count=1 -race -timeout 180s ./tui/ -run 'Compositor|Scrollback|Watermark|Stream|Scrolloff|Status|Editor'`
   - `go test -count=1 -race -timeout 300s ./internal/app/...`
   - `go test -count=1 -race -timeout 180s ./core/orchestrator/...`
   - `go test -count=1 -race -timeout 180s ./core/... -run 'Session|Store'` plus full `go test -count=1 -race -timeout 240s ./core/commands/...`
   - Benchmark command: `go test ./internal/app -run '^$' -bench 'BenchmarkOrchestratorInterleavedStream' -benchtime=3s -count=1` (add `-cpuprofile <scratch>/cpu.prof` and inspect with `go tool pprof -top -nodecount=25 <scratch>/cpu.prof`).
3. **Real-PTY end-to-end CPU comparison (guideline #5 — verifies real terminal output and external `ps` CPU):**
   - Build `goa` into scratch dir; run local mock SSE HTTP server on `127.0.0.1` with configurable role endpoints that stream deterministic thinking/content chunks at fixed rate (e.g. 60–80 chunks/s per role) for:
     - baseline normal `goa` main turn, and
     - orchestrator run with coordinator + 2 concurrent `executor` delegations streaming simultaneously (mock coordinator response requests two parallel `delegate` tool calls or hub fanout topology config with 2–3 concurrent roles so real `Runtime` + `OrchestratorAdapter` + `DelegateAsync` produce concurrent token streams — not just synthetic direct calls).
   - Drive both in real PTYs of identical size (`153×45`, `TERM=xterm-kitty`, Kitty query response enabled), isolated `HOME` and scratch project dir. Measure child `goa` PID CPU externally (`ps -o %cpu= -p <pid>` sampled every 1s across a 10s steady-state window, and `top`/`ps -o time=` CPU-time delta) and count bytes arriving on PTY master per second; capture full PTY byte stream.
   - Assert orchestrator PTY stream contains no repeated `\x1b[3J` storm during steady streaming (`count(\x1b[3J)` after initial draw ≈ 0), `goa` process CPU for orchestrator multi-agent stream is within ~2× of normal single-stream `goa` measured the same way, and `tui.TermEmulator` replay of the PTY capture renders coherent non-corrupted agent transcripts and clean input/footer chrome. Also open the real interactive shell manually via interactive tool / `qa-e2e` skill if local LM available to visually inspect a filmstrip of frames during streaming (guideline #5 explicitly asks to verify actual terminal output — include saved filmstrip frames from PTY capture).
   - **Mandatory cleanup (project rules):** exit `goa` cleanly at end; verify every child PID (`goa`, mock SSE server, tool child processes) with `ps -p`; use `kill -9 <pid>` for any survivor (do not trust SIGINT/SIGTERM); close any browser sessions if opened (`agent-browser close --all` / `pkill -f agent-browser-chrome-` only if started); delete scratch dirs after verifying processes stopped; report stopped PIDs and ports in summary.
4. **Quality gates:** run separate commands in `## Sequencing, micro-task goals and gates` (`go vet`, `staticcheck`, `gocognit`, `gocyclo`, full race+cover `go test` with `-timeout`); ensure new helpers keep cognitive/cyclomatic complexity inside budget (stream segment tracker, quota cache, session coalescer are small single-purpose types per SOLID); commit fixes separately per commit unit defined in Sequencing.
