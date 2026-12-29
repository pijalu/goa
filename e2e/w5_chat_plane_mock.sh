#!/usr/bin/env bash
# w5_chat_plane_mock.sh — Phase 6 Native Chat (plane=chat) headless Chromium e2e
# and non-regression smoke against a loopback mock LLM (mock-key, no credentials).
#
# What it does:
#   1. Builds goa once (unless caller supplies GOA_BIN) and runs a hermetic mock
#      LLM + default `chat` goa server + explicit `--server-ui blocks` goa server.
#   2. Shell smoke checks (recorded in $E2E_ROOT/results.tsv, 3-col PASS/FAIL):
#      - default server renders blocks plane unchanged (browser + HTML)
#      - `?ui=chat` override renders Native Chat shell and reaches live snapshot
#      - default goa server renders Native Chat shell without query param
#      - CSP nonce header count is exactly 1 and matches inline script/style
#   3. Runs the full Go CDP/WS/SSE suite:
#      go test -tags e2e -count=1 -timeout 8m ./e2e/chatplane/ -v
#      (Go TestMain manages its own hermetic mock, servers, and headless Chromium;
#       W5_CHATPLANE_ROOT scopes its run root under $E2E_ROOT/chatplane so this
#       wrapper's cleanup verification also proves no process survived.)
#
# Cleanup trap mirrors w4: closes ONLY our agent-browser session, stops daemons
# bound to our dedicated AGENT_BROWSER_SOCKET_DIR, SIGTERM -> SIGKILL escalation
# for owned goa servers and mock LLM (goa server ignores SIGTERM per bugs.md B1),
# and fails the script if any owned process/port/daemon survives.
#
# Usage:
#   e2e/w5_chat_plane_mock.sh
#   E2E_ROOT=/tmp/my-w5 GOA_BIN=/path/to/goa e2e/w5_chat_plane_mock.sh

set -euo pipefail
cd "$(dirname "$0")/.."

E2E_ROOT="${E2E_ROOT:-/tmp/goa-e2e/w5-$(date +%Y%m%d-%H%M%S)-$$}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
export E2E_ROOT
USER_GOA_BIN="${GOA_BIN:-}"
source e2e/lib.sh
GOA_BIN="${USER_GOA_BIN:-$E2E_ROOT/build/goa}"
export GOA_BIN
export W5_CHATPLANE_ROOT="$E2E_ROOT"

export AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
command -v "$AGENT_BROWSER_BIN" >/dev/null || { fail "agent-browser not found"; exit 2; }

RESULTS_TSV="$E2E_ROOT/results.tsv"
: > "$RESULTS_TSV"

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

MOCK_PORT="$(free_port)"
WEB_PORT="$(free_port)"
WEB_CHAT_PORT="$(free_port)"
export MOCK_PORT WEB_PORT WEB_CHAT_PORT

HOME_DIR="$E2E_ROOT/home"
OS_HOME_DIR="$E2E_ROOT/os_home"
PROJ_DIR="$E2E_ROOT/proj"
mkdir -p "$HOME_DIR/.goa" "$OS_HOME_DIR" "$PROJ_DIR/.goa"

if [ -z "$USER_GOA_BIN" ]; then
  mkdir -p "$(dirname "$GOA_BIN")"
  log "building goa -> $GOA_BIN"
  go build -o "$GOA_BIN" ./cmd/goa/
fi

AB_SOCK_DIR="${W5_AB_SOCK_DIR:-/tmp/goa-w5-ab-$$}"
mkdir -p "$AB_SOCK_DIR"
export AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR"
SESSION="goa-w5-chat-$$"
export AGENT_BROWSER_SESSION="$SESSION"

MOCK_PID=""
WEB_PID=""
WEB_CHAT_PID=""
SHELL_BROWSER_CLOSED=0

stop_pid_escalate() {
  local pid="$1"
  [ -n "$pid" ] || return 0
  kill "$pid" 2>/dev/null || true
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    kill -0 "$pid" 2>/dev/null || break
    sleep 0.2
  done
  kill -9 "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
}

