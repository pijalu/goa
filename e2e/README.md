# e2e — Local e2e feature validation (LM Studio)

Reusable end-to-end validation of Goa's headline features against **local LM
Studio models** on throwaway fake projects. Built to answer: "do
orchestration / companion / goals actually work, with proof?"

## Models under test

| Role | Model |
|---|---|
| Orchestrator / main agent | `qwen/qwen3.5-9b` |
| Reviewer / companion | `qwythos-9b-v2` |
| Coder | `google/gemma-4-e4b` |

Requires LM Studio serving `http://localhost:1234/v1` with those models
available. Override with `LMS_URL`.

## How to run

```bash
# everything (build, warmup, T1..T5, summary). Slow: 1h+ on local models.
e2e/run_all.sh

# or a single scenario against a fresh fake project
E2E_ROOT=/tmp/goa-e2e/t1 bash e2e/t1_orchestration.sh

# T1..T4 plumbing/lifecycle checks with NO local model weights (scripted loopback
# mock LLM via LMS_URL; t1..t4 scripts run unchanged — does NOT test model quality):
E2E_ROOT=/tmp/goa-e2e/t-mock-1 bash e2e/t_series_mock.sh
```

Artifacts (fake projects, configs, `events.jsonl`, headless logs, raw TUI
captures, `results.tsv`) land under `$E2E_ROOT` (default
`/tmp/goa-e2e/run-<ts>`; `run_all.sh` symlinks `/tmp/goa-e2e/last`).

## Mock LLM (no LM Studio required)

`mockllm/server.py` is a deterministic, dependency-free OpenAI-compatible
server for scenarios that must not depend on a real model (e.g. compression
validation):

- **Normal turns**: streams ~30 KB of filler (`MOCK_FILLER_KB`), so history
  grows past a small `context_compression.max_tokens` ceiling within a turn or
  two.
- **Summarize requests**: when the system prompt starts with `Summarize`, it
  streams a short fixed reply so Compact produces a real summary.
- Serves `GET /v1/models` (advertises `context_length: 32768`) and
  `POST /v1/chat/completions` (SSE and non-streaming).

```bash
# via lib.sh helpers (readiness-wait + teardown):
source e2e/lib.sh
start_mock_llm /tmp/goa-e2e/mock-llm.log   # sets MOCK_LLM_URL, MOCK_LLM_PID
# ... run goa against $MOCK_LLM_URL ...
stop_mock_llm

# or standalone:
MOCK_LLM_PORT=8017 python3 e2e/mockllm/server.py &
```

Env: `MOCK_LLM_HOST`, `MOCK_LLM_PORT`, `MOCK_MODEL_ID`,
`MOCK_CONTEXT_LENGTH`, `MOCK_FILLER_KB`, `MOCK_LLM_LOG` (request log path;
unset = silent), `MOCK_STREAM_CHUNK_DELAY_MS` (pause between streamed SSE
chunks, default `0`; >0 produces a paced stream for deterministic multi-step
rendering checks). Script rules also support `tool_once: true` to chain steps:
a `tool_once` rule is skipped once a prior assistant turn already called its
tool **with the same `args`**, so two steps through the same `tool` proxy
(search, then `exec` with different `args`) chain cleanly. Rules also accept
`not_match` (a string or list of substrings) to skip a rule when any of those
substrings appears in the user text — useful for multi-turn loops where an
objective marker stays in `user_text` on later turns.
Point a throwaway project at it with
`providers: [{id: mock, endpoint: http://127.0.0.1:8017/v1}]`.

## Deterministic orchestration-template suites (no LM Studio, no credentials)

Three scripts validate orchestration templates deterministically against
`mockllm/server.py` on `127.0.0.1` — never touching your real `~/.goa` or any
remote LLM provider:

