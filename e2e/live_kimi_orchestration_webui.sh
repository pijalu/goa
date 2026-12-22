#!/usr/bin/env bash
# live_kimi_orchestration_webui.sh — spec §13.5 live WebUI scenario.
#
# Opt-in ONLY: requires GOA_LIVE_KIMI_E2E=1 (never part of default LM Studio suite).
#
# Starts an owned `goa server` (default blocks plane) in a separate isolated
# project and GOA_HOME, drives headless Chromium via agent-browser (page-owned
# keys only, no clipboard shortcuts, no headed mode), creates a two-role hub
# template THROUGH THE SHARED WIZARD:
#   orchestrator -> kimi-code / k3-1-pro (wire k3.1-pro), thinking xhigh
#   worker       -> kimi-code / k3-2-flash (wire k3.2-flash), thinking xhigh
# active session model is third model k3-256k (thinking off) so fallback is visible.
# Saves and returns to picker, selects created template, runs unique objective,
# asserts DOM + durable events + exact artifact bytes, and retains screenshots.
#
# Credentials: real Kimi api_key read from ~/.goa/config.yaml into shell memory and
# passed ONLY via KIMI_CODE_API_KEY env. Never written to any YAML/log/report.
#
# Env overrides:
#   E2E_ROOT                   evidence dir (default: unique mktemp dir under /tmp)
#   LIVE_WEBUI_RUN_TIMEOUT_SEC run_finished wait timeout in seconds (default: 340)
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$REPO_ROOT"

if [ "${GOA_LIVE_KIMI_E2E:-0}" != "1" ]; then
  echo "SKIP: live credentialed Kimi WebUI e2e requires explicit opt-in GOA_LIVE_KIMI_E2E=1" >&2
  exit 2
fi

export LIVE_KIMI_REAL_HOME="${LIVE_KIMI_REAL_HOME:-$HOME}"

E2E_ROOT="${E2E_ROOT:-$(mktemp -d "${TMPDIR:-/tmp}/goa-live-kimi-webui.XXXXXX")}"
mkdir -p "$E2E_ROOT"
E2E_ROOT="$(cd "$E2E_ROOT" && pwd -P)"
export E2E_ROOT
RESULTS_TSV="$E2E_ROOT/results.tsv"
printf 'scenario\tassertion\tstatus\tdetail\n' > "$RESULTS_TSV"

record() {
  local detail
  detail="$(printf '%s' "${4:-}" | tr '\t\n' '  ')"
  printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$detail" >> "$RESULTS_TSV"
  echo "$3 [$1] $2 :: $detail" >&2
}
pass() { record "$1" "$2" "PASS" "${3:-}"; }

AGENT_BROWSER_BIN="${AGENT_BROWSER_BIN:-agent-browser}"
command -v "$AGENT_BROWSER_BIN" >/dev/null 2>&1 || AGENT_BROWSER_BIN="/opt/homebrew/bin/agent-browser"
export AGENT_BROWSER_BIN

SESSION="goa-live-kimi-webui-$$"
export AGENT_BROWSER_SESSION="$SESSION"

BUILD_DIR="$(mktemp -d "${TMPDIR:-/tmp}/goa-live-kimi-webui-build.XXXXXX")"
GOA_BIN="$BUILD_DIR/goa"
CDP_PREP_BIN="$BUILD_DIR/cdp_prep"
export CDP_PREP_BIN
export LIVE_WEBUI_RUN_TIMEOUT_SEC="${LIVE_WEBUI_RUN_TIMEOUT_SEC:-340}"
WEB_PID=""
WEB_PORT=""

free_port() {
  python3 - <<'PY'
import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])
PY
}

port_no_listen() {
  if lsof -nP -iTCP:"$1" -sTCP:LISTEN -t 2>/dev/null | grep -q '[0-9]'; then
    echo "no"
  else
    echo "yes"
  fi
}

# Load key from real ~/.goa/config.yaml into shell memory/env only (never argv/logs).
KIMI_CODE_API_KEY="$(/usr/bin/ruby -ryaml -e '
c = YAML.load_file(File.expand_path("~/.goa/config.yaml"))
ps = c["providers"]
p = ps.is_a?(Array) ? ps.find { |x| x["id"] == "kimi-code" } : ps["kimi-code"]
abort("kimi-code api_key missing") unless p && p["api_key"] && !p["api_key"].empty?
print p["api_key"]
')" || { echo "FAIL: could not read kimi-code api_key from ~/.goa/config.yaml" >&2; rm -rf "$BUILD_DIR"; exit 2; }
export KIMI_CODE_API_KEY

