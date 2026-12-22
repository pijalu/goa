#!/usr/bin/env bash
# w4_webui_streaming_mock.sh — deterministic WebUI incremental streaming growth
# in a real headless Chromium, driven by a loopback mock LLM with paced SSE
# chunks (MOCK_STREAM_CHUNK_DELAY_MS).
#
# Why this exists separately from w1: w1 drives a live provider. A fast model
# can deliver a short reply in ONE SSE content delta (measured: k3.2-flash sent
# a 6-line reply as a single 35-byte delta), in which case one terminal paint
# and 0 -> final DOM growth is CORRECT. Proving that the page paints multiple
# intermediate states during an in-flight turn requires controlled chunk
# timing — supplied here by the mock's per-chunk delay.
#
# Hermetic and credential-free: isolated HOME + GOA_HOME + project dir, dummy
# provider api_key "mock-key" pointing only at http://127.0.0.1, headless-only
# Chromium via agent-browser on a dedicated short AGENT_BROWSER_SOCKET_DIR.
#
# Usage:
#   e2e/w4_webui_streaming_mock.sh
#   E2E_ROOT=/tmp/my-w4 GOA_BIN=/path/to/goa e2e/w4_webui_streaming_mock.sh

set -euo pipefail
cd "$(dirname "$0")/.."

E2E_ROOT="${E2E_ROOT:-/tmp/goa-e2e/w4-$(date +%Y%m%d-%H%M%S)}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
export E2E_ROOT
USER_GOA_BIN="${GOA_BIN:-}"
source e2e/lib.sh
GOA_BIN="${USER_GOA_BIN:-$E2E_ROOT/build/goa}"
export GOA_BIN
# lib.sh presets MOCK_LLM_PORT=8017 — prefer a fresh free loopback port unless
# the caller explicitly passed W4_MOCK_PORT.
export AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
command -v "$AGENT_BROWSER_BIN" >/dev/null || { fail "agent-browser not found"; exit 2; }

RESULTS_TSV="$E2E_ROOT/results.tsv"
: > "$RESULTS_TSV"
SHOT_DIR="$E2E_ROOT/shots"
mkdir -p "$SHOT_DIR"

free_port() {
  python3 - <<'PY'
import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])
PY
}
port_free() {
  python3 - "$1" <<'PY'
import socket, sys
s = socket.socket()
try:
    s.bind(("127.0.0.1", int(sys.argv[1])))
    print("yes")
except OSError:
    print("no")
finally:
    s.close()
PY
}

MOCK_PORT="${W4_MOCK_PORT:-$(free_port)}"
WEB_PORT="${GOA_WEB_PORT:-$(free_port)}"
export MOCK_PORT WEB_PORT

HOME_DIR="$E2E_ROOT/home"
OS_HOME_DIR="$E2E_ROOT/os_home"
PROJ_DIR="$E2E_ROOT/proj"
mkdir -p "$HOME_DIR/.goa" "$OS_HOME_DIR" "$PROJ_DIR/.goa"

mkdir -p "$(dirname "$GOA_BIN")"
log "building goa -> $GOA_BIN"
go build -o "$GOA_BIN" ./cmd/goa/

AB_SOCK_DIR="${AGENT_BROWSER_SOCKET_DIR:-/tmp/goa-w4-ab-$$}"
mkdir -p "$AB_SOCK_DIR"
export AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR"
SESSION="goa-webui-stream-$$"
export AGENT_BROWSER_SESSION="$SESSION"

MOCK_PID=""
WEB_PID=""

python3 - "$HOME_DIR" "$PROJ_DIR" "$MOCK_PORT" "$E2E_ROOT" <<'PY'
import json, sys

home_dir, proj_dir, port, root = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4]
home_cfg = {
    "active_provider": "mock",
    "active_model": "mock-chat",
    "providers": [{"id": "mock", "name": "Mock", "endpoint": "http://127.0.0.1:%d/v1" % port,
                   "api_key": "mock-key", "preferred": True}],
    "models": [{"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off"}],
    "memory": {"enabled": False},
    "telegram": {"enabled": False},
    "thinking_levels": {"default": "off", "main_agent": "off"},
}
with open(home_dir + "/.goa/config.yaml", "w") as f:
    json.dump(home_cfg, f, indent=2)