stop_shell_browser() {
  [ "$SHELL_BROWSER_CLOSED" = "1" ] && return 0
  SHELL_BROWSER_CLOSED=1

  local chrome_pid="" udd="" ws_out="" cdp_port=""
  ws_out="$(AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" get cdp-url 2>/dev/null || true)"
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

  AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" close >/dev/null 2>&1 || true
  sleep 1
  if [ -n "$chrome_pid" ] && ps -p "$chrome_pid" >/dev/null 2>&1; then
    local still_args
    still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
    if [ -n "$udd" ] && printf '%s' "$still_args" | grep -qF "$udd" && printf '%s' "$still_args" | grep -q -- "--headless"; then
      kill -9 "$chrome_pid" 2>/dev/null || true
      sleep 0.5
    fi
  fi
  if [ -n "$chrome_pid" ] && ps -p "$chrome_pid" -o stat= 2>/dev/null | grep -qv '^Z'; then
    return 1
  fi
  return 0
}

cleanup() {
  local rc=$?
  trap - EXIT
  local cleanup_failed=0
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"

  # 1. Wrapper browser Chrome root + agent-browser daemons on our socket dir.
  if stop_shell_browser; then
    record wrapper_chrome_stopped PASS "shell browser closed"
  else
    record wrapper_chrome_stopped FAIL "wrapper chrome still alive"
    cleanup_failed=1
  fi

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
    *"remaining_daemons=[]"*) record wrapper_daemons_stopped PASS "$ab_stop_out" ;;
    *) record wrapper_daemons_stopped FAIL "$ab_stop_out"; cleanup_failed=1 ;;
  esac

  # 2. Owned goa servers (SIGTERM -> SIGKILL) and ports.
  stop_pid_escalate "$WEB_PID"
  stop_pid_escalate "$WEB_CHAT_PID"
  local label pid port
  for pair in "blocks_server:$WEB_PID:$WEB_PORT" "chat_server:$WEB_CHAT_PID:$WEB_CHAT_PORT"; do
    IFS=: read -r label pid port <<EOF
$pair
EOF
    local alive_now=0
    if [ -n "$pid" ]; then
      st_out="$(ps -p "$pid" -o stat= 2>/dev/null || true)"
      case "$st_out" in
        ""|Z*) alive_now=0 ;;
        *) alive_now=1 ;;
      esac
    fi
    if [ "$alive_now" -eq 0 ]; then
      record "${label}_pid_stopped" PASS "pid=${pid:-none}"
    else
      record "${label}_pid_stopped" FAIL "pid=$pid still alive"
      cleanup_failed=1
    fi
    if [ "$(port_free "$port")" = "yes" ]; then
      record "${label}_port_free" PASS "port=$port"
    else
      record "${label}_port_free" FAIL "port=$port still bound"
      cleanup_failed=1
    fi
  done

  # 3. Mock LLM and port.
  stop_pid_escalate "$MOCK_PID"
  local mock_alive=0
  if [ -n "$MOCK_PID" ]; then
    case "$(ps -p "$MOCK_PID" -o stat= 2>/dev/null || true)" in
      ""|Z*) mock_alive=0 ;;
      *) mock_alive=1 ;;
    esac
  fi
  if [ "$mock_alive" -eq 0 ] && [ "$(port_free "$MOCK_PORT")" = "yes" ]; then
    record mock_stopped_port_free PASS "pid=${MOCK_PID:-none} port=$MOCK_PORT"
  else
    record mock_stopped_port_free FAIL "pid=$MOCK_PID alive=$mock_alive port_free=$(port_free "$MOCK_PORT")"
    cleanup_failed=1
  fi

  # 4. Global ps sweep for any surviving non-zombie process referencing this
  # run root, our built goa binary, or our agent-browser socket dir (outside our
  # own shell/python family). Go TestMain cleans its own servers/browser, so any
  # survivor here is a real leak.
  local sweep_out
  sweep_out="$(python3 - "$E2E_ROOT" "$AB_SOCK_DIR" "$GOA_BIN" <<'PY'
import os, subprocess, sys
root, sock_dir, goa_bin = sys.argv[1], sys.argv[2], sys.argv[3]
fam = {os.getpid()}
p = os.getppid()
while p > 1:
    fam.add(p)
    try:
        p = int(subprocess.check_output(["ps", "-o", "ppid=", "-p", str(p)], text=True).strip())
    except Exception:
        break