cleanup() {
  local rc=$?
  trap - EXIT
  set +e
  local cleanup_failed=0
  local report="$E2E_ROOT/cleanup.txt"
  : > "$report"

  # 1. Identify our owned Chrome root PID via its CDP listening port and profile dir.
  local chrome_pid="" udd="" ws_out="" cdp_port=""
  ws_out="$(AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" get cdp-url 2>/dev/null || true)"
  cdp_port="$(python3 - "$ws_out" <<'PY'
import sys
from urllib.parse import urlparse
s = sys.argv[1].strip().strip('"')
try:
    print(urlparse(s).port or "")
except Exception:
    print("")
PY
)"
  if [ -n "$cdp_port" ]; then
    chrome_pid="$(lsof -nP -iTCP:"$cdp_port" -sTCP:LISTEN -t 2>/dev/null | head -1 || true)"
  fi
  if [ -n "$chrome_pid" ]; then
    udd="$(ps -p "$chrome_pid" -o args= 2>/dev/null | python3 -c 'import re,sys; m=re.search(r"--user-data-dir=(\S+)", sys.stdin.read()); print(m.group(1) if m else "")' || true)"
    local root_args
    root_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
    if printf '%s' "$root_args" | grep -q -- "--headless"; then
      echo "chrome_headless pid=$chrome_pid udd=$udd" >> "$report"
      record "cleanup" "chrome_headless" "PASS" "pid=$chrome_pid udd=$udd"
    else
      echo "chrome_headless MISSING on pid=$chrome_pid" >> "$report"
      record "cleanup" "chrome_headless" "FAIL" "pid=$chrome_pid"
      cleanup_failed=1
    fi
  fi

  # 2. Close ONLY our named agent-browser session; never close others.
  AGENT_BROWSER_SESSION="$SESSION" "$AGENT_BROWSER_BIN" close > /dev/null 2>&1 || true
  sleep 1.5

  if [ -n "$chrome_pid" ]; then
    if ps -p "$chrome_pid" >/dev/null 2>&1; then
      local still_args
      still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
      if [ -n "$udd" ] && printf '%s' "$still_args" | grep -qF "$udd"; then
        kill "$chrome_pid" 2>/dev/null || true
        sleep 1
      fi
      if ps -p "$chrome_pid" >/dev/null 2>&1; then
        still_args="$(ps -p "$chrome_pid" -o args= 2>/dev/null || true)"
        if [ -n "$udd" ] && printf '%s' "$still_args" | grep -qF "$udd"; then
          kill -9 "$chrome_pid" 2>/dev/null || true
          sleep 0.5
        fi
      fi
    fi
    if ps -p "$chrome_pid" >/dev/null 2>&1; then
      echo "chrome_root_pid $chrome_pid STILL_ALIVE" >> "$report"
      record "cleanup" "chrome_root_stopped" "FAIL" "pid=$chrome_pid"
      cleanup_failed=1
    else
      echo "chrome_root_pid $chrome_pid stopped" >> "$report"
      record "cleanup" "chrome_root_stopped" "PASS" "pid=$chrome_pid"
    fi
  fi

  local bchk_rc=0
  python3 - "$SESSION" "$udd" <<'PY' > "$E2E_ROOT/browser_cleanup_check.txt" 2>&1 || bchk_rc=$?
import os, subprocess, sys
session, udd = sys.argv[1], sys.argv[2]
out = subprocess.check_output(["agent-browser", "session", "list"], stderr=subprocess.STDOUT).decode("utf-8", "replace")
sess_ok = session not in out
ps = subprocess.check_output(["ps", "-eo", "pid,args"], stderr=subprocess.DEVNULL).decode("utf-8", "replace")
procs = []
me = os.getpid()
for line in ps.splitlines():
    line = line.strip()
    if not line or "Google Chrome" not in line:
        continue
    pid_s, args = line.split(None, 1)
    if int(pid_s) == me:
        continue
    if udd and ("--user-data-dir=" + udd) in args:
        procs.append(pid_s)
