#!/usr/bin/env bash
# t_series_mock.sh — run legacy T1..T4 feature scripts UNCHANGED against a
# deterministic loopback mock LLM instead of LM Studio chat weights.
#
# Why: t1..t4 hardcode LM Studio model IDs (qwen/qwen3.5-9b, qwythos-9b-v2,
# google/gemma-4-e4b) served by $LMS_URL (lib.sh writes those models pointing
# at $LMS_URL into each scenario's .goa/config.yaml). Pointing LMS_URL at
# mockllm lets the real orchestration, goal, companion, TUI, tool-proxy, and
# persistence paths execute end to end without downloading local weights.
#
# This validates product plumbing + tool/lifecycle contracts with scripted
# model turns — NOT real local-model intelligence. Use run_all.sh for that.
#
# Env:
#   E2E_ROOT                     fresh/empty output dir (default /tmp/goa-e2e/t-mock-<ts>)
#   GOA_BIN, PTYDRIVE            optional prebuilt binaries (else built under $E2E_ROOT/bin)
#   T_MOCK_PER_SCRIPT_TIMEOUT    seconds per T script (default 420)
#
# Exit: 0 only if all four scripts exit 0, mock served chat requests, and mock
# port is free after teardown.

set -uo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

export E2E_ROOT="${E2E_ROOT:-/tmp/goa-e2e/t-mock-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$E2E_ROOT"
if [ -n "$(ls -A "$E2E_ROOT" 2>/dev/null)" ]; then
  echo "FAIL: E2E_ROOT ($E2E_ROOT) is not empty — refusing stale artifacts" >&2
  exit 2
fi

USER_GOA_BIN="${GOA_BIN:-}"
USER_PTYDRIVE="${PTYDRIVE:-}"

echo "[t-mock] E2E root: $E2E_ROOT"

if [ -z "$USER_GOA_BIN" ]; then
  export GOA_BIN="$E2E_ROOT/bin/goa"
  mkdir -p "$(dirname "$GOA_BIN")"
  (cd "$REPO_ROOT" && go build -o "$GOA_BIN" ./cmd/goa/) || { echo "FAIL: go build goa"; exit 1; }
else
  export GOA_BIN="$USER_GOA_BIN"
fi
if [ -z "$USER_PTYDRIVE" ]; then
  export PTYDRIVE="$E2E_ROOT/bin/ptydrive"
  mkdir -p "$(dirname "$PTYDRIVE")"
  (cd "$REPO_ROOT" && go build -o "$PTYDRIVE" ./e2e/ptydrive/) || { echo "FAIL: go build ptydrive"; exit 1; }
else
  export PTYDRIVE="$USER_PTYDRIVE"
fi

SCRIPT_JSON="$E2E_ROOT/mock-script.json"
python3 - "$SCRIPT_JSON" <<'PY'
import json
import sys

ORCH = "qwen/qwen3.5-9b"
REV = "qwythos-9b-v2"
CODER = "google/gemma-4-e4b"


def trule(marker, model, rid, name, args, not_match=None):
    r = {
        "match": marker,
        "model": model,
        "tool_once": True,
        "tool": {"id": rid, "name": name, "args": args},
    }
    if not_match:
        r["not_match"] = not_match
    return r


def reply(marker, model, text, not_match=None):
    r = {"match": marker, "model": model, "reply": text}
    if not_match:
        r["not_match"] = not_match
    return r


rules = []

# --- T4: TUI /orchestrate:new hub (goal-bound) ---
T4_OBJ = "Create file orbit.txt in the project root containing exactly the word ORBIT"
rules += [
    reply("T4_REVIEW_DONE_ORBIT", ORCH, "T4 synthesis complete: ORBIT verified."),
    trule("T4_CODER_DONE_ORBIT", ORCH, "call_t4_del_rev", "delegate",
          {"role": "reviewer", "task": "Confirm orbit.txt contains ORBIT in the project root. T4_REV_TASK"},
          not_match=["T4_REVIEW_DONE_ORBIT"]),
    reply("T4_CODER_DONE_ORBIT", ORCH, "Reviewer delegated; waiting.",
          not_match=["T4_REVIEW_DONE_ORBIT"]),
    trule(T4_OBJ, ORCH, "call_t4_del_coder", "delegate",
          {"role": "coder", "task": "Write orbit.txt containing ORBIT via the write tool in the project root. T4_CODER_TASK"},
          not_match=["T4_CODER_DONE_ORBIT"]),
    reply(T4_OBJ, ORCH, "Coder delegated; waiting.", not_match=["T4_CODER_DONE_ORBIT"]),
    trule("T4_CODER_TASK", CODER, "call_t4_c_write", "write",
          {"path": "orbit.txt", "content": "ORBIT"}),
    reply("T4_CODER_TASK", CODER, "orbit.txt written with ORBIT. T4_CODER_DONE_ORBIT"),
    trule("T4_REV_TASK", REV, "call_t4_r_read", "read", {"path": "orbit.txt"}),
    reply("T4_REV_TASK", REV, "orbit.txt contains ORBIT. T4_REVIEW_DONE_ORBIT"),
]