| Script | What it drives |
|---|---|
| `template_tui_mock.sh` | **Native PTY** (`ptydrive`) TUI: `/config → Orchestrator → Templates` CRUD (view, create, edit, set default, delete, invalid-ID rejection, Escape/cancel zero-write guarantees), sorted template picker with default marker / `Legacy roles / active model` / `+ New template`, active session model isolation, literal `/orchestrate :template:review` run, and `new :template:` variant run. Env: `E2E_ROOT`, `GOA_BIN`, `PTYDRIVE`, `SKIP_BUILD`. |
| `template_webui_mock.sh` | **Headless WebUI**: owned `goa server` on `127.0.0.1`, isolated `HOME` + `GOA_HOME`, and **headless Chromium** via `agent-browser` (`AGENT_BROWSER_SESSION` scoped to the script PID) driven only by page keys. Verifies DOM blocks + virtual grid, screenshots, picker/wizard flow, cancel zero-run/zero-request guarantees, `web-new` and literal `review` runs, and cleanup (own Chrome root `--headless` check, own session close, `goa server` SIGKILL escalation, mock server and ports stopped). Env: `E2E_ROOT`, `GOA_BIN`, `AGENT_BROWSER_BIN`. |
| `orchestration_templates_deterministic.sh` | **Combined credential-free gate runner** described below. |

Run the combined gate:

```bash
e2e/orchestration_templates_deterministic.sh
```

What it does:

- Pre-builds `goa` and `ptydrive` once with `GOPROXY=off`, then runs all suites and
  the `config` + `core/commands` + `core/commands/help` unit guards under an
  **`env -i` allowlist environment**: `PATH`, a short scratch `TMPDIR`, an isolated
  short `AGENT_BROWSER_SOCKET_DIR`, `TERM`, `LANG`, Go cache paths, dummy git
  identity, and `NO_PROXY` only — **no** `*_API_KEY`, `*_TOKEN`, `*_SECRET`,
  `*_PASSWORD`, `SSH_AUTH_SOCK`, proxy variables, or user `GOA_*` overrides can
  be inherited.
- Short `TMPDIR` and `AGENT_BROWSER_SOCKET_DIR` paths under `/tmp` matter on
  macOS: Unix socket `sun_path` is capped at 103 bytes and `agent-browser` places
  `<session>.sock` directly in `AGENT_BROWSER_SOCKET_DIR` (with a long default
  `HOME`-derived socket dir, `goa-webui-tpl-<pid>` exceeds 103 bytes and
  `agent-browser` refuses to open). `agent-browser` daemons also keep idling for
  up to 1h after `close`, so the runner stops every daemon whose environment
  carries its dedicated `AGENT_BROWSER_SOCKET_DIR` and verifies zero survive.
- Runs both template suites with scratch `HOME` and `GOA_HOME` directories and
  dummy provider `api_key: "mock-key"` pointing only at
  `http://127.0.0.1:<ephemeral-port>/v1`. Your real `~/.goa/config.yaml` sha256 is
  verified unchanged before and after.
- Independently re-verifies on-disk evidence via
  `orchestration_templates_evidence.py`: loopback-only provider endpoints,
  dummy `mock-key` only, `mock-*` role models only (`mock-chat` never used as an
  orchestration role model), 4 completed runs with `run_finished` `ok=true` and
  exact 24-byte `MOCK_WORKER_ARTIFACT_OK\n` artifacts, a byte-level credential
  pattern scan across every evidence file (including screenshots and raw PTY
  streams — findings report only file + rule name, never matched text), zero
  leftover owned PIDs, free test ports, and no leftover `goa-webui-tpl-*`
  `agent-browser` sessions.

Prerequisites: `go`, `python3` (stdlib only), `ruby` (`-ryaml`), `curl`, `lsof`,
`shasum`, and `agent-browser` (for the WebUI suite; Chromium runs **headless**
only). No network access or provider credentials are needed or used.

