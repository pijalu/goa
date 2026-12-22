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
export LIVE_WEBUI_RUN_TIMEOUT_SEC="${LIVE_WEBUI_RUN_TIMEOUT_SEC:-480}"
WEB_PID=""
WEB_PORT=""

# Dedicated short Unix-socket directory (<103-byte macOS sun_path limit with
# session suffix) so agent-browser daemons are isolated and can be stopped by
# exact AGENT_BROWSER_SOCKET_DIR environment match in cleanup.
AB_SOCK_DIR="$(mktemp -d /tmp/goa-ab-sock.XXXXXX)"
chmod 700 "$AB_SOCK_DIR"
export AGENT_BROWSER_SOCKET_DIR="$AB_SOCK_DIR"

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
base = ENV["LIVE_KIMI_REAL_HOME"] || Dir.home
c = YAML.load_file(File.join(base, ".goa", "config.yaml"))
ps = c["providers"]
p = ps.is_a?(Array) ? ps.find { |x| x["id"] == "kimi-code" } : ps["kimi-code"]
abort("kimi-code api_key missing") unless p && p["api_key"] && !p["api_key"].empty?
print p["api_key"]
')" || { echo "FAIL: could not read kimi-code api_key from ~/.goa/config.yaml" >&2; rm -rf "$BUILD_DIR" "$AB_SOCK_DIR"; exit 2; }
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
  # Record flow-level FAIL rows (WebUIDriver writes PASS/FAIL) before cleanup rows.
  local flow_fail
  flow_fail="$(python3 - "$RESULTS_TSV" <<'PY'
import sys
n = 0
for ln in open(sys.argv[1], encoding="utf-8").read().splitlines()[1:]:
  parts = ln.split("\t")
  if len(parts) >= 3 and parts[2].strip().lower() != "pass":
      n += 1
print(n)
PY
)"
  if [ "${flow_fail:-1}" = "0" ]; then
    record "cleanup" "flow_assertions_all_pass" "pass" "0 non-pass flow rows"
  else
    record "cleanup" "flow_assertions_all_pass" "fail" "flow_fail_rows=$flow_fail"
    cleanup_failed=1
  fi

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

  # Remove owned Chrome user-data-dir (only matching agent-browser-chrome-* prefix).
  local udd_gone="yes"
  case "$udd" in
    */agent-browser-chrome-*)
      if [ -d "$udd" ]; then
        rm -rf "$udd"
      fi
      if [ -d "$udd" ]; then
        udd_gone="no"
      fi
      ;;
  esac

  local bchk_rc=0
  python3 - "$SESSION" "$udd" "$AGENT_BROWSER_BIN" "$AB_SOCK_DIR" <<'PY' > "$E2E_ROOT/browser_cleanup_check.txt" 2>&1 || bchk_rc=$?
import os, subprocess, sys
session, udd, ab_bin, sock_dir = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
env = dict(os.environ, AGENT_BROWSER_SESSION=session, AGENT_BROWSER_SOCKET_DIR=sock_dir)
out = subprocess.check_output([ab_bin, "session", "list"], stderr=subprocess.STDOUT, env=env).decode("utf-8", "replace")
sess_ok = session not in out
ps = subprocess.check_output(["ps", "-eo", "pid,args"], stderr=subprocess.DEVNULL).decode("utf-8", "replace")
procs = []
me = os.getpid()
for line in ps.splitlines():
  line = line.strip()
  if not line or "Google Chrome" not in line:
      continue
  parts = line.split(None, 1)
  if len(parts) < 2 or not parts[0].isdigit():
      continue
  pid_s, args = parts
  if int(pid_s) == me:
      continue
  if udd and ("--user-data-dir=" + udd) in args:
      procs.append(pid_s)