out = subprocess.check_output(["ps", "-axo", "pid=,stat=,args="], text=True, errors="replace")
leaks = []
for ln in out.splitlines():
    f = ln.strip().split(None, 2)
    if len(f) < 3 or not f[0].isdigit() or int(f[0]) in fam or f[1].startswith("Z"):
        continue
    args = f[2]
    if root in args or sock_dir in args or goa_bin in args:
        leaks.append(ln.strip())
print("leaked_processes=" + repr(leaks))
sys.exit(0 if not leaks else 1)
PY
)" || true
  echo "$sweep_out" >> "$report"
  case "$sweep_out" in
    *"leaked_processes=[]"*) record final_ps_zero_leaks PASS "$sweep_out" ;;
    *) record final_ps_zero_leaks FAIL "$sweep_out"; cleanup_failed=1 ;;
  esac

  echo "evidence_dir=$E2E_ROOT original_rc=$rc cleanup_failed=$cleanup_failed" >> "$report"
  echo "--- cleanup report ---"
  cat "$report"

  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ]; then
    exit 1
  fi
  exit 0
}
trap cleanup EXIT

# ---------------------------------------------------------------- configs

python3 - "$HOME_DIR" "$PROJ_DIR" "$MOCK_PORT" "$E2E_ROOT" <<'PY'
import json, sys

home_dir, proj_dir, port, root = sys.argv[1], sys.argv[2], int(sys.argv[3]), sys.argv[4]
providers = [{"id": "mock", "name": "Mock", "endpoint": "http://127.0.0.1:%d/v1" % port,
              "api_key": "mock-key", "preferred": True}]
models = [{"id": "mock-chat", "provider": "mock", "model": "mock-chat", "thinking_level": "off"}]
home_cfg = {
    "active_provider": "mock",
    "active_model": "mock-chat",
    "providers": providers,
    "models": models,
    "memory": {"enabled": False},
    "telegram": {"enabled": False},
    "thinking_levels": {"default": "off", "main_agent": "off", "companion": "off", "planner": "off", "coder": "off"},
}
with open(home_dir + "/.goa/config.yaml", "w") as f:
    json.dump(home_cfg, f, indent=2)
proj_cfg = dict(home_cfg)
proj_cfg.update({
    "execution": {"mode": "yolo"},
    "mode": {"defaults": {"coder": "yolo"}},
})
with open(proj_dir + "/.goa/config.yaml", "w") as f:
    json.dump(proj_cfg, f, indent=2)
with open(home_dir + "/.goa/trust.json", "w") as f:
    json.dump({"decisions": {}, "default": "trusted", "project_trust_prompted": True}, f, indent=2)
with open(root + "/mock_script.json", "w") as f:
    json.dump({"rules": [
        {"match": "W5-SHELL-CHAT", "reply": "W5-SHELL-CHAT-REPLY-OK\n", "chunk": 8},
        {"model": "mock-chat", "reply": "DEFAULT-MOCK-OK\n", "chunk": 64},
    ]}, f, indent=2)
PY

# ---------------------------------------------------------------- services

MOCK_LOG="$E2E_ROOT/mock_requests.log"
: > "$MOCK_LOG"
MOCK_LLM_PORT="$MOCK_PORT" MOCK_MODEL_ID="mock-chat" MOCK_SCRIPT="$E2E_ROOT/mock_script.json" \
  MOCK_STREAM_CHUNK_DELAY_MS=20 MOCK_LLM_LOG="$MOCK_LOG" MOCK_CONTEXT_LENGTH=200000 \
  python3 "$PWD/e2e/mockllm/server.py" > "$E2E_ROOT/mock_server.out" 2>&1 &
MOCK_PID=$!
for _ in $(seq 1 60); do
  curl -s --max-time 1 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 && break
  sleep 0.2
done
curl -s --max-time 2 "http://127.0.0.1:$MOCK_PORT/v1/models" >/dev/null 2>&1 \
  || { fail "mock LLM did not become ready"; exit 1; }

# Default server: no --server-ui (must default to chat).
(
  cd "$PROJ_DIR"
  exec env -u GOA_SERVER_UI -u GOA_UI HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" \
    GOA_ACTIVE_PROVIDER=mock GOA_ACTIVE_MODEL=mock-chat \
    "$GOA_BIN" server --server-addr "127.0.0.1:$WEB_PORT"
) > "$E2E_ROOT/webui_blocks.log" 2>&1 &
WEB_PID=$!