Evidence is written to `e2e/results/orchestration-templates-deterministic/`
(gitignored, kept on disk): `results.tsv` (5 columns
`suite<TAB>scenario<TAB>assertion<TAB>pass|fail<TAB>detail` — **lowercase**
`pass`/`fail` status in column 4), `summary.json`, `verification.json`,
`env_audit.json`, `unit_tests.log`, and raw `tui/` and `webui/` subdirectories.
`OUT_DIR` may override the output root (must stay under `e2e/results/`).

## Opt-in live Kimi template scenarios (real provider spend — spec §13)

Two opt-in scripts validate orchestration templates against the real Kimi Code
provider (`kimi-code`). Both refuse to run unless `GOA_LIVE_KIMI_E2E=1` is set:

| Script | What it drives |
|---|---|
| `live_kimi_orchestration_tui.sh` | **Native PTY** (`ptydrive`) TUI: literal `/orchestrate :template:kimi-tui-live` run with a preseeded non-secret template, rendered start cards, post-run read-only `/config → Orchestrator → Templates` role/model/`xhigh` rows (zero config writes), `events.jsonl` verification and exact artifact bytes. |
| `live_kimi_orchestration_webui.sh` | **Headless WebUI**: owned `goa server` + headless Chromium via `agent-browser` (dedicated short `AGENT_BROWSER_SOCKET_DIR`, page-owned keys only). Creates `kimi-webui-live` through the shared wizard, selects it from the picker, runs the unique objective, asserts DOM completion + durable events + exact artifact bytes, retains screenshots. |

Model bindings (verified via `GET /models` and minimal streaming preflights with
exact `model` echoes before any run — spec §13.1):

- Orchestrator: configured `k3-1-pro` (wire `k3.1-pro`), thinking `xhigh` (wire `reasoning_effort=max`).
- Worker: configured `k3-2-flash` (wire `k3.2-flash`), thinking `xhigh` (wire `reasoning_effort=max`).
- Interactive session active model: configured `k3-256k` (wire `k3-256k`), thinking `off` — a third distinct model so role fallback is visible and asserted absent.

Credential and cleanup policy:

- The real API key is read from `~/.goa/config.yaml` into memory only and passed
to child `goa` processes **only** as `KIMI_CODE_API_KEY` env. Isolated `GOA_HOME`
and project YAML never contain `api_key`. A binary byte scan over every evidence
file verifies the key never appears in any artifact, log, PTY capture, or report.
- `~/.goa/config.yaml` sha256 is checked before and after; each run writes
  `credential_scan.json`.
- Exit traps stop owned `ptydrive`/`goa` processes (or `goa server` via SIGKILL
  escalation), owned `agent-browser` sessions, headless Chrome roots/profiles,
  and `agent-browser` daemons matched by the dedicated socket dir, and verify
  ports and PIDs are free.

Run into the canonical live results directories:

```bash
GOA_LIVE_KIMI_E2E=1 E2E_ROOT="$PWD/e2e/results/orchestration-templates-live/tui" \
  bash e2e/live_kimi_orchestration_tui.sh
GOA_LIVE_KIMI_E2E=1 E2E_ROOT="$PWD/e2e/results/orchestration-templates-live/webui" \
  bash e2e/live_kimi_orchestration_webui.sh
```

Each writes `results.tsv` (4 columns `scenario<TAB>assertion<TAB>status<TAB>detail`
with **lowercase** `pass`/`fail` in column 3), `diagnostics.json` (model IDs, wire
names, thinking maps, preflights), `events.jsonl`, `report.json`,
`evidence_summary.json`, the exact artifact file, `cleanup.txt`, and
`credential_scan.json` (plus `pty.raw` / `pty.stripped.txt` / `screen_final.txt` /
`screen_template_roles.txt` for TUI and `shots/*.png` / `dom_blocks_completed.txt`
for WebUI).

## Scenarios