proj_cfg = {
    "active_provider": "mock",
    "active_model": "mock-chat",
    "execution": {"mode": "yolo"},
    "mode": {"defaults": {"coder": "yolo"}},
    "memory": {"enabled": False},
    "telegram": {"enabled": False},
    "thinking_levels": {"default": "off", "main_agent": "off"},
}
with open(proj_dir + "/.goa/config.yaml", "w") as f:
    json.dump(proj_cfg, f, indent=2)

lines = ["W4_LINE_%02d" % i for i in range(16)]
script = {"rules": [{"match": "W4-STREAM-MARKER", "reply": "\n".join(lines), "chunk": 10}]}
with open(root + "/mock_script.json", "w") as f:
    json.dump(script, f, indent=2)
PY

# cleanup runs on every exit path and converts cleanup failures into exit 1.
cleanup() {
  local rc=$?
  trap - EXIT
  local cleanup_failed=0
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"

  # 1. Identify owned Chrome root (if still reachable) before closing session.
  local chrome_pid="" udd="" ws_out="" cdp_port=""
  ws_out="$(AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" get cdp-url 2>/dev/null || true)"
  cdp_port="$(python3 - "$ws_out" <<'PY'
import sys
from urllib.parse import urlparse
try:
    print(urlparse(sys.argv[1].strip().strip('"')).port or "")
except Exception:
    print("")
PY
)"
  if [ -n "$cdp_port" ]; then
    chrome_pid="$(lsof -nP -iTCP:"$cdp_port" -sTCP:LISTEN -t 2>/dev/null | head -1 || true)"
  fi
  if [ -n "$chrome_pid" ]; then
    udd="$(ps -p "$chrome_pid" -o args= 2>/dev/null | python3 -c 'import re,sys; m=re.search(r"--user-data-dir=(\S+)", sys.stdin.read()); print(m.group(1) if m else "")' || true)"
  fi

  # 2. Close ONLY our named agent-browser session.
  AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" close >/dev/null 2>&1 || true
  sleep 1

  if [ -n "$chrome_pid" ] && ps -p "$chrome_pid" >/dev/null 2>&1; then
    local still_args
    still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
    if [ -n "$udd" ] && printf '%s' "$still_args" | grep -qF "$udd" && printf '%s' "$still_args" | grep -q -- "--headless"; then
      kill -9 "$chrome_pid" 2>/dev/null || true
      sleep 0.5
    fi
  fi
  if [ -z "$chrome_pid" ] || ! ps -p "$chrome_pid" >/dev/null 2>&1; then
    record chrome_root_stopped PASS "pid=${chrome_pid:-none}"
  else
    record chrome_root_stopped FAIL "pid=$chrome_pid still alive"
    cleanup_failed=1
  fi

  # 3. Stop agent-browser daemons bound to our dedicated socket dir (never others).
  local ab_stop_out
  ab_stop_out="$(python3 - "$AB_SOCK_DIR" <<'PY'
import os, signal, subprocess, sys, time
target = "AGENT_BROWSER_SOCKET_DIR=" + sys.argv[1]
fam = {os.getpid()}
p = os.getppid()
while p > 1:
    fam.add(p)
    try:
        p = int(subprocess.check_output(["ps", "-o", "ppid=", "-p", str(p)], text=True).strip())
    except Exception:
        break

def alive(pid):
    try:
        st = subprocess.check_output(["ps", "-o", "stat=", "-p", str(pid)], text=True).strip()
        return bool(st) and not st.startswith("Z")
    except Exception:
        return False

def victims():
    out = subprocess.check_output(["ps", "eww", "-ax", "-o", "pid=,args="], text=True, errors="replace")
    v = []
    for ln in out.splitlines():
        parts = ln.strip().split()
        if len(parts) < 2 or not parts[0].isdigit():
            continue
        pid = int(parts[0])
        if pid in fam:
            continue
        argv0 = os.path.basename(parts[1])
        arg2 = parts[2] if len(parts) > 2 and "=" not in parts[2] else ""
        if "agent-browser" not in argv0 and "/agent-browser/" not in arg2:
            continue
        if target in parts[2:] and alive(pid):
            v.append(pid)
    return sorted(set(v))

for pid in victims():
    try:
        os.kill(pid, signal.SIGTERM)
    except Exception:
        pass
time.sleep(1)
for pid in victims():
    try:
        os.kill(pid, signal.SIGKILL)
    except Exception:
        pass