# Explicit --server-ui blocks server (legacy console plane).
(
  cd "$PROJ_DIR"
  exec env -u GOA_SERVER_UI -u GOA_UI HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" \
    GOA_ACTIVE_PROVIDER=mock GOA_ACTIVE_MODEL=mock-chat \
    "$GOA_BIN" server --server-addr "127.0.0.1:$WEB_CHAT_PORT" --server-ui blocks
) > "$E2E_ROOT/webui_chat.log" 2>&1 &
WEB_CHAT_PID=$!

wait_healthz() {
  local port="$1"
  for _ in $(seq 1 100); do
    if curl -s --max-time 2 "http://127.0.0.1:$port/healthz" 2>/dev/null | grep -q '"session"'; then
      return 0
    fi
    sleep 0.2
  done
  return 1
}
wait_healthz "$WEB_PORT" || { fail "default chat server did not become ready on $WEB_PORT"; exit 1; }
wait_healthz "$WEB_CHAT_PORT" || { fail "--server-ui blocks server did not become ready on $WEB_CHAT_PORT"; exit 1; }

get_live_sid() {
  curl -s --max-time 3 "http://127.0.0.1:$1/healthz" | python3 -c '
import json, sys
try:
    print(json.load(sys.stdin).get("session", ""))
except Exception:
    print("")
'
}
SID_DEFAULT="$(get_live_sid "$WEB_PORT")"
SID_CHAT="$(get_live_sid "$WEB_CHAT_PORT")"
[ -n "$SID_DEFAULT" ] && [ -n "$SID_CHAT" ] || { fail "missing live session IDs on servers"; exit 1; }

# ---------------------------------------------------------- shell smoke checks

CHAT_HTML="$(curl -s --max-time 5 "http://127.0.0.1:$WEB_PORT/s/$SID_DEFAULT")"
if printf '%s' "$CHAT_HTML" | grep -q 'data-plane="chat"' && printf '%s' "$CHAT_HTML" | grep -q 'data-default-ui="chat"'; then
  record default_chat_html PASS "default server /s/<id> renders Native Chat shell"
else
  record default_chat_html FAIL "default server HTML not the chat shell"
fi

# Header-level CSP check for ?ui=chat on default blocks server.
CHAT_HDR_FILE="$E2E_ROOT/chat_shell_headers.txt"
curl -s -D "$CHAT_HDR_FILE" -o "$E2E_ROOT/chat_shell.html" --max-time 5 "http://127.0.0.1:$WEB_PORT/s/$SID_DEFAULT?ui=chat"
if python3 - "$CHAT_HDR_FILE" "$E2E_ROOT/chat_shell.html" <<'PY'
import re, sys
hdr_path, body_path = sys.argv[1], sys.argv[2]
hdrs = open(hdr_path, encoding="utf-8", errors="replace").read()
body = open(body_path, encoding="utf-8", errors="replace").read()
csps = re.findall(r"(?im)^content-security-policy:\s*(.+)$", hdrs)
if len(csps) != 1:
    sys.exit(1)
m = re.search(r"'nonce-([^']+)'", csps[0])
if not m:
    sys.exit(1)
nonce = m.group(1)
ok = (
    'data-plane="chat"' in body
    and ('<script nonce="%s">' % nonce) in body
    and ('<style nonce="%s"' % nonce) in body
    and "unsafe-inline" not in csps[0]
    and "access-control-allow-origin" not in hdrs.lower()
)
sys.exit(0 if ok else 1)
PY
then
  record chat_query_override_csp PASS "?ui=chat on default server: chat shell + single nonce CSP + no CORS"
else
  record chat_query_override_csp FAIL "?ui=chat CSP/shell check failed (see chat_shell_headers.txt)"
fi

CHAT_DEFAULT_HTML="$(curl -s --max-time 5 "http://127.0.0.1:$WEB_CHAT_PORT/s/$SID_CHAT")"
if printf '%s' "$CHAT_DEFAULT_HTML" | grep -q 'data-plane="blocks"' && ! printf '%s' "$CHAT_DEFAULT_HTML" | grep -q 'id="gchat-app"'; then
  record server_ui_chat_flag_html PASS "--server-ui blocks server default shell is the blocks console"