| Script | Feature combo | Path |
|---|---|---|
| `t1_orchestration.sh` | Orchestrate: qwen hub, qwythos reviewer, gemma coder | seeded run + `goa --orchestrate <run-id>` headless |
| `t2_companion.sh` | Companion qwen+qwythos, agent-driven **and** framework-driven | seeded `state.json` headless + `ptydrive` TUI `/companion:framework` |
| `t3_goals_companion.sh` | Goals + companion | `goa --goal` headless with seeded companion |
| `t4_all.sh` | Orchestration + goals + companion | `ptydrive` TUI `/orchestrate:new` → selects `Legacy roles / active model` in the template picker (binds a goal) with seeded companion |
| `t5_imagegen.sh` | `generate_image` through a text-only chat model | headless `tool` proxy discovery (`tool` search) + one real generation through `tool` exec (free on a Codex login; `GOA_IMAGE_E2E=1` allows a paid provider) |

`e2e/t_series_mock.sh` runs the `t1`–`t4` scripts directly (each in its own process group,
with per-script timeout and full teardown) against one loopback `mockllm`
pointed to by `LMS_URL`. Use it when LM Studio chat weights are not installed:
it exercises real orchestration, goal binding/lifecycle, agent-driven and
framework companion review, TUI pickers, and `tool`-proxy `request_review`
plumbing deterministically. It is **not** a substitute for a real local-model
run of `run_all.sh`.

## Live / spend (`imagegen_probe.sh`)

`imagegen_probe.sh` validates the *host* — discovery, pricing, one raw call —
against the provider config you already have, without Goa's tool in the path.
`t5_imagegen.sh` is the complement: the shipped tool, through a real agent turn.

```bash
e2e/imagegen_probe.sh                    # discovery + real per-image pricing
GOA_IMAGE_SPEND=1 e2e/imagegen_probe.sh  # + one real generation
```

- Reads the key from `~/.goa/config.yaml` (provider whose endpoint matches
  `GOA_IMAGE_ENDPOINT`, default `https://openrouter.ai/api/v1`), or from
  `GOA_IMAGE_API_KEY`.
- Free path: `GET /images/models`, then `GET /images/models/{id}/endpoints` to
  print real per-image prices (units vary: `image`/`megapixel`/`token`).
- Paid path: `GOA_IMAGE_MODEL` (default `recraft/recraft-v4.1-flash-v2`,
  ~$0.007/image) guarded by `GOA_IMAGE_MAX_USD` (default `$0.05`).
- Exit codes: `0` pass, `1` failure, `2` missing credential, **`3` = the key is
  spend-capped** (e.g. OpenRouter `Key limit exceeded … $0.00 of $0.00 used`) —
  treat as *skip*, not a product failure: the credential is valid, its limit is
  not.
- Results land in `/tmp/goa-e2e/imagegen-probe/results.tsv`, isolated from a
  real run's `results.tsv`.

This is also the intended `t6_imagegen_live.sh` backing tool once
`generate_image` exists (see `specs/image-generation-plan.md` §16.8/§16.9) — it
answers "can this config serve an image at all" before any Go code spends
anything.

## How validation works (no self-reporting)

- **Orchestration**: `.goa/orchestrator/<run>/events.jsonl` is asserted with
  `jq` — every `agent_started` role→model mapping must match config
  (orchestrator=qwen, reviewer=qwythos, coder=gemma); ≥2 distinct agents must
  emit `agent_message` (real conversation); orchestrator must emit
  `agent_tool_call` (delegation); `run_finished` must exist.
- **Companion**: real `request_review` tool calls appear in the headless
  output (`-- tool call request_review`); the review itself is delivered
  in-session as a `[Message from companion]` user message — assert it in
  `.goa/sessions/*.jsonl` (agent-driven headless neither renders
  `-- companion start` nor persists `companion_history`; those two are
  framework/TUI-only evidence).
- **Goals**: `.goa/goals/goal-events.jsonl` must contain `goal.create` and a
  terminal state — note `core/goal` has only THREE event types
  (`goal.create`/`goal.update`/`goal.clear`); completion is a `goal.update`
  carrying `"status":"complete"` (or blocked/paused), not a `goal.complete`
  event. For T4 the orchestration's `run_started.payload.goal_id` must be
  non-empty and tracked in the goal log.