print("session_list_ok=" + str(sess_ok), "remaining_chrome_for_udd=" + str(procs), "sock_dir=" + sock_dir)
sys.exit(0 if (sess_ok and not procs) else 1)
PY
  cat "$E2E_ROOT/browser_cleanup_check.txt" >> "$report"
  if [ "$bchk_rc" -eq 0 ]; then
    record "cleanup" "browser_session_and_processes_gone" "pass" "session=$SESSION"
  else
    record "cleanup" "browser_session_and_processes_gone" "fail" "session=$SESSION"
    cleanup_failed=1
  fi
  if [ "$udd_gone" = "yes" ]; then
    record "cleanup" "chrome_profile_dir_removed" "pass" "udd=$udd"
  else
    record "cleanup" "chrome_profile_dir_removed" "fail" "udd=$udd"
    cleanup_failed=1
  fi

  # 3. Stop owned `goa server` PID (escalate to SIGKILL since goa server ignores
  # SIGINT/SIGTERM); verify PID is gone and port no longer listens.
  if [ -n "$WEB_PID" ]; then
    kill "$WEB_PID" 2>/dev/null || true
    for _ in 1 2 3 4 5; do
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
      record "cleanup" "server_pid_stopped" "fail" "pid=$WEB_PID"
      cleanup_failed=1
    else
      echo "web_pid $WEB_PID stopped" >> "$report"
      record "cleanup" "server_pid_stopped" "pass" "pid=$WEB_PID"
    fi
  fi
  if [ -n "$WEB_PORT" ]; then
    if [ "$(port_no_listen "$WEB_PORT")" = "yes" ]; then
      echo "web_port $WEB_PORT has no LISTEN socket" >> "$report"
      record "cleanup" "server_port_free" "pass" "port=$WEB_PORT"
    else
      echo "web_port $WEB_PORT STILL_LISTENING" >> "$report"
      record "cleanup" "server_port_free" "fail" "port=$WEB_PORT"
      cleanup_failed=1
    fi
  fi

  # 4. Stop owned agent-browser daemons (they idle up to 1h after close) by
  # matching AGENT_BROWSER_SOCKET_DIR in their environment; exclude self/ancestors.
  local ab_stop_out
  ab_stop_out="$(python3 - "$AB_SOCK_DIR" <<'PY'
import os, signal, subprocess, sys, time
sock_dir = sys.argv[1]
target = "AGENT_BROWSER_" + "SOCKET_DIR=" + sock_dir

ppid_out = subprocess.check_output(["ps", "-eo", "pid=,ppid="], text=True)
ppid_of = {}
for ln in ppid_out.splitlines():
  p = ln.split()
  if len(p) == 2 and p[0].isdigit() and p[1].isdigit():
      ppid_of[int(p[0])] = int(p[1])
fam = set()
cur = os.getpid()
while cur and cur not in fam:
  fam.add(cur)
  cur = ppid_of.get(cur, 0)

def alive(pid):
  r = subprocess.run(["ps", "-p", str(pid), "-o", "stat="], capture_output=True, text=True)
  st = r.stdout.strip()
  return bool(st) and not st.startswith("Z")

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
      # Match only agent-browser executables (never Chrome helpers or shells
      # that merely inherited AGENT_BROWSER_SOCKET_DIR in their environment),
      # and skip zombies, which are already dead and cannot be re-killed.
      argv0_base = os.path.basename(parts[1])
      argv2_base = os.path.basename(parts[2]) if len(parts) > 2 and "=" not in parts[2] else ""
      if "agent-browser" not in argv0_base and "agent-browser" not in argv2_base:
          continue
      if target not in parts[2:]:
          continue
      if not alive(pid):
          continue
      v.append(pid)
  return sorted(set(v))

initial = victims()
signaled = set(initial)
deadline = time.time() + 8.0
term_until = time.time() + 2.0
for pid in initial:
  try: os.kill(pid, signal.SIGTERM)
  except ProcessLookupError: pass

while time.time() < deadline:
  rem = victims()
  if not rem:
      break
  for pid in rem:
      sig = signal.SIGTERM if time.time() < term_until else signal.SIGKILL
      try:
          os.kill(pid, sig)
          signaled.add(pid)
      except ProcessLookupError:
          pass
  time.sleep(0.15)

left = victims()
still_alive_signaled = [pid for pid in sorted(signaled) if alive(pid)]
print("daemon_pids=" + repr(initial) + " signaled_pids=" + repr(sorted(signaled))
      + " remaining_daemon_pids=" + repr(left)
      + " still_alive_signaled=" + repr(still_alive_signaled))