time.sleep(0.2)
left = victims()
print("remaining_daemons=" + repr(left))
sys.exit(0 if not left else 1)
PY
)" || true
  echo "$ab_stop_out" >> "$report"
  case "$ab_stop_out" in
    *"remaining_daemons=[]"*) record daemons_stopped PASS "$ab_stop_out" ;;
    *) record daemons_stopped FAIL "$ab_stop_out"; cleanup_failed=1 ;;
  esac

  # 4. Stop owned goa server (SIGTERM then SIGKILL escalation) and verify port free.
  if [ -n "$WEB_PID" ]; then
    kill "$WEB_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$WEB_PID" 2>/dev/null || break
      sleep 0.2
    done
    kill -9 "$WEB_PID" 2>/dev/null || true
    wait "$WEB_PID" 2>/dev/null || true
  fi
  if [ -n "$WEB_PID" ] && ps -p "$WEB_PID" >/dev/null 2>&1; then
    record server_pid_stopped FAIL "pid=$WEB_PID still alive"
    cleanup_failed=1
  else
    record server_pid_stopped PASS "pid=${WEB_PID:-none}"
  fi
  if [ "$(port_free "$WEB_PORT")" = "yes" ]; then
    record server_port_free PASS "port=$WEB_PORT"
  else
    record server_port_free FAIL "port=$WEB_PORT still bound"
    cleanup_failed=1
  fi

  # 5. Stop owned mock LLM and verify its port free.
  if [ -n "$MOCK_PID" ]; then
    kill "$MOCK_PID" 2>/dev/null || true
    wait "$MOCK_PID" 2>/dev/null || true
  fi
  if [ "$(port_free "$MOCK_PORT")" = "yes" ]; then
    record mock_port_free PASS "port=$MOCK_PORT"
  else
    record mock_port_free FAIL "port=$MOCK_PORT still bound"
    cleanup_failed=1
  fi

  echo "evidence_dir=$E2E_ROOT original_rc=$rc cleanup_failed=$cleanup_failed" >> "$report"
  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ]; then
    exit 1
  fi
  exit 0
}
trap cleanup EXIT

# ---------------------------------------------------------------- services

MOCK_LOG="$E2E_ROOT/mock_requests.log"
: > "$MOCK_LOG"
MOCK_LLM_PORT="$MOCK_PORT" MOCK_MODEL_ID="mock-chat" MOCK_SCRIPT="$E2E_ROOT/mock_script.json" \
  MOCK_STREAM_CHUNK_DELAY_MS=45 MOCK_LLM_LOG="$MOCK_LOG" \
  python3 "$PWD/e2e/mockllm/server.py" > "$E2E_ROOT/mock_server.out" 2>&1 &
MOCK_PID=$!
for _ in $(seq 1 50); do
  curl -s --max-time 1 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 && break
  sleep 0.2
done
curl -s --max-time 2 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 \
  || { fail "mock LLM did not become ready"; exit 1; }

(
  cd "$PROJ_DIR"
  HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" GOA_ACTIVE_PROVIDER=mock GOA_ACTIVE_MODEL=mock-chat \
    exec "$GOA_BIN" server --server-addr "127.0.0.1:$WEB_PORT"
) > "$E2E_ROOT/webui.log" 2>&1 &
WEB_PID=$!

SESSION_URL=""
for _ in $(seq 1 60); do
  SESSION_URL="$(curl -s -o /dev/null -w '%{redirect_url}' "http://127.0.0.1:$WEB_PORT/" 2>/dev/null || true)"
  [ -n "$SESSION_URL" ] && break
  sleep 0.5