- **Artifacts**: the actual file the task asked for must exist with the
  expected content. Exit codes are advisory; artifacts decide.

## Browser scenario (G7 — `w1_webui_browser.sh`)

`e2e/w1_webui_browser.sh` is the browser twin of the PTY scenarios: it starts
`goa server` and drives it in a **real Chrome** through
`/opt/homebrew/bin/agent-browser` (`open` / `click` / `press` / `screenshot` /
`eval`), asserting the live DOM at every stage.

```bash
e2e/w1_webui_browser.sh                     # defaults to 127.0.0.1:8099
E2E_ROOT=/tmp/my-run GOA_WEB_PORT=8199 e2e/w1_webui_browser.sh
```

It is **not** part of `run_all.sh`: the T-series need LM Studio, this one needs
a real provider for the pinned model in your own `~/.goa/config.yaml`. The model
is pinned through the environment only —
`GOA_ACTIVE_PROVIDER=opencode-go`, `GOA_ACTIVE_MODEL=space-bunny-free`
(override with `GOA_WEB_PROVIDER` / `GOA_WEB_MODEL`) — because the config
cascade lets env win over every file layer, so the run cannot silently answer
with whatever model you last used. The status bar shows the **resolved wire
model name** (`ResolveModelName`: `models[].model` for the configured `id`,
else the `id`), which `w1` resolves from merged config (`GOA_WEB_WIRE_MODEL`
overrides).

Assertions (each one is a `PASS`/`FAIL` line in `results.tsv`, with a
screenshot per stage under `shots/`): page reaches `#status[data-state=live]`,
the pinned model's wire name appears in the status bar, a tool call
(`$ echo G7-E2E-OK`) and the model's reply are rendered, the streamed reply
grows monotonically from a pre-completion level to all 6 target lines (a fast
live model can send all 6 lines in one SSE delta — multi-chunk intermediate
paint growth is asserted deterministically by `w4_webui_streaming_mock.sh`),
`/help` lists commands, `/config` opens and its `›` selector moves on
`ArrowDown`, the type filter narrows the list, `Escape` closes it, and the model
pin still holds.

Typing note: `agent-browser keyboard type` uses `Input.insertText`, which fires
no `keydown`, and `internal/webui/assets/app.js` deliberately sends *key
descriptors* to the server (the server owns the byte table). The script
therefore types character by character with `press`.

## Paced WebUI streaming growth (`w4_webui_streaming_mock.sh`)

`e2e/w4_webui_streaming_mock.sh` proves incremental DOM rendering during an
in-flight turn **without any external provider or timing luck**: it runs a
loopback `mockllm` with `MOCK_STREAM_CHUNK_DELAY_MS=45` and small SSE chunks
(16 unique line tokens over ~1.5 s), an owned `goa server` on the default
blocks plane in an isolated `HOME`/`GOA_HOME`/project with dummy `mock-key`, and
headless Chromium via `agent-browser` on a dedicated short
`AGENT_BROWSER_SOCKET_DIR`. An in-page 20 ms collector (installed before
`Enter`) samples assistant block text and asserts `streaming_incremental`
(≥3 non-decreasing sample levels, 0 → partial → all 16 tokens) and
`complete_reply_rendered`, then tears down and verifies Chrome, daemons,
server PID, and mock/web ports.

```bash
e2e/w4_webui_streaming_mock.sh
```

## Attach & multi-project contract (`w3_attach_multiproject.sh`)

`e2e/w3_attach_multiproject.sh` asserts the **documented contract** of the
web UI's interop features against the real binary — every expected result is
a claim made by README.md / docs/WEBUI.md / `--help` output, checked against
actual process behavior. It exists because a docs review once found a flag
(`--server-max-sessions`) that was documented but never implemented: no test
was watching the docs↔code seam. This suite is that watcher. It needs **no
LLM provider** (the attach flow types into the editor but never submits a
prompt) — only `curl`, `expect` (PTY for raw-mode attach) and `python3`.