# --- T1: headless --orchestrate resume hub ---
T1_OBJ = "Two delegations are REQUIRED"
rules += [
    reply("T1_REVIEW_DONE_BLUE", ORCH, "T1 synthesis complete: BLUE verified."),
    trule("T1_CODER_DONE_BLUE", ORCH, "call_t1_del_rev", "delegate",
          {"role": "reviewer", "task": "Verify answer.txt contains BLUE. T1_REV_TASK"},
          not_match=["T1_REVIEW_DONE_BLUE"]),
    reply("T1_CODER_DONE_BLUE", ORCH, "Reviewer delegated; waiting.",
          not_match=["T1_REVIEW_DONE_BLUE"]),
    trule(T1_OBJ, ORCH, "call_t1_del_coder", "delegate",
          {"role": "coder", "task": "Create answer.txt in the project root containing exactly BLUE via the write tool. T1_CODER_TASK"},
          not_match=["T1_CODER_DONE_BLUE"]),
    reply(T1_OBJ, ORCH, "Coder delegated; waiting.", not_match=["T1_CODER_DONE_BLUE"]),
    trule("T1_CODER_TASK", CODER, "call_t1_c_write", "write",
          {"path": "answer.txt", "content": "BLUE"}),
    reply("T1_CODER_TASK", CODER, "answer.txt written with BLUE. T1_CODER_DONE_BLUE"),
    trule("T1_REV_TASK", REV, "call_t1_r_read", "read", {"path": "answer.txt"}),
    reply("T1_REV_TASK", REV, "Verified answer.txt contains BLUE. T1_REVIEW_DONE_BLUE"),
]

# --- T2a: agent-driven companion (headless) ---
T2A_MARK = "create color.txt containing exactly the word GREEN"
rules += [
    trule(T2A_MARK, ORCH, "call_t2a_write", "write", {"path": "color.txt", "content": "GREEN"}),
    trule(T2A_MARK, ORCH, "call_t2a_search", "tool",
          {"operation": "search", "query": "select:request_review"}),
    trule(T2A_MARK, ORCH, "call_t2a_exec", "tool",
          {"operation": "exec", "name": "request_review",
           "args": {"content": "T2A_REVIEW_CONTENT color.txt GREEN"}}),
    reply(T2A_MARK, ORCH, "color.txt written GREEN and review completed."),
    reply("T2A_REVIEW_CONTENT", REV, "Companion review OK: draft approved for color.txt."),
]

# --- T2b: framework-driven companion (TUI /companion:framework) ---
T2B_MARK = "create sky.txt containing exactly the word AZURE"
rules += [
    trule(T2B_MARK, ORCH, "call_t2b_write", "write", {"path": "sky.txt", "content": "AZURE"}),
    reply(T2B_MARK, ORCH, "Wrote sky.txt with AZURE. T2B_SKY_DONE"),
    reply("T2B_SKY_DONE", REV, "Companion framework review OK: sky.txt correct."),
]

# --- T3: goals + companion (headless --goal) ---
T3_MARK = "Create the file done.txt in the project root containing exactly the word DONE"
rules += [
    trule(T3_MARK, ORCH, "call_t3_write", "write", {"path": "done.txt", "content": "DONE"}),
    trule(T3_MARK, ORCH, "call_t3_search", "tool",
          {"operation": "search", "query": "select:request_review"}),
    trule(T3_MARK, ORCH, "call_t3_exec", "tool",
          {"operation": "exec", "name": "request_review",
           "args": {"content": "T3_REVIEW_CONTENT done.txt DONE"}}),
    trule(T3_MARK, ORCH, "call_t3_goal_complete", "goal",
          {"action": "update", "status": "complete",
           "reason": "done.txt contains DONE and companion review finished."}),
    reply(T3_MARK, ORCH, "done.txt created, reviewed, and goal completion called."),
    reply("T3_REVIEW_CONTENT", REV, "Companion review OK: done.txt draft approved."),
]