else
  record server_ui_chat_flag_html FAIL "--server-ui blocks server HTML not the blocks console"
fi

# Browser smoke in headless Chromium via agent-browser (wrapper's own session).
abq() { AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" eval "$1" 2>/dev/null || true; }
ab_open() { AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" open "$1" >/dev/null 2>&1 || true; }
wait_for_js() { local expr="$1" secs="$2" n; for (( n = 0; n < secs * 5; n++ )); do printf '%s' "$(abq "$expr")" | grep -q true && return 0; sleep 0.2; done; return 1; }

ab_open "http://127.0.0.1:$WEB_PORT/s/$SID_DEFAULT"
if wait_for_js "document.body && document.body.dataset.plane === 'blocks' && !!document.getElementById('status')" 30; then
  record browser_default_blocks_live PASS "browser default plane is blocks"
else
  record browser_default_blocks_live FAIL "browser default plane did not reach blocks live"
fi

ab_open "http://127.0.0.1:$WEB_PORT/s/$SID_DEFAULT?ui=chat"
if wait_for_js "window.GoaChat && GoaChat.getState() && GoaChat.getState().snapshotLoaded && GoaChat.getState().connStatus === 'live'" 30; then
  record browser_chat_override_live PASS "?ui=chat reaches live chat snapshot in headless Chromium"
else
  record browser_chat_override_live FAIL "?ui=chat did not reach live chat snapshot"
fi

# Send one prompt in the chat composer through keyboard events.
abq "var i = document.getElementById('gchat-input'); if (i) { i.focus(); i.value = ''; } 'focused'" >/dev/null
for ch in W 5 - S H E L L - C H A T; do
  AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" press "$ch" >/dev/null 2>&1 || true
done
AGENT_BROWSER_SESSION="$SESSION" AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR" "$AGENT_BROWSER_BIN" press Enter >/dev/null 2>&1 || true
if wait_for_js "GoaChat.getState().items.some(function(it){return it.kind==='assistant' && (it.markdown||'').indexOf('W5-SHELL-CHAT-REPLY-OK') >= 0;}) && !GoaChat.getState().status.busy" 30; then
  record browser_chat_smoke_prompt PASS "chat composer prompt round-trip over WS succeeded"
else
  record browser_chat_smoke_prompt FAIL "chat composer prompt round-trip failed"
fi

if stop_shell_browser; then
  record shell_browser_closed PASS "wrapper headless browser closed before Go suite"
else
  record shell_browser_closed FAIL "wrapper headless browser did not close cleanly"
fi

# ---------------------------------------------------------- Go CDP e2e suite

log "running go test -tags e2e -count=1 -timeout 8m ./e2e/chatplane/ -v"
set +e
go test -tags e2e -count=1 -timeout 8m ./e2e/chatplane/ -v > "$E2E_ROOT/chatplane_go_test.log" 2>&1
go_rc=$?
set -e
echo "go test exit code: $go_rc (full log: $E2E_ROOT/chatplane_go_test.log)"
grep -E '^(=== RUN|--- (PASS|FAIL|SKIP)|PASS|FAIL|ok\s|\[w5-cleanup\])' "$E2E_ROOT/chatplane_go_test.log" | tail -n 120 || tail -n 60 "$E2E_ROOT/chatplane_go_test.log"

if [ "$go_rc" -eq 0 ]; then
  record chatplane_go_suite PASS "go test -tags e2e ./e2e/chatplane -v passed"
else
  record chatplane_go_suite FAIL "go test -tags e2e ./e2e/chatplane -v exit=$go_rc"
fi

GO_CLEANUP_FILE="$E2E_ROOT/chatplane/cleanup_report.txt"
if [ -f "$GO_CLEANUP_FILE" ] && grep -q 'final_ps_leaked_processes=0' "$GO_CLEANUP_FILE" && grep -q 'browser_cleanup_ok=true' "$GO_CLEANUP_FILE"; then
  record chatplane_go_cleanup_report PASS "TestMain cleanup report verified"
else
  record chatplane_go_cleanup_report FAIL "TestMain cleanup report missing or reported leaks"
fi

echo "--- results.tsv ---"
cat "$RESULTS_TSV"
if grep -q $'\tFAIL\t' "$RESULTS_TSV"; then
  exit 1
fi
exit 0