print("session_list_ok=" + str(sess_ok), "remaining_chrome_for_udd=" + str(procs))
sys.exit(0 if (sess_ok and not procs) else 1)
PY
  cat "$E2E_ROOT/browser_cleanup_check.txt" >> "$report"
  if [ "$bchk_rc" -eq 0 ]; then
    record "cleanup" "browser_session_and_profile_gone" "PASS" "session=$SESSION"
  else
    record "cleanup" "browser_session_and_profile_gone" "FAIL" "session=$SESSION"
    cleanup_failed=1
  fi

  # 3. Stop owned `goa server` PID (escalate to SIGKILL if needed); verify PID and port.
  if [ -n "$WEB_PID" ]; then
    kill "$WEB_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$WEB_PID" 2>/dev/null || break
      sleep 0.2
    done
    if kill -0 "$WEB_PID" 2>/dev/null; then
      kill -9 "$WEB_PID" 2>/dev/null || true
      sleep 0.3
    fi
    wait "$WEB_PID" 2>/dev/null || true
    if ps -p "$WEB_PID" >/dev/null 2>&1; then
      echo "web_pid $WEB_PID STILL_ALIVE" >> "$report"
      record "cleanup" "server_pid_stopped" "FAIL" "pid=$WEB_PID"
      cleanup_failed=1
    else
      echo "web_pid $WEB_PID stopped" >> "$report"
      record "cleanup" "server_pid_stopped" "PASS" "pid=$WEB_PID"
    fi
  fi
  if [ -n "$WEB_PORT" ]; then
    if [ "$(port_no_listen "$WEB_PORT")" = "yes" ]; then
      echo "web_port $WEB_PORT has no LISTEN socket" >> "$report"
      record "cleanup" "server_port_free" "PASS" "port=$WEB_PORT"
    else
      echo "web_port $WEB_PORT STILL_LISTENING" >> "$report"
      record "cleanup" "server_port_free" "FAIL" "port=$WEB_PORT"
      cleanup_failed=1
    fi
  fi

  # 4. Credential-safety scan of all files in $E2E_ROOT + YAML api_key check.
  local scan_out="" scan_rc=0
  scan_out="$(python3 "$SCRIPT_DIR/live_kimi_common.py" scan-credentials --root "$E2E_ROOT" 2>&1)" || scan_rc=$?
  printf '%s\n' "$scan_out" > "$E2E_ROOT/credential_scan.json"
  printf '%s\n' "$scan_out" >> "$report"
  if [ "$scan_rc" -eq 0 ]; then
    record "cleanup" "credential_absence_and_real_config_unchanged" "PASS" "$scan_out"
  else
    record "cleanup" "credential_absence_and_real_config_unchanged" "FAIL" "$scan_out"
    cleanup_failed=1
  fi

  # 5. Remove owned build dir and unset key.
  rm -rf "$BUILD_DIR"
  if [ ! -d "$BUILD_DIR" ]; then
    echo "build_dir $BUILD_DIR removed" >> "$report"
  else
    echo "build_dir $BUILD_DIR STILL_PRESENT" >> "$report"
    cleanup_failed=1
  fi
  unset KIMI_CODE_API_KEY || true

  echo "evidence_dir=$E2E_ROOT original_rc=$rc cleanup_failed=$cleanup_failed session=$SESSION web_pid=$WEB_PID port=$WEB_PORT" >> "$report"
  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ]; then
    exit 1
  fi
  exit 0
}
trap cleanup EXIT

# --- Build binaries ------------------------------------------------------------
(cd "$REPO_ROOT" && go build -o "$GOA_BIN" ./cmd/goa)
(cd "$REPO_ROOT" && go build -o "$CDP_PREP_BIN" ./e2e/cdp_prep)
pass "webui_live_setup" "binaries_built" "goa and cdp_prep built"

# --- Discover/preflight models and write non-secret isolated configs (no preseed)
if python3 "$SCRIPT_DIR/live_kimi_common.py" setup --root "$E2E_ROOT" --template-id "kimi-webui-live" --preseed 0 \
    > "$E2E_ROOT/setup.out" 2> "$E2E_ROOT/setup.err"; then
  pass "webui_live_setup" "isolated_non_secret_configs_written_no_preseeded_template" "wizard creates template"