done
[ -n "$SESSION_URL" ] || { fail "goa server did not answer / on port $WEB_PORT"; exit 1; }
case "$SESSION_URL" in
  /*) SESSION_URL="http://127.0.0.1:$WEB_PORT$SESSION_URL" ;;
esac

# ---------------------------------------------------------------- browser

ab() { "$AGENT_BROWSER_BIN" "$@" >/dev/null 2>&1 || true; }
abq() { AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" eval "$1" 2>/dev/null || true; }
press_str() { local s="$1" i; for (( i = 0; i < ${#s}; i++ )); do ab press "${s:$i:1}"; done; }

ab open "$SESSION_URL"
wait_for_js() { local expr="$1" secs="$2" n; for (( n = 0; n < secs * 5; n++ )); do abq "$expr" | grep -q true && return 0; sleep 0.2; done; return 1; }

if wait_for_js "document.body.dataset.plane==='blocks' && document.getElementById('status') && document.getElementById('status').dataset.state==='live'" 30; then
  record blocks_live PASS "blocks plane attached, status live"
else
  record blocks_live FAIL "page did not reach live blocks state"
fi

# Install an in-page collector before Enter so sampling never misses chunk 1.
INSTALL_JS='(function(){var st={counts:[],lens:[],lastN:0,len:0,quietMs:0};window.__w4=st;var lastChange=Date.now(),lastN=-1,lastLen=-1;setInterval(function(){var txt=Array.from(document.querySelectorAll("#blocks .block.assistant")).map(function(b){return b.innerText;}).join("\n");var m=txt.match(/W4_LINE_\d{2}/g)||[];var n=Array.from(new Set(m)).length,L=txt.length,now=Date.now();if(n!==lastN||L!==lastLen){st.counts.push(n);st.lens.push(L);lastN=n;lastLen=L;lastChange=now;}st.lastN=n;st.len=L;st.quietMs=now-lastChange;},20);return "ok";})()'
abq "$INSTALL_JS" >/dev/null

press_str "W4-STREAM-MARKER please write all sixteen lines"
ab press "Enter"

ST_RAW=""
for _ in $(seq 1 200); do
  sleep 0.1
  ST_RAW="$(abq 'window.__w4')"
  DONE=$(printf '%s' "$ST_RAW" | python3 -c '
import json, sys
try:
    v = json.loads(sys.stdin.read())
    if isinstance(v, str):
        v = json.loads(v)
    print("yes" if v.get("lastN") == 16 and v.get("quietMs", 0) > 800 else "no")
except Exception:
    print("no")
' 2>/dev/null || echo no)
  [ "$DONE" = "yes" ] && break
done

printf '%s' "$ST_RAW" > "$E2E_ROOT/stream_samples.json"
shot_path="$SHOT_DIR/w4-streamed.png"
"$AGENT_BROWSER_BIN" screenshot "$shot_path" >/dev/null 2>&1 || true

CHECK_OUT="$(ST_RAW="$ST_RAW" python3 - <<'PY'
import json, os

raw = os.environ["ST_RAW"]
v = json.loads(raw)
if isinstance(v, str):
    v = json.loads(v)
counts = v.get("counts") or []
lens = v.get("lens") or []
monotonic = all(b >= a for a, b in zip(counts, counts[1:]))
mono_len = all(b >= a for a, b in zip(lens, lens[1:]))
nonzero_mid = [c for c in counts if 0 < c < 16]
all_ok = (
    len(counts) >= 3
    and monotonic
    and mono_len
    and counts[0] == 0
    and counts[-1] == 16
    and len(nonzero_mid) >= 1
    and len(lens) >= 3
    and lens[0] < lens[-1]
)
print("ALL_OK" if all_ok else "BAD", "counts=%s lens=%s" % (counts, lens))
PY
)" || CHECK_OUT="BAD parse_failed"

echo "stream check: $CHECK_OUT"
case "$CHECK_OUT" in
  ALL_OK*) record streaming_incremental PASS "$CHECK_OUT" ;;
  *) record streaming_incremental FAIL "$CHECK_OUT" ;;
esac

# Confirm all 16 exact lines reached the assistant blocks and at least one chat request was served.
FINAL_TXT="$(abq 'Array.from(document.querySelectorAll("#blocks .block.assistant")).map(function(b){return b.innerText;}).join("\n")')"
TOKENS_OK="$(printf '%s' "$FINAL_TXT" | python3 -c '
import re, sys
t = sys.stdin.read()
toks = re.findall(r"W4_LINE_\d{2}", t)
expected = ["W4_LINE_%02d" % i for i in range(16)]
print("yes" if sorted(toks) == expected else "no")
' 2>/dev/null || echo no)"
REQ_COUNT="$(grep -c "POST /v1/chat/completions" "$MOCK_LOG" 2>/dev/null || true)"
if [ "$TOKENS_OK" = "yes" ] && [ "${REQ_COUNT:-0}" -ge 1 ]; then
  record complete_reply_rendered PASS "all 16 tokens rendered once; mock POST count=$REQ_COUNT"
else
  record complete_reply_rendered FAIL "tokens_ok=$TOKENS_OK post_count=$REQ_COUNT"
fi

# Normalize results.tsv statuses to lowercase? Keep w1/w2/w3 3-col PASS/FAIL convention.
cat "$RESULTS_TSV"
grep -q FAIL "$RESULTS_TSV" && exit 1 || exit 0