```bash
# defaults: GOA_BIN=/tmp/goa-e2e/goa, port 18811, artifacts /tmp/goa-w3/w3-<ts>
e2e/w3_attach_multiproject.sh

# explicit binary / port / artifact root (no LM Studio needed, ~3 min)
GOA_BIN=./goa GOA_WEB_PORT=18811 E2E_ROOT=/tmp/my-run e2e/w3_attach_multiproject.sh
```

Prerequisite: a configured `~/.goa` (first run wizard done) — each project
session is a real child `goa server` whose readiness gate only opens once the
session is wired; an unconfigured home would hang the connect handshake until
the ready timeout.

Expected results (one `PASS`/`FAIL` line each in `results.tsv`; exit 0 iff
all pass):

| Assertion | Documented behavior under test |
|---|---|
| `help_flags` / `attach_help` | `goa server --help` and `goa attach --help` list every flag the docs describe |
| `help_topics` | `goa help server` + `goa help attach` answer with their documented content |
| `sup_health` | supervisor `/healthz` boots with `session:""`, `sessions:0` |
| `connect_opens` / `connect_reuses` | `POST /connect {path}` spawns a session; the same path (trailing slash too) returns the same id |
| `connect_badpath` / `connect_escape` | relative path, and a symlink escaping the root, are refused with the documented reasons |
| `connect_symlink_inside` | a symlink to a directory *inside* the root resolves to that directory's session |
| `sessions_list` | `GET /sessions` lists live sessions |
| `max_sessions` | `--server-max-sessions 1` refuses the second distinct project with "session limit reached" |
| `form_redirect` | urlencoded `/connect` (browser form) → 303 to `/s/<id>`; rejected path → HTML error |
| `proxied_text` | `/s/<id>/text` serves the child's live grid through the proxy |
| `attach_flow` / `attach_keys_reach_server` / `attach_detach_survives` | attach under a real PTY renders frames, typed keystrokes reach the server grid, `Ctrl+]` detaches, session alive with 0 clients |
| `plain_fallback` | a plain server has no `/connect` (404); `/healthz` names the session |
| `idle_reap` | `--server-session-idle 2s` reaps the untouched child at the reaper tick; transcript stays on disk |
| `shutdown_clean` | no goa processes or listeners left on this run's ports |

Suite hygiene — keep these properties when editing:

* **Hermetic ports**: every `start_supervisor` first clears its port of stale
  occupants and verifies readiness against *its own* pid — an orphaned
  supervisor from a crashed run otherwise poisons the next run silently.
* **Real pids**: children spawn with `exec` so the pidfile records the goa
  process, not a wrapper shell — `stop_supervisor` must kill what is running.