else
  err_detail="$(python3 - "$E2E_ROOT" <<'PY'
import json, os, sys
root = sys.argv[1]
parts = []
se = os.path.join(root, "setup.err")
if os.path.isfile(se):
    parts.append(open(se, encoding="utf-8", errors="replace").read().strip()[-500:])
dp = os.path.join(root, "diagnostics.json")
if os.path.isfile(dp):
    d = json.load(open(dp))
    for p in d.get("preflights", []):
        if not p.get("ok"):
            parts.append(f"{p.get('wire_model')} http={p.get('http_status')} err={p.get('error')} echoes={p.get('model_echoes')}")
print(" | ".join(parts)[:1000])
PY
)"
  record "webui_live_setup" "preflight_failed" "FAIL" "$err_detail"
  exit 1
fi

python3 - "$E2E_ROOT/diagnostics.json" "$RESULTS_TSV" <<'PY'
import json, sys
d = json.load(open(sys.argv[1]))
ids = d["configured_model_ids"]
wires = d["wire_model_names"]
rows = [
    ("webui_live_setup", "configured_ids_and_wire_models_verified", "PASS",
     f"orch={ids['orchestrator']}/{wires['orchestrator']} worker={ids['worker']}/{wires['worker']} session={ids['session']}/{wires['session']}"),
]
for p in d["preflights"]:
    detail = (f"cfg={p['configured_model_id']} wire={p['wire_model']} think={p['configured_thinking']} "
              f"wire_effort={p['wire_reasoning_effort']} http={p['http_status']} echoes={p['model_echoes']} "
              f"finish={p['finish_reasons']} err={p['error']}")
    rows.append(("webui_live_setup", f"preflight_{p['wire_model']}", "PASS" if p["ok"] else "FAIL", detail))
with open(sys.argv[2], "a", encoding="utf-8") as f:
    for r in rows:
        f.write("\t".join(r) + "\n")
PY

PROJ_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["proj_dir"])' "$E2E_ROOT/run_params.json")"
HOME_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["home_dir"])' "$E2E_ROOT/run_params.json")"
OS_HOME_DIR="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["os_home_dir"])' "$E2E_ROOT/run_params.json")"

WEB_PORT="$(free_port)"
export WEB_PORT PROJ_DIR HOME_DIR
(
  cd "$PROJ_DIR"
  HOME="$OS_HOME_DIR" GOA_HOME="$HOME_DIR" exec "$GOA_BIN" server --server-addr "127.0.0.1:$WEB_PORT"
) > "$E2E_ROOT/webui.log" 2>&1 &
WEB_PID=$!

SESSION_URL=""
for _ in $(seq 1 60); do
  SESSION_URL="$(curl -s -o /dev/null -w '%{redirect_url}' "http://127.0.0.1:$WEB_PORT/" 2>/dev/null || true)"
  [ -n "$SESSION_URL" ] && break
  sleep 0.5
done
if [ -z "$SESSION_URL" ]; then
  echo "FAIL: owned goa server did not answer / on port $WEB_PORT" >&2
  exit 1
fi
export SESSION_URL
pass "webui_live_setup" "owned_go_server_started" "pid=$WEB_PID port=$WEB_PORT url=$SESSION_URL"

python3 "$SCRIPT_DIR/live_kimi_webui_flow.py" > "$E2E_ROOT/webui_flow.out" 2> "$E2E_ROOT/webui_flow.err" || {
  flow_rc=$?
  # Write failure diagnostics (sanitized, redacted) even when flow failed early.
  python3 - "$E2E_ROOT" "$SCRIPT_DIR" <<'PY' || true
import os, sys
root, script_dir = sys.argv[1], sys.argv[2]
sys.path.insert(0, script_dir)
from live_kimi_common import load_params, collect_failure_details
params = load_params(root)
key = os.environ.get("KIMI_CODE_API_KEY", "")
collect_failure_details(root, params, extra_note="webui flow exited non-zero; see webui_flow.err and results.tsv", key=key)
PY
  tail -n 15 "$E2E_ROOT/webui_flow.err" >&2 || true
  exit "$flow_rc"
}

echo "LIVE_KIMI_WEBUI_SCRIPT_PASS evidence=$E2E_ROOT"
exit 0