sys.exit(0 if (not left and not still_alive_signaled) else 1)
PY
)" || true
  echo "$ab_stop_out" >> "$report"
  if printf '%s' "$ab_stop_out" | grep -q "remaining_daemon_pids=\[\]"; then
    record "cleanup" "agent_browser_daemons_stopped" "pass" "$ab_stop_out"
  else
    record "cleanup" "agent_browser_daemons_stopped" "fail" "$ab_stop_out"
    cleanup_failed=1
  fi

  # 5. Remove owned build dir, socket dir, unset key.
  rm -rf "$BUILD_DIR"
  if [ ! -d "$BUILD_DIR" ]; then
    echo "build_dir $BUILD_DIR removed" >> "$report"
    record "cleanup" "build_dir_removed" "pass" "$BUILD_DIR"
  else
    echo "build_dir $BUILD_DIR STILL_PRESENT" >> "$report"
    record "cleanup" "build_dir_removed" "fail" "$BUILD_DIR"
    cleanup_failed=1
  fi
  rm -rf "$AB_SOCK_DIR"
  if [ ! -d "$AB_SOCK_DIR" ]; then
    record "cleanup" "agent_browser_socket_dir_removed" "pass" "$AB_SOCK_DIR"
  else
    record "cleanup" "agent_browser_socket_dir_removed" "fail" "$AB_SOCK_DIR"
    cleanup_failed=1
  fi
  unset KIMI_CODE_API_KEY || true

  echo "evidence_dir=$E2E_ROOT original_rc=$rc cleanup_failed=$cleanup_failed session=$SESSION web_pid=$WEB_PID port=$WEB_PORT" >> "$report"

  # 6. Credential-safety scan of all files in $E2E_ROOT + YAML api_key check.
  # Record every assertion row first, then normalize statuses and compute nfail
  # over the complete results.tsv so nfail cannot miss trailing rows.
  local scan_out="" scan_rc=0
  scan_out="$(python3 "$SCRIPT_DIR/live_kimi_common.py" scan-credentials --root "$E2E_ROOT" 2>&1)" || scan_rc=$?
  printf '%s\n' "$scan_out" > "$E2E_ROOT/credential_scan.json"
  printf '%s\n' "$scan_out" >> "$report"
  if [ "$scan_rc" -eq 0 ]; then
    record "cleanup" "credential_absence_and_real_config_unchanged" "pass" "$scan_out"
  else
    record "cleanup" "credential_absence_and_real_config_unchanged" "fail" "$scan_out"
    cleanup_failed=1
  fi

  local summary
  summary="$(python3 - "$RESULTS_TSV" <<'PY'
import sys
p = sys.argv[1]
rows = [l.rstrip("\n").split("\t") for l in open(p, encoding="utf-8") if l.strip()]
for r in rows[1:]:
  if len(r) >= 3:
      u = r[2].strip().upper()
      if u == "PASS":
          r[2] = "pass"
      elif u == "FAIL":
          r[2] = "fail"
with open(p, "w", encoding="utf-8") as f:
  for r in rows:
      f.write("\t".join(r) + "\n")
print(sum(1 for r in rows[1:] if len(r) >= 3 and r[2] == "pass"), sum(1 for r in rows[1:] if len(r) >= 3 and r[2] != "pass"))
PY
)"
  echo "results_tsv_pass_fail $summary" >> "$report"
  local nfail="${summary##* }"

  if [ "$rc" -ne 0 ]; then
    exit "$rc"
  fi
  if [ "$cleanup_failed" -ne 0 ] || [ "${nfail:-1}" != "0" ]; then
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
    ("webui_live_setup", "configured_ids_and_wire_models_verified", "pass",
     f"orch={ids['orchestrator']}/{wires['orchestrator']} worker={ids['worker']}/{wires['worker']} session={ids['session']}/{wires['session']}"),
]
for p in d["preflights"]:
    detail = (f"cfg={p['configured_model_id']} wire={p['wire_model']} think={p['configured_thinking']} "
              f"wire_effort={p['wire_reasoning_effort']} http={p['http_status']} echoes={p['model_echoes']} "
              f"finish={p['finish_reasons']} reasoning_chars={p.get('reasoning_chars')} err={p['error']}")
    rows.append(("webui_live_setup", f"preflight_{p['wire_model']}", "pass" if p["ok"] else "fail", detail))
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
case "$SESSION_URL" in
  /*) SESSION_URL="http://127.0.0.1:$WEB_PORT$SESSION_URL" ;;
esac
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