* **EXIT trap**: every started process is stopped on *any* exit path; the
  shutdown check is scoped to this run's ports and the Unix-socket child
  processes under socket directories recorded from this run's supervisors
  (never a machine-wide `pkill`/`ps` match on `unix://`, so an unrelated goa
  server on the machine is neither killed nor mistaken for this suite's leak).
* **pipefail discipline**: `grep` exits 1 on no-match — guard counts with
  `|| true`, or the suite dies exactly when the expected outcome (zero
  leftover processes) happens.

The attach PTY helper is a quoted heredoc (`<<'EXPECT'`) that reads
`$env(GOA_BIN)` / `$env(W3_PORT)` / `$env(W3_PROJ)` — unquoted, bash would
expand `$env(...)` itself and die under `set -u`.

## Clipboard scenario (B6/B18 — `clipimg.sh`)

`e2e/clipimg.sh` is the terminal twin of the web page's image paste: it puts a
known 8×8 PNG on the OS clipboard, boots a real `goa` in a PTY (config pinned to
the mock LLM — the paste never reaches a model) and presses each paste chord. It
asserts the **rendered input line** shows a path inside the durable image store
(`…/goa/images/goa-image-<n>.png`), that the stored file is that image (its
dimensions are re-read from the stored PNG's IHDR, so an empty or stale file
fails), and that nothing else landed in the input line.

Two chords are driven, because a terminal only pastes for you when its own chord
can carry the clipboard's *text*:

| chord | bytes | why it is checked |
|-------|-------|-------------------|
| `Ctrl+V` | `0x16` | the chord goa reads the OS clipboard for |
| `Cmd+V` | `ESC [ 118 ; 9 u` | what a Kitty-protocol terminal (Ghostty, kitty, WezTerm) forwards when its own Paste menu item is disabled because the clipboard holds no text — i.e. a screenshot, the case this path exists for. It used to decode to a bare `v` and type that (bugs.md B18) |

```bash
E2E_ROOT=/tmp/my-run e2e/clipimg.sh
```

It **owns the OS clipboard** (it replaces its contents), records `SKIP` where no
clipboard tool exists (needs `osascript` on macOS, `wl-copy` or `xclip` on
Linux), and exits non-zero if either chord fails. It is not part of
`run_all.sh`: it needs no LM Studio, but it does need a real desktop clipboard.

`CLIP_KEEP=1 e2e/clipimg.sh` validates whatever is **already** on the clipboard
instead of writing the synthetic PNG — used to check a clipboard a real browser
copied an image into (the script then asserts the path and that the file exists,
since it does not know the source dimensions). Note for that path: agent-browser
launches Chrome `--headless=new`, where `navigator.clipboard.write` resolves but
never reaches the OS pasteboard, so the copy has to be made `--headed`.

## Key techniques (reuse these)

1. **Seeded headless orchestration** — `goa --orchestrate` only *resumes* a
   run. `seed_orch_run` (lib.sh) writes `.goa/orchestrator/<run-id>/events.jsonl`
   with a single `run_started` event (objective+topology); the headless resume
   path (`resumeObjective` → `ReplaySnapshot`) then drives the whole run.
   NB: headless resume (`internal/app/headless.go`) does wire
   `commands.BindGoalToRuntime` when `goalManager != nil` (it adopts the run's
   existing `goal_id` when non-empty, or binds a fresh goal). Interactive TUI
   resume (`doResume` in `core/commands/orchestrate.go`) rebinds only when the
   snapshot already carries a non-empty `goal_id` and `GoalMode` is active.
2. **Seeded companion** — writing `.goa/state.json` with
   `minor_mode=companion, agent_driven_enabled=true` restores agent-driven
   companion at startup (re-arms `request_review`/`delegate_to`).
   Framework-driven mode (`/companion:framework`) is in-memory only and needs
   the TUI — hence `ptydrive`.
3. **ptydrive** (`e2e/ptydrive`) — runs goa TUI in a PTY, sends keystrokes,
   and waits on a **file condition** (glob+regex, e.g. `run_finished` in
   events.jsonl) rather than scraping ANSI. Raw stream saved for inspection.
   `--wait-output <regex>` waits on the TUI's **own rendered output**
   (ANSI-stripped, whole session) instead — use it when the evidence *is* the
   screen (hotkeys that insert text, e.g. `clipimg.sh`), not a file.
4. **Fake projects** — `mk_fake_project` + `write_base_config` give each
   scenario an isolated `/tmp` project whose `.goa/config.yaml` pins
   provider/models/thinking to LM Studio (project config overrides home).
   The config also pins `tools.enabled.request_review/delegate_to: true`
   explicitly — never inherit these from the developer's home config, which
   may carry stale `false` values serialized from old defaults (bugs.md F5).
5. **Slow-model discipline** — warm up each model (JIT load) before runs;
   timeouts are generous (10–25m); prompts are tiny; thinking off.

## Findings

See `bugs.md` (repo root) — test approach summary + every issue found with
repro commands and evidence.