with open(sys.argv[1], "w") as fh:
    json.dump({"rules": rules}, fh, indent=2)
PY

MOCK_PORT="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1]); s.close()')"
export LMS_URL="http://127.0.0.1:${MOCK_PORT}/v1"
MOCK_LLM_LOG="$E2E_ROOT/mock-requests.log"
export MOCK_LLM_LOG

MOCK_PID=""
cleanup() {
  if [ -n "${MOCK_PID:-}" ]; then
    kill "$MOCK_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$MOCK_PID" 2>/dev/null || break
      sleep 0.2
    done
    kill -9 "$MOCK_PID" 2>/dev/null || true
    wait "$MOCK_PID" 2>/dev/null || true
    MOCK_PID=""
  fi
}
trap cleanup EXIT INT TERM

MOCK_LLM_PORT="$MOCK_PORT" MOCK_SCRIPT="$SCRIPT_JSON" MOCK_FILLER_KB=1 \
  python3 "$SCRIPT_DIR/mockllm/server.py" > "$E2E_ROOT/mock-server.log" 2>&1 &
MOCK_PID=$!

ready=0
for _ in $(seq 1 50); do
  if curl -sf --max-time 1 "$LMS_URL/models" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 0.2
done
if [ "$ready" != "1" ]; then
  echo "FAIL: mock LLM did not become ready on $LMS_URL"
  cat "$E2E_ROOT/mock-server.log" >&2
  exit 1
fi
echo "[t-mock] mock LLM ready on $LMS_URL (pid $MOCK_PID) — LM Studio NOT used"

overall=0
T_MOCK_PER_SCRIPT_TIMEOUT="${T_MOCK_PER_SCRIPT_TIMEOUT:-420}" \
SCRIPT_DIR="$SCRIPT_DIR" REPO_ROOT="$REPO_ROOT" \
  python3 - <<'PY' || overall=$?
import os
import signal
import subprocess
import sys

e2e_root = os.environ["E2E_ROOT"]
script_dir = os.environ["SCRIPT_DIR"]
repo_root = os.environ["REPO_ROOT"]
per_timeout = int(os.environ.get("T_MOCK_PER_SCRIPT_TIMEOUT", "420"))
overall = 0

for name in ("t1_orchestration", "t2_companion", "t3_goals_companion", "t4_all"):
    log_path = os.path.join(e2e_root, name + ".log")
    print(f"=== {name} (timeout {per_timeout}s) ===", flush=True)
    with open(log_path, "w") as lf:
        p = subprocess.Popen(["bash", os.path.join(script_dir, name + ".sh")],
                             cwd=repo_root, stdout=lf, stderr=subprocess.STDOUT,
                             start_new_session=True)
        try:
            rc = p.wait(timeout=per_timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(p.pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
            try:
                p.wait(timeout=5)
            except subprocess.TimeoutExpired:
                try:
                    os.killpg(p.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                p.wait()
            rc = 124
    with open(log_path, errors="replace") as lf:
        lines = lf.readlines()
    sys.stdout.writelines(lines[-100:])
    print(f"{name} rc={rc} (full log: {log_path})", flush=True)
    if rc != 0:
        overall = 1

sys.exit(overall)
PY

# Verify the scenarios actually talked to our loopback mock (not some other endpoint).
CHAT_POSTS=$(grep -c "POST /v1/chat/completions" "$MOCK_LLM_LOG" 2>/dev/null || true)
echo "[t-mock] mock served $CHAT_POSTS chat completion POSTs"
if [ "${CHAT_POSTS:-0}" -lt 1 ]; then
  echo "FAIL: mock received no chat completion requests"
  overall=1
fi

cleanup
trap - EXIT INT TERM
if curl -sf --max-time 1 "$LMS_URL/models" >/dev/null 2>&1; then
  echo "FAIL: mock port $MOCK_PORT still serving after teardown"
  overall=1
else
  echo "[t-mock] mock port $MOCK_PORT free after teardown"
fi

echo
echo "=== T-MOCK RESULTS ($E2E_ROOT/results.tsv) ==="
if [ -f "$E2E_ROOT/results.tsv" ]; then
  column -t -s "$(printf '\t')" "$E2E_ROOT/results.tsv" || cat "$E2E_ROOT/results.tsv"
fi
exit "$overall"
